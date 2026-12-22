package players

// From the complaint to the repair: the four complaints, the composer "Give…", the receipt and
// its undo, the effect scale, the tabs.

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
)

func withDiag(d *db.DB, cfg *Config) {
	cfg.Diag = diag.New(diag.Config{DB: d, Core: cfg.Service, Catalog: cfg.Catalog, Log: quiet})
}

func (e *env) exec(sql string) {
	e.t.Helper()
	if _, err := e.db.Exec(ctx, sql); err != nil {
		e.t.Fatal(err)
	}
}

func wantAll(t *testing.T, where, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%s: %q missing", where, w)
		}
	}
	if m := inlineRe.FindString(body); m != "" {
		t.Errorf("%s: inline style or script: %q", where, m)
	}
}

func TestComplaints(t *testing.T) {
	e := newEnv(t, withDiag)
	b := e.owner()
	// A player with no unit, no gift, who never logged in: every complaint has an answer.
	_, body := b.get("/players/P2")
	wantAll(t, "sheet", body, "What is happening?", `href="/players/P2?complaint=missing_gift#happening"`, "They are stuck", "Never seen on this server", "No unit yet")
	for complaint, want := range map[string]string{
		"missing_gift": "The Presents box is empty", "lost_unit": "The server keeps no trace of units sold, fused or evolved",
		"stuck": "No fight is open", "cannot_login": "They have no username account",
	} {
		code, body := b.get("/players/P2?complaint=" + complaint)
		if code != 200 {
			t.Errorf("%s: %d", complaint, code)
		}
		wantAll(t, complaint, body, want, `aria-current="true"`)
	}
	// With findings, each has its repair.
	if code, _, _ := b.post("/players/P1/give", url.Values{"kind": {"gems"}, "count": {"5"}, "op": {"send"}}); code != http.StatusSeeOther {
		t.Fatalf("gift: %d", code)
	}
	_, body = b.get("/players/P1?complaint=missing_gift")
	wantAll(t, "gift waiting", body, "Gifts wait in the Presents box: 1", "See the Presents box")
	e.exec("UPDATE user_info SET open_mission_id = 1001 WHERE id = 'P1';")
	_, body = b.get("/players/P1?complaint=stuck")
	wantAll(t, "open fight", body, "A fight ", "End the session", `action="/players/P1/session"`, "Their fight in progress will be lost.")
	_, body = b.get("/players/P1?complaint=lost_unit&unit_id_q=fencer+vargas")
	wantAll(t, "lost unit", body, "They never had Fencer Vargas", `value="10011"`)
	_, body = b.get("/players/P1?complaint=lost_unit&unit_id_q=nobody")
	wantAll(t, "unknown unit", body, "This unit is unknown")
	// A viewer reads the answers, without the repairs that write.
	viewer := e.as("viewer", adminauth.RoleViewer)
	_, body = viewer.get("/players/P1?complaint=stuck")
	wantAll(t, "viewer", body, "A fight ")
	if strings.Contains(body, `action="/players/P1/session"`) || strings.Contains(body, "data-give") {
		t.Error("viewer: a write is offered")
	}
	// An unknown complaint is ignored; without the service, the page says so.
	if code, body := b.get("/players/P1?complaint=xyz"); code != 200 || strings.Contains(body, "What the server found") {
		t.Errorf("unknown complaint: %d", code)
	}
	_, body = newEnv(t).owner().get("/players/P1?complaint=stuck")
	wantAll(t, "no diagnosis", body, "The diagnosis is unavailable on this server.")
}

