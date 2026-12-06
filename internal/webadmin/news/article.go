package news

// Rendering of an announcement (Q17: restricted Markdown, rendered safely by the server),
// the stylesheet of the data: page drawn from the design tokens, and the drafts shown in
// the preview.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"bfserver/internal/overlay"
	"bfserver/internal/web"
)

// ArticleHTML returns the <article> fragment of an announcement written in the admin (html
// field of posts.json): its title, the day it starts and its body in restricted Markdown,
// rendered as safe HTML. The data: page of NoticeInfo shows it as is; the in-game page
// recognizes it (ArticleBody) and takes only its body.
func ArticleHTML(title, start, body string) string {
	date := start[:min(10, len(start))]
	return "<article><h2>" + template.HTMLEscapeString(title) + "</h2><p class=\"date\">" +
		template.HTMLEscapeString(date) + "</p>" + strings.TrimRight(string(web.Markdown(body)), "\n") + "</article>"
}

// ArticleBody returns the body to show in the in-game page (its template already displays
// the title and the date) when html is exactly the fragment the admin writes for this
// announcement; false otherwise (HTML written by hand or by another tool: the page shows it
// as is, as before this batch).
func ArticleBody(title, start, body, html string) (template.HTML, bool) {
	if html == "" || html != ArticleHTML(title, start, body) {
		return "", false
	}
	return web.Markdown(body), true
}

// ---- Stylesheet of the data: page --------------------------------------------------------

var tokenRe = regexp.MustCompile(`--(bf-[a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{3,8})\s*;`)

// pageCSSTokens are the tokens the stylesheet uses.
var pageCSSTokens = []string{"bf-night-900", "bf-navy-800", "bf-navy-700", "bf-ink-50", "bf-ink-200", "bf-ink-400",
	"bf-gold-300", "bf-gold-700", "bf-gold-900", "bf-blue-300"}

// memWriter is a response kept in memory (reading the engine's stylesheet).
type memWriter struct {
	h    http.Header
	code int
	b    bytes.Buffer
}

func (w *memWriter) Header() http.Header         { return w.h }
func (w *memWriter) Write(p []byte) (int, error) { return w.b.Write(p) }
func (w *memWriter) WriteHeader(code int)        { w.code = code }

// designTokens returns the colors of tokens.css, read from the engine's game.css stylesheet
// (which starts with the tokens): no color is born here.
func designTokens(eng *web.Engine) (map[string]string, error) {
	if eng == nil {
		return nil, fmt.Errorf("no engine")
	}
	assets := eng.Assets()
	if assets == nil {
		return nil, fmt.Errorf("no assets")
	}
	u := assets.URL("game.css")
	if u == "" {
		return nil, fmt.Errorf("game.css stylesheet missing")
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	w := &memWriter{h: http.Header{}, code: http.StatusOK}
	assets.ServeHTTP(w, req)
	if w.code != http.StatusOK {
		return nil, fmt.Errorf("game.css stylesheet: %d", w.code)
	}
	out := map[string]string{}
	for _, m := range tokenRe.FindAllStringSubmatch(w.b.String(), -1) {
		if _, seen := out[m[1]]; !seen {
			out[m[1]] = strings.ToLower(m[2])
		}
	}
	return out, nil
}

// PageCSS returns the stylesheet of the data: page (page.css of posts.json), drawn from the
// design tokens: night background, navy panels with gold borders, gold titles, blue links,
// like the in-game page; no font to load (a data: page loads nothing).
func PageCSS(eng *web.Engine) (string, error) {
	t, err := designTokens(eng)
	if err != nil {
		return "", err
	}
	for _, k := range pageCSSTokens {
		if t[k] == "" {
			return "", fmt.Errorf("token --%s missing from tokens.css", k)
		}
	}
	css := "html{background:" + t["bf-night-900"] + "}" +
		"body{margin:0;padding:12px 12px 24px;color:" + t["bf-ink-50"] +
		";font:15px/1.55 system-ui,-apple-system,\"Segoe UI\",Roboto,sans-serif;overflow-wrap:anywhere}" +
		"article{margin:0 0 14px;padding:12px 14px;background:" + t["bf-navy-800"] + ";border:1px solid " +
		t["bf-gold-700"] + ";border-radius:10px}" +
		"h2{margin:0 0 2px;font-size:18px;line-height:1.3;color:" + t["bf-gold-300"] + "}" +
		"h3,h4{margin:12px 0 4px;font-size:16px;color:" + t["bf-gold-300"] + "}" +
		".date{margin:0 0 10px;font-size:12px;color:" + t["bf-ink-400"] + "}" +
		"p{margin:0 0 8px}ul,ol{margin:0 0 8px;padding-left:22px}li{margin:2px 0}" +
		"a{color:" + t["bf-blue-300"] + "}" +
		"blockquote{margin:0 0 8px;padding:2px 0 2px 10px;border-left:3px solid " + t["bf-gold-900"] + ";color:" + t["bf-ink-200"] + "}" +
		"code{font:13px ui-monospace,monospace;background:" + t["bf-navy-700"] + ";padding:1px 4px;border-radius:4px}" +
		"hr{border:0;border-top:1px solid " + t["bf-gold-900"] + ";margin:12px 0}" +
		".empty{margin:40px 0;text-align:center;color:" + t["bf-ink-200"] + "}"
	return css, nil
}

// dataPageHTML returns the HTML of a data:text/html URL (percent-encoded by the forge).
func dataPageHTML(u string) (string, error) {
	const prefix = "data:text/html;charset=utf-8,"
	rest, ok := strings.CutPrefix(u, prefix)
	if !ok {
		return "", fmt.Errorf("unexpected data: URL")
	}
	return url.PathUnescape(rest)
}

// cspDataPage applies to the data: page shown in the preview: its stylesheet is inline (as
// in the game), no script, no form, isolated document (sandbox).
const cspDataPage = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'none'; " +
	"frame-ancestors 'self'; base-uri 'none'; sandbox"

// ---- Preview drafts ----------------------------------------------------------------------

// draftTTL: a preview draft lives 30 minutes; at most maxDrafts in memory.
const (
	draftTTL  = 30 * time.Minute
	maxDrafts = 64
)

// draft is the proposed file and the instant shown.
type draft struct {
	account int64
	created time.Time
	when    int64
	file    *overlay.NewsFile
}

type drafts struct {
	mu  sync.Mutex
	m   map[string]*draft
	now func() time.Time
}

func newDrafts(now func() time.Time) *drafts { return &drafts{m: map[string]*draft{}, now: now} }

// put keeps d and returns its token.
func (d *drafts) put(x *draft) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	x.created = now
	var oldest string
	for k, v := range d.m {
		if now.Sub(v.created) > draftTTL {
			delete(d.m, k)
			continue
		}
		if oldest == "" || v.created.Before(d.m[oldest].created) {
			oldest = k
		}
	}
	if len(d.m) >= maxDrafts && oldest != "" {
		delete(d.m, oldest)
	}
	d.m[tok] = x
	return tok
}

// get returns the draft tok of the account account, if it is still alive.
func (d *drafts) get(tok string, account int64) (*draft, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	x, ok := d.m[tok]
	if !ok || x.account != account || d.now().Sub(x.created) > draftTTL {
		return nil, false
	}
	return x, true
}
