package challenge

import (
	"strings"
	"testing"
	"time"
)

// The timers, then the Colosseum hub groups grafted after them; a rejected identity leaves
// the timers alone (the C++'s catch std::exception).
func TestChallengeArenaResetInfo(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	now := time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)
	a, _ := insertPlayer(t, d, "A", 30)

	timers := `{"t6bRQfln":{"xQZe5il8":0,"1fhT0oIQ":` + itoa(now+3600) + `,"QRqWHfJG":0,"z1I0P1Qk":` + itoa(now) + `}`
	raw, _ := success(t, ChallengeArenaResetInfo, a.body(""))
	if !strings.HasPrefix(raw, timers+`,"8jBJ7uKR":[{"h7eY3sAK":"A"`) || !strings.Contains(raw, `"Q5jXpri7":[{"ZW19nYrU":"202611","yEi6I3nF":"November 2026 Season"}]`) {
		t.Fatalf("response %s", raw)
	}
	bad := player{userID: "A", gumiID: "unknown", token: "x"}
	if raw, _ := success(t, ChallengeArenaResetInfo, bad.body("")); raw != timers+"}" {
		t.Fatalf("session rejected %s", raw)
	}
	if raw, _ := success(t, ChallengeArenaResetInfo, `{"IKqx1Cn9":"x"}`); raw != timers+"}" {
		t.Fatalf("unreadable request %s", raw)
	}
}

// The exploration desk: orb header, lobby phase, bests per quest; claiming a finished week
// (RC 1 -> 2, 5 gems); the boards.
func TestChallengeFrontierHunter(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	now := time.Date(2026, time.November, 4, 10, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)
	a, _ := insertPlayer(t, d, "A", 30)
	insertPlayer(t, d, "B", 20)
	exec(t, d, "UPDATE user_info SET hunter_orbs = 1, hunter_orb_rest_ts = $1 WHERE id = 'A';", now+100)
	// The previous week: 50 of service; this week: 7.
	const week = 2965 // CycleAt(2026-11-04 10:00 UTC)
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs)"+
		" VALUES ('A', $1, 1009700, 97, 300, 50, 2);", int64(week-1))
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs)"+
		" VALUES ('A', $1, 1009700, 97, 700, 7, 1);", int64(week))

	raw, _ := success(t, ChallengeBase, a.body(""))
	want := `{"cvg8hzp9":{"c5yZnpB4":"97"},"kN2i7qds":{"Sv80kL5r":"1","38sHatGk":"1","6mh0jiKJ":"0","RHKA30s5":"100","vvXp7Uek":"0"},` +
		`"s7A3bGLe":{"TPR79fyI":"50","QG5kcBz6":"0","c5yZnpB4":"97","j0Uszek2":"3","s2gM3deu":"Oct 26 - Nov 01 (UTC)","2Cn0bWt9":"0","vV4P53m7":"1","WDUyI85C":"End comment"},` +
		`"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"700","QG5kcBz6":"1"}]}`
	if raw != want {
		t.Fatalf("ChallengeBase\n%s\nexpected\n%s", raw, want)
	}

	raw, _ = success(t, ChallengeUserInfo, a.body(`"6FrKacq7":[{"Kn51uR4Y":"sig"}],"a7HQ9sEB":[{"c5yZnpB4":"0","j28VNcUW":"1009700"}]`))
	want = `{"6FrKacq7":[{"Kn51uR4Y":"sig"}],"s7A3bGLe":{"TPR79fyI":"50","QG5kcBz6":"0","c5yZnpB4":"97","j0Uszek2":"3",` +
		`"s2gM3deu":"Oct 26 - Nov 01 (UTC)","2Cn0bWt9":"0","vV4P53m7":"1","WDUyI85C":"End comment"},` +
		`"kN2i7qds":{"Sv80kL5r":"1","38sHatGk":"1","6mh0jiKJ":"0","RHKA30s5":"100","vvXp7Uek":"0"},` +
		`"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"700","QG5kcBz6":"1"}]}`
	if raw != want {
		t.Fatalf("ChallengeUserInfo\n%s\nexpected\n%s", raw, want)
	}
	// An event named by the client is taken as it is.
	if raw, _ := success(t, ChallengeUserInfo, a.body(`"a7HQ9sEB":[{"c5yZnpB4":"42"}]`)); !strings.Contains(raw, `"c5yZnpB4":"42"`) {
		t.Fatalf("requested event %s", raw)
	}

	raw, _ = success(t, ChallengeRanking, a.body(`"cvg8hzp9":[{"c5yZnpB4":"97"}]`))
	if !strings.HasPrefix(raw, `{"Hmiwj75u":[{"h7eY3sAK":"A","B5JQyV8j":"name-A","2Fh3J7ng":"30","pn16CNah":"10011","4A6LzBxr":"9","U4pMNjy0":"50",`) {
		t.Fatalf("ChallengeRanking %s", raw)
	}

	raw, _ = success(t, ChallengeRankReward, a.body(`"cvg8hzp9":[{"c5yZnpB4":"96"}]`))
	want = `{"p73SJiWv":[{"c5yZnpB4":"97","NH65Wj0f":"1","9w5e3ZJB":"0","j28VNcUW":"0","Sv80kL5r":"2","30Kw4WBa":"8","TdDHf59J":"0","wJsB35iH":"5","37moriMq":"0"}],` +
		`"s7A3bGLe":{"TPR79fyI":"7","QG5kcBz6":"0","c5yZnpB4":"97","j0Uszek2":"1","s2gM3deu":"Nov 02 - Nov 08 (UTC)","2Cn0bWt9":"0","vV4P53m7":"1","WDUyI85C":"First!"},` +
		`"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"700","QG5kcBz6":"1"}],` +
		`"kN2i7qds":{"Sv80kL5r":"2","38sHatGk":"1","6mh0jiKJ":"0","RHKA30s5":"100"}}`
	if raw != want {
		t.Fatalf("ChallengeRankReward\n%s\nexpected\n%s", raw, want)
	}
	if hr := queryInt(t, d, "SELECT hunter_rank FROM user_info WHERE id = 'A';"); hr != 2 {
		t.Fatalf("RC %d", hr)
	}
}
