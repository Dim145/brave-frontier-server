package missions

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// openNow is testNow in the zone of the test, Friday 15 January 2027, 08:00.
func openNow() time.Time { return testNow.UTC() }

// TestOpenReadback checks the sentence of each schedule model, in English and in French.
func TestOpenReadback(t *testing.T) {
	sub := diag.Subject{Kind: diag.SubjectDungeon, ID: 1, Name: "Metal <Parade>"}
	for _, c := range []struct {
		name           string
		s              openState
		en, enEnd      string
		fr, frEnd      string
		weekly, daily  int
		open, close    string
		yearlyFrom, to string
	}{
		{name: "weekend", s: openState{},
			en: "Metal <Parade> will be open Fri 15, Sat 16 and Sun 17 Jan, from 18:00 to 22:00 (UTC), and closed the rest of the time.", enEnd: "After Sun 17 Jan at 22:00, it goes back to how it is today.",
			fr: "Metal <Parade> sera ouvert ven. 15, sam. 16 et dim. 17 janv., de 18:00 à 22:00 (UTC), et fermé le reste du temps.", frEnd: "Après dim. 17 janv. à 22:00, il redevient comme aujourd'hui.",
			weekly: 3, open: "2027-01-15 18:00:00", close: "2027-01-17 22:00:00"},
		{name: "one night over midnight", s: openState{Model: modelWeekend, Days: []string{"2027-01-16"}, From: "22:00", To: "02:00", After: afterStay},
			en: "Metal <Parade> will be open Sat 16 Jan, from 22:00 to 02:00 the next day (UTC), and closed the rest of the time.", enEnd: "After Sun 17 Jan at 02:00, it stays closed until you open it again.",
			fr: "Metal <Parade> sera ouvert sam. 16 janv., de 22:00 à 02:00 le lendemain (UTC), et fermé le reste du temps.", frEnd: "Après dim. 17 janv. à 02:00, il reste fermé jusqu'à ce que vous le rouvriez.",
			open: "2027-01-16 22:00:00", close: "2027-01-17 02:00:00"},
		{name: "whole days", s: openState{Model: modelWeekend, Days: []string{"2027-01-16", "2027-01-17"}, AllDay: true},
			en: "Metal <Parade> will be open Sat 16 and Sun 17 Jan, all day (UTC), and closed the rest of the time.", enEnd: "After Mon 18 Jan at 00:00, it goes back to how it is today.",
			fr: "Metal <Parade> sera ouvert sam. 16 et dim. 17 janv., toute la journée (UTC), et fermé le reste du temps.", frEnd: "Après lun. 18 janv. à 00:00, il redevient comme aujourd'hui.",
			open: "2027-01-16 00:00:00", close: "2027-01-18 00:00:00"},
		{name: "evening", s: openState{Model: modelEvening, From: "19:00", To: "21:30"},
			en: "Metal <Parade> will be open every day, from 19:00 to 21:30 (UTC), and closed the rest of the time.",
			fr: "Metal <Parade> sera ouvert tous les jours, de 19:00 à 21:30 (UTC), et fermé le reste du temps.", daily: 1},
		{name: "evening with an end", s: openState{Model: modelEvening, Until: "2027-02-01T00:00", Others: "keep"},
			en: "Metal <Parade> will be open every day, from 18:00 to 22:00 (UTC), until Mon 1 Feb at 00:00, on top of the hours it already has.", enEnd: "After Mon 1 Feb at 00:00, it goes back to how it is today.",
			fr: "Metal <Parade> sera ouvert tous les jours, de 18:00 à 22:00 (UTC), jusqu'à lun. 1 févr. à 00:00, en plus des heures qu'il a déjà.", frEnd: "Après lun. 1 févr. à 00:00, il redevient comme aujourd'hui.", daily: 1, close: "2027-02-01 00:00:00"},
		{name: "weekly", s: openState{Model: modelWeekly, Weekdays: []string{"mon", "fri"}},
			en: "Metal <Parade> will be open every Monday and Friday, from 18:00 to 22:00 (UTC), and closed the rest of the time.",
			fr: "Metal <Parade> sera ouvert chaque lundi et vendredi, de 18:00 à 22:00 (UTC), et fermé le reste du temps.", weekly: 2},
		{name: "season", s: openState{Model: modelSeason, Start: "2027-12-20", Stop: "2027-12-31"},
			en: "Metal <Parade> will be open every year, from 20 Dec to 31 Dec included (UTC), and closed the rest of the time.",
			fr: "Metal <Parade> sera ouvert chaque année, du 20 déc. au 31 déc. inclus (UTC), et fermé le reste du temps.", yearlyFrom: "12-20 00:00", to: "01-01 00:00"},
		{name: "always", s: openState{Model: modelAlways},
			en: "Metal <Parade> will be open all the time, without hours.", fr: "Metal <Parade> sera ouvert tout le temps, sans horaire."},
		{name: "closed", s: openState{Model: modelClosed},
			en: "Metal <Parade> will be closed as soon as you schedule it, until you open it again.",
			fr: "Metal <Parade> sera fermé dès que vous programmez, jusqu'à ce que vous le rouvriez.", close: "2027-01-15 08:00:00"},
		{name: "closed until", s: openState{Model: modelClosed, Until: "2027-01-20T12:00"},
			en: "Metal <Parade> will be closed as soon as you schedule it, until Wed 20 Jan at 12:00 (UTC).", enEnd: "After Wed 20 Jan at 12:00, it goes back to how it is today.",
			fr: "Metal <Parade> sera fermé dès que vous programmez, jusqu'à mer. 20 janv. à 12:00 (UTC).", frEnd: "Après mer. 20 janv. à 12:00, il redevient comme aujourd'hui.", open: "2027-01-20 12:00:00"},
	} {
		s := c.s
		s.complete(openNow())
		tm, errs := s.read("en", openNow())
		if len(errs) > 0 {
			t.Errorf("%s: %+v", c.name, errs)
			continue
		}
		for lang, want := range map[string][2]string{"en": {c.en, c.enEnd}, "fr": {c.fr, c.frEnd}} {
			read, end := s.readback(lang, sub, tm, openNow())
			if plainText(read) != want[0] || plainText(end) != want[1] {
				t.Errorf("%s, %s:\n%s\n%s\nwanted\n%s\n%s", c.name, lang, plainText(read), plainText(end), want[0], want[1])
			}
			if strings.Contains(string(read), "<Parade>") {
				t.Errorf("%s: name not escaped", c.name)
			}
		}
		r, ok := s.window(tm, openNow())
		if ok == (s.Model == modelAlways) {
			t.Errorf("%s: window %v", c.name, ok)
		}
		text := func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		}
		if len(r.Weekly) != c.weekly || len(r.Daily) != c.daily || text(r.Open) != c.open || text(r.Close) != c.close {
			t.Errorf("%s: %+v open %q close %q", c.name, r, text(r.Open), text(r.Close))
		}
		if c.yearlyFrom != "" && (len(r.Yearly) != 1 || r.Yearly[0] != overlay.RuleWeekly{From: c.yearlyFrom, To: c.to}) {
			t.Errorf("%s: %+v", c.name, r.Yearly)
		}
	}
}

