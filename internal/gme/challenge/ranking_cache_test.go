package challenge

// Review 127, 4-03: ChallengeRanking recomputed on every request all the boards of the week
// (about twenty aggregates of user_frohun_scores). The board tops and the positions are kept
// until the next settled run, kBoardsTTL at most.

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
)

// rankingFresh returns the fully recomputed ranking (RankingJSON, the admin's one).
func rankingFresh(t *testing.T, d *db.DB, userID string) string {
	t.Helper()
	return must(Frohun.RankingJSON(ctx, d, userID))
}

func TestFrohunRankingKept(t *testing.T) {
	frohunCache(t)
	d := newTestDB(t)
	now := unixAt(2026, time.November, 4, 10, 0, 0)
	freezeClock(t, now)
	a := insertUser(t, d, "A", 10)
	insertUser(t, d, "B", 20)
	insertUser(t, d, "C", 30)
	cycle := Frohun.CycleNow()
	for _, r := range []struct {
		user                  string
		service, sparks, best int64
	}{{"B", 40, 2, 900}, {"C", 100, 7, 9000}} {
		exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, sparks,"+
			" service_at, sparks_at, best_at) VALUES ($1, $2, 1009700, 97, $3, $4, 1, $5, 60, 60, 60);",
			r.user, cycle, r.best, r.service, r.sparks)
	}

	first := must(Frohun.KeptRankingJSON(ctx, d, "A"))
	if first != rankingFresh(t, d, "A") {
		t.Fatalf("kept ranking differs from the computation:\n%s\n%s", first, rankingFresh(t, d, "A"))
	}
	if !strings.Contains(first, `"h7eY3sAK":"C","B5JQyV8j":"name-C","2Fh3J7ng":"30","pn16CNah":"10017","4A6LzBxr":"1","U4pMNjy0":"100"`) {
		t.Fatalf("total board: %s", first)
	}

	// A write outside a run (admin, SQL): the kept ranking is still served, with no
	// aggregate, until kBoardsTTL.
	exec(t, d, "UPDATE user_frohun_scores SET service = 500, sparks = 50 WHERE user_id = 'B';")
	if again := must(Frohun.KeptRankingJSON(ctx, d, "A")); again != first {
		t.Fatalf("ranking recomputed without a settled run:\n%s", again)
	}
	if fresh := rankingFresh(t, d, "B"); !strings.Contains(fresh, `"h7eY3sAK":"B","B5JQyV8j":"name-B","2Fh3J7ng":"20","pn16CNah":"10017","4A6LzBxr":"1","U4pMNjy0":"500"`) {
		t.Fatalf("computation without cache: %s", fresh)
	}
	freezeClock(t, now+int64(kBoardsTTL/time.Second))
	late := must(Frohun.KeptRankingJSON(ctx, d, "A"))
	if late == first || late != rankingFresh(t, d, "A") {
		t.Fatalf("ranking still kept after kBoardsTTL:\n%s", late)
	}

	// A settled run (SettleRun): the next ranking counts it at once.
	request := `{"ZYSWU9V1":[{"TPR79fyI":"2500","7cev0fzQ":"spark:3","pG2n1A28":"4"}]}`
	must(Frohun.SettleRun(ctx, d, a, request, 1009700, true, 100, 50))
	settled := must(Frohun.KeptRankingJSON(ctx, d, "A"))
	if settled == late || settled != rankingFresh(t, d, "A") {
		t.Fatalf("settled run not visible:\n%s", settled)
	}
	if !strings.Contains(settled, `"h7eY3sAK":"A","B5JQyV8j":"name-A","2Fh3J7ng":"10","pn16CNah":"10017","4A6LzBxr":"1","U4pMNjy0":"13"`) {
		t.Fatalf("score of the run missing: %s", settled)
	}
}
