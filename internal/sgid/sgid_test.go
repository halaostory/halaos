package sgid

import "testing"

func TestValid(t *testing.T) {
	for _, s := range []string{"S1234567D", "s1234567d", "T0123456G", "F1234567N", "G1234567X", "M1234567K"} {
		if !ValidNRIC(s) {
			t.Errorf("%s should be valid", s)
		}
	}
	for _, s := range []string{"S1234567A", "X1234567D", "S123456D", ""} {
		if ValidNRIC(s) {
			t.Errorf("%s should be invalid", s)
		}
	}
	for _, s := range []string{"53312345A", "201812345K", "T08LL1234A"} {
		if !ValidUEN(s) {
			t.Errorf("UEN %s", s)
		}
	}
	if ValidUEN("12345") || !ValidCSN("201812345K-PTE-01") || ValidCSN("201812345K") {
		t.Error("UEN/CSN")
	}
}
