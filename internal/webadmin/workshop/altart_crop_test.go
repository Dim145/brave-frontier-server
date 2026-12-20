package workshop

import (
	"net/http"
	"strings"
	"testing"
)

// TestAltCropPage (lots AA4 and AA5) checks the crop editor of an alternate artwork: before its
// file, the text field of its square in the form; with it, the editor in the files step (its
// numeric fields replacing the text field, its previews, the generated files linking to it);
// saving the fields, a rejection sent back to its field, "Restore the rule's proposal"; the
// previews of a square being tried.
func TestAltCropPage(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=altart&template=10011")
	checkPage(t, "new alternate artwork", page, `name="alt_square"`)
	if strings.Contains(page.body, `id="alt-crop"`) {
		t.Fatal("alternate crop editor on the new form")
	}
	form := pageForm(page.body)
	form.Set("workshop_kind", "altart")
	if r := b.post("/workshop/new?kind=altart", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	page = b.get("/workshop/1")
	checkPage(t, "draft without its artwork", page, `name="alt_square"`, "Taken from the alternate artwork by its square, proposed on the face")
	if strings.Contains(page.body, `id="alt-crop"`) {
		t.Fatal("alternate crop editor without the alternate artwork")
	}

	f := browserForm(page.body)
	f.Set("revision", revisionRe.FindStringSubmatch(page.body)[1])
	if r := b.multipartParts("/workshop/1", "/workshop/1", f, sentPart{"file_alt-full", "face.png", facePNG(t)}); r.code != http.StatusSeeOther {
		t.Fatalf("alternate artwork upload: %d\n%s", r.code, r.body)
	}
	page = b.get("/workshop/1")
	checkPage(t, "draft with its artwork", page, `id="alt-crop"`, `data-crop data-w="400" data-h="600"`, `src="/workshop/1/file/alt-full"`,
		`id="f-alt_square" name="alt_square_x" value="`, `name="alt_square_side" value="`, `data-crop-img="alt-portrait"`,
		`data-crop-img="alt-thumbnail"`, `src="/workshop/1/preview/alt-portrait?square=`, `src="/workshop/1/preview/alt-thumbnail?square=`,
		"On the alternate artwork, the rule found a face", `id="alt-crop-help" data-crop-help hidden`, `name="alt_crop" value="rule"`,
		`<a href="#alt-crop">alternate crop</a>`)
	if strings.Contains(page.body, `name="alt_square"`) || strings.Contains(page.body, `id="crop"`) {
		t.Fatal("the text field of the square, or an ordinary crop, next to the editor")
	}
	for _, p := range []string{"/workshop/1/preview/alt-portrait?square=10,10,80", "/workshop/1/preview/alt-thumbnail?square=10,10,80",
		"/workshop/1/preview/alt-portrait"} {
		if r := b.get(p); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/png" || !strings.HasPrefix(r.body, "\x89PNG") {
			t.Fatalf("%s: %d %s", p, r.code, r.h.Get("Content-Type"))
		}
	}
	if r := b.get("/workshop/1/preview/alt-portrait?square=x"); r.code != http.StatusNotFound {
		t.Fatalf("unreadable square: %d", r.code)
	}
	if r := b.get("/workshop/1/preview/portrait"); r.code != http.StatusNotFound {
		t.Fatalf("ordinary preview of a game unit's alternate artwork: %d", r.code)
	}

	save := func(set map[string]string) resp {
		t.Helper()
		page := b.get("/workshop/1")
		f := browserForm(page.body)
		f.Set("revision", revisionRe.FindStringSubmatch(page.body)[1])
		for k, v := range map[string]string{"alt_square_x": "150", "alt_square_y": "60", "alt_square_side": "100"} {
			f.Set(k, v)
		}
		for k, v := range set {
			f.Set(k, v)
		}
		return b.post("/workshop/1", "/workshop/1", f)
	}
	if r := save(nil); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	if stored := e.storedForm(); !strings.Contains(stored, `"alt_square":"150,60,100"`) {
		t.Fatalf("saved square: %s", stored)
	}
	checkPage(t, "saved draft", b.get("/workshop/1"), `name="alt_square_x" value="150"`, `src="/workshop/1/preview/alt-portrait?square=150%2C60%2C100"`)
	r := save(map[string]string{"alt_square_side": "0"})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `href="#f-alt_square"`) || !strings.Contains(r.body, `id="f-alt_square-err"`) ||
		!strings.Contains(r.body, `name="alt_square_side" value="0"`) {
		t.Fatalf("rejection: %d\n%s", r.code, r.body)
	}
	if r := save(map[string]string{"alt_crop": "rule"}); r.code != http.StatusSeeOther {
		t.Fatalf("rule: %d", r.code)
	}
	if stored := e.storedForm(); strings.Contains(stored, `"alt_square":"150,60,100"`) || !strings.Contains(stored, `"alt_square":"`) {
		t.Fatalf("proposal not taken: %s", stored)
	}
}
