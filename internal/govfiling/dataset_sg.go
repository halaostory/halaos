package govfiling

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/halaostory/halaos/internal/store"
)

// buildSG fills the CPF monthly contribution and IRAS IR8A datasets from
// Singapore payroll (CPF columns on payroll_items).
func buildSG(ctx context.Context, q *store.Queries, companyID int64, spec FormSpec, p Period, ds *Dataset) error {
	var from, to time.Time
	if spec.Code == "cpf_contribution" {
		ds.Period = fmt.Sprintf("%04d-%02d", p.Year, p.Month)
		from = time.Date(p.Year, time.Month(p.Month), 1, 0, 0, 0, 0, time.UTC)
		to = from.AddDate(0, 1, -1)
	} else {
		ds.Period = strconv.Itoa(p.Year)
		from = time.Date(p.Year, 1, 1, 0, 0, 0, 0, time.UTC)
		to = time.Date(p.Year, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	rows, err := q.SGPayrollTotalsForPeriod(ctx, store.SGPayrollTotalsForPeriodParams{CompanyID: companyID, PeriodEnd: from, PeriodEnd_2: to})
	if err != nil {
		return err
	}
	ds.MemberIDLabel = "NRIC/FIN"
	f := numF
	for _, r := range rows {
		name := r.LastName + ", " + r.FirstName
		if spec.Code == "cpf_contribution" {
			ds.Columns = []string{"ordinary_wages", "additional_wages", "cpf_employee", "cpf_employer", "cpf_total", "sdl", "shg"}
			ds.FieldColumns = []string{"residency", "shg_fund"}
			ee, er := f(r.CpfEe), f(r.CpfEr)
			fund := r.SgShg
			if f(r.Shg) == 0 {
				fund = ""
			}
			ds.Lines = append(ds.Lines, Line{EmployeeNo: r.EmployeeNo, Name: name, MemberID: r.NricFin,
				Amounts: map[string]float64{
					"ordinary_wages": r2(f(r.OrdinaryWages)), "additional_wages": r2(f(r.AdditionalWages)),
					"cpf_employee": r2(ee), "cpf_employer": r2(er), "cpf_total": r2(ee + er), "sdl": r2(f(r.Sdl)), "shg": r2(f(r.Shg)),
				},
				Fields: map[string]string{"residency": r.SgResidency, "shg_fund": fund}})
			continue
		}
		ds.Columns = []string{"gross_salary", "bonus", "cpf_employee", "donations"}
		ds.FieldColumns = []string{"date_of_birth", "gender", "nationality", "date_of_commencement", "date_of_cessation", "designation"}
		dob, cessation := "", ""
		if r.BirthDate.Valid {
			dob = r.BirthDate.Time.Format("2006-01-02")
		}
		if r.SeparationDate.Valid && !r.SeparationDate.Time.Before(from) && !r.SeparationDate.Time.After(to) {
			cessation = r.SeparationDate.Time.Format("2006-01-02")
		}
		ds.Lines = append(ds.Lines, Line{EmployeeNo: r.EmployeeNo, Name: name, MemberID: r.NricFin,
			Amounts: map[string]float64{
				"gross_salary": r2(f(r.OrdinaryWages)), "bonus": r2(f(r.AdditionalWages)),
				"cpf_employee": r2(f(r.CpfEe)), "donations": r2(f(r.Shg)),
			},
			Fields: map[string]string{"date_of_birth": dob, "gender": r.Gender, "nationality": r.Nationality,
				"date_of_commencement": r.HireDate.Format("2006-01-02"), "date_of_cessation": cessation,
				"designation": r.Designation, "residency": r.SgResidency, "shg_fund": r.SgShg,
				"address_line1": r.AddressLine1, "address_line2": r.AddressLine2, "postal_code": r.PostalCode}})
	}
	return nil
}

func numF(n pgtype.Numeric) float64 {
	v, err := n.Float64Value()
	if err != nil || !v.Valid {
		return 0
	}
	return v.Float64
}
