package webgame_test

// The in-game pages behind the server (plan § 5.4): switch disabled
// (BF_WEB_GAME_PAGES=false: Deps.GamePages nil), the responses of the C++ server byte for
// byte; enabled, our pages under both forms of the path, without the emulation of drogon.

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/packets"
	"bfserver/internal/server"
	"bfserver/internal/web"
	"bfserver/internal/webgame"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// cppTerms is the page of BfWebController (WebTerms.hpp), 322 bytes.
const cppTerms = "\n\t<!DOCTYPE html>\n\t<html>\n\t<body>\n\t\t<h1>Brave Frontier Offline Mod</h1>\n" +
	"\t\t<p>The offline server is released under AGPL v3.0+, by using this software you agree to the license.<br>\n" +
	"\t\t\tYou can view a copy of the license by clicking <a href=\"https://github.com/decompfrontier/server/LICENSE\">here</a>\n" +
	"\t\t</p>\n\t</body>\n\t</html>\n"

func newServer(t *testing.T, pages server.WebPages) *server.Server {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	cs, err := content.New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	dls, err := server.NewDls(server.DlsConfig{PublicHost: "192.0.2.23:9960", GameVersion: 21900, Wallpaper: "/wallpaper/title_logo20151028.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	feat := &packets.FeatureCheck{}
	return server.New(server.Deps{Log: quiet, Content: cs, ContentRoots: []string{root}, DocumentRoot: root, Dls: dls,
		Feature: func() *packets.FeatureCheck { return feat }, FpsCap: func() uint32 { return 60 }, SessionTimeout: 20 * time.Minute,
		GamePages: pages})
}

func fetch(s *server.Server, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.RequestURI = target // the raw target, as net/http receives it
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// w11 holds the paths of the batch, under /bf/web/.
var w11 = []string{"contact", "frontier_hunter/html/index.php", "friend.php", "slots/html/index.php", "gacha/html/index.php",
	"notice/indexCtrl.php", "info/html/credit.html"}

func TestSwitchOffIsCpp(t *testing.T) {
	s := newServer(t, nil)
	var notFound string
	for _, path := range w11 {
		for _, target := range []string{"/bf/web/" + path, "//bf/web/" + path, "//bf/web/" + path + "?friendId=271828182&frohunId=97&frohunInfo=1&os=2"} {
			w := fetch(s, target)
			body := w.Body.String()
			if notFound == "" {
				notFound = body
			}
			// The 404 page of drogon: 572 bytes, server header, the same for all.
			if w.Code != http.StatusNotFound || len(body) != 572 || body != notFound || !strings.Contains(body, "<center>drogon/1.9.12</center>") ||
				w.Header().Get("Server") != "drogon/1.9.12" || w.Header().Get("Content-Security-Policy") != "" {
				t.Errorf("%s: %d, %d bytes, %v", target, w.Code, len(body), w.Header())
			}
		}
	}
	// terms.htm: the page of the C++ server, byte for byte; its variants do not exist in C++.
	if w := fetch(s, "/bf/web/terms.htm"); w.Code != 200 || w.Body.String() != cppTerms || len(cppTerms) != 322 {
		t.Errorf("C++ terms.htm: %d %q", w.Code, w.Body.String())
	}
	for _, target := range []string{"//bf/web/terms.htm", "/bf/web_th/terms.htm", "/bf/web_es/terms.htm"} {
		if w := fetch(s, target); w.Code != http.StatusNotFound || w.Body.String() != notFound {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
}

func TestSwitchOnServesPages(t *testing.T) {
	eng, err := web.New(web.Options{Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := webgame.New(webgame.Config{Engine: eng, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t, pages)
	for _, path := range append([]string{"terms.htm"}, w11...) {
		for _, target := range []string{"/bf/web/" + path, "//bf/web/" + path + "?friendId=271828182&os=2"} {
			w := fetch(s, target)
			h := w.Header()
			if w.Code != 200 || h.Get("Content-Security-Policy") != web.CSPGame || h.Get("Server") != "" || h.Get("Set-Cookie") != "" ||
				!strings.Contains(w.Body.String(), `<body class="game">`) {
				t.Errorf("%s: %d %v", target, w.Code, h)
			}
		}
	}
	if w := fetch(s, "/bf/web_pt/terms.htm"); w.Code != 200 || !strings.Contains(w.Body.String(), "AGPL v3.0") {
		t.Errorf("Portuguese terms.htm: %d", w.Code)
	}
	// Any other path under /bf/web/ keeps the C++ route; the Account page too.
	for _, target := range []string{"/bf/web/contact/x", "//bf/web/other.php", "/bf/web/", "///bf/web/contact", "/"} {
		if w := fetch(s, target); w.Code != http.StatusNotFound || w.Header().Get("Server") != "drogon/1.9.12" {
			t.Errorf("%s: %d %v", target, w.Code, w.Header())
		}
	}
	if w := fetch(s, "/bf/web/account?t=x"); strings.Contains(w.Body.String(), `<body class="game">`) {
		t.Error("Account page hijacked")
	}
}
