package accounts

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas/audit"
	"github.com/memran/marwa-go/saas/mail"
	"github.com/memran/marwa-go/security"
)

type none = router.None

// normal is how addresses are stored.
func normal(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

const (
	purposeVerify = "verify"
	purposeReset  = "reset"
)

// link makes a token for a link in a mail and replaces earlier ones.
func (m *Module) link(ctx context.Context, tx database.Tx, user, purpose string, valid time.Duration) (string, error) {
	token, hash := security.NewToken("")
	if _, err := tx.Exec(ctx, `DELETE FROM user_tokens WHERE user_id = $1 AND purpose = $2`, user, purpose); err != nil {
		return "", err
	}
	_, err := tx.Exec(ctx, `INSERT INTO user_tokens (token_hash, user_id, purpose, expires_at) VALUES ($1, $2, $3, now() + $4::interval)`, hash, user, purpose, valid)
	return m.config.WebURL + "/" + purpose + "?token=" + token, err
}

// redeem uses a token up and returns whose it was.
func redeem(ctx context.Context, tx database.Tx, token, purpose string) (user string, err error) {
	err = tx.QueryRow(ctx, `DELETE FROM user_tokens WHERE token_hash = $1 AND purpose = $2 AND expires_at > now() RETURNING user_id`, security.HashToken(token), purpose).Scan(&user)
	if database.IsNoRows(err) {
		err = apperr.Invalid("this link is not valid any more; ask for a new one")
	}
	return user, err
}

// mayMail limits how many mails somebody can cause to an address.
func (m *Module) mayMail(c *router.Context, email string) error {
	if m.byMail.Blocked(c, email) || m.byIP.Blocked(c, c.IP().String()) {
		return apperr.TooMany("too many requests for this address; try again later")
	}
	m.byMail.Failure(c, email)
	return nil
}

type registerIn struct {
	Name     string `json:"name" validate:"required,max=100"`
	Email    string `json:"email" validate:"required,email,max=254"`
	Password string `json:"password" validate:"required,min=12,max=72"`
	Tenant   string `json:"tenant" validate:"required,max=100"`
}

type message struct {
	Message string `json:"message"`
}

// register answers the same whether the address is known or not; only the mail
// tells.
func (m *Module) register(c *router.Context, in registerIn) (message, error) {
	answer := message{"please check your mail to confirm the address"}
	if !m.config.Registration {
		return answer, apperr.Forbidden("registration is by invitation only")
	}
	in.Email = normal(in.Email)
	if err := m.mayMail(c, in.Email); err != nil {
		return answer, err
	}
	hash, err := security.HashPassword(in.Password)
	if err != nil {
		return answer, err
	}
	return answer, m.db.InTx(c, func(tx database.Tx) error {
		id, verified := "", false
		err := tx.QueryRow(c, `SELECT id, email_verified_at IS NOT NULL FROM users WHERE email = $1 FOR UPDATE`, in.Email).Scan(&id, &verified)
		switch {
		case err != nil && !database.IsNoRows(err):
			return err
		case verified:
			return m.mail.Send(c, tx, mail.Message{To: in.Email, Subject: "You have an account already",
				Text: "Somebody, perhaps you, tried to register with this address. You have an account already.\n\nSign in, or choose a new password if you have forgotten yours: " + m.config.WebURL + "\n"})
		case id != "": // whoever registered before did not prove to own the address
			if _, err := tx.Exec(c, `UPDATE users SET name = $2, password_hash = $3 WHERE id = $1`, id, in.Name, hash); err != nil {
				return err
			}
		default:
			id = NewID()
			if _, err := tx.Exec(c, `INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, $4)`, id, in.Email, in.Name, hash); err != nil {
				return err
			}
			if _, err := m.createTenant(c, tx, in.Tenant, id, in.Email); err != nil {
				return err
			}
		}
		link, err := m.link(c, tx, id, purposeVerify, 48*time.Hour)
		if err != nil {
			return err
		}
		return m.mail.Send(c, tx, mail.Message{To: in.Email, Subject: "Confirm your address", Text: "Hello " + in.Name + ",\n\nopen this link to confirm your address:\n" + link + "\n\nIf you did not register, ignore this message.\n"})
	})
}

type tokenIn struct {
	Token string `json:"token" validate:"required"`
}

func (m *Module) verify(c *router.Context, in tokenIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		id, err := redeem(c, tx, in.Token, purposeVerify)
		if err != nil {
			return err
		}
		_, err = tx.Exec(c, `UPDATE users SET email_verified_at = now() WHERE id = $1`, id)
		return err
	})
}

