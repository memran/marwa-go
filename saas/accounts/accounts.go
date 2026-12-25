// Package accounts has users, tenants (organizations) and what connects them:
// memberships with roles, invitations, sessions and API keys.
//
// Every route says who may use it, with one of the options Require, SignedIn,
// Staff or router.Public. The application does not start if a route has none.
//
//	router.Handle(api, "POST /notes", m.create, accounts.Require("notes.write"))
package accounts

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas/audit"
	"github.com/memran/marwa-go/saas/mail"
	"github.com/memran/marwa-go/security"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Built-in roles. An owner may do everything, also what other modules define.
const (
	Owner  = "owner"
	Admin  = "admin"
	Member = "member"
)

// Permission allows a kind of action.
type Permission struct {
	Name  string   `json:"name"` // such as notes.write
	About string   `json:"about"`
	Roles []string `json:"roles"` // the built-in ones that have it, besides the owner
}

// Principal is who makes a request.
type Principal struct {
	UserID      string   `json:"user_id,omitempty"` // empty for API keys
	Email       string   `json:"email,omitempty"`
	Name        string   `json:"name"`
	Staff       bool     `json:"staff"`
	TwoStep     bool     `json:"two_step"`
	TenantID    string   `json:"tenant_id,omitempty"` // that the user works in
	Tenant      string   `json:"tenant,omitempty"`
	Role        string   `json:"role,omitempty"` // empty for API keys
	Permissions []string `json:"permissions"`

	session []byte // hash
}

// May reports whether the principal has a permission in its tenant.
func (p *Principal) May(permission string) bool {
	return p.TenantID != "" && (p.Role == Owner || slices.Contains(p.Permissions, permission))
}

// covers reports whether the principal has all of the permissions itself, and
// so may give them to others.
func (p *Principal) covers(permissions []string) bool {
	return !slices.ContainsFunc(permissions, func(q string) bool { return !p.May(q) })
}

type principalKey struct{}

// From returns who makes a request, or nil.
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// WithPrincipal attaches a principal to a context, for tests and jobs.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// Events that other modules can subscribe to with events.OnDurable.
const (
	EventTenantCreated = "tenant.created"
	EventMemberJoined  = "member.joined"
	EventMemberRemoved = "member.removed"
)

// TenantEvent is the data of these events.
type TenantEvent struct {
	TenantID string `json:"tenant_id"`
	UserID   string `json:"user_id"`
	Email    string `json:"email"`
	Role     string `json:"role,omitempty"`
}

// Config are the settings.
type Config struct {
	Registration  bool          `env:"REGISTRATION" default:"true" about:"let anybody create an account; otherwise only by invitation"`
	WebURL        string        `env:"WEB_URL" about:"of the pages /verify, /reset and /invite, which get ?token=; default APP_URL"`
	SessionLength time.Duration `env:"SESSION_LENGTH" default:"168h"`
	SessionIdle   time.Duration `env:"SESSION_IDLE" default:"24h"`
	AdminEmail    string        `env:"ADMIN_EMAIL" about:"the first administrator, created if there is none"`
	AdminPassword string        `env:"ADMIN_PASSWORD" secret:"true"`
}

// Module is the module and the service of accounts.
type Module struct {
	// SeatLimit, if set, tells how many members and invitations a tenant may
	// have; negative is no limit. The billing module sets it.
	SeatLimit func(ctx context.Context, tx database.Tx, tenant string) (int64, error)

	config      Config
	app         *app.App
	db          *database.DB
	mail        *mail.Module
	permissions []Permission
	origin      *http.CrossOriginProtection
	byIP, byEmail, byCode,
	byMail security.Guard
}

// New creates the module.
func New() *Module { return &Module{} }

func (*Module) Name() string        { return "accounts" }
func (*Module) DependsOn() []string { return []string{"audit", "mail"} }
func (*Module) Migrations() fs.FS   { return migrations }

// Define adds permissions of another module. Call it in Register.
func (m *Module) Define(list ...Permission) { m.permissions = append(m.permissions, list...) }

func (m *Module) defined(name string) bool {
	return slices.ContainsFunc(m.permissions, func(p Permission) bool { return p.Name == name })
}

