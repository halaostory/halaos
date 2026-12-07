package payroll

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/halaostory/halaos/internal/store"
)

// Calculator handles payroll computation for a company.
type Calculator struct {
	queries *store.Queries
	pool    *pgxpool.Pool
	logger  *slog.Logger
}

func NewCalculator(queries *store.Queries, pool *pgxpool.Pool, logger *slog.Logger) *Calculator {
	return &Calculator{queries: queries, pool: pool, logger: logger}
}

// EmployeePayData holds all intermediate calculation data for one employee.
type EmployeePayData struct {
	EmployeeID  int64
	BasicSalary float64 // monthly basic

	// Attendance
	DaysWorked       float64
	HoursWorked      float64
	OvertimeHours    float64
	LateMinutes      int64
	UndertimeMinutes int64
	UnpaidLeaveDays  float64
	PaidLeaveDays    float64

	// Night differential & holiday
	NightHours         float64
	RegularHolidayDays int64
	SpecialHolidayDays int64
	OTRegular          float64
	OTRestDay          float64
	OTHoliday          float64
	OTSpecialHoliday   float64

	// Bonus
	BonusPay float64 // KPI bonus amount

	// Computed
	BasicPay           float64
	OvertimePay        float64
	NightDiff          float64
	HolidayPay         float64
	LateDeduction      float64
	UndertimeDeduction float64
	LeaveDeduction     float64
	GrossPay           float64

	// Government contributions — Philippines
	SSSEE          float64
	SSSER          float64
	SSSEC          float64
	PhilHealthEE   float64
	PhilHealthER   float64
	PagIBIGEE      float64
	PagIBIGER      float64
	WithholdingTax float64

	// Government contributions — Sri Lanka
	EPFEE float64
	EPFER float64
	ETFER float64

	// Singapore: CPF (subject wages and shares), SDL, self-help group
	CPFOW, CPFAW, CPFEE, CPFER, SDL, SHG float64

	// Government contributions — United States
	FederalTax           float64
	SocialSecurityEE     float64
	SocialSecurityER     float64
	MedicareEE           float64
	MedicareER           float64
	AdditionalMedicare   float64
	StateTax             float64
	StateDisability      float64
	FUTA                 float64
	SUI                  float64
	PreTaxDeductions     float64
	Section125Deductions float64

	// W-4 fields (loaded from employee_profiles)
	W4AdditionalWithholding float64
	W4DependentsCredit      float64
	W4OtherIncome           float64
	W4Deductions            float64

	// Final
	TotalDeductions float64
	TaxableIncome   float64
	NetPay          float64

	// Breakdown for JSON storage
	Breakdown map[string]interface{}
}

