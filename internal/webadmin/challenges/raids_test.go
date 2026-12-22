package challenges

// Raids: pages, closing an abandoned room (re-authentication, audit, rejection without
// writing during an open run), a player's raid state and its correction.

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
)

func TestRaidPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()

	// Without a room: the overview and the empty list.
	checkPage(t, "overview", b.get("/challenges"), 200, "Challenges", `href="/challenges/raids"`, "No calendar: a raid opens when players open a room.", "A player's challenges")
	checkPage(t, "empty raids", b.get("/challenges/raids"), 200, "No open room", "WORLD1", "Class 1", "Fire Eater", "Moize Plains Lv. 1",
		"class-up", "30 min", "Class 7")

	lobby := e.sharedRoom("2000", "P1", "P2")
	field := e.sharedRoom("2000", "P3")
	e.startRun(field, "2000", "P3")

	r := b.get("/challenges/raids")
	checkPage(t, "raids", r, 200, "in the lobby", "running", "Alice", "Cara", "Fire Eater", `href="/challenges/raids/rooms/`+itoa(lobby)+`"`,
		"2 / 4", "1 / 4", "data-countdown")
	checkPage(t, "running filter", b.get("/challenges/raids?state=run"), 200, "Cara")
	absent(t, "running filter", b.get("/challenges/raids?state=run"), `href="/challenges/raids/rooms/`+itoa(lobby)+`"`)
	checkPage(t, "abandoned filter", b.get("/challenges/raids?state=abandoned"), 200, "No room in this state")
	checkPage(t, "unknown filter", b.get("/challenges/raids?state=nimporte"), 200, "Alice", "Cara")
	checkPage(t, "overview with rooms", b.get("/challenges"), 200, "<strong>1 battle</strong> in progress")

	checkPage(t, "running room", b.get("/challenges/raids/rooms/"+itoa(field)), 200, "Raid room no. "+itoa(field), "The run",
		"A run is open", "cannot be closed now", "3 heart(s)", "running")
	absent(t, "running room", b.get("/challenges/raids/rooms/"+itoa(field)), `action="/challenges/raids/rooms/`)
	checkPage(t, "lobby", b.get("/challenges/raids/rooms/"+itoa(lobby)), 200, "master", "Bob", "showed signs of life", "not run a mission yet")
	checkPage(t, "unknown room", b.get("/challenges/raids/rooms/999"), 404, "Room not found")
	checkPage(t, "badly named room", b.get("/challenges/raids/rooms/abc"), 404, "Room not found")

	// A viewer reads everything, writes nothing.
	v := e.viewer()
	checkPage(t, "raids (viewer)", v.get("/challenges/raids"), 200, "Alice")
	checkPage(t, "room (viewer)", v.get("/challenges/raids/rooms/"+itoa(lobby)), 200, "Bob")
	if r := v.post("/challenges/raids", "/challenges/raids/rooms/"+itoa(lobby)+"/close", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("closing by the viewer: %d", r.code)
	}

	// An open run: closing is rejected, no raid table is touched, the rejection is in the
	// log.
	before := e.dump(raidTableNames...)
	r = b.post("/challenges/raids", "/challenges/raids/rooms/"+itoa(field)+"/close", url.Values{"reason": {"test"}})
	checkPage(t, "rejection during the run", r, http.StatusConflict, "Rejected: nothing was written", "A run is open in this room")
	if got := e.dump(raidTableNames...); got != before {
		t.Fatal("a raid table changed during an open run")
	}
	if a := e.lastAudit("challenges.raid_room.close"); a.Result != audit.ResultRefused || a.TargetID != itoa(field) || a.ActorName != "admin" {
		t.Fatalf("audit of the rejection: %+v", a)
	}
	// An occupied lobby: rejected too.
	r = b.post("/challenges/raids", "/challenges/raids/rooms/"+itoa(lobby)+"/close", url.Values{})
	checkPage(t, "rejection of a busy lobby", r, http.StatusConflict, "The room is not abandoned")
	if got := e.dump(raidTableNames...); got != before {
		t.Fatal("a rejection wrote to a raid table")
	}

	// Eleven minutes later: the lobby is abandoned, the form appears. The password is more
	// than ten minutes old: closing asks for it again first.
	e.clock.add(11 * time.Minute)
	page := b.get("/challenges/raids/rooms/" + itoa(lobby))
	checkPage(t, "abandoned lobby", page, 200, "abandoned", "Close this abandoned room", `action="/challenges/raids/rooms/`+itoa(lobby)+`/close"`,
		"data-confirm=")
	checkPage(t, "list, one abandoned", b.get("/challenges/raids?state=abandoned"), 200, "Alice")
	checkPage(t, "overview, to close", b.get("/challenges"), 200, `href="/challenges/raids?state=abandoned"`)
	r = b.post("/challenges/raids/rooms/"+itoa(lobby), "/challenges/raids/rooms/"+itoa(lobby)+"/close", url.Values{"reason": {"ghost room"}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if got := e.dump(raidTableNames...); got != before {
		t.Fatal("the closing wrote before the re-authentication")
	}
	if r := b.post("/reauth", "/reauth", url.Values{"password": {ownerPassword}, "next": {"/challenges/raids/rooms/" + itoa(lobby)}}); r.code != http.StatusSeeOther {
		t.Fatalf("re-authentication: %d", r.code)
	}
	r = b.post("/challenges/raids/rooms/"+itoa(lobby), "/challenges/raids/rooms/"+itoa(lobby)+"/close", url.Values{"reason": {"ghost room"}})
	if r.code != http.StatusSeeOther || r.loc != "/challenges/raids/rooms/"+itoa(lobby)+"?done=room" {
		t.Fatalf("closing: %d %s\n%s", r.code, r.loc, r.body)
	}
	if st := e.one("SELECT status FROM raid_room WHERE room_id = $1;", lobby).Int64("status"); st != int64(raid.KRoomClosed) {
		t.Fatalf("status %d", st)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM raid_room_member WHERE room_id = $1;", lobby).Int64("n"); n != 0 {
		t.Fatalf("%d member(s) left", n)
	}
	a := e.lastAudit("challenges.raid_room.close")
	if a.Result != audit.ResultOK || a.TargetKind != "raid_room" || a.TargetID != itoa(lobby) || !strings.Contains(a.AfterJSON, "ghost room") {
		t.Fatalf("audit of the closing: %+v", a)
	}
	checkPage(t, "closed room", b.get(r.loc), 200, "The room is closed", "This room is closed", "closed")
	// Closing twice: rejected.
	r = b.post("/challenges/raids", "/challenges/raids/rooms/"+itoa(lobby)+"/close", url.Values{})
	checkPage(t, "already closed", r, http.StatusConflict, "already closed")
	// The run is still going: its room stays there.
	checkPage(t, "the run is left", b.get("/challenges/raids"), 200, "Cara", "running")
}

func TestPlayerRaidTab(t *testing.T) {
	e := newEnv(t)
	b := e.owner()

	checkPage(t, "search", b.get("/challenges/player"), 200, "A player&#39;s challenges", `data-picker="/search/players"`)
	if r := b.get("/challenges/player?q=P1"); r.code != 303 || r.loc != "/challenges/players/P1" {
		t.Fatalf("player search: %d %s", r.code, r.loc)
	}
	checkPage(t, "search without result", b.get("/challenges/player?q=nope"), 404, "No player has exactly this id")
	checkPage(t, "unknown player", b.get("/challenges/players/nope"), 404, "Unknown player")
	checkPage(t, "unknown tab", b.get("/challenges/players/P1/nimporte"), 404, "Tab not found")

	// Without a raid_user row: the values of a new row, and the page does not create one.
	r := b.get("/challenges/players/P1")
	checkPage(t, "sheet without a row", r, 200, "Challenges of Alice", "Raid state", "not opened the raids yet", "Fix the class or the dawn",
		`href="/players/P1"`, "no open room", "No raid mission cleared")
	if n := e.one("SELECT COUNT(*) AS n FROM raid_user;").Int64("n"); n != 0 {
		t.Fatalf("the page created %d raid_user row(s)", n)
	}
	checkPage(t, "named tab", b.get("/challenges/players/P1/raid"), 200, "Raid state")

	// Correction: class and orbs, reason in the log.
	r = b.post("/challenges/players/P1", "/challenges/players/P1/raid", url.Values{"class": {"5"}, "dawn": {"1"}, "reason": {"ticket 7"}})
	if r.code != 303 || r.loc != "/challenges/players/P1?done=raid" {
		t.Fatalf("fix: %d %s\n%s", r.code, r.loc, r.body)
	}
	row := e.one("SELECT rc, aube, aube_ts FROM raid_user WHERE user_id = 'P1';")
	if row.Int64("rc") != 5 || row.Int64("aube") != 1 || row.Int64("aube_ts") != t0 {
		t.Fatalf("row: rc %d dawn %d ts %d", row.Int64("rc"), row.Int64("aube"), row.Int64("aube_ts"))
	}
	a := e.lastAudit("players.raid.update")
	if a.Result != audit.ResultOK || a.TargetID != "P1" || !strings.Contains(a.AfterJSON, "ticket 7") || !strings.Contains(i18n.Decode("en", a.Summary), "class 1 → 5") {
		t.Fatalf("audit: %+v", a)
	}
	checkPage(t, "after the fix", b.get(r.loc), 200, "The player&#39;s raid state is fixed", "the next one in 60 min", "<strong>5</strong>")

	// Out of bounds (forged form): rejection next to the field, nothing written.
	before := e.dump(raidTableNames...)
	r = b.post("/challenges/players/P1", "/challenges/players/P1/raid", url.Values{"class": {"9"}})
	checkPage(t, "class out of bounds", r, http.StatusUnprocessableEntity, "Rejected: nothing was written", "The raid class goes from 1 to 7")
	r = b.post("/challenges/players/P1", "/challenges/players/P1/raid", url.Values{"dawn": {"lots"}})
	checkPage(t, "unreadable dawn", r, http.StatusUnprocessableEntity, "a whole number is expected")
	r = b.post("/challenges/players/P1", "/challenges/players/P1/raid", url.Values{})
	checkPage(t, "nothing to change", r, http.StatusUnprocessableEntity, "Nothing to change")
	if got := e.dump(raidTableNames...); got != before {
		t.Fatal("a rejection wrote to a raid table")
	}

	// An open run in which the player is engaged: the correction is rejected, no raid table
	// is touched, the form gives way to the explanation.
	room := e.sharedRoom("2000", "P1", "P2")
	e.startRun(room, "2000", "P1")
	before = e.dump(raidTableNames...)
	r = b.post("/challenges/players/P3", "/challenges/players/P2/raid", url.Values{"class": {"3"}}) // forged form: P2's page no longer has one
	checkPage(t, "rejection during the run", r, http.StatusConflict, "Rejected: nothing was written", "open raid run", "Engaged in an open run")
	absent(t, "rejection during the run", r, `action="/challenges/players/P2/raid"`)
	if got := e.dump(raidTableNames...); got != before {
		t.Fatal("a raid table changed during an open run")
	}
	if a := e.lastAudit("players.raid.update"); a.Result != audit.ResultRefused || a.TargetID != "P2" {
		t.Fatalf("audit of the rejection: %+v", a)
	}
	checkPage(t, "sheet during the run", b.get("/challenges/players/P1"), 200, "Engaged in an open run", "Room no. "+itoa(room), "on a run",
		"The fix waits for the end of the open run")
	// The mission time elapsed: the correction goes through.
	e.clock.add(16 * time.Minute)
	checkPage(t, "run still open", b.get("/challenges/players/P2"), 200, "Engaged in an open run")
	e.clock.add(15 * time.Minute)
	r = b.post("/challenges/players/P2", "/challenges/players/P2/raid", url.Values{"class": {"3"}})
	if r.code != 303 {
		t.Fatalf("fix after the run: %d\n%s", r.code, r.body)
	}

	// A viewer reads, does not correct; a manager corrects.
	v := e.viewer()
	r = v.get("/challenges/players/P1")
	checkPage(t, "sheet (viewer)", r, 200, "Read-only")
	absent(t, "sheet (viewer)", r, `action="/challenges/players/P1/raid"`)
	if r := v.post("/challenges/players/P1", "/challenges/players/P1/raid", url.Values{"class": {"2"}}); r.code != http.StatusForbidden {
		t.Errorf("fix by the viewer: %d", r.code)
	}
	g := e.manager()
	if r := g.post("/challenges/players/P3", "/challenges/players/P3/raid", url.Values{"dawn": {"0"}}); r.code != 303 {
		t.Errorf("fix by the manager: %d\n%s", r.code, r.body)
	}
}
