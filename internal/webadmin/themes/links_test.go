package themes

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	core "bfserver/internal/themes"
)

// registerPage is a test condition kind (batch T4): "x" the weeks of 14 December 2026 and of
// 4 January 2027, and fourteen other things (g0 to g13), one week each from 21 December: more
// than gameRowsMax.
func registerPage() {
	week := func(y int, m time.Month, d int) core.Interval {
		a := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return core.Interval{Start: a, End: a.AddDate(0, 0, 7)}
	}
	occ := []core.Occurrence{{Ref: "x", Label: "Test X", Interval: week(2026, 12, 14)}, {Ref: "x", Label: "Test X", Interval: week(2027, 1, 4)}}
	opts := []core.ConditionOption{{Ref: "x", Label: "Test X"}}
	for i := 0; i < 14; i++ {
		ref := "g" + strconv.Itoa(i)
		occ = append(occ, core.Occurrence{Ref: ref, Label: "Gate " + ref, Interval: week(2026, 12, 21+i)})
		opts = append(opts, core.ConditionOption{Ref: ref, Label: "Gate " + ref})
	}
	core.RegisterCondition(core.ConditionKind{
		Kind:  "test_page",
		Label: tr.N("Test page"),
		Active: func(ref string, now time.Time) bool {
			for _, o := range occ {
				if o.Ref == ref && !now.Before(o.Start) && now.Before(o.End) {
					return true
				}
			}
			return false
		},
		Options: func() []core.ConditionOption { return opts },
		Timeline: func(from, to time.Time) []core.Occurrence {
			var out []core.Occurrence
			for _, o := range occ {
				if o.End.After(from) && o.Start.Before(to) {
					out = append(out, o)
				}
			}
			return out
		},
		Href: func(ref string) string { return "/test/" + ref },
	})
}

// TestLinksAndGameTimeline (batches T2 and T4): a "during an event" theme with two links, entered
// through the form; the theme's page says what goes with it and when; the timeline places its
// predicted occurrences and shows the game over the same period, the extra rows left out.
func TestLinksAndGameTimeline(t *testing.T) {
	registerPage()
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/themes/new", b.get("/themes/new"), `name="link"`, "What goes with it", `<optgroup label="Test page">`,
		`<option value="test_page|g3">Gate g3</option>`)

	// An unknown kind: rejected under the links fieldset.
	r := b.post("/themes/new", "/themes/new", url.Values{"name": {"X"}, "rule": {"manual"}, "link": {"unknown|z"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Link: unknown kind (unknown).") ||
		!strings.Contains(r.body, `href="#f-links"`) || !strings.Contains(r.body, "(no longer offered)") {
		t.Fatalf("unknown link: %d\n%s", r.code, r.body)
	}

	r = b.post("/themes/new", "/themes/new", url.Values{"name": {"Snow"}, "rule": {"event"}, "active": {"1"},
		"condition": {"test_page|x"}, "link": {"test_page|x", "", "test_page|g1"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	th, err := e.svc.Get(ctx, 1)
	if err != nil || len(th.Links) != 2 || th.Links[1] != (core.Link{Kind: "test_page", Ref: "g1"}) {
		t.Fatalf("saved links: %+v %v", th, err)
	}
	p := b.get("/themes/1")
	checkPage(t, "/themes/1", p, `id="links"`, "condition of the rule", `href="/test/x"`, `href="/test/g1"`,
		`<option value="test_page|g1" selected>`, `id="f-link-4"`, "from 4 Jan 2027 to 10 Jan 2027")
	if strings.Contains(p.body, `id="f-link-5"`) {
		t.Error("two links: four lists expected")
	}

	// The timeline: the theme's two predicted occurrences, then the game; x and g1 remain,
	// the thirteen other gates are left out.
	p = b.get("/themes")
	checkPage(t, "/themes", p, "The game over the same period", ", predicted", `<a href="/test/x">Test X</a>`, "(condition)", "(link)",
		`<a href="/test/g1">Gate g1</a>`, "Test page: 13 other row(s)")
	if strings.Contains(p.body, "Gate g2<") {
		t.Error("a gate that no theme links is shown")
	}
	if n := strings.Count(p.body, ", predicted"); n != 1 || !strings.Contains(p.body, "upcoming, predicted (2 times on the timeline)") {
		t.Errorf("predicted occurrences in the timeline: %d rows, one expected (2 times)", n)
	}

	// Links are emptied through the form.
	r = b.post("/themes/1", "/themes/1", url.Values{"revision": {revision(t, b.get("/themes/1").body)}, "name": {"Snow"}, "rule": {"manual"}, "link": {""}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("links emptied: %d\n%s", r.code, r.body)
	}
	if th, _ = e.svc.Get(ctx, 1); len(th.Links) != 0 {
		t.Errorf("links after emptying: %+v", th.Links)
	}
}

// TestTimelinePredicted checks the predicted occurrences of a theme on a single row, which shows the
// current or the next one; the dates of another theme each keep their own row.
func TestTimelinePredicted(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	day := func(m time.Month, d, y int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	ev := &core.Theme{ID: 1, Name: "Valen", Enabled: true}
	win := &core.Theme{ID: 2, Name: "Snow", Enabled: true}
	cal := []core.CalendarEntry{
		{Theme: ev, Predicted: true, Interval: core.Interval{Start: day(12, 7, 2026), End: day(12, 14, 2026)}},
		{Theme: win, Interval: core.Interval{Start: day(12, 10, 2026), End: day(12, 12, 2026)}},
		{Theme: ev, Predicted: true, Interval: core.Interval{Start: day(1, 4, 2027), End: day(1, 11, 2027)}},
		{Theme: ev, Predicted: true, Interval: core.Interval{Start: day(2, 1, 2027), End: day(2, 8, 2027)}},
		{Theme: win, Interval: core.Interval{Start: day(12, 10, 2027), End: day(12, 12, 2027)}},
	}
	v := timeline(cal, from, to, now)
	if len(v.Rows) != 3 {
		t.Fatalf("%d rows, 3 expected: %+v", len(v.Rows), v.Rows)
	}
	r := v.Rows[0]
	if r.ID != 1 || r.Count != 3 || len(r.Segs) != 3 || r.Past || r.Ongoing || !r.Start.Equal(day(1, 4, 2027)) || r.Days != 7 {
		t.Fatalf("predicted row: %+v", r)
	}
	if v.Rows[1].ID != 2 || !v.Rows[1].Past || v.Rows[1].Count != 1 {
		t.Fatalf("dated window: %+v", v.Rows[1])
	}
}

// TestGameTimeline checks one row per thing, occurrences joined and bounded, the current one.
func TestGameTimeline(t *testing.T) {
	registerPage()
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	th := &core.Theme{ID: 4, Name: "Winter", Links: []core.Link{{Kind: "test_page", Ref: "x"}}}
	v := gameTimeline([]*core.Theme{th}, from, to, now)
	var x *gameRow
	for i := range v.Rows {
		if v.Rows[i].Ref == "x" {
			x = &v.Rows[i]
		}
	}
	if x == nil || x.Count != 2 || x.Days != 14 || !x.Ongoing || len(x.Segs) != 2 || x.Segs[0].X != 13 || x.Segs[0].W != 7 ||
		len(x.Themes) != 1 || x.Themes[0].How != "link" || x.Href != "/test/x" {
		t.Fatalf("row x: %+v", x)
	}
	if len(v.Hidden) != 1 || v.Hidden[0].N != 14 || len(v.Rows) != 1 {
		t.Fatalf("rows left out: %+v, %d rows", v.Hidden, len(v.Rows))
	}
}
