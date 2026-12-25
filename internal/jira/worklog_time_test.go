package jira

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/zinin/atlctl/internal/output"
)

func int64PtrForTest(v int64) *int64 {
	return &v
}

func assertCLIError(t *testing.T, err error, wantExit int, wantCode string) *output.CLIError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error (exit=%d, code=%q), got nil", wantExit, wantCode)
	}
	var ce *output.CLIError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *output.CLIError, got %T: %v", err, err)
	}
	if ce.ExitCode != wantExit {
		t.Fatalf("ExitCode = %d, want %d (msg=%q)", ce.ExitCode, wantExit, ce.Message)
	}
	if ce.Code != wantCode {
		t.Fatalf("Code = %q, want %q (msg=%q)", ce.Code, wantCode, ce.Message)
	}
	return ce
}

func assertNoCLIFlags(t *testing.T, ce *output.CLIError) {
	t.Helper()
	combined := ce.Message + " " + ce.Hint
	for _, flag := range []string{"--time", "--started", "--new-estimate", "--reduce-by", "--increase-by", "--adjust-estimate"} {
		if strings.Contains(combined, flag) {
			t.Fatalf("domain error must not mention CLI flag %q: msg=%q hint=%q", flag, ce.Message, ce.Hint)
		}
	}
}

func TestValidateWorklogID(t *testing.T) {
	valid := []struct {
		raw  string
		want string
	}{
		{"10001", "10001"},
		{"  42  ", "42"},
		{"0", "0"},
		{"\t10421\n", "10421"},
	}
	for _, tc := range valid {
		got, err := ValidateWorklogID(tc.raw)
		if err != nil {
			t.Fatalf("ValidateWorklogID(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateWorklogID(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"..",
		".",
		"12/34",
		"10a",
		"-1",
		"+1",
		"10 20",
		"../10001",
		"١٢٣", // non-ASCII Arabic-Indic digits
	}
	for _, raw := range invalid {
		_, err := ValidateWorklogID(raw)
		ce := assertCLIError(t, err, output.ExitUsage, "invalid_worklog_id")
		assertNoCLIFlags(t, ce)
	}
}

func TestParseWorklogDuration(t *testing.T) {
	cfg75 := &TimeTrackingConfig{
		Enabled:            true,
		WorkingHoursPerDay: 7.5,
		WorkingDaysPerWeek: 5,
	}

	t.Run("valid_without_config", func(t *testing.T) {
		cases := []struct {
			raw       string
			allowZero bool
			want      ParsedDuration
		}{
			{"30m", false, ParsedDuration{Raw: "30m", Seconds: 1800, KnownSeconds: true}},
			{"  1H   30M  ", false, ParsedDuration{Raw: "1h 30m", Seconds: 5400, KnownSeconds: true}},
			{"\t2h\n15m\r", false, ParsedDuration{Raw: "2h 15m", Seconds: 8100, KnownSeconds: true}},
			{"1d", false, ParsedDuration{Raw: "1d", Seconds: 0, KnownSeconds: false}},
			{"1W 2D 3H 4M", false, ParsedDuration{Raw: "1w 2d 3h 4m", Seconds: 0, KnownSeconds: false}},
			{"0m", true, ParsedDuration{Raw: "0m", Seconds: 0, KnownSeconds: true}},
			{"0h", true, ParsedDuration{Raw: "0h", Seconds: 0, KnownSeconds: true}},
			{"0d", true, ParsedDuration{Raw: "0d", Seconds: 0, KnownSeconds: false}},
			{"0w", true, ParsedDuration{Raw: "0w", Seconds: 0, KnownSeconds: false}},
		}
		for _, tc := range cases {
			got, err := ParseWorklogDuration(tc.raw, nil, tc.allowZero)
			if err != nil {
				t.Fatalf("ParseWorklogDuration(%q, nil, %v) unexpected error: %v", tc.raw, tc.allowZero, err)
			}
			if got != tc.want {
				t.Fatalf("ParseWorklogDuration(%q, nil, %v) = %+v, want %+v", tc.raw, tc.allowZero, got, tc.want)
			}
		}
	})

	t.Run("valid_with_fractional_hours_per_day_config", func(t *testing.T) {
		cases := []struct {
			raw       string
			allowZero bool
			want      ParsedDuration
		}{
			{"1d", false, ParsedDuration{Raw: "1d", Seconds: 27000, KnownSeconds: true}},
			{"1w", false, ParsedDuration{Raw: "1w", Seconds: 135000, KnownSeconds: true}},
			{"1d 2h 30m", false, ParsedDuration{Raw: "1d 2h 30m", Seconds: 36000, KnownSeconds: true}},
			{"0d", true, ParsedDuration{Raw: "0d", Seconds: 0, KnownSeconds: true}},
			{"0w", true, ParsedDuration{Raw: "0w", Seconds: 0, KnownSeconds: true}},
		}
		for _, tc := range cases {
			got, err := ParseWorklogDuration(tc.raw, cfg75, tc.allowZero)
			if err != nil {
				t.Fatalf("ParseWorklogDuration(%q, cfg75, %v) unexpected error: %v", tc.raw, tc.allowZero, err)
			}
			if got != tc.want {
				t.Fatalf("ParseWorklogDuration(%q, cfg75, %v) = %+v, want %+v", tc.raw, tc.allowZero, got, tc.want)
			}
		}
	})

	t.Run("partial_or_invalid_config_degrades_known_seconds", func(t *testing.T) {
		cfgDayOnly := &TimeTrackingConfig{WorkingHoursPerDay: 8, WorkingDaysPerWeek: 0}
		gotDay, err := ParseWorklogDuration("1d", cfgDayOnly, false)
		if err != nil {
			t.Fatalf("1d with day-only cfg: %v", err)
		}
		if !gotDay.KnownSeconds || gotDay.Seconds != 28800 {
			t.Fatalf("1d with day-only cfg = %+v, want KnownSeconds=true Seconds=28800", gotDay)
		}
		gotWeek, err := ParseWorklogDuration("1w", cfgDayOnly, false)
		if err != nil {
			t.Fatalf("1w with day-only cfg: %v", err)
		}
		if gotWeek.KnownSeconds || gotWeek.Seconds != 0 {
			t.Fatalf("1w with day-only cfg = %+v, want KnownSeconds=false", gotWeek)
		}

		for _, badCfg := range []*TimeTrackingConfig{
			{WorkingHoursPerDay: math.NaN(), WorkingDaysPerWeek: 5},
			{WorkingHoursPerDay: math.Inf(1), WorkingDaysPerWeek: 5},
			{WorkingHoursPerDay: -8, WorkingDaysPerWeek: 5},
			{WorkingHoursPerDay: 1e20, WorkingDaysPerWeek: 5},
		} {
			got, err := ParseWorklogDuration("1d", badCfg, false)
			if err != nil {
				t.Fatalf("1d with bad cfg %+v: unexpected error %v", badCfg, err)
			}
			if got.KnownSeconds {
				t.Fatalf("1d with bad cfg %+v: want KnownSeconds=false, got %+v", badCfg, got)
			}
		}
	})

	t.Run("invalid", func(t *testing.T) {
		cases := []struct {
			raw          string
			cfg          *TimeTrackingConfig
			allowZero    bool
			wantHintPart string
		}{
			{"", nil, false, ""},
			{"   ", nil, false, ""},
			{"30", nil, false, "30m"},
			{"0", nil, true, "30m"},
			{"0", cfg75, true, "30m"},
			{"0m", nil, false, ""},
			{"0d", nil, false, ""},
			{"0d", cfg75, false, ""},
			{"0h 0m", nil, false, ""},
			{"1.5h", nil, false, "1h 30m"},
			{"1,5h", nil, false, "1h 30m"},
			{"1h 2h", nil, false, ""},
			{"1h 2H", nil, false, ""},
			{"+30m", nil, false, ""},
			{"-30m", nil, false, ""},
			{"1_0m", nil, false, ""},
			{"1e2m", nil, false, ""},
			{"30s", nil, false, ""},
			{"1h30m", nil, false, ""},
			{"9999999999999999999w", nil, false, ""},
			{"9999999999999999999w", cfg75, false, ""},
			{"9223372036854775807m", nil, false, ""},
			{"2562047788015215h 100m", nil, false, ""},
			{"9223372036854775807m 1d", nil, false, ""},
			{"1000000000000000d", cfg75, false, ""},
			{"1h\u00a030m", nil, false, ""},
		}
		for _, tc := range cases {
			_, err := ParseWorklogDuration(tc.raw, tc.cfg, tc.allowZero)
			ce := assertCLIError(t, err, output.ExitUsage, "invalid_duration")
			assertNoCLIFlags(t, ce)
			if tc.wantHintPart != "" && !strings.Contains(ce.Hint, tc.wantHintPart) {
				t.Fatalf("ParseWorklogDuration(%q) hint = %q, want substring %q", tc.raw, ce.Hint, tc.wantHintPart)
			}
		}
	})
}

func TestFormatDurations(t *testing.T) {
	hmCases := []struct {
		sec  int64
		want string
	}{
		{-10, "0m"},
		{0, "0m"},
		{45, "45s"},
		{60, "1m"},
		{90, "1m 30s"},
		{1800, "30m"},
		{3600, "1h"},
		{3645, "1h 45s"},
		{5400, "1h 30m"},
		{5415, "1h 30m 15s"},
	}
	for _, tc := range hmCases {
		if got := FormatDurationHM(tc.sec); got != tc.want {
			t.Fatalf("FormatDurationHM(%d) = %q, want %q", tc.sec, got, tc.want)
		}
	}

	cfg75 := &TimeTrackingConfig{
		Enabled:            true,
		WorkingHoursPerDay: 7.5,
		WorkingDaysPerWeek: 5,
	}
	cfgCases := []struct {
		sec  int64
		cfg  *TimeTrackingConfig
		want string
	}{
		{0, cfg75, "0m"},
		{45, cfg75, "45s"},
		{27000, cfg75, "1d"},
		{36000, cfg75, "1d 2h 30m"},
		{135000, cfg75, "1w"},
		{162090, cfg75, "1w 1d 1m 30s"},
		{36000, nil, "10h"},
		{36000, &TimeTrackingConfig{WorkingHoursPerDay: 0, WorkingDaysPerWeek: 5}, "10h"},
		{36000, &TimeTrackingConfig{WorkingHoursPerDay: 7.5, WorkingDaysPerWeek: 0}, "10h"},
		{36000, &TimeTrackingConfig{WorkingHoursPerDay: math.NaN(), WorkingDaysPerWeek: 5}, "10h"},
		{36000, &TimeTrackingConfig{WorkingHoursPerDay: 7.5, WorkingDaysPerWeek: math.Inf(1)}, "10h"},
	}
	for _, tc := range cfgCases {
		if got := FormatDurationWithConfig(tc.sec, tc.cfg); got != tc.want {
			t.Fatalf("FormatDurationWithConfig(%d, %+v) = %q, want %q", tc.sec, tc.cfg, got, tc.want)
		}
	}
}

func TestParseAndFormatWorklogStarted(t *testing.T) {
	locPlus3 := time.FixedZone("UTC+3", 3*3600)

	valid := []struct {
		raw      string
		loc      *time.Location
		wantWire string
	}{
		{"2026-12-24 10:00", locPlus3, "2026-12-24T10:00:00.000+0300"},
		{"  2026-12-24T10:00:30  ", locPlus3, "2026-12-24T10:00:30.000+0300"},
		{"2026-12-24 10:00:45", locPlus3, "2026-12-24T10:00:45.000+0300"},
		{"2026-12-24T10:00", locPlus3, "2026-12-24T10:00:00.000+0300"},
		{"2026-12-24T10:00:00Z", locPlus3, "2026-12-24T10:00:00.000+0000"},
		{"2026-12-24 10:00Z", locPlus3, "2026-12-24T10:00:00.000+0000"},
		{"2026-12-24 10:00+03:00", time.UTC, "2026-12-24T10:00:00.000+0300"},
		{"2026-12-24T10:00:00.123-0500", locPlus3, "2026-12-24T10:00:00.123-0500"},
		{"2026-12-24T10:00:00.456+03:00", time.UTC, "2026-12-24T10:00:00.456+0300"},
		{"2026-12-24 10:00:00,789-04:00", time.UTC, "2026-12-24T10:00:00.789-0400"},
		{"2026-12-24 10:00-0500", time.UTC, "2026-12-24T10:00:00.000-0500"},
	}
	for _, tc := range valid {
		parsed, err := ParseWorklogStarted(tc.raw, tc.loc)
		if err != nil {
			t.Fatalf("ParseWorklogStarted(%q) unexpected error: %v", tc.raw, err)
		}
		got := FormatJiraStarted(parsed)
		if got != tc.wantWire {
			t.Fatalf("FormatJiraStarted(ParseWorklogStarted(%q)) = %q, want %q", tc.raw, got, tc.wantWire)
		}
		if strings.HasSuffix(got, "Z") {
			t.Fatalf("FormatJiraStarted(%q) must never end with Z: %q", tc.raw, got)
		}
	}

	// nil location defaults to time.Local without panicking.
	localParsed, err := ParseWorklogStarted("2026-12-24 10:00", nil)
	if err != nil {
		t.Fatalf("ParseWorklogStarted with nil loc: %v", err)
	}
	if localParsed.Location() != time.Local {
		t.Fatalf("nil loc parsed location = %v, want %v", localParsed.Location(), time.Local)
	}

	t.Run("dst_spring_forward_wall_clock", func(t *testing.T) {
		berlin, err := time.LoadLocation("Europe/Berlin")
		if err != nil {
			t.Skipf("Europe/Berlin timezone unavailable: %v", err)
		}
		parsed, err := ParseWorklogStarted("2026-03-29 02:30", berlin)
		if err != nil {
			t.Fatalf("ParseWorklogStarted DST gap unexpected error: %v", err)
		}
		got := FormatJiraStarted(parsed)
		const want = "2026-03-29T03:30:00.000+0200"
		if got != want {
			t.Fatalf("FormatJiraStarted(ParseWorklogStarted(%q, Europe/Berlin)) = %q, want %q", "2026-03-29 02:30", got, want)
		}
	})

	invalid := []string{
		"",
		"   ",
		"2026-12-24",
		"2026-12-24Z",
		"2026-12-24 10:00:00.123",
		"2026-12-24T10:00:00.000",
		"2026-12-24 10:00:00,456",
		"2026-12-24T10:00+25:00",
		"2026-12-24T10:00+24:00",
		"2026-12-24T10:00+03:60",
		"2026-12-24 10:00-0060",
		"yesterday",
		"2026/12/24 10:00",
		// Relative formats added to read filters later must not leak into worklog timestamps.
		"7d",
		"now",
	}
	for _, raw := range invalid {
		_, err := ParseWorklogStarted(raw, locPlus3)
		ce := assertCLIError(t, err, output.ExitUsage, "invalid_started")
		assertNoCLIFlags(t, ce)
	}
}

func TestComputeRemainingEstimate(t *testing.T) {
	dur := func(raw string, cfg *TimeTrackingConfig, allowZero bool) *ParsedDuration {
		t.Helper()
		p, err := ParseWorklogDuration(raw, cfg, allowZero)
		if err != nil {
			t.Fatalf("ParseWorklogDuration(%q): %v", raw, err)
		}
		return &p
	}

	cfg8 := &TimeTrackingConfig{Enabled: true, WorkingHoursPerDay: 8, WorkingDaysPerWeek: 5}

	checkSec := func(t *testing.T, label string, got, want *int64) {
		t.Helper()
		if want == nil {
			if got != nil {
				t.Fatalf("%s = %d, want nil", label, *got)
			}
			return
		}
		if got == nil {
			t.Fatalf("%s = nil, want %d", label, *want)
		}
		if *got != *want {
			t.Fatalf("%s = %d, want %d", label, *got, *want)
		}
	}

	cases := []struct {
		name        string
		op          WorklogOp
		current     TimeTracking
		adjust      AdjustEstimate
		oldSpentSec int64
		newSpent    *ParsedDuration
		cfg         *TimeTrackingConfig
		want        EstimatePreview
	}{
		{
			name:     "add_auto_subtracts_remaining",
			op:       WorklogOpAdd,
			current:  TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:   AdjustEstimate{Mode: "auto"},
			newSpent: dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "3h 30m",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(12600),
			},
		},
		{
			name:     "add_auto_unestimated_becomes_0m",
			op:       WorklogOpAdd,
			current:  TimeTracking{},
			adjust:   AdjustEstimate{Mode: "auto"},
			newSpent: dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "0m",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(0),
			},
		},
		{
			name:     "add_auto_clamps_to_zero",
			op:       WorklogOpAdd,
			current:  TimeTracking{RemainingEstimate: "15m", RemainingEstimateSeconds: int64PtrForTest(900)},
			adjust:   AdjustEstimate{Mode: "auto"},
			newSpent: dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "15m",
				AfterDisplay:  "0m",
				BeforeSeconds: int64PtrForTest(900),
				AfterSeconds:  int64PtrForTest(0),
			},
		},
		{
			name:     "add_auto_unknown_seconds_server_calculated",
			op:       WorklogOpAdd,
			current:  TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:   AdjustEstimate{Mode: "auto"},
			newSpent: dur("1d", nil, false),
			want: EstimatePreview{
				BeforeDisplay:    "4h",
				AfterDisplay:     "server-calculated",
				BeforeSeconds:    int64PtrForTest(14400),
				AfterSeconds:     nil,
				ServerCalculated: true,
			},
		},
		{
			name:     "add_leave_with_remaining",
			op:       WorklogOpAdd,
			current:  TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:   AdjustEstimate{Mode: "leave"},
			newSpent: dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "4h",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(14400),
				Unchanged:     true,
			},
		},
		{
			name:     "add_leave_unestimated",
			op:       WorklogOpAdd,
			current:  TimeTracking{},
			adjust:   AdjustEstimate{Mode: "leave"},
			newSpent: dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "—",
				BeforeSeconds: nil,
				AfterSeconds:  nil,
				Unchanged:     true,
			},
		},
		{
			name:    "add_new_2h",
			op:      WorklogOpAdd,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "new", NewEstimate: "2h", NewEstimateParsed: dur("2h", nil, true)},
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "2h",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(7200),
			},
		},
		{
			name:    "add_new_0m",
			op:      WorklogOpAdd,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "new", NewEstimate: "0m", NewEstimateParsed: dur("0m", nil, true)},
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "0m",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(0),
			},
		},
		{
			name:    "add_new_unknown_seconds_uses_raw",
			op:      WorklogOpAdd,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "new", NewEstimate: "1d", NewEstimateParsed: dur("1d", nil, true)},
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "1d",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  nil,
			},
		},
		{
			name:    "add_manual_reduce_by",
			op:      WorklogOpAdd,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "manual", ReduceBy: "1h", ReduceByParsed: dur("1h", nil, false)},
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "3h",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(10800),
			},
		},
		{
			name:    "add_manual_reduce_by_unestimated",
			op:      WorklogOpAdd,
			current: TimeTracking{},
			adjust:  AdjustEstimate{Mode: "manual", ReduceBy: "1h", ReduceByParsed: dur("1h", nil, false)},
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "0m",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(0),
			},
		},
		{
			name:        "edit_auto_increase_spent_reduces_remaining",
			op:          WorklogOpEdit,
			current:     TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			newSpent:    dur("1h", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "3h 30m",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(12600),
			},
		},
		{
			name:        "edit_auto_decrease_spent_increases_remaining",
			op:          WorklogOpEdit,
			current:     TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 3600,
			newSpent:    dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "4h 30m",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(16200),
			},
		},
		{
			name:        "edit_auto_decrease_spent_on_unestimated",
			op:          WorklogOpEdit,
			current:     TimeTracking{},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 3600,
			newSpent:    dur("30m", nil, false),
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "30m",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(1800),
			},
		},
		{
			name:        "edit_auto_unchanged_time_with_remaining",
			op:          WorklogOpEdit,
			current:     TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			newSpent:    nil,
			want: EstimatePreview{
				BeforeDisplay: "4h",
				AfterDisplay:  "4h",
				BeforeSeconds: int64PtrForTest(14400),
				AfterSeconds:  int64PtrForTest(14400),
				Unchanged:     true,
			},
		},
		{
			name:        "edit_auto_unchanged_time_unestimated",
			op:          WorklogOpEdit,
			current:     TimeTracking{},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			newSpent:    nil,
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "0m",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(0),
				Unchanged:     false,
			},
		},
		{
			name:        "delete_auto_restores_remaining",
			op:          WorklogOpDelete,
			current:     TimeTracking{RemainingEstimate: "3h 30m", RemainingEstimateSeconds: int64PtrForTest(12600)},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			want: EstimatePreview{
				BeforeDisplay: "3h 30m",
				AfterDisplay:  "4h",
				BeforeSeconds: int64PtrForTest(12600),
				AfterSeconds:  int64PtrForTest(14400),
			},
		},
		{
			name:        "delete_auto_unestimated",
			op:          WorklogOpDelete,
			current:     TimeTracking{},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "30m",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(1800),
			},
		},
		{
			name:    "delete_manual_increase_by_unestimated",
			op:      WorklogOpDelete,
			current: TimeTracking{},
			adjust:  AdjustEstimate{Mode: "manual", IncreaseBy: "1h", IncreaseByParsed: dur("1h", nil, false)},
			want: EstimatePreview{
				BeforeDisplay: "—",
				AfterDisplay:  "1h",
				BeforeSeconds: nil,
				AfterSeconds:  int64PtrForTest(3600),
			},
		},
		{
			name:    "add_manual_reduce_by_unknown_seconds",
			op:      WorklogOpAdd,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "manual", ReduceBy: "1d", ReduceByParsed: dur("1d", nil, false)},
			want: EstimatePreview{
				BeforeDisplay:    "4h",
				AfterDisplay:     "server-calculated",
				BeforeSeconds:    int64PtrForTest(14400),
				AfterSeconds:     nil,
				ServerCalculated: true,
			},
		},
		{
			name:        "edit_auto_unknown_seconds",
			op:          WorklogOpEdit,
			current:     TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:      AdjustEstimate{Mode: "auto"},
			oldSpentSec: 1800,
			newSpent:    dur("1d", nil, false),
			want: EstimatePreview{
				BeforeDisplay:    "4h",
				AfterDisplay:     "server-calculated",
				BeforeSeconds:    int64PtrForTest(14400),
				AfterSeconds:     nil,
				ServerCalculated: true,
			},
		},
		{
			name:    "delete_manual_increase_by_unknown_seconds",
			op:      WorklogOpDelete,
			current: TimeTracking{RemainingEstimate: "4h", RemainingEstimateSeconds: int64PtrForTest(14400)},
			adjust:  AdjustEstimate{Mode: "manual", IncreaseBy: "1d", IncreaseByParsed: dur("1d", nil, false)},
			want: EstimatePreview{
				BeforeDisplay:    "4h",
				AfterDisplay:     "server-calculated",
				BeforeSeconds:    int64PtrForTest(14400),
				AfterSeconds:     nil,
				ServerCalculated: true,
			},
		},
		{
			name:     "consistent_formatting_with_8h_config",
			op:       WorklogOpAdd,
			current:  TimeTracking{RemainingEstimate: "13.5h", RemainingEstimateSeconds: int64PtrForTest(48600)},
			adjust:   AdjustEstimate{Mode: "auto"},
			newSpent: dur("30m", cfg8, false),
			cfg:      cfg8,
			want: EstimatePreview{
				BeforeDisplay: "1d 5h 30m",
				AfterDisplay:  "1d 5h",
				BeforeSeconds: int64PtrForTest(48600),
				AfterSeconds:  int64PtrForTest(46800),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeRemainingEstimate(tc.op, tc.current, tc.adjust, tc.oldSpentSec, tc.newSpent, tc.cfg)
			if got.BeforeDisplay != tc.want.BeforeDisplay {
				t.Fatalf("BeforeDisplay = %q, want %q", got.BeforeDisplay, tc.want.BeforeDisplay)
			}
			if got.AfterDisplay != tc.want.AfterDisplay {
				t.Fatalf("AfterDisplay = %q, want %q", got.AfterDisplay, tc.want.AfterDisplay)
			}
			checkSec(t, "BeforeSeconds", got.BeforeSeconds, tc.want.BeforeSeconds)
			checkSec(t, "AfterSeconds", got.AfterSeconds, tc.want.AfterSeconds)
			if got.Unchanged != tc.want.Unchanged {
				t.Fatalf("Unchanged = %v, want %v", got.Unchanged, tc.want.Unchanged)
			}
			if got.ServerCalculated != tc.want.ServerCalculated {
				t.Fatalf("ServerCalculated = %v, want %v", got.ServerCalculated, tc.want.ServerCalculated)
			}
		})
	}
}

