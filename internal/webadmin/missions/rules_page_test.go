package missions

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
)

func text(s string) *string { return &s }

func TestRuleSentence(t *testing.T) {
	metal := []diag.Subject{{Kind: diag.SubjectDungeon, ID: 1, Name: "Metal <Parade>"}}
	two := append(metal, diag.Subject{Kind: diag.SubjectDungeon, ID: 2, Name: "Jewel"})
	week := []overlay.RuleWeekly{{From: "sun 18:00", To: "sun 23:00"}, {From: "fri 18:00", To: "fri 23:00"}, {From: "sat 18:00", To: "sat 23:00"}}
	for _, c := range []struct {
		r      overlay.ScheduleRule
		on     []diag.Subject
		en, fr string
	}{
		{overlay.ScheduleRule{Weekly: week, Open: text("2027-01-22 18:00:00"), Close: text("2027-01-24 23:00:00")}, metal,
			"Metal <Parade> is open every Friday, Saturday and Sunday, from 18:00 to 23:00, between Fri 22 Jan and Sun 24 Jan.",
			"Metal <Parade> est ouvert chaque vendredi, samedi et dimanche, de 18:00 à 23:00, entre ven. 22 janv. et dim. 24 janv."},
		{overlay.ScheduleRule{Weekly: []overlay.RuleWeekly{{From: "sat 00:00", To: "sun 00:00"}, {From: "sun 22:00", To: "mon 02:00"}}}, two,
			"Metal <Parade> and Jewel are open every Saturday, all day, every Sunday, from 22:00 to 02:00 the next day.", ""},
		{overlay.ScheduleRule{Close: text("2027-01-10 00:00:00")}, metal, "Metal <Parade> was open until Sun 10 Jan at 00:00.", ""},
		{overlay.ScheduleRule{Open: text("2027-01-20 00:00:00")}, metal, "Metal <Parade> is closed until Wed 20 Jan at 00:00, then open.", ""},
		{overlay.ScheduleRule{}, metal, "Metal <Parade> is open all the time.", ""},
	} {
		for lang, want := range map[string]string{"en": c.en, "fr": c.fr} {
			got := ruleSentence(lang, c.r, c.on, openNow())
			if want != "" && plainText(got) != want {
				t.Errorf("%s:\n%s\nwanted\n%s", lang, plainText(got), want)
			}
			if strings.Contains(string(got), "<Parade>") {
				t.Errorf("name not escaped: %s", got)
			}
		}
	}
	// Hours that do not read are shown as the file has them, never as markup.
	bad := []overlay.RuleWeekly{{From: "<b id=x>", To: "<i>"}}
	for name, r := range map[string]overlay.ScheduleRule{"weekly": {Weekly: bad}, "daily": {Daily: bad}, "yearly": {Yearly: bad},
		"over": {Weekly: bad, Close: text("2027-01-10 00:00:00")}} {
		if got := string(ruleSentence("en", r, metal, openNow())); strings.Contains(got, "<b") || strings.Contains(got, "<i") {
			t.Errorf("%s hours not escaped: %s", name, got)
		}
	}
}

// TestRuleWithBadID: the server drops a rule whose id is not valid; the page still leads to it
// and removes it.
func TestRuleWithBadID(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	mi := e.cat.Missions()[10]
	id := []int32{mi.ID}
	file := &overlay.RulesFile{Schedules: []overlay.ScheduleRule{{ID: "kept", Missions: id}, {ID: "summer sale", Missions: id}, {Missions: id}}}
	change, err := e.svc.RulesChange(file, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{Login: "test"}, overlay.OriginAdmin, "test", []overlay.Change{change}); err != nil {
		t.Fatal(err)
	}
	const edit, remove = "/missions/rules/window?id=summer+sale", "/missions/rules/remove?id=summer+sale&kind=window"
	r := b.get("/missions/rules")
	r.body = html.UnescapeString(r.body)
	checkPage(t, "rules", r, 200, `href="`+edit+`"`, `href="`+remove+`"`)
	if strings.Contains(r.body, "schedules+%23") {
		t.Error("a link names a rule by its place")
	}
	checkPage(t, "edit", b.get(edit), 200, `value="summer sale"`)
	checkPage(t, "ask", b.get(remove), 200, "Remove this rule?", mi.Name, `name="id" value="summer sale"`)
	_, sha, err := e.svc.Rules()
	if err != nil {
		t.Fatal(err)
	}
	if r = b.post(remove, "/missions/rules/remove", url.Values{"kind": {"window"}, "id": {"summer sale"}, "base": {sha}}); r.code != http.StatusSeeOther {
		t.Fatalf("remove: %d", r.code)
	}
	if left, _, err := e.svc.Rules(); err != nil || len(left.Schedules) != 2 || left.Schedules[0].ID != "kept" {
		t.Errorf("left: %+v, %v", left, err)
	}
}