// RunPayroll executes payroll calculation for a given run.
func (calc *Calculator) RunPayroll(ctx context.Context, runID int64, companyID int64) error {
	calc.logger.Info("starting payroll calculation", "run_id", runID, "company_id", companyID)

	// Mark run as running
	if err := calc.setRunStatus(ctx, runID, "running", nil); err != nil {
		return fmt.Errorf("mark run as running: %w", err)
	}

	// Get the run and cycle details
	run, err := calc.queries.GetPayrollRun(ctx, store.GetPayrollRunParams{
		ID:        runID,
		CompanyID: companyID,
	})
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("get payroll run: %w", err))
	}

	cycle, err := calc.queries.GetPayrollCycle(ctx, store.GetPayrollCycleParams{
		ID:        run.CycleID,
		CompanyID: companyID,
	})
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("get payroll cycle: %w", err))
	}

	periodStart := cycle.PeriodStart
	periodEnd := cycle.PeriodEnd
	effectiveDate := periodEnd

	// Get active employees
	allEmployees, err := calc.queries.ListActiveEmployees(ctx, companyID)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("list active employees: %w", err))
	}
	company0, err := calc.queries.GetCompanyByID(ctx, companyID)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("get company: %w", err))
	}
	scope := calc.resolveScope(ctx, companyID, run.CycleID, company0.PayFrequency)
	assigned := map[int64]int64{}
	if scope.ScheduleID != 0 {
		if rows, err := calc.queries.ListEmployeePayScheduleMap(ctx, companyID); err == nil {
			for _, r := range rows {
				assigned[r.EmployeeID] = r.PayScheduleID
			}
		}
	}
	employees := allEmployees[:0:0]
	for _, e := range allEmployees {
		if scope.includes(assigned[e.ID]) {
			employees = append(employees, e)
		}
	}
	calc.logger.Info("payroll scope", "run_id", runID, "frequency", scope.Frequency, "pay_schedule_id", scope.ScheduleID, "employees", len(employees))

	if len(employees) == 0 {
		calc.logger.Warn("no active employees found", "company_id", companyID)
		return calc.completeRun(ctx, runID, 0, 0, 0, 0)
	}

	// Build data maps
	salaryMap, err := calc.buildSalaryMap(ctx, companyID, effectiveDate)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build salary map: %w", err))
	}

	attendanceMap, err := calc.buildAttendanceMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build attendance map: %w", err))
	}

	otMap, err := calc.buildOvertimeMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build overtime map: %w", err))
	}

	otTypeMap, err := calc.buildOTByTypeMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build ot type map: %w", err))
	}

	leaveMap, err := calc.buildLeaveMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build leave map: %w", err))
	}

	nightMap, err := calc.buildNightHoursMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build night hours map: %w", err))
	}

	holidayAttMap, err := calc.buildHolidayAttendanceMap(ctx, companyID, periodStart, periodEnd)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("build holiday attendance map: %w", err))
	}

	// Build bonus map (approved KPI bonus amounts per employee)
	bonusMap, err := calc.buildBonusMap(ctx, companyID, run.CycleID)
	if err != nil {
		calc.logger.Warn("failed to build bonus map, continuing without bonuses", "error", err)
		bonusMap = make(map[int64]float64)
	}

	// Calculate working days in period (Mon-Fri)
	workingDaysInPeriod := countWorkingDays(periodStart, periodEnd)
	if workingDaysInPeriod <= 0 {
		return calc.failRun(ctx, runID, fmt.Errorf("period %s to %s has 0 working days", periodStart.Format("2006-01-02"), periodEnd.Format("2006-01-02")))
	}

	// Fetch company to determine country for payroll routing
	company, err := calc.queries.GetCompanyByID(ctx, companyID)
	if err != nil {
		return calc.failRun(ctx, runID, fmt.Errorf("get company: %w", err))
	}

	var totalGross, totalDeductions, totalNet float64
	var processedCount int32

	for _, emp := range employees {
		salary, hasSalary := salaryMap[emp.ID]
		if !hasSalary {
			calc.logger.Warn("employee has no salary record, skipping", "employee_id", emp.ID)
			continue
		}

		pd := EmployeePayData{
			EmployeeID:  emp.ID,
			BasicSalary: salary,
			Breakdown:   make(map[string]interface{}),
		}

		// Attendance data
		if att, ok := attendanceMap[emp.ID]; ok {
			pd.DaysWorked = att.DaysWorked
			pd.HoursWorked = att.HoursWorked
			pd.LateMinutes = att.LateMinutes
			pd.UndertimeMinutes = att.UndertimeMinutes
		} else {
			pd.DaysWorked = float64(workingDaysInPeriod)
			pd.HoursWorked = float64(workingDaysInPeriod) * 8
		}

		// Overtime
		if otHours, ok := otMap[emp.ID]; ok {
			pd.OvertimeHours = otHours
		}

		// OT by type
		if ot, ok := otTypeMap[emp.ID]; ok {
			pd.OTRegular = ot.Regular
			pd.OTRestDay = ot.RestDay
			pd.OTHoliday = ot.Holiday
			pd.OTSpecialHoliday = ot.SpecialHoliday
		}

		// Leave
		if lv, ok := leaveMap[emp.ID]; ok {
			pd.UnpaidLeaveDays = lv.UnpaidDays
			pd.PaidLeaveDays = lv.PaidDays
		}

		// Night hours
		if nh, ok := nightMap[emp.ID]; ok {
			pd.NightHours = nh
		}

		// Holiday attendance
		if ha, ok := holidayAttMap[emp.ID]; ok {
			pd.RegularHolidayDays = ha.RegularDays
			pd.SpecialHolidayDays = ha.SpecialNonWorkDays
		}

		// Country-specific payroll computation
		switch company.Country {
		case "LKA":
			calc.computePayLK(&pd, workingDaysInPeriod)
			calc.computeContributionsLK(ctx, &pd, effectiveDate)
			calc.computeWithholdingTaxLK(ctx, &pd, effectiveDate)

			// Late/undertime/unpaid-leave are already netted out of GrossPay.
			pd.TotalDeductions = pd.EPFEE + pd.WithholdingTax

			pd.Breakdown["epf_ee"] = pd.EPFEE
			pd.Breakdown["epf_er"] = pd.EPFER
			pd.Breakdown["etf_er"] = pd.ETFER
			pd.Breakdown["apit"] = pd.WithholdingTax

		case "SGP":
			calc.computePaySG(&pd, workingDaysInPeriod, periodFraction(scope.Frequency))
			calc.computeContributionsSG(ctx, &pd, emp, companyID, run.CycleID, periodEnd, bonusMap[emp.ID])

		case "USA":
			state := ""
			filingStatus := "single"
			payPeriodsPerYear := 26

			profile, profErr := calc.queries.GetEmployeeProfile(ctx, store.GetEmployeeProfileParams{
				EmployeeID: emp.ID,
				CompanyID:  companyID,
			})
			if profErr == nil {
				if profile.StateOfResidence != nil {
					state = *profile.StateOfResidence
				}
				if profile.W4FilingStatus != nil && *profile.W4FilingStatus != "" {
					filingStatus = *profile.W4FilingStatus
				}
				if profile.W4AdditionalWithholding.Valid {
					pd.W4AdditionalWithholding = numericToFloat(profile.W4AdditionalWithholding)
				}
				if profile.W4DependentsCredit.Valid {
					pd.W4DependentsCredit = numericToFloat(profile.W4DependentsCredit)
				}
				if profile.W4OtherIncome.Valid {
					pd.W4OtherIncome = numericToFloat(profile.W4OtherIncome)
				}
				if profile.W4Deductions.Valid {
					pd.W4Deductions = numericToFloat(profile.W4Deductions)
				}
			}

			switch scope.Frequency {
			case "weekly":
				payPeriodsPerYear = 52
			case "bi_weekly":
				payPeriodsPerYear = 26
			case "semi_monthly":
				payPeriodsPerYear = 24
			case "monthly":
				payPeriodsPerYear = 12
			}

			deductions, dErr := calc.queries.ListEmployeeBenefitDeductions(ctx, store.ListEmployeeBenefitDeductionsParams{
				CompanyID:     companyID,
				EmployeeID:    emp.ID,
				EffectiveDate: effectiveDate,
			})
			if dErr == nil {
				for _, d := range deductions {
					amt := numericToFloat(d.AmountPerPeriod)
					pd.PreTaxDeductions += amt
					if d.ReducesFica {
						pd.Section125Deductions += amt
					}
				}
			}

			calc.computePayUS(&pd, workingDaysInPeriod, state)
			calc.computeContributionsUS(ctx, &pd, effectiveDate, companyID, state)
			calc.computeWithholdingTaxUS(ctx, &pd, effectiveDate, payPeriodsPerYear, filingStatus, state)

			// Late/undertime/unpaid-leave are already netted out of GrossPay.
			pd.TotalDeductions = pd.FederalTax + pd.StateTax + pd.SocialSecurityEE +
				pd.MedicareEE + pd.AdditionalMedicare + pd.StateDisability +
				pd.PreTaxDeductions

			pd.Breakdown["federal_tax"] = pd.FederalTax
			pd.Breakdown["social_security_ee"] = pd.SocialSecurityEE
			pd.Breakdown["social_security_er"] = pd.SocialSecurityER
			pd.Breakdown["medicare_ee"] = pd.MedicareEE
			pd.Breakdown["medicare_er"] = pd.MedicareER
			pd.Breakdown["additional_medicare"] = pd.AdditionalMedicare
			pd.Breakdown["state_tax"] = pd.StateTax
			pd.Breakdown["state_disability"] = pd.StateDisability
			pd.Breakdown["futa"] = pd.FUTA
			pd.Breakdown["sui"] = pd.SUI
			pd.Breakdown["pretax_deductions"] = pd.PreTaxDeductions
			pd.Breakdown["state"] = state
			pd.Breakdown["filing_status"] = filingStatus

		default: // PHL and others — existing PH logic
			frac := periodFraction(scope.Frequency)
			calc.computePay(&pd, workingDaysInPeriod, frac)
			calc.computeContributions(ctx, &pd, effectiveDate)
			// Monthly contributions are spread evenly over the month's pay periods.
			pd.SSSEE, pd.SSSER, pd.SSSEC = round2(pd.SSSEE*frac), round2(pd.SSSER*frac), round2(pd.SSSEC*frac)
			pd.PhilHealthEE, pd.PhilHealthER = round2(pd.PhilHealthEE*frac), round2(pd.PhilHealthER*frac)
			pd.PagIBIGEE, pd.PagIBIGER = round2(pd.PagIBIGEE*frac), round2(pd.PagIBIGER*frac)
			calc.computeWithholdingTax(ctx, &pd, effectiveDate, frac)

			// Late/undertime/unpaid-leave are already netted out of GrossPay.
			pd.TotalDeductions = pd.SSSEE + pd.PhilHealthEE + pd.PagIBIGEE + pd.WithholdingTax
			pd.Breakdown["pay_frequency"] = scope.Frequency

			pd.Breakdown["sss_ee"] = pd.SSSEE
			pd.Breakdown["sss_er"] = pd.SSSER
			pd.Breakdown["philhealth_ee"] = pd.PhilHealthEE
			pd.Breakdown["philhealth_er"] = pd.PhilHealthER
			pd.Breakdown["pagibig_ee"] = pd.PagIBIGEE
			pd.Breakdown["pagibig_er"] = pd.PagIBIGER
		}

		// Inject KPI bonus into GrossPay (taxable income)
		if bonus, ok := bonusMap[emp.ID]; ok {
			pd.BonusPay = round2(bonus)
			pd.GrossPay = round2(pd.GrossPay + pd.BonusPay)
		}

		pd.NetPay = pd.GrossPay - pd.TotalDeductions

		pd.Breakdown["basic_pay"] = pd.BasicPay
		pd.Breakdown["overtime_pay"] = pd.OvertimePay
		pd.Breakdown["night_diff"] = pd.NightDiff
		pd.Breakdown["holiday_pay"] = pd.HolidayPay
		pd.Breakdown["late_deduction"] = pd.LateDeduction
		pd.Breakdown["undertime_deduction"] = pd.UndertimeDeduction
		pd.Breakdown["leave_deduction"] = pd.LeaveDeduction
		pd.Breakdown["withholding_tax"] = pd.WithholdingTax
		pd.Breakdown["days_worked"] = pd.DaysWorked
		pd.Breakdown["working_days_in_period"] = workingDaysInPeriod
		pd.Breakdown["unpaid_leave_days"] = pd.UnpaidLeaveDays
		pd.Breakdown["night_hours"] = pd.NightHours
		pd.Breakdown["regular_holiday_days"] = pd.RegularHolidayDays
		pd.Breakdown["special_holiday_days"] = pd.SpecialHolidayDays
		pd.Breakdown["bonus_pay"] = pd.BonusPay
		pd.Breakdown["country"] = company.Country

		breakdownJSON, _ := json.Marshal(pd.Breakdown)

		// Insert payroll item
		_, err := calc.queries.CreatePayrollItem(ctx, store.CreatePayrollItemParams{
			RunID:              runID,
			EmployeeID:         emp.ID,
			BasicPay:           numericFromFloat(pd.BasicPay),
			GrossPay:           numericFromFloat(pd.GrossPay),
			TaxableIncome:      numericFromFloat(pd.TaxableIncome),
			TotalDeductions:    numericFromFloat(pd.TotalDeductions),
			NetPay:             numericFromFloat(pd.NetPay),
			SssEe:              numericFromFloat(pd.SSSEE),
			SssEr:              numericFromFloat(pd.SSSER),
			SssEc:              numericFromFloat(pd.SSSEC),
			PhilhealthEe:       numericFromFloat(pd.PhilHealthEE),
			PhilhealthEr:       numericFromFloat(pd.PhilHealthER),
			PagibigEe:          numericFromFloat(pd.PagIBIGEE),
			PagibigEr:          numericFromFloat(pd.PagIBIGER),
			WithholdingTax:     numericFromFloat(pd.WithholdingTax),
			Breakdown:          json.RawMessage(breakdownJSON),
			WorkDays:           numericFromFloat(pd.DaysWorked),
			HoursWorked:        numericFromFloat(pd.HoursWorked),
			OtHours:            numericFromFloat(pd.OvertimeHours),
			LateDeduction:      numericFromFloat(pd.LateDeduction),
			UndertimeDeduction: numericFromFloat(pd.UndertimeDeduction),
			HolidayPay:         numericFromFloat(pd.HolidayPay),
			NightDiff:          numericFromFloat(pd.NightDiff),
			BonusPay:           numericFromFloat(pd.BonusPay),
			FederalTax:         numericFromFloat(pd.FederalTax),
			SocialSecurityEe:   numericFromFloat(pd.SocialSecurityEE),
			SocialSecurityEr:   numericFromFloat(pd.SocialSecurityER),
			MedicareEe:         numericFromFloat(pd.MedicareEE),
			MedicareEr:         numericFromFloat(pd.MedicareER),
			AdditionalMedicare: numericFromFloat(pd.AdditionalMedicare),
			StateTax:           numericFromFloat(pd.StateTax),
			StateDisability:    numericFromFloat(pd.StateDisability),
			Futa:               numericFromFloat(pd.FUTA),
			Sui:                numericFromFloat(pd.SUI),
			PretaxDeductions:   numericFromFloat(pd.PreTaxDeductions),
			CpfOw:              numericFromFloat(pd.CPFOW),
			CpfAw:              numericFromFloat(pd.CPFAW),
			CpfEe:              numericFromFloat(pd.CPFEE),
			CpfEr:              numericFromFloat(pd.CPFER),
			Sdl:                numericFromFloat(pd.SDL),
			Shg:                numericFromFloat(pd.SHG),
		})
		if err != nil {
			calc.logger.Error("failed to create payroll item", "employee_id", emp.ID, "error", err)
			continue
		}

		totalGross += pd.GrossPay
		totalDeductions += pd.TotalDeductions
		totalNet += pd.NetPay
		processedCount++

		// Create payslip
		payslipPayload, _ := json.Marshal(map[string]interface{}{
			"employee_id":   emp.ID,
			"employee_no":   emp.EmployeeNo,
			"employee_name": emp.FirstName + " " + emp.LastName,
			"period_start":  periodStart.Format("2006-01-02"),
			"period_end":    periodEnd.Format("2006-01-02"),
			"pay_date":      cycle.PayDate.Format("2006-01-02"),
			"basic_pay":     pd.BasicPay,
			"bonus_pay":     pd.BonusPay,
			"gross_pay":     pd.GrossPay,
			"net_pay":       pd.NetPay,
			"deductions":    pd.TotalDeductions,
			"breakdown":     pd.Breakdown,
		})

		_, err = calc.queries.CreatePayslip(ctx, store.CreatePayslipParams{
			CompanyID:   companyID,
			RunID:       runID,
			EmployeeID:  emp.ID,
			PeriodStart: periodStart,
			PeriodEnd:   periodEnd,
			PayDate:     cycle.PayDate,
			Payload:     json.RawMessage(payslipPayload),
		})
		if err != nil {
			calc.logger.Error("failed to create payslip", "employee_id", emp.ID, "error", err)
		}
	}

	return calc.completeRun(ctx, runID, processedCount, totalGross, totalDeductions, totalNet)
}

