package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/webadmin"
)

// The former (French) admin addresses: every former GET route answers 301 to a route that
// exists, its path variables and query string carried over; no redirect hides a current route
// or leads to another redirect; a former POST route answers what an unknown route answers
// (docs/web.md, "Former addresses").

var legacyVar = regexp.MustCompile(`\{([a-z]+)(\.\.\.)?\}`)

// legacySample fills the variables of a pattern with sample values: a former value the table
// renames for {tab}, {kind}, {view} and {n} (old: true), else a plain one.
func legacySample(pattern string, old bool) string {
	samples := map[bool]map[string]string{
		true:  {"tab": "unites", "onglet": "colisee", "sorte": "donjons", "kind": "objets", "vue": "serveur", "n": "nouveau"},
		false: {"tab": "units", "onglet": "colosseum", "sorte": "dungeons", "kind": "items", "vue": "server", "n": "new"},
	}[old]
	return legacyVar.ReplaceAllStringFunc(pattern, func(v string) string {
		m := legacyVar.FindStringSubmatch(v)
		if m[2] != "" {
			return "server/tuning.json"
		}
		if s, ok := samples[m[1]]; ok {
			return s
		}
		return "x1"
	})
}

func TestLegacyAdminRoutes(t *testing.T) {
	for _, prefix := range []string{"", "/admin"} {
		a := startCrawlAdmin(t, prefix)
		routes := webadmin.LegacyRoutes()
		if len(routes) < 100 {
			t.Fatalf("%d former routes only", len(routes))
		}
		for _, rt := range routes {
			old := legacySample(rt.Old, true)
			res, _ := a.do("GET", a.p(old)+"?x=1", nil)
			loc := res.Header.Get("Location")
			if res.StatusCode != http.StatusMovedPermanently || !strings.HasPrefix(loc, a.p("/")) || !strings.HasSuffix(loc, "?x=1") {
				t.Fatalf("GET %s: %d %q", old, res.StatusCode, loc)
			}
			to := strings.TrimSuffix(strings.TrimPrefix(loc, a.prefix), "?x=1")
			// The variables keep their place; a renamed one-segment value follows.
			for _, v := range legacyVar.FindAllStringSubmatch(rt.Old, -1) {
				if want := legacySample(v[0], false); v[1] != "id" && v[1] != "uid" && !strings.Contains(to, want) {
					t.Errorf("GET %s -> %s: %q missing", old, to, want)
				}
			}
			if !a.srv.Routed("GET", to) {
				t.Errorf("GET %s -> %s: no route", old, to)
			}
			if r, _ := http.NewRequest("GET", to, nil); webadmin.LegacyTarget(r) != "" {
				t.Errorf("GET %s -> %s: redirected again", old, to)
			}
			res, _ = a.do("HEAD", a.p(old), nil)
			if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != a.p(to) {
				t.Errorf("HEAD %s: %d %q", old, res.StatusCode, res.Header.Get("Location"))
			}
		}
		// No former pattern hides a current route.
		for _, p := range a.srv.Patterns() {
			method, path, _ := strings.Cut(p, " ")
			if method != "GET" || strings.HasSuffix(path, "/") {
				continue
			}
			r, _ := http.NewRequest("GET", strings.ReplaceAll(legacySample(path, false), "{$}", ""), nil)
			if to := webadmin.LegacyTarget(r); to != "" {
				t.Errorf("current route %s redirected to %s", p, to)
			}
		}
		// A former POST route: what an unknown route answers (signed in or not).
		unknown, _ := a.do("POST", a.p("/no-such-route"), url.Values{"x": {"1"}})
		for _, old := range []string{"/atelier/nouveau", "/joueurs/P1/supprimer", "/cadeaux/nouveau", "/surcouche/modifier",
			"/comptes/nouveau", "/journal/purger", "/redemarrer", "/joueurs/P1/monnaies"} {
			res, _ := a.do("POST", a.p(old), url.Values{"x": {"1"}})
			if res.StatusCode != unknown.StatusCode || res.Header.Get("Location") != unknown.Header.Get("Location") {
				t.Errorf("POST %s: %d %q, unknown route %d %q", old, res.StatusCode, res.Header.Get("Location"),
					unknown.StatusCode, unknown.Header.Get("Location"))
			}
		}
	}
}

