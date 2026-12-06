package webpublic

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// What the admin reads from the site: the site in service, what it shows, its caches, and
// the means to flush them.
func TestOverviewAndFlush(t *testing.T) {
	f := newFixture(t, "en", nil)
	if Current() != f.site {
		t.Fatal("Current: not the last prepared site")
	}
	f.stored = []StoredText{{Key: "page.raid-guide", Lang: "fr", Title: "Raids", Body: "Du texte."},
		{Key: "page.contact", Lang: "en", Body: "Never under /p/."}, {Key: "site.indexing", Lang: "en", Body: "true"}}
	o := f.site.Overview(context.Background())
	if o.Lang != "en" || o.BaseURL != "" || !o.Indexing || o.IndexingForced {
		t.Errorf("state: %+v", o)
	}
	// Six gates, five of which have a pool: the ticket gate is hidden, the others shown.
	shown, hidden := []int32{}, []int32{}
	for _, g := range o.Gates {
		if g.State.Visible() {
			shown = append(shown, g.ID)
		} else {
			hidden = append(hidden, g.ID)
		}
	}
	slices.Sort(shown)
	if !slices.Equal(shown, []int32{1000, 2000, 11300, 16920}) || !slices.Equal(hidden, []int32{3000}) {
		t.Errorf("gates shown %v, hidden %v", shown, hidden)
	}
	if o.Units != 7 || o.UnitsTotal != 9 || o.Posts != 2 {
		t.Errorf("units %d of %d, posts %d", o.Units, o.UnitsTotal, o.Posts)
	}
	if !slices.Equal(o.FreePages, []string{"guide", "transfer", "terms", "credits", "raid-guide"}) {
		t.Errorf("free pages: %v", o.FreePages)
	}
	if o.Obtain.Missions != 2 || o.Obtain.Units != 2 || o.Obtain.Rewards != 4 {
		t.Errorf("\"where to get it\" index: %+v", o.Obtain)
	}
	if got := PageSlugs([]string{"page.zeta", "site.name", "page.contact", "page.Alpha!", "page.alpha", "page.guide"}); !slices.Equal(got, []string{"guide", "transfer", "terms", "credits", "alpha", "zeta"}) {
		t.Errorf("PageSlugs: %v", got)
	}

	// The caches: rendered pages, recorded images; Flush empties them, and the next read
	// reloads the texts.
	for _, p := range []string{"/", "/week", "/units/860217", "/p/raid-guide"} {
		f.body(p, 200)
	}
	texts, finds := f.texts, f.finds
	if o = f.site.Overview(context.Background()); o.Cached != 4 || o.CacheMax != maxCached || o.BattleMax != maxBattleBytes {
		t.Fatalf("caches: %+v", o)
	}
	f.body("/units/860217", 200)
	if f.finds != finds || f.texts != texts {
		t.Fatalf("cached page reread: %d lookups, %d reads", f.finds-finds, f.texts-texts)
	}
	f.stored = append(f.stored, StoredText{Key: "site.name", Lang: "en", Body: "Grand Gaia Reborn"})
	f.site.Flush()
	if o = f.site.Overview(context.Background()); o.Cached != 0 || f.texts != texts+1 {
		t.Fatalf("after Flush: %d pages, %d text reads", o.Cached, f.texts-texts)
	}
	if body := f.body("/units/860217", 200); !strings.Contains(body, "Grand Gaia Reborn") || f.finds == finds {
		t.Fatalf("after Flush: name reread %v, images reread %v", strings.Contains(body, "Grand Gaia Reborn"), f.finds != finds)
	}
}

// The canonical link: the page in its language, as an absolute address, only when the
// public address of the site is known; never on an error page.
func TestCanonical(t *testing.T) {
	f := newFixture(t, "en", func(c *Config) { c.BaseURL = "https://bf.example.org/" })
	for target, want := range map[string]string{
		"/":                             `<link rel="canonical" href="https://bf.example.org/">`,
		"/week":                         `<link rel="canonical" href="https://bf.example.org/week">`,
		"/week?lang=fr":                 `<link rel="canonical" href="https://bf.example.org/week?lang=fr">`,
		"/units/860217?lang=fr&x=1":     `<link rel="canonical" href="https://bf.example.org/units/860217?lang=fr">`,
		"/units?rarity=7&page=1&junk=1": `<link rel="canonical" href="https://bf.example.org/units?rarity=7">`,
		"/gates/16920":                  `<link rel="canonical" href="https://bf.example.org/gates/16920">`,
		"/p/guide":                      `<link rel="canonical" href="https://bf.example.org/p/guide">`,
	} {
		body := f.body(target, 200)
		if !strings.Contains(body, want) || strings.Count(body, `rel="canonical"`) != 1 {
			t.Errorf("%s: want canonical link %s", target, want)
		}
		// Next to the language variants, absolute too.
		if i, j := strings.Index(body, `rel="canonical"`), strings.Index(body, `hreflang="en" href="https://bf.example.org/`); i < 0 || j < i || j-i > 200 {
			t.Errorf("%s: the canonical link is not next to the hreflang links (%d, %d)", target, i, j)
		}
	}
	if body := f.body("/units/424242", 404); strings.Contains(body, `rel="canonical"`) {
		t.Error("error page: canonical link")
	}
	// Without a public address: no canonical link (a relative address is not one).
	g := newFixture(t, "en", nil)
	for _, target := range []string{"/", "/week?lang=fr", "/units"} {
		if body := g.body(target, 200); strings.Contains(body, "canonical") {
			t.Errorf("%s: canonical link without BF_WEB_BASE_URL", target)
		}
	}
}
