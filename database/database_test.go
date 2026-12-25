package database_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/memran/marwa-go/apperr"
	"github.com/memran/marwa-go/database"
	"github.com/memran/marwa-go/testkit"
)

func TestDatabase(t *testing.T) {
	ctx := t.Context()
	db, err := database.Open(ctx, database.Options{URL: testkit.Database(t), Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, `CREATE TABLE n (id int PRIMARY KEY, v int NOT NULL CHECK (v >= 0)); INSERT INTO n VALUES (1, 0), (2, 0)`); err != nil {
		t.Fatal(err)
	}
	var now time.Time
	if err := db.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil || now.Location() != time.UTC {
		t.Error(now, err)
	}

	// Transactions that lock rows in opposite orders deadlock, and are repeated.
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, order := range [][2]int{{1, 2}, {2, 1}} {
		wg.Go(func() {
			<-start
			if err := db.InTx(ctx, func(tx database.Tx) error {
				for _, id := range order {
					if _, err := tx.Exec(ctx, `UPDATE n SET v = v + 1 WHERE id = $1`, id); err != nil {
						return err
					}
					time.Sleep(50 * time.Millisecond)
				}
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	type row struct{ ID, V int }
	list, err := database.All[row](ctx, db, `SELECT id, v FROM n ORDER BY id`)
	if err != nil || len(list) != 2 || list[0].V != 2 || list[1].V != 2 {
		t.Error(list, err)
	}

	for sql, want := range map[string]int{`INSERT INTO n VALUES (1, 1)`: 409, `INSERT INTO n VALUES (3, -1)`: 400, `SELECT 'x'::uuid`: 400} {
		_, err := db.Exec(ctx, sql)
		if e, ok := errors.AsType[*apperr.Error](database.Explain(err)); !ok || e.Status != want {
			t.Error(sql, err)
		}
	}
	if _, err := db.Exec(ctx, `SELECT * FROM missing`); database.Explain(err) != err {
		t.Error("a mistake in the program is shown to users")
	}
	if _, err := database.One[row](ctx, db, `SELECT id, v FROM n WHERE id = 9`); !database.IsNoRows(err) {
		t.Error(err)
	}
}