// TestOpenInputErrors checks the messages of what cannot be read.
func TestOpenInputErrors(t *testing.T) {
	for _, c := range []struct {
		s     openState
		field string
	}{
		{openState{Model: "x"}, "oc-models"},
		{openState{Model: modelWeekend}, "oc-days"},
		{openState{Model: modelWeekend, Days: []string{"2027-01-15"}, From: "01:00", To: "02:00"}, "oc-to"},
		{openState{Model: modelEvening, From: "18:00", To: "18:00"}, "oc-to"},
		{openState{Model: modelEvening, From: "6 pm", To: "18:00"}, "oc-from"},
		{openState{Model: modelEvening, Until: "2027-01-01T00:00"}, "oc-until"},
		{openState{Model: modelWeekly}, "oc-weekdays"},
		{openState{Model: modelSeason, Start: "2027-01-01", Stop: "2027-12-31"}, "oc-stop"},
		{openState{Model: modelSeason, Start: "x", Stop: "2027-12-31"}, "oc-start"},
	} {
		c.s.complete(openNow())
		if _, errs := c.s.read("en", openNow()); len(errs) != 1 || errs[0].Field != c.field || errs[0].Msg == "" {
			t.Errorf("%+v: %+v, wanted %s", c.s, errs, c.field)
		}
	}
}

