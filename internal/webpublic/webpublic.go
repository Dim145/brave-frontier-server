// Package webpublic serves the public site (Go extension X4, batch W12, docs/web/public-site.md)
// on the game port, at the root: read-only, without account or cookie, bilingual (English by
// default, BF_WEB_LANG; ?lang=fr), not indexed by default, usable without JavaScript.
//
//	/                 home: large visual, this week in brief, announcements, how to play
//	/week             this week: featured gates and event, Vortex, rollovers, what comes next
//	/calendar         past and upcoming weeks, the other clocks of the game
//	/gates            all gates, by state
//	/gates/{id}       a gate: each unit and its chance
//	/units            the units: search, facets and their counts, sort, table view
//	/units/compare    two to four units side by side (batch 132)
//	/missions/{id}    a mission: captures and first-clear rewards (batch 132b)
//	/units/{id}       a unit: stats, skills, evolution line, where to get it now
//	/news             the game's announcements
//	/status           the server state (counters cached 30 s)
//	/p/{page}         free pages (editable texts)
//	/bounty           bounties: what the server is missing (bounty.go); the page and
//	                  its lists /bounty/lists/{avis}.txt exist only if the admin
//	                  enables it
//	/robots.txt       Disallow: / as long as indexing is not allowed
//	/img/unit/…       unit thumbnails and artwork, read from the content;
//	                  battle animation composed on demand (battle.go)
//	/static/…         embedded resources
//
// Only these paths are taken: any other keeps the C++ server's routing (drogon's 404).
// BF_WEB_PUBLIC=false disables everything. The data come from the in-memory catalog
// (internal/catalog): no page reads the database; the state counters and the editable texts
// are reloaded at most every 30 s.
package webpublic

