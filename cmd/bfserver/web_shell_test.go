package main

import (
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	bandLeadRe = regexp.MustCompile(`<p class="band-lead">\s*[^<\s]`)
	bodyRe     = regexp.MustCompile(`<body class="([^"]*)"`)
	tempPassRe = regexp.MustCompile(`id="temporary-password">([^<]+)<`)
	untitledRe = regexp.MustCompile(`<h1[ >]`)
)

// TestAdminShell crawls the admin as an owner and as a viewer: every page has one title, a
// sentence that says what it is for, the colour of its menu group and an entry of the menu lit
// (docs/web.md "Menu").
func TestAdminShell(t *testing.T) {
	owner := startCrawlAdmin(t, "")
	owner.login()
	checkShell(t, "owner", owner.crawl(owner.seeds()))

	viewer := *owner
	jar, _ := cookiejar.New(nil)
	viewer.client = &http.Client{Jar: jar, CheckRedirect: owner.client.CheckRedirect}
	res, body := owner.do("POST", "/accounts/new", url.Values{"csrf": {owner.csrf}, "login": {"reader"}, "role": {"viewer"}})
	m := tempPassRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("viewer account: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	temporary := html.UnescapeString(m[1])
	viewer.do("POST", "/login", url.Values{"login": {"reader"}, "password": {temporary}})
	_, body = viewer.do("GET", "/password", nil)
	if m = csrfRe.FindStringSubmatch(body); m == nil {
		t.Fatal("the viewer is not signed in")
	}
	res, _ = viewer.do("POST", "/password", url.Values{"csrf": {m[1]}, "current": {temporary}, "new": {crawlPassword}, "confirm": {crawlPassword}})
	viewer.expect(res, http.StatusSeeOther, "/?ok=password")
	rep := viewer.crawl([]string{"/"})
	if len(rep.pages) < 20 {
		t.Errorf("a viewer reaches %d pages only", len(rep.pages))
	}
	checkShell(t, "viewer", rep)
	for _, p := range slices.Concat(rep.failed, rep.notFound) {
		t.Errorf("viewer: %s", p)
	}
}

func checkShell(t *testing.T, who string, rep crawlReport) {
	t.Helper()
	if len(rep.refused) > 0 {
		t.Logf("%s: links to pages this account may not open: %v", who, rep.refused)
	}
	for path, page := range rep.pages {
		body := bodyRe.FindStringSubmatch(page)
		if body == nil || !slices.Contains(strings.Fields(body[1]), "admin") || slices.Contains(rep.refused, path) {
			continue // a page of the game in its phone frame, a file, an error page
		}
		var missing []string
		if len(untitledRe.FindAllString(page, -1)) != 1 {
			missing = append(missing, "exactly one h1")
		}
		if !bandLeadRe.MatchString(page) {
			missing = append(missing, "Page.Lead")
		}
		if !strings.Contains(body[1], "place-") {
			missing = append(missing, "the colour of a menu group")
		}
		if menu, _, _ := strings.Cut(page, "</aside>"); !strings.Contains(menu, " aria-current=") {
			missing = append(missing, "a lit entry of the menu")
		}
		if len(missing) > 0 {
			t.Errorf("%s: %s: missing %s", who, path, strings.Join(missing, ", "))
		}
	}
}
