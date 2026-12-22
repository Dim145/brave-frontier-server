package gifts

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

func (e *env) drafts() int64 { return e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns;") }

func (e *env) presents() int64 { return e.count("SELECT COUNT(*) AS n FROM user_presents;") }

// TestJourneyWhat: the composer adds and removes rows without saving, keeps what is typed with
// its errors, and saves a draft that waits for its players.
func TestJourneyWhat(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const page = "/gifts/new"
	f := url.Values{"op": {"add:unit"}, "title": {"Party"}, "description": {"Hi!"}, "lot0_type": {"gems"}, "lot0_n": {"5"}}
	checkPage(t, "add a unit", b.post(page, page, f), 200, `name="lot0_n" min="1" max="9999" value="5"`, `data-pick="units"`, "Hi!</textarea>", `value="Party"`)
	f.Set("op", "add:gems") // already there: not twice
	if r := b.post(page, page, f); strings.Contains(r.body, "lot1_type") {
		t.Error("gems added twice")
	}
	f = url.Values{"op": {"remove:0"}, "lot0_type": {"gems"}, "lot0_n": {"5"}, "lot1_type": {"zel"}, "lot1_n": {"700"}}
	r := b.post(page, page, f)
	checkPage(t, "remove", r, 200, `name="lot0_type" value="zel"`, `value="700"`)
	if strings.Contains(r.body, "lot1_type") {
		t.Error("the row is still there")
	}
	f = url.Values{"op": {"read"}, "lot0_type": {"item"}, "lot0_id": {"potion"}, "lot0_n": {"2"}}
	checkPage(t, "item by name", b.post(page, page, f), 200, "<strong>Each player</strong> will receive <strong>2 Potion</strong>")
	// Rejections: beside their field, with what was typed.
	f = url.Values{"op": {"save"}, "title": {""}, "lot0_type": {"gems"}, "lot0_n": {"10000"}, "lot1_type": {"item"}, "lot1_id": {"nothing"}, "lot1_n": {"1"}}
	checkPage(t, "rejection", b.post(page, page, f), 422, "3 points to fix", "Give the campaign a title.", "Gift 1: a quantity from 1 to 9,999.",
		"Gift 2: choose what to give, or remove the row.", `value="10000"`, `href="#lot0_n"`, `id="lot1_id-err"`)
	checkPage(t, "no gift", b.post(page, page, url.Values{"op": {"save"}, "title": {"Empty"}}), 422, "Add at least one gift.")
	if n := e.drafts(); n != 0 {
		t.Fatalf("%d draft(s) written before the first Continue", n)
	}
	r = b.post(page, page, gemsOf("Party", "5"))
	if r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/1/who" {
		t.Fatalf("save: %d %s", r.code, r.loc)
	}
	// The draft waits for its players: neither the steps after nor a start are possible.
	for _, to := range []string{"/when", "/check", "/resume"} {
		if r = b.get("/gifts/campaigns/1" + to); r.loc != "/gifts/campaigns/1/who" {
			t.Errorf("%s without players: %d %s", to, r.code, r.loc)
		}
	}
	r = b.post("/gifts/campaigns/1/who", "/gifts/campaigns/1/launch", url.Values{})
	checkPage(t, "launch without players", r, 422, "Rejected: no player matches these criteria")
	checkPage(t, "draft page", b.get("/gifts/campaigns/1"), 200, "Not chosen yet", "/gifts/campaigns/1/resume")
	if n := e.presents(); n != 0 {
		t.Fatalf("%d gift(s) sent", n)
	}
	// Permission: a viewer reads the page of the campaign, not the steps, and writes nothing.
	v := e.viewer()
	for _, step := range []string{"/edit", "/who", "/when", "/check", "/resume"} {
		if r = v.get("/gifts/campaigns/1" + step); r.code != http.StatusForbidden {
			t.Errorf("viewer on %s: %d", step, r.code)
		}
	}
	for _, act := range []string{"/edit", "/who", "/when", "/test", "/keep"} {
		if r = v.post("/gifts/campaigns/1", "/gifts/campaigns/1"+act, url.Values{"player": {"P1"}, "audience": {"all"}, "rhythm": {"now"}}); r.code != http.StatusForbidden {
			t.Errorf("viewer posts %s: %d", act, r.code)
		}
	}
	if r = v.get("/gifts/campaigns/1"); strings.Contains(r.body, "/resume") {
		t.Error("the viewer sees Resume")
	}
}

