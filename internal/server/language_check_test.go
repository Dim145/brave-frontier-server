package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"bfserver/internal/forge"
)

// Extension X12: GET /bf/gme/languageCheck.php, the object that
// OptionLangScene::onCheckLanguageAvailResult reads (a button is active if its key is the
// integer 1).
func TestLanguageCheckPage(t *testing.T) {
	s, _ := testServer(t, nil)
	// Without Deps.Languages: the route does not exist, 404 like the C++ (all methods).
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if r := do(s, m, "/bf/gme/languageCheck.php", ""); r.status != 404 || !bytes.Equal(r.body, notFoundPage) {
			t.Errorf("without languages, %s: %d %q", m, r.status, r.body)
		}
	}

	s.d.Languages = DefaultLanguages
	s.routeLanguageCheck()
	want := `{"fr":0,"pt":1,"ru":0,"it":0,"de":0,"es":1,"th":1,"id":1,"vi":1}`
	for _, p := range []string{"/bf/gme/languageCheck.php", "/BF/GME/languagecheck.php"} {
		r := do(s, http.MethodGet, p, "")
		if r.status != 200 || string(r.body) != want || r.header.Get("Content-Type") != ctJSON {
			t.Errorf("%s: %d %q %q", p, r.status, r.header.Get("Content-Type"), r.body)
		}
	}
	// Integers, which Json::Value::isInt() recognises.
	var v map[string]any
	if err := json.Unmarshal([]byte(want), &v); err != nil || len(v) != len(LanguageCodes) {
		t.Fatalf("JSON: %v %v", v, err)
	}
	if r := do(s, http.MethodPost, "/bf/gme/languageCheck.php", ""); r.status != 405 {
		t.Errorf("POST: %d", r.status)
	}

	// none: English only, all keys at 0.
	s.d.Languages = []string{}
	if r := do(s, http.MethodGet, "/bf/gme/languageCheck.php", ""); string(r.body) != `{"fr":0,"pt":0,"ru":0,"it":0,"de":0,"es":0,"th":0,"id":0,"vi":0}` {
		t.Errorf("none: %q", r.body)
	}
	// Extension X13: fr listed, but its column is not served (no
	// server/client_texts.json taken): 0. ru, it, de listed: 1 (the patch greys them out).
	s.d.Languages = []string{"fr", "th", "ru"}
	if r := do(s, http.MethodGet, "/bf/gme/languageCheck.php", ""); string(r.body) != `{"fr":0,"pt":0,"ru":1,"it":0,"de":0,"es":0,"th":1,"id":0,"vi":0}` {
		t.Errorf("fr,th,ru without the French column: %q", r.body)
	}
	// The file taken: fr at 1 if it is listed, never otherwise.
	restore := forge.SetClientTextsForTest("fr", forge.ClientTableInfo{})
	defer restore()
	if r := do(s, http.MethodGet, "/bf/gme/languageCheck.php", ""); string(r.body) != `{"fr":1,"pt":0,"ru":1,"it":0,"de":0,"es":0,"th":1,"id":0,"vi":0}` {
		t.Errorf("fr,th,ru with the French column: %q", r.body)
	}
	s.d.Languages = DefaultLanguages
	if r := do(s, http.MethodGet, "/bf/gme/languageCheck.php", ""); string(r.body) != `{"fr":1,"pt":1,"ru":0,"it":0,"de":0,"es":1,"th":1,"id":1,"vi":1}` {
		t.Errorf("default with the French column: %q", r.body)
	}
	s.d.Languages = []string{"th"}
	if r := do(s, http.MethodGet, "/bf/gme/languageCheck.php", ""); string(r.body) != `{"fr":0,"pt":0,"ru":0,"it":0,"de":0,"es":0,"th":1,"id":0,"vi":0}` {
		t.Errorf("fr not listed, column served: %q", r.body)
	}
}

func TestParseLanguages(t *testing.T) {
	got, err := ParseLanguages("")
	if err != nil || len(got) != 6 || got[0] != "es" || got[5] != "fr" {
		t.Fatalf("default: %q %v", got, err)
	}
	got[0] = "xx" // a copy: DefaultLanguages does not move
	if DefaultLanguages[0] != "es" {
		t.Fatal("DefaultLanguages modified")
	}
	if got, err := ParseLanguages("none"); err != nil || got == nil || len(got) != 0 {
		t.Errorf("none: %q %v", got, err)
	}
	for _, v := range []string{"en", "xx", "es,es", " , ", "pt_BR"} {
		if _, err := ParseLanguages(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}
