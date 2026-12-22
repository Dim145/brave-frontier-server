package missions

// Extension X33: the calendar spans (daily, monthly, yearly) of a window, written and read
// back by the rules form.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

func TestRulesEditorCalendar(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	id := strconv.Itoa(int(e.cat.Missions()[10].ID))
	form := "/missions/rules/window"

	checkPage(t, "form", b.get(form+"?mission="+id), 200, "Calendar (server time,", "Every month: a weekday of the month", `name="yearly_from"`)

	// A day of the month that is not a number, then a span the forge rejects.
	checkPage(t, "monthly not a number", b.post(form, form, url.Values{"id": {"cal"}, "missions": {id}, "mday_from": {"x"}, "mday_to": {"7"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, "Days of the month: a whole number.")
	checkPage(t, "empty yearly span", b.post(form, form, url.Values{"id": {"cal"}, "missions": {id},
		"yearly_from": {"12-01 00:00"}, "yearly_to": {"12-01 00:00"}, "op": {"save"}}), http.StatusUnprocessableEntity, "is empty.")
	if e.rulesFile() != "" {
		t.Fatal("rules.json written")
	}

	v := url.Values{"id": {"cal"}, "missions": {id},
		"daily_from": {"12:00", "19:00", ""}, "daily_to": {"13:00", "21:00", ""},
		"mday_from": {"1", ""}, "mday_to": {"7", ""},
		"mnth_nth": {"-1", ""}, "mnth_day": {"sat", "sat"}, "mnth_days": {"2", ""},
		"yearly_from": {"12-01 00:00", ""}, "yearly_to": {"01-07 00:00", ""}, "op": {"save"}}
	if r := b.post(form, form, v); r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, main(r.body))
	}
	parsed := forge.ValidateRules([]byte(e.rulesFile()))
	if parsed.Snapshot == nil || len(parsed.RuleErrors) != 0 || len(parsed.Snapshot.Schedules) != 1 {
		t.Fatalf("the forge does not take the written file: %+v\n%s", parsed, e.rulesFile())
	}
	rule := parsed.Snapshot.Schedules[0]
	if len(rule.Daily) != 2 || rule.Daily[1] != (forge.DailySpan{From: 19 * 60, To: 21 * 60}) ||
		len(rule.Monthly) != 2 || rule.Monthly[0].From != 1 || rule.Monthly[0].To != 7 ||
		rule.Monthly[1] != (forge.MonthlySpan{Nth: -1, Weekday: 5, Days: 2}) ||
		len(rule.Yearly) != 1 || rule.Yearly[0].From != (forge.YearPoint{Month: 12, Day: 1}) {
		t.Fatalf("written rule: %+v\n%s", rule, e.rulesFile())
	}
	checkPage(t, "list", b.get("/missions/rules"), 200, "every day, from 12:00 to 13:00", "every month, days 1 → 7",
		"every month, last Saturday, 2 day(s)", "every year, from 1 Dec to 6 Jan included")

	// The edit form carries every span back, so that a save keeps them.
	checkPage(t, "edit", b.get(form+"?id=cal"), 200, `name="daily_from" type="time" value="19:00"`, `name="mday_to" type="number" min="1" max="31" value="7"`,
		`<option value="-1" selected>`, `name="mnth_days" type="number" min="1" max="14" placeholder="1" value="2"`, `value="01-07 00:00"`)
}

// TestRulesListRotations: a rotation written in expert mode shows in the list, its items
// open now marked; a window saved by the form keeps it in the file.
func TestRulesListRotations(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	ms := e.cat.Missions()
	d1, d2 := strconv.Itoa(int(ms[10].Dungeon)), strconv.Itoa(int(ms[40].Dungeon))
	if d1 == d2 {
		t.Skip("one dungeon")
	}
	rules := `{"format": 1, "rotations": [{"id": "rot", "every": "1d", "anchor": "2000-01-01 00:00",
		"pool": [{"label": "First", "dungeons": [` + d1 + `]}, {"label": "Second", "dungeons": [` + d2 + `]}]}]}`
	if err := os.MkdirAll(filepath.Join(e.root, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "server", "rules.json"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "list", b.get("/missions/rules"), 200, "Rotations (1)", "every 1 day(s) from 2000-01-01 00:00 (server time), 1 at a time", "First", "Second", "pill-ok")
	// The mission closed by an item of the rotation links to the rotations, not to a window form
	// (the item is open every other day).
	links := 0
	for _, at := range []string{"2027-01-15T10:00", "2027-01-16T10:00"} {
		r := b.get("/missions/" + strconv.Itoa(int(ms[10].ID)) + "?at=" + at)
		links += strings.Count(r.body, `href="/missions/rules#title-rotations`)
		if strings.Contains(r.body, "window?id=rot") {
			t.Errorf("mission at %s: link to a window form for a rotation", at)
		}
	}
	// In the rules that affect it both days, and in its state the day it is closed.
	if links != 3 {
		t.Errorf("%d link(s) to the rotations over the two days, want 3", links)
	}
	id := strconv.Itoa(int(ms[10].ID))
	form := "/missions/rules/window"
	page := b.get(form + "?mission=" + id)
	base := regexp.MustCompile(`name="base" value="([0-9a-f]+)"`).FindStringSubmatch(page.body)
	if base == nil {
		t.Fatal("no digest")
	}
	if r := b.post(form, form, url.Values{"id": {"w"}, "missions": {id}, "base": {base[1]}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, main(r.body))
	}
	if f := e.rulesFile(); !strings.Contains(f, `"rotations"`) || !strings.Contains(f, `"Second"`) {
		t.Fatalf("rotation lost:\n%s", f)
	}
}
