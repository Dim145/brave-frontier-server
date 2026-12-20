package publicsite

// What the page shows: the state of the site, what it serves, its caches, the free pages and
// the preview. Everything is read in one go: one query for the texts in the database, and
// the world the site already holds in memory.

import (
	"context"
	"html"
	"html/template"
	"math"
	"regexp"
	"sort"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
)

// gateRow is a gate the site does not show, and why.
type gateRow struct {
	ID    int32
	Title string
	Why   string
	Until int64 // its next opening; 0: none known
}

// openLang is a public page in one language.
type openLang struct {
	Lang string
	Name string // "English", "French", inside a sentence
	Path string // path on the site, language included
	Href string // absolute address; "": unknown (BF_WEB_BASE_URL empty, or site disabled)
}

// openLink is a public page to open.
type openLink struct {
	Label i18n.Msg
	Path  string
	Langs []openLang
}

// pageLang is a free page in one language.
type pageLang struct {
	Lang     string
	Name     string
	Title    string
	Stored   bool // a text in the database
	Exists   bool // a text in this language (database or default text)
	EditHref string
}

// pageRow is a page served under /p/.
type pageRow struct {
	Slug  string
	Fixed bool // the page has a default text
	Langs []pageLang
	Open  []openLang
}

// previewLang is the site texts in one language, as the visitor reads them.
type previewLang struct {
	Lang       string
	Name       string
	SiteName   string
	Tagline    string
	HeroTitle  string
	HeroBody   template.HTML
	HowTitle   string
	HowBody    template.HTML
	Discord    string
	Source     string
	Disclaimer string
}

type view struct {
	CanWrite bool
	NoDB     bool

	// State.
	Enabled        bool // BF_WEB_PUBLIC
	Running        bool // the site responds
	Lang           string
	LangName       string
	BaseURL        string
	Proxies        []string
	Indexing       bool
	IndexingForced bool
	// Bounty reports that the bounties page is active; BountyAuto: its automatic section.
	Bounty     bool
	BountyAuto bool

	// What the site shows and its caches (site in service only).
	Over       *webpublic.Overview
	Visible    int
	Featured   int
	Rail       int
	Rotating   int
	Hidden     []gateRow
	BattleSize string
	BattleMax  string
	SmallSize  string
	SmallMax   string

	Settings []setting
	Errors   []fieldErr
	Draft    bool // the preview shows values not yet saved

	Pages   []pageRow
	Links   []openLink
	Preview []previewLang
}

// ErrCount returns the number of form errors.
func (v view) ErrCount() int { return len(v.Errors) }

// mib returns a size in MiB, to one decimal, in lang.
func mib(lang string, n int) string {
	tenths := int(math.Round(float64(n) * 10 / (1 << 20)))
	return tr.T(lang, "%d.%d MiB", tenths/10, tenths%10)
}

// hiddenWhy returns why the site does not show this gate (catalog.GateState.Visible), in
// lang.
func hiddenWhy(lang string, st catalog.GateState) (why string, until int64) {
	if st.Tutorial {
		return tr.T(lang, "tutorial gate: the game removes it from the rail once the tutorial is over"), 0
	}
	if st.Closed {
		if st.Message != "" {
			return tr.T(lang, "closed by a rules.json window (\"%s\")", st.Message), st.Reopens
		}
		return tr.T(lang, "closed by a rules.json window"), st.Reopens
	}
	return tr.T(lang, "neither on the rail nor rotating: opened only by a ticket or a campaign"), 0
}

// hrefRe matches an internal link in a rendered text.
var hrefRe = regexp.MustCompile(` href="(/[^"]*)"`)

// rendered returns an editable text rendered (restricted Markdown), as on the site. Its
// internal links ("/p/guide") lead nowhere in the admin: they take the site's public
// address, in the text's language, or lose their target when it is unknown.
func (m *module) rendered(src, lang string, running bool) template.HTML {
	out := string(web.Markdown(src))
	return template.HTML(hrefRe.ReplaceAllStringFunc(out, func(match string) string {
		if !running || m.cfg.BaseURL == "" {
			return ""
		}
		path := html.UnescapeString(match[len(` href="`) : len(match)-1])
		if strings.HasPrefix(path, "//") {
			return ""
		}
		if lang != m.cfg.Lang && !strings.Contains(path, "lang=") {
			frag := ""
			if i := strings.IndexByte(path, '#'); i >= 0 {
				path, frag = path[:i], path[i:]
			}
			sep := "?"
			if strings.Contains(path, "?") {
				sep = "&"
			}
			path += sep + "lang=" + lang + frag
		}
		return ` href="` + template.HTMLEscapeString(m.cfg.BaseURL+path) + `" rel="noopener noreferrer"`
	}))
}

