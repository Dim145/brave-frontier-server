package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPrefixed(t *testing.T) {
	for _, c := range []struct{ prefix, in, want string }{
		{"", "/players", "/players"},
		{"/admin", "/", "/admin/"},
		{"/admin", "/players?x=1#y", "/admin/players?x=1#y"},
		{"/admin", "/static/admin.1a2b3c4d.css", "/admin/static/admin.1a2b3c4d.css"},
		{"/admin", "", ""},
		{"/admin", "#anchor", "#anchor"},
		{"/admin", "?page=2", "?page=2"},
		{"/admin", "https://example.com/x", "https://example.com/x"},
		{"/admin", "//example.com/x", "//example.com/x"},
		{"/admin", "/\\example.com", "/\\example.com"},
		{"/admin", "relative", "relative"},
	} {
		if got := Prefixed(c.prefix, c.in); got != c.want {
			t.Errorf("Prefixed(%q, %q) = %q, want %q", c.prefix, c.in, got, c.want)
		}
	}
	if p, err := CleanPrefix(" /bf/admin/ "); err != nil || p != "/bf/admin" {
		t.Fatalf("CleanPrefix: %q %v", p, err)
	}
	if _, err := New(Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AdminPrefix: "/a/../b"}); err == nil {
		t.Fatal("invalid prefix accepted by the engine")
	}
}

// TestAdminPrefixRender checks that, with a prefix, a marked request (served by the admin
// under it) gets the prefixed url and the sheet with relative addresses; a request from the
// game port (unmarked) receives, byte for byte, what an engine without a prefix renders.
func TestAdminPrefixRender(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	pages := fstest.MapFS{"p.html": {Data: []byte(`{{define "content"}}<a href="{{url "/players"}}">j</a>{{end}}` +
		`{{template "layout/game" .}}`)}}
	render := func(prefix string, marked bool) (string, *Engine) {
		e, err := New(Options{Log: quiet, Version: "t", AdminPrefix: prefix})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.AddPages("test", pages, ""); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/p", nil)
		if marked {
			r = UnderAdminPrefix(r)
		}
		w := httptest.NewRecorder()
		if err := e.Render(w, r, http.StatusOK, "test/p", &Page{Space: SpaceGame, Title: "P"}); err != nil {
			t.Fatal(err)
		}
		return w.Body.String(), e
	}
	plain, e0 := render("", false)
	port, e1 := render("/admin", false)
	under, _ := render("/admin", true)
	if port != plain || !strings.Contains(plain, `href="/players"`) || !strings.Contains(plain, `href="/static/game.`) {
		t.Fatalf("game port, prefix set: the page changes\n%s\n----\n%s", plain, port)
	}
	if !strings.Contains(under, `href="/admin/players"`) || !strings.Contains(under, `href="/admin/static/game.`) {
		t.Fatalf("under the prefix:\n%s", under)
	}
	// The resources: same paths, same content apart from the prefix; under it, the sheet
	// with relative addresses.
	if strings.Join(e0.Assets().Paths(), " ") != strings.Join(e1.Assets().Paths(), " ") {
		t.Fatal("asset paths changed by the prefix")
	}
	css := regexp.MustCompile(`/static/game\.[0-9a-f]+\.css`).FindString(plain)
	get := func(e *Engine, marked bool) string {
		r := httptest.NewRequest(http.MethodGet, css, nil)
		if marked {
			r = UnderAdminPrefix(r)
		}
		w := httptest.NewRecorder()
		e.Assets().ServeHTTP(w, r)
		return w.Header().Get("ETag") + "\n" + w.Body.String()
	}
	if get(e0, false) != get(e1, false) || !strings.Contains(get(e1, false), "url(/static/fonts/") {
		t.Fatal("game port style sheet changed by the prefix")
	}
	rel := get(e1, true)
	if strings.Contains(rel, "url(/static/") || !strings.Contains(rel, "url(fonts/") || !strings.Contains(rel, "url(art/base2.jpg)") ||
		strings.SplitN(rel, "\n", 2)[0] == strings.SplitN(get(e1, false), "\n", 2)[0] {
		t.Fatal("style sheet under the prefix: addresses not relative, or same ETag")
	}
	if get(e0, true) != get(e0, false) {
		t.Fatal("without a prefix, the mark changes nothing")
	}
}
