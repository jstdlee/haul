// Package cron implements a 5-field cron parser (standard: minute hour
// day-of-month month day-of-week) supporting "*", "*/n", ranges ("a-b"),
// lists ("a,b,c" mixing any element forms), step ranges ("a-b/n"), and
// names for months and weekdays (jan-dec, sun-sat). Standard Vixie-cron
// day-of-month / day-of-week OR semantics apply when both fields are
// restricted (neither is "*").
package cron

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Field is one parsed cron field: the set of matching integers plus a
// flag for whether the field is "*" (wildcard, unrestricted).
type Field struct {
	Wildcard bool
	Set      map[int]bool
}

// Schedule is a parsed 5-field cron expression.
type Schedule struct {
	Min, Hour, Dom, Mon, Dow Field
}

// Parse parses a 5-field cron expression.
func Parse(expr string) (*Schedule, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron: expected 5 fields, got %d", len(fields))
	}
	min, err := parseField(fields[0], 0, 59, minuteNames)
	if err != nil {
		return nil, fmt.Errorf("cron field 1 (minute): %v", err)
	}
	hour, err := parseField(fields[1], 0, 23, nil)
	if err != nil {
		return nil, fmt.Errorf("cron field 2 (hour): %v", err)
	}
	dom, err := parseField(fields[2], 1, 31, nil)
	if err != nil {
		return nil, fmt.Errorf("cron field 3 (day-of-month): %v", err)
	}
	mon, err := parseField(fields[3], 1, 12, monthNames)
	if err != nil {
		return nil, fmt.Errorf("cron field 4 (month): %v", err)
	}
	dow, err := parseField(fields[4], 0, 6, dowNames)
	if err != nil {
		return nil, fmt.Errorf("cron field 5 (day-of-week): %v", err)
	}
	return &Schedule{Min: min, Hour: hour, Dom: dom, Mon: mon, Dow: dow}, nil
}

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dowNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

var minuteNames = map[string]int{}

func parseField(s string, lo, hi int, names map[string]int) (Field, error) {
	f := Field{Set: map[int]bool{}}
	if s == "*" {
		f.Wildcard = true
		for i := lo; i <= hi; i++ {
			f.Set[i] = true
		}
		return f, nil
	}
	elems := strings.Split(s, ",")
	for _, e := range elems {
		if e == "" {
			return f, fmt.Errorf("empty list element in %q", s)
		}
		// split off step
		step := 1
		var rng string
		if i := strings.Index(e, "/"); i >= 0 {
			rng = e[:i]
			stepStr := e[i+1:]
			v, err := strconv.Atoi(stepStr)
			if err != nil || v < 1 {
				return f, fmt.Errorf("bad step %q", stepStr)
			}
			step = v
		} else {
			rng = e
		}
		loV, hiV, hasRange, err := parseRange(rng, lo, hi, names)
		if err != nil {
			return f, err
		}
		if strings.Contains(e, "/") {
			for i := loV; i <= hiV; i += step {
				f.Set[i] = true
			}
		} else if hasRange {
			for i := loV; i <= hiV; i++ {
				f.Set[i] = true
			}
		} else {
			f.Set[loV] = true
		}
	}
	if len(f.Set) == 0 {
		return f, fmt.Errorf("no values in %q", s)
	}
	return f, nil
}

// parseRange parses "a", "a-b", or "*". Returns the values plus whether
// the element was a range (or "*"), which matters for step handling.
func parseRange(s string, lo, hi int, names map[string]int) (a, b int, isRange bool, err error) {
	if s == "*" {
		return lo, hi, true, nil
	}
	if i := strings.Index(s, "-"); i >= 0 {
		a, err := parseValue(s[:i], lo, hi, names)
		if err != nil {
			return 0, 0, false, err
		}
		b, err := parseValue(s[i+1:], lo, hi, names)
		if err != nil {
			return 0, 0, false, err
		}
		if a > b {
			return 0, 0, false, fmt.Errorf("range %q: start > end", s)
		}
		return a, b, true, nil
	}
	v, err := parseValue(s, lo, hi, names)
	if err != nil {
		return 0, 0, false, err
	}
	return v, v, false, nil
}

func parseValue(s string, lo, hi int, names map[string]int) (int, error) {
	if names != nil {
		if v, ok := names[strings.ToLower(s)]; ok {
			if v < lo || v > hi {
				return 0, fmt.Errorf("value %q out of range [%d,%d]", s, lo, hi)
			}
			return v, nil
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("bad value %q", s)
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("value %q out of range [%d,%d]", s, lo, hi)
	}
	return v, nil
}

// Matches reports whether t matches the schedule (second resolution ignored).
func (s *Schedule) Matches(t time.Time) bool {
	if !s.Mon.Set[int(t.Month())] {
		return false
	}
	if !s.Min.Set[t.Minute()] || !s.Hour.Set[t.Hour()] {
		return false
	}
	domMatch := s.Dom.Set[t.Day()]
	// cron dow: 0=Sunday; Go: Sunday=0 too, so direct.
	dowMatch := s.Dow.Set[int(t.Weekday())]
	if s.Dom.Wildcard && s.Dow.Wildcard {
		return true
	}
	if s.Dom.Wildcard {
		return dowMatch
	}
	if s.Dow.Wildcard {
		return domMatch
	}
	// Standard cron: both restricted → OR.
	return domMatch || dowMatch
}

// Next returns the next matching time strictly after t, scanning minute
// by minute. Safe for reasonable schedules; panics-free bound of ~5 years.
func (s *Schedule) Next(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if s.Matches(t) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

// NextN returns up to n next matching times strictly after t.
func (s *Schedule) NextN(t time.Time, n int) []time.Time {
	var out []time.Time
	cur := t
	for i := 0; i < n; i++ {
		next := s.Next(cur)
		if next.IsZero() {
			break
		}
		out = append(out, next)
		cur = next
	}
	return out
}