// TestOpenWizard walks the wizard: the state is carried, nothing is written before the last
// step, and the write is the one of the rule form.
func TestOpenWizard(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	mi := e.cat.Missions()[10]
	id := strconv.Itoa(int(mi.ID))
	what := "mission-" + id
	state := url.Values{"what": {what}, "model": {"weekend"}, "day": {"2027-01-16", "2027-01-17"}, "from": {"18:00"}, "to": {"22:00"}}
	q := "?" + state.Encode()

	checkPage(t, "what", b.get("/missions/open"), 200, "What do you want to open or close?", "Nothing changes before the last step.")
	checkPage(t, "search", b.get("/missions/open?q="+url.QueryEscape(mi.Name)), 200, `value="`+what+`"`, mi.Name, "Search results")
	checkPage(t, "search without result", b.get("/missions/open?q=zzzzzz"), 200, "Nothing has this name")
	checkPage(t, "same hours", b.get("/missions/open?model=evening&from=19:00&to=20:00"), 200, `name="from" value="19:00"`)
	checkPage(t, "when, first visit", b.get("/missions/open/when?what="+what), 200, "What you are asking for", mi.Name, "Fri 15, Sat 16 and Sun 17 Jan")
	checkPage(t, "when", b.get("/missions/open/when"+q), 200, `value="2027-01-16" checked`, "Sat 16 and Sun 17 Jan, from 18:00 to 22:00 (UTC)", "closed the rest of the time")
	checkPage(t, "after", b.get("/missions/open/after"+q), 200, "And after, on Sun 17 Jan at 22:00?", `name="day" value="2027-01-17"`, "Stays closed")
	state.Set("after", "stay")
	q = "?" + state.Encode()
	check := b.get("/missions/open/check" + q)
	checkPage(t, "check", check, 200, "What changes", "The game accepts this rule", "stays closed", `name="after" value="stay"`, "No other hours on it", "As soon as you schedule")
	if n := strings.Count(main2(check.body), "btn-gold"); n != 1 {
		t.Errorf("check: %d filled buttons", n)
	}

	// Input errors: the page of the hours again, with what was typed.
	bad := url.Values{"what": {what}, "model": {"weekend"}, "day": {"2027-01-16"}, "from": {"18:00"}, "to": {"18:00"}}
	for _, step := range []string{"after", "check"} {
		checkPage(t, step+" with an error", b.get("/missions/open/"+step+"?"+bad.Encode()), http.StatusUnprocessableEntity,
			"open and close at the same hour", `value="2027-01-16" checked`, `name="to" value="18:00"`)
	}
	checkPage(t, "error posted", b.post("/missions/open/check"+q, "/missions/open", bad), http.StatusUnprocessableEntity, "open and close at the same hour")
	checkPage(t, "unknown subject", b.get("/missions/open/when?what=mission-999999999"), http.StatusUnprocessableEntity, "Choose what to open or close first.")
	if e.rulesFile() != "" {
		t.Fatalf("written before the last step:\n%s", e.rulesFile())
	}

	r := b.post("/missions/open/check"+q, "/missions/open", state)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/missions/open/done?") {
		t.Fatalf("schedule: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	written := e.rulesFile()
	checkPage(t, "done", b.get(r.loc), 200, "It is scheduled.", "And now?", "stays closed", "/news/announce?body="+url.QueryEscape(mi.Name + " is open Sat 16 and Sun 17 Jan, from 18:00 to 22:00 (UTC).")[:10],
		"&end=2027-01-17T22%3A00", "news=0&push=1", "/missions/vortex/calendar", "/missions/rules/undo")
	checkPage(t, "rules", b.get("/missions/rules"), 200, what, "Open or close something", "Same hours for another", "/missions/open/when?")
	checkPage(t, "mission", b.get("/missions/"+id), 200, "/missions/open/when?what="+what)
	if vs, err := e.svc.Versions(ctx, overlay.PathRules, 5); err != nil || len(vs) == 0 || vs[0].By != "admin" || vs[0].AuditID == 0 {
		t.Errorf("version: %+v %v", vs, err)
	}

	// The same window from the rule form gives the same file.
	if err := os.Remove(filepath.Join(e.root, "server", "rules.json")); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"id": {what}, "missions": {id}, "open": {"2027-01-16T18:00"}, "close": {"2027-01-17T22:00"}, "op": {"save"},
		"day_from": {"sat", "sun"}, "time_from": {"18:00", "18:00"}, "day_to": {"sat", "sun"}, "time_to": {"22:00", "22:00"}}
	if r = b.post("/missions/rules/window", "/missions/rules/window", form); r.code != http.StatusSeeOther {
		t.Fatalf("rule form: %d", r.code)
	}
	if e.rulesFile() != written {
		t.Errorf("the wizard wrote\n%s\nthe form\n%s", written, e.rulesFile())
	}

	// A reader cannot enter.
	v := e.viewer()
	if r = v.get("/missions/open"); r.code != http.StatusForbidden {
		t.Errorf("viewer: %d", r.code)
	}
	if r = v.post("/missions/rules", "/missions/open", state); r.code != http.StatusForbidden {
		t.Errorf("viewer, write: %d", r.code)
	}
	if strings.Contains(v.get("/missions/rules").body, `btn-gold" href="/missions/open"`) {
		t.Error("viewer: button of the wizard")
	}
}

