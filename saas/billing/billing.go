// Package billing knows which plan a tenant has, what the plan includes and
// how much of it is used. Taking money is up to a Provider; without one, the
// staff sets subscriptions by hand.
package billing

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas/accounts"
	"github.com/memran/marwa-go/saas/audit"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Unlimited is a limit that is none.
const Unlimited = -1

// Seats is the limit of members and open invitations.
const Seats = "seats"

// Plan is what tenants can subscribe to.
type Plan struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Price    int64            `json:"price"` // per month, in the smallest unit of the currency
	Currency string           `json:"currency"`
	Features []string         `json:"features"`
	Limits   map[string]int64 `json:"limits"` // of seats, and of what is used in a month; a missing one is 0
}

// Config sets the module up.
type Config struct {
	Plans     []Plan // the first is for tenants without a subscription
	TrialPlan string // that new tenants can try; empty: none
	TrialDays int
	GraceDays int // that a subscription goes on after its period without a payment
	Provider  Provider
}

// Checkout asks for a payment page.
type Checkout struct {
	TenantID, Email string
	Plan            Plan
}

// Change is news of the provider about a subscription.
type Change struct {
	TenantID, Plan, Status, Reference string
	PeriodEnd                         *time.Time
	CancelAtEnd                       bool
	At                                time.Time // when it happened; older news than known are ignored
}

// Provider takes money, for example Stripe or bKash.
type Provider interface {
	// Checkout returns the address of a page where the customer pays.
	Checkout(ctx context.Context, c Checkout) (url string, err error)
	// Cancel ends a subscription with its period.
	Cancel(ctx context.Context, reference string) error
	// Notification reads a request of the provider. It has to check that it is
	// genuine, usually by its signature.
	Notification(r *http.Request) ([]Change, error)
}

// EventChanged tells of a new plan or status, with a Subscription.
const EventChanged = "subscription.changed"

// Subscription is the state of a tenant.
type Subscription struct {
	TenantID    string     `json:"tenant_id"`
	Plan        string     `json:"plan"`
	Status      string     `json:"status"` // active, past_due, canceled, trial or none
	PeriodEnd   *time.Time `json:"period_end"`
	CancelAtEnd bool       `json:"cancel_at_end"`
	reference   string
}

// Module is the module and the service.
type Module struct {
	config Config
	app    *app.App
}

// New creates the module.
func New(c Config) *Module { return &Module{config: c} }

func (*Module) Name() string        { return "billing" }
func (*Module) DependsOn() []string { return []string{"accounts"} }
func (*Module) Migrations() fs.FS   { return migrations }

func (m *Module) plan(id string) (Plan, bool) {
	i := slices.IndexFunc(m.config.Plans, func(p Plan) bool { return p.ID == id })
	if i < 0 {
		return Plan{}, false
	}
	return m.config.Plans[i], true
}

func (m *Module) Register(a *app.App) error {
	if len(m.config.Plans) == 0 {
		return errors.New("there are no plans")
	}
	for i, p := range m.config.Plans {
		if j := slices.IndexFunc(m.config.Plans, func(q Plan) bool { return q.ID == p.ID }); j != i || p.ID == "" {
			return fmt.Errorf("plan %d needs an ID of its own", i+1)
		}
		if p.Features == nil {
			m.config.Plans[i].Features = []string{}
		}
	}
	if _, ok := m.plan(m.config.TrialPlan); !ok && m.config.TrialPlan != "" {
		return fmt.Errorf("there is no plan %q for the trial", m.config.TrialPlan)
	}
	m.app = a
	app.Provide(a, m)
	users := app.Use[*accounts.Module](a)
	users.SeatLimit = func(ctx context.Context, tx database.Tx, tenant string) (int64, error) {
		p, _, err := m.Current(ctx, tx, tenant)
		return p.Limits[Seats], err
	}
	users.Define(accounts.Permission{Name: "billing.read", About: "See the plan and the usage", Roles: []string{accounts.Admin}},
		accounts.Permission{Name: "billing.write", About: "Change the plan"})
	a.Router.Use(func(next router.Handler) router.Handler {
		return func(c *router.Context) error {
			c.SetContext(context.WithValue(c.Request.Context(), moduleKey{}, m))
			return next(c)
		}
	})
	g := a.Router.Group("/api/v1", router.Tag("billing"))
	router.Handle(g, "GET /plans", func(*router.Context, router.None) ([]Plan, error) { return m.config.Plans, nil }, router.Public(), router.Summary("List the plans"))
	router.Handle(g, "GET /billing", m.show, accounts.Require("billing.read"), router.Summary("Show the plan and the usage of this month"))
	router.Handle(g, "POST /billing/checkout", m.checkout, accounts.Require("billing.write"), router.Summary("Get the address of a page to pay for a plan"))
	router.Handle(g, "POST /billing/cancel", m.cancel, accounts.Require("billing.write"), router.Summary("End the subscription with its period"))
	router.Handle(g, "GET /admin/tenants/{id}/subscription", m.of, accounts.Staff(), router.Summary("Show the subscription of an organization"))
	router.Handle(g, "PUT /admin/tenants/{id}/subscription", m.set, accounts.Staff(), router.Summary("Set the subscription of an organization"))
	if m.config.Provider != nil {
		g.Handle("POST /billing/notifications", m.notification, router.Public(), router.Summary("Take news of the payment provider"))
	}
	return a.Scheduler.Add("billing.expire", "@hourly", m.expire)
}

