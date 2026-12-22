package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func newEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := New(Options{Log: quiet, Version: "abc1234"})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestMarkdownXSS(t *testing.T) {
	for _, c := range []struct{ in, mustNot, must string }{
		{"<script>alert(1)</script>", "<script", "&lt;script&gt;"},
		{"[x](javascript:alert(1))", "href", "[x](javascript:alert(1))"},
		{"[x](JaVaScRiPt:alert(1))", "href", ""},
		{"[x](data:text/html;base64,PHNjcmlwdD4=)", "href", ""},
		{"[x](vbscript:msgbox)", "href", ""},
		{"[x](//evil.example/)", "href", ""},
		{`[x](https://a.example/" onmouseover="alert(1))`, "onmouseover=\"", ""},
		{"[x](https://a.example/'onfocus='x')", "onfocus='", ""},
		{"<img src=x onerror=alert(1)>", "<img", "&lt;img"},
		{"**<b>bold</b>**", "<b>", "<strong>&lt;b&gt;bold&lt;/b&gt;</strong>"},
		{"`<i>code</i>`", "<i>", "<code>&lt;i&gt;code&lt;/i&gt;</code>"},
		{"[<script>](https://ok.example)", "<script", `<a href="https://ok.example" rel="noopener noreferrer">&lt;script&gt;</a>`},
		{"&lt;already&gt; & \"quotes\"", "<already", "&amp;lt;already&amp;gt; &amp; &#34;quotes&#34;"},
		{"[a](https://ok.example/?q=<x>)", "<x>", ""},
	} {
		got := string(Markdown(c.in))
		if c.mustNot != "" && strings.Contains(got, c.mustNot) {
			t.Errorf("Markdown(%q) = %q contains %q", c.in, got, c.mustNot)
		}
		if c.must != "" && !strings.Contains(got, c.must) {
			t.Errorf("Markdown(%q) = %q, want %q", c.in, got, c.must)
		}
	}
}

func TestMarkdownForms(t *testing.T) {
	src := "## Maintenance\n\nThe server will be **down** for *30 minutes*.\nSee [the guide](/p/guide).\n\n" +
		"- one\n- two\n\n1. first\n2. second\n\n> quoted\n\n---\n\nMail [us](mailto:team@example.com)."
	got := string(Markdown(src))
	for _, want := range []string{"<h3>Maintenance</h3>", "<strong>down</strong>", "<em>30 minutes</em>", "<br>",
		`<a href="/p/guide">the guide</a>`, "<ul>\n<li>one</li>\n<li>two</li>\n</ul>", "<ol>\n<li>first</li>",
		"<blockquote><p>quoted</p></blockquote>", "<hr>", `<a href="mailto:team@example.com">us</a>`} {
		if !strings.Contains(got, want) {
			t.Errorf("rendering without %q:\n%s", want, got)
		}
	}
	// No endless nesting, no crash on the edge cases.
	for _, s := range []string{"", "*", "**", "[", "[]()", "`", strings.Repeat("**a", 1000), strings.Repeat("[", 5000)} {
		_ = Markdown(s)
	}
}

func TestSafeURL(t *testing.T) {
	for u, ok := range map[string]bool{"https://x.example": true, "http://x": true, "https://": false, "mailto:a@b": true,
		"/p/guide": true, "#top": true, "//evil": false, "javascript:x": false, "data:x": false, "": false,
		"https://a b": false, `https://a"b`: false, "ftp://x": false, "/\\evil": false} {
		if got := SafeURL(u); got != ok {
			t.Errorf("SafeURL(%q) = %v", u, got)
		}
	}
}

