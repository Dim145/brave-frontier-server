package forge

// Extension X33: the daily, monthly and yearly spans of a rules.json window
// (rules_calendar.go), in the server's time zone.

import (
	"strings"
	"testing"
	"time"
)

// inZone runs the test with time.Local set to UTC+1 (the server's TZ).
func inZone(t *testing.T) *time.Location {
	t.Helper()
	zone := time.FixedZone("UTC+1", 3600)
	saved := time.Local
	time.Local = zone
	t.Cleanup(func() { time.Local = saved })
	return zone
}

func calendarRule(t *testing.T, spans string) *ScheduleRule {
	t.Helper()
	s := closesSnapshot(t, `{"id": "w", "dungeons": [1200], `+spans+`}`)
	if len(s.Schedules) != 1 {
		t.Fatalf("%d windows", len(s.Schedules))
	}
	return &s.Schedules[0]
}

func TestCalendarSpansOpen(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(y int, m time.Month, d, h, mi int) int64 { return time.Date(y, m, d, h, mi, 0, 0, zone).Unix() }
	type probe struct {
		at   int64
		open bool
	}
	cases := []struct {
		name   string
		spans  string
		probes []probe
	}{
		{"daily", `"daily": [{"from": "12:00", "to": "13:00"}, {"from": "22:00", "to": "02:00"}]`, []probe{
			{at(2026, 12, 15, 11, 59), false}, {at(2026, 12, 15, 12, 0), true}, {at(2026, 12, 15, 12, 59), true},
			{at(2026, 12, 15, 13, 0), false}, {at(2026, 12, 15, 23, 0), true}, {at(2026, 12, 16, 1, 59), true},
			{at(2026, 12, 16, 2, 0), false},
		}},
		{"days of the month", `"monthly": [{"from": 1, "to": 7}]`, []probe{
			{at(2026, 12, 1, 0, 0), true}, {at(2026, 12, 7, 23, 59), true}, {at(2026, 12, 8, 0, 0), false},
			{at(2026, 11, 30, 23, 59), false},
		}},
		{"days over the end of the month", `"monthly": [{"from": 29, "to": 2}]`, []probe{
			{at(2027, 2, 28, 12, 0), false}, {at(2027, 3, 1, 0, 0), true}, {at(2027, 3, 2, 23, 0), true},
			{at(2027, 3, 3, 0, 0), false}, {at(2027, 1, 30, 0, 0), true},
		}},
		// December 2026 starts on a Tuesday: its first Saturday is the 5th.
		{"first weekend", `"monthly": [{"nth": 1, "weekday": "sat", "days": 2}]`, []probe{
			{at(2026, 12, 4, 23, 59), false}, {at(2026, 12, 5, 0, 0), true}, {at(2026, 12, 6, 23, 59), true},
			{at(2026, 12, 7, 0, 0), false}, {at(2026, 12, 12, 12, 0), false},
		}},
		// The last Saturday of January 2027 is the 30th; three days run into February.
		{"last Saturday", `"monthly": [{"nth": -1, "weekday": "SAT", "days": 3}]`, []probe{
			{at(2027, 1, 23, 12, 0), false}, {at(2027, 1, 30, 0, 0), true}, {at(2027, 2, 1, 23, 0), true},
			{at(2027, 2, 2, 0, 0), false},
		}},
		{"winter", `"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]`, []probe{
			{at(2026, 11, 30, 23, 59), false}, {at(2026, 12, 1, 0, 0), true}, {at(2027, 1, 6, 23, 59), true},
			{at(2027, 1, 7, 0, 0), false}, {at(2027, 7, 1, 0, 0), false}, {at(2027, 12, 25, 0, 0), true},
		}},
		{"February 29", `"yearly": [{"from": "02-29 00:00", "to": "03-02 00:00"}]`, []probe{
			{at(2027, 2, 28, 12, 0), false}, {at(2027, 3, 1, 12, 0), true}, {at(2028, 2, 29, 12, 0), true},
		}},
		{"winter evenings", `"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}], "daily": [{"from": "19:00", "to": "21:00"}]`, []probe{
			{at(2026, 12, 15, 20, 0), true}, {at(2026, 12, 15, 18, 0), false}, {at(2027, 7, 15, 20, 0), false},
		}},
		{"weekly and monthly", `"weekly": [{"from": "sat 00:00", "to": "mon 00:00"}], "monthly": [{"from": 1, "to": 7}]`, []probe{
			{at(2026, 12, 5, 12, 0), true}, {at(2026, 12, 12, 12, 0), false}, {at(2026, 12, 3, 12, 0), false},
		}},
	}
	for _, tc := range cases {
		rule := calendarRule(t, tc.spans)
		for _, p := range tc.probes {
			if got := IsOpen(rule, p.at); got != p.open {
				t.Errorf("%s at %s: open %v, want %v", tc.name, time.Unix(p.at, 0).In(zone), got, p.open)
			}
		}
	}
}