func TestComposer(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	for _, c := range []struct {
		form           url.Values
		sentence, sent string // what is read back, then the row of the box
	}{
		{url.Values{"kind": {"gems"}, "count": {"5"}, "text": {"Sorry"}}, "5 gems to Alice, through the Presents box.", "8||5"},
		{url.Values{"kind": {"gems"}}, "1 gem to Alice, through the Presents box.", "8||1"},
		{url.Values{"kind": {"zel"}, "count": {"1 500"}}, "1,500 zel to Alice, through the Presents box.", "3||1500"},
		{url.Values{"kind": {"karma"}, "count": {"20"}, "unit_id": {"10011"}}, "20 karma to Alice, through the Presents box.", ""},
		{url.Values{"kind": {"unit"}, "count": {"2"}, "unit_id": {"10011"}}, "2 × Fencer Vargas to Alice, through the Presents box.", "6|10011|1"},
		{url.Values{"kind": {"item"}, "count": {"3"}, "item_id_q": {"cure"}}, "3 × Cure to Alice, through the Presents box.", "4|20000|3"},
	} {
		before := e.val("SELECT COUNT(*) FROM user_presents;")
		c.form.Set("op", "check")
		code, body, _ := b.post("/players/P1/give", c.form)
		if code != 200 || e.val("SELECT COUNT(*) FROM user_presents;") != before {
			t.Errorf("%v: check %d, or something was sent", c.form, code)
		}
		wantAll(t, "read back", body, c.sentence, `value="send"`)
		c.form.Set("op", "send")
		code, _, h := b.post("/players/P1/give", c.form)
		if code != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/players/P1?ok=gift&entry=") {
			t.Fatalf("%v: send %d %s", c.form, code, h.Get("Location"))
		}
		if got := e.val("SELECT present_type || '|' || target_id || '|' || target_cnt FROM user_presents ORDER BY present_id DESC LIMIT 1;"); c.sent != "" && got != c.sent {
			t.Errorf("%v: sent %s, want %s", c.form, got, c.sent)
		}
	}
	n := e.val("SELECT COUNT(*) FROM user_presents;")
	// Input errors: said, what was typed is kept, nothing goes out.
	for _, c := range []struct {
		form url.Values
		want []string
	}{
		{url.Values{"kind": {"gems"}, "count": {"many"}, "text": {"Hello"}}, []string{"type a whole number", `value="many"`, `value="Hello"`}},
		{url.Values{"kind": {"gems"}, "count": {"0"}}, []string{"type a whole number"}},
		{url.Values{"kind": {"gems"}, "count": {"10000"}}, []string{"9,999 at most in one gift"}},
		{url.Values{"kind": {"unit"}, "count": {"11"}, "unit_id": {"10011"}}, []string{"10 at most in one gift", "Fencer Vargas"}},
		{url.Values{"kind": {"unit"}, "unit_id_q": {"Vargos"}}, []string{"Which unit: pick it in the list", `value="Vargos"`}},
		{url.Values{"kind": {"item"}, "item_id_q": {"99"}}, []string{"Which item: pick it in the list"}},
	} {
		c.form.Set("op", "send")
		code, body, _ := b.post("/players/P1/give", c.form)
		if code != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d", c.form, code)
		}
		wantAll(t, "input error", body, append(c.want, "Nothing was sent.", `value="`+c.form.Get("kind")+`" checked`)...)
	}
	// Changed after the sentence was read: read again, not sent.
	code, body, _ := b.post("/players/P1/give", url.Values{"kind": {"gems"}, "count": {"50"}, "read": {"5 gems"}, "op": {"send"}})
	if code != 200 || !strings.Contains(body, "50 gems to Alice") || e.val("SELECT COUNT(*) FROM user_presents;") != n {
		t.Errorf("changed after reading: %d", code)
	}
	// The filled-in address (repairs), and a viewer, who gives nothing.
	_, body = b.get("/players/P1/give?kind=unit&unit_id=10011&count=1")
	wantAll(t, "filled in", body, "1 × Fencer Vargas to Alice")
	// An item by its exact kind is an item; a kind the form does not have (the shop gives back a cost
	// in guild tokens this way) never becomes as many gems.
	_, body = b.get("/players/P1/give?kind=material&item_id=1&count=2")
	wantAll(t, "material", body, `value="item" checked`)
	_, body = b.get("/players/P1/give?kind=guild_tokens&count=500")
	wantAll(t, "another kind", body, "This form gives gems, zel, karma, units and items.")
	if strings.Contains(body, `value="500"`) || strings.Contains(body, "500 gems") {
		t.Error("500 guild tokens become 500 gems")
	}
	if code, _, _ := b.post("/players/P1/give", url.Values{"kind": {"guild_tokens"}, "count": {"500"}, "op": {"send"}}); code != http.StatusUnprocessableEntity {
		t.Errorf("another kind, sent: %d", code)
	}
	if code, _ := b.get("/players/nobody/give"); code != http.StatusNotFound {
		t.Errorf("unknown player: %d", code)
	}
	viewer := e.as("viewer", adminauth.RoleViewer)
	if code, _ := viewer.get("/players/P1/give"); code != http.StatusForbidden {
		t.Errorf("viewer, composer: %d", code)
	}
	if code, _, _ := viewer.post("/players/P1/give", url.Values{"kind": {"gems"}, "op": {"send"}}); code != http.StatusForbidden {
		t.Errorf("viewer, gift: %d", code)
	}
}