func TestFindDuplicateWorklogs(t *testing.T) {
	makeWL := func(id string, author *User, startedRaw, spent string, spentSec int64) Worklog {
		st, ok := parseJiraTime(startedRaw)
		return Worklog{
			ID:               id,
			Author:           author,
			Started:          startedRaw,
			TimeSpent:        spent,
			TimeSpentSeconds: spentSec,
			startedAt:        st,
			startedOK:        ok,
		}
	}

	me := &User{Username: "ipetrov", Key: "JIRAUSER100", DisplayName: "Ivan Petrov", Active: true}
	other := &User{Username: "asmirnova", Key: "JIRAUSER200", DisplayName: "Anna Smirnova", Active: true}
	locPlus3 := time.FixedZone("UTC+3", 3*3600)
	targetStarted := time.Date(2026, 12, 25, 10, 0, 0, 0, locPlus3)

	t.Run("matches_username_key_timezone_boundary_and_equivalent_duration", func(t *testing.T) {
		existing := []Worklog{
			// 2026-12-24 20:00 UTC == 2026-12-24 23:00+03:00 (previous day -> NO match)
			makeWL("101", &User{Username: "ipetrov"}, "2026-12-24T20:00:00.000+0000", "1h", 3600),
			// 2026-12-24 22:00 UTC == 2026-12-25 01:00+03:00 (same day -> MATCH, case-insensitive username)
			makeWL("102", &User{Username: "IPetrov"}, "2026-12-24T22:00:00.000+0000", "1h", 3600),
			// Same day, matched via user key only, out of order timestamp (later than 102) -> MATCH
			makeWL("103", &User{Key: "jirauser100"}, "2026-12-25T15:00:00.000+0300", "1h", 3600),
			// Other author, same day & duration -> NO match
			makeWL("104", other, "2026-12-25T09:00:00.000+0300", "1h", 3600),
			// Different duration -> NO match
			makeWL("105", me, "2026-12-25T11:00:00.000+0300", "30m", 1800),
			// Different day -> NO match
			makeWL("106", me, "2026-12-26T10:00:00.000+0300", "1h", 3600),
			// Unparseable started -> NO match
			makeWL("107", me, "not-a-timestamp", "1h", 3600),
		}

		// Target duration "60m" has Seconds=3600, matching existing "1h" (TimeSpentSeconds=3600).
		dur, err := ParseWorklogDuration("60m", nil, false)
		if err != nil {
			t.Fatalf("ParseWorklogDuration: %v", err)
		}

		// Pass in reverse chronological order to verify chronological sorting of output.
		reversed := []Worklog{existing[2], existing[0], existing[1], existing[3], existing[4], existing[5], existing[6]}
		got := FindDuplicateWorklogs(reversed, me, targetStarted, dur)
		if len(got) != 2 {
			t.Fatalf("len(got) = %d, want 2: %+v", len(got), got)
		}
		if got[0].ID != "102" || got[1].ID != "103" {
			t.Fatalf("got IDs = [%s, %s], want [102, 103]", got[0].ID, got[1].ID)
		}
	})

	t.Run("fallback_raw_string_match_when_seconds_unknown", func(t *testing.T) {
		existing := []Worklog{
			makeWL("201", me, "2026-12-25T09:00:00.000+0300", "  1D  ", 28800),
			makeWL("202", me, "2026-12-25T11:00:00.000+0300", "2d", 57600),
		}
		dur, err := ParseWorklogDuration("1d", nil, false)
		if err != nil {
			t.Fatalf("ParseWorklogDuration: %v", err)
		}
		if dur.KnownSeconds {
			t.Fatalf("expected KnownSeconds=false for 1d without config")
		}
		got := FindDuplicateWorklogs(existing, me, targetStarted, dur)
		if len(got) != 1 || got[0].ID != "201" {
			t.Fatalf("got = %+v, want [ID=201]", got)
		}
	})

	t.Run("nil_user_returns_empty", func(t *testing.T) {
		existing := []Worklog{
			makeWL("301", me, "2026-12-25T09:00:00.000+0300", "30m", 1800),
		}
		dur, _ := ParseWorklogDuration("30m", nil, false)
		if got := FindDuplicateWorklogs(existing, nil, targetStarted, dur); len(got) != 0 {
			t.Fatalf("expected no matches for nil user, got %+v", got)
		}
	})
}