// WCAG contrasts of the plan's tokens (§ 7.2), on --bf-navy-800.
func TestTokenContrast(t *testing.T) {
	css, err := fs.ReadFile(staticFS, "static/css/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, m := range regexp.MustCompile(`(--bf-[a-z0-9-]+):\s*(#[0-9a-fA-F]{6});`).FindAllStringSubmatch(string(css), -1) {
		tokens[m[1]] = m[2]
	}
	bg := tokens["--bf-navy-800"]
	if bg != "#0d1330" {
		t.Fatalf("background %q", bg)
	}
	for tok, min := range map[string]float64{"--bf-ink-50": 15, "--bf-ink-200": 11, "--bf-ink-400": 6.5,
		"--bf-gold-300": 12, "--bf-gold-700": 5.5, "--bf-blue-300": 9.5, "--bf-ok": 10, "--bf-warn": 10,
		"--bf-err": 7.5, "--bf-info": 10, "--bf-line-500": 3.0} {
		c, ok := tokens[tok]
		if !ok {
			t.Errorf("token %s missing", tok)
			continue
		}
		if r := contrast(c, bg); r < min {
			t.Errorf("%s (%s) on %s: %.2f:1 < %.1f", tok, c, bg, r, min)
		}
	}
	// Texts on buttons: white on blue and red, ink on gold.
	for _, p := range [][3]string{{"#ffffff", tokens["--bf-blue-600"], "4.5"}, {"#ffffff", tokens["--bf-blue-700"], "4.5"},
		{"#ffffff", tokens["--bf-red-500"], "4.5"}, {"#ffffff", tokens["--bf-red-600"], "4.5"},
		{tokens["--bf-gold-ink"], tokens["--bf-gold-400"], "4.5"}} {
		min, _ := strconv.ParseFloat(p[2], 64)
		if r := contrast(p[0], p[1]); r < min {
			t.Errorf("%s on %s: %.2f:1", p[0], p[1], r)
		}
	}
	// Public site (batch W12): the small grey texts (footer, captions, local time), the
	// overline of the sections, and the rarities written in color, including the iridescent
	// Omni (its solid hue and each stop of its gradient), on each of the backgrounds they sit
	// on: the sky, the footer, the cards and their hover states. At least 4.5:1 (body text).
	for _, back := range []string{"--bf-night-950", "--bf-night-900", "--bf-navy-800", "--bf-navy-700", "--bf-navy-600"} {
		for _, tok := range []string{"--bf-ink-400", "--bf-ink-200", "--bf-gold-400", "--bf-rarity-silver", "--bf-rarity-gold", "--bf-rarity-6",
			"--bf-rarity-7", "--bf-rarity-omni", "--bf-omni-1", "--bf-omni-2", "--bf-omni-3", "--bf-omni-4"} {
			c, ok := tokens[tok]
			if !ok || tokens[back] == "" {
				t.Errorf("token %s or %s missing", tok, back)
				continue
			}
			if r := contrast(c, tokens[back]); r < 4.5 {
				t.Errorf("%s (%s) on %s (%s): %.2f:1 < 4.5", tok, c, back, tokens[back], r)
			}
		}
	}
}

