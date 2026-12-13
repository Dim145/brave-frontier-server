package forge

import "testing"

// TestScheduledAreas: extension E59, the areas named by windows and rotation items.
func TestScheduledAreas(t *testing.T) {
	got := scheduledAreas([]byte(`{"format": 1,
	  "schedules": [{"id": "paradise-autumn-01", "areas": [80013301], "yearly": [{"from": "09-01 00:00", "to": "09-02 00:00"}]},
	                {"id": "q", "missions": [83013301]}],
	  "rotations": [{"id": "r", "every": "1d", "anchor": "2026-12-14 00:00",
	                 "pool": [{"label": "a", "areas": [801000, "802000"]}, {"label": "b", "dungeons": [1]}]}]}`))
	want := []int32{80013301, 801000, 802000}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, a := range want {
		if !got[a] {
			t.Errorf("area %d not named; got %v", a, got)
		}
	}
	if scheduledAreas([]byte(`not json`)) != nil {
		t.Error("a text that is not JSON names areas")
	}
}
