package catalog

// The windows of rules.json over time (batch W6, docs/web/missions.md): the periods during
// which a window is open, for the rules editor preview, the date simulator and the calendar.
// Whether it is open at an instant is decided by the game (forge.IsOpen): only the bounds
// are searched for here.

import (
	"math"
	"slices"

	"bfserver/internal/forge"
)

// Interval is an opening period, [From, To). From is IntervalAlways when the window has
// always been open, To is IntervalForever when it no longer closes.
type Interval struct {
	From int64
	To   int64
}

// Open bounds of an Interval.
const (
	IntervalAlways  = int64(math.MinInt64)
	IntervalForever = int64(math.MaxInt64)
)

// HasStart reports whether the period has a known start.
func (i Interval) HasStart() bool { return i.From != IntervalAlways }

// HasEnd reports whether the period ends.
func (i Interval) HasEnd() bool { return i.To != IntervalForever }

// Contains reports whether t is in the period.
func (i Interval) Contains(t int64) bool { return t >= i.From && t < i.To }

const weekSeconds = 7 * 86400

// calendarMargin: a window with yearly spans can stay open for months; 400 days around the
// range find the real bounds of its periods.
const calendarMargin = 400 * 86400

// mondayOf returns the Monday 00:00 UTC that opens the calendar week of t (the clock of the
// weekly slots of rules.json; 1970-01-01 was a Thursday).
func mondayOf(t int64) int64 {
	s := (t + 3*86400) % weekSeconds
	if s < 0 {
		s += weekSeconds
	}
	return t - s
}

// WindowIntervals returns the opening periods of window rule that touch [from, to), in
// order, limit at most (0: all). Each period carries its real bounds, even outside
// [from, to): a window open since a whole margin before from, or still open a whole margin
// after to, is bounded by its dates alone (open, close). The margin is a week for weekly
// slots, calendarMargin for the daily, monthly and yearly spans (extension X33).
func WindowIntervals(rule *forge.ScheduleRule, from, to int64, limit int) []Interval {
	if rule == nil || to <= from {
		return nil
	}
	margin := int64(weekSeconds)
	if forge.Walked(rule) {
		margin = calendarMargin
	}
	lo, hi := from-margin, to+margin
	cuts := []int64{lo, hi}
	add := func(t int64) {
		if t > lo && t < hi {
			cuts = append(cuts, t)
		}
	}
	if rule.Open != nil {
		add(*rule.Open)
	}
	if rule.Close != nil {
		add(*rule.Close)
	}
	if forge.Walked(rule) {
		for _, t := range forge.Boundaries(rule, lo, hi) {
			add(t)
		}
	} else if len(rule.Weekly) > 0 {
		for ws := mondayOf(lo); ws < hi; ws += weekSeconds {
			for _, span := range rule.Weekly {
				add(ws + int64(span.From)*60)
				add(ws + int64(span.To)*60)
			}
		}
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	var out []Interval
	for i := 0; i+1 < len(cuts); i++ {
		a, b := cuts[i], cuts[i+1]
		if !forge.IsOpen(rule, a) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].To == a {
			out[n-1].To = b
		} else {
			out = append(out, Interval{From: a, To: b})
		}
	}
	kept := out[:0]
	for _, iv := range out {
		if iv.To <= from || iv.From >= to {
			continue
		}
		// Open during the whole margin week: the slots cover the week, only the dates bound
		// the period.
		if iv.From == lo {
			iv.From = IntervalAlways
			if rule.Open != nil {
				iv.From = *rule.Open
			}
		}
		if iv.To == hi {
			iv.To = IntervalForever
			if rule.Close != nil {
				iv.To = *rule.Close
			}
		}
		kept = append(kept, iv)
		if limit > 0 && len(kept) == limit {
			break
		}
	}
	return kept
}

// WindowState is a window at an instant: open or not, and its bounds.
type WindowState struct {
	Open bool
	// Until: the closing time if it is open (0: it no longer closes).
	Until int64
	// Next: the next opening if it is closed (0: never again); NextEnd: the closing that
	// follows (0: no end).
	Next    int64
	NextEnd int64
	// Ended: closed forever (close has passed).
	Ended bool
}

// WindowAt returns the state of window rule at instant now, with the same functions as the
// game (forge.IsOpen, forge.NextOpening).
func WindowAt(rule *forge.ScheduleRule, now int64) WindowState {
	var st WindowState
	if rule == nil {
		return st
	}
	st.Open = forge.IsOpen(rule, now)
	if st.Open {
		if iv := WindowIntervals(rule, now, now+1, 1); len(iv) == 1 && iv[0].HasEnd() {
			st.Until = iv[0].To
		}
		return st
	}
	next, ok := forge.NextOpening(rule, now)
	if !ok {
		st.Ended = true
		return st
	}
	st.Next = next
	if iv := WindowIntervals(rule, next, next+1, 1); len(iv) == 1 && iv[0].HasEnd() {
		st.NextEnd = iv[0].To
	}
	return st
}