var entryRe = regexp.MustCompile(`entry=(\d+)`)

func TestReceiptAndUndo(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	entry := func(h http.Header) string {
		t.Helper()
		m := entryRe.FindStringSubmatch(h.Get("Location"))
		if m == nil {
			t.Fatalf("no entry in %q", h.Get("Location"))
		}
		return m[1]
	}
	gems := func() string { return e.val("SELECT gems || ',' || zel FROM user_info WHERE id = 'P1';") }
	_, _, h := b.post("/players/P1/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"5"}, "zel_op": {"remove"}, "zel_val": {"1000"}, "reason": {"outage"}})
	id := entry(h)
	_, body := b.get(h.Get("Location"))
	wantAll(t, "receipt", body, "More: 5 gems (100 → 105).", "Less: 1,000 zel (5,000 → 4,000).", "By admin", "Reason: outage",
		`action="/players/P1/undo"`, `name="entry" value="`+id+`"`, "When will they see it?", "has not come yet")
	// Undone once, audited, never twice.
	code, _, h := b.post("/players/P1/undo", url.Values{"entry": {id}})
	if code != http.StatusSeeOther || gems() != "100,5000" {
		t.Fatalf("undo: %d, %s", code, gems())
	}
	_, body = b.get(h.Get("Location"))
	wantAll(t, "receipt of the undo", body, "Less: 5 gems (105 → 100).", "This was itself an undo.")
	if n := e.val("SELECT COUNT(*) FROM admin_audit_log WHERE action = 'players.currencies.update' AND result = 'ok' AND after_json LIKE '%undo of log entry " + id + "%';"); n != "1" {
		t.Errorf("undo audited: %s", n)
	}
	code, body, _ = b.post("/players/P1/undo", url.Values{"entry": {id}})
	if code != http.StatusConflict || !strings.Contains(body, "Already undone.") || gems() != "100,5000" {
		t.Errorf("second undo: %d, %s", code, gems())
	}
	// Already spent: refused, nothing written.
	_, _, h = b.post("/players/P1/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"50"}})
	id = entry(h)
	e.exec("UPDATE user_info SET gems = 20 WHERE id = 'P1';")
	_, body = b.get(h.Get("Location"))
	wantAll(t, "spent", body, "only 20 gems left")
	if code, _, _ := b.post("/players/P1/undo", url.Values{"entry": {id}}); code != http.StatusConflict || gems() != "20,5000" {
		t.Errorf("undo of spent gems: %d, %s", code, gems())
	}
	// A gift: taken back while it waits, not once claimed.
	_, _, h = b.post("/players/P1/give", url.Values{"kind": {"unit"}, "count": {"2"}, "unit_id": {"10011"}, "op": {"send"}, "text": {"Sorry"}})
	id = entry(h)
	_, body = b.get(h.Get("Location"))
	wantAll(t, "gift", body, "In the Presents box of Alice: 2 × Fencer Vargas.", "Message: Sorry", `action="/players/P1/undo"`)
	if code, _, _ := b.post("/players/P1/undo", url.Values{"entry": {id}}); code != http.StatusSeeOther || e.val("SELECT COUNT(*) FROM user_presents;") != "0" {
		t.Errorf("undo of a gift: %d", code)
	}
	_, _, h = b.post("/players/P1/give", url.Values{"kind": {"gems"}, "count": {"5"}, "op": {"send"}})
	e.exec("UPDATE user_presents SET is_receipt = 1;")
	_, body = b.get(h.Get("Location"))
	wantAll(t, "claimed", body, "the player has already claimed it")
	if code, _, _ := b.post("/players/P1/undo", url.Values{"entry": {entry(h)}}); code != http.StatusConflict {
		t.Errorf("undo of a claimed gift: %d", code)
	}
	// The other changes say why there is no undo.
	_, _, h = b.post("/players/P1/level", url.Values{"level": {"5"}})
	id = entry(h)
	_, body = b.get(h.Get("Location"))
	wantAll(t, "level", body, "No undo: a level gained")
	if code, _, _ := b.post("/players/P1/undo", url.Values{"entry": {id}}); code != http.StatusConflict {
		t.Errorf("undo of a level: %d", code)
	}
	// An entry of another player or of another account: no receipt, no undo.
	if code, _, _ := b.post("/players/P2/undo", url.Values{"entry": {id}}); code != http.StatusConflict {
		t.Errorf("entry of another player: %d", code)
	}
	viewer := e.as("viewer", adminauth.RoleViewer)
	if _, body := viewer.get(h.Get("Location")); strings.Contains(body, `class="receipt"`) {
		t.Error("the receipt shows to another account")
	}
	if code, _, _ := viewer.post("/players/P1/undo", url.Values{"entry": {id}}); code != http.StatusForbidden {
		t.Errorf("viewer, undo: %d", code)
	}
}

func TestTabs(t *testing.T) {
	e := newEnv(t)
	e.unitOf("P1")
	b := e.owner()
	current := regexp.MustCompile(`(?s)<nav class="pl-nav".*?</nav>`)
	for path, tab := range map[string]string{"": "", "/currencies": "", "/audit-log": "", "/units": "/units", "/items": "/items",
		"/gifts": "/gifts", "/account": "/gifts", "/progression": "/progression"} {
		code, body := b.get("/players/P1" + path)
		nav := current.FindString(body)
		if code != 200 || strings.Count(nav, `aria-current="page"`) != 1 || !strings.Contains(nav, `href="/players/P1`+tab+`" aria-current="page"`) {
			t.Errorf("%s: %d, current tab: %s", path, code, nav)
		}
		if !strings.Contains(body, "data-give") {
			t.Errorf("%s: no composer", path)
		}
	}
	// The grid carries what the script filters on, and the server filters without it.
	_, body := b.get("/players/P1/units")
	wantAll(t, "grid", body, `data-element="fire" data-rarity="2" data-state="free"`, "data-unit-filters")
	if _, body = b.get("/players/P1/units?element=fire&rarity=2"); !strings.Contains(body, "Fencer Vargas</strong>") {
		t.Error("filter by element and rarity: the unit is missing")
	}
	if code, body := b.get("/players/sheet.js"); code != 200 || !strings.Contains(body, "data-give") {
		t.Errorf("script: %d", code)
	}
}

// A player in the game: the state in words, the effect of a write, the end of their session.
func TestOnlineInAFight(t *testing.T) {
	gme.ResetActivity()
	t.Cleanup(gme.ResetActivity)
	e := newEnv(t, func(d *db.DB, cfg *Config) {
		cfg.Service = admincore.New(admincore.Options{DB: d, Log: quiet}) // the real clock: that of the activity
		withDiag(d, cfg)
	})
	b := e.owner()
	e.exec("UPDATE gumi_live_users SET token_hash = '" + account.Sha256Hex("t") + "';")
	if _, err := gme.GetUserIdentity(ctx, e.db, packets.LoginInfoReq{GumiLiveUserid: "G1", GumiLiveToken: "t", UserID: "P1"}, false, false); err != nil {
		t.Fatal(err)
	}
	_, body := b.get("/players/P1")
	wantAll(t, "online", body, "Online, not in a fight")
	_, _, h := b.post("/players/P1/give", url.Values{"kind": {"gems"}, "count": {"5"}, "op": {"send"}})
	_, body = b.get(h.Get("Location"))
	wantAll(t, "effect, online", body, "they see it as soon as they open their Presents box")
	if strings.Contains(body, "To make it sooner") {
		t.Error("ending the session is offered for nothing")
	}
	e.exec("UPDATE user_info SET open_mission_id = 1001 WHERE id = 'P1';")
	_, body = b.get(h.Get("Location"))
	wantAll(t, "effect, in a fight", body, "Online, in a fight:", "Alice is in a fight", "To make it sooner, end their session.", "Their fight in progress will be lost.",
		`action="/players/P1/session"`)
}