// WCAG contrasts of the public site's own token layer (public-tokens.css, redesign direction D),
// which redefines the shared primitives for the public bundle only: the shared ones it leaves
// alone are taken from tokens.css. Every text colour on every background it sits on, at least
// 4.5:1; the field border and the focus gold at least 3:1 (non-text); ink on the gold button.
func TestPublicTokenContrast(t *testing.T) {
	tokens := map[string]string{}
	for _, f := range []string{"static/css/tokens.css", "static/css/public-tokens.css"} {
		css, err := fs.ReadFile(staticFS, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(--(?:bf|el)-[a-z0-9-]+):\s*(#[0-9a-fA-F]{6});`).FindAllStringSubmatch(string(css), -1) {
			tokens[m[1]] = m[2]
		}
	}
	if tokens["--bf-night-900"] != tokens["--bf-abyss"] || tokens["--bf-navy-800"] != tokens["--bf-deep"] {
		t.Fatalf("public backgrounds not remapped: %q, %q", tokens["--bf-night-900"], tokens["--bf-navy-800"])
	}
	backs := []string{"--bf-night-950", "--bf-night-900", "--bf-navy-800", "--bf-navy-700", "--bf-navy-600"}
	texts := []string{"--bf-ink-50", "--bf-ink-200", "--bf-ink-400", "--bf-bone", "--bf-mist", "--bf-gold", "--bf-gold-300",
		"--bf-gold-400", "--bf-cyan", "--bf-blue-300", "--bf-ok", "--bf-warn", "--bf-err", "--bf-info", "--bf-rarity-silver",
		"--bf-rarity-gold", "--bf-rarity-6", "--bf-rarity-7", "--bf-rarity-omni", "--bf-omni-1", "--bf-omni-2", "--bf-omni-3",
		"--bf-omni-4", "--bf-el-fire", "--bf-el-water", "--bf-el-earth", "--bf-el-thunder", "--bf-el-light", "--bf-el-dark"}
	check := func(fg, bg string, min float64) {
		c, b := tokens[fg], tokens[bg]
		if c == "" || b == "" {
			t.Errorf("token %s or %s missing", fg, bg)
			return
		}
		if r := contrast(c, b); r < min {
			t.Errorf("%s (%s) on %s (%s): %.2f:1 < %.1f", fg, c, bg, b, r, min)
		}
	}
	for _, back := range backs {
		for _, tok := range texts {
			check(tok, back, 4.5)
		}
	}
	for _, back := range backs[:3] {
		check("--bf-line-500", back, 3)
		check("--bf-gold", back, 3)
	}
	check("--bf-gold-ink", "--bf-gold", 4.5)
	check("--bf-gold-ink", "--bf-gold-400", 4.5)
	check("--bf-abyss", "--bf-gold", 4.5)
	// The top of the rarity ramp: 6★ orange, 7★ rose, Omni ice blue, at least 40° of hue
	// apart, so that the gate rate bar and the card edges tell them apart (gold and 6★ differ
	// in lightness as well).
	ramp := []string{"--bf-rarity-6", "--bf-rarity-7", "--bf-rarity-omni"}
	for i := 1; i < len(ramp); i++ {
		d := math.Abs(hue(tokens[ramp[i]]) - hue(tokens[ramp[i-1]]))
		if d > 180 {
			d = 360 - d
		}
		if d < 40 {
			t.Errorf("%s and %s: hues %.0f° apart (< 40°)", ramp[i-1], ramp[i], d)
		}
	}
}

// hue returns the hue of a #rrggbb colour in degrees.
func hue(hex string) float64 {
	v, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	r, g, b := float64(v>>16&0xff)/255, float64(v>>8&0xff)/255, float64(v&0xff)/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	if hi == lo {
		return 0
	}
	var h float64
	switch hi {
	case r:
		h = math.Mod((g-b)/(hi-lo), 6)
	case g:
		h = (b-r)/(hi-lo) + 2
	default:
		h = (r-g)/(hi-lo) + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h
}

func luminance(hex string) float64 {
	v, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	ch := func(c uint64) float64 {
		s := float64(c) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(v>>16&0xff) + 0.7152*ch(v>>8&0xff) + 0.0722*ch(v&0xff)
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// No color outside tokens.css: the sheets use only tokens.
func TestColorsOnlyInTokens(t *testing.T) {
	hex := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`)
	files, _ := fs.Glob(staticFS, "static/css/*.css")
	for _, f := range files {
		if strings.HasSuffix(f, "tokens.css") {
			continue
		}
		body, _ := fs.ReadFile(staticFS, f)
		if m := hex.FindString(string(body)); m != "" {
			t.Errorf("%s: color %q outside the tokens", f, m)
		}
		// Named colours too, in every declaration but a mask (its black and white are alpha).
		css := cssComment.ReplaceAllString(string(body), "")
		for _, m := range cssDecl.FindAllStringSubmatch(css, -1) {
			chunk, end := m[1], m[2]
			prop, val, ok := strings.Cut(chunk, ":")
			if end == "{" || !ok {
				continue // a selector or an at-rule
			}
			prop = strings.ToLower(strings.TrimSpace(prop))
			if strings.HasPrefix(prop, "mask") || strings.HasPrefix(prop, "-webkit-mask") {
				continue
			}
			if k := namedColor.FindStringSubmatch(val); k != nil {
				t.Errorf("%s: named color %q in %q outside the tokens", f, k[1], strings.TrimSpace(chunk))
			}
		}
	}
}

var (
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssDecl    = regexp.MustCompile(`([^{};]*)([{};])`)
	namedColor = regexp.MustCompile(`(?i)(?:^|[^-\w])(white|black|silver|gr[ae]y|red|green|blue|yellow|orange|purple|pink|gold|navy|teal|aqua|cyan|magenta|fuchsia|lime|maroon|olive|brown|ivory)(?:$|[^-\w])`)
)

func TestAssetsBudgetsAndFingerprints(t *testing.T) {
	e := newEngine(t)
	a := e.Assets()
	for _, name := range []string{"admin.css", "workshop.css", "public.css", "game.css"} {
		u := a.URL(name)
		if !regexp.MustCompile(`^/static/[a-z]+\.[0-9a-f]{8}\.css$`).MatchString(u) {
			t.Fatalf("%s: address %q", name, u)
		}
		raw, gz := a.Size(name)
		// 40 KiB compressed per bundle, measured as served: the concatenated sheets with their
		// comments stripped, gzip at best compression. The public bundle (shell, home, week,
		// gates, units, unit and the other pages) weighs about 37 KiB.
		budget := 40 << 10
		if name == "workshop.css" { // on top of admin.css, on the pages of the workshop only
			budget = 7 << 10
		}
		if gz > budget {
			t.Errorf("%s: %d compressed bytes (budget %.1f KiB)", name, gz, float64(budget)/1024)
		}
		t.Logf("%s: %d bytes, %d compressed", name, raw, gz)
	}
	// Scripts (batch W14, tighter than plan § 2.5): 22 KiB compressed for the admin (15 until
	// batch 133, which adds the modal picker, the command palette and the rewards editor; 20
	// until batch UN2, which adds the framing of a workshop unit; 21 until the admin became
	// bilingual, each text of the script now existing in English and in French), almost
	// nothing for the public site, none for the in-game pages; and no other embedded script. What
	// only some pages of the admin use is in files of its own, fetched by admin.js when needed.
	for name, budget := range map[string]int{"js/admin.js": 22 << 10, "js/json-editor.js": 2 << 10, "js/workshop.js": 7 << 10, "js/public.js": 3 << 10} {
		raw, gz := a.Size(name)
		if gz == 0 || gz > budget {
			t.Errorf("%s: %d compressed bytes (budget %d)", name, gz, budget)
		}
		t.Logf("%s: %d bytes, %d compressed", name, raw, gz)
	}
	scripts, fonts := 0, 0
	for _, p := range a.Paths() {
		switch {
		case strings.HasSuffix(p, ".js"):
			scripts++
		case strings.HasSuffix(p, ".woff2"):
			fonts += len(a.files[p].body)
		}
	}
	if scripts != 4 {
		t.Errorf("%d embedded script(s), want 4 (admin.js, json-editor.js, workshop.js, public.js)", scripts)
	}
	// Fonts: about 360 KiB, served once (one-year cache). 380 KiB since the public redesign,
	// which adds the display face of the public site (Cormorant Garamond, three Latin faces,
	// 68 KiB); 330 KiB before.
	if fonts == 0 || fonts > 380<<10 {
		t.Errorf("fonts: %d bytes (budget 380 KiB)", fonts)
	}
	t.Logf("fonts: %d bytes", fonts)
	// The filters of the audit log have a field named "action": in the script, form.action is that
	// field, not the address of the form.
	if js, err := staticFS.ReadFile("static/js/admin.js"); err != nil || strings.Contains(string(js), "= form.action") {
		t.Errorf("admin.js: form.action read as an address (%v)", err)
	}
	// The in-game pages load no script.
	if game, err := templatesFS.ReadFile("templates/layouts/game.html"); err != nil || strings.Contains(string(game), "<script") {
		t.Errorf("game page template: script present, or unreadable template (%v)", err)
	}
	// The fonts of the sheets point to fingerprinted resources that exist.
	for _, sheet := range []string{"admin.css", "public.css"} {
		css := string(a.files[a.URL(sheet)].body)
		for _, m := range regexp.MustCompile(`url\((/static/[^)]+)\)`).FindAllStringSubmatch(css, -1) {
			if strings.HasPrefix(m[1], "/static/art/") {
				continue // game images: served at run time if they exist
			}
			if !a.Has(m[1]) {
				t.Errorf("%s: %s not found", sheet, m[1])
			}
		}
		if regexp.MustCompile(`url\(/static/fonts/[a-z0-9-]+\.woff2\)`).MatchString(css) {
			t.Errorf("%s: font without a fingerprint", sheet)
		}
	}
	// The display face stays out of the in-game sheet; the admin loads one of its files, for the
	// page title (admin-fonts.css).
	if strings.Contains(string(a.files[a.URL("game.css")].body), "Cormorant") {
		t.Error("game.css: declares the display face")
	}
	if n := strings.Count(string(a.files[a.URL("admin.css")].body), "/cormorant-garamond"); n != 1 {
		t.Errorf("admin.css: %d Cormorant files, expected 1", n)
	}
}

func TestAssetsServe(t *testing.T) {
	e := newEngine(t)
	a := e.Assets()
	u := a.URL("admin.css")
	r := httptest.NewRequest(http.MethodGet, u, nil)
	r.Header.Set("Accept-Encoding", "gzip, br")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") ||
		w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("asset: %d %v", w.Code, w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !bytes.Contains(body, []byte("--bf-navy-800")) {
		t.Fatal("content")
	}
	etag := w.Header().Get("ETag")
	r = httptest.NewRequest(http.MethodGet, u, nil)
	r.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match: %d", w.Code)
	}
	w = httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/static/unknown.css", nil))
	if w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	w = httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest(http.MethodPost, u, nil))
	if w.Code != 405 {
		t.Fatalf("POST: %d", w.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := http.Header{}
	SetSecurityHeaders(h, SpaceAdmin, HeaderOptions{HTTPS: true})
	if h.Get("Content-Security-Policy") != CSPAdmin || h.Get("X-Frame-Options") != "DENY" || h.Get("Cache-Control") != "no-store" ||
		h.Get("Strict-Transport-Security") == "" || h.Get("X-Robots-Tag") != "noindex, nofollow" || h.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("admin: %v", h)
	}
	h = http.Header{}
	SetSecurityHeaders(h, SpaceGame, HeaderOptions{HTTPS: true})
	if strings.Contains(h.Get("Content-Security-Policy"), "script-src") || h.Get("Strict-Transport-Security") != "" ||
		h.Get("Cache-Control") != "no-cache" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("game: %v", h)
	}
	h = http.Header{}
	SetSecurityHeaders(h, SpacePublic, HeaderOptions{})
	if h.Get("X-Robots-Tag") != "noindex" || h.Get("Cache-Control") != "public, max-age=60" || h.Get("Strict-Transport-Security") != "" {
		t.Fatalf("public: %v", h)
	}
	for _, csp := range []string{CSPAdmin, CSPPublic, CSPGame, CSPPreview} {
		if !strings.HasPrefix(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") || strings.Contains(csp, "http") {
			t.Errorf("CSP: %s", csp)
		}
	}
}

func TestCatalogsSameKeys(t *testing.T) {
	c := DefaultCatalog()
	en, fr := c.Keys("en"), c.Keys("fr")
	slices.Sort(en)
	slices.Sort(fr)
	if !slices.Equal(en, fr) {
		t.Fatalf("different keys:\nen %v\nfr %v", en, fr)
	}
	if T("fr", "nav.home") != "Accueil" || T("de", "nav.home") != "Home" || T("en", "unknown") != "unknown" {
		t.Fatal("fallback")
	}
	if T("en", "hero.players", "1,234") != "1,234 summoners registered" {
		t.Fatal("formatting")
	}
	if PickLang("FR", "en") != "fr" || PickLang("de", "en") != "en" || PickLang("", "fr") != "fr" {
		t.Fatal("PickLang")
	}
}

// Both catalogs give each key the same values (%s, %d): a translation neither loses nor
// adds a value set by the code.
func TestCatalogsSameVerbs(t *testing.T) {
	c := DefaultCatalog()
	verbs := regexp.MustCompile(`%(\[\d+\])?[a-z%]`)
	count := func(s string) map[string]int {
		m := map[string]int{}
		for _, v := range verbs.FindAllString(s, -1) {
			m[regexp.MustCompile(`\[\d+\]`).ReplaceAllString(v, "")]++
		}
		return m
	}
	for _, k := range c.Keys("en") {
		en, fr := count(c.msgs["en"][k]), count(c.msgs["fr"][k])
		if len(en) != len(fr) {
			t.Errorf("%s: %v in English, %v in French", k, en, fr)
			continue
		}
		for v, n := range en {
			if fr[v] != n {
				t.Errorf("%s: %v in English, %v in French", k, en, fr)
				break
			}
		}
	}
}

func TestParts(t *testing.T) {
	c := DefaultCatalog()
	for _, tc := range []struct {
		lang, key string
		args      []string
		want      []Part
	}{
		// Values in their place, text around them.
		{"en", "game.hunter.week", []string{"Jan 11 – Jan 17", "Jan 18"}, []Part{{Text: "Survey week "}, {Text: "Jan 11 – Jan 17", Value: true},
			{Text: " (server time). Claim its rewards at the lobby from "}, {Text: "Jan 18", Value: true}, {Text: ", 00:00 server time."}}},
		{"fr", "game.foot.friend_id", []string{"42"}, []Part{{Text: "ID d'ami "}, {Text: "42", Value: true}}},
		// Value at the end of the text, empty: kept (the template writes its own).
		{"en", "account.password.rule", []string{""}, []Part{{Text: "8-32 characters, no spaces or "}, {Text: "", Value: true}}},
		// Without values: the whole text; a language without the key: English; an unknown key:
		// itself.
		{"fr", "game.contact.details", nil, []Part{{Text: "Vos informations"}}},
		{"de", "game.foot.friend_id", []string{"7"}, []Part{{Text: "Friend ID "}, {Text: "7", Value: true}}},
		{"en", "unknown", nil, []Part{{Text: "unknown"}}},
	} {
		if got := c.Parts(tc.lang, tc.key, tc.args...); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s: %+v", tc.lang, tc.key, got)
		}
	}
	// A language that puts the values in another order (%[2]s); a value that contains %.
	c2 := &Catalog{msgs: map[string]map[string]string{"en": {"k": "%[2]s, then %[1]s"}}}
	if got := c2.Parts("en", "k", "a%d", "b"); !slices.Equal(got, []Part{{Text: "b", Value: true}, {Text: ", then "}, {Text: "a%d", Value: true}}) {
		t.Errorf("order: %+v", got)
	}
}

func TestFormat(t *testing.T) {
	useZone(t, time.UTC) // empty TZ: the server time is UTC
	if Number("fr", int64(1234567)) != "1 234 567" || Number("en", 1234567) != "1,234,567" || Number("en", -1000) != "−1,000" {
		t.Fatalf("Number: %q %q", Number("fr", int64(1234567)), Number("en", 1234567))
	}
	if !strings.Contains(string(DateTime("fr", int64(1_800_000_000))), `datetime="2027-01-15T08:00:00Z"`) ||
		!strings.Contains(string(DateTime("fr", int64(1_800_000_000))), "15/01/2027 08:00 UTC") {
		t.Fatalf("DateTime: %s", DateTime("fr", int64(1_800_000_000)))
	}
	if DateTime("fr", int64(0)) != "—" {
		t.Fatal("zero date")
	}
	if Percent("fr", 41.25) != "41,2 %" && Percent("fr", 41.25) != "41,3 %" {
		t.Fatalf("Percent: %q", Percent("fr", 41.25))
	}
	if !strings.Contains(string(Stars(5)), `aria-label="5 ★"`) || !strings.Contains(string(Element("fr", "fire")), "Feu") {
		t.Fatal("rarity, element")
	}
}

// A rendered page: no external resource (every address is relative, /static/…, an anchor or
// bfcall:), in the three spaces.
func TestRenderNoExternalResources(t *testing.T) {
	e := newEngine(t)
	pages := fstest.MapFS{
		"admin.html":  {Data: []byte(`{{template "layout/admin" .}}{{define "content"}}<p>{{icon "users"}} admin</p>{{end}}`)},
		"public.html": {Data: []byte(`{{template "layout/public" .}}{{define "content"}}<p>public</p>{{end}}`)},
		"game.html":   {Data: []byte(`{{template "layout/game" .}}{{define "content"}}<p>game {{.Data}}</p>{{end}}`)},
		"bare.html":   {Data: []byte(`{{template "layout/bare" .}}{{define "content"}}<p>bare</p>{{end}}`)},
		"broken.html": {Data: []byte(`{{template "layout/bare" .}}{{define "content"}}{{.Data.Missing.Field}}{{end}}`)},
		"_part.html":  {Data: []byte(`{{define "part"}}shared{{end}}`)},
		"uses.html":   {Data: []byte(`{{template "part"}}`)},
	}
	if err := e.AddPages("t", pages, ""); err != nil {
		t.Fatal(err)
	}
	attr := regexp.MustCompile(`(?:href|src|action)="([^"]*)"`)
	shells := map[string]any{
		"t/admin":  &AdminShell{Nav: []NavGroup{{Items: []NavItem{{Label: "X", Href: "/x", Icon: "users"}}}}, Login: "sam", Name: "Sam", Role: "owner", RoleLabel: "Owner"},
		"t/public": &PublicShell{Nav: []NavItem{{Label: "Home", Href: "/"}}, Langs: []LangLink{{Lang: "fr", Label: "Français", Href: "/?lang=fr"}}},
		"t/game":   nil,
		"t/bare":   nil,
	}
	for name, shell := range shells {
		w := httptest.NewRecorder()
		p := &Page{Lang: "fr", Title: "Title <x>", Shell: shell, Data: "<b>x</b>", CSRF: "tok"}
		if err := e.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, name, p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		body := w.Body.String()
		if strings.Contains(body, "<b>x</b>") || strings.Contains(body, "Title <x>") {
			t.Errorf("%s: data not escaped", name)
		}
		for _, m := range attr.FindAllStringSubmatch(body, -1) {
			u := m[1]
			if !(strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//")) && !strings.HasPrefix(u, "#") && u != "bfcall://closewebview" &&
				!strings.HasPrefix(u, "?") {
				t.Errorf("%s: external resource or link %q", name, u)
			}
		}
		if strings.Contains(body, "style=\"") || strings.Contains(body, "<style") || regexp.MustCompile(`<script>`).MatchString(body) {
			t.Errorf("%s: inline style or script", name)
		}
	}
	// Rendering error: minimal 500 page, nothing of the half-rendered page.
	w := httptest.NewRecorder()
	if err := e.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, "t/broken", &Page{Lang: "fr", RequestID: "r1"}); err == nil {
		t.Fatal("rendering error not reported")
	}
	if w.Code != 500 || !strings.Contains(w.Body.String(), "r1") || strings.Contains(w.Body.String(), "login-card") {
		t.Fatalf("page 500: %d %s", w.Code, w.Body.String())
	}
	// Common fragments of a module (_*.html).
	w = httptest.NewRecorder()
	_ = e.Render(w, httptest.NewRequest(http.MethodGet, "/", nil), 200, "t/uses", &Page{})
	if !strings.Contains(w.Body.String(), "shared") || e.HasPage("t/_part") {
		t.Fatalf("shared fragment: %q", w.Body.String())
	}
	// Unknown page.
	if err := e.Render(httptest.NewRecorder(), nil, 200, "t/missing", &Page{}); err == nil {
		t.Fatal("unknown page")
	}
}

func TestIcons(t *testing.T) {
	e := newEngine(t)
	if len(e.IconNames()) < 60 {
		t.Fatalf("%d icons", len(e.IconNames()))
	}
	got := string(e.icon("users"))
	if !strings.HasPrefix(got, `<svg class="icon"`) || !strings.Contains(got, `aria-hidden="true"`) {
		t.Fatalf("icon: %s", got)
	}
	if e.icon("unknown") != "" {
		t.Fatal("unknown icon")
	}
}

// fakeFinder is a content where only some images exist.
type fakeFinder map[string]string

func (f fakeFinder) Find(rel string) (string, bool) { p, ok := f[rel]; return p, ok }

func TestArt(t *testing.T) {
	var none *Art
	if none.Class() != "" || none.Has("base2") {
		t.Fatal("without images")
	}
	a := NewArt(fakeFinder{"common/base2.jpg": "/x/base2.jpg", "common/attribute_mark.png": "/x/a.png"}, quiet)
	if a.Class() != "art art-base2 art-elements" || !a.Has("base2") || a.Has("plate") {
		t.Fatalf("classes: %q", a.Class())
	}
	if !a.serveable("base2.jpg") || a.serveable("base2.png") || a.serveable("plate.png") || a.serveable("../x.jpg") {
		t.Fatal("images served")
	}
	// The images of the public redesign: keys with a dash, extensions of their file.
	b := NewArt(fakeFinder{"gacha/magic_circle_n.png": "/x/n.png", "dungeon/dungeon_battle_80055.jpg": "/x/s.jpg",
		"gacha/gacha_rare_door.png": "/x/d.png"}, quiet)
	if b.Class() != "art art-circle-n art-door-rare art-stage" || !b.serveable("circle-n.png") || !b.serveable("stage.jpg") ||
		b.serveable("circle.png") || b.serveable("stage.png") {
		t.Fatalf("redesign images: %q", b.Class())
	}
	keys := map[string]bool{}
	for _, it := range artInventory {
		if keys[it.key] {
			t.Errorf("art key %q listed twice", it.key)
		}
		keys[it.key] = true
	}
	for _, k := range []string{"stage", "circle", "circle-n", "door", "door-rare", "gem", "star"} {
		if !keys[k] {
			t.Errorf("art key %q missing", k)
		}
	}
	// Every key is used by a sheet (html.art-<key> or /static/art/<key>.).
	var sheets strings.Builder
	files, _ := fs.Glob(staticFS, "static/css/*.css")
	for _, f := range files {
		body, _ := fs.ReadFile(staticFS, f)
		sheets.Write(body)
	}
	for _, it := range artInventory {
		if !strings.Contains(sheets.String(), "/static/art/"+it.key+".") {
			t.Errorf("art key %q: no sheet uses it", it.key)
		}
	}
	// Keys no sheet uses any more since the public redesign of December 2026: not read at startup.
	for _, k := range []string{"base", "panel", "separator", "caption-notice", "caption-credit", "caption-terms", "btn-red", "btn-red-pressed"} {
		if keys[k] {
			t.Errorf("art key %q is no longer used by any sheet", k)
		}
	}
}

func TestClientAddr(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	req := func(remote, fwd, proto string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		if fwd != "" {
			r.Header.Set("X-Forwarded-For", fwd)
		}
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		return r
	}
	for _, c := range []struct {
		remote, fwd, proto string
		ip                 string
		https              bool
	}{
		{"203.0.113.5:1234", "198.51.100.1", "https", "203.0.113.5", false}, // untrusted peer: headers ignored
		{"10.1.2.3:1234", "198.51.100.1", "https", "198.51.100.1", true},    // trusted proxy
		{"10.1.2.3:1234", "198.51.100.1, 10.9.9.9", "http", "198.51.100.1", false},
		{"10.1.2.3:1234", "not-an-address", "", "10.1.2.3", false},
		{"[::ffff:10.1.2.3]:1234", "192.0.2.4", "", "192.0.2.4", false},
	} {
		ip, https := ClientAddr(req(c.remote, c.fwd, c.proto), trusted)
		if ip != c.ip || https != c.https {
			t.Errorf("%s %q %q: %s %v, want %s %v", c.remote, c.fwd, c.proto, ip, https, c.ip, c.https)
		}
	}
}

// RateKey: an IPv4 address is its own key; an IPv6 address counts for its /64.
func TestRateKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.7":            "192.0.2.7",
		"::ffff:192.0.2.7":     "192.0.2.7",
		"2001:db8:1:2::1":      "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::9": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":      "2001:db8:1:3::/64",
		"fe80::1%eth0":         "fe80::/64",
		"not an address":       "not an address",
	} {
		if got := RateKey(in); got != want {
			t.Errorf("RateKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// French typography of the public site's texts: a no-break space (U+00A0 before ":", U+202F
// before ";", "?", "!", "»" and after "«"), never a breakable one, so that a mark never starts a
// line. The texts shown inside the game (in-game pages, Account page, shop: keys "game.",
// "account." and "shop.") keep ordinary spaces: the game's WebView draws them, and a change the
// client can see is checked on the emulator first.
func TestFrenchSpacing(t *testing.T) {
	c := DefaultCatalog()
	for _, k := range c.Keys("fr") {
		if strings.HasPrefix(k, "game.") || strings.HasPrefix(k, "account.") || strings.HasPrefix(k, "shop.") {
			continue
		}
		if bad := BreakableFrenchSpace(T("fr", k)); bad != "" {
			t.Errorf("fr %s: breakable space around %q: %q", k, bad, T("fr", k))
		}
	}
	for s, want := range map[string]string{"Tri\u00a0:": "", "Tri :": ":", "Nouveau ici ?": "?", "« Bazar »": "«", "a\u202f; b": "", "http://x": ""} {
		if got := BreakableFrenchSpace(s); got != want {
			t.Errorf("BreakableFrenchSpace(%q) = %q, want %q", s, got, want)
		}
	}
}
