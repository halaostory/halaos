package payroll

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

// TestSGPayrollRun runs a monthly Singapore payroll through the real
// calculator and database: citizen, SPR in the first year and foreigner.
func TestSGPayrollRun(t *testing.T) {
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
	q := store.New(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var cid int64
	must(pool.QueryRow(ctx, `INSERT INTO companies (name, country, currency, pay_frequency) VALUES ($1, 'SGP', 'SGD', 'monthly') RETURNING id`,
		fmt.Sprint("SG Co ", time.Now().UnixNano())).Scan(&cid))
	defer pool.Exec(ctx, `DELETE FROM companies WHERE id = $1`, cid)                                                                 //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM employees WHERE company_id = $1`, cid)                                                         //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM employee_profiles WHERE employee_id IN (SELECT id FROM employees WHERE company_id = $1)`, cid) //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM employee_salaries WHERE company_id = $1`, cid)                                                 //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM payroll_cycles WHERE company_id = $1`, cid)                                                    //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM payroll_runs WHERE company_id = $1`, cid)                                                      //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM payroll_items WHERE run_id IN (SELECT id FROM payroll_runs WHERE company_id = $1)`, cid)       //nolint:errcheck
	defer pool.Exec(ctx, `DELETE FROM payslips WHERE company_id = $1`, cid)                                                          //nolint:errcheck

	emp := func(no, residency string, prSince any, shg string, salary float64) int64 {
		var id int64
		must(pool.QueryRow(ctx, `INSERT INTO employees (company_id, employee_no, first_name, last_name, hire_date, birth_date, status)
			VALUES ($1, $2, 'A', $2, '2024-01-01', '1990-05-05', 'active') RETURNING id`, cid, no).Scan(&id))
		_, err := pool.Exec(ctx, `INSERT INTO employee_profiles (employee_id, nric_fin, sg_residency, sg_pr_since, sg_shg) VALUES ($1, 'S1234567D', $2, $3, $4)`, id, residency, prSince, shg)
		must(err)
		_, err = pool.Exec(ctx, `INSERT INTO employee_salaries (company_id, employee_id, basic_salary, effective_from) VALUES ($1, $2, $3, '2024-01-01')`, cid, id, salary)
		must(err)
		return id
	}
	cit := emp("CIT", "citizen", nil, "cdac", 5000)
	spr := emp("SPR", "spr", "2026-06-01", "none", 5000)
	fgn := emp("FGN", "foreigner", nil, "none", 5000)

	var cy, run int64
	must(pool.QueryRow(ctx, `INSERT INTO payroll_cycles (company_id, name, period_start, period_end, pay_date, cycle_type, status)
		VALUES ($1, 'Nov 2026', '2026-11-01', '2026-11-30', '2026-11-30', 'regular', 'draft') RETURNING id`, cid).Scan(&cy))
	must(pool.QueryRow(ctx, `INSERT INTO payroll_runs (company_id, cycle_id, status, total_employees) VALUES ($1, $2, 'pending', 0) RETURNING id`, cid, cy).Scan(&run))

	calc := NewCalculator(q, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	must(calc.RunPayroll(ctx, run, cid))

	items, err := q.ListPayrollItems(ctx, run)
	must(err)
	got := map[int64]store.ListPayrollItemsRow{}
	for _, it := range items {
		got[it.EmployeeID] = it
	}
	check := func(name string, it store.ListPayrollItemsRow, gross, ee, er, sdl, shg float64) {
		t.Helper()
		g := []float64{numericToFloat(it.GrossPay), numericToFloat(it.CpfEe), numericToFloat(it.CpfEr), numericToFloat(it.Sdl), numericToFloat(it.Shg)}
		w := []float64{gross, ee, er, sdl, shg}
		for i := range g {
			if g[i] != w[i] {
				t.Errorf("%s: got gross/ee/er/sdl/shg %v, want %v", name, g, w)
				return
			}
		}
		if want := gross - ee - shg; numericToFloat(it.NetPay) != want {
			t.Errorf("%s: net %v, want %v", name, numericToFloat(it.NetPay), want)
		}
	}
	check("citizen", got[cit], 5000, 1000, 850, 11.25, 1.5)
	check("spr year 1", got[spr], 5000, 250, 200, 11.25, 0)
	check("foreigner", got[fgn], 5000, 0, 0, 11.25, 0)
}
