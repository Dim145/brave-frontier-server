package workshop

import (
	"net/http"
	"strings"
	"testing"

	"bfserver/internal/unitsprite/spritetest"
)

// TestPosesPages (batch IG7) checks a unit's "From AI pose sheets" mode: on the new form, the three
// sheets, the settings and the ruler; a sheet kept alone; the attack sheet, drawn with AI only once
// the idle one is there; the animation made with both; its preview with tried settings; a rejected
// sheet and a rejected setting on their fields; a reader sees without setting.
func TestPosesPages(t *testing.T) {
	e := newEnvGen(t, nil, fakeGeneration{})
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `<li class="at-way at-sprite" id="from-poses">`, `name="poses_image_idle" accept="image/png"`,
		`name="poses_image_attack"`, `name="poses_image_effects"`, `name="poses_attack" value="strike" checked`, `name="poses_build" value="foot" checked`, `name="poses_size" value="" placeholder="auto"`,
		`name="poses_advance" value="16"`, `name="poses_outline" value="25"`, `min="-60" max="60" id="f-poses_lift"`, "the blows land at <strong>26</strong> sixtieths",
		`aria-labelledby="poses-rule"`, "Make and create the draft")
	if strings.Contains(page.body, "Draw with AI") || strings.Contains(page.body, `data-sprite="poses_"`) {
		t.Fatal("AI links or a preview before the draft exists")
	}
	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Poses")
	form.Set("copy_template", "1")
	form.Set("poses_attack", "shot")
	form.Set("poses_build", "large")
	r := b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, sentPart{"poses_image_idle", "idle.png", spritetest.Idle(4)})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=created-poses-sheet" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	created := b.get(r.loc)
	checkPage(t, "draft", created, "Draft created with its pose sheet", `src="/workshop/1/preview/poses-sheet-idle?v=`, `name="poses_attack" value="shot" checked`, `name="poses_build" value="large" checked`,
		"Draw another with AI", `slot=poses%2Fidle"`, `slot=poses%2Fattack"`, `slot=poses%2Feffects"`)
	if strings.Contains(created.body, "/preview/poses-atk") {
		t.Fatal("a preview with one sheet")
	}

	post := func(set map[string]string, parts ...sentPart) resp {
		t.Helper()
		now := b.get("/workshop/1")
		f := browserForm(now.body)
		f.Set("revision", revisionRe.FindStringSubmatch(now.body)[1])
		for k, v := range set {
			f.Set(k, v)
		}
		return b.multipartParts("/workshop/1", "/workshop/1", f, parts...)
	}
	// A rejected sheet, on its field.
	r = post(nil, sentPart{"poses_image_attack", "attack.png", spritetest.Attack(3)})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-poses_image_attack">Attack sheet: 3 separate poses found, 8 expected`) ||
		!strings.Contains(r.body, `aria-describedby="f-poses_image_attack-help f-poses_image_attack-err" aria-invalid="true"`) {
		t.Fatalf("sheet rejected: %d\n%s", r.code, r.body)
	}
	// Both sheets: the animation is made.
	if r = post(nil, sentPart{"poses_image_attack", "attack.png", spritetest.Attack(8)}); r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=poses" {
		t.Fatalf("attack sheet: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND source = 'generated:poses';"); n != 5 {
		t.Fatalf("files made: %d", n)
	}
	checkPage(t, "made", b.get(r.loc), "Animation made from the pose sheets", `id="from-poses" data-sprite="poses_"`, `data-sprite-img="/workshop/1/preview/poses-atk"`,
		"in use</span>", "made from the pose sheets, ", "Make and save")
	for path, want := range map[string]int{
		"/workshop/1/preview/poses-atk?poses_attack=spell&poses_size=60&poses_effects=40": http.StatusOK,
		"/workshop/1/preview/poses-sheet-attack":                                          http.StatusOK,
		"/workshop/1/preview/poses-model":                                                 http.StatusOK,
		"/workshop/1/preview/poses-idle?poses_size=5000":                                  http.StatusNotFound,
		"/workshop/1/preview/poses-sheet-effects":                                         http.StatusNotFound,
		"/workshop/1/preview/poses-dance":                                                 http.StatusNotFound,
	} {
		if got := b.get(path); got.code != want || (want == http.StatusOK && !strings.HasPrefix(got.body, "\x89PNG")) {
			t.Errorf("%s: %d", path, got.code)
		}
	}
	// A rejected setting; another kind of attack; nothing changed.
	r = post(map[string]string{"poses_reach": "99"})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-poses_reach">Pose sheets, distance of the effects: an integer from -60 to 60`) ||
		!strings.Contains(r.body, `name="poses_reach" value="99"`) {
		t.Fatalf("setting rejected: %d\n%s", r.code, r.body)
	}
	if r = post(map[string]string{"poses_attack": "spell"}); r.loc != "/workshop/1?done=poses" {
		t.Fatalf("kind of attack: %d %s\n%s", r.code, r.loc, r.body)
	}
	if r = post(nil); r.loc != "/workshop/1?done=unchanged" {
		t.Fatalf("nothing changed: %d %s", r.code, r.loc)
	}
	// The pictures step of the journey has the mode too.
	checkPage(t, "pictures step", b.get("/workshop/1/step/images"), `id="from-poses"`, `name="poses_attack" value="spell" checked`)

	// The reader: the sheets and the previews, without fields.
	got := e.viewer().get("/workshop/1")
	if got.code != http.StatusOK || strings.Contains(got.body, `name="poses_`) || strings.Contains(got.body, "Draw another with AI") ||
		strings.Contains(got.body, `data-sprite="poses_"`) || !strings.Contains(got.body, `src="/workshop/1/preview/poses-move"`) {
		t.Fatalf("viewer: %d", got.code)
	}
}
