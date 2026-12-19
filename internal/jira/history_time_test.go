package jira

import (
	"strings"
	"testing"
	"time"
)

func mustBound(t *testing.T, s string) *TimeBound {
	t.Helper()
	b, err := ParseTimeBound(s)
	if err != nil {
		t.Fatalf("ParseTimeBound(%q): %v", s, err)
	}
	return &b
}

func jt(t *testing.T, s string) time.Time {
	t.Helper()
	v, ok := parseJiraTime(s)
	if !ok {
		t.Fatalf("parseJiraTime(%q) failed", s)
	}
	return v
}

func TestParseTimeBoundFormats(t *testing.T) {
	valid := []string{
		"2026-12-01",
		"  2026-12-01  ",
		"2026-12-01T10:00",
		"2026-12-01 10:00",
		"2026-12-01T10:00:05",
		"2026-12-01 10:00:05",
		"2026-11-28 10:05+03:00",
		"2026-12-01T10:00Z",
		"2026-12-01 10:00Z",
		"2026-12-01T10:00+0300",
		"2026-12-01 10:00+0300",
		"2026-12-01T10:00:05+03:00",
		"2026-12-01T10:00:05+0300",
		"2026-12-01 10:00:05-05:00",
		"2026-12-01T10:00:05.432+03:00",
		"2026-12-01T10:00:05.432+0300",
		"2026-12-01T10:00:05,432+03:00",
		"2026-12-01T07:00:05.5Z",
		"2026-12-01T10:00+05:45",
		"2026-12-01T10:00-12:00",
		"2026-12-01T10:00+14:00",
	}
	for _, s := range valid {
		if _, err := ParseTimeBound(s); err != nil {
			t.Fatalf("ParseTimeBound(%q) unexpected error: %v", s, err)
		}
	}

	invalid := []struct {
		raw      string
		wantPart string
	}{
		{"", "unrecognized date or time"},
		{"   ", "unrecognized date or time"},
		{"2026/12/01", "unrecognized date or time"},
		{"yesterday", "unrecognized date or time"},
		{"2026-12-01T25:00", "unrecognized date or time"},
		{"2026-12-01T10:00:05.123", "require an explicit offset"},
		{"2026-12-01T10:00:05.000", "require an explicit offset"},
		{"2026-12-01 10:00:05,432", "require an explicit offset"},
		{"01.12.2026", "unrecognized date or time"},
		{"2026-12-01Z", "unrecognized date or time"},
		{"2026-12-01T10:00+00:60", "invalid UTC offset"},
		{"2026-12-01T10:00:00+24:00", "invalid UTC offset"},
		{"2026-12-01 10:00-0060", "invalid UTC offset"},
	}
	for _, tc := range invalid {
		_, err := ParseTimeBound(tc.raw)
		if err == nil {
			t.Fatalf("ParseTimeBound(%q) must fail", tc.raw)
		}
		if !strings.Contains(err.Error(), tc.wantPart) {
			t.Fatalf("ParseTimeBound(%q) error = %q, want substring %q", tc.raw, err.Error(), tc.wantPart)
		}
		if strings.Contains(err.Error(), "--since") || strings.Contains(err.Error(), "--until") {
			t.Fatalf("ParseTimeBound(%q) error must not reference CLI flags: %q", tc.raw, err.Error())
		}
	}
}

func TestTimeBoundInclusiveIntervals(t *testing.T) {
	cases := []struct {
		bound string
		until bool
		rec   string
		want  bool
	}{
		{"2026-12-01", true, "2026-12-01T23:59:59.999+0300", true},
		{"2026-12-01", true, "2026-12-02T00:00:00.000+0300", false},
		{"2026-12-01", false, "2026-12-01T00:00:00.000+0300", true},
		{"2026-12-01", false, "2026-11-30T23:59:59.999+0300", false},
		{"2026-12-01T10:00", true, "2026-12-01T10:00:59.999+0300", true},
		{"2026-12-01T10:00", true, "2026-12-01T10:01:00.000+0300", false},
		{"2026-12-01 10:00:05", true, "2026-12-01T10:00:05.999+0500", true},
		{"2026-12-01 10:00:05", true, "2026-12-01T10:00:06.000+0500", false},
		{"2026-12-01T10:00+0300", true, "2026-12-01T10:00:59.999+0300", true},
		{"2026-12-01T10:00+0300", true, "2026-12-01T10:01:00.000+0300", false},
		{"2026-12-01T10:00:05+03:00", true, "2026-12-01T10:00:05.432+0300", true},
		{"2026-12-01T10:00:05+03:00", true, "2026-12-01T10:00:06.000+0300", false},
		{"2026-12-01T10:00:05.000+03:00", true, "2026-12-01T10:00:05.432+0300", false},
		{"2026-12-01T10:00:05.432+03:00", true, "2026-12-01T10:00:05.432+0300", true},
		{"2026-12-01T10:00:05.432+03:00", true, "2026-12-01T10:00:05.433+0300", false},
		{"2026-12-01T10:00:05,432+03:00", true, "2026-12-01T10:00:05.432+0300", true},
		{"2026-12-01T10:00:05,432+03:00", true, "2026-12-01T10:00:05.433+0300", false},
		{"2026-12-01T10:00:05.432+03:00", false, "2026-12-01T10:00:05.432+0300", true},
		{"2026-12-01T10:00:05.432+03:00", false, "2026-12-01T10:00:05.431+0300", false},
		{"2026-12-01T10:00", false, "2026-12-01T10:00:00.000+0500", true},
		{"2026-12-01T10:00", false, "2026-12-01T09:59:59.000+0500", false},
		{"2026-12-01T10:00+03:00", false, "2026-12-01T12:00:00.000+0500", true},
		{"2026-12-01T10:00+03:00", false, "2026-12-01T11:59:00.000+0500", false},
		{"2026-11-28 10:05+03:00", false, "2026-11-28T10:05:00.000+0300", true},
	}
	for _, tc := range cases {
		b := mustBound(t, tc.bound)
		got := b.AllowsSince(jt(t, tc.rec))
		if tc.until {
			got = b.AllowsUntil(jt(t, tc.rec))
		}
		if got != tc.want {
			t.Fatalf("bound %q until=%v rec %q: got %v want %v", tc.bound, tc.until, tc.rec, got, tc.want)
		}
	}
}

