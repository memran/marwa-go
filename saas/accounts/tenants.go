package accounts

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas/audit"
	"github.com/memran/marwa-go/saas/mail"
	"github.com/memran/marwa-go/security"
)

func (m *Module) routes(g *router.Group) {
	auth := g.Group("/auth", router.Tag("auth"))
	router.Handle(auth, "POST /register", m.register, router.Public(), router.Status(202), router.Summary("Create an account and an organization"))
	router.Handle(auth, "POST /verify", m.verify, router.Public(), router.Summary("Confirm an address with the token of a mail"))
	router.Handle(auth, "POST /login", m.login, router.Public(), router.Summary("Sign in"))
	router.Handle(auth, "POST /forgot", m.forgot, router.Public(), router.Status(202), router.Summary("Ask for a mail to choose a new password"))
	router.Handle(auth, "POST /reset", m.reset, router.Public(), router.Summary("Choose a new password with the token of a mail"))
	router.Handle(auth, "POST /logout", m.logout, SignedIn(), router.Summary("Sign out"))
	router.Handle(auth, "GET /me", func(c *router.Context, _ none) (*Principal, error) { return From(c), nil }, SignedIn(), router.Summary("Show who is signed in"))
	router.Handle(auth, "PUT /me", m.rename, SignedIn(), router.Summary("Change the own name"))
	router.Handle(auth, "GET /settings", m.settings, router.Public(), router.Summary("Tell the sign-in page what is possible"))
	router.Handle(auth, "POST /password", m.changePassword, SignedIn(), router.Summary("Change the own password"))
	router.Handle(auth, "GET /sessions", m.sessions, SignedIn(), router.Summary("List where the user is signed in"))
	router.Handle(auth, "DELETE /sessions/{id}", m.endSession, SignedIn(), router.Summary("End a session"))
	router.Handle(auth, "POST /two-step/start", m.startTwoStep, SignedIn(), router.Summary("Get a secret for an authenticator app"))
	router.Handle(auth, "POST /two-step/confirm", m.confirmTwoStep, SignedIn(), router.Summary("Turn on two-step login with the first code"))
	router.Handle(auth, "POST /two-step/stop", m.stopTwoStep, SignedIn(), router.Summary("Turn off two-step login"))

	t := g.Group("", router.Tag("organization"))
	router.Handle(t, "GET /tenants", m.tenants, SignedIn(), router.Summary("List the organizations of the user"))
	router.Handle(t, "POST /tenants", m.addTenant, SignedIn(), router.Status(201), router.Summary("Create another organization"))
	router.Handle(t, "POST /tenants/{id}/switch", m.switchTenant, SignedIn(), router.Summary("Work in another organization"))
	router.Handle(t, "PUT /tenant", m.renameTenant, Require("tenant.write"), router.Summary("Rename the organization"))
	router.Handle(t, "GET /members", m.members, Require("members.read"), router.Summary("List the members"))
	router.Handle(t, "PUT /members/{id}", m.changeMember, Require("members.write"), router.Summary("Change the role of a member"))
	router.Handle(t, "DELETE /members/{id}", m.removeMember, Require("members.write"), router.Summary("Remove a member"))
	router.Handle(t, "GET /permissions", func(*router.Context, none) ([]Permission, error) { return m.permissions, nil }, Require("members.read"), router.Summary("List what roles can allow"))
	router.Handle(t, "GET /roles", m.roles, Require("members.read"), router.Summary("List the roles"))
	router.Handle(t, "PUT /roles/{name}", m.saveRole, Require("members.write"), router.Summary("Create or change a role"))
	router.Handle(t, "DELETE /roles/{name}", m.deleteRole, Require("members.write"), router.Summary("Delete a role"))
	router.Handle(t, "GET /invitations", m.invitations, Require("members.read"), router.Summary("List open invitations"))
	router.Handle(t, "POST /invitations", m.invite, Require("members.write"), router.Status(201), router.Summary("Invite somebody by mail"))
	router.Handle(t, "DELETE /invitations/{id}", m.uninvite, Require("members.write"), router.Summary("Withdraw an invitation"))
	router.Handle(t, "POST /invitations/accept", m.accept, router.Public(), router.Summary("Accept an invitation with the token of a mail"))
	router.Handle(t, "GET /api-keys", m.keys, Require("keys.write"), router.Summary("List the API keys"))
	router.Handle(t, "POST /api-keys", m.createKey, Require("keys.write"), router.Status(201), router.Summary("Create an API key"))
	router.Handle(t, "DELETE /api-keys/{id}", m.deleteKey, Require("keys.write"), router.Summary("Revoke an API key"))
	router.Handle(t, "GET /audit-log", m.auditLog, Require("audit.read"), router.Summary("Show who changed what"))

	admin := g.Group("/admin", Staff(), router.Tag("admin"))
	router.Handle(admin, "GET /tenants", m.allTenants, router.Summary("Search all organizations"))
	router.Handle(admin, "PUT /tenants/{id}/status", m.setStatus, router.Summary("Suspend an organization or reactivate it"))
}

