package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/halaostory/halaos/internal/store"
)

// seedSGPDefaults creates Employment Act leave types, the tenure steps for
// annual leave and Singapore public holidays (MOM's published lists, with the
// Monday in lieu of a holiday falling on a Sunday).
func seedSGPDefaults(ctx context.Context, q *store.Queries, companyID int64) error {
	female, male := "female", "male"
	attach := true
	// Day counts are working days for a five-day week (16 weeks = 80 days).
	leaveTypes := []store.CreateLeaveTypeParams{
		{CompanyID: companyID, Code: "AL", Name: "Annual Leave", IsPaid: true, DefaultDays: numericFromFloat(7), AccrualType: "yearly", IsStatutory: true},
		{CompanyID: companyID, Code: "SL", Name: "Outpatient Sick Leave", IsPaid: true, DefaultDays: numericFromFloat(14), RequiresAttachment: attach, AccrualType: "yearly", IsStatutory: true},
		{CompanyID: companyID, Code: "HL", Name: "Hospitalisation Leave (incl. sick leave)", IsPaid: true, DefaultDays: numericFromFloat(60), RequiresAttachment: attach, AccrualType: "yearly", IsStatutory: true},
		{CompanyID: companyID, Code: "ML", Name: "Maternity Leave (GPML, 16 weeks)", IsPaid: true, DefaultDays: numericFromFloat(80), GenderSpecific: &female, AccrualType: "none", IsStatutory: true},
		{CompanyID: companyID, Code: "PL", Name: "Paternity Leave (GPPL, 4 weeks)", IsPaid: true, DefaultDays: numericFromFloat(20), GenderSpecific: &male, AccrualType: "none", IsStatutory: true},
		{CompanyID: companyID, Code: "SPL", Name: "Shared Parental Leave (10 weeks)", IsPaid: true, DefaultDays: numericFromFloat(50), AccrualType: "none", IsStatutory: true},
		{CompanyID: companyID, Code: "CCL", Name: "Childcare Leave", IsPaid: true, DefaultDays: numericFromFloat(6), AccrualType: "yearly", IsStatutory: true},
		{CompanyID: companyID, Code: "NPL", Name: "No-pay Leave", IsPaid: false, DefaultDays: numericFromFloat(0), AccrualType: "none"},
	}
	var annualID int64
	for _, lt := range leaveTypes {
		row, err := q.CreateLeaveType(ctx, lt)
		if err != nil {
			return err
		}
		if lt.Code == "AL" {
			annualID = row.ID
		}
	}
	// Annual leave: 7 days in the 1st year of service, +1 a year, 14 from the 8th year.
	for year := 2; year <= 8; year++ {
		minM := int32((year - 1) * 12)
		var maxM *int32
		if year < 8 {
			m := minM + 12
			maxM = &m
		}
		if _, err := q.CreateLeavePolicyRule(ctx, store.CreateLeavePolicyRuleParams{
			CompanyID: companyID, LeaveTypeID: annualID, Name: fmt.Sprintf("Annual leave — year %d of service", year),
			Priority: 0, DepartmentIds: []int64{}, EmploymentTypes: []string{}, WorkplaceIds: []int64{},
			MinTenureMonths: minM, MaxTenureMonths: maxM, Days: numericFromFloat(float64(6 + year)), IsActive: true,
		}); err != nil {
			return err
		}
	}
	for _, h := range sgHolidays {
		d, _ := time.Parse("2006-01-02", h[1])
		if _, err := q.CreateHoliday(ctx, store.CreateHolidayParams{
			CompanyID: companyID, Name: h[0], HolidayDate: d, HolidayType: "regular", Year: int32(d.Year()), IsNationwide: true,
		}); err != nil {
			return err
		}
	}
	return nil
}

// sgHolidays are MOM's gazetted public holidays (mom.gov.sg/employment-practices/public-holidays).
var sgHolidays = [][2]string{
	{"New Year's Day", "2026-01-01"},
	{"Chinese New Year", "2026-02-17"},
	{"Chinese New Year (2nd day)", "2026-02-18"},
	{"Hari Raya Puasa", "2026-03-21"},
	{"Good Friday", "2026-04-03"},
	{"Labour Day", "2026-05-01"},
	{"Hari Raya Haji", "2026-05-27"},
	{"Vesak Day", "2026-05-31"},
	{"Vesak Day (in lieu)", "2026-06-01"},
	{"National Day", "2026-08-09"},
	{"National Day (in lieu)", "2026-08-10"},
	{"Deepavali", "2026-11-08"},
	{"Deepavali (in lieu)", "2026-11-09"},
	{"Christmas Day", "2026-12-25"},
	{"New Year's Day", "2027-01-01"},
	{"Chinese New Year", "2027-02-06"},
	{"Chinese New Year (2nd day)", "2027-02-07"},
	{"Chinese New Year (in lieu)", "2027-02-08"},
	{"Hari Raya Puasa", "2027-03-10"},
	{"Good Friday", "2027-03-26"},
	{"Labour Day", "2027-05-01"},
	{"Hari Raya Haji", "2027-05-17"},
	{"Vesak Day", "2027-05-20"},
	{"National Day", "2027-08-09"},
	{"Deepavali", "2027-10-28"},
	{"Christmas Day", "2027-12-25"},
}
