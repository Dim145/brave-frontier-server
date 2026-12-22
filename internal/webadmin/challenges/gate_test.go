package challenges

// Frontier Gate: gates and rewards read-only, a player's progress, audited reset behind
// re-authentication.

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
)

var gateTableNames = []string{"user_frontier_gates", "user_frontier_gate_run"}

func TestFrontierGatePages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()

	r := b.get("/challenges/frontier-gate")
	checkPage(t, "gates", r, 200, "Frontier Gate", "Hall of Challengers", "Hall of Heroes", "Sealed Hall", "not offered", "floor 5",
		"1,000 zel", "2 × Potion (item 21000)", "score 100000", "no (FG+)", "5 gems")
	r = b.get("/challenges/frontier-gate?filter=heroes")
	checkPage(t, "filter", r, 200, "Hall of Heroes")
	absent(t, "filter", r, "Hall of Challengers")
	checkPage(t, "filter by id", b.get("/challenges/frontier-gate?filter=3"), 200, "Sealed Hall")
	checkPage(t, "filter without result", b.get("/challenges/frontier-gate?filter=zzz"), 200, "No gate matches")
	checkPage(t, "gate expanded", b.get("/challenges/frontier-gate?gate=2"), 200, `<details id="gate-2" open>`)
	checkPage(t, "overview", b.get("/challenges"), 200, `href="/challenges/frontier-gate"`, "<strong>2 gates</strong> for 0 players", "they cannot be changed here")

	// Without progress: nothing to reset.
	r = b.get("/challenges/players/P1/frontier-gate")
	checkPage(t, "empty tab", r, 200, "No run is open", "Nothing to reset", "Hunter orbs")
	absent(t, "empty tab", r, `action="/challenges/players/P1/frontier-gate"`)

	e.exec("INSERT INTO user_frontier_gates (user_id, frogate_id, state, score, rewards_got) VALUES ('P1', 1, 1, 250000, '1,2'), ('P1', 2, 1, 40000, '10'), ('P2', 1, 1, 9000, '');")
	e.exec("INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num, run_score, run_progress, run_rewards) VALUES ('P1', 1, 3, 120000, 6, '1');")
	e.exec("UPDATE user_info SET open_mission_id = 80000001 WHERE id = 'P1';")
	r = b.get("/challenges/players/P1/frontier-gate")
	checkPage(t, "tab", r, 200, "Hall of Challengers", "250,000", "2 of 2", "1 of 1", "120,000", "Reset", "data-confirm=",
		"A battle is open", `value="run" checked`, ">A<", ">D<")

	// A reader reads, resets nothing.
	v := e.viewer()
	r = v.get("/challenges/players/P1/frontier-gate")
	checkPage(t, "tab (viewer)", r, 200, "Read-only", "Hall of Challengers")
	absent(t, "tab (viewer)", r, `action="/challenges/players/P1/frontier-gate"`)
	if r := v.post("/challenges/player", "/challenges/players/P1/frontier-gate", url.Values{"scope": {"all"}}); r.code != http.StatusForbidden {
		t.Errorf("reset by the viewer: %d", r.code)
	}

	// Rejection: gate not chosen, unknown scope; nothing written.
	before := e.dump(gateTableNames...)
	from := "/challenges/players/P1/frontier-gate"
	r = b.post(from, from, url.Values{"scope": {"gate"}, "gate": {""}})
	checkPage(t, "gate not chosen", r, http.StatusUnprocessableEntity, "Choose the gate")
	r = b.post(from, from, url.Values{"scope": {"nimporte"}})
	checkPage(t, "unknown scope", r, http.StatusUnprocessableEntity, "Rejected: nothing was written", "Unknown scope")
	if got := e.dump(gateTableNames...); got != before {
		t.Fatal("a rejection wrote")
	}

	// Closing the run: audited, the gate keeps its progress.
	r = b.post(from, from, url.Values{"scope": {"run"}, "reason": {"stuck run"}})
	if r.code != 303 || r.loc != "/challenges/players/P1/frontier-gate?done=run" {
		t.Fatalf("closing of the run: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM user_frontier_gate_run;").Int64("n"); n != 0 {
		t.Fatalf("%d run(s) left", n)
	}
	a := e.lastAudit("players.frontier_gate.reset")
	if a.Result != audit.ResultOK || a.TargetID != "P1" || a.ActorName != "admin" || !strings.Contains(a.AfterJSON, "stuck run") ||
		!strings.Contains(a.BeforeJSON, `"open_battle":80000001`) {
		t.Fatalf("audit of the closing: %+v", a)
	}
	checkPage(t, "after the closing", b.get(r.loc), 200, "The Frontier Gate run is closed", "No run is open", "250,000",
		`value="gate" checked`)

	// The password is more than ten minutes old: the reset asks for it again first.
	e.clock.add(11 * time.Minute)
	before = e.dump(gateTableNames...)
	r = b.post(from, from, url.Values{"scope": {"gate"}, "gate": {"1"}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if got := e.dump(gateTableNames...); got != before {
		t.Fatal("the reset wrote before the re-authentication")
	}
	if r := b.post("/reauth", "/reauth", url.Values{"password": {ownerPassword}, "next": {from}}); r.code != http.StatusSeeOther {
		t.Fatalf("re-authentication: %d", r.code)
	}
	r = b.post(from, from, url.Values{"scope": {"gate"}, "gate": {"1"}, "reason": {"test"}})
	if r.code != 303 || r.loc != "/challenges/players/P1/frontier-gate?done=gate" {
		t.Fatalf("reset of the gate: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM user_frontier_gates WHERE user_id = 'P1';").Int64("n"); n != 1 {
		t.Fatalf("%d gate(s) of P1", n)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM user_frontier_gates WHERE user_id = 'P2';").Int64("n"); n != 1 {
		t.Fatal("the gate of P2 moved")
	}
	a = e.lastAudit("players.frontier_gate.reset")
	if a.Result != audit.ResultOK || !strings.Contains(i18n.Decode("en", a.Summary), "gate 1 reset") || !strings.Contains(a.BeforeJSON, `"score":250000`) {
		t.Fatalf("audit of the reset: %+v", a)
	}
	// Everything, then nothing left to reset: audited rejection.
	if r = b.post(from, from, url.Values{"scope": {"all"}}); r.code != 303 {
		t.Fatalf("everything: %d\n%s", r.code, r.body)
	}
	r = b.post("/challenges/players/P2/frontier-gate", from, url.Values{"scope": {"all"}})
	checkPage(t, "nothing left", r, http.StatusConflict, "Rejected: nothing was written", "Nothing to reset")
	if a = e.lastAudit("players.frontier_gate.reset"); a.Result != audit.ResultRefused {
		t.Fatalf("audit of the rejection: %+v", a)
	}
}
