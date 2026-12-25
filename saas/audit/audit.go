// Package audit records who changed what. Record it in the transaction that
// makes the change, so that neither exists without the other.
package audit

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"time"

	"github.com/memran/marwa-go/app"
	"github.com/memran/marwa-go/database"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Actor is who does something.
type Actor struct {
	Name     string // such as an email address
	ID       string
	TenantID string // empty: none
	IP       string
}

type key struct{}

// WithActor attaches an actor to a context.
func WithActor(ctx context.Context, a Actor) context.Context { return context.WithValue(ctx, key{}, a) }

// Record writes an entry. The actor comes from the context; without one it is
// the system. details may be nil and must not have secrets.
func Record(ctx context.Context, q database.Querier, action, object string, details any) error {
	a, ok := ctx.Value(key{}).(Actor)
	if !ok {
		a.Name = "system"
	}
	return RecordAs(ctx, q, a, action, object, details)
}

// RecordAs writes an entry for a given actor.
func RecordAs(ctx context.Context, q database.Querier, a Actor, action, object string, details any) error {
	var b []byte
	if details != nil {
		var err error
		if b, err = json.Marshal(details); err != nil {
			return err
		}
	}
	_, err := q.Exec(ctx, `INSERT INTO audit_log (tenant_id, actor, actor_id, ip, action, object, details) VALUES (nullif($1, '')::uuid, $2, $3, $4, $5, $6, $7)`,
		a.TenantID, a.Name, a.ID, a.IP, action, object, b)
	return err
}

// Entry is one record.
type Entry struct {
	ID      int64           `json:"id"`
	At      time.Time       `json:"at"`
	Actor   string          `json:"actor"`
	IP      string          `json:"ip"`
	Action  string          `json:"action"`
	Object  string          `json:"object"`
	Details json.RawMessage `json:"details,omitempty"`
}

// List returns the entries of a tenant before an ID (0: the newest).
func List(ctx context.Context, q database.Querier, tenant string, before int64, limit int) ([]Entry, error) {
	return database.All[Entry](ctx, q, `SELECT id, at, actor, ip, action, object, details FROM audit_log
		WHERE tenant_id = $1 AND ($2 = 0 OR id < $2) ORDER BY id DESC LIMIT $3`, tenant, before, limit)
}

// Module keeps the log.
type Module struct {
	config struct {
		Days int `env:"AUDIT_RETENTION_DAYS" default:"365"`
	}
}

// New creates the module.
func New() *Module { return &Module{} }

func (*Module) Name() string      { return "audit" }
func (*Module) Migrations() fs.FS { return migrations }
func (m *Module) Register(a *app.App) error {
	if err := a.LoadConfig(&m.config); err != nil {
		return err
	}
	return a.Scheduler.Add("audit.clean", "17 3 * * *", func(ctx context.Context) error {
		_, err := a.DB.Exec(ctx, `DELETE FROM audit_log WHERE at < now() - make_interval(days => $1)`, m.config.Days)
		return err
	})
}
