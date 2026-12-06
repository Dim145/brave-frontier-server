package missions

// Admin performance budgets (batch W14, docs/web.md): the heaviest pages of the module, on
// the oracle's data. The plan sets a budget only for the public site (60 KiB compressed);
// the admin holds the same one, as a safeguard.

import (
	"io"
	"net/http"
	"regexp"
	"testing"
	"time"
)

const (
	maxAdminPageGzip = 60 << 10
	maxAdminRender   = 2 * time.Second
)

// weigh returns the compressed size of a page and its response time.
func (b *browser) weigh(path string) (gz int, took time.Duration) {
	b.e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	req.Header.Set("Accept-Encoding", "gzip") // set by hand: the client does not decompress
	start := time.Now()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	took = time.Since(start)
	if res.StatusCode != http.StatusOK {
		b.e.t.Fatalf("%s: %d", path, res.StatusCode)
	}
	if len(data) > 1<<10 && res.Header.Get("Content-Encoding") != "gzip" {
		b.e.t.Errorf("%s: %d bytes served without compression", path, len(data))
	}
	return len(data), took
}

// The mission tree (lands, an expanded land, an area), the Vortex matrix, the rules, the
// hand-built fights and a mission detail page.
func TestPageBudgets(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	targets := []string{"/missions", "/missions/vortex", "/missions/rules", "/missions/battles"}
	tree := b.get("/missions").body
	for _, m := range regexp.MustCompile(`href="(/missions\?[^"#]+)"`).FindAllStringSubmatch(tree, 6) {
		targets = append(targets, htmlUnescape(m[1]))
	}
	if m := regexp.MustCompile(`href="(/missions/\d+)"`).FindStringSubmatch(tree + b.get(targets[len(targets)-1]).body); m != nil {
		targets = append(targets, m[1])
	}
	heaviest, weight := "", 0
	for _, target := range targets {
		gz, took := b.weigh(target)
		if gz > maxAdminPageGzip {
			t.Errorf("%s: %d compressed bytes (guard %d)", target, gz, maxAdminPageGzip)
		}
		if took > maxAdminRender {
			t.Errorf("%s: %s (guard %s)", target, took, maxAdminRender)
		}
		if gz > weight {
			heaviest, weight = target, gz
		}
	}
	if len(targets) < 6 {
		t.Fatalf("weighed pages: %v", targets)
	}
	t.Logf("%d page(s); the heaviest: %s, %d compressed bytes", len(targets), heaviest, weight)
}

func htmlUnescape(s string) string {
	return regexp.MustCompile(`&amp;`).ReplaceAllString(s, "&")
}