// computePay calculates basic pay, overtime, night diff, holiday premium, and deductions.
func (calc *Calculator) computePay(pd *EmployeePayData, workingDaysInPeriod int, frac float64) {
	// The period's share of the monthly salary (½ for semi-monthly, …),
	// spread over the working days of the period.
	if frac <= 0 {
		frac = 1
	}
	dailyRate := pd.BasicSalary * frac / float64(workingDaysInPeriod)
	hourlyRate := dailyRate / 8.0

	// Basic pay = daily rate * days worked
	pd.BasicPay = dailyRate * pd.DaysWorked

	// Overtime pay with type-based Philippine labor law rates:
	// Regular day OT: 125% of hourly rate
	// Rest day OT: 169% (130% × 130%)
	// Regular holiday OT: 260% (200% × 130%)
	// Special holiday OT: 169% (130% × 130%)
	hasTypedOT := pd.OTRegular > 0 || pd.OTRestDay > 0 || pd.OTHoliday > 0 || pd.OTSpecialHoliday > 0
	if hasTypedOT {
		pd.OvertimePay = hourlyRate*1.25*pd.OTRegular +
			hourlyRate*1.69*pd.OTRestDay +
			hourlyRate*2.60*pd.OTHoliday +
			hourlyRate*1.69*pd.OTSpecialHoliday
	} else {
		// Fallback: all OT at regular 1.25x rate
		pd.OvertimePay = hourlyRate * 1.25 * pd.OvertimeHours
	}

	// Night differential: 10% of hourly rate per night hour (Philippine Labor Code Art. 86)
	pd.NightDiff = hourlyRate * 0.10 * pd.NightHours

	// Holiday premium pay (additional pay for working on holidays):
	// Regular Holiday: +100% of daily rate (total 200%)
	// Special Non-Working Day: +30% of daily rate (total 130%)
	pd.HolidayPay = dailyRate*1.0*float64(pd.RegularHolidayDays) +
		dailyRate*0.30*float64(pd.SpecialHolidayDays)

	// Late deduction = (late minutes / 60) * hourly rate
	pd.LateDeduction = (float64(pd.LateMinutes) / 60.0) * hourlyRate

	// Undertime deduction
	pd.UndertimeDeduction = (float64(pd.UndertimeMinutes) / 60.0) * hourlyRate

	// Unpaid leave deduction
	pd.LeaveDeduction = dailyRate * pd.UnpaidLeaveDays

	// Gross pay
	pd.GrossPay = pd.BasicPay + pd.OvertimePay + pd.NightDiff + pd.HolidayPay -
		pd.LateDeduction - pd.UndertimeDeduction - pd.LeaveDeduction
	if pd.GrossPay < 0 {
		pd.GrossPay = 0
	}

	// Round to 2 decimal places
	pd.BasicPay = round2(pd.BasicPay)
	pd.OvertimePay = round2(pd.OvertimePay)
	pd.NightDiff = round2(pd.NightDiff)
	pd.HolidayPay = round2(pd.HolidayPay)
	pd.LateDeduction = round2(pd.LateDeduction)
	pd.UndertimeDeduction = round2(pd.UndertimeDeduction)
	pd.LeaveDeduction = round2(pd.LeaveDeduction)
	pd.GrossPay = round2(pd.GrossPay)
}