type loginIn struct {
	Email    string `json:"email" validate:"required"`
	Password string `json:"password" validate:"required"`
	Code     string `json:"code"` // from the authenticator app, or a recovery code
}

var (
	errLogin    = apperr.Unauthorized("the address or the password is wrong")
	errCode     = apperr.New(http.StatusUnauthorized, "code_required", "enter the code from your authenticator app")
	errBadCode  = apperr.New(http.StatusUnauthorized, "code_wrong", "the code is wrong or was used before")
	errTooOften = apperr.TooMany("too many failed attempts; try again in 15 minutes")
)

func (m *Module) login(c *router.Context, in loginIn) (*Principal, error) {
	in.Email = normal(in.Email)
	ip := c.IP().String()
	if m.byIP.Blocked(c, ip) || m.byEmail.Blocked(c, in.Email) {
		return nil, errTooOften
	}
	var id, hash string
	var verified bool
	err := m.db.QueryRow(c, `SELECT id, password_hash, email_verified_at IS NOT NULL FROM users WHERE email = $1 AND disabled_at IS NULL`, in.Email).Scan(&id, &hash, &verified)
	if err != nil && !database.IsNoRows(err) {
		return nil, err
	}
	if !security.CheckPassword(hash, in.Password) { // takes as long for unknown users
		m.byIP.Failure(c, ip)
		m.byEmail.Failure(c, in.Email)
		if id != "" {
			if err := audit.RecordAs(c, m.db, audit.Actor{Name: in.Email, ID: id, IP: ip}, "login.refused", "", nil); err != nil {
				return nil, err
			}
		}
		return nil, errLogin
	}
	if !verified {
		return nil, apperr.New(http.StatusForbidden, "email_unverified", "confirm your address first; register again to get another mail")
	}
	token, tokenHash := security.NewToken("")
	err = m.db.InTx(c, func(tx database.Tx) error {
		if err := m.secondStep(c, tx, id, in.Code); err != nil {
			return err
		}
		// Continue in the tenant of the last session, or else in the oldest membership.
		if _, err := tx.Exec(c, `INSERT INTO sessions (id, token_hash, user_id, tenant_id, ip, user_agent, expires_at) VALUES ($1, $2, $3,
				(SELECT m.tenant_id FROM memberships m JOIN tenants t ON t.id = m.tenant_id WHERE m.user_id = $3 AND t.status = 'active'
					ORDER BY (SELECT max(s.seen_at) FROM sessions s WHERE s.user_id = $3 AND s.tenant_id = m.tenant_id) DESC NULLS LAST, m.created_at LIMIT 1),
				$4, $5, now() + $6::interval)`, NewID(), tokenHash, id, ip, agent(c), m.config.SessionLength); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE users SET last_login_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.RecordAs(c, tx, audit.Actor{Name: in.Email, ID: id, IP: ip}, "login", "", nil)
	})
	if err != nil {
		return nil, err
	}
	p, err := m.bySession(c, token)
	if err == nil {
		m.setCookie(c, token, int(m.config.SessionLength.Seconds()))
	}
	return p, err
}

func agent(c *router.Context) string {
	s := strings.ToValidUTF8(c.Request.UserAgent(), "")
	return s[:min(len(s), 300)]
}

func (m *Module) setCookie(c *router.Context, token string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: cookieName, Value: token, Path: "/", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: c.Secure() || m.app.Config.Production()})
}

// secondStep checks the code of a user. Users without a second step pass.
func (m *Module) secondStep(ctx context.Context, tx database.Tx, user, code string) error {
	var sealed []byte
	var used int64
	if err := tx.QueryRow(ctx, `SELECT two_step_secret, two_step_used FROM users WHERE id = $1 FOR UPDATE`, user).Scan(&sealed, &used); err != nil || sealed == nil {
		return err
	}
	if code = security.NormalCode(code); code == "" {
		return errCode
	}
	// Recovery codes cannot be guessed, so they work also while others wait.
	tag, err := tx.Exec(ctx, `UPDATE users SET recovery_codes = array_remove(recovery_codes, $2) WHERE id = $1 AND $2 = ANY(recovery_codes)`, user, security.HashToken(code))
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	if m.byCode.Blocked(ctx, user) {
		return errTooOften
	}
	secret, err := m.app.Sealer.Open(sealed, "two-step/"+user)
	if err != nil {
		return err
	}
	period := security.CheckTOTP(secret, code, used, time.Now())
	if period == 0 {
		m.byCode.Failure(ctx, user) // counts although tx is rolled back
		return errBadCode
	}
	_, err = tx.Exec(ctx, `UPDATE users SET two_step_used = $2 WHERE id = $1`, user, period)
	return err
}

