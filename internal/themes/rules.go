package themes

import (
	"sort"
	"strings"
	"sync"
	"time"

	"bfserver/internal/i18n"
)

// Date formats of the rules, in server time (time zone TZ, time.Local).
const (
	windowLayout = "2006-01-02 15:04"
	yearlyLayout = "01-02 15:04"
)

// ConditionKind is a kind of event condition (T4), registered at startup by cmd/bfserver
// (event rotation, rules.json window, featured gate, announcement). The same kinds designate
// what goes with a theme (Link).
type ConditionKind struct {
	Kind     string
	Label    i18n.Msg // "Event of the week", …
	Active   func(ref string, now time.Time) bool
	Options  func() []ConditionOption // what the admin offers (nil: free input)
	Describe func(ref string) string  // the name of what ref designates ("": ref as is)
	// Timeline returns the predicted occurrences of each ref between from and to, by the
	// game clocks (nil: unpredictable). It is a prediction: the service follows Active,
	// re-examined every 30 seconds.
	Timeline func(from, to time.Time) []Occurrence
	// Href returns the admin page of what ref designates ("": none).
	Href func(ref string) string
}

// ConditionOption is one choice of a condition.
type ConditionOption struct {
	Ref   string
	Label string
}

// Occurrence is a predicted occurrence of a condition: Ref (named Label) holds from Start to End.
type Occurrence struct {
	Ref   string
	Label string
	Interval
}

var conditions struct {
	sync.RWMutex
	byKind map[string]ConditionKind
	order  []string
}

// RegisterCondition adds (or replaces) a kind of event condition.
func RegisterCondition(k ConditionKind) {
	conditions.Lock()
	defer conditions.Unlock()
	if conditions.byKind == nil {
		conditions.byKind = map[string]ConditionKind{}
	}
	if _, ok := conditions.byKind[k.Kind]; !ok {
		conditions.order = append(conditions.order, k.Kind)
	}
	conditions.byKind[k.Kind] = k
}

// ConditionKinds returns the registered condition kinds, in registration order.
func ConditionKinds() []ConditionKind {
	conditions.RLock()
	defer conditions.RUnlock()
	out := make([]ConditionKind, 0, len(conditions.order))
	for _, k := range conditions.order {
		out = append(out, conditions.byKind[k])
	}
	return out
}

func conditionKind(kind string) (ConditionKind, bool) {
	conditions.RLock()
	defer conditions.RUnlock()
	k, ok := conditions.byKind[kind]
	return k, ok
}

// conditionActive reports whether the condition holds at now. An unknown kind never holds.
func conditionActive(c Condition, now time.Time) bool {
	k, ok := conditionKind(c.Kind)
	if !ok || k.Active == nil {
		return false
	}
	return k.Active(c.Ref, now)
}

// DescribeCondition returns the condition ("Event of the week: …").
func DescribeCondition(c Condition) i18n.Msg {
	k, ok := conditionKind(c.Kind)
	if !ok {
		return tr.M("unknown condition (%s)", c.Kind)
	}
	return tr.M("%s: %s", k.Label, refName(k, c.Ref))
}

// refName returns the name of what ref designates (ref as is without a known name).
func refName(k ConditionKind, ref string) string {
	if k.Describe != nil {
		if d := k.Describe(ref); d != "" {
			return d
		}
	}
	return ref
}

// ConditionHref returns the admin page of what the condition designates ("": none).
func ConditionHref(c Condition) string {
	if k, ok := conditionKind(c.Kind); ok && k.Href != nil && c.Ref != "" {
		return k.Href(c.Ref)
	}
	return ""
}

// ConditionOccurrences returns the predicted occurrences of condition c between from and to,
// joined when they touch (nil: unknown or unpredictable kind).
func ConditionOccurrences(c Condition, from, to time.Time) []Interval {
	k, ok := conditionKind(c.Kind)
	if !ok || k.Timeline == nil || c.Ref == "" {
		return nil
	}
	var ivs []Interval
	for _, o := range k.Timeline(from, to) {
		if o.Ref == c.Ref {
			ivs = append(ivs, o.Interval)
		}
	}
	return MergeIntervals(ivs)
}

// Predictable reports whether the condition kind kind has predicted occurrences.
func Predictable(kind string) bool {
	k, ok := conditionKind(kind)
	return ok && k.Timeline != nil
}