// computeContributions looks up SSS, PhilHealth, PagIBIG tables.
func (calc *Calculator) computeContributions(ctx context.Context, pd *EmployeePayData, effectiveDate time.Time) {
	monthlySalary := pd.BasicSalary

	// SSS
	sss, err := calc.queries.GetSSSContribution(ctx, store.GetSSSContributionParams{
		MscMin:        numericFromFloat(monthlySalary),
		EffectiveFrom: effectiveDate,
	})
	if err != nil {
		calc.logger.Warn("SSS table lookup failed, using defaults", "salary", monthlySalary, "error", err)
	} else {
		pd.SSSEE = numericToFloat(sss.EeShare)
		pd.SSSER = numericToFloat(sss.ErShare)
		pd.SSSEC = numericToFloat(sss.Ec)
	}

	// PhilHealth
	ph, err := calc.queries.GetPhilHealthContribution(ctx, store.GetPhilHealthContributionParams{
		SalaryMin:     numericFromFloat(monthlySalary),
		EffectiveFrom: effectiveDate,
	})
	if err != nil {
		calc.logger.Warn("PhilHealth table lookup failed", "salary", monthlySalary, "error", err)
		// Fallback: 5% premium rate, split 50/50
		premium := monthlySalary * 0.05
		pd.PhilHealthEE = round2(premium / 2)
		pd.PhilHealthER = round2(premium / 2)
	} else {
		premiumRate := numericToFloat(ph.PremiumRate)
		premium := monthlySalary * premiumRate
		floor := numericToFloat(ph.FloorPremium)
		ceiling := numericToFloat(ph.CeilingPremium)
		if floor > 0 && premium < floor {
			premium = floor
		}
		if ceiling > 0 && premium > ceiling {
			premium = ceiling
		}
		eeRate := numericToFloat(ph.EeShareRate)
		erRate := numericToFloat(ph.ErShareRate)
		pd.PhilHealthEE = round2(premium * eeRate / (eeRate + erRate))
		pd.PhilHealthER = round2(premium * erRate / (eeRate + erRate))
	}

	// PagIBIG
	pi, err := calc.queries.GetPagIBIGContribution(ctx, store.GetPagIBIGContributionParams{
		SalaryMin:     numericFromFloat(monthlySalary),
		EffectiveFrom: effectiveDate,
	})
	if err != nil {
		calc.logger.Warn("PagIBIG table lookup failed", "salary", monthlySalary, "error", err)
		// Fallback: standard 200 each
		pd.PagIBIGEE = 200
		pd.PagIBIGER = 200
	} else {
		eeRate := numericToFloat(pi.EeRate)
		erRate := numericToFloat(pi.ErRate)
		maxEE := numericToFloat(pi.MaxEe)
		maxER := numericToFloat(pi.MaxEr)
		pd.PagIBIGEE = round2(math.Min(monthlySalary*eeRate, maxEE))
		pd.PagIBIGER = round2(math.Min(monthlySalary*erRate, maxER))
	}
}

