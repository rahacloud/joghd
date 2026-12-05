// Package cron parses standard five-field cron expressions and finds the next
// time one matches in a given time zone.
//
// An expression has the fields minute, hour, day of month, month and day of
// week, each a "*", a number, a range "a-b", a step "*/n" or "a-b/n", or a
// comma-separated list of those. Months and days of week also take their
// three-letter English names, and day of week 7 is Sunday like 0. When both day
// of month and day of week are restricted, a day matches if either does, as in
// Vixie cron. The shorthands @yearly (@annually), @monthly, @weekly, @daily
// (@midnight) and @hourly are accepted too.
//
// A schedule is evaluated on the wall clock of its time zone, so "0 8 * * *"
// stays at 08:00 across a daylight saving change. A wall-clock time that a
// change skips fires once, at the end of the gap; one that a change repeats
// fires once, at its first occurrence.
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// searchYears bounds the search for the next match. An expression such as
// "0 0 30 2 *" never matches; looking further than a leap-year cycle would not
// find anything a shorter search missed.
const searchYears = 5

// field describes the bounds and names of one position in an expression.
type field struct {
	name     string
	min, max int
	names    map[string]int
}

var (
	minuteField = field{name: "minute", min: 0, max: 59}
	hourField   = field{name: "hour", min: 0, max: 23}
	domField    = field{name: "day of month", min: 1, max: 31}
	monthField  = field{name: "month", min: 1, max: 12, names: map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}}
	// Day of week accepts 7 for Sunday and folds it onto 0 after parsing.
	dowField = field{name: "day of week", min: 0, max: 7, names: map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}}
)

// shorthands maps the @-forms onto their five-field equivalents.
var shorthands = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// Schedule is a parsed cron expression. Bit i of a field's set is on when
// value i matches.
type Schedule struct {
	minutes, hours, doms, months, dows uint64

	// domStar and dowStar record a "*" in day of month or day of week, which
	// decides whether the two are combined with AND or OR.
	domStar, dowStar bool
}

// Parse parses a five-field cron expression or one of the @-shorthands.
func Parse(expr string) (Schedule, error) {
	spec := strings.TrimSpace(expr)
	if full, ok := shorthands[strings.ToLower(spec)]; ok {
		spec = full
	}

	parts := strings.Fields(spec)
	if len(parts) != 5 {
		return Schedule{}, fmt.Errorf("cron expression %q has %d fields, want 5 (minute hour day-of-month month day-of-week)",
			expr, len(parts))
	}

	var (
		s   Schedule
		err error
	)

	if s.minutes, err = parseField(parts[0], minuteField); err != nil {
		return Schedule{}, err
	}
	if s.hours, err = parseField(parts[1], hourField); err != nil {
		return Schedule{}, err
	}
	if s.doms, err = parseField(parts[2], domField); err != nil {
		return Schedule{}, err
	}
	if s.months, err = parseField(parts[3], monthField); err != nil {
		return Schedule{}, err
	}
	if s.dows, err = parseField(parts[4], dowField); err != nil {
		return Schedule{}, err
	}

	// Sunday is both 0 and 7.
	if s.dows&(1<<7) != 0 {
		s.dows = s.dows&^(1<<7) | 1
	}

	s.domStar = strings.HasPrefix(parts[2], "*")
	s.dowStar = strings.HasPrefix(parts[4], "*")

	return s, nil
}

// parseField turns one comma-separated field into its bit set.
func parseField(text string, f field) (uint64, error) {
	var set uint64

	for item := range strings.SplitSeq(text, ",") {
		bits, err := parseItem(item, f)
		if err != nil {
			return 0, fmt.Errorf("cron %s field %q: %w", f.name, text, err)
		}

		set |= bits
	}

	return set, nil
}