func TestTimeRangeEmpty(t *testing.T) {
	cases := []struct {
		since, until string
		want         bool
	}{
		{"2026-12-01T15:00", "2026-12-01", false},
		{"2026-12-02", "2026-12-01", true},
		{"2026-12-01T10:00:30", "2026-12-01T10:00", false},
		{"2026-12-01T10:01", "2026-12-01T10:00", true},
		{"2026-12-01T10:00+03:00", "2026-12-01T09:00+03:00", true},
		{"2026-12-02", "2026-12-01T00:00+03:00", false}, // mixed kinds are not compared
		{"2026-12-02T00:00+03:00", "2026-12-01", false}, // mixed kinds are not compared
		{"2026-12-01T10:00:05.432+03:00", "2026-12-01T10:00:05.432+03:00", false},
		{"2026-12-01T10:00:05.433+03:00", "2026-12-01T10:00:05.432+03:00", true},
		{"2026-12-01T10:00:05+03:00", "2026-12-01T10:00:05.000+03:00", false},
		{"2026-12-01T10:00:05.999+03:00", "2026-12-01T10:00:05+03:00", false},
		{"2026-12-01T10:00:06.000+03:00", "2026-12-01T10:00:05+03:00", true},
		{"2026-12-01T12:00+05:00", "2026-12-01T10:00+03:00", false},
		{"2026-12-01T12:01+05:00", "2026-12-01T10:00+03:00", true},
	}
	for _, tc := range cases {
		if got := TimeRangeEmpty(*mustBound(t, tc.since), *mustBound(t, tc.until)); got != tc.want {
			t.Fatalf("TimeRangeEmpty(%q, %q) = %v, want %v", tc.since, tc.until, got, tc.want)
		}
	}
}

func TestNormalizeRFC3339DropsFractionButParseKeepsIt(t *testing.T) {
	if got := normalizeRFC3339("2026-12-01T09:12:45.432+0300"); got != "2026-12-01T09:12:45+03:00" {
		t.Fatalf("normalizeRFC3339 = %q", got)
	}
	if jt(t, "2026-12-01T09:12:45.432+0300").Nanosecond() != 432000000 {
		t.Fatal("parseJiraTime must keep milliseconds")
	}
	if _, ok := parseJiraTime(""); ok {
		t.Fatal("parseJiraTime(\"\") must fail")
	}
	if _, ok := parseJiraTime("not-a-timestamp"); ok {
		t.Fatal("parseJiraTime(\"not-a-timestamp\") must fail")
	}
	if got := normalizeRFC3339("  not-a-timestamp  "); got != "not-a-timestamp" {
		t.Fatalf("normalizeRFC3339 invalid = %q, want %q", got, "not-a-timestamp")
	}
	if got := normalizeRFC3339("   "); got != "" {
		t.Fatalf("normalizeRFC3339 blank = %q, want empty", got)
	}
}

func TestTimeBoundWallClockUsesRecordOffsetAcrossDST(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("cannot load Europe/Berlin: %v", err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("cannot load America/New_York: %v", err)
	}

	sinceBound := mustBound(t, "2026-03-29T02:45")
	springRec := time.Date(2026, 3, 29, 3, 30, 0, 0, berlin)
	if !sinceBound.AllowsSince(springRec) {
		t.Fatalf("AllowsSince(%v) with bound 2026-03-29T02:45 = false, want true", springRec)
	}

	untilBound := mustBound(t, "2026-11-01 01:30")
	fallParsed, err := time.Parse(time.RFC3339, "2026-11-01T01:15:00-05:00")
	if err != nil {
		t.Fatalf("time.Parse: %v", err)
	}
	fallRec := fallParsed.In(newYork)
	if !untilBound.AllowsUntil(fallRec) {
		t.Fatalf("AllowsUntil(%v) with bound 2026-11-01 01:30 = false, want true", fallRec)
	}
}
