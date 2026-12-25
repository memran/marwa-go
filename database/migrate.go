package database

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Source has the migrations of one module: files NAME.sql, applied in the
// order of their names. Applied files must not change; to undo something, add
// another migration.
type Source struct {
	Module string
	Files  fs.FS
}

// Migration is one file.
type Migration struct {
	Module, Name string
	AppliedAt    *time.Time // nil: pending
	sql, sum     string
}

// migrationLock serializes the migrations of concurrent instances.
const migrationLock = 7304211902

const migrationTable = `CREATE TABLE IF NOT EXISTS marwa_migrations (
	module text NOT NULL, name text NOT NULL, checksum text NOT NULL,
	applied_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (module, name))`

// Migrations lists all migrations in the order in which they apply.
func Migrations(ctx context.Context, q Querier, sources []Source) ([]Migration, error) {
	type row struct {
		Module, Name, Checksum string
		AppliedAt              time.Time
	}
	applied := map[[2]string]row{}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('marwa_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		rows, err := All[row](ctx, q, `SELECT module, name, checksum, applied_at FROM marwa_migrations`)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			applied[[2]string{r.Module, r.Name}] = r
		}
	}
	var list []Migration
	for _, s := range sources {
		var files []string
		err := fs.WalkDir(s.Files, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && path.Ext(p) == ".sql" {
				files = append(files, p)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, file := range files { // WalkDir sorts them
			b, err := fs.ReadFile(s.Files, file)
			if err != nil {
				return nil, err
			}
			// Git may have changed the line ends.
			sql := strings.ReplaceAll(string(b), "\r\n", "\n")
			sum := sha256.Sum256([]byte(sql))
			m := Migration{Module: s.Module, Name: strings.TrimSuffix(path.Base(file), ".sql"), sql: sql, sum: hex.EncodeToString(sum[:])}
			if r, ok := applied[[2]string{m.Module, m.Name}]; ok {
				if r.Checksum != m.sum {
					return nil, fmt.Errorf("migration %s/%s has changed after it was applied; add a new one instead", m.Module, m.Name)
				}
				m.AppliedAt = &r.AppliedAt
			}
			list = append(list, m)
		}
	}
	return list, nil
}

// Migrate applies what is pending, each file in a transaction of its own, and
// returns it.
func (db *DB) Migrate(ctx context.Context, sources []Source) (applied []Migration, err error) {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(migrationLock)); err != nil {
		return nil, err
	}
	defer func() {
		_, e := conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(migrationLock))
		err = errors.Join(err, e)
	}()
	if _, err := conn.Exec(ctx, migrationTable); err != nil {
		return nil, err
	}
	list, err := Migrations(ctx, conn, sources)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		if m.AppliedAt != nil {
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx Tx) error {
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO marwa_migrations (module, name, checksum) VALUES ($1, $2, $3)`, m.Module, m.Name, m.sum)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("migration %s/%s: %w", m.Module, m.Name, err)
		}
		applied = append(applied, m)
	}
	return applied, nil
}