// builtIn returns the permissions of a built-in role.
func (m *Module) builtIn(role string) (list []string, ok bool) {
	list = []string{}
	for _, p := range m.permissions {
		if role == Owner || slices.Contains(p.Roles, role) {
			list = append(list, p.Name)
		}
	}
	return list, role == Owner || role == Admin || role == Member
}

func (m *Module) Register(a *app.App) error {
	if err := a.LoadConfig(&m.config); err != nil {
		return err
	}
	if a.DB == nil {
		return errors.New("DATABASE_URL is required")
	}
	if m.config.WebURL == "" {
		m.config.WebURL = a.Config.URL
	}
	m.config.WebURL = strings.TrimSuffix(m.config.WebURL, "/")
	m.app, m.db, m.mail = a, a.DB, app.Use[*mail.Module](a)
	m.origin = http.NewCrossOriginProtection()
	for _, o := range a.Config.CORSOrigins {
		if err := m.origin.AddTrustedOrigin(o); err != nil {
			return err
		}
	}
	const quarter = 15 * time.Minute
	m.byIP = security.Guard{Cache: a.Cache, Name: "login address", Max: 50, Window: quarter}
	m.byEmail = security.Guard{Cache: a.Cache, Name: "login user", Max: 10, Window: quarter}
	m.byCode = security.Guard{Cache: a.Cache, Name: "login code", Max: 5, Window: quarter}
	m.byMail = security.Guard{Cache: a.Cache, Name: "mail", Max: 5, Window: time.Hour}
	app.Provide(a, m)

	all, admins := []string{Admin, Member}, []string{Admin}
	m.Define(
		Permission{"tenant.write", "Change the organization", admins},
		Permission{"members.read", "See members, roles and invitations", all},
		Permission{"members.write", "Invite, change and remove members, and change roles", admins},
		Permission{"keys.write", "Manage API keys", admins},
		Permission{"audit.read", "See the audit log", admins},
	)
	a.Router.Use(func(next router.Handler) router.Handler {
		return func(c *router.Context) error {
			c.SetContext(context.WithValue(c.Request.Context(), moduleKey{}, m))
			return next(c)
		}
	})
	m.routes(a.Router.Group("/api/v1"))
	return a.Scheduler.Add("accounts.clean", "@hourly", func(ctx context.Context) error {
		_, err := m.db.Exec(ctx, `WITH a AS (DELETE FROM sessions WHERE expires_at < now() OR seen_at < now() - $1::interval),
			b AS (DELETE FROM user_tokens WHERE expires_at < now()) DELETE FROM invitations WHERE expires_at < now()`, m.config.SessionIdle)
		return err
	})
}

