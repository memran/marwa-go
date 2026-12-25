// Package webhooks tells the systems of customers about events. Requests are
// signed as described on standardwebhooks.com, so customers can check them
// with existing libraries. A delivery is repeated for about a day and can
// arrive twice; the Webhook-Id header identifies it.
package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/events"
	"github.com/memran/marwa-go/queue"
	"github.com/memran/marwa-go/router"
	"github.com/memran/marwa-go/saas/accounts"
	"github.com/memran/marwa-go/saas/audit"
	"github.com/memran/marwa-go/security"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Module is the module and the service.
type Module struct {
	config struct {
		Private bool `env:"WEBHOOKS_ALLOW_PRIVATE" about:"allow addresses in private networks, for development"`
		Days    int  `env:"WEBHOOKS_RETENTION_DAYS" default:"30"`
	}
	app  *app.App
	http *http.Client
}

// New creates the module.
func New() *Module { return &Module{} }

func (*Module) Name() string        { return "webhooks" }
func (*Module) DependsOn() []string { return []string{"accounts"} }
func (*Module) Migrations() fs.FS   { return migrations }

const jobDeliver = "webhooks.deliver"

func (m *Module) Register(a *app.App) error {
	if err := a.LoadConfig(&m.config); err != nil {
		return err
	}
	m.app, m.http = a, security.PublicClient(10*time.Second, m.config.Private)
	app.Provide(a, m)
	app.Use[*accounts.Module](a).Define(accounts.Permission{Name: "webhooks.write", About: "Manage webhooks", Roles: []string{accounts.Admin}})
	queue.Handle(a.Queue, jobDeliver, queue.Options{MaxAttempts: 14, Timeout: 20 * time.Second}, m.deliver)
	for _, name := range []string{accounts.EventMemberJoined, accounts.EventMemberRemoved} {
		events.OnDurable(a.Events, name, "webhooks", func(ctx context.Context, e accounts.TenantEvent) error {
			return m.Emit(ctx, nil, e.TenantID, name, e)
		})
	}
	g := a.Router.Group("/api/v1", accounts.Require("webhooks.write"), router.Tag("webhooks"))
	router.Handle(g, "GET /webhooks", m.list, router.Summary("List the webhooks"))
	router.Handle(g, "POST /webhooks", m.create, router.Status(201), router.Summary("Create a webhook"))
	router.Handle(g, "DELETE /webhooks/{id}", m.remove, router.Summary("Delete a webhook"))
	router.Handle(g, "GET /webhooks/{id}/deliveries", m.deliveries, router.Summary("List the last deliveries"))
	return a.Scheduler.Add("webhooks.clean", "47 3 * * *", func(ctx context.Context) error {
		_, err := a.DB.Exec(ctx, `DELETE FROM webhook_deliveries WHERE created_at < now() - make_interval(days => $1)`, m.config.Days)
		return err
	})
}

