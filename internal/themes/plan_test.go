package themes

import (
	"testing"
	"time"
)

// At any instant, the plan says what choose says.
func TestPlanFollowsChoose(t *testing.T) {
	f := newFixture(t)
	s := f.start()
	pic := map[string]File{"background": {Source: SourceGame, Ref: "common/base.jpg"}}
	list := []*Theme{
		{ID: 1, Enabled: true, Rule: RuleWindow, Starts: "2026-12-01 00:00", Ends: "2026-12-31 23:59", Files: pic},
		{ID: 2, Enabled: true, Rule: RuleWindow, Starts: "2026-12-10 00:00", Ends: "2026-12-12 23:59", Files: pic},
		{ID: 3, Enabled: true, Priority: 5, Rule: RuleYearly, Starts: "12-20 00:00", Ends: "01-05 23:59", Files: pic},
		{ID: 4, Enabled: true, Priority: -1, Rule: RuleManual, UpdatedAt: 1, Files: pic},
		{ID: 5, Rule: RuleManual, Priority: 9, Files: pic},
		{ID: 6, Enabled: true, Priority: 9, Rule: RuleManual},
	}
	from := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 3, 0)
	spans := s.Plan(list, Force{}, from, to)
	if len(spans) != 7 || !spans[0].Start.Equal(from) || !spans[6].End.Equal(to) {
		t.Fatalf("%d spans", len(spans))
	}
	for at := from; at.Before(to); at = at.Add(6 * time.Hour) {
		for _, sp := range spans {
			if !at.Before(sp.Start) && at.Before(sp.End) && sp.Theme != choose(list, at, time.UTC) {
				t.Errorf("%s: %+v", at, sp.Theme)
			}
		}
	}
	// By hand, for ten days: no theme, then the calendar again.
	spans = s.Plan(list, Force{Mode: ForceNone, Until: from.AddDate(0, 0, 10).Unix()}, from, to)
	if !spans[0].Forced || spans[0].Theme != nil || len(spans[0].Over) != 1 || spans[1].Forced || !spans[1].Start.Equal(from.AddDate(0, 0, 10)) {
		t.Errorf("forced: %+v", spans[:2])
	}
	if !s.Present(pic["background"]) || s.Present(File{Source: SourceGame, Ref: "nowhere.jpg"}) || s.Present(File{}) {
		t.Error("Present")
	}
}
