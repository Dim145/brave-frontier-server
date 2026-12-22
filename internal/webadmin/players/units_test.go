package players

// Batch W5: the Units tab and the page of a unit (reading, giving, edit, deletion, rights).
// The bounds themselves are checked in admincore.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
)

// unitOf returns a unit inserted for a player (Fencer Vargas, in the test catalog).
func (e *env) unitOf(player string) int64 {
	e.t.Helper()
	if _, err := e.db.Exec(ctx, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" bb_id, bb_lvl, eqip_item_frame_id2) VALUES ($1, 10011, 1, 1, 100, 50, 40, 30, '', 0, -1);", player); err != nil {
		e.t.Fatal(err)
	}
	id, err := strconv.ParseInt(e.val("SELECT MAX(user_unit_id) FROM user_units;"), 10, 64)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestUnitsTabAndPage(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	a, c := e.unitOf("P1"), e.unitOf("P1")
	if _, err := e.db.Exec(ctx, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ('P1', $1, 1, 0, 0, 2);", a); err != nil {
		t.Fatal(err)
	}
	code, body := b.get("/players/P1/units")
	for _, want := range []string{`action="/players/P1/units/give"`, "Fencer Vargas", "leader · friends' helper",
		`href="/players/P1/units/` + strconv.FormatInt(c, 10) + `"`, "Filter the units"} {
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("Units tab: %d, %q missing", code, want)
		}
	}
	if _, body := b.get("/players/P1/units?state=leader"); strings.Contains(body, `/units/`+strconv.FormatInt(c, 10)+`"`) {
		t.Error("\"leaders\" filter: the free unit is listed")
	}
	// A filter that matches nothing: "Clear the filters" leads to the tab itself (it led to
	// the former address /players/P1/unites).
	if _, body := b.get("/players/P1/units?rarity=99"); !strings.Contains(body, "No unit matches the filters") || !strings.Contains(body, `<a class="btn btn-gold btn-sm" href="/players/P1/units">Clear the filters</a>`) {
		t.Error("empty filter: no link to /players/P1/units")
	}
	// The page of a unit; the leader cannot be deleted.
	code, body = b.get("/players/P1/units/" + strconv.FormatInt(a, 10))
	if code != 200 || !strings.Contains(body, "Edit the unit") || !strings.Contains(body, "The player first changes the leader in the game") ||
		strings.Contains(body, "/delete\"") {
		t.Errorf("leader's page: %d", code)
	}
	if code, _ := b.get("/players/P1/units/99999"); code != http.StatusNotFound {
		t.Errorf("unknown unit: %d", code)
	}
	if code, _ := b.get("/players/P2/units/" + strconv.FormatInt(a, 10)); code != http.StatusNotFound {
		t.Errorf("unit of another player: %d", code)
	}
	// Edit: only the changed fields are sent; the lock is set.
	page := "/players/P1/units/" + strconv.FormatInt(c, 10)
	code, _, h := b.post(page+"/edit", url.Values{"level": {"1"}, "type": {"1"}, "locked": {"1"}, "reason": {"test"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=unit-modified") {
		t.Fatalf("edit: %d %s", code, h.Get("Location"))
	}
	if v := e.val("SELECT favorite_flg FROM user_units WHERE user_unit_id = " + strconv.FormatInt(c, 10) + ";"); v != "1" {
		t.Errorf("lock: %s", v)
	}
	if v := e.val("SELECT COUNT(*) FROM admin_audit_log WHERE action = 'players.unit.update' AND result = 'ok';"); v != "1" {
		t.Errorf("audit: %s", v)
	}
	// Invalid input: rejection next to the form, logged.
	code, body, _ = b.post(page+"/edit", url.Values{"level": {"abc"}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "Level: a whole number is expected.") {
		t.Errorf("invalid input: %d", code)
	}
	// Deletion of a locked unit: a typed confirmation is required.
	code, body, _ = b.post(page+"/delete", url.Values{})
	if code != http.StatusConflict || !strings.Contains(body, "type its instance id again") {
		t.Errorf("deletion without confirmation: %d", code)
	}
	code, _, h = b.post(page+"/delete", url.Values{"confirmation": {strconv.FormatInt(c, 10)}, "session": {"1"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=unit-deleted-session") {
		t.Fatalf("deletion: %d %s", code, h.Get("Location"))
	}
	if e.val("SELECT COUNT(*) FROM user_units WHERE user_id = 'P1';") != "1" || e.val("SELECT token_hash IS NULL FROM gumi_live_users WHERE id = 'G1';") != "1" {
		t.Error("deletion: unit or session left")
	}
	// The last unit is protected.
	if code, body, _ := b.post("/players/P1/units/"+strconv.FormatInt(a, 10)+"/delete", url.Values{"squads": {"1"}}); code != http.StatusConflict ||
		!strings.Contains(body, "last unit") {
		t.Errorf("last unit: %d", code)
	}
	// Giving through the Presents box (the default); direct giving requires the archive.
	code, _, h = b.post("/players/P2/units/give", url.Values{"unit_id_q": {"10011"}, "count": {"2"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=unit-gift") ||
		e.val("SELECT COUNT(*) FROM user_presents WHERE user_id = 'P2' AND present_type = 6 AND target_cnt = 1;") != "2" {
		t.Errorf("gift through the box: %d %s", code, h.Get("Location"))
	}
	// The box gives a level 1 unit: a setting of the direct gift is refused, not dropped, and what
	// was typed stays. The values the game gives anyway are accepted.
	for field, value := range map[string]string{"level": "50", "bb": "10", "sbb": "1", "omni": "2", "type": "3"} {
		code, body, _ = b.post("/players/P2/units/give", url.Values{"unit_id_q": {"10011"}, "count": {"4"}, "mode": {"gift"}, field: {value}})
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, "this setting needs the direct gift") ||
			!strings.Contains(body, `name="count" type="number" inputmode="numeric" min="1" max="10" value="4"`) {
			t.Errorf("%s through the box: %d", field, code)
		}
		if field != "type" && !strings.Contains(body, `name="`+field+`" type="number"`) || !strings.Contains(body, `value="`+value+`"`) {
			t.Errorf("%s through the box: the typed value is lost", field)
		}
	}
	if n := e.val("SELECT COUNT(*) FROM user_presents WHERE user_id = 'P2';"); n != "2" {
		t.Errorf("refused gifts: %s presents, want 2", n)
	}
	code, _, h = b.post("/players/P2/units/give", url.Values{"unit_id_q": {"10011"}, "level": {"1"}, "bb": {"1"}, "sbb": {"0"}, "omni": {"0"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=unit-gift") {
		t.Errorf("gift through the box with the default settings: %d", code)
	}
	code, body, _ = b.post("/players/P2/units/give", url.Values{"unit_id": {"10011"}, "mode": {"direct"}, "level": {"5"}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "missing from the archive") {
		t.Errorf("direct gift without an archive: %d", code)
	}
}

func TestUnitsRoles(t *testing.T) {
	e := newEnv(t)
	uid := strconv.FormatInt(e.unitOf("P1"), 10)
	e.unitOf("P1")
	viewer := e.as("viewer", adminauth.RoleViewer)
	code, body := viewer.get("/players/P1/units/" + uid)
	if code != 200 || strings.Contains(body, "/edit\"") || !strings.Contains(body, "Read-only") {
		t.Errorf("viewer, unit: %d", code)
	}
	for _, path := range []string{"/players/P1/units/give", "/players/P1/units/" + uid + "/edit", "/players/P1/units/" + uid + "/delete"} {
		if code, _, _ := viewer.post(path, url.Values{"unit_id": {"10011"}, "locked": {"1"}}); code != http.StatusForbidden {
			t.Errorf("viewer, %s: %d", path, code)
		}
	}
	if e.val("SELECT COUNT(*) FROM user_units WHERE user_id = 'P1';") != "2" || e.val("SELECT COUNT(*) FROM user_presents;") != "0" {
		t.Error("a write by the viewer succeeded")
	}
}