// Emit sends an event to the webhooks of a tenant once tx is committed. tx may
// be nil.
func (m *Module) Emit(ctx context.Context, tx database.Tx, tenant, event string, data any) error {
	if tx == nil {
		return m.app.DB.InTx(ctx, func(tx database.Tx) error { return m.Emit(ctx, tx, tenant, event, data) })
	}
	payload, err := json.Marshal(map[string]any{"type": event, "timestamp": time.Now().UTC(), "data": data})
	if err != nil {
		return err
	}
	type hook struct{ ID string }
	hooks, err := database.All[hook](ctx, tx, `SELECT id::text FROM webhooks WHERE tenant_id = $1 AND disabled_at IS NULL AND (events = '{}' OR $2 = ANY(events))`, tenant, event)
	if err != nil {
		return err
	}
	for _, h := range hooks {
		id := accounts.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event, payload) VALUES ($1, $2, $3, $4)`, id, h.ID, event, string(payload)); err != nil {
			return err
		}
		if err := m.app.Queue.EnqueueTx(ctx, tx, jobDeliver, id); err != nil {
			return err
		}
	}
	return nil
}

const secretPrefix = "whsec_"

// Sign returns the signature of a delivery.
func Sign(secret, id string, at time.Time, payload []byte) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, secretPrefix))
	if err != nil {
		return "", err
	}
	h := hmac.New(sha256.New, key)
	fmt.Fprintf(h, "%s.%d.%s", id, at.Unix(), payload)
	return "v1," + base64.StdEncoding.EncodeToString(h.Sum(nil)), nil
}

func (m *Module) deliver(ctx context.Context, id string) error {
	var hook, url, payload string
	var sealed []byte
	err := m.app.DB.QueryRow(ctx, `UPDATE webhook_deliveries d SET attempts = attempts + 1 FROM webhooks w WHERE w.id = d.webhook_id AND d.id = $1 AND w.disabled_at IS NULL AND d.delivered_at IS NULL
		RETURNING w.id, w.url, w.secret, d.payload`, id).Scan(&hook, &url, &sealed, &payload)
	if database.IsNoRows(err) {
		return nil // deleted, disabled or done
	}
	if err != nil {
		return err
	}
	secret, err := m.app.Sealer.Open(sealed, "webhook/"+hook)
	if err != nil {
		return err
	}
	now := time.Now()
	signature, err := Sign(secret, id, now, []byte(payload))
	if err != nil {
		return queue.Permanent(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader([]byte(payload)))
	if err != nil {
		return queue.Permanent(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", m.app.Config.Name+"-webhooks")
	req.Header.Set("Webhook-Id", id)
	req.Header.Set("Webhook-Timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("Webhook-Signature", signature)
	resp, err := m.http.Do(req)
	result := ""
	if err != nil {
		result = err.Error()
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // so that the connection can be used again
		resp.Body.Close()
		if result = resp.Status; resp.StatusCode/100 != 2 {
			err = fmt.Errorf("the receiver answered %s", resp.Status)
		}
	}
	ctx = context.WithoutCancel(ctx)
	if _, e := m.app.DB.Exec(ctx, `UPDATE webhook_deliveries SET result = $2, delivered_at = CASE WHEN $3 THEN now() END WHERE id = $1`, id, strings.ToValidUTF8(result, "?"), err == nil); e != nil {
		return e
	}
	if resp != nil && resp.StatusCode == http.StatusGone { // the receiver wants no more
		_, err = m.app.DB.Exec(ctx, `UPDATE webhooks SET disabled_at = now() WHERE id = $1`, hook)
	}
	return err
}

// Webhook is an address of a customer.
type Webhook struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	Disabled  bool      `json:"disabled"`
	CreatedAt time.Time `json:"created_at"`
}

const columns = `id::text, url, events, disabled_at IS NOT NULL AS disabled, created_at`

func (m *Module) list(c *router.Context, _ router.None) ([]Webhook, error) {
	return database.All[Webhook](c, m.app.DB, `SELECT `+columns+` FROM webhooks WHERE tenant_id = $1 ORDER BY id`, accounts.From(c).TenantID)
}

type createIn struct {
	URL    string   `json:"url" validate:"required,max=2000"`
	Events []string `json:"events"` // empty: all
}

type createOut struct {
	Webhook
	Secret string `json:"secret"` // shown only now
}

const maxWebhooks = 20 // of a tenant

func (m *Module) create(c *router.Context, in createIn) (out createOut, err error) {
	if err := security.CheckURL(in.URL); err != nil {
		return out, err
	}
	if in.Events == nil {
		in.Events = []string{}
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	id, tenant := accounts.NewID(), accounts.From(c).TenantID
	out.Secret = secretPrefix + base64.StdEncoding.EncodeToString(key)
	err = m.app.DB.InTx(c, func(tx database.Tx) (err error) {
		var n int
		if err := tx.QueryRow(c, `SELECT count(*) FROM webhooks WHERE tenant_id = $1`, tenant).Scan(&n); err != nil {
			return err
		}
		if n >= maxWebhooks {
			return apperr.Conflict("an organization can have %d webhooks", maxWebhooks)
		}
		if out.Webhook, err = database.One[Webhook](c, tx, `INSERT INTO webhooks (id, tenant_id, url, events, secret) VALUES ($1, $2, $3, $4, $5) RETURNING `+columns,
			id, tenant, in.URL, in.Events, m.app.Sealer.Seal(out.Secret, "webhook/"+id)); err != nil {
			return err
		}
		return audit.Record(c, tx, "webhook.create", in.URL, in)
	})
	return out, err
}

type idIn struct {
	ID string `path:"id" json:"-"`
}

func (m *Module) remove(c *router.Context, in idIn) (router.None, error) {
	return router.None{}, m.app.DB.InTx(c, func(tx database.Tx) error {
		var url string
		if err := tx.QueryRow(c, `DELETE FROM webhooks WHERE id = $1 AND tenant_id = $2 RETURNING url`, in.ID, accounts.From(c).TenantID).Scan(&url); err != nil {
			return err
		}
		return audit.Record(c, tx, "webhook.delete", url, nil)
	})
}

// Delivery is one event for one webhook.
type Delivery struct {
	ID          string     `json:"id"`
	Event       string     `json:"event"`
	Attempts    int        `json:"attempts"`
	Result      string     `json:"result"`
	CreatedAt   time.Time  `json:"created_at"`
	DeliveredAt *time.Time `json:"delivered_at"`
}

func (m *Module) deliveries(c *router.Context, in idIn) ([]Delivery, error) {
	return database.All[Delivery](c, m.app.DB, `SELECT d.id::text, d.event, d.attempts, d.result, d.created_at, d.delivered_at FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id
		WHERE w.id = $1 AND w.tenant_id = $2 ORDER BY d.id DESC LIMIT 100`, in.ID, accounts.From(c).TenantID)
}