import (
	"context"
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/bounty"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/web"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Status is the server state shown by /status and the home page.
type Status struct {
	Players    int64 // registered players; -1: unknown
	Sessions   int   // open game sessions
	StartedAt  int64
	NextDaily  int64 // next daily rollover (midnight, server time zone)
	NextWeekly int64 // next weekly rollover (Monday midnight, server time zone)
	Active24h  int64 // players active over 24 h; -1: unknown
}

// Post is a visible game announcement.
type Post struct {
	ID    int32
	Title string
	Start int64         // Unix seconds; 0: unknown
	Body  template.HTML // safe body: rendered restricted Markdown, or escaped text

	// The French version, for the French pages; without a title there is none.
	TitleFR string
	BodyFR  template.HTML
}

// in returns the title and the body for a page in lang, and their language.
func (p Post) in(lang string) (string, template.HTML, string) {
	if lang == "fr" && p.TitleFR != "" {
		return p.TitleFR, p.BodyFR, "fr"
	}
	return p.Title, p.Body, "en"
}

// Config is what the site reads from the server.
type Config struct {
	Engine *web.Engine
	// Lang is BF_WEB_LANG, the default language (en, fr).
	Lang string
	// Indexing: indexing by search engines allowed outright; otherwise the editable text
	// site.indexing decides (default: no).
	Indexing bool
	// BaseURL is BF_WEB_BASE_URL, the public address of the site (absolute hreflang links);
	// empty: relative links.
	BaseURL string
	// TrustedProxies is BF_WEB_TRUSTED_PROXIES, the proxies whose X-Forwarded-For and
	// X-Forwarded-Proto are read (per-address rate limiting, HSTS).
	TrustedProxies []netip.Prefix
	// Status returns the server figures (called at most every 30 s).
	Status func(ctx context.Context) Status
	// News returns the visible announcements, in the game's order.
	News func(now time.Time) []Post
	// Texts returns the editable texts in the database (web_content), in one go; called at most
	// every 30 s. nil: default texts.
	Texts func(ctx context.Context) ([]StoredText, error)
	// DefaultText returns the default text of a key (nil: the site's i18n catalog).
	DefaultText func(key, lang string) (title, body string, ok bool)
	// Catalog returns the catalog snapshot in service (catalog.Current); nil: empty catalog.
	Catalog func() *catalog.Snapshot
	// Images says where to find the game images (internal/content.Store); nil: no image,
	// everything rendered in CSS.
	Images web.ArtFinder
	// Bounties returns the bounties in the database (internal/bounty), in one go, in the order of
	// the page; called at most every 30 s, and only when the page is enabled. nil: no bounty.
	Bounties func(ctx context.Context) ([]bounty.Notice, error)
	// Gaps returns what the server itself knows of what it lacks (automatic section of the
	// bounties, gaps.go); called when the page is rendered, never for a page served from the
	// cache. nil: the section does not exist.
	Gaps func() Gaps
	// PowerFile is BF_WEB_POWER_FILE, the file of the units' power rating (power.go), read once
	// by New. Empty, missing or malformed: nothing is displayed.
	PowerFile string
	// PowerSource, PowerSourceURL are BF_WEB_POWER_SOURCE and BF_WEB_POWER_SOURCE_URL, the source
	// of the rating, cited under it, with its link (http or https, validated at startup). Empty:
	// no source line; without a link: the source as text.
	PowerSource    string
	PowerSourceURL string
	Now            func() time.Time
	Log            *slog.Logger
}

// Site is the public site.
type Site struct {
	cfg    Config
	log    *slog.Logger
	pages  *limiter // pages: 10 requests per second, burst of 30
	media  *limiter // images: one page cites dozens of them
	cache  *renderCache
	images *images
	// battles: the composed battle animations (battle.go); small: the downscaled artwork
	// (artsmall.go). Both take the site's build turns.
	battles *battles
	small   *smallArts
	// warmKick wakes the warm-up of the home page's party (battle.go); startOnce and warmDone:
	// the warm-up runs once, warmDone closes when it stops.
	warmKick  chan struct{}
	startOnce sync.Once
	warmDone  chan struct{}
	empty     *catalog.Snapshot
	// power: the units' power rating (power.go); nil: none
	power *powerTable

	statusMu   sync.Mutex
	status     Status
	statusTime time.Time

	textsMu   sync.Mutex
	texts     *textSet
	textsTime time.Time

	bountyMu   sync.Mutex
	bounties   *bountySet
	bountyTime time.Time

	worldMu sync.Mutex
	cur     *world
}

// New prepares the site; a template error stops the startup.
func New(cfg Config) (*Site, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if !web.ValidLang(cfg.Lang) {
		cfg.Lang = web.Langs[0]
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	s := &Site{cfg: cfg, log: cfg.Log, pages: newLimiter(10, 30), media: newLimiter(60, 300),
		cache: newRenderCache(maxCached), images: newImages(cfg.Images), empty: catalog.Build(catalog.Sources{Now: cfg.Now})}
	s.cache.off = cfg.Engine != nil && cfg.Engine.Dev()
	if s.log == nil {
		s.log = slog.Default()
	}
	turns := make(chan struct{}, buildTurns())
	s.battles = newBattles(cfg.Images, s.log, turns)
	s.small = newSmallArts(s.images, s.log, turns)
	s.warmKick = make(chan struct{}, 1) // the party warm-up (battle.go)
	s.power = loadPower(cfg.PowerFile, s.log)
	sub, _ := fs.Sub(templatesFS, "templates")
	if err := cfg.Engine.AddPages("public", sub, "internal/webpublic/templates"); err != nil {
		return nil, err
	}
	current.Store(s) // for the admin (admin.go)
	return s, nil
}

// routeKind is the kind of a site path.
type routeKind int

const (
	routeNone routeKind = iota
	routeHome
	routeWeek
	routeCalendar
	routeGates
	routeGate
	routeUnits
	routeUnit
	routeNews
	routeStatus
	routeFree
	routeRobots
	routeStatic
	routeImage
	routeBattle
	routeSmallArt // a downscaled artwork (artsmall.go)
	routeBounty
	routeBountyList
	routeCompare  // /units/compare (batch 132)
	routeMission  // /missions/{id} (batch 132b)
	routeSlash    // a site page with one trailing slash: redirected to the page
	routeNotFound // any other path under a prefix of the site: the site's 404 page
)

// sitePrefixes are the path prefixes that belong to the site whole: a path under one of them
// that is not a page gets the site's 404 page, not the C++ server's. The game client requests
// none of them (its paths are /bf/, /accounts/, /content/, /mst/, /dls, /offline_mod/, /app/).
var sitePrefixes = []string{"/units/", "/gates/", "/missions/", "/p/", "/week/", "/calendar/", "/news/", "/status/"}

// route is a recognised path.
type route struct {
	kind routeKind
	id   int32  // gate, unit
	slug string // free page; list of a bounty
	rel  string // image: its path in the content
	anim int    // battle animation: the sequence, or the still image; downscaled artwork: its height
}

// parseID parses an id in digits, without a leading zero (1 to 9 digits).
func parseID(s string) (int32, bool) {
	if s == "" || len(s) > 9 || s[0] == '0' {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return int32(n), true
}

// lookup reports whether the path belongs to the site: one of its paths, one of its pages with
// a trailing slash (redirected), or any path under one of the sitePrefixes (404). No reads: the
// function is called for every request on the game port.
func (s *Site) lookup(path string) (route, bool) {
	if rt, ok := s.lookupPath(path); ok {
		return rt, true
	}
	if n := len(path); n > 2 && path[n-1] == '/' && path[n-2] != '/' {
		if rt, ok := s.lookupPath(path[:n-1]); ok && rt.kind.page() {
			return route{kind: routeSlash, slug: path[:n-1]}, true
		}
	}
	for _, p := range sitePrefixes {
		if strings.HasPrefix(path, p) {
			return route{kind: routeNotFound}, true
		}
	}
	return route{}, false
}

// page reports whether the route is an HTML page of the site (not a file, image or list).
func (k routeKind) page() bool {
	switch k {
	case routeNone, routeRobots, routeStatic, routeImage, routeBattle, routeBountyList, routeSlash, routeNotFound:
		return false
	}
	return true
}

// lookupPath recognises the site's own paths exactly. Only read, for a path under /bounty: it
// belongs to the site only if the bounties page is enabled, which the texts kept for 30
// seconds say.
func (s *Site) lookupPath(path string) (route, bool) {
	switch path {
	case "/":
		return route{kind: routeHome}, true
	case "/week":
		return route{kind: routeWeek}, true
	case "/calendar":
		return route{kind: routeCalendar}, true
	case "/gates":
		return route{kind: routeGates}, true
	case "/units":
		return route{kind: routeUnits}, true
	case "/news":
		return route{kind: routeNews}, true
	case "/status":
		return route{kind: routeStatus}, true
	case "/robots.txt":
		return route{kind: routeRobots}, true
	}
	if len(path) < 4 || path[0] != '/' {
		return route{}, false
	}
	switch path[1] {
	case 'b':
		if path != "/bounty" && !strings.HasPrefix(path, "/bounty/") {
			break
		}
		if !s.bountyOn() {
			break // disabled: neither the page nor its lists are site paths
		}
		if path == "/bounty" {
			return route{kind: routeBounty}, true
		}
		if name, ok := bountyListRoute(path); ok {
			return route{kind: routeBountyList, slug: name}, true
		}
	case 'g':
		if rest, ok := strings.CutPrefix(path, "/gates/"); ok {
			if id, ok := parseID(rest); ok {
				return route{kind: routeGate, id: id}, true
			}
		}
	case 'u':
		if path == "/units/compare" {
			return route{kind: routeCompare}, true
		}
		if rest, ok := strings.CutPrefix(path, "/units/"); ok {
			if id, ok := parseID(rest); ok {
				return route{kind: routeUnit, id: id}, true
			}
		}
	case 'm':
		if rest, ok := strings.CutPrefix(path, "/missions/"); ok {
			if id, ok := parseID(rest); ok {
				return route{kind: routeMission, id: id}, true
			}
		}
	case 'p':
		if slug, ok := strings.CutPrefix(path, "/p/"); ok && validSlug(slug) && !gameOnly[slug] {
			return route{kind: routeFree, slug: slug}, true
		}
	case 'i':
		if name, ok := strings.CutPrefix(path, "/img/unit/"); ok {
			if base, ok := strings.CutSuffix(name, ".png"); ok {
				stem, variant, dashed := strings.Cut(base, "-")
				id, ok := parseID(stem)
				switch {
				case !ok:
				case !dashed:
					return route{kind: routeImage, id: id, rel: thumbRel(id)}, true
				case variant == "full":
					return route{kind: routeImage, id: id, rel: fullRel(id)}, true
				case variant == "alt":
					return route{kind: routeImage, id: id, rel: altThumbRel(id)}, true
				case variant == "full-alt":
					return route{kind: routeImage, id: id, rel: altFullRel(id)}, true
				default:
					if h, ok := smallHeight(variant); ok {
						return route{kind: routeSmallArt, id: id, anim: h}, true
					}
					if suffix, ok := strings.CutPrefix(variant, "battle"); ok {
						if kind, ok := battleKind(suffix); ok {
							return route{kind: routeBattle, id: id, anim: kind}, true
						}
					}
				}
			}
		}
	case 's':
		if strings.HasPrefix(path, "/static/") && s.cfg.Engine.Assets().Has(path) {
			return route{kind: routeStatic}, true
		}
	}
	return route{}, false
}

// Match reports whether the path is a site page, robots.txt, a unit image or an embedded
// resource.
func (s *Site) Match(path string) bool {
	_, ok := s.lookup(path)
	return ok
}

// ServeWeb serves the path path (already recognised by Match).
func (s *Site) ServeWeb(w http.ResponseWriter, r *http.Request, path string) {
	rt, _ := s.lookup(path)
	ip, https := web.ClientAddr(r, s.cfg.TrustedProxies)
	// The limit counts per IPv4 address and per /64 network in IPv6 (web.RateKey).
	ip = web.RateKey(ip)
	now := s.cfg.Now()
	wd := s.world(r.Context(), now)
	lang := web.PickLang(r.URL.Query().Get("lang"), s.cfg.Lang)
	c := &pageCtx{s: s, w: wd, lang: lang, now: now, path: path}
	indexing := c.indexing()

	if rt.kind == routeStatic {
		web.SetSecurityHeaders(w.Header(), web.SpacePublic, web.HeaderOptions{Static: true, Indexing: indexing, HTTPS: https})
		s.cfg.Engine.Assets().ServeHTTP(w, r)
		return
	}
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	if rt.kind == routeImage || rt.kind == routeBattle || rt.kind == routeSmallArt {
		web.SetSecurityHeaders(w.Header(), web.SpacePublic, web.HeaderOptions{Static: true, Indexing: indexing, HTTPS: https})
		switch {
		case !get:
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
		case !s.media.allow(ip, now):
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusTooManyRequests)
		case rt.kind == routeBattle:
			s.battles.serve(w, r, ip, rt.id, rt.anim, now)
		case rt.kind == routeSmallArt:
			s.small.serve(w, r, ip, rt.id, rt.anim, now)
		default:
			s.images.serve(w, r, rt.rel)
		}
		return
	}
	web.SetSecurityHeaders(w.Header(), web.SpacePublic, web.HeaderOptions{Indexing: indexing, HTTPS: https})
	if !get {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.pages.allow(ip, now) {
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Cache-Control", "no-store")
		// The 429 page is rendered once per language and per generation, then served again:
		// a client that exceeds the limit does not cost a render per rejected request.
		key := c.lang + " 429"
		e := s.cache.get(key, c.w.gen, c.now)
		if e == nil {
			var err error
			if e, err = s.render(c.errorPage(http.StatusTooManyRequests, "toomany")); err == nil {
				e.gen, e.expires = c.w.gen, c.now.Add(cacheTTL)
				s.cache.put(key, e, c.now)
			}
		}
		e.write(w, r)
		return
	}
	if rt.kind == routeRobots {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if indexing {
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		} else {
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
		}
		return
	}
	s.servePage(w, r, c, rt)
}

// pageCtx is a page request: the world at that moment, the language, the time.
type pageCtx struct {
	s    *Site
	w    *world
	lang string
	now  time.Time
	path string

	// nm: the game's names in the page language (batch B4), taken at the first question.
	nm     catalog.Names
	nmDone bool
	// days: the Vortex dungeons of each day of the week (dayDungeons), taken at the first question.
	days     [7][]string
	daysDone bool
}

// names returns the game's names in the page language: the column in service, English as a
// key-by-key fallback (catalog.Names).
func (c *pageCtx) names() catalog.Names {
	if !c.nmDone {
		c.nm, c.nmDone = c.w.snap.In(c.lang), true
	}
	return c.nm
}

// langQuery returns "?lang=fr" when the language is not the default one, otherwise "".
func (c *pageCtx) langQuery() string {
	if c.lang != c.s.cfg.Lang {
		return "?lang=" + c.lang
	}
	return ""
}

// href returns an internal link, in the page language ("/week#event" -> "/week?lang=fr#event").
func (c *pageCtx) href(path string) string {
	if c.lang == c.s.cfg.Lang {
		return path
	}
	frag := ""
	if i := strings.IndexByte(path, '#'); i >= 0 {
		path, frag = path[:i], path[i:]
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "lang=" + c.lang + frag
}

// hrefIn returns the path path with its parameters, in the language lang.
func (c *pageCtx) hrefIn(lang, path string, q url.Values) string {
	v := url.Values{}
	for k, vals := range q {
		v[k] = vals
	}
	v.Del("lang")
	if lang != c.s.cfg.Lang {
		v.Set("lang", lang)
	}
	if enc := v.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}

// page returns the site page (navigation, languages, footer). section: the menu entry to
// mark; q: the parameters specific to the page (filters), carried over by the language
// links.
func (c *pageCtx) page(section, title, desc string, q url.Values) *web.Page {
	shell := &web.PublicShell{LangQuery: c.langQuery(), Indexing: c.indexing(), Name: c.siteName(),
		StatusHref: c.href("/status"), Disclaimer: c.value(keyDisclaimer), SourceURL: c.link(keySource), DiscordURL: c.link(keyDiscord)}
	for _, n := range []struct {
		section, path, key, icon string
		wide                     bool
	}{
		{"home", "/", "nav.home", "house", false},
		{"week", "/week", "nav.week", "calendar-days", false},
		{"calendar", "/calendar", "nav.calendar", "calendar-check", true},
		{"gates", "/gates", "nav.gates", "sparkles", false},
		{"units", "/units", "nav.units", "swords", false},
		{"news", "/news", "nav.news", "megaphone", false},
		{"bounty", "/bounty", "nav.bounty", "search", true},
	} {
		if n.section == "bounty" && c.w.bounties == nil {
			continue // bounties are disabled: no link
		}
		item := web.NavItem{Label: c.t(n.key), Href: c.href(n.path), Icon: n.icon, Current: n.section == section, Wide: n.wide}
		if item.Current && c.path != n.path {
			item.Aria = "true" // a page inside the section (a unit, a gate), not the section's page
		}
		shell.Nav = append(shell.Nav, item)
	}
	explore := web.NavGroup{Title: c.t("footer.explore"), Items: []web.NavItem{
		{Label: c.t("week.title"), Href: c.href("/week")},
		{Label: c.t("nav.calendar"), Href: c.href("/calendar")},
		{Label: c.t("footer.gates"), Href: c.href("/gates")},
		{Label: c.t("nav.units"), Href: c.href("/units")},
		{Label: c.t("nav.news"), Href: c.href("/news")},
	}}
	if c.w.bounties != nil {
		explore.Items = append(explore.Items, web.NavItem{Label: c.t("nav.bounty"), Href: c.href("/bounty")})
	}
	play := web.NavGroup{Title: c.t("footer.play"), Items: []web.NavItem{{Label: c.t("home.how.title"), Href: c.href("/#how")}}}
	for _, slug := range append(append([]string(nil), fixedPages...), c.w.texts.free...) {
		if len(play.Items) >= 9 {
			break
		}
		if l := c.pageLink(slug); l != nil {
			play.Items = append(play.Items, web.NavItem{Label: l.Title, Href: l.Href})
		}
	}
	play.Items = append(play.Items, web.NavItem{Label: c.t("hero.status"), Href: c.href("/status")})
	if shell.DiscordURL != "" {
		play.Items = append(play.Items, web.NavItem{Label: c.t("footer.discord"), Href: shell.DiscordURL})
	}
	if shell.SourceURL != "" {
		play.Items = append(play.Items, web.NavItem{Label: c.t("footer.source"), Href: shell.SourceURL})
	}
	shell.Footer = []web.NavGroup{explore, play}

	p := &web.Page{Space: web.SpacePublic, Lang: c.lang, Path: c.path, Title: title, Desc: desc, Shell: shell, RequestID: web.NewRequestID()}
	for _, l := range web.Langs {
		href := c.hrefIn(l, c.path, q)
		shell.Langs = append(shell.Langs, web.LangLink{Lang: l, Label: strings.ToUpper(l), Name: web.T(l, "lang."+l), Href: href, Current: l == c.lang})
		p.Alternates = append(p.Alternates, web.Alternate{Lang: l, Href: c.s.cfg.BaseURL + href})
	}
	p.Alternates = append(p.Alternates, web.Alternate{Lang: "x-default", Href: c.s.cfg.BaseURL + c.hrefIn(c.s.cfg.Lang, c.path, q)})
	// The canonical link: the page itself, in its language, as an absolute address; it is only
	// set if the public address of the site is known (BF_WEB_BASE_URL).
	if c.s.cfg.BaseURL != "" {
		shell.Canonical = c.s.cfg.BaseURL + c.hrefIn(c.lang, c.path, q)
	}
	if p.Desc == "" {
		p.Desc = c.tagline()
	}
	return p
}

// tagline returns the site's tagline (editable text, otherwise the i18n catalog).
func (c *pageCtx) tagline() string {
	if v := c.value(keyTagline); v != "" {
		return v
	}
	return c.t("site.tagline")
}

// built is a page ready to render.
type built struct {
	name   string // template
	page   *web.Page
	status int
	ttl    time.Duration // lifetime in the cache
}

// cacheTTL is the lifetime of a rendered page; shortTTL for those that show the state
// counters.
const (
	cacheTTL = 60 * time.Second
	shortTTL = 30 * time.Second
)

// servePage serves the page of a route, from the render cache if it is still there.
func (s *Site) servePage(w http.ResponseWriter, r *http.Request, c *pageCtx, rt route) {
	switch rt.kind {
	case routeBountyList:
		s.serveBountyList(w, r, c, rt.slug)
		return
	case routeSlash: // the target is a site page, so a path of this site
		target := rt.slug
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusMovedPermanently)
		return
	case routeNotFound:
		s.serveError(w, r, c, http.StatusNotFound, "notfound")
		return
	}
	key := ""
	var uq unitsQuery
	var calGate int32
	var gq gatesQuery
	var month string
	var cq compareQuery
	var notice string
	switch rt.kind {
	case routeUnits:
		uq = parseUnitsQuery(r.URL.Query(), c.unitsParse())
		if uq.Q == "" { // a free-text search is not kept: too many possible keys
			key = "units?" + uq.values().Encode()
		}
	case routeGates:
		gq = parseGatesQuery(r.URL.Query())
		if gq.Q == "" { // a free-text search is not kept
			key = "gates?" + gq.values().Encode()
		}
	case routeNews:
		key = c.path
		if month = c.newsMonthParam(r.URL.Query()); month != "" {
			key += "?month=" + month
		}
	case routeCalendar:
		key = c.path
		if calGate = c.calendarGateParam(r.URL.Query()); calGate != 0 {
			key += "?gate=" + itoa(int(calGate))
		}
	case routeCompare:
		var handled bool
		if handled, cq, notice = s.serveCompare(w, r, c); handled {
			return
		}
		if cq.Add == "" { // a search to add is not kept
			key = "compare?" + cq.values().Encode()
		}
	case routeGate, routeUnit, routeMission:
		key = c.path
	case routeFree:
		key = c.path
	default:
		key = c.path
	}
	if key != "" {
		key = c.lang + " " + key
		if e := s.cache.get(key, c.w.gen, c.now); e != nil {
			e.write(w, r)
			return
		}
	}
	var b built
	switch rt.kind {
	case routeHome:
		b = c.home(r.Context())
	case routeWeek:
		b = c.week()
	case routeCalendar:
		b = c.calendar(calGate)
	case routeGates:
		b = c.gates(gq)
	case routeGate:
		b = c.gate(rt.id)
	case routeUnits:
		b = c.units(uq)
	case routeUnit:
		b = c.unit(rt.id)
	case routeCompare:
		b = c.compare(cq, notice)
	case routeMission:
		b = c.mission(rt.id)
	case routeNews:
		b = c.news(month)
	case routeStatus:
		b = c.statusPage(r.Context())
	case routeFree:
		b = c.free(rt.slug)
	case routeBounty:
		b = c.bounty()
	default:
		b = c.errorPage(http.StatusNotFound, "notfound")
	}
	e, err := s.render(b)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		e.write(w, r)
		return
	}
	if key != "" && b.status == http.StatusOK {
		e.gen = c.w.gen
		ttl := b.ttl
		if ttl == 0 {
			ttl = cacheTTL
		}
		e.expires = c.now.Add(ttl)
		s.cache.put(key, e, c.now)
	}
	e.write(w, r)
}

// render returns the rendering of a page by the engine, kept in memory. On error, the engine's
// minimal 500 page is rendered with the error.
func (s *Site) render(b built) (*entry, error) {
	rec := newCapture()
	err := s.cfg.Engine.Render(rec, nil, b.status, "public/"+b.name, b.page)
	return newEntry(rec.code, rec.b.Bytes()), err
}

// errorView is an error page of the site (404, 429, 500).
type errorView struct {
	Lang   string
	Status int
	Title  string
	Text   string
	Icon   string
	Home   string
	// The other ways back of the error page: the unit list and the gates.
	Units string
	Gates string
}

func (c *pageCtx) errorPage(status int, key string) built {
	p := c.page("", c.t(key+".title"), "", nil)
	icon := "triangle-alert"
	if status == http.StatusNotFound {
		icon = "search"
	}
	p.Data = errorView{Lang: c.lang, Status: status, Title: c.t(key + ".title"), Text: c.t(key + ".text"), Icon: icon, Home: c.href("/"),
		Units: c.href("/units"), Gates: c.href("/gates")}
	if shell, ok := p.Shell.(*web.PublicShell); ok {
		shell.Canonical = "" // an error page has no canonical address
	}
	return built{name: "error", page: p, status: status}
}

// serveError serves an error page, never kept.
func (s *Site) serveError(w http.ResponseWriter, r *http.Request, c *pageCtx, status int, key string) {
	e, _ := s.render(c.errorPage(status, key))
	e.write(w, r)
}

// statusNow returns the server state, cached 30 s (one SQL query at most per period).
func (s *Site) statusNow(ctx context.Context) Status {
	if s.cfg.Status == nil {
		return Status{Players: -1, Active24h: -1}
	}
	now := s.cfg.Now()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if !s.statusTime.IsZero() && !now.Before(s.statusTime) && now.Sub(s.statusTime) < 30*time.Second {
		st := s.status
		st.NextDaily, st.NextWeekly = s.fresh(st, now)
		return st
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	s.status = s.cfg.Status(cctx)
	s.statusTime = now
	return s.status
}

// fresh returns the rollovers recomputed if they have passed since caching (game day and game
// week: a day when the clocks change lasts 23 or 25 h).
func (s *Site) fresh(st Status, now time.Time) (daily, weekly int64) {
	daily, weekly = st.NextDaily, st.NextWeekly
	if daily != 0 && daily <= now.Unix() {
		daily = gme.NextGameDayStart(now.Unix())
	}
	if weekly != 0 && weekly <= now.Unix() {
		weekly = gme.GameWeekStart(gme.GameWeekAt(now.Unix()) + 1)
	}
	return daily, weekly
}

// itoa returns an integer as text.
func itoa(n int) string { return strconv.Itoa(n) }