// Tenant is an organization.
type Tenant struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

const tenantColumns = `t.id::text, t.name, t.slug, t.status, t.created_at`

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func (m *Module) createTenant(ctx context.Context, tx database.Tx, name, user, email string) (Tenant, error) {
	slug := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	id := NewID()
	slug = strings.TrimPrefix(slug[:min(len(slug), 40)]+"-"+id[len(id)-6:], "-")
	t, err := database.One[Tenant](ctx, tx, `INSERT INTO tenants AS t (id, name, slug) VALUES ($1, $2, $3) RETURNING `+tenantColumns, id, name, slug)
	if err != nil {
		return t, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, $3)`, t.ID, user, Owner); err != nil {
		return t, err
	}
	return t, m.record(ctx, tx, EventTenantCreated, TenantEvent{TenantID: t.ID, UserID: user, Email: email, Role: Owner})
}

func (m *Module) tenants(c *router.Context, _ none) ([]Tenant, error) {
	return database.All[Tenant](c, m.db, `SELECT `+tenantColumns+` FROM tenants t JOIN memberships m ON m.tenant_id = t.id WHERE m.user_id = $1 ORDER BY t.name`, From(c).UserID)
}

type nameIn struct {
	Name string `json:"name" validate:"required,max=100"`
}

func (m *Module) addTenant(c *router.Context, in nameIn) (t Tenant, err error) {
	err = m.db.InTx(c, func(tx database.Tx) (err error) {
		if t, err = m.createTenant(c, tx, in.Name, From(c).UserID, From(c).Email); err != nil {
			return err
		}
		by := actor(c, From(c))
		by.TenantID = t.ID // it is no business of the organization that the user works in
		return audit.RecordAs(c, tx, by, "tenant.create", t.ID, in)
	})
	return t, err
}

func (m *Module) switchTenant(c *router.Context, in idIn) (none, error) {
	tag, err := m.db.Exec(c, `UPDATE sessions s SET tenant_id = m.tenant_id FROM memberships m JOIN tenants t ON t.id = m.tenant_id AND t.status = 'active'
		WHERE s.token_hash = $1 AND m.user_id = s.user_id AND m.tenant_id = $2`, From(c).session, in.ID)
	if err == nil && tag.RowsAffected() == 0 {
		err = apperr.NotFound("there is no such organization")
	}
	return none{}, err
}

func (m *Module) renameTenant(c *router.Context, in nameIn) (t Tenant, err error) {
	err = m.db.InTx(c, func(tx database.Tx) (err error) {
		if t, err = database.One[Tenant](c, tx, `UPDATE tenants t SET name = $2 WHERE id = $1 RETURNING `+tenantColumns, From(c).TenantID, in.Name); err != nil {
			return err
		}
		return audit.Record(c, tx, "tenant.rename", t.ID, in)
	})
	return t, err
}

// Membership is a user in a tenant.
type Membership struct {
	ID       string    `json:"id"` // of the user
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	TwoStep  bool      `json:"two_step"`
	JoinedAt time.Time `json:"joined_at"`
}

func (m *Module) members(c *router.Context, _ none) ([]Membership, error) {
	return database.All[Membership](c, m.db, `SELECT u.id::text, u.email, u.name, m.role, u.two_step_secret IS NOT NULL AS two_step, m.created_at AS joined_at
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = $1 ORDER BY u.name, u.id`, From(c).TenantID)
}

// lock lets changes of the members of a tenant happen one after the other, so
// that each sees what the others did.
func lock(ctx context.Context, tx database.Tx, tenant string) error {
	_, err := tx.Exec(ctx, `SELECT FROM tenants WHERE id = $1 FOR UPDATE`, tenant)
	return err
}

// checkRole makes sure that a role exists and that the principal may give or
// take it: nobody can hand out more than they have.
func (m *Module) checkRole(ctx context.Context, tx database.Tx, role string) error {
	p := From(ctx)
	permissions, ok := m.builtIn(role)
	if !ok {
		err := tx.QueryRow(ctx, `SELECT permissions FROM roles WHERE tenant_id = $1 AND name = $2`, p.TenantID, role).Scan(&permissions)
		if database.IsNoRows(err) {
			return apperr.InvalidFields(map[string]string{"role": "does not exist"})
		}
		if err != nil {
			return err
		}
	}
	if role == Owner && p.Role != Owner || !p.covers(permissions) {
		return apperr.Forbidden("the role %s may do more than you", role)
	}
	return nil
}

// manageable returns a member whom the principal may change.
func (m *Module) manageable(ctx context.Context, tx database.Tx, user string) (email, role string, err error) {
	tenant := From(ctx).TenantID
	if err := lock(ctx, tx, tenant); err != nil {
		return "", "", err
	}
	err = tx.QueryRow(ctx, `SELECT u.email, m.role FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = $1 AND m.user_id = $2`, tenant, user).Scan(&email, &role)
	if database.IsNoRows(err) {
		return "", "", apperr.NotFound("there is no such member")
	}
	if err != nil {
		return "", "", err
	}
	return email, role, m.checkRole(ctx, tx, role)
}

func (m *Module) keepOwner(ctx context.Context, tx database.Tx) error {
	var owners int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM memberships WHERE tenant_id = $1 AND role = $2`, From(ctx).TenantID, Owner).Scan(&owners); err != nil {
		return err
	}
	if owners == 0 {
		return apperr.Conflict("the organization needs an owner; make somebody else one first")
	}
	return nil
}