// MergeIntervals returns the intervals by start, those that touch or overlap joined.
func MergeIntervals(ivs []Interval) []Interval {
	if len(ivs) == 0 {
		return nil
	}
	ivs = append([]Interval(nil), ivs...)
	sort.SliceStable(ivs, func(i, j int) bool { return ivs[i].Start.Before(ivs[j].Start) })
	out := []Interval{ivs[0]}
	for _, iv := range ivs[1:] {
		last := &out[len(out)-1]
		if !iv.Start.After(last.End) {
			if iv.End.After(last.End) {
				last.End = iv.End
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

// ValidateRule reports whether the rule is complete and readable. The message says what to fix.
func ValidateRule(rule, starts, ends string, cond Condition, loc *time.Location) error {
	switch rule {
	case RuleManual:
		return nil
	case RuleWindow:
		a, err := time.ParseInLocation(windowLayout, strings.TrimSpace(starts), loc)
		if err != nil {
			return invalid(tr.N("Start: a date and a time in the format 2026-12-01 00:00."))
		}
		b, err := time.ParseInLocation(windowLayout, strings.TrimSpace(ends), loc)
		if err != nil {
			return invalid(tr.N("End: a date and a time in the format 2026-12-31 23:59."))
		}
		if !b.After(a) {
			return invalid(tr.N("The end must come after the start."))
		}
		return nil
	case RuleYearly:
		a, err := parseYearly(starts)
		if err != nil {
			return invalid(tr.N("Start: a day and a time in the format 12-01 00:00 (month-day hour:minute)."))
		}
		b, err := parseYearly(ends)
		if err != nil {
			return invalid(tr.N("End: a day and a time in the format 12-31 23:59 (month-day hour:minute)."))
		}
		if a == b {
			return invalid(tr.N("The start and the end are the same instant."))
		}
		return nil
	case RuleEvent:
		if _, ok := conditionKind(cond.Kind); !ok {
			return invalid(tr.N("Choose a condition (event, mission or gate)."))
		}
		if strings.TrimSpace(cond.Ref) == "" {
			return invalid(tr.N("Choose what the condition designates."))
		}
		return nil
	}
	return invalid(tr.M("Unknown rule: %s.", rule))
}

// yearly is an instant "month-day hour:minute" without a year (a February 29 falls on March
// 1st of a non-leap year).
type yearly struct{ month, day, hour, minute int }

func parseYearly(s string) (yearly, error) {
	t, err := time.Parse(yearlyLayout, strings.TrimSpace(s))
	if err != nil {
		return yearly{}, err
	}
	return yearly{int(t.Month()), t.Day(), t.Hour(), t.Minute()}, nil
}

func (y yearly) in(year int, loc *time.Location) time.Time {
	return time.Date(year, time.Month(y.month), y.day, y.hour, y.minute, 0, 0, loc)
}

func (y yearly) key() int { return ((y.month*32+y.day)*24+y.hour)*60 + y.minute }

func (y yearly) less(o yearly) bool { return y.key() < o.key() }

// Interval is an occurrence of a theme, [Start, End); the end of a rule is the last minute
// included (12-31 23:59: until midnight).
type Interval struct {
	Start, End time.Time
}

// occurrences returns the occurrences of a theme that touch [from, to). None for the manual
// rule; those of an event condition are predicted by its Timeline (none if it is
// unpredictable).
func (t *Theme) occurrences(from, to time.Time, loc *time.Location) []Interval {
	var out []Interval
	switch t.Rule {
	case RuleEvent:
		for _, iv := range ConditionOccurrences(t.Condition, from, to) {
			if iv.End.After(from) && iv.Start.Before(to) {
				out = append(out, iv)
			}
		}
	case RuleWindow:
		a, err1 := time.ParseInLocation(windowLayout, strings.TrimSpace(t.Starts), loc)
		b, err2 := time.ParseInLocation(windowLayout, strings.TrimSpace(t.Ends), loc)
		if err1 == nil && err2 == nil {
			iv := Interval{a, b.Add(time.Minute)}
			if iv.End.After(from) && iv.Start.Before(to) {
				out = append(out, iv)
			}
		}
	case RuleYearly:
		a, err1 := parseYearly(t.Starts)
		b, err2 := parseYearly(t.Ends)
		if err1 != nil || err2 != nil {
			return nil
		}
		wraps := b.less(a) // straddles the new year
		for y := from.In(loc).Year() - 1; y <= to.In(loc).Year()+1; y++ {
			start := a.in(y, loc)
			endYear := y
			if wraps {
				endYear = y + 1
			}
			iv := Interval{start, b.in(endYear, loc).Add(time.Minute)}
			if iv.End.After(from) && iv.Start.Before(to) {
				out = append(out, iv)
			}
		}
	}
	return out
}

// activeAt reports whether the theme is active at now (ignoring Enabled), and since when.
func (t *Theme) activeAt(now time.Time, loc *time.Location) (bool, time.Time) {
	switch t.Rule {
	case RuleManual:
		return true, time.Unix(t.UpdatedAt, 0)
	case RuleEvent:
		return conditionActive(t.Condition, now), time.Unix(t.UpdatedAt, 0)
	}
	for _, iv := range t.occurrences(now, now.Add(time.Nanosecond), loc) {
		if !now.Before(iv.Start) && now.Before(iv.End) {
			return true, iv.Start
		}
	}
	return false, time.Time{}
}

// cand is a theme active at an instant, and since when.
type cand struct {
	t     *Theme
	since time.Time
}

// choose returns the theme the calendar serves at now among themes (enabled, with at least
// one file or a title background): the highest priority, then the most recent occurrence,
// then the smallest id. nil: none.
func choose(themes []*Theme, now time.Time, loc *time.Location) *Theme {
	var cs []cand
	for _, t := range themes {
		if !t.Enabled || !t.serves() {
			continue
		}
		if ok, since := t.activeAt(now, loc); ok {
			cs = append(cs, cand{t, since})
		}
	}
	return first(cs)
}

// first returns the theme that wins among those active at the same time (nil: none).
func first(cs []cand) *Theme {
	if len(cs) == 0 {
		return nil
	}
	cs = append([]cand(nil), cs...)
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].t.Priority != cs[j].t.Priority {
			return cs[i].t.Priority > cs[j].t.Priority
		}
		if !cs[i].since.Equal(cs[j].since) {
			return cs[i].since.After(cs[j].since)
		}
		return cs[i].t.ID < cs[j].t.ID
	})
	return cs[0].t
}

// serves reports whether the theme changes anything (a file, or the title screen background).
func (t *Theme) serves() bool {
	for _, f := range t.Files {
		if !f.Empty() {
			return true
		}
	}
	return !t.Wallpaper.Empty()
}

// nextChange returns the next start or end of an occurrence of an enabled theme, dated or
// predicted (event condition), after now (zero: none in the coming year). A prediction is
// not binding: the service checks the conditions every 30 seconds.
func nextChange(themes []*Theme, now time.Time, loc *time.Location) time.Time {
	var best time.Time
	for _, t := range themes {
		if !t.Enabled {
			continue
		}
		for _, iv := range t.occurrences(now, now.AddDate(1, 0, 1), loc) {
			for _, b := range []time.Time{iv.Start, iv.End} {
				if b.After(now) && (best.IsZero() || b.Before(best)) {
					best = b
				}
			}
		}
	}
	return best
}

// DescribeRule returns the rule, for the admin lists.
func DescribeRule(t *Theme) i18n.Msg {
	switch t.Rule {
	case RuleManual:
		return tr.N("by hand")
	case RuleWindow:
		return tr.M("from %s to %s", t.Starts, t.Ends)
	case RuleYearly:
		return tr.M("every year, from %s to %s", yearlyText(t.Starts), yearlyText(t.Ends))
	case RuleEvent:
		return tr.M("during: %s", DescribeCondition(t.Condition))
	}
	return i18n.Msg{Domain: tr, ID: t.Rule} // not a msgid: shown as it is
}

// months are the names of the months, for the yearly rules.
var months = []i18n.Msg{{}, tr.N("January"), tr.N("February"), tr.N("March"), tr.N("April"), tr.N("May"),
	tr.N("June"), tr.N("July"), tr.N("August"), tr.N("September"), tr.N("October"), tr.N("November"),
	tr.N("December")}

// yearlyText returns a yearly instant "month-day hour:minute" in words ("1 December at 00:00").
func yearlyText(s string) i18n.Msg {
	y, err := parseYearly(s)
	if err != nil {
		return i18n.Msg{Domain: tr, ID: s} // not a msgid: shown as it is
	}
	if y.day == 1 {
		return tr.M("1 %s at %02d:%02d##first day", months[y.month], y.hour, y.minute)
	}
	return tr.M("%d %s at %02d:%02d", y.day, months[y.month], y.hour, y.minute)
}
