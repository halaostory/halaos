// Package sgid validates Singapore identifiers: NRIC/FIN, UEN and the CPF
// Submission Number (CSN).
package sgid

import (
	"regexp"
	"strings"
)

var (
	reNRIC = regexp.MustCompile(`^[STFGM]\d{7}[A-Z]$`)
	reUEN  = regexp.MustCompile(`^(\d{8}[A-Z]|\d{9}[A-Z]|[TSR]\d{2}[A-Z]{2}\d{4}[A-Z])$`)
	// CSN: the UEN, a payment type (e.g. PTE, AMS, VCT …) and a two-digit serial, e.g. 201812345K-PTE-01.
	reCSN = regexp.MustCompile(`^(\d{8}[A-Z]|\d{9}[A-Z]|[TSR]\d{2}[A-Z]{2}\d{4}[A-Z])-?[A-Z]{3}-?\d{2}$`)
)

// Normalize upper-cases and strips spaces.
func Normalize(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
}

// ValidNRIC checks an NRIC or FIN, including its check letter (S/T/F/G).
// M-series FINs are checked for format only.
func ValidNRIC(s string) bool {
	s = Normalize(s)
	if !reNRIC.MatchString(s) {
		return false
	}
	weights := []int{2, 7, 6, 5, 4, 3, 2}
	sum := 0
	for i, w := range weights {
		sum += int(s[i+1]-'0') * w
	}
	switch s[0] {
	case 'T', 'G':
		sum += 4
	case 'M':
		return true
	}
	r := sum % 11
	letters := "JZIHGFEDCBA"
	if s[0] == 'F' || s[0] == 'G' {
		letters = "XWUTRQPNMLK"
	}
	return s[8] == letters[r]
}

// ValidUEN checks the format of a Unique Entity Number.
func ValidUEN(s string) bool { return reUEN.MatchString(Normalize(s)) }

// ValidCSN checks the format of a CPF Submission Number.
func ValidCSN(s string) bool { return reCSN.MatchString(Normalize(s)) }