type memberIn struct {
	ID   string `path:"id" json:"-"`
	Role string `json:"role" validate:"required"`
}

func (m *Module) changeMember(c *router.Context, in memberIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		email, old, err := m.manageable(c, tx, in.ID)
		if err != nil {
			return err
		}
		if err := m.checkRole(c, tx, in.Role); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE memberships SET role = $3 WHERE tenant_id = $1 AND user_id = $2`, From(c).TenantID, in.ID, in.Role); err != nil {
			return err
		}
		if err := m.keepOwner(c, tx); err != nil {
			return err
		}
		return audit.Record(c, tx, "member.role", email, map[string]string{"from": old, "to": in.Role})
	})
}

func (m *Module) removeMember(c *router.Context, in idIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		email, role, err := m.manageable(c, tx, in.ID)
		if err != nil {
			return err
		}
		tenant := From(c).TenantID
		if _, err := tx.Exec(c, `DELETE FROM memberships WHERE tenant_id = $1 AND user_id = $2`, tenant, in.ID); err != nil {
			return err
		}
		if err := m.keepOwner(c, tx); err != nil {
			return err
		}
		if err := m.record(c, tx, EventMemberRemoved, TenantEvent{TenantID: tenant, UserID: in.ID, Email: email, Role: role}); err != nil {
			return err
		}
		return audit.Record(c, tx, "member.remove", email, nil)
	})
}

// Role is a list of permissions.
type Role struct {
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	BuiltIn     bool     `json:"built_in"`
}

func (m *Module) roles(c *router.Context, _ none) ([]Role, error) {
	list := []Role{}
	for _, name := range []string{Owner, Admin, Member} {
		permissions, _ := m.builtIn(name)
		list = append(list, Role{name, permissions, true})
	}
	custom, err := database.All[Role](c, m.db, `SELECT name, permissions, false AS built_in FROM roles WHERE tenant_id = $1 ORDER BY name`, From(c).TenantID)
	return append(list, custom...), err
}

type roleIn struct {
	Name        string   `path:"name" json:"-" validate:"slug,max=50"`
	Permissions []string `json:"permissions" validate:"required"`
}

func (m *Module) saveRole(c *router.Context, in roleIn) (Role, error) {
	out := Role{Name: in.Name, Permissions: in.Permissions}
	if _, ok := m.builtIn(in.Name); ok {
		return out, apperr.Conflict("the role %s is built in", in.Name)
	}
	if err := m.checkPermissions(c, in.Permissions); err != nil {
		return out, err
	}
	return out, m.db.InTx(c, func(tx database.Tx) error {
		// Whoever takes permissions away needs them too.
		if err := m.checkRole(c, tx, in.Name); err != nil && !isMissing(err) {
			return err
		}
		if _, err := tx.Exec(c, `INSERT INTO roles (tenant_id, name, permissions) VALUES ($1, $2, $3) ON CONFLICT (tenant_id, name) DO UPDATE SET permissions = excluded.permissions`,
			From(c).TenantID, in.Name, in.Permissions); err != nil {
			return err
		}
		return audit.Record(c, tx, "role.save", in.Name, in)
	})
}

func isMissing(err error) bool {
	e, ok := err.(*apperr.Error)
	return ok && e.Fields["role"] != ""
}

func (m *Module) checkPermissions(ctx context.Context, list []string) error {
	for _, name := range list {
		if !m.defined(name) {
			return apperr.Invalid("there is no permission %q", name)
		}
	}
	if !From(ctx).covers(list) {
		return apperr.Forbidden("you cannot give permissions that you do not have")
	}
	return nil
}

func (m *Module) deleteRole(c *router.Context, in struct {
	Name string `path:"name" json:"-"`
}) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		tenant := From(c).TenantID
		if err := lock(c, tx, tenant); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(c, `SELECT EXISTS (SELECT FROM memberships WHERE tenant_id = $1 AND role = $2) OR EXISTS (SELECT FROM invitations WHERE tenant_id = $1 AND role = $2)`, tenant, in.Name).Scan(&used); err != nil {
			return err
		}
		if used {
			return apperr.Conflict("members or invitations have this role")
		}
		tag, err := tx.Exec(c, `DELETE FROM roles WHERE tenant_id = $1 AND name = $2`, tenant, in.Name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("there is no such role")
		}
		return audit.Record(c, tx, "role.delete", in.Name, nil)
	})
}

// Invitation is open until it is accepted or expires.
type Invitation struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	InvitedBy string    `json:"invited_by"`
	ExpiresAt time.Time `json:"expires_at"`
}

const invitationColumns = `id::text, email, role, invited_by, expires_at`

func (m *Module) invitations(c *router.Context, _ none) ([]Invitation, error) {
	return database.All[Invitation](c, m.db, `SELECT `+invitationColumns+` FROM invitations WHERE tenant_id = $1 AND expires_at > now() ORDER BY email`, From(c).TenantID)
}

type inviteIn struct {
	Email string `json:"email" validate:"required,email,max=254"`
	Role  string `json:"role" validate:"required"`
}

func (m *Module) invite(c *router.Context, in inviteIn) (out Invitation, err error) {
	in.Email = normal(in.Email)
	if err := m.mayMail(c, in.Email); err != nil {
		return out, err
	}
	p := From(c)
	by := p.Email
	if by == "" {
		by = p.Name
	}
	err = m.db.InTx(c, func(tx database.Tx) error {
		if err := lock(c, tx, p.TenantID); err != nil {
			return err
		}
		if err := m.checkRole(c, tx, in.Role); err != nil {
			return err
		}
		var member bool
		var seats int64
		if err := tx.QueryRow(c, `SELECT EXISTS (SELECT FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = $1 AND u.email = $2),
			(SELECT count(*) FROM memberships WHERE tenant_id = $1) + (SELECT count(*) FROM invitations WHERE tenant_id = $1 AND email <> $2 AND expires_at > now())`, p.TenantID, in.Email).Scan(&member, &seats); err != nil {
			return err
		}
		if member {
			return apperr.Conflict("%s is a member already", in.Email)
		}
		if err := m.checkSeats(c, tx, p.TenantID, seats+1); err != nil {
			return err
		}
		token, hash := security.NewToken("")
		out, err = database.One[Invitation](c, tx, `INSERT INTO invitations (id, tenant_id, email, role, token_hash, invited_by, expires_at) VALUES ($1, $2, $3, $4, $5, $6, now() + interval '7 days')
			ON CONFLICT (tenant_id, email) DO UPDATE SET id = excluded.id, role = excluded.role, token_hash = excluded.token_hash, invited_by = excluded.invited_by, expires_at = excluded.expires_at
			RETURNING `+invitationColumns, NewID(), p.TenantID, in.Email, in.Role, hash, by)
		if err != nil {
			return err
		}
		if err := m.mail.Send(c, tx, mail.Message{To: in.Email, Subject: "Invitation to " + p.Tenant,
			Text: by + " invites you to join " + p.Tenant + ". Open this link within 7 days to accept:\n" + m.config.WebURL + "/invite?token=" + token + "\n"}); err != nil {
			return err
		}
		return audit.Record(c, tx, "invitation.create", in.Email, map[string]string{"role": in.Role})
	})
	return out, err
}

func (m *Module) checkSeats(ctx context.Context, tx database.Tx, tenant string, needed int64) error {
	if m.SeatLimit == nil {
		return nil
	}
	limit, err := m.SeatLimit(ctx, tx, tenant)
	if err == nil && limit >= 0 && needed > limit {
		err = apperr.PaymentRequired("your plan includes %d members", limit)
	}
	return err
}

func (m *Module) uninvite(c *router.Context, in idIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		var email string
		if err := tx.QueryRow(c, `DELETE FROM invitations WHERE id = $1 AND tenant_id = $2 RETURNING email`, in.ID, From(c).TenantID).Scan(&email); err != nil {
			return err
		}
		return audit.Record(c, tx, "invitation.delete", email, nil)
	})
}

type acceptIn struct {
	Token string `json:"token" validate:"required"`
	// For people without an account:
	Name     string `json:"name" validate:"max=100"`
	Password string `json:"password" validate:"omitempty,min=12,max=72"`
}

// accept adds somebody to a tenant. Those with an account have to be signed in
// with it, so that a forwarded mail does not give away their account; others
// get one, because the mail proves that the address is theirs.
func (m *Module) accept(c *router.Context, in acceptIn) (none, error) {
	p, err := m.identify(c)
	if err != nil {
		p = nil
	}
	var hash string
	if p == nil && in.Password != "" {
		if hash, err = security.HashPassword(in.Password); err != nil {
			return none{}, err
		}
	}
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		var tenant, email, role string
		err := tx.QueryRow(c, `DELETE FROM invitations i USING tenants t WHERE t.id = i.tenant_id AND t.status = 'active' AND i.token_hash = $1 AND i.expires_at > now()
			RETURNING i.tenant_id, i.email, i.role`, security.HashToken(in.Token)).Scan(&tenant, &email, &role)
		if database.IsNoRows(err) {
			return apperr.Invalid("this invitation is not valid any more")
		}
		if err != nil {
			return err
		}
		var user string
		var verified bool
		err = tx.QueryRow(c, `SELECT id, email_verified_at IS NOT NULL FROM users WHERE email = $1 FOR UPDATE`, email).Scan(&user, &verified)
		if err != nil && !database.IsNoRows(err) {
			return err
		}
		switch {
		case verified && (p == nil || p.UserID != user):
			return apperr.New(401, "login_required", "sign in as %s first", email)
		case verified:
		case in.Name == "" || hash == "":
			return apperr.InvalidFields(map[string]string{"name": "is required", "password": "is required"})
		case user != "": // registered, but never confirmed
			if _, err := tx.Exec(c, `UPDATE users SET name = $2, password_hash = $3, email_verified_at = now() WHERE id = $1`, user, in.Name, hash); err != nil {
				return err
			}
		default:
			user = NewID()
			if _, err := tx.Exec(c, `INSERT INTO users (id, email, name, password_hash, email_verified_at) VALUES ($1, $2, $3, $4, now())`, user, email, in.Name, hash); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(c, `INSERT INTO memberships (tenant_id, user_id, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, tenant, user, role); err != nil {
			return err
		}
		if err := m.record(c, tx, EventMemberJoined, TenantEvent{TenantID: tenant, UserID: user, Email: email, Role: role}); err != nil {
			return err
		}
		return audit.RecordAs(c, tx, audit.Actor{Name: email, ID: user, TenantID: tenant, IP: c.IP().String()}, "invitation.accept", email, nil)
	})
}