func (m *Module) logout(c *router.Context, _ none) (none, error) {
	_, err := m.db.Exec(c, `DELETE FROM sessions WHERE token_hash = $1`, From(c).session)
	m.setCookie(c, "", -1)
	return none{}, err
}

type emailIn struct {
	Email string `json:"email" validate:"required,email"`
}

func (m *Module) forgot(c *router.Context, in emailIn) (message, error) {
	answer := message{"if there is an account with this address, it gets a mail"}
	in.Email = normal(in.Email)
	if err := m.mayMail(c, in.Email); err != nil {
		return answer, err
	}
	return answer, m.db.InTx(c, func(tx database.Tx) error {
		var id string
		err := tx.QueryRow(c, `SELECT id FROM users WHERE email = $1 AND disabled_at IS NULL`, in.Email).Scan(&id)
		if database.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		link, err := m.link(c, tx, id, purposeReset, time.Hour)
		if err != nil {
			return err
		}
		return m.mail.Send(c, tx, mail.Message{To: in.Email, Subject: "Choose a new password", Text: "Open this link within an hour to choose a new password:\n" + link + "\n\nIf you did not ask for it, ignore this message.\n"})
	})
}

type resetIn struct {
	Token    string `json:"token" validate:"required"`
	Password string `json:"password" validate:"required,min=12,max=72"`
}

// reset also ends all sessions, and confirms the address, which got the link.
func (m *Module) reset(c *router.Context, in resetIn) (none, error) {
	hash, err := security.HashPassword(in.Password)
	if err != nil {
		return none{}, err
	}
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		id, err := redeem(c, tx, in.Token, purposeReset)
		if err != nil {
			return err
		}
		var email string
		if err := tx.QueryRow(c, `UPDATE users SET password_hash = $2, email_verified_at = coalesce(email_verified_at, now()) WHERE id = $1 RETURNING email`, id, hash).Scan(&email); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
			return err
		}
		return audit.RecordAs(c, tx, audit.Actor{Name: email, ID: id, IP: c.IP().String()}, "password.reset", "", nil)
	})
}

// confirm checks the password of somebody who is signed in.
func (m *Module) confirm(c *router.Context, password string) error {
	p := From(c)
	if m.byEmail.Blocked(c, p.Email) {
		return errTooOften
	}
	var hash string
	if err := m.db.QueryRow(c, `SELECT password_hash FROM users WHERE id = $1`, p.UserID).Scan(&hash); err != nil {
		return err
	}
	if !security.CheckPassword(hash, password) {
		m.byEmail.Failure(c, p.Email)
		return apperr.InvalidFields(map[string]string{"password": "is wrong"})
	}
	return nil
}

type passwordIn struct {
	Password string `json:"password" validate:"required"`
	New      string `json:"new" validate:"required,min=12,max=72,nefield=Password"`
}

func (m *Module) changePassword(c *router.Context, in passwordIn) (none, error) {
	if err := m.confirm(c, in.Password); err != nil {
		return none{}, err
	}
	hash, err := security.HashPassword(in.New)
	if err != nil {
		return none{}, err
	}
	p := From(c)
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		if _, err := tx.Exec(c, `UPDATE users SET password_hash = $2 WHERE id = $1`, p.UserID, hash); err != nil {
			return err
		}
		if err := m.endOthers(c, tx); err != nil {
			return err
		}
		return audit.Record(c, tx, "password.change", "", nil)
	})
}

// endOthers ends the other sessions of the user.
func (m *Module) endOthers(c *router.Context, tx database.Tx) error {
	_, err := tx.Exec(c, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, From(c).UserID, From(c).session)
	return err
}