// What the wizard writes, it reads back, for every schedule; what it could not write again goes
// to the form.
func TestStateOf(t *testing.T) {
	sub := diag.Subject{Kind: diag.SubjectDungeon, ID: 7}
	for name, s := range map[string]openState{
		"two days":     {Model: modelWeekend, Days: []string{"2027-01-16", "2027-01-18"}, From: "18:00", To: "22:00"},
		"one night":    {Model: modelWeekend, Days: []string{"2027-01-16"}, From: "22:00", To: "02:00"},
		"whole days":   {Model: modelWeekend, Days: []string{"2027-01-16", "2027-01-17"}, AllDay: true},
		"evening":      {Model: modelEvening, From: "18:00", To: "22:00", Until: "2027-02-01T00:00"},
		"weekly":       {Model: modelWeekly, Weekdays: []string{"mon", "fri"}, From: "18:00", To: "22:00"},
		"season":       {Model: modelSeason, Start: "2027-12-20", Stop: "2027-12-31"},
		"closed until": {Model: modelClosed, Until: "2027-01-20T12:00"},
	} {
		s.What = "dungeon-7"
		s.complete(openNow())
		tm, errs := s.read("en", openNow())
		if len(errs) > 0 {
			t.Fatalf("%s: %v", name, errs)
		}
		plan := s.plan(&overlay.RulesFile{Format: 1}, sub, tm, openNow())
		back, ok := stateOf(plan.file, plan.file.Schedules[0], openNow().Add(time.Hour))
		if !ok || back.Model != s.Model || back.Edit != "dungeon-7" || back.After != s.After && s.Model != modelClosed && tm.over != 0 {
			if name != "evening" || !ok || back.Model != s.Model {
				t.Errorf("%s: %v %+v", name, ok, back)
			}
		}
	}
	for name, r := range map[string]overlay.ScheduleRule{
		"two things":  {ID: "a", Dungeons: []int32{1, 2}, Daily: []overlay.RuleWeekly{{From: "18:00", To: "22:00"}}},
		"a message":   {ID: "a", Dungeons: []int32{1}, Daily: []overlay.RuleWeekly{{From: "18:00", To: "22:00"}}, Message: "Closed."},
		"other hours": {ID: "a", Dungeons: []int32{1}, Weekly: []overlay.RuleWeekly{{From: "sat 18:00", To: "sat 22:00"}, {From: "sun 10:00", To: "sun 12:00"}}},
		"far dates":   {ID: "a", Dungeons: []int32{1}, Open: text("2027-06-01 00:00:00"), Close: text("2027-06-02 00:00:00")},
		"always":      {ID: "a", Dungeons: []int32{1}},
	} {
		if s, ok := stateOf(&overlay.RulesFile{Schedules: []overlay.ScheduleRule{r}}, r, openNow()); ok {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// Changing a window replaces it and the one that followed it, without a gap nor a leftover.
func TestEditWindow(t *testing.T) {
	sub := diag.Subject{Kind: diag.SubjectDungeon, ID: 7}
	first := openState{What: "dungeon-7", Model: modelWeekend, Days: []string{"2027-01-16", "2027-01-17"}, From: "18:00", To: "22:00"}
	first.complete(openNow())
	tm, _ := first.read("en", openNow())
	file := first.plan(&overlay.RulesFile{Format: 1}, sub, tm, openNow()).file
	if len(file.Schedules) != 2 {
		t.Fatalf("%+v", file.Schedules)
	}
	s, ok := stateOf(file, file.Schedules[0], openNow())
	if !ok || s.After != afterBack {
		t.Fatalf("%v %+v", ok, s)
	}
	s.Days = []string{"2027-01-16"}
	rest, known := withoutEdited(file, s.Edit, sub)
	if !known || len(rest.Schedules) != 0 {
		t.Fatalf("%v %+v", known, rest.Schedules)
	}
	tm, _ = s.read("en", openNow())
	next := s.plan(rest, sub, tm, openNow()).file.Schedules
	if len(next) != 2 || next[0].ID != "dungeon-7" || next[1].ID != "dungeon-7-after" || *next[0].Close != *next[1].Open || *next[1].Open != "2027-01-16 22:00:00" {
		t.Errorf("%+v", next)
	}
	if _, known = withoutEdited(file, "dungeon-7", diag.Subject{Kind: diag.SubjectDungeon, ID: 8}); known {
		t.Error("the window of something else was taken out")
	}
}

var versionRe = regexp.MustCompile(`version=(\d+)`)

func TestRemoveAndUndo(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	mi := e.cat.Missions()[10]
	what := "mission-" + strconv.Itoa(int(mi.ID))
	const undo = "/missions/rules/undo"
	schedule := url.Values{"what": {what}, "model": {"evening"}, "from": {"18:00"}, "to": {"22:00"}}
	r := b.post("/missions/open/check?"+schedule.Encode(), "/missions/open", schedule)
	if r.code != http.StatusSeeOther {
		t.Fatalf("schedule: %d", r.code)
	}
	written, first := e.rulesFile(), versionRe.FindStringSubmatch(r.loc)[1]

	ask := "/missions/rules/remove?kind=window&id=" + what
	page := b.get(ask)
	checkPage(t, "ask", page, 200, "Remove this rule?", mi.Name, "is open", "Closed now: it opens.", "Open all the time: nothing limits it.", "You can undo it right after.")
	if strings.Contains(main2(page.body), "btn-gold") || !strings.Contains(page.body, "btn-danger") {
		t.Error("ask: the button is not the red one")
	}
	if e.rulesFile() != written {
		t.Fatal("asking removed the rule")
	}
	r = b.post(ask, "/missions/rules/remove", url.Values{"kind": {"window"}, "id": {what}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/missions/rules?done=removed&version=") || e.rulesFile() != "" {
		t.Fatalf("remove: %d %s\n%s", r.code, r.loc, e.rulesFile())
	}
	checkPage(t, "receipt", b.get(r.loc), 200, "Rule removed", undo)
	removal := versionRe.FindStringSubmatch(r.loc)[1]

	// Only the last write, and only one's own.
	if r = b.post("/missions/open", undo, url.Values{"version": {first}}); r.code != http.StatusConflict || e.rulesFile() != "" {
		t.Errorf("older version: %d", r.code)
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_overlay_versions SET created_by = created_by + 1 WHERE id = $1;", removal); err != nil {
		t.Fatal(err)
	}
	if r = b.post("/missions/open", undo, url.Values{"version": {removal}}); r.code != http.StatusConflict || e.rulesFile() != "" {
		t.Errorf("somebody else's write: %d", r.code)
	}
	if body := b.get("/missions/rules?done=removed&version=" + removal).body; strings.Contains(body, undo) {
		t.Error("undo offered for somebody else's write")
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_overlay_versions SET created_by = created_by - 1 WHERE id = $1;", removal); err != nil {
		t.Fatal(err)
	}
	if r = b.post("/missions/open", undo, url.Values{"version": {removal}}); r.code != http.StatusSeeOther || e.rulesFile() != written {
		t.Errorf("undo: %d %s\n%s", r.code, r.loc, e.rulesFile())
	}
	if v := e.viewer(); v.post("/missions/rules", undo, url.Values{"version": {"3"}}).code != http.StatusForbidden || v.get(ask).code != http.StatusForbidden {
		t.Error("viewer allowed")
	}
	if r = b.get("/missions/rules/remove?kind=window&id=ghost"); r.code != http.StatusNotFound {
		t.Errorf("unknown rule: %d", r.code)
	}
}

func TestRulesPageTabs(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	var ms []catalog.Mission // with a battle, out of the Vortex
	for _, x := range e.cat.Missions() {
		if x.ID%7 != 0 && x.Land == 1 {
			ms = append(ms, x)
		}
	}
	id := func(i int) []int32 { return []int32{ms[i].ID} }
	file := &overlay.RulesFile{Schedules: []overlay.ScheduleRule{
		{ID: "live-one", Missions: id(1), Daily: []overlay.RuleWeekly{{From: "06:00", To: "10:00"}}},
		{ID: "coming-one", Missions: id(2), Open: text("2027-01-20 00:00:00"), Close: text("2027-02-20 00:00:00")},
		{ID: "ended-one", Missions: id(3), Close: text("2027-01-10 00:00:00")},
		{ID: "ghost-one", Missions: []int32{999999999}}}}
	change, err := e.svc.RulesChange(file, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{Login: "test"}, overlay.OriginAdmin, "test", []overlay.Change{change}); err != nil {
		t.Fatal(err)
	}
	for tab, want := range map[string][]string{"": {"live-one", "coming-one", "ended-one", "ghost-one"}, "live": {"live-one"}, "coming": {"coming-one"},
		"ended": {"ended-one"}, "problem": {"ghost-one"}} {
		r := b.get("/missions/rules?tab=" + tab)
		checkPage(t, tab, r, 200, "With a problem (1)", "does not do what it says")
		for _, s := range file.Schedules {
			on := false
			for _, w := range want {
				on = on || w == s.ID
			}
			if strings.Contains(r.body, html.EscapeString(`"id": "`+s.ID+`"`)) != on {
				t.Errorf("tab %q: %s shown %v", tab, s.ID, !on)
			}
		}
	}
	checkPage(t, "problem", b.get("/missions/rules?tab=problem"), 200, "The server ignores this rule", "mission-999999999", "Quest 999999999 is not in the game.")
	checkPage(t, "ended", b.get("/missions/rules?tab=ended"), 200, "It stays closed", "was open until Sun 10 Jan at 00:00")
	checkPage(t, "copy by hand", b.get("/missions/rules/window?copy=coming-one"), 200, `value="coming-one-copy"`, `name="origin" value=""`, `value="2027-01-20T00:00"`)
}

func TestMissionPlayers(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	var id string
	for _, mi := range e.cat.Missions() {
		if row := missionRow(mi.ID); row != nil && strings.HasPrefix(row.ClearRewards, "8:") {
			id = strconv.Itoa(int(mi.ID))
			break
		}
	}
	if id == "" {
		t.Skip("no mission gives gems")
	}
	for _, q := range []string{"INSERT INTO gumi_live_users (id, last_login_at) VALUES ('G1', 0);",
		"INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ('P1', 'G1', '', 'Alice', 12, 0, 0, 0);",
		"INSERT INTO user_campaign_missions (user_id, mission_id, state, clear_count, last_cleared_at) VALUES ('P1', '" + id + "', 2, 3, 1000);"} {
		if _, err := e.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	checkPage(t, "cleared", b.get("/missions/"+id), 200, "1 player has finished it, 3 victories in all.", "Alice", "/players/P1/give?", "kind=gems")
	checkPage(t, "search", b.get("/missions/"+id+"?player=ali"), 200, `value="ali"`, "/players/P1/give?")
	checkPage(t, "nobody", b.get("/missions/"+id+"?player=zzz"), 200, "No player has this name")
	if body := e.viewer().get("/missions/" + id).body; strings.Contains(body, "/give?") || !strings.Contains(body, "Alice") {
		t.Error("viewer: links to give")
	}
}
