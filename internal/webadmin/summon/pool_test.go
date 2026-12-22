package summon

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// withArchive fills the unit archive and the rarities a pool may use: without them, the dry run
// refuses every pool.
func withArchive(t *testing.T) {
	t.Helper()
	a := archive.UnitArchiverInstance()
	old := *a
	var list []packets.UnitRecord
	for id, rarity := range map[packets.U32Int]packets.U32Int{10: 5, 20: 7, 30: 4} {
		list = append(list, packets.UnitRecord{ID: id, Rarity: rarity, Element: 1, Stats: []packets.UnitRecordStats{{Hp: 1}}})
	}
	if n := a.AddRecords(list); n != len(list) {
		t.Fatalf("%d record(s) added", n)
	}
	const path = "mst/gacha_effect_mst.json"
	image[path] = `{"Pf97SzVw":[` + effect("1", "4") + `,` + effect("2", "5") + `,` + effect("3", "7") + `]}`
	t.Cleanup(func() {
		delete(image, path)
		*a = old
	})
}

func effect(id, rarity string) string {
	return `{"u0vkt9yH":"` + id + `","7Ffmi96v":"1","TPGXiNmN":"0","7ofj5xa1":"` + rarity + `","ug9xV4Fz":"1","7ZNcmYS2":"","YTx3c1jQ":"","tj0i9JhC":""}`
}

// guided returns the form by intentions of gate 2000 (units 10 5★ and 20 7★).
func guided(op string, more ...string) url.Values {
	f := url.Values{"op": {op}, "units": {"10,20"}, "boost-10": {"1"}, "boost-20": {"1"}, "share-5": {"50"}, "share-7": {"50"}, "draw": {"7"}}
	for i := 0; i+1 < len(more); i += 2 {
		if f.Has(more[i]) {
			f.Set(more[i], more[i+1])
		} else {
			f.Add(more[i], more[i+1])
		}
	}
	return f
}

// TestListTabs: the rails, the gates by state, the cards and the table.
func TestListTabs(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	show := b.get("/gates")
	checkPage(t, "/gates", show, "In the shop window (2)", `aria-current="page"`, "Next week", `id="gate-1000"`, "honor points",
		`/content/gacha/def.png`, "/gates/new?copy=1&amp;template=1000")
	if strings.Contains(show.body, `id="gate-2000"`) {
		t.Error("the tutorial gate is in the shop window")
	}
	checkPage(t, "planned", b.get("/gates?tab=planned"), "Planned (1)", "To fix", "the rates text", "from ")
	checkPage(t, "off", b.get("/gates?tab=off"), "Off the rail (1)", `id="gate-2000"`, "Rare Summon", "during the tutorial only")
	checkPage(t, "table", b.get("/gates?view=table"), `id="table-gates"`, "7★ "+pct(50), "rotation", "tile 3")
	// An image missing on a tile: the rail and the card lead to its field.
	present["gacha/t3.png"] = false
	defer func() { present["gacha/t3.png"] = true }()
	checkPage(t, "missing image", b.get("/gates"), "1 tile has no image.", `href="/gates/tiles#tile-image-1"`, "Image to choose")
	checkPage(t, "problem", b.get("/gates?tab=fix"), `id="gate-1000"`, "the tile image is missing", "of 6")
}

// TestProblems: a gate kept off the rail has no tile, hence no image to fix.
func TestProblems(t *testing.T) {
	failed := func(code, reason string) diag.Check {
		return diag.Check{Code: code, State: diag.CheckFailed, Facts: diag.Facts{Reason: reason}}
	}
	g := diag.GateCheck{Checks: []diag.Check{failed(diag.PointImage, "none"), failed(diag.PointRail, "nowhere")}}
	if got := problems(g); len(got) != 0 {
		t.Errorf("off the rail: %v", got)
	}
	g.Checks[1] = failed(diag.PointRail, "later")
	if got := problems(g); len(got) != 1 || got[0].Code != diag.PointImage {
		t.Errorf("planned: %v", got)
	}
}

// TestGuidedPage: the shares and the featured units read from the weights, the checklist.
func TestGuidedPage(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/gates/2000", b.get("/gates/2000"), `name="units" value="10,20"`, `name="share-7" value="50"`, `name="share-5" value="50"`,
		"The count is right.", "Expert mode: the weights", "/gates/pool.js?v=", "Ready to publish?", "10 summons, 50 gems", "Save the rates")
	if r := b.get("/gates/2000/pool"); r.code != http.StatusSeeOther || r.loc != "/gates/2000" {
		t.Errorf("the address of the form: %d %s", r.code, r.loc)
	}
	// The same seed draws the same units.
	draws := regexp.MustCompile(`(?s)<ol class="gt-draws">.*?</ol>`)
	one, two := draws.FindString(b.get("/gates/2000?draw=5").body), draws.FindString(b.get("/gates/2000?draw=5").body)
	if one == "" || one != two || strings.Count(one, "<li") != 10 {
		t.Errorf("draws:\n%s\n%s", one, two)
	}
}

// TestUnitFromAnotherPage: ?unit= (the workshop's "Put it in a gate") finds the unit and ticks it;
// anything that is not a number is ignored.
func TestUnitFromAnotherPage(t *testing.T) {
	b := newEnv(t).owner()
	checkPage(t, "unit", b.get("/gates/2000?unit=30"), `name="q" value="30"`, `name="found" value="30" checked`)
	if r := b.get("/gates/2000?unit=x"); r.code != http.StatusOK || strings.Contains(r.body, `value="30" checked`) {
		t.Errorf("not a number: %d", r.code)
	}
}