// computeWithholdingTax calculates BIR withholding tax using TRAIN Law brackets.
func (calc *Calculator) computeWithholdingTax(ctx context.Context, pd *EmployeePayData, effectiveDate time.Time, frac float64) {
	// Taxable income = gross pay - employee contributions (SSS + PhilHealth + PagIBIG)
	pd.TaxableIncome = round2(pd.GrossPay - pd.SSSEE - pd.PhilHealthEE - pd.PagIBIGEE)
	if pd.TaxableIncome <= 0 {
		pd.WithholdingTax = 0
		return
	}
	if frac <= 0 {
		frac = 1
	}
	pd.WithholdingTax = periodTax(pd.TaxableIncome, frac, func(monthlyTaxable float64) float64 {
		bracket, err := calc.queries.GetBIRTaxBracket(ctx, store.GetBIRTaxBracketParams{
			Frequency:     "monthly",
			BracketMin:    numericFromFloat(monthlyTaxable),
			EffectiveFrom: effectiveDate,
		})
		if err != nil {
			calc.logger.Warn("BIR tax bracket lookup failed", "taxable_income", monthlyTaxable, "error", err)
			return 0
		}
		tax := numericToFloat(bracket.FixedTax) + (monthlyTaxable-numericToFloat(bracket.ExcessOver))*numericToFloat(bracket.Rate)
		if tax < 0 {
			return 0
		}
		return tax
	})
}