// Session is where a user is signed in.
type Session struct {
	ID        string    `json:"id"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	CreatedAt time.Time `json:"created_at"`
	SeenAt    time.Time `json:"seen_at"`
	Current   bool      `json:"current"`
}

func (m *Module) sessions(c *router.Context, _ none) ([]Session, error) {
	return database.All[Session](c, m.db, `SELECT id::text, ip, user_agent, created_at, seen_at, token_hash = $2 AS current FROM sessions
		WHERE user_id = $1 AND expires_at > now() AND seen_at > now() - $3::interval ORDER BY seen_at DESC`, From(c).UserID, From(c).session, m.config.SessionIdle)
}

type idIn struct {
	ID string `path:"id" json:"-"`
}

func (m *Module) endSession(c *router.Context, in idIn) (none, error) {
	tag, err := m.db.Exec(c, `DELETE FROM sessions WHERE id = $1 AND user_id = $2`, in.ID, From(c).UserID)
	if err == nil && tag.RowsAffected() == 0 {
		err = apperr.NotFound("there is no such session")
	}
	return none{}, err
}

type settingsOut struct {
	Registration bool `json:"registration"` // anybody can create an account
	MailLogged   bool `json:"mail_logged"`  // there is no mail server; links are in the log
}

func (m *Module) settings(*router.Context, none) (settingsOut, error) {
	return settingsOut{m.config.Registration, m.mail.Logged()}, nil
}

func (m *Module) rename(c *router.Context, in nameIn) (none, error) {
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		if _, err := tx.Exec(c, `UPDATE users SET name = $2 WHERE id = $1`, From(c).UserID, in.Name); err != nil {
			return err
		}
		return audit.Record(c, tx, "user.rename", "", in)
	})
}

type confirmIn struct {
	Password string `json:"password" validate:"required"`
}

type twoStepOut struct {
	Secret string `json:"secret"`
	Link   string `json:"link"` // for a QR code
}

// startTwoStep makes a secret, which counts once a code has confirmed that the
// app has it.
func (m *Module) startTwoStep(c *router.Context, in confirmIn) (out twoStepOut, err error) {
	if err := m.confirm(c, in.Password); err != nil {
		return out, err
	}
	p := From(c)
	secret, link := security.NewTOTP(m.app.Config.Name, p.Email)
	tag, err := m.db.Exec(c, `UPDATE users SET two_step_pending = $2 WHERE id = $1 AND two_step_secret IS NULL`, p.UserID, m.app.Sealer.Seal(secret, "two-step/"+p.UserID))
	if err == nil && tag.RowsAffected() == 0 {
		err = apperr.Conflict("two-step login is on already; turn it off first to use another app")
	}
	if err != nil {
		return out, err
	}
	return twoStepOut{secret, link}, nil
}

type codeIn struct {
	Code string `json:"code" validate:"required"`
}

type codesOut struct {
	RecoveryCodes []string `json:"recovery_codes"` // shown only now
}

func (m *Module) confirmTwoStep(c *router.Context, in codeIn) (out codesOut, err error) {
	p := From(c)
	err = m.db.InTx(c, func(tx database.Tx) error {
		var pending []byte
		if err := tx.QueryRow(c, `SELECT two_step_pending FROM users WHERE id = $1 FOR UPDATE`, p.UserID).Scan(&pending); err != nil {
			return err
		}
		if pending == nil {
			return apperr.Invalid("start again; there is nothing to confirm")
		}
		secret, err := m.app.Sealer.Open(pending, "two-step/"+p.UserID)
		if err != nil {
			return err
		}
		period := security.CheckTOTP(secret, security.NormalCode(in.Code), 0, time.Now())
		if period == 0 {
			return apperr.InvalidFields(map[string]string{"code": "is wrong; check that the clock of your phone is right"})
		}
		codes, hashes := security.NewRecoveryCodes(10)
		out.RecoveryCodes = codes
		if _, err := tx.Exec(c, `UPDATE users SET two_step_secret = two_step_pending, two_step_pending = NULL, two_step_used = $2, recovery_codes = $3 WHERE id = $1`, p.UserID, period, hashes); err != nil {
			return err
		}
		if err := m.endOthers(c, tx); err != nil {
			return err
		}
		return audit.Record(c, tx, "two_step.on", "", nil)
	})
	return out, err
}

type stopTwoStepIn struct {
	Password string `json:"password" validate:"required"`
	Code     string `json:"code" validate:"required"`
}

func (m *Module) stopTwoStep(c *router.Context, in stopTwoStepIn) (none, error) {
	if err := m.confirm(c, in.Password); err != nil {
		return none{}, err
	}
	p := From(c)
	return none{}, m.db.InTx(c, func(tx database.Tx) error {
		if err := m.secondStep(c, tx, p.UserID, in.Code); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE users SET two_step_secret = NULL, two_step_pending = NULL, recovery_codes = '{}' WHERE id = $1`, p.UserID); err != nil {
			return err
		}
		return audit.Record(c, tx, "two_step.off", "", nil)
	})
}
