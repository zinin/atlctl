package jira

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zinin/atlctl/internal/output"
)

// ParsedDuration is a validated Jira worklog duration string with optional exact seconds.
type ParsedDuration struct {
	Raw          string
	Seconds      int64
	KnownSeconds bool
}

// WorklogOp identifies which worklog mutation is being previewed or executed.
type WorklogOp uint8

const (
	WorklogOpAdd WorklogOp = iota
	WorklogOpEdit
	WorklogOpDelete
)

// AdjustEstimate configures Jira's adjustEstimate query parameter and preview inputs.
type AdjustEstimate struct {
	Mode              string
	NewEstimate       string
	NewEstimateParsed *ParsedDuration
	ReduceBy          string
	ReduceByParsed    *ParsedDuration
	IncreaseBy        string
	IncreaseByParsed  *ParsedDuration
}

// EstimatePreview describes the before/after remaining estimate effect of a worklog mutation.
type EstimatePreview struct {
	BeforeDisplay    string
	AfterDisplay     string
	BeforeSeconds    *int64
	AfterSeconds     *int64
	Unchanged        bool
	ServerCalculated bool
}

const (
	jiraStartedLayout = "2006-01-02T15:04:05.000-0700"
	worklogStartedHnt = "include both date and time, e.g. 2026-12-24 10:00 or 2026-12-24T10:00:00+03:00"
	floatInt64Limit   = float64(uint64(1) << 63)
)

var (
	durationTokenRe      = regexp.MustCompile(`^[0-9]+[wdhmWDHM]$`)
	durationDecimalRe    = regexp.MustCompile(`^[0-9]+[.,][0-9]+[wdhmWDHM]$`)
	durationBareNumberRe = regexp.MustCompile(`^[0-9]+$`)

	wallStartedLayouts = []string{
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	}

	absStartedLayouts = []string{
		"2006-01-02T15:04Z07:00",
		"2006-01-02 15:04Z07:00",
		"2006-01-02T15:04-0700",
		"2006-01-02 15:04-0700",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05-0700",
	}
)

// ValidateWorklogID trims whitespace and validates that raw is a numeric Jira worklog ID.
func ValidateWorklogID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", output.NewError(output.ExitUsage, "invalid_worklog_id",
			fmt.Sprintf("invalid worklog ID %q (expected numeric ID)", raw), "")
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return "", output.NewError(output.ExitUsage, "invalid_worklog_id",
				fmt.Sprintf("invalid worklog ID %q (expected numeric ID)", raw), "")
		}
	}
	return id, nil
}

// ParseWorklogDuration validates a strict integer Jira duration string (space-separated w/d/h/m tokens
// with unique units) and computes exact seconds when possible using cfg.
func ParseWorklogDuration(raw string, cfg *TimeTrackingConfig, allowZero bool) (ParsedDuration, error) {
	tokens := splitASCIIWhitespace(raw)
	if len(tokens) == 0 {
		return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
			"duration cannot be empty", "specify units such as 30m, 1h 30m, or 1d")
	}

	daySec, dayOK, weekSec, weekOK := configDayWeekSeconds(cfg)

	seenUnit := make(map[byte]bool, 4)
	canonical := make([]string, 0, len(tokens))
	var total int64
	known := true
	hasPositive := false

	for _, tok := range tokens {
		if !durationTokenRe.MatchString(tok) {
			if durationDecimalRe.MatchString(tok) {
				return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
					fmt.Sprintf("decimal duration %q is not supported", tok),
					"use integer units, e.g. 1h 30m instead of 1.5h")
			}
			if durationBareNumberRe.MatchString(tok) {
				return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
					fmt.Sprintf("duration %q is missing a unit", tok),
					"specify units such as 30m, 1h 30m, or 1d")
			}
			return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
				fmt.Sprintf("invalid duration token %q", tok),
				"specify space-separated integer units (w, d, h, m), e.g. 30m, 1h 30m, or 1d")
		}

		numStr := tok[:len(tok)-1]
		unit := tok[len(tok)-1]
		if unit >= 'A' && unit <= 'Z' {
			unit += 'a' - 'A'
		}
		if seenUnit[unit] {
			return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
				fmt.Sprintf("duplicate duration unit %q in %q", string(unit), raw),
				"use each unit (w, d, h, m) at most once, e.g. 1h 30m")
		}
		seenUnit[unit] = true

		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil {
			return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
				fmt.Sprintf("duration %q overflows supported range", raw), "")
		}
		if n > 0 {
			hasPositive = true
		}
		canonical = append(canonical, strconv.FormatInt(n, 10)+string(unit))

		var ok bool
		switch unit {
		case 'm':
			total, ok = safeMulAdd(total, n, 60)
		case 'h':
			total, ok = safeMulAdd(total, n, 3600)
		case 'd':
			if !dayOK {
				known = false
				ok = true
			} else {
				total, ok = safeMulAdd(total, n, daySec)
			}
		case 'w':
			if !weekOK {
				known = false
				ok = true
			} else {
				total, ok = safeMulAdd(total, n, weekSec)
			}
		}
		if !ok {
			return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
				fmt.Sprintf("duration %q overflows supported range", raw), "")
		}
	}

	if !known {
		total = 0
	}
	if !allowZero {
		if !hasPositive || (known && total < 60) {
			return ParsedDuration{}, output.NewError(output.ExitUsage, "invalid_duration",
				fmt.Sprintf("duration %q must be at least 1m", raw),
				"specify at least 1m, e.g. 30m or 1h")
		}
	}

	return ParsedDuration{
		Raw:          strings.Join(canonical, " "),
		Seconds:      total,
		KnownSeconds: known,
	}, nil
}