// --- Run status helpers ---

func (calc *Calculator) failRun(ctx context.Context, runID int64, origErr error) error {
	msg := origErr.Error()
	if err := calc.setRunStatus(ctx, runID, "failed", &msg); err != nil {
		calc.logger.Error("failed to mark payroll run as failed", "run_id", runID, "error", err)
	}
	return origErr
}

// setRunStatus updates only the status of a run. The totals columns are NOT
// NULL, so they must be sent as explicit zeros (an unset pgtype.Numeric is
// NULL and made every status-only update fail).
func (calc *Calculator) setRunStatus(ctx context.Context, runID int64, status string, msg *string) error {
	return calc.queries.UpdatePayrollRun(ctx, store.UpdatePayrollRunParams{
		ID:              runID,
		Status:          status,
		ErrorMessage:    msg,
		TotalGross:      numericFromFloat(0),
		TotalDeductions: numericFromFloat(0),
		TotalNet:        numericFromFloat(0),
	})
}

func (calc *Calculator) completeRun(ctx context.Context, runID int64, count int32, gross, deductions, net float64) error {
	return calc.queries.UpdatePayrollRun(ctx, store.UpdatePayrollRunParams{
		ID:              runID,
		TotalEmployees:  count,
		TotalGross:      numericFromFloat(gross),
		TotalDeductions: numericFromFloat(deductions),
		TotalNet:        numericFromFloat(net),
		Status:          "completed",
	})
}

// resolveScope finds the pay schedule of a cycle: the cycle's own schedule,
// else the company default, else every employee at companies.pay_frequency.
func (calc *Calculator) resolveScope(ctx context.Context, companyID, cycleID int64, companyFrequency string) scheduleScope {
	if s, err := calc.queries.GetCycleSchedule(ctx, cycleID); err == nil {
		return scheduleScope{Frequency: s.Frequency, ScheduleID: s.ID, IsDefault: s.IsDefault}
	}
	if s, err := calc.queries.GetDefaultPaySchedule(ctx, companyID); err == nil {
		return scheduleScope{Frequency: s.Frequency, ScheduleID: s.ID, IsDefault: true}
	}
	return scheduleScope{Frequency: companyFrequency}
}