// Key is an API key, without the key.
type Key struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Hint        string     `json:"hint"`
	Permissions []string   `json:"permissions"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
}

const keyColumns = `id::text, name, hint, permissions, created_by, created_at, expires_at, last_used_at`

func (m *Module) keys(c *router.Context, _ none) ([]Key, error) {
	return database.All[Key](c, m.db, `SELECT `+keyColumns+` FROM api_keys WHERE tenant_id = $1 ORDER BY name, id`, From(c).TenantID)
}

type keyIn struct {
	Name        string     `json:"name" validate:"required,max=100"`
	Permissions []string   `json:"permissions" validate:"required,min=1"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

type keyOut struct {
	Key
	Secret string `json:"secret"` // shown only now
}

func (m *Module) createKey(c *router.Context, in keyIn) (out keyOut, err error) {
	if err := m.checkPermissions(c, in.Permissions); err != nil {
		return out, err
	}
	p := From(c)
	by := p.Email
	if by == "" {
		by = p.Name
	}
	secret, hash := security.NewToken("mk_")
	err = m.db.InTx(c, func(tx database.Tx) (err error) {
		if out.Key, err = database.One[Key](c, tx, `INSERT INTO api_keys (id, tenant_id, name, hint, key_hash, permissions, created_by, expires_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING `+keyColumns,
			NewID(), p.TenantID, in.Name, secret[:8], hash, in.Permissions, by, in.ExpiresAt); err != nil {
			return err
		}
		return audit.Record(c, tx, "key.create", in.Name, in)
	})
	out.Secret = secret
	return out, err
}