func TestWorklogTypesJSONAndStartedTime(t *testing.T) {
	st, ok := parseJiraTime("2026-12-25T10:30:00.000+0300")
	if !ok {
		t.Fatal("parseJiraTime failed")
	}
	wl := Worklog{
		ID:        "10421",
		startedAt: st,
		startedOK: true,
	}
	gotTime, gotOK := wl.StartedTime()
	if !gotOK || !gotTime.Equal(st) {
		t.Fatalf("StartedTime() = (%v, %v), want (%v, true)", gotTime, gotOK, st)
	}

	tt := TimeTracking{
		OriginalEstimate:         "4h",
		OriginalEstimateSeconds:  int64PtrForTest(14400),
		RemainingEstimateSeconds: nil,
		TimeSpent:                "0m",
		TimeSpentSeconds:         int64PtrForTest(0),
	}
	raw, err := json.Marshal(tt)
	if err != nil {
		t.Fatalf("json.Marshal(TimeTracking): %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if m["original_estimate_seconds"] != float64(14400) {
		t.Fatalf("original_estimate_seconds = %v, want 14400", m["original_estimate_seconds"])
	}
	if val, exists := m["remaining_estimate_seconds"]; !exists || val != nil {
		t.Fatalf("remaining_estimate_seconds = (%v, exists=%v), want (nil, true)", val, exists)
	}
	if val, exists := m["time_spent_seconds"]; !exists || val != float64(0) {
		t.Fatalf("time_spent_seconds = (%v, exists=%v), want (0, true)", val, exists)
	}
}

func TestCanonicalizeDuration(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{" \t\r\n ", ""},
		{"1h 30m", "1h 30m"},
		{"  1D\t 2H\n30M  ", "1d 2h 30m"},
		{"1H\u00a030M", "1h\u00a030m"},
	}
	for _, tc := range cases {
		if got := CanonicalizeDuration(tc.in); got != tc.want {
			t.Errorf("CanonicalizeDuration(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