// Boot makes sure that every route says who may use it.
func (m *Module) Boot(ctx context.Context, a *app.App) error {
	var problems []error
	for _, r := range a.Router.Routes() {
		access := r.Meta[router.Access]
		if access == "" {
			problems = append(problems, fmt.Errorf("%s %s has no access option, such as accounts.Require", r.Method, r.Path))
		} else if name, ok := strings.CutPrefix(access, "permission "); ok && !m.defined(name) {
			problems = append(problems, fmt.Errorf("%s %s needs the permission %q, which nobody defines", r.Method, r.Path, name))
		}
	}
	var bypass bool
	if err := a.DB.QueryRow(ctx, `SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&bypass); err != nil {
		return err
	}
	if bypass {
		a.Log.Warn("the database user ignores row level security, the second line of defense between tenants; use one without superuser rights")
	}
	if err := errors.Join(problems...); err != nil {
		return err
	}
	return m.firstAdmin(ctx)
}

// firstAdmin creates the administrator of the settings, unless there is one.
func (m *Module) firstAdmin(ctx context.Context) error {
	email := normal(m.config.AdminEmail)
	if email == "" || m.config.AdminPassword == "" {
		return nil
	}
	var known bool
	if err := m.db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM users WHERE is_staff)`).Scan(&known); err != nil || known {
		return err
	}
	if len(m.config.AdminPassword) < 12 || !strings.Contains(email, "@") {
		return errors.New("ADMIN_EMAIL has to be an address, and ADMIN_PASSWORD needs 12 characters")
	}
	hash, err := security.HashPassword(m.config.AdminPassword)
	if err != nil {
		return err
	}
	return m.db.InTx(ctx, func(tx database.Tx) error {
		// Other instances may be doing the same. Somebody who registered with this
		// address does not get more rights by it.
		tag, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, password_hash, email_verified_at, is_staff) VALUES ($1, $2, 'Administrator', $3, now(), true) ON CONFLICT (email) DO NOTHING`, NewID(), email, hash)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		m.app.Log.Info("created the first administrator", "email", email)
		return audit.Record(ctx, tx, "staff.create", email, nil)
	})
}

type moduleKey struct{}

func access(name string, check func(c *router.Context, p *Principal) error) router.Option {
	return func(r *router.Route) {
		router.Meta(router.Access, name)(r)
		router.With(func(next router.Handler) router.Handler {
			return func(c *router.Context) error {
				m, _ := c.Value(moduleKey{}).(*Module)
				if m == nil {
					return errors.New("accounts: the module is not registered")
				}
				p, err := m.identify(c)
				if err != nil {
					return err
				}
				if err := check(c, p); err != nil {
					return err
				}
				return next(c)
			}
		})(r)
	}
}

// Require lets users and API keys with a permission in their tenant use a route.
func Require(permission string) router.Option {
	return access("permission "+permission, func(_ *router.Context, p *Principal) error {
		if p.TenantID == "" {
			return apperr.Forbidden("choose an organization first")
		}
		if !p.May(permission) {
			return apperr.Forbidden("this needs the permission %s", permission)
		}
		return nil
	})
}

// SignedIn lets every user, but no API key, use a route.
func SignedIn() router.Option {
	return access("signed in", func(_ *router.Context, p *Principal) error {
		if p.UserID == "" {
			return apperr.Forbidden("this is for users, not for API keys")
		}
		return nil
	})
}

// Staff lets those who run the platform use a route. They need two-step login
// in production.
func Staff() router.Option {
	return access("staff", func(c *router.Context, p *Principal) error {
		if !p.Staff {
			return apperr.NotFound("there is nothing at this address")
		}
		if m := c.Value(moduleKey{}).(*Module); m.app.Config.Production() && !p.TwoStep {
			return apperr.Forbidden("turn on two-step login first")
		}
		return nil
	})
}

const cookieName = "session"

var errNobody = apperr.Unauthorized("please sign in")

// identify finds out who makes a request, and tells the log and the audit log.
func (m *Module) identify(c *router.Context) (*Principal, error) {
	if p := From(c); p != nil {
		return p, nil
	}
	var p *Principal
	var err error
	if key, ok := strings.CutPrefix(c.Request.Header.Get("Authorization"), "Bearer "); ok {
		p, err = m.byKey(c, key)
	} else if cookie, e := c.Request.Cookie(cookieName); e == nil {
		// Browsers send cookies also with requests that other sites cause.
		if m.origin.Check(c.Request) != nil {
			return nil, apperr.Forbidden("requests from other sites are not allowed")
		}
		p, err = m.bySession(c, cookie.Value)
	} else {
		return nil, errNobody
	}
	if err != nil {
		return nil, err
	}
	ctx := WithPrincipal(c.Request.Context(), p)
	c.SetContext(audit.WithActor(ctx, actor(c, p)))
	return p, nil
}

func actor(c *router.Context, p *Principal) audit.Actor {
	a := audit.Actor{Name: p.Email, ID: p.UserID, TenantID: p.TenantID, IP: c.IP().String()}
	if p.UserID == "" {
		a.Name = p.Name
	}
	return a
}

func (m *Module) byKey(ctx context.Context, key string) (*Principal, error) {
	p := &Principal{}
	var id string
	var used *time.Time
	err := m.db.QueryRow(ctx, `SELECT k.id, k.name, k.permissions, k.last_used_at, t.id, t.name FROM api_keys k JOIN tenants t ON t.id = k.tenant_id
		WHERE k.key_hash = $1 AND (k.expires_at IS NULL OR k.expires_at > now()) AND t.status = 'active'`, security.HashToken(key)).
		Scan(&id, &p.Name, &p.Permissions, &used, &p.TenantID, &p.Tenant)
	if database.IsNoRows(err) {
		return nil, errNobody
	}
	if err != nil {
		return nil, err
	}
	p.Name = "key:" + p.Name
	if used == nil || time.Since(*used) > time.Minute {
		_, err = m.db.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE id = $1`, id)
	}
	return p, err
}

