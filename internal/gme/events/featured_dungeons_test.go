package events

import (
	"slices"
	"testing"

	"bfserver/internal/gme"
)

// TestFeaturedDungeons (extension X35): the dungeons of the event featured this game week
// and the end of the week; nothing before the first week.
func TestFeaturedDungeons(t *testing.T) {
	useCppZone(t)
	useCache(t, eventCache(t))
	loadEvents(t)
	week0 := gme.GameWeekAt(firstWeekStart)
	if d, end := FeaturedDungeons(firstWeekStart + 3600); !slices.Equal(d, []int32{100}) || end != gme.GameWeekStart(week0+1) {
		t.Errorf("week 0: %v %d", d, end)
	}
	if d, _ := FeaturedDungeons(firstWeekStart + 7*86400 + 10); !slices.Equal(d, []int32{200}) {
		t.Errorf("week 1: %v", d)
	}
	if d, end := FeaturedDungeons(firstWeekStart - 1); d != nil || end != firstWeekStart {
		t.Errorf("before the first week: %v", d)
	}
}
