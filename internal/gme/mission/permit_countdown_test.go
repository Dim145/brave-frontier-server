package mission

// Intended deviation E52: the Vortex countdown (permit_countdown.go).

import (
	"reflect"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

func permitsOf(dungeons ...int32) cache.TopologyPermits {
	var p cache.TopologyPermits
	for _, id := range dungeons {
		p.Dungeons.Insert(id)
	}
	return p
}

// countdownCache: 100000 always open; 100200 on Wednesdays; 100500 on Thursdays; 100700
// every day; 100400 on Fridays and Saturdays, 100800 too behind its quests'
// prerequisites; 100600 (key dungeon) and 300 (challenge) every day.
func countdownCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := newCache(t)
	setCacheField(t, c, "vortexPermits", permitsOf(100000))
	var days [7]cache.TopologyPermits
	for day := range days {
		days[day] = permitsOf(100700, 100600, 300)
	}
	days[2].Dungeons.Insert(100200)
	days[3].Dungeons.Insert(100500)
	for _, day := range []int{4, 5} {
		days[day].Dungeons.Insert(100400)
		days[day].GatedDungeons.Set(100800, []int32{1008001})
	}
	setCacheField(t, c, "vortexDayPermits", days)
	setCacheField(t, c, "challengePermits", permitsOf(300))
	init := reflect.ValueOf(c).Elem().FieldByName("initrsp").FieldByName("DungeonKeys")
	reflect.NewAt(init.Type(), unsafe.Pointer(init.UnsafeAddr())).Elem().
		Set(reflect.ValueOf([]packets.DungeonKeyMst{{ID: 1, DungeonID: 100600}}))
	return c
}

func TestVortexCloses(t *testing.T) {
	c := countdownCache(t)
	zone := time.FixedZone("UTC-8", -8*3600)
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, zone) }

	check := func(local time.Time, sandboxed bool, want map[int32]int64) {
		t.Helper()
		weekday := (int(local.Weekday()) + 6) % 7
		got := vortexCloses(c, nil, local.Unix(), local, weekday, sandboxed)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s sandbox=%v: %v, want %v", local, sandboxed, got, want)
		}
	}
	// Wednesday 9 December, 15:00: the Wednesday dungeon closes at midnight.
	check(at(9, 15), false, map[int32]int64{100200: at(10, 0).Unix()})
	// Friday: the Friday and Saturday dungeons close on Sunday at 00:00, gated or not.
	check(at(11, 10), false, map[int32]int64{100400: at(13, 0).Unix(), 100800: at(13, 0).Unix()})
	// Sunday: nothing of the rotation is open but the every-day dungeon.
	check(at(13, 23), false, map[int32]int64{})
	// A Sandbox account has every day: nothing closes.
	check(at(9, 15), true, map[int32]int64{})
}

func TestAddCountdowns(t *testing.T) {
	closes := map[int32]int64{100200: 1000 + 3*3600, 100600: 5000, 300: 5000, 100400: 900}
	rows := `{"VjCY7rX4":"100200"},{"MHx05sXt":"100200"},{"MHx05sXt":"100600","C1vG0iKh":"1"},` +
		`{"MHx05sXt":"300","C1vG0iKh":"1","qY49LBjw":"77"},{"MHx05sXt":"100400"},{"MHx05sXt":"100700"},{"j28VNcUW":"100200"}`
	if n := addCountdowns(&rows, closes, 1000); n != 1 {
		t.Errorf("rewritten: %d", n)
	}
	want := `{"VjCY7rX4":"100200"},{"MHx05sXt":"100200","qY49LBjw":"10800"},{"MHx05sXt":"100600","C1vG0iKh":"1"},` +
		`{"MHx05sXt":"300","C1vG0iKh":"1","qY49LBjw":"77"},{"MHx05sXt":"100400"},{"MHx05sXt":"100700"},{"j28VNcUW":"100200"}`
	if rows != want {
		t.Errorf("rows:\n%s\nwant\n%s", rows, want)
	}
	for _, empty := range []string{"", `{"MHx05sXt":""}`} {
		got := empty
		if addCountdowns(&got, closes, 1000) != 0 || got != empty {
			t.Errorf("%q: %q", empty, got)
		}
	}
	// One row alone, then nothing to do.
	one := `{"MHx05sXt":"100200"}`
	if addCountdowns(&one, closes, 1000); one != `{"MHx05sXt":"100200","qY49LBjw":"10800"}` {
		t.Errorf("one row: %s", one)
	}
	none := `{"MHx05sXt":"100200"}`
	if addCountdowns(&none, map[int32]int64{}, 1000) != 0 || none != `{"MHx05sXt":"100200"}` {
		t.Error("no closing")
	}
}