func (m *Module) deleteKey(c *router.Context, in idIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		var name string
		if err := tx.QueryRow(c, `DELETE FROM api_keys WHERE id = $1 AND tenant_id = $2 RETURNING name`, in.ID, From(c).TenantID).Scan(&name); err != nil {
			return err
		}
		return audit.Record(c, tx, "key.delete", name, nil)
	})
}

type pageIn struct {
	Before int64 `query:"before" json:"-"`
	Limit  int   `query:"limit" json:"-" validate:"min=0,max=200"`
}

func (m *Module) auditLog(c *router.Context, in pageIn) ([]audit.Entry, error) {
	if in.Limit == 0 {
		in.Limit = 50
	}
	return audit.List(c, m.db, From(c).TenantID, in.Before, in.Limit)
}

func (m *Module) allTenants(c *router.Context, in struct {
	Search string `query:"search" json:"-"`
	After  string `query:"after" json:"-"` // the ID of the last one before
}) ([]Tenant, error) {
	return database.All[Tenant](c, m.db, `SELECT `+tenantColumns+` FROM tenants t WHERE ($1 = '' OR strpos(lower(name), lower($1)) > 0) AND ($2 = '' OR id > nullif($2, '')::uuid) ORDER BY id LIMIT 100`, in.Search, in.After)
}

type statusIn struct {
	ID     string `path:"id" json:"-"`
	Status string `json:"status" validate:"oneof=active suspended"`
}

func (m *Module) setStatus(c *router.Context, in statusIn) (t Tenant, err error) {
	err = m.db.InTx(c, func(tx database.Tx) (err error) {
		if t, err = database.One[Tenant](c, tx, `UPDATE tenants t SET status = $2 WHERE id = $1 RETURNING `+tenantColumns, in.ID, in.Status); err != nil {
			return err
		}
		return audit.Record(c, tx, "tenant.status", in.ID, in)
	})
	return t, err
}
