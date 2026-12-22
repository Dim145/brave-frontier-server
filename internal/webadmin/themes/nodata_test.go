package themes

import (
	"image/jpeg"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"bfserver/internal/diag"
	core "bfserver/internal/themes"
)

// TestSmallScreens: the pages ask for reduced screens; the address without ?small=1 keeps the
// whole picture, and a picture that is small already is served as it is.
func TestSmallScreens(t *testing.T) {
	b := newEnv(t).owner()
	for _, p := range []string{"/themes/archive/preview/christmas2016", "/themes/archive/title/christmas2016", "/themes/game/preview", "/themes/game/file/title"} {
		whole, reduced := b.get(p), b.get(p+"?small=1")
		cfg, err := jpeg.DecodeConfig(strings.NewReader(reduced.body))
		if whole.code != http.StatusOK || reduced.code != http.StatusOK || err != nil || cfg.Width != smallWidth || cfg.Height != 568 {
			t.Errorf("%s: %d, reduced %d %v %+v", p, whole.code, reduced.code, err, cfg)
		}
	}
	if out := small.of(pngOf(t, 100, 80, 1)); out != nil {
		t.Error("a small picture is reduced")
	}
	if out := small.of([]byte("not a picture")); out != nil {
		t.Error("an unreadable picture is reduced")
	}
}

// TestNoGameData: on a server without any file of the game, no page fails, none shows a frame
// without its picture, and the home and the choice say what is missing and where to look.
func TestNoGameData(t *testing.T) {
	e := newEnv(t)
	if err := os.RemoveAll(e.assets); err != nil {
		t.Fatal(err)
	}
	b := e.owner()
	v := e.account("eye", "viewer")
	if r := b.post("/themes/new", "/themes/new", themeFormValues("", "Snow")); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d %s", r.code, r.body)
	}
	for _, p := range []string{"/themes", "/themes/dress"} {
		page := b.get(p)
		checkPage(t, p, page, "This server does not have the pictures of the game", `href="/operations/missing-files"`)
		if strings.Contains(page.body, "small=1") {
			t.Errorf("%s: a picture that does not exist is asked for", p)
		}
	}
	for _, p := range []string{"/themes", "/themes/dress", "/themes/new", "/themes/1", "/themes/dress/when?what=theme-1", "/themes/dress/when?what=archive-christmas2016"} {
		if r := b.get(p); r.code >= 500 {
			t.Errorf("%s: %d", p, r.code)
		}
		if r := v.get(p); r.code >= 500 {
			t.Errorf("%s for a reader: %d", p, r.code)
		}
	}
}

// TestForcedThemeMissingFile: a theme shown by hand without an end, one of whose files is not on
// the server, has no end date: its card does not write the first day of 1970.
func TestForcedThemeMissingFile(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	th, _, err := e.svc.FromPreset(ctx, core.Actor{}, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetForce(ctx, core.Actor{}, core.ForceTheme, th.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(e.assets); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/themes", "/themes/1", "/themes/dress"} {
		page := b.get(p)
		checkPage(t, p, page, "Until you stop it")
		if strings.Contains(page.body, "1969") || strings.Contains(page.body, "1970") {
			t.Errorf("%s: an end in 1970", p)
		}
	}
}

// TestPlannedByID: the list and the plan are two reads; a theme deleted or created between them
// neither fails the page nor takes the state of another one.
func TestPlannedByID(t *testing.T) {
	plan := diag.ThemesPlan{Themes: []diag.ThemeCard{{ID: 2, State: diag.ThemeLive}}}
	if x := planned(plan, 2); x.State != diag.ThemeLive {
		t.Errorf("theme 2: %+v", x)
	}
	if x := planned(plan, 1); x.State != diag.ThemeDraft {
		t.Errorf("deleted theme: %+v", x)
	}
}
