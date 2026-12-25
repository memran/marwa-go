package queue

import (
	"context"
	"embed"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/memran/marwa-go/database"
)

// Migrations create the table of Postgres.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// Postgres keeps jobs in a table.
type Postgres struct{ DB *database.DB }

func (p Postgres) Push(ctx context.Context, tx pgx.Tx, j Job) error {
	var q database.Querier = p.DB
	if tx != nil {
		q = tx
	}
	_, err := q.Exec(ctx, `INSERT INTO marwa_jobs (kind, payload, max_attempts, run_at, unique_key) VALUES ($1, $2, $3, $4, nullif($5, ''))
		ON CONFLICT (unique_key) WHERE dead_at IS NULL DO NOTHING`, j.Kind, j.Payload, j.MaxAttempts, j.RunAt, j.UniqueKey)
	return err
}

const jobColumns = `j.id, j.kind, j.payload, j.attempt, j.max_attempts, j.run_at, coalesce(j.unique_key, '') AS unique_key, coalesce(j.last_error, '') AS last_error, j.dead_at, j.created_at`

func (p Postgres) Fetch(ctx context.Context, kinds []string, n int, lease time.Duration) ([]Job, error) {
	return database.All[Job](ctx, p.DB, `WITH next AS MATERIALIZED (
			SELECT id FROM marwa_jobs WHERE dead_at IS NULL AND run_at <= now() AND kind = ANY($1) ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
		UPDATE marwa_jobs j SET attempt = attempt + 1, run_at = now() + $3::interval FROM next WHERE j.id = next.id RETURNING `+jobColumns, kinds, n, lease)
}

func (p Postgres) Extend(ctx context.Context, j Job, lease time.Duration) error {
	_, err := p.DB.Exec(ctx, `UPDATE marwa_jobs SET run_at = now() + $3::interval WHERE id = $1 AND attempt = $2 AND dead_at IS NULL`, j.ID, j.Attempt, lease)
	return err
}

func (p Postgres) Done(ctx context.Context, j Job) error {
	_, err := p.DB.Exec(ctx, `DELETE FROM marwa_jobs WHERE id = $1 AND attempt = $2`, j.ID, j.Attempt)
	return err
}

func (p Postgres) Retry(ctx context.Context, j Job, at time.Time, reason string) error {
	_, err := p.DB.Exec(ctx, `UPDATE marwa_jobs SET run_at = $3, last_error = $4 WHERE id = $1 AND attempt = $2`, j.ID, j.Attempt, at, reason)
	return err
}

func (p Postgres) Bury(ctx context.Context, j Job, reason string) error {
	_, err := p.DB.Exec(ctx, `UPDATE marwa_jobs SET dead_at = now(), last_error = $3 WHERE id = $1 AND attempt = $2`, j.ID, j.Attempt, reason)
	return err
}

func (p Postgres) Dead(ctx context.Context, limit int) ([]Job, error) {
	return database.All[Job](ctx, p.DB, `SELECT `+jobColumns+` FROM marwa_jobs j WHERE dead_at IS NOT NULL ORDER BY dead_at DESC LIMIT $1`, limit)
}

func (p Postgres) Revive(ctx context.Context, id int64) (bool, error) {
	tag, err := p.DB.Exec(ctx, `UPDATE marwa_jobs SET dead_at = NULL, attempt = 0, run_at = now() WHERE id = $1 AND dead_at IS NOT NULL`, id)
	return tag.RowsAffected() > 0, err
}

func (p Postgres) Stats(ctx context.Context) (s Stats, err error) {
	var lag float64
	err = p.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE dead_at IS NULL), count(*) FILTER (WHERE dead_at IS NOT NULL),
		coalesce(extract(epoch FROM now() - min(run_at) FILTER (WHERE dead_at IS NULL AND run_at <= now())), 0)::float8 FROM marwa_jobs`).Scan(&s.Waiting, &s.Dead, &lag)
	s.Lag = time.Duration(lag * float64(time.Second))
	return s, err
}
