package mission

// Intended deviation E55: a quest of the Vortex day rotation starts on its days only
// (vortex_day.go).

import (
	"testing"
	"time"

	"bfserver/internal/cache"
)

func TestVortexDayRefusal(t *testing.T) {
	c := newCache(t)
	missions := func(ids ...int32) cache.TopologyPermits {
		var p cache.TopologyPermits
		for _, id := range ids {
			p.Missions.Insert(id)
		}
		return p
	}
	// 100200 on Wednesdays, 100400 on Fridays, 100410 behind a prerequisite on Fridays,
	// 100000 always open; Saturday and Sunday open the whole rotation.
	setCacheField(t, c, "vortexPermits", missions(100000))
	var days [7]cache.TopologyPermits
	days[2] = missions(100200)
	days[4] = missions(100400)
	days[4].GatedMissions.Set(100410, []int32{100400})
	days[5] = missions(100200, 100400)
	days[6] = missions(100200, 100400)
	setCacheField(t, c, "vortexDayPermits", days)

	zone := time.FixedZone("UTC-8", -8*3600)
	at := func(day int) time.Time { return time.Date(2026, 12, 7+day, 23, 59, 0, 0, zone) } // 7 = Monday
	cases := []struct {
		name      string
		mission   int32
		day       int
		sandboxed bool
		want      string
	}{
		{"Wednesday quest on Wednesday", 100200, 2, false, ""},
		{"Wednesday quest on Tuesday", 100200, 1, false, "This quest is not open today. It opens again tomorrow."},
		{"Wednesday quest on Thursday", 100200, 3, false, "This quest is not open today. It opens again on Saturday."},
		{"Friday quest on Monday", 100400, 0, false, "This quest is not open today. It opens again on Friday."},
		{"gated Friday quest on Monday", 100410, 0, false, "This quest is not open today. It opens again on Friday."},
		{"gated Friday quest on Friday", 100410, 4, false, ""},
		{"weekend opens the rotation", 100400, 6, false, ""},
		{"always open", 100000, 1, false, ""},
		{"not a Vortex quest", 1, 1, false, ""},
		{"Sandbox has every day", 100200, 1, true, ""},
	}
	for _, tc := range cases {
		if got := vortexDayRefusal(c, tc.mission, at(tc.day), tc.sandboxed); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