// Current returns the plan that a tenant can use now.
func (m *Module) Current(ctx context.Context, q database.Querier, tenant string) (Plan, Subscription, error) {
	s := Subscription{TenantID: tenant}
	var trialEnd time.Time
	err := q.QueryRow(ctx, `SELECT coalesce(s.plan, ''), coalesce(s.status, 'none'), s.period_end, coalesce(s.cancel_at_end, false), coalesce(s.reference, ''), t.created_at + make_interval(days => $2)
		FROM tenants t LEFT JOIN subscriptions s ON s.tenant_id = t.id WHERE t.id = $1`, tenant, m.config.TrialDays).
		Scan(&s.Plan, &s.Status, &s.PeriodEnd, &s.CancelAtEnd, &s.reference, &trialEnd)
	if err != nil {
		return Plan{}, s, err
	}
	if s.Status == "active" || s.Status == "past_due" {
		if p, ok := m.plan(s.Plan); ok {
			return p, s, nil
		}
		return Plan{}, s, fmt.Errorf("billing: tenant %s has the plan %q, which does not exist", tenant, s.Plan)
	}
	if p, ok := m.plan(m.config.TrialPlan); ok && s.Status == "none" && time.Now().Before(trialEnd) {
		s.Plan, s.Status, s.PeriodEnd = p.ID, "trial", &trialEnd
		return p, s, nil
	}
	s.Plan = m.config.Plans[0].ID
	return m.config.Plans[0], s, nil
}

type moduleKey struct{}

// Require lets only tenants whose plan has a feature use a route. Put it after
// accounts.Require.
func Require(feature string) router.Option {
	return router.With(func(next router.Handler) router.Handler {
		return func(c *router.Context) error {
			m, p := c.Value(moduleKey{}).(*Module), accounts.From(c)
			if p == nil || p.TenantID == "" {
				return errors.New("billing: Require has to come after accounts.Require")
			}
			plan, _, err := m.Current(c, m.app.DB, p.TenantID)
			if err != nil {
				return err
			}
			if !slices.Contains(plan.Features, feature) {
				return apperr.PaymentRequired("your plan does not include this")
			}
			return next(c)
		}
	})
}

// Consume counts n uses of something in this month, or returns an error that
// tells the user that the plan does not include so many. In a transaction, the
// uses count only if it is committed.
func (m *Module) Consume(ctx context.Context, tx database.Tx, tenant, meter string, n int64) error {
	if n <= 0 {
		return errors.New("billing: the amount has to be positive")
	}
	plan, _, err := m.Current(ctx, tx, tenant)
	if err != nil {
		return err
	}
	limit := plan.Limits[meter]
	refused := apperr.PaymentRequired("your plan includes %d %s in a month", limit, meter)
	if limit >= 0 && n > limit {
		return refused
	}
	tag, err := tx.Exec(ctx, `INSERT INTO usage_counters AS u (tenant_id, meter, month, used) VALUES ($1, $2, date_trunc('month', now() AT TIME ZONE 'UTC')::date, $3)
		ON CONFLICT (tenant_id, meter, month) DO UPDATE SET used = u.used + excluded.used WHERE $4 < 0 OR u.used + excluded.used <= $4`, tenant, meter, n, limit)
	if err == nil && tag.RowsAffected() == 0 {
		err = refused
	}
	return err
}

type overview struct {
	Subscription
	Limits map[string]int64 `json:"limits"`
	Used   map[string]int64 `json:"used"`
	// Payments tells whether customers can choose a plan themselves.
	Payments bool `json:"payments"`
}

func (m *Module) show(c *router.Context, _ router.None) (out overview, err error) {
	tenant := accounts.From(c).TenantID
	p, s, err := m.Current(c, m.app.DB, tenant)
	if err != nil {
		return out, err
	}
	type row struct {
		Meter string
		Used  int64
	}
	rows, err := database.All[row](c, m.app.DB, `SELECT meter, used FROM usage_counters WHERE tenant_id = $1 AND month = date_trunc('month', now() AT TIME ZONE 'UTC')::date
		UNION ALL SELECT 'seats', (SELECT count(*) FROM memberships WHERE tenant_id = $1) + (SELECT count(*) FROM invitations WHERE tenant_id = $1 AND expires_at > now())`, tenant)
	out = overview{s, p.Limits, map[string]int64{}, m.config.Provider != nil}
	for _, r := range rows {
		out.Used[r.Meter] = r.Used
	}
	return out, err
}

type checkoutIn struct {
	Plan string `json:"plan" validate:"required"`
}

type checkoutOut struct {
	URL string `json:"url"`
}

var errByHand = apperr.Conflict("plans are changed by our staff; please contact us")

