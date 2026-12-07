package payroll

import (
	"context"
	"time"

	"github.com/halaostory/halaos/internal/store"
)

// computePaySG calculates pay under the Employment Act.
// Overtime is 1.5x the hourly basic rate, where hourly rate =
// (12 x monthly basic) / (52 x 44); working on a public holiday earns an
// extra day's pay. No night differential.
func (calc *Calculator) computePaySG(pd *EmployeePayData, workingDaysInPeriod int, frac float64) {
	periodSalary := pd.BasicSalary * frac
	dailyRate := periodSalary / float64(workingDaysInPeriod)
	hourlyRate := dailyRate / 8.0
	otRate := 12 * pd.BasicSalary / (52 * 44)

	pd.BasicPay = dailyRate * pd.DaysWorked
	otHours := pd.OTRegular + pd.OTRestDay + pd.OTHoliday + pd.OTSpecialHoliday
	if otHours == 0 {
		otHours = pd.OvertimeHours
	}
	pd.OvertimePay = otRate * 1.5 * otHours
	pd.NightDiff = 0
	pd.HolidayPay = dailyRate * float64(pd.RegularHolidayDays+pd.SpecialHolidayDays)

	pd.LateDeduction = (float64(pd.LateMinutes) / 60.0) * hourlyRate
	pd.UndertimeDeduction = (float64(pd.UndertimeMinutes) / 60.0) * hourlyRate
	pd.LeaveDeduction = dailyRate * pd.UnpaidLeaveDays

	pd.GrossPay = pd.BasicPay + pd.OvertimePay + pd.HolidayPay -
		pd.LateDeduction - pd.UndertimeDeduction - pd.LeaveDeduction
	if pd.GrossPay < 0 {
		pd.GrossPay = 0
	}
	pd.BasicPay = round2(pd.BasicPay)
	pd.OvertimePay = round2(pd.OvertimePay)
	pd.HolidayPay = round2(pd.HolidayPay)
	pd.LateDeduction = round2(pd.LateDeduction)
	pd.UndertimeDeduction = round2(pd.UndertimeDeduction)
	pd.LeaveDeduction = round2(pd.LeaveDeduction)
	pd.GrossPay = round2(pd.GrossPay)
}

// computeContributionsSG works out CPF, SDL and SHG for the month the
// period ends in. CPF is a monthly contribution, so when a company pays more
// often than monthly, earlier runs in the same month are added back in and
// what they already deducted is subtracted. bonus is an additional wage.
func (calc *Calculator) computeContributionsSG(ctx context.Context, pd *EmployeePayData, emp store.Employee, companyID, cycleID int64, periodEnd time.Time, bonus float64) {
	se := SGEmployee{}
	if emp.BirthDate.Valid {
		b := emp.BirthDate.Time
		se.BirthDate = &b
	}
	if p, err := calc.queries.GetEmployeeProfile(ctx, store.GetEmployeeProfileParams{EmployeeID: emp.ID, CompanyID: companyID}); err == nil {
		if p.SgResidency != nil {
			se.Residency = *p.SgResidency
		}
		if p.SgPrSince.Valid {
			t := p.SgPrSince.Time
			se.PRSince = &t
		}
		if p.SgShg != nil {
			se.SHG = *p.SgShg
		}
	}
	if se.Residency == "" {
		// Treated as a citizen until HR records residency; flagged for review.
		pd.Breakdown["sg_profile_missing"] = true
	}
	if se.BirthDate == nil && se.Residency != "foreigner" {
		pd.Breakdown["sg_birth_date_missing"] = true
	}

	var prior store.GetSGCPFToDateRow
	if r, err := calc.queries.GetSGCPFToDate(ctx, store.GetSGCPFToDateParams{
		PeriodEnd: periodEnd, EmployeeID: emp.ID, CycleID: cycleID,
	}); err == nil {
		prior = r
	}
	f := numericToFloat
	mtdOW, mtdAW := f(prior.MtdOw), f(prior.MtdAw)
	ow := pd.GrossPay
	res := SGContributions(periodEnd, se, f(prior.MtdRawOw)+ow, f(prior.MtdRawAw)+bonus, f(prior.YtdOw)-mtdOW, f(prior.YtdAw)-mtdAW)

	pd.CPFOW = round2(res.OWSubject - mtdOW)
	pd.CPFAW = round2(res.AWSubject - mtdAW)
	pd.CPFEE = max(0, round2(res.EE-f(prior.MtdCpfEe)))
	pd.CPFER = max(0, round2(res.Total-f(prior.MtdCpfTotal))-pd.CPFEE)
	pd.SDL = max(0, round2(res.SDL-f(prior.MtdSdl)))
	pd.SHG = max(0, round2(res.SHG-f(prior.MtdShg)))
	pd.WithholdingTax = 0 // Singapore has no monthly withholding of income tax
	pd.TaxableIncome = pd.GrossPay + bonus
	pd.TotalDeductions = pd.CPFEE + pd.SHG

	pd.Breakdown["cpf_ee"] = pd.CPFEE
	pd.Breakdown["cpf_er"] = pd.CPFER
	pd.Breakdown["cpf_ow"] = pd.CPFOW
	pd.Breakdown["cpf_aw"] = pd.CPFAW
	pd.Breakdown["sdl"] = pd.SDL
	pd.Breakdown["shg"] = pd.SHG
	pd.Breakdown["shg_fund"] = res.SHGFund
	pd.Breakdown["cpf_age_band"] = res.AgeBand
	pd.Breakdown["cpf_rate_group"] = res.RateGroup
	pd.Breakdown["sg_residency"] = se.Residency
}