// FormatDurationHM formats non-negative seconds as hours and minutes (preserving any leftover seconds).
func FormatDurationHM(seconds int64) string {
	if seconds <= 0 {
		return "0m"
	}
	var parts []string
	if h := seconds / 3600; h > 0 {
		parts = append(parts, fmt.Sprintf("%dh", h))
		seconds %= 3600
	}
	if m := seconds / 60; m > 0 {
		parts = append(parts, fmt.Sprintf("%dm", m))
		seconds %= 60
	}
	if seconds > 0 {
		parts = append(parts, fmt.Sprintf("%ds", seconds))
	}
	return strings.Join(parts, " ")
}

// FormatDurationWithConfig formats non-negative seconds using w/d/h/m/s according to cfg,
// falling back to FormatDurationHM when cfg is nil or invalid.
func FormatDurationWithConfig(seconds int64, cfg *TimeTrackingConfig) string {
	if seconds <= 0 {
		return "0m"
	}
	daySec, dayOK, weekSec, weekOK := configDayWeekSeconds(cfg)
	if !dayOK || !weekOK || weekSec < daySec {
		return FormatDurationHM(seconds)
	}

	var parts []string
	if w := seconds / weekSec; w > 0 {
		parts = append(parts, fmt.Sprintf("%dw", w))
		seconds %= weekSec
	}
	if d := seconds / daySec; d > 0 {
		parts = append(parts, fmt.Sprintf("%dd", d))
		seconds %= daySec
	}
	if h := seconds / 3600; h > 0 {
		parts = append(parts, fmt.Sprintf("%dh", h))
		seconds %= 3600
	}
	if m := seconds / 60; m > 0 {
		parts = append(parts, fmt.Sprintf("%dm", m))
		seconds %= 60
	}
	if seconds > 0 {
		parts = append(parts, fmt.Sprintf("%ds", seconds))
	}
	return strings.Join(parts, " ")
}

// ParseWorklogStarted parses a worklog started timestamp, requiring both date and time.
// Wall-clock timestamps are interpreted in loc (defaulting to time.Local).
func ParseWorklogStarted(raw string, loc *time.Location) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, output.NewError(output.ExitUsage, "invalid_started",
			"started timestamp cannot be empty", worklogStartedHnt)
	}
	if _, err := time.Parse("2006-01-02", s); err == nil {
		return time.Time{}, output.NewError(output.ExitUsage, "invalid_started",
			fmt.Sprintf("date-only timestamp %q is not allowed; time is required", s), worklogStartedHnt)
	}
	if loc == nil {
		loc = time.Local
	}

	hasFrac := fracSecondRe.MatchString(s)

	for _, layout := range wallStartedLayouts {
		t, err := time.ParseInLocation(layout, s, loc)
		if err != nil {
			continue
		}
		if hasFrac {
			return time.Time{}, output.NewError(output.ExitUsage, "invalid_started",
				fmt.Sprintf("fractional seconds in %q require an explicit timezone offset", s), worklogStartedHnt)
		}
		return t, nil
	}

	for _, layout := range absStartedLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		if m := numOffsetRe.FindStringSubmatch(s); m != nil {
			hh, err1 := strconv.Atoi(m[1])
			mm, err2 := strconv.Atoi(m[2])
			if err1 != nil || err2 != nil || hh > 23 || mm > 59 {
				return time.Time{}, output.NewError(output.ExitUsage, "invalid_started",
					fmt.Sprintf("invalid UTC offset in %q", s), worklogStartedHnt)
			}
		}
		return t, nil
	}

	return time.Time{}, output.NewError(output.ExitUsage, "invalid_started",
		fmt.Sprintf("unrecognized started timestamp %q", s), worklogStartedHnt)
}