func TestCalendarNextOpeningAndEnd(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(y int, m time.Month, d, h, mi int) int64 { return time.Date(y, m, d, h, mi, 0, 0, zone).Unix() }
	show := func(u int64) string { return time.Unix(u, 0).In(zone).Format("2006-01-02 15:04") }

	next := func(spans string, now, want int64, wantOK bool) {
		t.Helper()
		got, ok := NextOpening(calendarRule(t, spans), now)
		if ok != wantOK || (ok && got != want) {
			t.Errorf("NextOpening %s from %s: %s %v, want %s %v", spans, show(now), show(got), ok, show(want), wantOK)
		}
	}
	next(`"daily": [{"from": "12:00", "to": "13:00"}]`, at(2026, 12, 15, 14, 0), at(2026, 12, 16, 12, 0), true)
	next(`"daily": [{"from": "12:00", "to": "13:00"}]`, at(2026, 12, 15, 12, 30), at(2026, 12, 15, 12, 30), true)
	next(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]`, at(2027, 2, 10, 9, 0), at(2027, 12, 1, 0, 0), true)
	next(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}], "daily": [{"from": "19:00", "to": "21:00"}]`,
		at(2026, 11, 30, 22, 0), at(2026, 12, 1, 19, 0), true)
	next(`"monthly": [{"nth": 1, "weekday": "sat", "days": 2}]`, at(2026, 12, 7, 9, 0), at(2027, 1, 2, 0, 0), true)
	next(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}], "close": "2027-06-01 00:00:00"`,
		at(2027, 2, 10, 9, 0), 0, false)
	next(`"daily": [{"from": "12:00", "to": "13:00"}], "open": "2027-03-01 00:00:00"`,
		at(2026, 12, 15, 12, 30), at(2027, 3, 1, 12, 0), true)

	ends := func(spans string, now, want int64, wantOK bool) {
		t.Helper()
		s := closesSnapshot(t, `{"id": "w", "dungeons": [1200], `+spans+`}`)
		got, ok := s.DungeonClosesAt(1200, now)
		if ok != wantOK || (ok && got != want) {
			t.Errorf("DungeonClosesAt %s at %s: %s %v, want %s %v", spans, show(now), show(got), ok, show(want), wantOK)
		}
	}
	ends(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]`, at(2026, 12, 15, 9, 0), at(2027, 1, 7, 0, 0), true)
	ends(`"monthly": [{"from": 1, "to": 7}]`, at(2026, 12, 3, 9, 0), at(2026, 12, 8, 0, 0), true)
	ends(`"monthly": [{"from": 1, "to": 7}]`, at(2026, 12, 9, 9, 0), 0, false)
	ends(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}], "daily": [{"from": "19:00", "to": "21:00"}]`,
		at(2026, 12, 15, 20, 0), at(2026, 12, 15, 21, 0), true)
	// Two spans that touch: 22:00-24:00 and 00:00-02:00 make one stretch.
	ends(`"daily": [{"from": "22:00", "to": "00:00"}, {"from": "00:00", "to": "02:00"}]`,
		at(2026, 12, 15, 23, 0), at(2026, 12, 16, 2, 0), true)
	// The closing date comes first.
	ends(`"yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}], "close": "2026-12-20 00:00:00"`,
		at(2026, 12, 15, 9, 0), time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).Unix(), true)
}

func TestCalendarSpansRejected(t *testing.T) {
	resetForge(t, "")
	cases := map[string]string{
		`"daily": [{"from": "12:00", "to": "12:00"}]`:              "is empty",
		`"daily": [{"from": "12h", "to": "13:00"}]`:                "is not \"HH:MM\"",
		`"daily": [{"from": "24:00", "to": "13:00"}]`:              "is not \"HH:MM\"",
		`"monthly": [{"from": 1}]`:                                 "needs from and to",
		`"monthly": [{"from": 0, "to": 7}]`:                        "needs from and to",
		`"monthly": [{"from": 1, "to": 7, "nth": 1}]`:              "either from and to",
		`"monthly": [{"nth": 6, "weekday": "sat"}]`:                "needs nth",
		`"monthly": [{"nth": 1, "weekday": "samedi"}]`:             "is not mon",
		`"monthly": [{"nth": 1, "weekday": "sat", "days": 15}]`:    "1 to 14 days",
		`"monthly": [{}]`:                                          "is empty",
		`"yearly": [{"from": "12-01 00:00", "to": "12-01 00:00"}]`: "is empty",
		`"yearly": [{"from": "02-30 00:00", "to": "03-01 00:00"}]`: "is not \"MM-DD HH:MM\"",
		`"yearly": [{"from": "13-01 00:00", "to": "01-01 00:00"}]`: "is not \"MM-DD HH:MM\"",
	}
	for spans, want := range cases {
		p := ParseRules(`{"format": 1, "schedules": [{"id": "w", "dungeons": [1200], ` + spans + `}]}`)
		if p.Snapshot != nil && len(p.Snapshot.Schedules) == 1 {
			t.Errorf("%s: accepted", spans)
			continue
		}
		found := false
		for _, e := range p.RuleErrors {
			if strings.Contains(e.Message, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %q not in %+v (%s)", spans, want, p.RuleErrors, p.Error)
		}
	}
	// Strict reading: an unknown key in a span rejects the file.
	if p := ParseRules(`{"format": 1, "schedules": [{"id": "w", "dungeons": [1200], "monthly": [{"form": 1}]}]}`); p.Snapshot != nil {
		t.Error("unknown key in a monthly span accepted")
	}
}

func TestBoundaries(t *testing.T) {
	resetForge(t, "")
	zone := inZone(t)
	at := func(m time.Month, d, h int) int64 { return time.Date(2026, m, d, h, 0, 0, 0, zone).Unix() }
	rule := calendarRule(t, `"daily": [{"from": "12:00", "to": "13:00"}]`)
	got := Boundaries(rule, at(12, 15, 0), at(12, 17, 0))
	want := []int64{at(12, 15, 12), at(12, 15, 13), at(12, 16, 12), at(12, 16, 13)}
	if len(got) != len(want) {
		t.Fatalf("Boundaries: %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Boundaries[%d]: %s, want %s", i, time.Unix(got[i], 0).In(zone), time.Unix(want[i], 0).In(zone))
		}
	}
}
