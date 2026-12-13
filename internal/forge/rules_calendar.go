package forge

// Extension X33 (docs/intended-deviations.md): the calendar spans of a rules.json window,
// in the server's time zone (time.Local, set from TZ), next to its weekly slots (UTC):
//
//	"daily":   [{"from": "12:00", "to": "13:00"}]                 hours of every day
//	"monthly": [{"from": 1, "to": 7}]                              days of the month
//	           [{"nth": 1, "weekday": "sat", "days": 2}]           the 1st Saturday, 2 days
//	"yearly":  [{"from": "12-01 00:00", "to": "01-07 00:00"}]      dates of every year
//
// Every end is excluded, as the weekly slots' and the closing date's: 12:00 to 13:00 is
// one hour; the days of a monthly range are whole days, both included (1 to 7: from the
// 1st at 00:00 to the 8th at 00:00). A span whose end comes before its start wraps over
// midnight, the end of the month or the end of the year. A February 29 falls on March 1
// in a year that has none; days 29 to 31 are skipped in a month that has none.
//
// A window is open when its dates allow it and, for each kind of span it has, one of its
// spans of that kind is open: the kinds combine (weekly, daily, monthly, yearly: "in
// winter, from 19:00 to 21:00"), the spans of one kind add up. A window without spans is
// open between its dates, as before.
//
// When a window with calendar spans opens again or closes is found by walking from one
// boundary to the next (boundary: an instant where a span may open or close), as many
// steps as calendarStepCap allows.

import (
	"slices"
	"time"
)

// DailySpan is a slot of every day, in minutes since local midnight; From > To wraps over
// midnight.
type DailySpan struct {
	From int32
	To   int32
}

// MonthlySpan is a stretch of days of every month (local dates). Nth == 0: the days From to
// To, both included (From > To wraps over the end of the month). Nth != 0: Days days from
// the Nth Weekday of the month (1 to 5, -1 the last; Weekday 0 = Monday).
type MonthlySpan struct {
	From, To int32
	Nth      int32
	Weekday  int32
	Days     int32
}

// YearPoint is an instant of every year, local time.
type YearPoint struct {
	Month, Day, Hour, Minute int32
}

// YearlySpan is a stretch of every year, From included, To excluded; To before From wraps
// over the new year.
type YearlySpan struct {
	From YearPoint
	To   YearPoint
}

// calendarStepCap bounds a walk over boundaries: enough to cross two years of daily and
// monthly spans. Beyond it, a window that is still open never closes, one still closed
// never opens again.
const calendarStepCap = 4000

// HasCalendar reports whether the window has daily, monthly or yearly spans.
func HasCalendar(rule *ScheduleRule) bool {
	return len(rule.Daily) > 0 || len(rule.Monthly) > 0 || len(rule.Yearly) > 0
}

func (p YearPoint) key() int32 { return ((p.Month*32+p.Day)*24+p.Hour)*60 + p.Minute }

// in is the instant of the point in year y (a February 29 normalised to March 1).
func (p YearPoint) in(y int, loc *time.Location) time.Time {
	return time.Date(y, time.Month(p.Month), int(p.Day), int(p.Hour), int(p.Minute), 0, 0, loc)
}

// localDay returns local midnight of the date of t, and the local time of t.
func localDay(t int64) (time.Time, time.Time) {
	tm := time.Unix(t, 0).In(time.Local)
	return time.Date(tm.Year(), tm.Month(), tm.Day(), 0, 0, 0, 0, time.Local), tm
}

// minuteOf: the instant of minute m (since midnight) of the local date of day.
func minuteOf(day time.Time, m int32) int64 {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, int(m), 0, 0, time.Local).Unix()
}

func dailyOpen(spans []DailySpan, t int64) bool {
	day, _ := localDay(t)
	for _, s := range spans {
		from, to := minuteOf(day, s.From), minuteOf(day, s.To)
		if s.From < s.To {
			if t >= from && t < to {
				return true
			}
		} else if t >= from || t < to {
			return true
		}
	}
	return false
}

// nthWeekday is the date of the Nth weekday (0 = Monday) of the month of first (the 1st of
// a month, local midnight); false when the month has no such day.
func nthWeekday(first time.Time, nth, weekday int32) (time.Time, bool) {
	want := time.Weekday((weekday + 1) % 7)
	if nth > 0 {
		shift := (int(want) - int(first.Weekday()) + 7) % 7
		d := first.AddDate(0, 0, shift+7*int(nth-1))
		return d, d.Month() == first.Month()
	}
	last := first.AddDate(0, 1, -1)
	shift := (int(last.Weekday()) - int(want) + 7) % 7
	return last.AddDate(0, 0, -shift), true
}