// FormatJiraStarted formats t in Jira DC's strict worklog wire layout (2006-01-02T15:04:05.000-0700).
func FormatJiraStarted(t time.Time) string {
	return t.Format(jiraStartedLayout)
}

// ComputeRemainingEstimate calculates the previewed before/after remaining estimate
// for a worklog add, edit, or delete operation.
func ComputeRemainingEstimate(
	op WorklogOp,
	current TimeTracking,
	adjust AdjustEstimate,
	oldSpentSec int64,
	newSpent *ParsedDuration,
	cfg *TimeTrackingConfig,
) EstimatePreview {
	formatDur := func(sec int64) string {
		return FormatDurationWithConfig(sec, cfg)
	}

	var res EstimatePreview
	var base int64
	if current.RemainingEstimateSeconds != nil {
		base = *current.RemainingEstimateSeconds
		if base < 0 {
			base = 0
		}
		res.BeforeSeconds = int64Ptr(base)
		res.BeforeDisplay = formatDur(base)
	} else {
		res.BeforeDisplay = "—"
	}

	mode := strings.ToLower(strings.TrimSpace(adjust.Mode))
	if mode == "" {
		mode = "auto"
	}

	switch mode {
	case "leave":
		res.AfterDisplay = res.BeforeDisplay
		if res.BeforeSeconds != nil {
			res.AfterSeconds = int64Ptr(*res.BeforeSeconds)
		}
		res.Unchanged = true

	case "new":
		if adjust.NewEstimateParsed != nil && adjust.NewEstimateParsed.KnownSeconds {
			after := adjust.NewEstimateParsed.Seconds
			if after < 0 {
				after = 0
			}
			res.AfterSeconds = int64Ptr(after)
			res.AfterDisplay = formatDur(after)
		} else {
			disp := adjust.NewEstimate
			if disp == "" && adjust.NewEstimateParsed != nil {
				disp = adjust.NewEstimateParsed.Raw
			}
			if disp == "" {
				res.AfterDisplay = "server-calculated"
				res.ServerCalculated = true
			} else {
				res.AfterDisplay = disp
			}
		}

	case "manual":
		switch op {
		case WorklogOpAdd:
			if adjust.ReduceByParsed != nil && adjust.ReduceByParsed.KnownSeconds {
				after := clampSub(base, adjust.ReduceByParsed.Seconds)
				res.AfterSeconds = int64Ptr(after)
				res.AfterDisplay = formatDur(after)
			} else {
				res.AfterDisplay = "server-calculated"
				res.ServerCalculated = true
			}
		case WorklogOpDelete:
			if adjust.IncreaseByParsed != nil && adjust.IncreaseByParsed.KnownSeconds {
				after := safeAddSaturating(base, adjust.IncreaseByParsed.Seconds)
				res.AfterSeconds = int64Ptr(after)
				res.AfterDisplay = formatDur(after)
			} else {
				res.AfterDisplay = "server-calculated"
				res.ServerCalculated = true
			}
		default:
			res.AfterDisplay = "server-calculated"
			res.ServerCalculated = true
		}

	default: // "auto"
		switch op {
		case WorklogOpAdd:
			if newSpent != nil && newSpent.KnownSeconds {
				after := clampSub(base, newSpent.Seconds)
				res.AfterSeconds = int64Ptr(after)
				res.AfterDisplay = formatDur(after)
			} else {
				res.AfterDisplay = "server-calculated"
				res.ServerCalculated = true
			}
		case WorklogOpEdit:
			if newSpent == nil {
				after := base
				res.AfterSeconds = int64Ptr(after)
				res.AfterDisplay = formatDur(after)
				res.Unchanged = current.RemainingEstimateSeconds != nil
			} else if newSpent.KnownSeconds {
				oldSpent := oldSpentSec
				if oldSpent < 0 {
					oldSpent = 0
				}
				var after int64
				if newSpent.Seconds >= oldSpent {
					after = clampSub(base, newSpent.Seconds-oldSpent)
				} else {
					after = safeAddSaturating(base, oldSpent-newSpent.Seconds)
				}
				res.AfterSeconds = int64Ptr(after)
				res.AfterDisplay = formatDur(after)
			} else {
				res.AfterDisplay = "server-calculated"
				res.ServerCalculated = true
			}
		case WorklogOpDelete:
			spent := oldSpentSec
			if spent < 0 {
				spent = 0
			}
			after := safeAddSaturating(base, spent)
			res.AfterSeconds = int64Ptr(after)
			res.AfterDisplay = formatDur(after)
		}
	}

	return res
}

