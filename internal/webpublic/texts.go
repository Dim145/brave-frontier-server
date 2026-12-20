package webpublic

// Editable texts (table web_content, batch W9): server name, tagline, hero, "how to play",
// links, disclaimer, free pages. They are read in one block, at most every 30 seconds (one
// request), and kept in memory: no page reads the database. A key missing from the database
// takes its default text (Config.DefaultText); without one, the site's i18n catalog.

import (
	"context"
	"hash/fnv"
	"html"
	"html/template"
	"regexp"
	"sort"
	"strings"
	"time"

	"bfserver/internal/web"
)

// Keys read by the site.
const (
	keyName       = "site.name"
	keyTagline    = "site.tagline"
	keyDiscord    = "site.discord_url"
	keySource     = "site.source_url"
	keyIndexing   = "site.indexing"
	keyHero       = "home.hero"
	keyHowto      = "home.howto"
	keyDisclaimer = "footer.disclaimer"
)

// fixedPages are the /p/ pages that have a default text, in footer order.
var fixedPages = []string{"guide", "transfer", "terms", "credits"}

// hrefRe matches an internal link in a rendered text.
var hrefRe = regexp.MustCompile(`href="(/[^"]*)"`)

// markdown returns an editable text rendered as safe HTML (restricted Markdown). Its internal
// links ("/p/guide") keep the page language, like those of the templates.
func (c *pageCtx) markdown(src string) template.HTML {
	out := web.Markdown(c.frText(src))
	if c.lang == c.s.cfg.Lang {
		return out
	}
	return template.HTML(hrefRe.ReplaceAllStringFunc(string(out), func(m string) string {
		path := html.UnescapeString(m[len(`href="`) : len(m)-1])
		if strings.HasPrefix(path, "//") || strings.Contains(path, "lang=") {
			return m
		}
		return `href="` + template.HTMLEscapeString(c.href(path)) + `"`
	}))
}

// gameOnly lists the texts of the in-game pages, never served under /p/.
var gameOnly = map[string]bool{"contact": true, "friend": true, "slots": true}

// textsTTL is the lifetime of the texts in memory.
const textsTTL = 30 * time.Second

// StoredText is a text in the database (web_content).
type StoredText struct {
	Key   string
	Lang  string
	Title string
	Body  string
}

// textSet holds the texts in the database at a given instant.
type textSet struct {
	stored map[string]map[string]StoredText // key -> language -> text
	stamp  uint64
	free   []string // free pages in the database (outside fixed pages and in-game pages), sorted
}

var noTexts = &textSet{stored: map[string]map[string]StoredText{}}

func newTextSet(rows []StoredText) *textSet {
	t := &textSet{stored: map[string]map[string]StoredText{}}
	sorted := append([]StoredText(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Key != sorted[j].Key {
			return sorted[i].Key < sorted[j].Key
		}
		return sorted[i].Lang < sorted[j].Lang
	})
	h := fnv.New64a()
	for _, r := range sorted {
		if !web.ValidLang(r.Lang) {
			continue
		}
		if t.stored[r.Key] == nil {
			t.stored[r.Key] = map[string]StoredText{}
			if slug, ok := strings.CutPrefix(r.Key, "page."); ok && validSlug(slug) && !gameOnly[slug] && !isFixedPage(slug) {
				t.free = append(t.free, slug)
			}
		}
		t.stored[r.Key][r.Lang] = r
		for _, part := range []string{r.Key, r.Lang, r.Title, r.Body} {
			_, _ = h.Write([]byte(part))
			_, _ = h.Write([]byte{0})
		}
	}
	t.stamp = h.Sum64()
	return t
}

func isFixedPage(slug string) bool {
	for _, p := range fixedPages {
		if p == slug {
			return true
		}
	}
	return false
}

// validSlug reports whether s is the address of a free page: 1 to 40 lowercase letters, digits
// or hyphens, no leading hyphen (the admin's rule, batch W9).
func validSlug(s string) bool {
	if s == "" || len(s) > 40 || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' {
			return false
		}
	}
	return true
}

