package payroll

import (
	"math"
	"time"
)

// Singapore statutory contributions: CPF, Skills Development Levy (SDL) and
// self-help group funds (CDAC, MBMF, SINDA, ECF).
//
// Rates live in sgRateTables below, by effective date. CPF Board publishes
// them at cpf.gov.sg ("CPF contribution and allocation rates"); check the
// table when rates change (they did on 1 Jan 2025 and 1 Jan 2026 for senior
// workers) and add a new entry rather than editing an old one.

// SGEmployee holds what CPF depends on.
type SGEmployee struct {
	Residency string     // citizen, spr, foreigner ("" = citizen)
	PRSince   *time.Time // SPR: date PR was granted (1st/2nd year pay graduated rates)
	BirthDate *time.Time
	SHG       string // none, cdac, mbmf, sinda, ecf
}

// SGResult is one month's contributions for one employee.
type SGResult struct {
	OWSubject float64 // ordinary wages subject to CPF (after the OW ceiling)
	AWSubject float64 // additional wages subject to CPF (after the AW ceiling)
	Total     float64 // total CPF (employer + employee), whole dollars
	EE        float64 // employee share (deducted from pay)
	ER        float64 // employer share
	SDL       float64 // employer levy
	SHG       float64 // employee self-help group deduction
	SHGFund   string
	AgeBand   string // e.g. "55_and_below", "55_to_60"
	RateGroup string // "full", "spr1", "spr2", "none"
}

type cpfBand struct {
	maxAge   int     // band applies while age < maxAge (age = completed years at end of the previous month)
	er, ee   float64 // % of wages above $750
	eeFactor float64 // employee factor on (TW - 500) for $500 < TW ≤ $750
	name     string
}

type sgRateTable struct {
	from      time.Time
	owCeiling float64 // monthly ordinary wage ceiling
	full      []cpfBand
	spr1      []cpfBand // SPR 1st year, graduated employer & employee (G/G)
	spr2      []cpfBand // SPR 2nd year, G/G
}

const (
	sgAnnualWageCeiling = 102000.0
	sgSDLRate           = 0.0025
	sgSDLMin            = 2.0
	sgSDLMax            = 11.25
)

func bands(rows ...cpfBand) []cpfBand { return rows }

// The SPR graduated-rate rows have not been re-checked against CPF Board's
// 2026 tables; see docs/singapore.md.
var sgSPR1 = bands(
	cpfBand{55, 4, 5, 0.15, "55_and_below"},
	cpfBand{60, 4, 5, 0.15, "55_to_60"},
	cpfBand{65, 3.5, 5, 0.15, "60_to_65"},
	cpfBand{999, 3.5, 5, 0.15, "above_65"},
)
var sgSPR2 = bands(
	cpfBand{55, 9, 15, 0.45, "55_and_below"},
	cpfBand{60, 6, 12.5, 0.375, "55_to_60"},
	cpfBand{65, 3.5, 7.5, 0.225, "60_to_65"},
	cpfBand{999, 3.5, 5, 0.15, "above_65"},
)

var sgRateTables = []sgRateTable{
	{
		from: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), owCeiling: 7400,
		full: bands(
			cpfBand{55, 17, 20, 0.6, "55_and_below"},
			cpfBand{60, 15.5, 17, 0.51, "55_to_60"},
			cpfBand{65, 12, 11.5, 0.345, "60_to_65"},
			cpfBand{70, 9, 7.5, 0.225, "65_to_70"},
			cpfBand{999, 7.5, 5, 0.15, "above_70"},
		),
		spr1: sgSPR1, spr2: sgSPR2,
	},
	{
		from: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), owCeiling: 8000,
		full: bands(
			cpfBand{55, 17, 20, 0.6, "55_and_below"},
			cpfBand{60, 16, 18, 0.54, "55_to_60"},
			cpfBand{65, 12.5, 12.5, 0.375, "60_to_65"},
			cpfBand{70, 9, 7.5, 0.225, "65_to_70"},
			cpfBand{999, 7.5, 5, 0.15, "above_70"},
		),
		spr1: sgSPR1, spr2: sgSPR2,
	},
}

func sgTableFor(month time.Time) sgRateTable {
	t := sgRateTables[0]
	for _, r := range sgRateTables {
		if !month.Before(r.from) {
			t = r
		}
	}
	return t
}

