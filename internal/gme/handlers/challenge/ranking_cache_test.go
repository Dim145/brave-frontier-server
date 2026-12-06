package challenge

// Review 127, 4-03: ChallengeRanking serves the kept boards (KeptRankingJSON). A write to
// user_frohun_scores outside a settled run only shows there after 30 s; the top of the total
// board is therefore not recomputed on every request.

import (
	"strings"
	"testing"
	"time"
)

func TestChallengeRankingKept(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	now := time.Date(2026, time.November, 4, 10, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)
	a, _ := insertPlayer(t, d, "A", 30)
	const week = 2965 // CycleAt(2026-11-04 10:00 UTC)
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs)"+
		" VALUES ('A', $1, 1009700, 97, 700, 7, 1);", int64(week))
	total := func(service string) string {
		return `{"Hmiwj75u":[{"h7eY3sAK":"A","B5JQyV8j":"name-A","2Fh3J7ng":"30","pn16CNah":"10011","4A6LzBxr":"9","U4pMNjy0":"` +
			service + `",`
	}
	body := a.body(`"cvg8hzp9":[{"c5yZnpB4":"97"}]`)

	if raw, _ := success(t, ChallengeRanking, body); !strings.HasPrefix(raw, total("7")) {
		t.Fatalf("ChallengeRanking %s", raw)
	}
	exec(t, d, "UPDATE user_frohun_scores SET service = 70 WHERE user_id = 'A';")
	if raw, _ := success(t, ChallengeRanking, body); !strings.HasPrefix(raw, total("7")) {
		t.Fatalf("total table recalculated without a settled run: %s", raw)
	}
	freezeClock(t, now+30)
	if raw, _ := success(t, ChallengeRanking, body); !strings.HasPrefix(raw, total("70")) {
		t.Fatalf("total table still kept after 30 s: %s", raw)
	}
}
