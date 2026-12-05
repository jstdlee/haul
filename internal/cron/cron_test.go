package cron

import (
	"testing"
	"time"
)

// Matches tests. Base time: 2026-12-05 03:49:00 local = Saturday.
func timeOf(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestMatches(t *testing.T) {
	sat := timeOf("2026-12-05 03:49") // Saturday
	mon := timeOf("2026-12-07 08:30") // Monday
	mar1 := timeOf("2027-03-01 04:00")
	jan31 := timeOf("2027-01-31 08:00")

	cases := []struct {
		expr string
		t    time.Time
		want bool
	}{
		{"* * * * *", sat, true},
		{"49 3 * * *", sat, true},           // exact minute+hour
		{"50 3 * * *", sat, false},          // wrong minute
		{"49 4 * * *", sat, false},          // wrong hour
		{"0 4 * * *", timeOf("2026-12-05 04:00"), true},
		{"0 4 30 * *", timeOf("2026-12-30 04:00"), true},   // dom
		{"0 4 30 * *", timeOf("2026-12-29 04:00"), false},  // wrong dom
		{"0 4 * 12 0", timeOf("2026-12-06 04:00"), true},   // Sunday (0) in Dec
		{"0 4 * 12 0", timeOf("2026-12-05 04:00"), false},  // Saturday, dow=0
		{"*/15 * * * *", timeOf("2026-12-05 03:45"), true},
		{"*/15 * * * *", timeOf("2026-12-05 03:50"), false},
		{"0 4 1-10 * *", timeOf("2026-12-05 04:00"), true},
		{"0 4 1-10 * *", timeOf("2026-12-15 04:00"), false},
		{"0 4 1,15,30 * *", timeOf("2026-12-30 04:00"), true},
		{"0 4 1,15,30 * *", timeOf("2026-12-02 04:00"), false},
		{"0 4 1 jan-mar *", mar1, true},         // month names
		{"0 4 1 jan-mar *", jan31, false},
		{"30 8 * * mon-fri", mon, true},         // weekday range
		{"30 8 * * mon-fri", sat, false},
		{"0 0 13 * fri", timeOf("2026-11-13 00:00"), true},  // both restricted: OR (Fri 13th)
		{"0 0 13 * fri", timeOf("2026-11-06 00:00"), true},  // Friday, not 13th → OR
		{"0 0 13 * fri", timeOf("2026-11-11 00:00"), false}, // neither
		{"1-5/2 * * * *", timeOf("2026-12-05 03:03"), true}, // step range
		{"1-5/2 * * * *", timeOf("2026-12-05 03:04"), false},
		{"0 4 * 1,12 1-5", timeOf("2026-12-07 04:00"), true}, // list month + dow range
	}
	for _, c := range cases {
		s, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.expr, err)
		}
		if got := s.Matches(c.t); got != c.want {
			t.Errorf("Matches(%q, %s) = %v, want %v", c.expr, c.t.Format(time.RFC3339), got, c.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []string{
		"",                       // empty
		"* * * *",                // 4 fields
		"* * * * * *",            // 6 fields
		"60 * * * *",             // minute out of range
		"* 24 * * *",             // hour out of range
		"* * 0 * *",              // dom starts at 1
		"* * * 13 *",             // month out of range
		"* * * * 7",              // dow out of range
		"5-1 * * * *",            // reversed range
		"*/0 * * * *",            // zero step
		"abc * * * *",            // garbage
		"1,,2 * * * *",           // empty list element
		"* * * novx *",           // bad name
	}
	for _, expr := range cases {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q): expected error, got nil", expr)
		}
	}
}

func TestNextSequenced(t *testing.T) {
	s, err := Parse("0 4 * * *") // daily 04:00
	if err != nil {
		t.Fatal(err)
	}
	start := timeOf("2026-12-05 03:49")
	want := []string{"2026-12-05 04:00", "2026-12-06 04:00", "2026-12-07 04:00"}
	got := s.NextN(start, 3)
	if len(got) != 3 {
		t.Fatalf("NextN len = %d, want 3", len(got))
	}
	for i, w := range want {
		if g := got[i].Format("2006-01-02 15:04"); g != w {
			t.Errorf("NextN[%d] = %s, want %s", i, g, w)
		}
	}
}

func TestNextDomDowOR(t *testing.T) {
	// both dom and dow restricted → OR semantics
	s, err := Parse("0 0 1 * 0") // 1st of month OR Sundays
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-05 is a Saturday; next match should be 2026-12-06 (Sunday)
	next := s.Next(timeOf("2026-12-05 10:00"))
	if next.Format("2006-01-02") != "2026-12-06" {
		t.Errorf("next = %s, want 2026-12-06 (Sunday)", next.Format("2006-01-02"))
	}
	next = s.Next(timeOf("2026-12-06 10:00"))
	if next.Format("2006-01-02") != "2026-12-13" {
		t.Errorf("next after Sunday = %s, want 2026-12-13 (next Sunday)", next.Format("2006-01-02"))
	}
}

func TestNextStepMinutes(t *testing.T) {
	s, err := Parse("*/10 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	start := timeOf("2026-12-05 03:49")
	next := s.Next(start)
	if next.Format("15:04") != "03:50" {
		t.Errorf("next = %s, want 03:50", next.Format("15:04"))
	}
}