// FindDuplicateWorklogs returns existing worklogs by me on the same calendar day (in started's location)
// with the same duration as dur, ordered chronologically by started timestamp.
func FindDuplicateWorklogs(existing []Worklog, me *User, started time.Time, dur ParsedDuration) []Worklog {
	if me == nil || started.IsZero() {
		return nil
	}

	loc := started.Location()
	targetY, targetM, targetD := started.Date()
	targetRaw := CanonicalizeDuration(dur.Raw)

	type matchedEntry struct {
		wl        Worklog
		startedAt time.Time
	}
	var matches []matchedEntry

	for _, wl := range existing {
		if !sameWorklogUser(wl.Author, me) {
			continue
		}

		wlTime := wl.startedAt
		wlOK := wl.startedOK
		if !wlOK && wl.Started != "" {
			wlTime, wlOK = parseJiraTime(wl.Started)
		}
		if !wlOK {
			continue
		}

		wlY, wlM, wlD := wlTime.In(loc).Date()
		if wlY != targetY || wlM != targetM || wlD != targetD {
			continue
		}

		if dur.KnownSeconds {
			if wl.TimeSpentSeconds != dur.Seconds {
				continue
			}
		} else {
			if targetRaw == "" || CanonicalizeDuration(wl.TimeSpent) != targetRaw {
				continue
			}
		}

		matches = append(matches, matchedEntry{wl: wl, startedAt: wlTime})
	}

	if len(matches) == 0 {
		return nil
	}

	slices.SortStableFunc(matches, func(a, b matchedEntry) int {
		return a.startedAt.Compare(b.startedAt)
	})

	out := make([]Worklog, len(matches))
	for i, m := range matches {
		out[i] = m.wl
	}
	return out
}

func configDayWeekSeconds(cfg *TimeTrackingConfig) (daySec int64, dayOK bool, weekSec int64, weekOK bool) {
	if cfg == nil {
		return 0, false, 0, false
	}
	h := cfg.WorkingHoursPerDay
	if math.IsNaN(h) || math.IsInf(h, 0) || h <= 0 {
		return 0, false, 0, false
	}
	rawDay := math.Round(h * 3600)
	if math.IsNaN(rawDay) || math.IsInf(rawDay, 0) || rawDay < 1 || rawDay >= floatInt64Limit {
		return 0, false, 0, false
	}
	daySec = int64(rawDay)

	d := cfg.WorkingDaysPerWeek
	if math.IsNaN(d) || math.IsInf(d, 0) || d <= 0 {
		return daySec, true, 0, false
	}
	rawWeek := math.Round(d * float64(daySec))
	if math.IsNaN(rawWeek) || math.IsInf(rawWeek, 0) || rawWeek < 1 || rawWeek >= floatInt64Limit {
		return daySec, true, 0, false
	}
	return daySec, true, int64(rawWeek), true
}

func isASCIIWhitespace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v'
}

func splitASCIIWhitespace(s string) []string {
	return strings.FieldsFunc(s, isASCIIWhitespace)
}

// CanonicalizeDuration collapses ASCII whitespace runs to single spaces and
// lowercases a Jira duration string for comparison.
func CanonicalizeDuration(s string) string {
	tokens := splitASCIIWhitespace(s)
	for i, tok := range tokens {
		tokens[i] = strings.ToLower(tok)
	}
	return strings.Join(tokens, " ")
}

func safeMulAdd(total, n, mult int64) (int64, bool) {
	if n < 0 || mult <= 0 {
		return 0, false
	}
	if n > 0 && n > math.MaxInt64/mult {
		return 0, false
	}
	prod := n * mult
	if total > math.MaxInt64-prod {
		return 0, false
	}
	return total + prod, true
}

func clampSub(a, b int64) int64 {
	if b <= 0 {
		if a < 0 {
			return 0
		}
		return a
	}
	if a <= b {
		return 0
	}
	return a - b
}

func safeAddSaturating(a, b int64) int64 {
	if a < 0 {
		a = 0
	}
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func int64Ptr(v int64) *int64 {
	return &v
}

func sameWorklogUser(a, b *User) bool {
	if a == nil || b == nil {
		return false
	}
	aUser := strings.TrimSpace(a.Username)
	bUser := strings.TrimSpace(b.Username)
	if aUser != "" && bUser != "" && strings.EqualFold(aUser, bUser) {
		return true
	}
	aKey := strings.TrimSpace(a.Key)
	bKey := strings.TrimSpace(b.Key)
	return aKey != "" && bKey != "" && strings.EqualFold(aKey, bKey)
}
