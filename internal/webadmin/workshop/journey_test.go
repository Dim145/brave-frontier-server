package workshop

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	core "bfserver/internal/workshop"
)

// TestUnitJourney follows the journey of a unit: a name is asked, the draft starts from the
// model, a step only changes its own fields, a refusal stays in the step or leads to the one
// that holds the field, and the last step shows the unit and what the server refuses.
func TestUnitJourney(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	checkPage(t, "choice", b.get("/workshop/unit/new"), "Which unit does yours look like?", `href="/workshop/unit/new?model=none"`)
	checkPage(t, "model", b.get("/workshop/unit/new?model=10011"), `name="model" value="10011"`, "Its name", "Create the draft")
	if r := b.post("/workshop/unit/new?model=10011", "/workshop/unit/new", url.Values{"model": {"10011"}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Give the unit a name") {
		t.Fatalf("without a name: %d", r.code)
	}
	r := b.post("/workshop/unit/new?model=10011", "/workshop/unit/new", url.Values{"model": {"10011"}, "name": {"Sennie"}, "copy_template": {"1"}})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1/step/identity?done=started" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	page := b.get("/workshop/1/step/identity")
	checkPage(t, "identity", page, `value="Sennie"`, `class="wizard"`, "Before publishing", "Expert settings", `name="op" value="next"`)
	if strings.Contains(page.body, `name="hp_max"`) || strings.Contains(page.body, `name="bb"`) {
		t.Fatal("identity asks for the fields of another step")
	}

	// A step changes its own fields only, whatever the form holds.
	stats := pageForm(b.get("/workshop/1/step/stats").body)
	if stats.Get("hp_max") == "" || stats.Get("name") != "" {
		t.Fatalf("stats form: %v", stats)
	}
	stats.Set("revision", revisionOf(t, b, "/workshop/1/step/stats"))
	stats.Set("hp_max", "7777")
	stats.Set("name", "Someone else")
	stats.Set("op", "next")
	if r = b.post("/workshop/1/step/stats", "/workshop/1/step/stats", stats); r.code != http.StatusSeeOther || r.loc != "/workshop/1/step/skills" {
		t.Fatalf("stats: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "stats kept", b.get("/workshop/1/step/stats"), `value="7777"`)
	checkPage(t, "name kept", b.get("/workshop/1/step/identity"), `value="Sennie"`)
	if r = b.post("/workshop/1/step/stats", "/workshop/1/step/stats", stats); r.code != http.StatusConflict {
		t.Fatalf("stale revision: %d", r.code)
	}

	// A refusal keeps what was typed and stays in the step.
	stats = pageForm(b.get("/workshop/1/step/stats").body)
	stats.Set("revision", revisionOf(t, b, "/workshop/1/step/stats"))
	stats.Set("atk_max", "many")
	if r = b.post("/workshop/1/step/stats", "/workshop/1/step/stats", stats); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, `href="#f-atk_max"`) || !strings.Contains(r.body, `value="many"`) || !strings.Contains(r.body, `class="wizard"`) {
		t.Fatalf("refusal: %d", r.code)
	}

	checkPage(t, "images", b.get("/workshop/1/step/images"), `id="files"`, `name="files"`, `id="crop"`)
	checkPage(t, "skills", b.get("/workshop/1/step/skills"), `name="bb"`, `name="leader"`)
	check := b.get("/workshop/1/step/check")
	// The fixture has no client archive to rebuild: the last step says what refuses the unit, and
	// offers no publication.
	checkPage(t, "check", check, "As the game shows it", "Publication rejected", "server/client_units_workshop.json")
	if strings.Contains(check.body, `name="plan"`) {
		t.Error("a refused plan can be published")
	}
	if r = b.post("/workshop/1/step/check", "/workshop/1/step/check", url.Values{}); r.code != http.StatusNotFound {
		t.Errorf("POST on the last step: %d", r.code)
	}
	for _, p := range []string{"/workshop/1/step/nothing", "/workshop/9/step/identity"} {
		if r = b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	// The reader reads, without a form to save.
	v := e.viewer()
	for _, s := range unitSteps {
		if r = v.get("/workshop/1/step/" + s.ID); r.code != http.StatusOK || strings.Contains(r.body, `name="op"`) || strings.Contains(r.body, `type="file"`) {
			t.Errorf("viewer, %s: %d", s.ID, r.code)
		}
	}
}

// revisionOf returns the revision a page's form carries.
func revisionOf(t *testing.T, b *browser, path string) string {
	t.Helper()
	_, rest, ok := strings.Cut(b.get(path).body, `name="revision" value="`)
	if !ok {
		t.Fatalf("%s: no revision", path)
	}
	return rest[:strings.Index(rest, `"`)]
}

// TestUnitFromNothing checks what "from nothing" leaves out.
func TestUnitFromNothing(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	r := b.post("/workshop/unit/new?model=none", "/workshop/unit/new", url.Values{"model": {"none"}, "name": {"Nova"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	id := strings.Split(strings.TrimPrefix(r.loc, "/workshop/"), "/")[0]
	f := pageForm(b.get("/workshop/" + id + "/step/skills").body)
	if f.Get("bb") != "" || f.Get("leader") != "" {
		t.Errorf("skills of the skeleton kept: %v", f)
	}
}

// TestStepFields checks that every section of a unit has its step, and that a step keeps the others' fields.
func TestStepFields(t *testing.T) {
	k, ok := core.New(core.Config{}).Kind("unit")
	if !ok {
		t.Fatal("no unit kind")
	}
	sections := map[string]bool{}
	for _, s := range unitSteps {
		for _, n := range s.Sections {
			sections[n] = true
		}
	}
	for _, f := range k.Info().Fields {
		if f.Section != "" && !sections[f.Section] {
			t.Errorf("section %s: in no step", f.Section)
		}
	}
	sent := core.Form{"hp_max": "1", "name": "b"}
	if got := stepForm(k.Info(), core.Form{"hp_max": "0", "name": "a", "crop": "c"}, sent, "stats"); got["hp_max"] != "1" || got["name"] != "a" || got["crop"] != "c" {
		t.Errorf("stepForm: %v", got)
	}
}