func main2(body string) string {
	_, body, _ = strings.Cut(body, "<main")
	body, _, _ = strings.Cut(body, "</main>")
	return body
}

// TestOpenOtherWindows checks the windows already there: told on the page, replaced or kept, back
// at the end, without touching what else they name; and a stale page.
func TestOpenOtherWindows(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	ms := e.cat.Missions()
	m1, m2 := strconv.Itoa(int(ms[10].ID)), strconv.Itoa(int(ms[40].ID))
	form := "/missions/rules/window"
	if r := b.post(form, form, url.Values{"id": {"noon"}, "missions": {m1 + "," + m2}, "daily_from": {"12:00"}, "daily_to": {"13:00"}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("window: %d\n%s", r.code, main(r.body))
	}
	state := url.Values{"what": {"mission-" + m1}, "model": {"weekend"}, "day": {"2027-01-16"}, "from": {"18:00"}, "to": {"22:00"}}
	q := func() string { return "?" + state.Encode() }
	checkPage(t, "conflict", b.get("/missions/open/when"+q()), 200, "It already has hours", "every day, from 12:00 to 13:00", "Replace them", "Keep both: the hours add up", "Only remove its hours")
	checkPage(t, "why closed", b.get("/missions/open/when"+q()), 200, "Closed: we are outside its hours. It opens on Fri 15 Jan at 12:00.")

	page := b.get("/missions/open/check" + q())
	stale := baseRe.FindStringSubmatch(page.body)[1]
	if r := b.post("/missions/open/check"+q(), "/missions/open", state); r.code != http.StatusSeeOther {
		t.Fatalf("schedule: %d\n%s", r.code, main(r.body))
	}
	parsed := forge.ValidateRules([]byte(e.rulesFile()))
	if parsed.Snapshot == nil || len(parsed.RuleErrors) != 0 || len(parsed.Snapshot.Schedules) != 3 {
		t.Fatalf("%+v\n%s", parsed, e.rulesFile())
	}
	open := func(id string, at time.Time) bool {
		n, _ := strconv.Atoi(id)
		return parsed.Snapshot.QuestRefusal(int32(n), nil, at.Unix()) == nil
	}
	for _, c := range []struct {
		at     string
		m1, m2 bool
	}{{"2027-01-15 12:30", false, true}, {"2027-01-16 19:00", true, false}, {"2027-01-16 12:30", false, true}, {"2027-01-17 12:30", true, true}, {"2027-01-17 19:00", false, false}} {
		at, _ := time.Parse("2006-01-02 15:04", c.at)
		if open(m1, at) != c.m1 || open(m2, at) != c.m2 {
			t.Errorf("%s: %v %v, wanted %v %v", c.at, open(m1, at), open(m2, at), c.m1, c.m2)
		}
	}

	// A page read before the write does not write over it.
	before := e.rulesFile()
	old := url.Values{"base": {stale}}
	for k, v := range state {
		old[k] = v
	}
	checkPage(t, "stale", b.post("/missions/open/check"+q(), "/missions/open", old), http.StatusConflict, "The rules changed while you were here")
	if e.rulesFile() != before {
		t.Error("the stale page wrote")
	}

	state.Set("others", "keep")
	checkPage(t, "keep", b.get("/missions/open/check"+q()), 200, "on top of the hours it already has", "Its other hours stay")
	state = url.Values{"what": {"mission-" + m2}, "model": {"always"}}
	if r := b.post("/missions/open/check"+q(), "/missions/open", state); r.code != http.StatusSeeOther {
		t.Fatalf("always open: %d\n%s", r.code, main(r.body))
	}
	if strings.Contains(e.rulesFile(), m2) {
		t.Errorf("always open:\n%s", e.rulesFile())
	}
	checkPage(t, "already always open", b.get("/missions/open/check"+q()), 200, "these are already its hours")
}

// TestOpenKeyHolders checks the players whose key opens nothing during the window: told with two
// choices, and the choice kept in the state.
func TestOpenKeyHolders(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	d := e.cat.Dungeons()[3]
	e.keys = []packets.DungeonKeyMst{{ID: 7, Name: "Metal Key", DungeonID: packets.I32Str(d.ID)}}
	for _, u := range []string{"P1", "P2"} {
		if _, err := e.db.Exec(ctx, "INSERT INTO user_dungeon_keys (user_id, dungeon_key_id, possession, active_until) VALUES ($1, 7, 1, 0);", u); err != nil {
			t.Fatal(err)
		}
	}
	state := url.Values{"what": {"dungeon-" + strconv.Itoa(int(d.ID))}, "model": {"weekend"}, "day": {"2027-01-16"}, "from": {"18:00"}, "to": {"22:00"}, "after": {"stay"}}
	checkPage(t, "holders", b.get("/missions/open/when?"+state.Encode()), 200, "2 players hold a key: Metal Key", "Close it only until Sat 16 Jan at 22:00", "Go on anyway")
	checkPage(t, "holders, check", b.get("/missions/open/check?"+state.Encode()), 200, "2 players hold a key: Metal Key", "it opens nothing for them")
	state.Set("ack", "1")
	checkPage(t, "kept", b.get("/missions/open/when?"+state.Encode()), 200, "You chose to go on", "2 players hold a key: Metal Key")
	checkPage(t, "kept, carried", b.get("/missions/open/after?"+state.Encode()), 200, `name="ack"`)
	if e.rulesFile() != "" {
		t.Error("written")
	}
}

// TestOpenPlanBack checks what comes back at the end, model by model.
func TestOpenPlanBack(t *testing.T) {
	str := func(s string) *string { return &s }
	sub := diag.Subject{Kind: diag.SubjectDungeon, ID: 7}
	noon := overlay.ScheduleRule{ID: "noon", Dungeons: []int32{7}, Daily: []overlay.RuleWeekly{{From: "12:00", To: "13:00"}}}
	over := overlay.ScheduleRule{ID: "over", Dungeons: []int32{7}, Close: str("2027-01-01 00:00:00")}
	for _, c := range []struct {
		name  string
		s     openState
		rules []overlay.ScheduleRule
		ids   string
	}{
		{"nothing before", openState{Model: modelWeekend, Days: []string{"2027-01-16"}}, nil, "dungeon-7 dungeon-7-after"},
		{"stays closed", openState{Model: modelWeekend, Days: []string{"2027-01-16"}, After: afterStay}, nil, "dungeon-7"},
		{"a window comes back", openState{Model: modelWeekend, Days: []string{"2027-01-16"}}, []overlay.ScheduleRule{noon, over}, "dungeon-7 noon"},
		{"no end", openState{Model: modelEvening}, []overlay.ScheduleRule{noon}, "dungeon-7"},
		{"closed until", openState{Model: modelClosed, Until: "2027-01-20T00:00"}, nil, "dungeon-7"},
		{"closed until, with a window", openState{Model: modelClosed, Until: "2027-01-20T00:00"}, []overlay.ScheduleRule{noon}, "dungeon-7 noon"},
		{"always", openState{Model: modelAlways}, []overlay.ScheduleRule{noon}, ""},
	} {
		c.s.complete(openNow())
		tm, errs := c.s.read("en", openNow())
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		file := &overlay.RulesFile{Format: 1, Schedules: c.rules}
		p := c.s.plan(file, sub, tm, openNow())
		if got := strings.Join(p.ids, " "); got != c.ids || len(p.file.Schedules) != len(p.ids) {
			t.Errorf("%s: %q, wanted %q", c.name, got, c.ids)
		}
		if len(c.rules) > 0 && (len(file.Schedules) != len(c.rules) || len(file.Schedules[0].Dungeons) != 1) {
			t.Errorf("%s: the file read was changed", c.name)
		}
	}
}
