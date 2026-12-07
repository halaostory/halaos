package payroll

import (
	"testing"
	"time"
)

func d(s string) *time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return &t
}

func TestSGContributions(t *testing.T) {
	jan26 := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	citizen30 := SGEmployee{Residency: "citizen", BirthDate: d("1996-05-10"), SHG: "cdac"}
	cases := []struct {
		name              string
		month             time.Time
		emp               SGEmployee
		ow, aw, ytdOW     float64
		total, ee, er     float64
		sdl, shg          float64
		owSubj, awSubject float64
	}{
		{"citizen 30, $5,000", jan26, citizen30, 5000, 0, 0, 1850, 1000, 850, 11.25, 1.50, 5000, 0},
		{"OW above the $8,000 ceiling", jan26, citizen30, 10000, 0, 0, 2960, 1600, 1360, 11.25, 3.00, 8000, 0},
		{"$500-$750 band", jan26, citizen30, 600, 0, 0, 162, 60, 102, 2, 0.50, 600, 0},
		{"$50-$500: employer only", jan26, citizen30, 400, 0, 0, 68, 0, 68, 2, 0.50, 400, 0},
		{"$50 and below: none", jan26, citizen30, 40, 0, 0, 0, 0, 0, 2, 0.50, 40, 0},
		{"age 56 (2026 rates 16%/18%)", jan26, SGEmployee{Residency: "citizen", BirthDate: d("1969-03-15")}, 5000, 0, 0, 1700, 900, 800, 11.25, 0, 5000, 0},
		{"turns 55 in Jan: Jan still at <=55 rates", jan26, SGEmployee{BirthDate: d("1971-01-15")}, 5000, 0, 0, 1850, 1000, 850, 11.25, 0, 5000, 0},
		{"turned 55 in Jan: Feb at 55-60 rates", time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC), SGEmployee{BirthDate: d("1971-01-15")}, 5000, 0, 0, 1700, 900, 800, 11.25, 0, 5000, 0},
		{"bonus limited by the annual wage ceiling", time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), citizen30, 8000, 20000, 88000, 5180, 2800, 2380, 11.25, 3.00, 8000, 6000},
		{"rounding: total to nearest dollar, employee share down", jan26, citizen30, 3333.33, 0, 0, 1233, 666, 567, 8.33, 1.00, 3333.33, 0},
		{"SPR 1st year (graduated)", jan26, SGEmployee{Residency: "spr", PRSince: d("2025-06-01"), BirthDate: d("1990-01-01")}, 5000, 0, 0, 450, 250, 200, 11.25, 0, 5000, 0},
		{"SPR 3rd year: full rates", jan26, SGEmployee{Residency: "spr", PRSince: d("2023-06-01"), BirthDate: d("1990-01-01")}, 5000, 0, 0, 1850, 1000, 850, 11.25, 0, 5000, 0},
		{"foreigner: SDL only", jan26, SGEmployee{Residency: "foreigner", SHG: "cdac"}, 5000, 0, 0, 0, 0, 0, 11.25, 0, 0, 0},
		{"2025 rates (age 56: 15.5%/17%, ceiling $7,400)", time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), SGEmployee{BirthDate: d("1969-03-15"), SHG: "mbmf"}, 8000, 0, 0, 2405, 1258, 1147, 11.25, 22.00, 7400, 0},
	}
	for _, c := range cases {
		r := SGContributions(c.month, c.emp, c.ow, c.aw, c.ytdOW, 0)
		if r.Total != c.total || r.EE != c.ee || r.ER != c.er || r.SDL != c.sdl || r.SHG != c.shg || r.OWSubject != c.owSubj || r.AWSubject != c.awSubject {
			t.Errorf("%s: got total %.2f ee %.2f er %.2f sdl %.2f shg %.2f ow %.2f aw %.2f",
				c.name, r.Total, r.EE, r.ER, r.SDL, r.SHG, r.OWSubject, r.AWSubject)
		}
	}
}

func TestSGSHGTables(t *testing.T) {
	for _, c := range []struct {
		fund string
		tw   float64
		want float64
	}{
		{"cdac", 2000, 0.5}, {"cdac", 2000.01, 1}, {"cdac", 9000, 3},
		{"mbmf", 3500, 15}, {"mbmf", 12000, 26},
		{"sinda", 1200, 3}, {"sinda", 20000, 30},
		{"ecf", 4000, 9}, {"ecf", 4000.5, 12},
		{"none", 5000, 0},
	} {
		if got := sgSHG(c.fund, c.tw); got != c.want {
			t.Errorf("%s %.2f: %v want %v", c.fund, c.tw, got, c.want)
		}
	}
}
