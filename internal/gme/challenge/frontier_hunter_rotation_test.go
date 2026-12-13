package challenge

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
)

// setHunterRotation gives the cache a Frontier Hunter rotation (extension X30), as the startup
// takes it from format 2 of frontier_hunter.json.
func setHunterRotation(t *testing.T, c *cache.ServerCache, events []int32, weeks, firstWeek int64) {
	t.Helper()
	h := reflect.ValueOf(c).Elem().FieldByName("hunter")
	for name, v := range map[string]any{"events": events, "weeks": weeks, "firstWeek": firstWeek} {
		f := h.FieldByName(name)
		if !f.IsValid() {
			t.Fatalf("cache: no field hunter.%s", name)
		}
		reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(v))
	}
}

// TestFrohunRotation: with a rotation, the event follows the game week; a week played under
// another event is settled with that event's rank rewards and its cards carry its id; a quest
// of last week's event scores nothing this week.
func TestFrohunRotation(t *testing.T) {
	c := frohunCache(t)
	d := newTestDB(t)
	freezeClock(t, unixAt(2026, time.November, 4, 10, 0, 0))
	cycle := Frohun.CycleNow()
	setHunterRotation(t, c, []int32{96, 97}, 1, cycle-1)
	if Frohun.EventAt(cycle-1) != 96 || Frohun.EventAt(cycle) != 97 || Frohun.EventAt(cycle+1) != 96 || Frohun.ActiveEventID() != 97 {
		t.Fatalf("events %d %d %d, active %d", Frohun.EventAt(cycle-1), Frohun.EventAt(cycle), Frohun.EventAt(cycle+1), Frohun.ActiveEventID())
	}
	if Frohun.QuestRules(1009600) != nil || Frohun.QuestRules(1009700) == nil {
		t.Fatal("quests of the week")
	}
	a := insertUser(t, d, "A", 10)
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, sparks, sparks_at, service_at)"+
		" VALUES ('A', $1, 1009600, 96, 300, 50, 2, 4, 10, 10);", cycle-1)
	reply := must(Frohun.ClaimRankRewards(ctx, a))
	// Event 96's first-place reward (item 1), not event 97's (gems, item 20001).
	if !strings.Contains(reply, `{"c5yZnpB4":"96","NH65Wj0f":"1","9w5e3ZJB":"0","j28VNcUW":"0","Sv80kL5r":"1","30Kw4WBa":"4","TdDHf59J":"1","wJsB35iH":"1"`) ||
		strings.Contains(reply, `"TdDHf59J":"20001"`) || strings.Contains(reply, `{"c5yZnpB4":"97","NH65Wj0f"`) {
		t.Fatalf("claim %s", reply)
	}
	if claim := exec(t, d, "SELECT * FROM user_frohun_claims WHERE user_id = 'A';").At(0); claim.Int64("cycle") != cycle-1 || claim.Int64("final_rank") != 1 {
		t.Fatal("claim row")
	}
}
