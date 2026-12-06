package server

import (
	"bytes"
	"net/http"
	"testing"
)

// fakeWeb is web pages that recognize a list of paths.
type fakeWeb struct {
	name   string
	paths  map[string]bool
	served []string
}

func (f *fakeWeb) Match(p string) bool { return f.paths[p] }

func (f *fakeWeb) ServeWeb(w http.ResponseWriter, r *http.Request, path string) {
	f.served = append(f.served, path)
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(f.name + ":" + path))
}

// Web interface disabled (switches at false: Deps nil): the C++ responses, byte for byte.
func TestWebPagesOffIsCpp(t *testing.T) {
	s, _ := testServer(t, nil)
	for _, target := range []string{"//bf/web/info/html/credit.html?friendId=1&os=2", "//bf/web/notice/indexCtrl.php", "/status", "/"} {
		res := do(s, http.MethodGet, target, "")
		if res.status != http.StatusNotFound || !bytes.Equal(res.body, notFoundPage) || res.header.Get("Server") != serverHeader {
			t.Errorf("%s: %d %q", target, res.status, res.body)
		}
	}
	res := do(s, http.MethodGet, "/bf/web/terms.htm", "")
	if res.status != 200 || string(res.body) != webTermsData {
		t.Fatalf("terms.htm of the C++: %d %q", res.status, res.body)
	}
}

func TestWebPagesHook(t *testing.T) {
	s, _ := testServer(t, nil)
	game := &fakeWeb{name: "game", paths: map[string]bool{"//bf/web/info/html/credit.html": true, "/bf/web/terms.htm": true,
		"/bf/web/account": true}}
	pub := &fakeWeb{name: "site", paths: map[string]bool{"/": true, "/bf/web/terms.htm": true, "/status": true}}
	s.d.GamePages, s.d.PublicSite = game, pub

	// The client's "//" forms: our pages, without the drogon emulation.
	res := do(s, http.MethodGet, "//bf/web/info/html/credit.html?friendId=271828182&os=2", "")
	if res.status != 200 || string(res.body) != "game://bf/web/info/html/credit.html" {
		t.Fatalf("credits: %d %q", res.status, res.body)
	}
	if res.header.Get("Server") != "" || res.header.Get("Set-Cookie") != "" {
		t.Fatalf("drogon emulation: %v", res.header)
	}
	// In-game pages come before the public site.
	if res := do(s, http.MethodGet, "/bf/web/terms.htm", ""); string(res.body) != "game:/bf/web/terms.htm" {
		t.Fatalf("terms: %q", res.body)
	}
	if res := do(s, http.MethodGet, "/status", ""); string(res.body) != "site:/status" {
		t.Fatalf("site: %q", res.body)
	}
	// The exact routes of the C++ server (and the Account page) keep priority.
	if res := do(s, http.MethodGet, "/bf/web/account?t=x", ""); bytes.HasPrefix(res.body, []byte("game:")) {
		t.Fatalf("Account page hijacked: %q", res.body)
	}
	if res := do(s, http.MethodGet, "/bf/gme/featureCheck.php", ""); res.status != 200 || bytes.HasPrefix(res.body, []byte("site:")) {
		t.Fatalf("exact route: %d %q", res.status, res.body)
	}
	// A path that no one recognizes: the C++ routing.
	if res := do(s, http.MethodGet, "/inexistant", ""); res.status != 404 || !bytes.Equal(res.body, notFoundPage) {
		t.Fatalf("unknown: %d", res.status)
	}
	if res := do(s, http.MethodGet, "//bf/web/notice/other.php", ""); res.status != 404 {
		t.Fatalf("other /bf/web/ page: %d", res.status)
	}
}