// TestJourneyWho: the numbers of the cards are the server's, and each choice gives its target.
func TestJourneyWho(t *testing.T) {
	e := newEnv(t)
	day := int64(86400)
	now := testNow.Unix()
	for id, at := range map[string][2]int64{"G1": {now - day, now - 300*day}, "G2": {now - 90*day, now - 300*day}, "G3": {now - day, now - 2*day}} {
		if _, err := e.db.Exec(ctx, "UPDATE gumi_live_users SET last_login_at = $1, created_at = $2 WHERE id = $3;", at[0], at[1], id); err != nil {
			t.Fatal(err)
		}
	}
	b := e.owner()
	b.post("/gifts/new", "/gifts/new", gemsOf("Party", "5"))
	const who = "/gifts/campaigns/1/who"
	card := func(id, n string) string { return `id="gc-n-` + id + `" data-live-part>` + n + " " }
	checkPage(t, "cards", b.get(who), 200, card("all", "2"), card("active", "1"), card("new", "0"), card("away", "1"), `value="all" checked`)
	checkPage(t, "with Sandbox", b.post(who, who, url.Values{"op": {"read"}, "audience": {"new"}, "sandbox": {"1"}}), 200, card("all", "3"), card("active", "2"), card("new", "1"),
		"<strong>1 player</strong> will receive <strong>5 gems</strong>")
	checkPage(t, "criteria, none yet", b.post(who, who, url.Values{"op": {"read"}, "audience": {"filters"}}), 200, "<strong>Each player</strong> will receive", `value="filters" checked`)
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"audience": {"all"}}, `{"all":true}`},
		{url.Values{"audience": {"active"}, "ids": {"P1"}}, `{"active_days":7}`}, // the fields of the other choices do not count
		{url.Values{"audience": {"new"}}, `{"new_days":7}`},
		{url.Values{"audience": {"away"}}, `{"inactive_days":30}`},
		{url.Values{"audience": {"one"}, "player": {"P2"}}, `{"ids":["P2"]}`},
		{url.Values{"audience": {"list"}, "ids": {"P1\n271 828 182, P2"}}, `{"ids":["P1","271828182","P2"]}`},
		{url.Values{"audience": {"filters"}, "min_level": {"10"}, "with_username": {"1"}}, `{"min_level":10,"with_username":true}`},
	} {
		if r := b.post(who, who, c.form); r.code != http.StatusSeeOther {
			t.Errorf("%v: %d\n%s", c.form, r.code, r.body)
			continue
		}
		res, err := e.db.Exec(ctx, "SELECT target_json FROM admin_gift_campaigns WHERE id = 1;")
		if err != nil || res.At(0).String("target_json") != c.want {
			t.Errorf("%v: %s %v, want %s", c.form, res.At(0).String("target_json"), err, c.want)
		}
		checkPage(t, "chosen again", b.get(who), 200, `value="`+c.form.Get("audience")+`" checked`)
	}
	for _, c := range []struct {
		form url.Values
		want []string
	}{
		{url.Values{"audience": {"one"}}, []string{"Choose the player.", `id="player-err"`}},
		{url.Values{"audience": {"one"}, "player": {"P9"}}, []string{"No player has this id.", `value="P9"`}},
		{url.Values{"audience": {"one"}, "player": {"P3"}}, []string{"This player is in Sandbox mode"}},
		{url.Values{"audience": {"list"}}, []string{"Type at least one id."}},
		{url.Values{"audience": {"filters"}}, []string{"Fill in at least one criterion."}},
		{url.Values{"audience": {"filters"}, "min_level": {"many"}}, []string{"A whole number, or nothing.", `value="many"`}},
		{url.Values{}, []string{"Choose who receives the gift."}},
	} {
		checkPage(t, c.form.Encode(), b.post(who, who, c.form), 422, c.want...)
	}
	checkPage(t, "unknown ids", b.post(who, who, url.Values{"op": {"read"}, "audience": {"list"}, "ids": {"P1\nnope"}}), 200, "These match nobody:", "nope")
	if e.presents() != 0 {
		t.Error("choosing the players sent something")
	}
}