// open returns the path path in each language of the site; names in lang.
func (m *module) open(lang, path string, running bool) []openLang {
	out := make([]openLang, 0, len(web.Langs))
	for _, l := range web.Langs {
		p := path
		if l != m.cfg.Lang {
			p += "?lang=" + l
		}
		o := openLang{Lang: l, Name: langWord(lang, l), Path: p}
		if running && m.cfg.BaseURL != "" {
			o.Href = m.cfg.BaseURL + p
		}
		out = append(out, o)
	}
	return out
}

func (m *module) view(ctx context.Context, c *webadmin.Ctx, st storedSet, settings []setting) view {
	v := view{CanWrite: canWrite(c) && m.cfg.DB != nil, NoDB: m.cfg.DB == nil, Enabled: m.cfg.Enabled, Lang: m.cfg.Lang,
		LangName: langWord(c.Lang, m.cfg.Lang), BaseURL: m.cfg.BaseURL, Settings: settings}
	for _, p := range m.cfg.TrustedProxies {
		v.Proxies = append(v.Proxies, p.String())
	}
	on := func(key string) bool {
		_, body, _, _ := st.effective(key, m.cfg.Lang)
		return strings.TrimSpace(body) == "true"
	}
	v.Indexing, v.Bounty, v.BountyAuto = on(keyIndexing), on(keyBounty), on(keyBountyAuto)

	if site := m.site(); site != nil {
		o := site.Overview(ctx)
		v.Running, v.Over = true, &o
		v.Indexing, v.IndexingForced = o.Indexing, o.IndexingForced
		v.BattleSize, v.BattleMax = mib(c.Lang, o.BattleBytes), mib(c.Lang, o.BattleMax)
		v.SmallSize, v.SmallMax = mib(c.Lang, o.SmallBytes), mib(c.Lang, o.SmallMax)
		for _, g := range o.Gates {
			switch {
			case !g.State.Visible():
				why, until := hiddenWhy(c.Lang, g.State)
				v.Hidden = append(v.Hidden, gateRow{ID: g.ID, Title: g.Title, Why: why, Until: until})
				continue
			case g.State.Featured:
				v.Featured++
			case g.State.Rotating:
				v.Rotating++
			default:
				v.Rail++
			}
			v.Visible++
		}
	}

	// The public pages to open.
	for _, l := range []struct {
		label i18n.Msg
		path  string
	}{
		{tr.N("Home"), "/"}, {tr.N("This week"), "/week"}, {tr.N("Calendar"), "/calendar"}, {tr.N("Gates"), "/gates"},
		{tr.N("Units"), "/units"}, {tr.N("News"), "/news"}, {tr.N("Server status"), "/status"}, {tr.N("Bounties"), "/bounty"},
	} {
		if l.path == "/bounty" && !v.Bounty {
			continue // disabled: the page does not exist
		}
		v.Links = append(v.Links, openLink{Label: l.label, Path: l.path, Langs: m.open(c.Lang, l.path, v.Running)})
	}

	// The free pages: those that have a default text, then those in the database.
	keys := make([]string, 0, len(st))
	for k := range st {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, slug := range webpublic.PageSlugs(keys) {
		key := "page." + slug
		row := pageRow{Slug: slug, Open: m.open(c.Lang, "/p/"+slug, v.Running)}
		for _, lang := range news.Langs {
			title, body, stored, _ := st.effective(key, lang)
			_, _, def := news.DefaultText(key, lang)
			row.Fixed = row.Fixed || def
			row.Langs = append(row.Langs, pageLang{Lang: lang, Name: langWord(c.Lang, lang), Title: title, Stored: stored,
				Exists: stored || (def && strings.TrimSpace(body) != ""), EditHref: "/pages/" + key + "?lang=" + lang})
		}
		v.Pages = append(v.Pages, row)
	}

	// The preview: the form texts (in service, or typed), by language.
	cells := map[string]*cell{}
	for _, s := range settings {
		for _, cl := range s.Cells {
			cells[cl.Name] = cl
			v.Draft = v.Draft || cl.Draft
		}
	}
	get := func(key, lang string) (string, string) {
		if cl := cells[key+"@"+lang]; cl != nil {
			return cl.Title, cl.Body
		}
		return "", ""
	}
	link := func(key, lang string) string {
		_, u := get(key, lang)
		if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			return u
		}
		return ""
	}
	for _, lang := range news.Langs {
		p := previewLang{Lang: lang, Name: langName(c.Lang, lang), Discord: link("site.discord_url", lang), Source: link("site.source_url", lang)}
		_, p.SiteName = get("site.name", lang)
		_, p.Tagline = get("site.tagline", lang)
		var hero, how string
		p.HeroTitle, hero = get("home.hero", lang)
		p.HowTitle, how = get("home.howto", lang)
		p.HeroBody, p.HowBody = m.rendered(hero, lang, v.Running), m.rendered(how, lang, v.Running)
		_, p.Disclaimer = get("footer.disclaimer", lang)
		v.Preview = append(v.Preview, p)
	}
	return v
}
