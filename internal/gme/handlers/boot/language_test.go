package boot

// Batch B4 of the multilingual work (X14): Initialize keeps the language the client announces
// (h7LYasNK, otherwise Accept-Language), without changing anything in its response.

import (
	"path/filepath"
	"testing"

	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
)

func TestInitializeKeepsPlayerLanguage(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-langue")
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`
	if res, err := call(t, CreateUser, create); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")

	initialize := func(h7, accept string) string {
		t.Helper()
		body := `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
			`","h7LYasNK":"` + h7 + `","hceYTcAK":"FR"}]}`
		res, err := Initialize(handlers.WithRequestLanguage(ctx, accept), handlers.NewSession("test"), body)
		if err != nil || res.IsError() {
			t.Fatalf("Initialize(%q, %q): %v %+v", h7, accept, err, res)
		}
		return res.SuccessJSON
	}
	lang := func() string {
		t.Helper()
		l, err := gme.PlayerLanguage(ctx, d, p.userID)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if got := lang(); got != "en" {
		t.Fatalf("before any Initialize: %q", got)
	}

	// The original client: "en" everywhere.
	en := initialize("en", "en")
	if got := lang(); got != "en" {
		t.Fatalf("original client: %q", got)
	}
	// The patched client in French: h7LYasNK and Accept-Language.
	fr := initialize("fr", "fr")
	if got := lang(); got != "fr" {
		t.Fatalf("client in French: %q", got)
	}
	// The response does not depend on the language.
	if fr != en {
		t.Fatal("the Initialize response changes with the language")
	}
	// Without h7LYasNK: Accept-Language; with neither: the kept language does not move.
	initialize("", "es-ES,es;q=0.9")
	if got := lang(); got != "es" {
		t.Fatalf("Accept-Language only: %q", got)
	}
	initialize("", "")
	if got := lang(); got != "es" {
		t.Fatalf("nothing announced: %q", got)
	}
	initialize("en", "en")
	if got := lang(); got != "en" {
		t.Fatalf("back to English: %q", got)
	}
}
