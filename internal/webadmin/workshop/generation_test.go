package workshop

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
)

// fakeGeneration is the image generation as the draft page sees it.
type fakeGeneration struct{ jobs int }

func (f fakeGeneration) DraftJobs(context.Context, int64) (int, error) { return f.jobs, nil }
func (fakeGeneration) GenerateURL(id int64, slot string) string {
	return "/imagegen/generate?draft=" + strconv.FormatInt(id, 10) + "&slot=" + url.QueryEscape(slot)
}
func (fakeGeneration) JobsURL(id int64) string { return "/imagegen?draft=" + strconv.FormatInt(id, 10) }

// TestGenerationLinks (batches IG3 and IG6): with the image generation on, the files step of a
// unit draft links its artwork (and its alternate artwork once on) to the generation form and
// lists the draft's jobs; an editor gets the links, a reader only the jobs; without the hook,
// nothing; an alternate artwork of a game unit links its "_2" artwork; a file put by "Use as
// artwork" says where it comes from.
func TestGenerationLinks(t *testing.T) {
	gen := fakeGeneration{jobs: 3}
	e := newEnvGen(t, nil, gen)
	withUnitTables(t, e)
	b := e.owner()
	form := pageForm(b.get("/workshop/new?kind=unit&template=10011").body)
	form.Set("workshop_kind", "unit")
	if r := b.post("/workshop/new?kind=unit", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	art := `href="/imagegen/generate?draft=1&amp;slot=unit%2Fimg%2Funit_ills_full_910011.png"`
	alt := `href="/imagegen/generate?draft=1&amp;slot=unit%2Fimg%2Funit_ills_full_910011_2.png"`
	page := b.get("/workshop/1")
	checkPage(t, "unit draft", page, art, `href="/imagegen?draft=1"`, "AI generations for this draft (3)", "Generate with AI")
	if strings.Contains(page.body, alt) {
		t.Error("alternate artwork offered while it is off")
	}
	// The artwork, the idle sheet and the effects sheet (the attack sheet waits for the idle one).
	if strings.Count(page.body, "/imagegen/generate?") != 3 {
		t.Errorf("%d generation links, want 3", strings.Count(page.body, "/imagegen/generate?"))
	}
	// The alternate artwork on: its slot gets the link too.
	form = pageForm(page.body)
	form.Set("revision", strconv.FormatInt(e.count("SELECT revision AS n FROM admin_workshop_drafts WHERE id = 1;"), 10))
	form.Set("alt_art", "1")
	if r := b.post("/workshop/1", "/workshop/1", form); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	checkPage(t, "alternate artwork on", b.get("/workshop/1"), art, alt)
	// A reader: the jobs, no generation.
	v := e.viewer()
	if r := v.get("/workshop/1"); !strings.Contains(r.body, "AI generations for this draft (3)") || strings.Contains(r.body, "/imagegen/generate?") {
		t.Error("viewer: the jobs link is missing or a generation link is shown")
	}
	// An editor gets the links.
	if _, pw, err := e.auth.CreateAccount(ctx, mustAccount(t, e), adminauth.NewAccount{Login: "editor", Role: adminauth.RoleEditor}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	} else if r := e.login("editor", pw, "editor passphrase two").get("/workshop/1"); !strings.Contains(r.body, art) {
		t.Error("editor: no generation link")
	}
	// A file from a candidate says so.
	sha := strings.Repeat("ab", 32)
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_files SET source = $1 WHERE path = 'unit/img/unit_ills_full_910011.png';", "imagegen:"+sha); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE path = 'unit/img/unit_ills_full_910011.png';"); n == 0 {
		// No file yet: copy the template's, then mark it.
		if r := b.post("/workshop/1", "/workshop/1/copy-template", url.Values{}); r.code != http.StatusSeeOther {
			t.Fatalf("template copy: %d", r.code)
		}
		if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_files SET source = $1 WHERE path = 'unit/img/unit_ills_full_910011.png';", "imagegen:"+sha); err != nil {
			t.Fatal(err)
		}
	}
	checkPage(t, "AI file", b.get("/workshop/1"), "generated with AI, candidate abababababab…")

	// Kind altart: the "_2" artwork of the game unit.
	e2 := newEnvGen(t, nil, gen)
	withUnitTables(t, e2)
	b2 := e2.owner()
	form = pageForm(b2.get("/workshop/new?kind=altart&template=10011").body)
	form.Set("workshop_kind", "altart")
	if r := b2.post("/workshop/new?kind=altart", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("altart creation: %d\n%s", r.code, r.body)
	}
	checkPage(t, "altart draft", b2.get("/workshop/1"), `href="/imagegen/generate?draft=1&amp;slot=unit%2Fimg%2Funit_ills_full_10011_2.png"`)

	// Without the hook: nothing.
	e3 := newEnv(t)
	withUnitTables(t, e3)
	b3 := e3.owner()
	form = pageForm(b3.get("/workshop/new?kind=unit&template=10011").body)
	form.Set("workshop_kind", "unit")
	if r := b3.post("/workshop/new?kind=unit", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	if r := b3.get("/workshop/1"); strings.Contains(r.body, "/imagegen") || strings.Contains(r.body, "Generate with AI") {
		t.Error("image generation links without the hook")
	}
}

// TestGenerationLinksFrench: the links in French.
func TestGenerationLinksFrench(t *testing.T) {
	for _, msg := range []string{"Generate with AI", "AI generations for this draft (%d)", "generated with AI, candidate %s…",
		"Generated image put into its slot, fitted to the reference size: the files and frames taken from it were redone. It waits for the publication (the game does not serve it yet)."} {
		if got := tr.T("fr", msg); got == msg || got == "" {
			t.Errorf("no French for %q", msg)
		}
	}
}

func mustAccount(t *testing.T, e *env) *adminauth.Account {
	t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		t.Fatal(err)
	}
	return acc
}