// textsNow returns the texts in the database, reloaded at most every 30 s. A failed read keeps
// the last known texts.
func (s *Site) textsNow(ctx context.Context, now time.Time) *textSet {
	if s.cfg.Texts == nil {
		return noTexts
	}
	s.textsMu.Lock()
	defer s.textsMu.Unlock()
	if s.texts != nil && !now.Before(s.textsTime) && now.Sub(s.textsTime) < textsTTL {
		return s.texts
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.loadTexts(cctx)
	s.textsTime = now
	if err != nil {
		s.log.Warn("public site: unreadable texts, last known texts kept", "error", err)
		if s.texts == nil {
			s.texts = noTexts
		}
		return s.texts
	}
	s.texts = newTextSet(rows)
	return s.texts
}

// loadTexts performs the read, a database panic returned as an error.
func (s *Site) loadTexts(ctx context.Context) (rows []StoredText, err error) {
	defer func() {
		if r := recover(); r != nil {
			rows, err = nil, errPanic{r}
		}
	}()
	return s.cfg.Texts(ctx)
}

type errPanic struct{ v any }

func (e errPanic) Error() string { return "panic while reading" }

// text returns the text key in the page language: the database, otherwise the default text,
// otherwise (free page written in one language only) the other language's. lang is the
// language of the rendered text.
func (c *pageCtx) text(key string) (title, body, lang string, ok bool) {
	return c.textIn(c.lang, key)
}

// textIn returns the text key in the language want.
// A French text comes with the no-break spaces of French typography (web.FrenchSpaces).
func (c *pageCtx) textIn(want, key string) (title, body, lang string, ok bool) {
	title, body, lang, ok = c.rawTextIn(want, key)
	if lang == "fr" {
		title, body = web.FrenchSpaces(title), web.FrenchSpaces(body)
	}
	return title, body, lang, ok
}

// rawTextIn is textIn as the operator wrote it.
func (c *pageCtx) rawTextIn(want, key string) (title, body, lang string, ok bool) {
	stored := c.w.texts.stored[key]
	if t, found := stored[want]; found {
		return t.Title, t.Body, want, true
	}
	if c.s.cfg.DefaultText != nil {
		if title, body, found := c.s.cfg.DefaultText(key, want); found {
			return title, body, want, true
		}
	}
	for _, l := range web.Langs {
		if t, found := stored[l]; found {
			return t.Title, t.Body, l, true
		}
	}
	return "", "", "", false
}

// frText returns an operator-written plain text as the page shows it: on a French page, with
// the no-break spaces of French typography (web.FrenchSpaces); otherwise as is.
func (c *pageCtx) frText(s string) string {
	if c.lang == "fr" {
		return web.FrenchSpaces(s)
	}
	return s
}

// value returns the value of a one-line key (name, address, yes-no), "" if it is missing.
func (c *pageCtx) value(key string) string {
	_, body, _, _ := c.text(key)
	return strings.TrimSpace(body)
}

// link returns an http(s) address entered by the operator, "" otherwise.
func (c *pageCtx) link(key string) string {
	v := c.value(key)
	if strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://") {
		return v
	}
	return ""
}

// siteName returns the server name. The text site.name often carries the mention "private
// server": it then goes under the name, in small type, as in the mockup. Without a text, "":
// the layout takes the name from the i18n catalog.
func (c *pageCtx) siteName() string {
	name := c.value(keyName)
	kicker := c.t("site.kicker")
	low, k := strings.ToLower(name), strings.ToLower(kicker)
	if i := strings.Index(low, k); i >= 0 && len(low) == len(name) && k != "" {
		short := strings.Trim(name[:i]+name[i+len(k):], " ,;:-–—·|")
		if short != "" {
			return short
		}
	}
	return name
}

// indexing reports whether indexing by search engines is allowed: Config.Indexing, or the text
// site.indexing set to "true" in the site's default language: the setting applies to the
// whole site (robots.txt has no language).
func (c *pageCtx) indexing() bool {
	if c.s.cfg.Indexing {
		return true
	}
	_, body, _, _ := c.textIn(c.s.cfg.Lang, keyIndexing)
	return strings.TrimSpace(body) == "true"
}