// A query string: known former names and values renamed (by the scope of the new path),
// unknown ones kept in their order, the flash code name too.
func TestLegacyAdminQuery(t *testing.T) {
	a := startCrawlAdmin(t, "")
	for old, want := range map[string]string{
		"/joueurs?niv_min=3&actif=7j&sandbox=exclure&bac=seulement&zz=%C3%A9t%C3%A9": "/players?level_min=3&active=7d&sandbox=exclude&bac=seulement&zz=%C3%A9t%C3%A9",
		"/journal?qui=admin&du=2026-01-01&au=2026-02-01&cible=P1&resultat=refus":     "/audit-log?actor=admin&from=2026-01-01&to=2026-02-01&target_id=P1&result=refus",
		"/calendrier?au=2026-03-01":                   "/calendar?at=2026-03-01",
		"/missions/vortex?jour=tous":                  "/missions/vortex?day=all",
		"/boutique?filtre=en-vente":                   "/shop?filter=on-sale",
		"/missions?filtre=fini":                       "/missions?filter=fini",
		"/recherche?q=fire&dans=objets":               "/search?q=fire&in=items",
		"/joueurs/P1/unites?etat=verrouillee&fait=x":  "/players/P1/units?state=locked&done=x",
		"/defis/joueurs/P1/colisee":                   "/challenges/players/P1/colosseum",
		"/annonces/apercu/k1/serveur":                 "/news/preview/k1/server",
		"/surcouche/fichier/server/a%20b.json":        "/overlay/file/server/a%20b.json",
		"/cadeaux/nouveau?modele=panne":               "/gifts/new?template=outage",
		"/atelier/nouveau?sorte=donjon&modele=100660": "/workshop/new?kind=dungeon&template=100660",
	} {
		res, _ := a.do("GET", old, nil)
		if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != want {
			t.Errorf("GET %s: %d %q, want %q", old, res.StatusCode, res.Header.Get("Location"), want)
		}
	}
}

// A redirect never leaves the admin: a path that a browser would read as another host
// ("//host/…", "/\host/…") gets no redirect from the table, even with a former parameter in
// its query string. The redirects are answered before authentication, and without an admin
// prefix the Location is the path itself.
func TestLegacyAdminNoOpenRedirect(t *testing.T) {
	for _, target := range []string{
		"//evil.example/?fait=x",
		"//evil.example/players?fait=x",
		"//evil.example/joueurs",
		"//evil.example/joueurs?fait=x",
		"/%5Cevil.example/?fait=x",
		"/\\evil.example/?fait=x",
		"///evil.example/?fait=x",
		"/players//evil.example?fait=x",
	} {
		r := &http.Request{Method: "GET", URL: &url.URL{}, Host: "admin.example"}
		u, err := url.ParseRequestURI(target)
		if err != nil {
			continue // not a request a server would receive
		}
		r.URL = u
		to := webadmin.LegacyTarget(r)
		if to == "" {
			continue
		}
		if !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.HasPrefix(to, "/\\") ||
			strings.HasPrefix(strings.ToLower(to), "/%5c") {
			t.Errorf("%q answers a redirect to %q, which a browser reads as another host", target, to)
		}
	}
	// The plain case still works: a current route with a former parameter.
	r, _ := http.NewRequest("GET", "/players?fait=x", nil)
	if to := webadmin.LegacyTarget(r); to != "/players?done=x" {
		t.Errorf("/players?fait=x: %q, /players?done=x expected", to)
	}
}