// sgAge is the employee's age in completed years on the last day of the
// month before the wage month: new rates apply from the month after the
// month of the 55th/60th/65th/70th birthday.
func sgAge(birth time.Time, month time.Time) int {
	ref := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	age := ref.Year() - birth.Year()
	if ref.Month() < birth.Month() || (ref.Month() == birth.Month() && ref.Day() < birth.Day()) {
		age--
	}
	return age
}

// sgSPRYear is 1 or 2 during the first two years of PR, else 3.
func sgSPRYear(since time.Time, month time.Time) int {
	m := (month.Year()-since.Year())*12 + int(month.Month()) - int(since.Month())
	switch {
	case m < 12:
		return 1
	case m < 24:
		return 2
	}
	return 3
}

// SGContributions computes one month's CPF, SDL and SHG.
// ow and aw are the month's ordinary and additional (bonus) wages;
// ytdOW and ytdAW are the OW and AW subject to CPF earlier in the year.
func SGContributions(month time.Time, emp SGEmployee, ow, aw, ytdOW, ytdAW float64) SGResult {
	r := SGResult{RateGroup: "none"}
	tw := ow + aw
	if tw > 0 {
		r.SDL = round2(math.Min(math.Max(sgSDLRate*tw, sgSDLMin), sgSDLMax))
	}
	if emp.Residency == "foreigner" {
		return r
	}
	tbl := sgTableFor(month)
	rows := tbl.full
	r.RateGroup = "full"
	if emp.Residency == "spr" && emp.PRSince != nil {
		switch sgSPRYear(*emp.PRSince, month) {
		case 1:
			rows, r.RateGroup = tbl.spr1, "spr1"
		case 2:
			rows, r.RateGroup = tbl.spr2, "spr2"
		}
	}
	age := 0
	if emp.BirthDate != nil {
		age = sgAge(*emp.BirthDate, month)
	}
	band := rows[len(rows)-1]
	for _, b := range rows {
		if age < b.maxAge {
			band = b
			break
		}
	}
	r.AgeBand = band.name

	// Ceilings: OW per month; AW up to $102,000 less all OW subject to CPF in the year.
	r.OWSubject = round2(math.Min(ow, tbl.owCeiling))
	awRoom := math.Max(0, sgAnnualWageCeiling-ytdOW-r.OWSubject-ytdAW)
	r.AWSubject = round2(math.Min(aw, awRoom))

	var total, ee float64
	switch {
	case tw <= 50:
		// no CPF
	case tw <= 500:
		total = band.er / 100 * tw
	case tw <= 750:
		ee = band.eeFactor * (tw - 500)
		total = band.er/100*tw + ee
	default:
		subject := r.OWSubject + r.AWSubject
		total = (band.er + band.ee) / 100 * subject
		ee = band.ee / 100 * subject
	}
	// Total CPF is rounded to the nearest dollar (50 cents up); the employee
	// share is rounded down to the dollar; the employer pays the rest.
	r.Total = math.Floor(total + 0.5 + 1e-9)
	r.EE = math.Floor(ee + 1e-9)
	if r.EE > r.Total {
		r.EE = r.Total
	}
	r.ER = r.Total - r.EE

	if emp.SHG != "" && emp.SHG != "none" {
		r.SHG, r.SHGFund = sgSHG(emp.SHG, tw), emp.SHG
	}
	return r
}

type shgStep struct{ upTo, amount float64 }

// Monthly self-help group contributions by total wages.
var sgSHGTables = map[string][]shgStep{
	"cdac":  {{2000, 0.50}, {3500, 1.00}, {5000, 1.50}, {7500, 2.00}, {math.Inf(1), 3.00}},
	"mbmf":  {{1000, 3.00}, {2000, 4.50}, {3000, 6.50}, {4000, 15.00}, {6000, 19.50}, {8000, 22.00}, {10000, 24.00}, {math.Inf(1), 26.00}},
	"sinda": {{1000, 1.00}, {1500, 3.00}, {2500, 5.00}, {4500, 7.00}, {7500, 9.00}, {10000, 12.00}, {15000, 18.00}, {math.Inf(1), 30.00}},
	"ecf":   {{1000, 2.00}, {1500, 4.00}, {2500, 6.00}, {4000, 9.00}, {7000, 12.00}, {10000, 16.00}, {math.Inf(1), 20.00}},
}

func sgSHG(fund string, tw float64) float64 {
	if tw <= 0 {
		return 0
	}
	for _, s := range sgSHGTables[fund] {
		if tw <= s.upTo {
			return s.amount
		}
	}
	return 0
}
