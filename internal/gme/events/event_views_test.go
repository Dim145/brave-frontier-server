package events

import (
	"testing"
	"time"

	"bfserver/internal/gme"
)

// Batch W2: eventRotation.php, drawn from the typed view, is byte-identical to the text
// from before (event_rotation_ref_test.go): before the pool, each week, switchovers,
// UTC and offset time zones (Vortex day at local midnight).
func TestEventSchedulePageByteIdentical(t *testing.T) {
	useCache(t, eventCache(t))
	loadEvents(t)
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		paris = time.FixedZone("UTC+1", 3600)
	}
	prev := gme.LocalZone
	t.Cleanup(func() { gme.LocalZone = prev })
	for _, zone := range []*time.Location{time.UTC, paris, time.FixedZone("UTC-8", -8*3600)} {
		gme.LocalZone = func() *time.Location { return zone }
		for w := int64(-3); w <= 10; w++ {
			start := firstWeekStart + w*7*86400
			for _, now := range []int64{start - 1, start, start + 899, start + 900, start + 2*86400 + 7777, start + 6*86400 + 86399} {
				if got, want := EventScheduleJSON(now), refEventScheduleJSON(now); got != want {
					t.Fatalf("eventRotation.php at %d (%s):\n%s\nexpected:\n%s", now, zone, got, want)
				}
			}
		}
	}
	// With no rotation loaded.
	resetRotation()
	if got, want := EventScheduleJSON(firstWeekStart), refEventScheduleJSON(firstWeekStart); got != want {
		t.Fatalf("without rotation:\n%s\n%s", got, want)
	}
	if cfg := EventRotation(); len(cfg.Events) != 0 {
		t.Errorf("configuration without rotation: %+v", cfg)
	}
}

// The typed view and the read-only rotation.
func TestEventViews(t *testing.T) {
	useCache(t, eventCache(t))
	loadEvents(t)
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.LocalZone = prev })

	now := firstWeekStart + 7*86400 + 3600 // week 1: event 50 is featured
	v := EventScheduleAt(now)
	if v.Event == nil || v.Event.Token != 50 || v.Event.Name != `Summer "20"` || v.NextEvent == nil || v.NextEvent.Token != 48 ||
		v.Event.At != v.Ends || v.Today != 0 || len(v.Vortex[0]) != 1 || v.Vortex[0][0] != "Cave" ||
		len(v.EveryDay) != 1 || v.EveryDay[0] != "Temple" {
		t.Errorf("week 1: %+v", v)
	}
	if v := EventScheduleAt(firstWeekStart - 8*86400); v.Event != nil || v.NextEvent != nil {
		t.Errorf("before the pool: %+v", v)
	}

	cfg := EventRotation()
	if cfg.FirstWeek != "2026-10-26" || cfg.GraceSeconds != 900 || len(cfg.Events) != 2 || cfg.FromForge ||
		cfg.Events[0].Token != 48 || len(cfg.Events[0].Payouts) != 2 || cfg.Events[0].Offers != 1 ||
		cfg.FirstWeekNum != gme.GameWeekAt(firstWeekStart) {
		t.Errorf("rotation: %+v", cfg)
	}
	if i, ok := FeaturedEventIndex(gme.GameWeekAt(now)); !ok || i != 1 {
		t.Errorf("FeaturedEventIndex = %d %v", i, ok)
	}
	if _, ok := FeaturedEventIndex(gme.GameWeekAt(firstWeekStart) - 1); ok {
		t.Error("before first_week: no event")
	}
	// The copy does not touch the rotation in service.
	cfg.Events[0].Payouts[0].Amount = 999
	if EventRotation().Events[0].Payouts[0].Amount == 999 {
		t.Error("EventRotation must return a copy")
	}
}
