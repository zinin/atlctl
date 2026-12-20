package jira

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type timeUnit uint8

const (
	unitDay timeUnit = iota
	unitMinute
	unitSecond
	unitExact
)

// TimeBound is a parsed time filter boundary with precision-based inclusive interval semantics.
type TimeBound struct {
	wall bool
	at   time.Time
	unit timeUnit
}

type boundLayout struct {
	layout string
	unit   timeUnit
}

var (
	wallBoundLayouts = []boundLayout{
		{"2006-01-02", unitDay},
		{"2006-01-02T15:04", unitMinute},
		{"2006-01-02 15:04", unitMinute},
		{"2006-01-02T15:04:05", unitSecond},
		{"2006-01-02 15:04:05", unitSecond},
	}

	absBoundLayouts = []boundLayout{
		{"2006-01-02T15:04Z07:00", unitMinute},
		{"2006-01-02 15:04Z07:00", unitMinute},
		{"2006-01-02T15:04-0700", unitMinute},
		{"2006-01-02 15:04-0700", unitMinute},
		{"2006-01-02T15:04:05Z07:00", unitSecond},
		{"2006-01-02 15:04:05Z07:00", unitSecond},
		{"2006-01-02T15:04:05-0700", unitSecond},
		{"2006-01-02 15:04:05-0700", unitSecond},
	}

	jiraTimeLayouts = []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05.999999999-0700",
	}

	fracSecondRe = regexp.MustCompile(`:\d{2}[.,]\d+`)
	numOffsetRe  = regexp.MustCompile(`[+-](\d{2}):?(\d{2})$`)
)

// ParseTimeBound parses a wall-clock or absolute date/time boundary.
func ParseTimeBound(raw string) (TimeBound, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return TimeBound{}, fmt.Errorf("unrecognized date or time %q", s)
	}
	hasFrac := fracSecondRe.MatchString(s)

	for _, bl := range wallBoundLayouts {
		t, err := time.Parse(bl.layout, s)
		if err != nil {
			continue
		}
		if hasFrac {
			return TimeBound{}, fmt.Errorf("fractional seconds in %q require an explicit offset", s)
		}
		return TimeBound{wall: true, at: t.UTC(), unit: bl.unit}, nil
	}

	for _, bl := range absBoundLayouts {
		t, err := time.Parse(bl.layout, s)
		if err != nil {
			continue
		}
		if m := numOffsetRe.FindStringSubmatch(s); m != nil {
			hh, err1 := strconv.Atoi(m[1])
			mm, err2 := strconv.Atoi(m[2])
			if err1 != nil || err2 != nil || hh > 23 || mm > 59 {
				return TimeBound{}, fmt.Errorf("invalid UTC offset in %q", s)
			}
		}
		unit := bl.unit
		if hasFrac {
			unit = unitExact
		}
		return TimeBound{wall: false, at: t, unit: unit}, nil
	}

	return TimeBound{}, fmt.Errorf("unrecognized date or time %q", s)
}

func (b TimeBound) start(loc *time.Location) time.Time {
	if !b.wall {
		return b.at
	}
	if loc == nil {
		loc = time.UTC
	}
	y, m, d := b.at.Date()
	hh, mm, ss := b.at.Clock()
	return time.Date(y, m, d, hh, mm, ss, b.at.Nanosecond(), loc)
}

func (b TimeBound) end(loc *time.Location) time.Time {
	s := b.start(loc)
	switch b.unit {
	case unitDay:
		return s.AddDate(0, 0, 1)
	case unitMinute:
		return s.Add(time.Minute)
	case unitSecond:
		return s.Add(time.Second)
	default:
		return s
	}
}

func recordZone(rec time.Time) *time.Location {
	_, off := rec.Zone()
	return time.FixedZone("", off)
}

// AllowsSince reports whether rec is at or after the start of b.
func (b TimeBound) AllowsSince(rec time.Time) bool {
	return !rec.Before(b.start(recordZone(rec)))
}

// AllowsUntil reports whether rec falls within or before b's inclusive interval.
func (b TimeBound) AllowsUntil(rec time.Time) bool {
	if b.unit == unitExact {
		return !rec.After(b.start(recordZone(rec)))
	}
	return rec.Before(b.end(recordZone(rec)))
}

// TimeRangeEmpty reports whether the [since, until] interval has no points in common.
// Mixed wall-clock and absolute bounds are not comparable and return false.
func TimeRangeEmpty(since, until TimeBound) bool {
	if since.wall != until.wall {
		return false
	}
	s := since.start(time.UTC)
	if until.unit == unitExact {
		return s.After(until.start(time.UTC))
	}
	return !s.Before(until.end(time.UTC))
}

func parseJiraTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range jiraTimeLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
