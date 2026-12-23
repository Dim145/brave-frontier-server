package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func renderBody(t *testing.T, e *Engine, name, lang string) string {
	t.Helper()
	w := httptest.NewRecorder()
	if err := e.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, name, &Page{Lang: lang}); err != nil {
		t.Fatalf("%s (%s): %v", name, lang, err)
	}
	return w.Body.String()
}

// TestPagesBuiltOnDemand checks that a page is built on first use and per language, that only
// the last used are kept, and that one that left is built again.
func TestPagesBuiltOnDemand(t *testing.T) {
	kept := pageKept
	pageKept = 2
	t.Cleanup(func() { pageKept = kept })
	e := newEngine(t)
	pages := fstest.MapFS{
		"_part.html": {Data: []byte(`{{define "part"}}shared{{end}}`)},
		"a.html":     {Data: []byte(`a {{template "part"}} {{lang}}`)},
		"b.html":     {Data: []byte(`b {{lang}}`)},
	}
	if err := e.AddPages("t", pages, ""); err != nil {
		t.Fatal(err)
	}
	if n := len(e.cur.pages); n != 0 {
		t.Fatalf("%d pages kept after the startup check", n)
	}
	for name, want := range map[string]bool{"t/a": true, "t/b": true, "t/_part": false, "t/c": false, "u/a": false, "a": false, "t/": false, "t/../t/a": false} {
		if e.HasPage(name) != want {
			t.Errorf("HasPage(%q) = %v", name, !want)
		}
	}
	if got := renderBody(t, e, "t/a", "en"); got != "a shared en" {
		t.Fatalf("en: %q", got)
	}
	if got := renderBody(t, e, "t/a", "fr"); got != "a shared fr" {
		t.Fatalf("fr: %q", got)
	}
	// An unknown language takes the English page, without building another.
	if got := renderBody(t, e, "t/a", "xx"); got != "a shared en" || len(e.cur.pages) != 2 {
		t.Fatalf("unknown language: %q, %d pages", got, len(e.cur.pages))
	}
	// A third page pushes out the least recently used: the French one.
	if got := renderBody(t, e, "t/b", "en"); got != "b en" {
		t.Fatalf("b: %q", got)
	}
	has := func(name, lang string) bool { return e.cur.pages[pageKey{name: name, lang: lang}] != nil }
	if len(e.cur.pages) != 2 || !has("t/a", "en") || !has("t/b", "en") || has("t/a", "fr") {
		t.Fatalf("kept pages: %v", e.cur.pages)
	}
	if got := renderBody(t, e, "t/a", "fr"); got != "a shared fr" || len(e.cur.pages) != 2 {
		t.Fatalf("built again: %q, %d pages", got, len(e.cur.pages))
	}
	if err := e.Render(httptest.NewRecorder(), nil, 200, "t/c", &Page{}); !errors.Is(err, ErrNoPage) {
		t.Fatalf("unknown page: %v", err)
	}
}

// TestAddPagesChecksEveryTemplate checks that a template error of a page or of a fragment is
// returned when the module is registered, although no page is built yet, and that the module
// is then left out.
func TestAddPagesChecksEveryTemplate(t *testing.T) {
	e := newEngine(t)
	for name, files := range map[string]fstest.MapFS{
		"page":     {"ok.html": {Data: []byte(`ok`)}, "bad.html": {Data: []byte(`{{nope}}`)}},
		"fragment": {"ok.html": {Data: []byte(`ok`)}, "_bad.html": {Data: []byte(`{{define "f"}}{{end`)}},
	} {
		err := e.AddPages(name, files, "")
		if err == nil || !strings.Contains(err.Error(), name+"/") {
			t.Errorf("%s: %v", name, err)
		}
		if e.HasPage(name + "/ok") {
			t.Errorf("%s: registered despite the error", name)
		}
	}
}

// TestLaterModuleTakesOverPage checks that, of two modules registered under one namespace, the
// later one serves a page they both have, each with its own fragments.
func TestLaterModuleTakesOverPage(t *testing.T) {
	e := newEngine(t)
	first := fstest.MapFS{
		"_part.html": {Data: []byte(`{{define "part"}}one{{end}}`)},
		"a.html":     {Data: []byte(`a {{template "part"}}`)},
		"b.html":     {Data: []byte(`b {{template "part"}}`)},
	}
	if err := e.AddPages("t", first, ""); err != nil {
		t.Fatal(err)
	}
	if got := renderBody(t, e, "t/a", "en"); got != "a one" {
		t.Fatalf("first: %q", got)
	}
	second := fstest.MapFS{
		"_part.html": {Data: []byte(`{{define "part"}}two{{end}}`)},
		"a.html":     {Data: []byte(`A {{template "part"}}`)},
	}
	if err := e.AddPages("t", second, ""); err != nil {
		t.Fatal(err)
	}
	if got := renderBody(t, e, "t/a", "en"); got != "A two" {
		t.Fatalf("second: %q", got)
	}
	if got := renderBody(t, e, "t/b", "en"); got != "b one" {
		t.Fatalf("page of the first only: %q", got)
	}
}