func monthlyOpen(spans []MonthlySpan, t int64) bool {
	day, _ := localDay(t)
	d := int32(day.Day())
	for _, s := range spans {
		if s.Nth == 0 {
			if (s.From <= s.To && d >= s.From && d <= s.To) || (s.From > s.To && (d >= s.From || d <= s.To)) {
				return true
			}
			continue
		}
		// This month's stretch, or last month's that runs into this one.
		first := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.Local)
		for _, month := range []time.Time{first, first.AddDate(0, -1, 0)} {
			start, ok := nthWeekday(month, s.Nth, s.Weekday)
			if !ok {
				continue
			}
			end := start.AddDate(0, 0, int(s.Days))
			if !day.Before(start) && day.Before(end) {
				return true
			}
		}
	}
	return false
}

func yearlyOpen(spans []YearlySpan, t int64) bool {
	tm := time.Unix(t, 0).In(time.Local)
	for _, s := range spans {
		wraps := s.To.key() <= s.From.key()
		for y := tm.Year() - 1; y <= tm.Year(); y++ {
			from := s.From.in(y, time.Local).Unix()
			endYear := y
			if wraps {
				endYear++
			}
			if t >= from && t < s.To.in(endYear, time.Local).Unix() {
				return true
			}
		}
	}
	return false
}

// calendarOpen: for each kind of calendar span the window has, one span is open at t.
func calendarOpen(rule *ScheduleRule, t int64) bool {
	return (len(rule.Daily) == 0 || dailyOpen(rule.Daily, t)) &&
		(len(rule.Monthly) == 0 || monthlyOpen(rule.Monthly, t)) &&
		(len(rule.Yearly) == 0 || yearlyOpen(rule.Yearly, t))
}

// nextBoundary is the first instant after t where a span or a date of the window may open
// or close; KNever when there is none.
func nextBoundary(rule *ScheduleRule, t int64) int64 {
	best := KNever
	take := func(at int64) {
		if at > t && at < best {
			best = at
		}
	}
	if rule.Open != nil {
		take(*rule.Open)
	}
	if rule.Close != nil {
		take(*rule.Close)
	}
	if len(rule.Weekly) > 0 {
		s := weekSecond(t)
		for _, span := range rule.Weekly {
			for _, edge := range []int64{int64(span.From) * 60, int64(span.To) * 60} {
				delta := posMod(edge-s, kWeekSeconds)
				if delta == 0 {
					delta = kWeekSeconds
				}
				take(t + delta)
			}
		}
	}
	if r := rule.Rotation; r != nil {
		take(r.Start(r.Period(t) + 1))
	}
	day, _ := localDay(t)
	if len(rule.Daily) > 0 {
		for k := 0; k < 2; k++ {
			d := day.AddDate(0, 0, k)
			for _, span := range rule.Daily {
				take(minuteOf(d, span.From))
				take(minuteOf(d, span.To))
			}
		}
	}
	if len(rule.Monthly) > 0 {
		take(day.AddDate(0, 0, 1).Unix())
	}
	if len(rule.Yearly) > 0 {
		y := time.Unix(t, 0).In(time.Local).Year()
		for _, span := range rule.Yearly {
			for yy := y - 1; yy <= y+1; yy++ {
				take(span.From.in(yy, time.Local).Unix())
				take(span.To.in(yy, time.Local).Unix())
			}
		}
	}
	return best
}

// calendarNextOpening walks the boundaries from now to the first open instant.
func calendarNextOpening(rule *ScheduleRule, now int64) (int64, bool) {
	t := now
	if rule.Open != nil && t < *rule.Open {
		t = *rule.Open
	}
	for step := 0; step < calendarStepCap; step++ {
		if rule.Close != nil && t >= *rule.Close {
			return 0, false
		}
		if IsOpen(rule, t) {
			return t, true
		}
		next := nextBoundary(rule, t)
		if next == KNever {
			return 0, false
		}
		t = next
	}
	return 0, false
}

// calendarEntryEnd walks the boundaries from now, the window being open, to the first
// closed instant; KNever when it stays open.
func calendarEntryEnd(rule *ScheduleRule, now int64) int64 {
	t := now
	for step := 0; step < calendarStepCap; step++ {
		next := nextBoundary(rule, t)
		if next == KNever {
			return KNever
		}
		if !IsOpen(rule, next) {
			return next
		}
		t = next
	}
	return KNever
}

// Boundaries returns the instants of (from, to) where the window may open or close, in
// order: its dates, the edges of its spans (and each local midnight for monthly spans).
func Boundaries(rule *ScheduleRule, from, to int64) []int64 {
	var out []int64
	for t := from; ; {
		next := nextBoundary(rule, t)
		if next >= to || next == KNever {
			break
		}
		out = append(out, next)
		t = next
	}
	return slices.Compact(out)
}
