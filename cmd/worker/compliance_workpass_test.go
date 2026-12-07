package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/halaostory/halaos/internal/store"
)

func TestWorkPassSeverity(t *testing.T) {
	for days, want := range map[int]string{-3: "critical", 0: "critical", 20: "high", 45: "medium", 85: "low"} {
		if got := workPassSeverity(days); got != want {
			t.Errorf("%d days: got %s want %s", days, got, want)
		}
	}
}

func TestCheckExpiringWorkPasses(t *testing.T) {
	dsn := os.Getenv("HALAOS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("HALAOS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var cid int64
	if err := pool.QueryRow(ctx, `INSERT INTO companies (name, country, currency, pay_frequency) VALUES ($1, 'SGP', 'SGD', 'monthly') RETURNING id`,
		fmt.Sprint("WP Co ", time.Now().UnixNano())).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM companies WHERE id = $1`, cid)                                                                 //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM employees WHERE company_id = $1`, cid)                                                         //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM employee_profiles WHERE employee_id IN (SELECT id FROM employees WHERE company_id = $1)`, cid) //nolint:errcheck

	emp := func(no, status, pass string, expiresIn int) {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO employees (company_id, employee_no, first_name, last_name, hire_date, status)
			VALUES ($1, $2, 'A', $2, '2024-01-01', $3) RETURNING id`, cid, no, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO employee_profiles (employee_id, sg_residency, sg_pass_type, sg_pass_expiry)
			VALUES ($1, 'foreigner', $2, CURRENT_DATE + $3::int)`, id, pass, expiresIn); err != nil {
			t.Fatal(err)
		}
	}
	emp("EP1", "active", "ep", 20)    // high
	emp("SP1", "active", "spass", -2) // expired: critical
	emp("WP1", "active", "wp", 200)   // too far out
	emp("EP2", "separated", "ep", 5)  // left: ignored

	got := checkExpiringWorkPasses(ctx, store.New(pool), cid, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if len(got) != 2 {
		t.Fatalf("want 2 alerts, got %d: %+v", len(got), got)
	}
	// Ordered by expiry: the expired S Pass first.
	if got[0].severity != "critical" || got[0].title != "S Pass expiring: A SP1" || got[1].severity != "high" {
		t.Errorf("unexpected alerts: %+v", got)
	}
}
