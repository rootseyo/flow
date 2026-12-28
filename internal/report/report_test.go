package report

import (
	"testing"
	"time"
)

func TestParsePeriod(t *testing.T) {
	p, err := ParsePeriod("2026-12-01", "2026-12-31", "Asia/Seoul")
	if err != nil || p.since.UTC().Format(time.RFC3339) != "2026-11-30T15:00:00Z" || p.until.UTC().Format(time.RFC3339) != "2026-12-31T15:00:00Z" {
		t.Fatalf("%v %v %v", p.since, p.until, err)
	}
	// Days with a clock change are still whole days.
	p, err = ParsePeriod("2026-03-29", "2026-03-29", "Europe/Berlin")
	if err != nil || p.until.Sub(p.since) != 23*time.Hour {
		t.Fatalf("%v %v", p.until.Sub(p.since), err)
	}
	if _, err := ParsePeriod("2028-01-01", "2028-12-31", "UTC"); err != nil {
		t.Fatal("a leap year must fit")
	}
	for _, bad := range [][2]string{
		{"", ""}, {"2026-12-02", "2026-12-01"}, {"2026-1-1", "2026-12-01"}, {"2026-02-30", "2026-03-01"},
		{"2025-01-01", "2026-01-02"}, {"1999-12-31", "2000-01-01"}, {"2026-12-01T00:00:00Z", "2026-12-02"},
	} {
		if _, err := ParsePeriod(bad[0], bad[1], "UTC"); err != ErrPeriod {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestSafe(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "Deploy": "Deploy", "a=b": "a=b", "=1+1": "'=1+1", "+82 10": "'+82 10", "-x": "'-x", "@SUM(A1)": "'@SUM(A1)",
		"\t=1": "'\t=1", "\n =1": "'\n =1", "한국어": "한국어",
	} {
		if got := safe(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}