// TestGuidedSteps: the buttons that write nothing.
func TestGuidedSteps(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	step := func(f url.Values) resp { return b.post("/gates/2000", "/gates/2000/pool", f) }
	r := step(guided("find", "q", "C"))
	checkPage(t, "find", r, `name="found" value="30"`)
	checkPage(t, "filter", step(guided("find", "rarity", "4")), `name="found" value="30"`)
	if r := step(guided("find", "rarity", "5")); strings.Contains(r.body, `name="found"`) {
		t.Error("a unit of the pool, or of another rarity, is offered")
	}
	checkPage(t, "add", step(guided("add", "found", "30")), `name="units" value="10,20,30"`, `name="share-4" value="0"`, "leave the pool when you save")
	checkPage(t, "add featured", step(guided("add-featured", "found", "30")), `name="boost-30" value="2" checked`)
	checkPage(t, "feature", step(guided("feature", "pick", "20")), `name="boost-20" value="2" checked`, "the boost changes nothing")
	checkPage(t, "remove", step(guided("remove", "pick", "10")), `name="units" value="20"`, "50% left to place", "Put the difference on the 7★")
	checkPage(t, "fill", step(guided("fill:7", "units", "20", "share-5", "0")), `name="share-7" value="100"`, "The count is right.")
	checkPage(t, "draw", step(guided("draw")), "gt-draws")
	if r := step(guided("add")); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Tick at least one unit.") {
		t.Errorf("nothing ticked: %d", r.code)
	}
	if e.read(overlay.PathGacha) != "" {
		t.Error("a step wrote gacha.json")
	}
}

// TestGuidedRefusals: a wrong form writes nothing and says why.
func TestGuidedRefusals(t *testing.T) {
	withArchive(t)
	e := newEnv(t)
	b := e.owner()
	for want, f := range map[string]url.Values{
		"3% left to place":               guided("save", "share-5", "47"),
		"2.5% too much":                  guided("save", "share-5", "52,5"),
		"The game does not know unit 99": guided("save", "units", "10,20,99"),
		"goes from 0 to 100":             guided("save", "share-5", "many"),
		"The pool is empty":              guided("save", "units", ""),
		"have a share but no unit":       guided("save", "units", "10", "share-5", "50"),
	} {
		if r := b.post("/gates/2000", "/gates/2000/pool", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, want) {
			t.Errorf("%s: %d", want, r.code)
		}
	}
	if e.read(overlay.PathGacha) != "" {
		t.Error("a refusal wrote gacha.json")
	}
	if r := e.viewer().post("/gates/2000", "/gates/2000/pool", guided("save")); r.code != http.StatusForbidden {
		t.Errorf("viewer: %d", r.code)
	}
}

var poolRe = regexp.MustCompile(`(?s)"pool": \[.*?\]`)

// TestGuidedSave: the intentions are written as weights, the same as those typed by hand, through
// the same validated write.
func TestGuidedSave(t *testing.T) {
	withArchive(t)
	save := func(path string, f url.Values) (string, resp) {
		e := newEnv(t)
		b := e.owner()
		r := b.post("/gates/2000", path, f)
		if r.code != http.StatusSeeOther || r.loc != "/gates/2000?done=saved" {
			t.Fatalf("%s: %d %s\n%s", path, r.code, r.loc, r.body)
		}
		return e.read(overlay.PathGacha), b.get("/gates/2000")
	}
	text, page := save("/gates/2000/pool", guided("save", "share-5", "75", "share-7", "25"))
	checkPage(t, "reread", page, `name="share-5" value="75"`, `name="share-7" value="25"`, "The count is right.")
	weights, _ := save("/gates/2000", poolForm("save", []string{"10", "20"}, weightsOf(t, text)))
	if a, b := poolRe.FindString(text), poolRe.FindString(weights); a == "" || a != b {
		t.Errorf("guided:\n%s\nweights:\n%s", a, b)
	}
	// A rarity at 0 leaves the pool.
	text, page = save("/gates/2000/pool", guided("save", "share-5", "100", "share-7", "0"))
	if strings.Contains(poolRe.FindString(text), `"unit_id": 20`) {
		t.Errorf("the unit at 0%% stays:\n%s", text)
	}
	checkPage(t, "one rarity", page, `name="units" value="10"`)
	// The form left as it was opened changes nothing.
	e := newEnv(t)
	b := e.owner()
	if r := b.post("/gates/2000", "/gates/2000/pool", guided("save")); e.read(overlay.PathGacha) != "" {
		t.Errorf("an unchanged pool was written: %d", r.code)
	}
}

func weightsOf(t *testing.T, text string) []string {
	t.Helper()
	var out []string
	for _, m := range regexp.MustCompile(`"weight": (\d+)`).FindAllStringSubmatch(poolRe.FindString(text), -1) {
		out = append(out, m[1])
	}
	if len(out) != 2 {
		t.Fatalf("weights %v in\n%s", out, text)
	}
	return out
}

// TestDuplicate: a copy starts from the gate, with a free id, and is written only when created.
func TestDuplicate(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "copy", b.get("/gates/new?copy=1&template=2000"), "Copy of a gate", `name="name" value="Rare Summon (2)"`, `name="id" value="4010"`,
		`&#34;Unit&#34;:&#34;10&#34;`, `&#34;Unit&#34;:&#34;20&#34;`)
	if r := b.get("/gates/new?copy=1&template=9999"); r.code == http.StatusInternalServerError {
		t.Errorf("unknown gate: %d", r.code)
	}
	if e.read(overlay.PathGacha) != "" {
		t.Error("the copy was written before its creation")
	}
}