func (m *Module) checkout(c *router.Context, in checkoutIn) (out checkoutOut, err error) {
	p, ok := m.plan(in.Plan)
	if !ok {
		return out, apperr.InvalidFields(map[string]string{"plan": "does not exist"})
	}
	if m.config.Provider == nil {
		return out, errByHand
	}
	who := accounts.From(c)
	out.URL, err = m.config.Provider.Checkout(c, Checkout{who.TenantID, who.Email, p})
	return out, err
}

func (m *Module) cancel(c *router.Context, _ router.None) (router.None, error) {
	who := accounts.From(c)
	_, s, err := m.Current(c, m.app.DB, who.TenantID)
	if err != nil {
		return router.None{}, err
	}
	if s.Status != "active" && s.Status != "past_due" {
		return router.None{}, apperr.Conflict("there is no subscription to cancel")
	}
	if m.config.Provider != nil && s.reference != "" {
		if err := m.config.Provider.Cancel(c, s.reference); err != nil {
			return router.None{}, err
		}
	}
	return router.None{}, m.app.DB.InTx(c, func(tx database.Tx) error {
		// Without a period there is nothing to wait for.
		if _, err := tx.Exec(c, `UPDATE subscriptions SET cancel_at_end = true, period_end = coalesce(period_end, now()), changed_at = now() WHERE tenant_id = $1`, who.TenantID); err != nil {
			return err
		}
		return audit.Record(c, tx, "subscription.cancel", s.Plan, nil)
	})
}

func (m *Module) of(c *router.Context, in struct {
	ID string `path:"id" json:"-"`
}) (Subscription, error) {
	_, s, err := m.Current(c, m.app.DB, in.ID)
	return s, err
}

type setIn struct {
	ID        string     `path:"id" json:"-"`
	Plan      string     `json:"plan" validate:"required"`
	Status    string     `json:"status" validate:"oneof=active past_due canceled"`
	PeriodEnd *time.Time `json:"period_end"`
}

func (m *Module) set(c *router.Context, in setIn) (router.None, error) {
	return router.None{}, m.app.DB.InTx(c, func(tx database.Tx) error {
		if err := m.apply(c, tx, Change{TenantID: in.ID, Plan: in.Plan, Status: in.Status, PeriodEnd: in.PeriodEnd, At: time.Now()}); err != nil {
			return err
		}
		return audit.Record(c, tx, "subscription.set", in.ID, in)
	})
}

func (m *Module) notification(c *router.Context) error {
	changes, err := m.config.Provider.Notification(c.Request)
	if err != nil {
		return err
	}
	if err := m.app.DB.InTx(c, func(tx database.Tx) error {
		for _, ch := range changes {
			if err := m.apply(c, tx, ch); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	c.Writer.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) apply(ctx context.Context, tx database.Tx, ch Change) error {
	if _, ok := m.plan(ch.Plan); !ok {
		return apperr.InvalidFields(map[string]string{"plan": "does not exist"})
	}
	tag, err := tx.Exec(ctx, `INSERT INTO subscriptions AS s (tenant_id, plan, status, period_end, cancel_at_end, reference, reported_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id) DO UPDATE SET plan = excluded.plan, status = excluded.status, period_end = excluded.period_end, cancel_at_end = excluded.cancel_at_end,
			reference = excluded.reference, reported_at = excluded.reported_at, changed_at = now() WHERE s.reported_at IS NULL OR s.reported_at <= excluded.reported_at`,
		ch.TenantID, ch.Plan, ch.Status, ch.PeriodEnd, ch.CancelAtEnd, ch.Reference, ch.At)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return m.app.Events.Record(ctx, tx, EventChanged, Subscription{TenantID: ch.TenantID, Plan: ch.Plan, Status: ch.Status, PeriodEnd: ch.PeriodEnd, CancelAtEnd: ch.CancelAtEnd})
}

// expire ends subscriptions whose period is over: at once if they were
// canceled, otherwise after the days of grace.
func (m *Module) expire(ctx context.Context) error {
	return m.app.DB.InTx(ctx, func(tx database.Tx) error {
		type row struct {
			TenantID, Plan, Status string
			PeriodEnd              *time.Time
			CancelAtEnd            bool
		}
		rows, err := database.All[row](ctx, tx, `UPDATE subscriptions SET changed_at = now(),
				status = CASE WHEN cancel_at_end OR period_end < now() - make_interval(days => $1) THEN 'canceled' ELSE 'past_due' END
			WHERE period_end < now() AND (status = 'active' OR status = 'past_due' AND (cancel_at_end OR period_end < now() - make_interval(days => $1)))
			RETURNING tenant_id::text, plan, status, period_end, cancel_at_end`, m.config.GraceDays)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := m.app.Events.Record(ctx, tx, EventChanged, Subscription{TenantID: r.TenantID, Plan: r.Plan, Status: r.Status, PeriodEnd: r.PeriodEnd, CancelAtEnd: r.CancelAtEnd}); err != nil {
				return err
			}
		}
		return nil
	})
}
