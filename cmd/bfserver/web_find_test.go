package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/webadmin"
)

// The search by task on the real modules (docs/web/help.md): what one types leads to what one
// wants to do, in both languages, typing errors included.
func TestSearchByTask(t *testing.T) {
	srv := startCrawlAdmin(t, "").srv
	for _, q := range []struct{ query, first string }{
		{"offrir", "/gifts/new"}, {"cadeau", "/gifts/new"}, {"give", "/gifts/new"}, {"gems", "/gifts/new"}, {"gemmes", "/gifts/new"},
		{"je veux offrir un cadeau", "/gifts/new"}, {"cadau", "/gifts/new"},
		{"ouvrir", "/missions/open"}, {"donjon", "/missions/open"}, {"fermer", "/missions/open"}, {"open a dungeon", "/missions/open"}, {"OUVRIR UN DONJON", "/missions/open"},
		{"annoncer", "/news/announce"}, {"news", "/news/announce"}, {"anoncer", "/news/announce"},
		{"redémarrer", "/restart"}, {"redemarer", "/restart"}, {"restart", "/restart"},
		{"sauvegarde", "/backups"}, {"backups", "/backups"}, {"portail", "/gates/new"}, {"undo", "/overlay/versions"},
		{"double authentification", "/two-factor"}, {"thème", "/themes/dress"}, {"nwes", "/news/announce"},
	} {
		got, _ := srv.Find(q.query, nil)
		if len(got) == 0 || got[0].Path != q.first {
			t.Errorf("%q: want %s first, got %s", q.query, q.first, foundPaths(got))
		}
	}
	// The two ways to give come together.
	got, _ := srv.Find("offrir", nil)
	if len(got) < 2 || got[1].Path != "/players" {
		t.Errorf("offrir: %s", foundPaths(got))
	}
	// A name is left for the search of players; a number or a unit proposes nothing to do.
	if got, left := srv.Find("donner Alice", nil); len(got) == 0 || strings.Join(left, " ") != "alice" {
		t.Errorf("donner Alice: %s, left %v", foundPaths(got), left)
	}
	if _, left := srv.Find("donner CompteB", nil); strings.Join(left, " ") != "compteb" {
		t.Errorf("donner CompteB: left %v", left)
	}
	for _, q := range []string{"vargas", "10014", "", "   "} {
		if got, _ := srv.Find(q, nil); len(got) != 0 {
			t.Errorf("%q: %s", q, foundPaths(got))
		}
	}
	// The rights: a viewer is offered nothing to write, no account page.
	got, _ = srv.Find("compte ouvrir offrir", adminauth.RoleViewer.Can)
	more, _ := srv.Find("accounts", adminauth.RoleViewer.Can)
	for _, f := range append(got, more...) {
		if f.Path == "/gifts/new" || f.Path == "/missions/open" || strings.HasPrefix(f.Path, "/accounts") {
			t.Errorf("a viewer is offered %s", f.Path)
		}
	}
}

func foundPaths(all []webadmin.Found) string {
	var out []string
	for i, f := range all {
		if i < 6 {
			out = append(out, f.Path)
		}
	}
	return strings.Join(out, " ")
}

// Every link of /help and every journey leads to a page of the server, and every anchor a header
// or an answer links to exists, once.
func TestHelpLinks(t *testing.T) {
	a := startCrawlAdmin(t, "")
	a.login()
	res, body := a.do("GET", "/help", nil)
	if res.StatusCode != 200 {
		t.Fatalf("/help: %d\n%.1500s", res.StatusCode, body)
	}
	ids := map[string]int{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		ids[m[1]]++
	}
	for id, n := range ids {
		if n > 1 {
			t.Errorf("anchor %s: %d times", id, n)
		}
	}
	for _, m := range webadmin.HelpAnchors() {
		if ids[m] != 1 {
			t.Errorf("anchor %s: absent from /help", m)
		}
	}
	for _, p := range webadmin.SearchPaths() {
		path, _, _ := strings.Cut(p, "?")
		if !a.srv.Routed("GET", path) {
			t.Errorf("%s: no such page", p)
		}
		if res, _ := a.do("GET", p, nil); res.StatusCode == http.StatusNotFound || res.StatusCode >= 500 {
			t.Errorf("%s: a proposed page answers %d", p, res.StatusCode)
		}
	}
	if _, body := a.do("GET", "/gifts", nil); !strings.Contains(body, `href="/help#gifts"`) {
		t.Error("the header of /gifts has no link to its help")
	}
}