// parseItem parses one "*", "n", "a-b", "*/s" or "a-b/s" item.
func parseItem(item string, f field) (uint64, error) {
	rangePart, stepPart, hasStep := strings.Cut(item, "/")

	step := 1
	if hasStep {
		n, err := strconv.Atoi(stepPart)
		if err != nil || n < 1 {
			return 0, fmt.Errorf("step %q must be a positive number", stepPart)
		}

		step = n
	}

	var lo, hi int

	switch {
	case rangePart == "*":
		lo, hi = f.min, f.max
	case strings.Contains(rangePart, "-"):
		from, to, _ := strings.Cut(rangePart, "-")

		var err error
		if lo, err = f.value(from); err != nil {
			return 0, err
		}
		if hi, err = f.value(to); err != nil {
			return 0, err
		}
		if lo > hi {
			return 0, fmt.Errorf("range %q runs backwards", rangePart)
		}
	default:
		v, err := f.value(rangePart)
		if err != nil {
			return 0, err
		}

		// "5/15" means from 5 to the end in steps of 15.
		lo, hi = v, v
		if hasStep {
			hi = f.max
		}
	}

	var bits uint64
	for v := lo; v <= hi; v += step {
		bits |= 1 << v
	}

	return bits, nil
}

// value parses a number or a name and checks it against the field's bounds.
func (f field) value(text string) (int, error) {
	if v, ok := f.names[strings.ToLower(text)]; ok {
		return v, nil
	}

	v, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", text)
	}
	if v < f.min || v > f.max {
		return 0, fmt.Errorf("%d is out of range %d-%d", v, f.min, f.max)
	}

	return v, nil
}

// Next returns the first time strictly after after at which the schedule
// matches on the wall clock of loc. The bool is false when nothing matches
// within the next few years, as for "0 0 30 2 *".
func (s Schedule) Next(after time.Time, loc *time.Location) (time.Time, bool) {
	local := after.In(loc)

	// Days are walked on a UTC calendar, where every day has 24 hours, and
	// each candidate wall-clock time is placed in loc only at the end.
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	end := day.AddDate(searchYears, 0, 0)

	for ; day.Before(end); day = day.AddDate(0, 0, 1) {
		if !s.matchesDay(day) {
			continue
		}

		for h := range 24 {
			if s.hours&(1<<h) == 0 {
				continue
			}

			for m := range 60 {
				if s.minutes&(1<<m) == 0 {
					continue
				}

				if t := resolve(day.Year(), day.Month(), day.Day(), h, m, loc); t.After(after) {
					return t, true
				}
			}
		}
	}

	return time.Time{}, false
}

// matchesDay reports whether the month, day of month and day of week of day
// match.
func (s Schedule) matchesDay(day time.Time) bool {
	if s.months&(1<<int(day.Month())) == 0 {
		return false
	}

	dom := s.doms&(1<<day.Day()) != 0
	dow := s.dows&(1<<int(day.Weekday())) != 0

	if s.domStar || s.dowStar {
		return dom && dow
	}

	return dom || dow
}

// resolve places a wall-clock time in loc. A time skipped by a daylight saving
// change resolves to the end of the gap; a time the change repeats resolves to
// its first occurrence. time.Date leaves both choices unspecified, hence the
// work here.
func resolve(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)
	want := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)

	if got := wall(t); !got.Equal(want) {
		// In a gap: t landed on one side of it. The zone boundary next to t
		// on the side of the wanted time is the end of the gap.
		start, end := t.ZoneBounds()
		if got.After(want) {
			return start
		}

		return end
	}

	// In an overlap the same wall time exists one offset change earlier.
	start, _ := t.ZoneBounds()
	if start.IsZero() {
		return t
	}

	_, before := start.Add(-time.Nanosecond).Zone()
	_, now := t.Zone()

	if before > now {
		earlier := t.Add(-time.Duration(before-now) * time.Second)
		if wall(earlier).Equal(want) {
			return earlier
		}
	}

	return t
}

// wall returns the wall-clock reading of t as a UTC time, for comparing
// readings across offsets.
func wall(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}