// TestReadback: the sentence, in both languages, for each way to choose the moment.
func TestReadback(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	what := url.Values{"title": {"Party"}, "lot0_type": {"gems"}, "lot0_n": {"5"}, "lot1_type": {"item"}, "lot1_id": {"21000"}, "lot1_n": {"3"}}
	b.draft(what, url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	const when, check = "/gifts/campaigns/1/when", "/gifts/campaigns/1/check"
	at := url.Values{"day": {"2026-12-24"}, "time": {"18:00"}}
	with := func(kv ...string) url.Values {
		f := url.Values{"day": at["day"], "time": at["time"]}
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	language := func(lang string) {
		if r := b.post("/gifts", "/lang", url.Values{"lang": {lang}, "next": {"/gifts"}}); r.code != http.StatusSeeOther {
			t.Fatalf("language %s: %d", lang, r.code)
		}
	}
	for _, c := range []struct {
		form           url.Values
		en, fr         string
		button, bouton string
	}{
		{with("rhythm", "now"), "As soon as you confirm, <strong>2 players</strong> will receive <strong>5 gems and 3 Potion</strong>, once.",
			"Dès que vous confirmez, <strong>2 joueurs</strong> recevront <strong>5 gemmes et 3 Potion</strong>, une seule fois.",
			"Send now to 2 players", "Envoyer maintenant à 2 joueurs"},
		{with("rhythm", "once"), "Thursday 24 December at 18:00, <strong>2 players</strong> will receive <strong>5 gems and 3 Potion</strong>, once.",
			"Jeudi 24 décembre à 18:00, <strong>2 joueurs</strong> recevront <strong>5 gemmes et 3 Potion</strong>, une seule fois.",
			"Schedule for ", "Programmer pour le 24/12 à 18:00"},
		{with("rhythm", "series", "every", "weekly"), "Thursday 24 December at 18:00, then <strong>every week</strong>, <strong>2 players</strong> will receive <strong>5 gems and 3 Potion</strong>, until you stop the series.",
			"Jeudi 24 décembre à 18:00, puis <strong>chaque semaine</strong>, <strong>2 joueurs</strong> recevront <strong>5 gemmes et 3 Potion</strong>, jusqu'à ce que vous arrêtiez la série.",
			"Schedule the series from ", "Programmer la série à partir du 24/12 à 18:00"},
		{with("rhythm", "series", "every", "daily", "times", "3"), "Thursday 24 December at 18:00, then <strong>every day</strong>, <strong>2 players</strong> will receive <strong>5 gems and 3 Potion</strong>: 3 times in all, the last one Saturday 26 December at 18:00.",
			"Jeudi 24 décembre à 18:00, puis <strong>chaque jour</strong>, <strong>2 joueurs</strong> recevront <strong>5 gemmes et 3 Potion</strong> : 3 fois en tout, la dernière samedi 26 décembre à 18:00.",
			"Schedule the series from ", "Programmer la série à partir du 24/12 à 18:00"},
	} {
		if r := b.post(when, when, c.form); r.code != http.StatusSeeOther {
			t.Fatalf("%v: %d\n%s", c.form, r.code, r.body)
		}
		checkPage(t, "English", b.get(check), 200, c.en, c.button)
		language("fr")
		checkPage(t, "French", b.get(check), 200, c.fr, c.bouton)
		language("en")
	}
	// One player: the singular, and the name when the player was named.
	b.post("/gifts/campaigns/1/who", "/gifts/campaigns/1/who", url.Values{"audience": {"one"}, "player": {"P1"}})
	b.post(when, when, with("rhythm", "once"))
	language("fr")
	checkPage(t, "one player", b.get(check), 200, "Jeudi 24 décembre à 18:00, <strong>Alice</strong> recevra <strong>5 gemmes et 3 Potion</strong>, une seule fois.")
}

// TestJourneyCheck: warnings in plain words with their choices, the test to one player, a draft
// changed meanwhile, the model kept, and what is written equal to a plain save and schedule.
func TestJourneyCheck(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// The past campaigns gave about 2 gems in all.
	b.draft(gemsOf("Before", "1"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	if r := b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/launch", url.Values{}); r.loc != "/gifts/campaigns/1/next" {
		t.Fatalf("first campaign: %d %s", r.code, r.loc)
	}
	day := testNow.In(gme.LocalZone()).AddDate(0, 0, 3).Format(time.DateOnly)
	what := url.Values{"title": {"Big"}, "description": {"Enjoy!"}, "lot0_type": {"gems"}, "lot0_n": {"10"}}
	b.draft(what, url.Values{"audience": {"list"}, "ids": {"P1\nP2\nnope"}}, url.Values{"rhythm": {"once"}, "day": {day}, "time": {"18:00"}})
	const check = "/gifts/campaigns/2/check"
	r := b.get(check)
	checkPage(t, "warnings", r, 200, "10 times the usual amount: gems", "This campaign gives 20 in all. Your past ones gave about 2.", "It is intended", "Change the quantity",
		"1 id of the list matches nobody", "They will be left out: nope.", "Fix the list", "Given in all", "You can cancel until")
	r = b.get(check + "?ok=gems%3A")
	if strings.Contains(r.body, "times the usual amount") {
		t.Error("the accepted warning is still there")
	}
	// The test: one player, nothing else changes, marked in the audit log.
	before := e.presents()
	checkPage(t, "test without a player", b.post(check, "/gifts/campaigns/2/test", url.Values{}), 422, "Choose the player who receives the test.")
	checkPage(t, "test to nobody", b.post(check, "/gifts/campaigns/2/test", url.Values{"player": {"P9"}}), 422, "No player has this id.", `value="P9"`)
	r = b.post(check, "/gifts/campaigns/2/test", url.Values{"player": {"P3"}}) // in Sandbox mode: a good test player
	if r.code != http.StatusSeeOther || r.loc != check+"?tested=P3" {
		t.Fatalf("test: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "tested", b.get(r.loc), 200, "The test is in the Presents box of <strong>Cid</strong>.")
	if n := e.presents(); n != before+1 || e.count("SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P3' AND description = 'Enjoy!';") != 1 {
		t.Errorf("gifts after the test: %d, before: %d", n, before)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE id = 2 AND state = 'draft';"); n != 1 {
		t.Error("the test changed the campaign")
	}
	recs, _ := audit.List(ctx, e.db, audit.Filter{Action: "gifts.campaign.test", Result: audit.ResultOK, Limit: 5})
	if len(recs) != 1 || recs[0].TargetID != "2" || !strings.HasPrefix(i18n.Decode("en", recs[0].Summary), "TEST of campaign") {
		t.Errorf("audit of the test: %+v", recs)
	}
	// Changed since it was read: read again, nothing sent.
	what.Set("lot0_n", "11")
	b.post("/gifts/campaigns/2/edit", "/gifts/campaigns/2/edit", what)
	r = b.post(check, "/gifts/campaigns/2/schedule", url.Values{"seen": {"0123456789abcdef"}})
	checkPage(t, "changed since", r, 409, "This campaign changed since you read it", "11 gems")
	// The real one: the same row as SaveCampaign and ScheduleCampaign give by hand.
	seen := seenRe.FindStringSubmatch(b.get(check).body)
	if seen == nil {
		t.Fatal("no fingerprint on the check page")
	}
	if r = b.post(check, "/gifts/campaigns/2/schedule", url.Values{"seen": {seen[1]}}); r.loc != "/gifts/campaigns/2/next" {
		t.Fatalf("schedule: %d %s\n%s", r.code, r.loc, r.body)
	}
	at, _ := time.ParseInLocation("2006-01-02 15:04", day+" 18:00", gme.LocalZone())
	admin := admincore.AdminActor(1, "admin", "127.0.0.1")
	plain, err := e.core.SaveCampaign(ctx, admin, 0, admincore.CampaignInput{Title: "Big", Description: "Enjoy!", Rewards: []admincore.CampaignReward{{Type: "gems", Count: 11}},
		Target: admincore.CampaignTarget{IDs: []string{"P1", "P2", "nope"}}, ScheduledAt: at.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.core.ScheduleCampaign(ctx, admin, plain.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns a JOIN admin_gift_campaigns b ON a.title = b.title AND a.description = b.description AND a.rewards_json = b.rewards_json"+
		" AND a.target_json = b.target_json AND a.scheduled_at = b.scheduled_at AND a.repeat_every = b.repeat_every AND a.state = b.state WHERE a.id = 2 AND b.id = $1;", plain.ID); n != 1 {
		t.Error("the journey does not write what a plain save and schedule write")
	}
	// Kept as a model: a card, not a campaign; copied, never sent.
	if r = b.post("/gifts/campaigns/2/next", "/gifts/campaigns/2/keep", url.Values{}); r.loc != "/gifts/campaigns/2/next?kept=1" {
		t.Fatalf("keep: %d %s", r.code, r.loc)
	}
	checkPage(t, "list", b.get("/gifts"), 200, "Your model", "/gifts/new?template=4")
	checkPage(t, "model page", b.get("/gifts/campaigns/4"), 200, "This is a model: it is never sent itself.")
	checkPage(t, "from the model", b.get("/gifts/new?template=4"), 200, `value="Big"`, "Enjoy!</textarea>", `value="11"`)
	r = b.post("/gifts/campaigns/2", "/gifts/campaigns/4/launch", url.Values{})
	if r.code == http.StatusSeeOther {
		t.Error("a model was launched")
	}
}

// TestJourneyResume: a draft is taken up again at the first step that is not done.
func TestJourneyResume(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	resume := func(want string) {
		t.Helper()
		if r := b.get("/gifts/campaigns/1/resume"); r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/1"+want {
			t.Errorf("resume: %d %s, want %s", r.code, r.loc, want)
		}
	}
	b.post("/gifts/new", "/gifts/new", gemsOf("Party", "5"))
	resume("/who")
	b.post("/gifts/campaigns/1/who", "/gifts/campaigns/1/who", url.Values{"audience": {"all"}})
	resume("/when")
	b.post("/gifts/campaigns/1/when", "/gifts/campaigns/1/when", url.Values{"rhythm": {"once"}, "day": {"2026-12-24"}, "time": {"18:00"}})
	resume("/check")
	if _, err := e.db.Exec(ctx, "UPDATE admin_gift_campaigns SET scheduled_at = 5 WHERE id = 1;"); err != nil {
		t.Fatal(err)
	}
	resume("/when")
	checkPage(t, "list", b.get("/gifts"), 200, "To fix", "/gifts/campaigns/1/resume", "One campaign needs you")
	checkPage(t, "late draft", b.get("/gifts/campaigns/1/check"), 200, "The date has passed", "Change the date")
}

// TestDeliveryVerdict: a sending stopped halfway says who is missing and sends again to them.
func TestDeliveryVerdict(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	b.draft(gemsOf("Party", "5"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	for _, sql := range []string{
		"UPDATE admin_gift_campaigns SET state = 'failed', started_at = 1800000000, finished_at = 1800000060, delivered = 1, error = 'disk full' WHERE id = 1;",
		"INSERT INTO admin_gift_deliveries (campaign_id, user_id, present_ids, delivered_at) VALUES (1, 'P1', '', 5);",
	} {
		if _, err := e.db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	checkPage(t, "failed", b.get("/gifts/campaigns/1"), 200, "To fix", "1 of 2 players received it.", "1 player got nothing", "Send again to this player", "disk full")
	if r := b.post("/gifts/campaigns/1", "/gifts/campaigns/1/resume", url.Values{}); r.loc != "/gifts/campaigns/1?done=resumed" {
		t.Fatalf("send again: %d %s", r.code, r.loc)
	}
	checkPage(t, "finished", b.get("/gifts/campaigns/1"), 200, "2 of 2 players received it.")
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P2';"); n != 1 || e.presents() != 1 {
		t.Errorf("sent again to P2: %d gift(s), %d in all", n, e.presents())
	}
}

// TestLaunchChangedSinceRead: "Send without waiting" on a scheduled campaign sends what its page
// showed; put back to draft and changed meanwhile (another tab, another account), it is read again.
func TestLaunchChangedSinceRead(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	admin := admincore.AdminActor(1, "admin", "127.0.0.1")
	in := admincore.CampaignInput{Title: "Alice", Rewards: []admincore.CampaignReward{{Type: "gems", Count: 5}},
		Target: admincore.CampaignTarget{IDs: []string{"P1"}}, ScheduledAt: testNow.AddDate(1, 0, 0).Unix()}
	if _, err := e.core.SaveCampaign(ctx, admin, 0, in); err != nil {
		t.Fatal(err)
	}
	const page, launch = "/gifts/campaigns/1", "/gifts/campaigns/1/launch"
	read := func() string {
		t.Helper()
		m := seenRe.FindStringSubmatch(b.get(page).body)
		if m == nil {
			t.Fatal("no fingerprint on the page of a scheduled campaign")
		}
		return m[1]
	}
	schedule := func() {
		t.Helper()
		if _, err := e.core.ScheduleCampaign(ctx, admin, 1, true); err != nil {
			t.Fatal(err)
		}
	}
	schedule()
	seen := read()
	if _, err := e.core.UnscheduleCampaign(ctx, admin, 1); err != nil {
		t.Fatal(err)
	}
	in.Rewards[0].Count = 5000
	if _, err := e.core.SaveCampaign(ctx, admin, 1, in); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "changed, draft", b.post(page, launch, url.Values{"seen": {seen}}), 409, "This campaign changed since you read it", "5,000 gems")
	schedule()
	checkPage(t, "changed, scheduled again", b.post(page, launch, url.Values{"seen": {seen}}), 409, "This campaign changed since you read it", "5,000 gems")
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state = 'scheduled';"); n != 1 {
		t.Error("an unread campaign was launched")
	}
	if r := b.post(page, launch, url.Values{"seen": {read()}}); r.loc != page+"/next" {
		t.Errorf("read, then sent: %d %s\n%s", r.code, r.loc, r.body)
	}
}

// TestOldModel: a model stays among the cards when a long series has left many campaigns after it.
func TestOldModel(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	b.draft(gemsOf("Big", "5"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}})
	if r := b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/keep", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("keep: %d", r.code)
	}
	for range listed + 1 {
		if _, err := e.db.Exec(ctx, "INSERT INTO admin_gift_campaigns (title, description, rewards_json, target_json, scheduled_at, state, delivered, created_by, created_at, repeat_every)"+
			" SELECT 'Daily', description, rewards_json, target_json, 5, 'cancelled', 0, created_by, created_at, '' FROM admin_gift_campaigns WHERE id = 1;"); err != nil {
			t.Fatal(err)
		}
	}
	checkPage(t, "new gift", b.get("/gifts/new"), 200, "Your model", "/gifts/new?template=2")
}