// bySession returns who a session belongs to. Changes of the user, the role
// and the tenant take effect at once.
func (m *Module) bySession(ctx context.Context, token string) (*Principal, error) {
	p := &Principal{session: security.HashToken(token)}
	var seen time.Time
	var custom []string
	err := m.db.QueryRow(ctx, `SELECT u.id, u.email, u.name, u.is_staff, u.two_step_secret IS NOT NULL, s.seen_at,
			coalesce(t.id::text, ''), coalesce(t.name, ''), CASE WHEN t.id IS NULL THEN '' ELSE m.role END, r.permissions
		FROM sessions s JOIN users u ON u.id = s.user_id
			LEFT JOIN memberships m ON m.user_id = u.id AND m.tenant_id = s.tenant_id
			LEFT JOIN tenants t ON t.id = m.tenant_id AND t.status = 'active'
			LEFT JOIN roles r ON r.tenant_id = t.id AND r.name = m.role
		WHERE s.token_hash = $1 AND s.expires_at > now() AND s.seen_at > now() - $2::interval AND u.disabled_at IS NULL`, p.session, m.config.SessionIdle).
		Scan(&p.UserID, &p.Email, &p.Name, &p.Staff, &p.TwoStep, &seen, &p.TenantID, &p.Tenant, &p.Role, &custom)
	if database.IsNoRows(err) {
		return nil, errNobody
	}
	if err != nil {
		return nil, err
	}
	if list, ok := m.builtIn(p.Role); ok {
		p.Permissions = list
	} else {
		p.Permissions = append([]string{}, custom...)
	}
	if time.Since(seen) > time.Minute {
		_, err = m.db.Exec(ctx, `UPDATE sessions SET seen_at = now() WHERE token_hash = $1`, p.session)
	}
	return p, err
}

// InTenant runs a transaction in which row level security shows only the data
// of the tenant of the request; see the migrations of generated modules.
func InTenant(ctx context.Context, db *database.DB, f func(tx database.Tx) error) error {
	p := From(ctx)
	if p == nil || p.TenantID == "" {
		return apperr.Forbidden("choose an organization first")
	}
	return InTenantID(ctx, db, p.TenantID, f)
}

// InTenantID is InTenant for jobs, which know the tenant by its ID.
func InTenantID(ctx context.Context, db *database.DB, tenant string, f func(tx database.Tx) error) error {
	return db.InTx(ctx, func(tx database.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenant); err != nil {
			return err
		}
		return f(tx)
	})
}

// NewID creates an ID. IDs grow with time, which keeps indexes compact.
func NewID() string { return uuid.Must(uuid.NewV7()).String() }

func (m *Module) record(ctx context.Context, tx database.Tx, name string, e TenantEvent) error {
	return m.app.Events.Record(ctx, tx, name, e)
}

// Commands implements app.Commander.
func (m *Module) Commands() []app.Command {
	return []app.Command{{Name: "staff:create", About: "EMAIL: create a user who runs the platform, or make one of a user", Run: func(ctx context.Context, _ *app.App, args []string) error {
		if len(args) != 1 || !strings.Contains(args[0], "@") {
			return errors.New("usage: staff:create EMAIL")
		}
		email := normal(args[0])
		tag, err := m.db.Exec(ctx, `UPDATE users SET is_staff = true WHERE email = $1`, email)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			fmt.Println(email, "belongs to the staff now")
			return audit.Record(ctx, m.db, "staff.grant", email, nil)
		}
		password, _ := security.NewToken("")
		password = password[:20]
		hash, err := security.HashPassword(password)
		if err != nil {
			return err
		}
		if _, err := m.db.Exec(ctx, `INSERT INTO users (id, email, name, password_hash, email_verified_at, is_staff) VALUES ($1, $2, $2, $3, now(), true)`, NewID(), email, hash); err != nil {
			return err
		}
		fmt.Printf("created %s with the password %s (shown only now)\n", email, password)
		return audit.Record(ctx, m.db, "staff.create", email, nil)
	}}}
}
