// Package database connects to PostgreSQL, runs transactions and migrates
// schemas.
package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/memran/marwa-go/apperr"
)

// Tx is a transaction.
type Tx = pgx.Tx

// Querier is what DB and Tx have in common.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB is a pool of connections.
type DB struct{ *pgxpool.Pool }

// Options configure a pool.
type Options struct {
	URL      string
	MaxConns int32           // 0: the default of pgx
	Name     string          // shown by PostgreSQL in pg_stat_activity
	Tracer   pgx.QueryTracer // may be nil
	// Wait is how long to wait for a server that is still starting.
	Wait time.Duration
}

// Open connects and makes sure that the server answers.
func Open(ctx context.Context, o Options) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(o.URL)
	if err != nil {
		return nil, errors.New("database: the URL is not valid") // the details could have the password
	}
	if o.MaxConns > 0 {
		cfg.MaxConns = o.MaxConns
	}
	if o.Name != "" && cfg.ConnConfig.RuntimeParams["application_name"] == "" {
		cfg.ConnConfig.RuntimeParams["application_name"] = o.Name
	}
	cfg.ConnConfig.Tracer = o.Tracer
	// Times are in UTC wherever the server is.
	cfg.AfterConnect = func(_ context.Context, c *pgx.Conn) error {
		c.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	for end := time.Now().Add(o.Wait); ; {
		if err = pool.Ping(ctx); err == nil {
			return &DB{pool}, nil
		}
		if ctx.Err() != nil || !time.Now().Before(end) {
			pool.Close()
			return nil, fmt.Errorf("database: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

const txAttempts = 4

// InTx runs f in a transaction, which is committed if f returns nil. After a
// deadlock or a serialization failure it runs f again, so f must not have
// effects outside of the transaction.
func (db *DB) InTx(ctx context.Context, f func(tx Tx) error) error {
	return db.InTxOptions(ctx, pgx.TxOptions{}, f)
}

// InTxOptions is InTx with an isolation level or read only.
func (db *DB) InTxOptions(ctx context.Context, o pgx.TxOptions, f func(tx Tx) error) error {
	for attempt := 1; ; attempt++ {
		err := pgx.BeginTxFunc(ctx, db.Pool, o, f)
		if code := Code(err); code != "40001" && code != "40P01" || attempt == txAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt*attempt) * 10 * time.Millisecond):
		}
	}
}

// All collects the rows of a query into structs, by the names of the columns
// (or "db" tags). The list is never nil.
func All[T any](ctx context.Context, q Querier, sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[T])
	if list == nil {
		list = []T{}
	}
	return list, err
}

// One returns the first row of a query as a struct, or pgx.ErrNoRows.
func One[T any](ctx context.Context, q Querier, sql string, args ...any) (T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		var none T
		return none, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByName[T])
}

// Code returns the SQLSTATE of an error, or "".
func Code(err error) string {
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pg.Code
	}
	return ""
}

// IsNoRows reports that a query found nothing.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// IsUnique reports a violation of a unique constraint.
func IsUnique(err error) bool { return Code(err) == "23505" }

// Explain turns errors that the caller of an API has caused into apperr
// errors. Others come back as they are.
func Explain(err error) error {
	if _, ok := errors.AsType[*apperr.Error](err); ok || err == nil {
		return err
	}
	if IsNoRows(err) {
		return apperr.NotFound("there is no such object")
	}
	switch code := Code(err); {
	case code == "23505":
		return apperr.Conflict("this exists already")
	case code == "23503":
		return apperr.Conflict("this refers to something that does not exist, or is still in use")
	case code == "23514" || code == "23502" || strings.HasPrefix(code, "22"):
		return apperr.Invalid("a value is not acceptable")
	}
	return err
}
