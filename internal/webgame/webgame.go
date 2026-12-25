// Package webgame serves the pages that the game's WebView opens (Go extension X3,
// docs/web.md and docs/web/in-game-pages.md), on the game port, under /bf/web/… and
// //bf/web/… (the client prefixes the relative paths of url_mst with an address that
// already ends with "/").
//
// Exact routes, compared case-insensitively like drogon, except terms.htm, compared
// case-sensitively like the C++ server:
//
//	/bf/web/terms.htm                        terms of use (and the C++ server's AGPL notice);
//	                                         also /bf/web_th|web_id|web_es|web_pt/terms.htm
//	/bf/web/info/html/credit.html            credits; "Your Friend ID" if friendId is given
//	/bf/web/notice/indexCtrl.php             visible news (news/posts.json)
//	/bf/web/contact                          contact (target of url_mst.contact_url)
//	/bf/web/frontier_hunter/html/index.php   Frontier Hunter: list of rewards
//	/bf/web/friend.php                       referral (external browser)
//	/bf/web/slots/html/index.php             help of Brave Slots
//	/bf/web/gacha/html/index.php             contents of a gate (url_mst.gacha_contents_url)
//
// Any other path under /bf/web/ keeps the C++ route (content files, 404).
// No parameter is trusted: they are displayed as escaped text, nothing more.
// No script (CSP), no cookie, never HSTS (the WebView may stay on HTTP).
// BF_WEB_GAME_PAGES=false disables everything: responses of the C++ server, byte for byte.
package webgame

import (
	"context"
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bfserver/internal/web"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Post is a displayed announcement.
type Post struct {
	ID    int32
	Title string
	Date  string        // YYYY-MM-DD (UTC), the start of the announcement
	Body  template.HTML // HTML of the announcement (posts.json), or escaped text
	Lang  string        // its language when it is not the page's ("": the page's)
}

// NewsFunc returns the page of the announcements visible at an instant, in the language of the
// page: title, "nothing new" text, announcements in the game's order (internal/gme/boot.NewsBoard,
// adapted by cmd/bfserver).
type NewsFunc func(nowUnix uint64, lang string) (title, empty string, posts []Post)

// Config is what the pages read from the server. Apart from Engine, everything is optional:
// a missing source gives a page that says so, never an error.
type Config struct {
	Engine *web.Engine
	News   NewsFunc
	Now    func() time.Time
	Log    *slog.Logger

	// Texts: the editable texts (table web_content, batch W9); nil: fallback texts.
	Texts TextFunc
	// Language: the language of the player who opens the page (batch B4, X14), from the
	// request (its Friend ID); "" or nil: English. A language without texts gives English.
	Language LanguageFunc
	// Hunter: the Frontier Hunter event and its rewards.
	Hunter HunterFunc
	// Slots: the prize table of Brave Slots.
	Slots SlotsFunc
	// Gate, GateList: a gate and its rates; the gates that have a pool.
	Gate     GateFunc
	GateList GateListFunc
}

// Pages holds the in-game pages.
type Pages struct {
	cfg Config
	log *slog.Logger
}

// page is an in-game page.
type page struct {
	key      string // template (game/<key>), preview key
	titleKey string // i18n key of the title
	textKey  string // web_content key of the text of the page ("": none)
	noClose  bool   // without a Close button: browser page (no bfcall:// bridge) or window with native buttons
	footID   bool   // show the received Friend ID again in the footer (the pages that do not show it themselves)
	preview  string // label of the admin preview
}

var (
	notice  = page{key: "notice", titleKey: "game.news.title", preview: "Annonces (notice/indexCtrl.php)"}
	credits = page{key: "credits", titleKey: "game.credits.title", textKey: "page.credits", preview: "Crédits (info/html/credit.html)"}
	// terms.htm always opens in the client's "Terms and Conditions" window, which has its own
	// buttons (Close, or the checkbox and the acceptance buttons of the first launch): a second
	// Close in the page would duplicate it.
	terms   = page{key: "terms", titleKey: "game.terms.title", textKey: "page.terms", noClose: true, preview: "Conditions (terms.htm)"}
	contact = page{key: "contact", titleKey: "game.contact.title", textKey: "page.contact", preview: "Contact (contact)"}
	hunter  = page{key: "hunter", titleKey: "game.hunter.title", footID: true, preview: "Frontier Hunter (frontier_hunter/html/index.php)"}
	friend  = page{key: "friend", titleKey: "game.friend.title", textKey: "page.friend", noClose: true, preview: "Parrainage (friend.php)"}
	slots   = page{key: "slots", titleKey: "game.slots.title", textKey: "page.slots", footID: true, preview: "Brave Slots (slots/html/index.php)"}
	gate    = page{key: "gate", titleKey: "game.gate.title", footID: true, preview: "Contenu d'un portail (gacha/html/index.php)"}
)

// all holds the pages, in the order of the preview.
var all = []page{notice, credits, terms, contact, hunter, friend, slots, gate}

// insensitive holds the paths under /bf/web/, in lowercase (case-insensitive comparison).
var insensitive = map[string]page{
	"info/html/credit.html":          credits,
	"notice/indexctrl.php":           notice,
	"contact":                        contact,
	"frontier_hunter/html/index.php": hunter,
	"friend.php":                     friend,
	"slots/html/index.php":           slots,
	"gacha/html/index.php":           gate,
}

// GatePath is the path to give to url_mst.gacha_contents_url (News › Links of the game) so
// that the details of a gate open the page of its contents.
const GatePath = "/bf/web/gacha/html/index.php"

// termsPaths holds terms.htm, case-sensitive like the C++ server. The text
// TERMS_AND_CONDITIONS_URL of the client depends on the language of the game (study W0,
// § 3.4): English, French and Vietnamese under /bf/web/, Thai, Indonesian, Spanish and
// Portuguese under their folder; all receive the English page.
var termsPaths = map[string]bool{
	"/bf/web/terms.htm":    true,
	"/bf/web_th/terms.htm": true,
	"/bf/web_id/terms.htm": true,
	"/bf/web_es/terms.htm": true,
	"/bf/web_pt/terms.htm": true,
}

// New prepares the pages; a template error stops the startup.
func New(cfg Config) (*Pages, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	p := &Pages{cfg: cfg, log: cfg.Log}
	if p.log == nil {
		p.log = slog.Default()
	}
	sub, _ := fs.Sub(templatesFS, "templates")
	if err := cfg.Engine.AddPages("game", sub, "internal/webgame/templates"); err != nil {
		return nil, err
	}
	return p, nil
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// lookup returns the page of a path (decoded, as drogon sees it), or false. Each path exists
// in its plain form and in the client's "//" form.
func (p *Pages) lookup(path string) (page, bool) {
	if termsPaths[path] || (strings.HasPrefix(path, "//") && termsPaths[path[1:]]) {
		return terms, true
	}
	lp := lowerASCII(path)
	for _, prefix := range []string{"/bf/web/", "//bf/web/"} {
		if rest, ok := strings.CutPrefix(lp, prefix); ok {
			pg, found := insensitive[rest]
			return pg, found
		}
	}
	return page{}, false
}

// Match reports whether the path is one of the in-game pages (the /static/ resources
// included).
func (p *Pages) Match(path string) bool {
	if _, ok := p.lookup(path); ok {
		return true
	}
	return strings.HasPrefix(path, "/static/") && p.cfg.Engine.Assets().Has(path)
}

// ServeWeb serves the page of the path path (already recognized by Match).
func (p *Pages) ServeWeb(w http.ResponseWriter, r *http.Request, path string) {
	if strings.HasPrefix(path, "/static/") {
		web.SetSecurityHeaders(w.Header(), web.SpaceGame, web.HeaderOptions{Static: true})
		p.cfg.Engine.Assets().ServeHTTP(w, r)
		return
	}
	web.SetSecurityHeaders(w.Header(), web.SpaceGame, web.HeaderOptions{})
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	pg, ok := p.lookup(path)
	if !ok {
		web.WriteMinimalError(w, http.StatusNotFound, "en", "")
		return
	}
	p.render(w, r, pg)
}

// view holds the data of an in-game page.
type view struct {
	Lang string
	Page string // key of the page

	// FriendID: the received Friend ID, if it has the right form; FriendFoot: show it again in
	// the footer (Frontier Hunter, Brave Slots, gate). The news page does not show it: its
	// preview in the admin must stay equal to the served page (batch W9).
	FriendID   string
	FriendFoot bool
	// NoClose: no Close button (browser page, window with native buttons).
	NoClose bool

	Text pageText // the editable text of the page
	Site siteText // server name, disclaimer, links

	Posts []Post // announcements
	Empty string

	Contact *contactView
	Hunter  *hunterView
	Slots   *slotsView
	Gate    *gateView
}

// render writes a page (also for the admin preview).
func (p *Pages) render(w http.ResponseWriter, r *http.Request, pg page) {
	p.renderWith(w, r, pg, p.cfg.News, p.lang(r))
}

// RenderNews writes the news page with these announcements, as a player whose game is in lang
// reads it (preview of a draft in the admin, batch W9): same template, same code as the served
// page.
func (p *Pages) RenderNews(w http.ResponseWriter, r *http.Request, lang string, news NewsFunc) {
	p.renderWith(w, r, notice, news, web.PickLang(lang, "en"))
}

// lang returns the language of the page. The original game is in English (plan, Q7); since
// batch B4 (X14), the language of the player, if the server knows it and the pages have its
// texts (web.Langs), otherwise English.
func (p *Pages) lang(r *http.Request) string {
	if p.cfg.Language == nil {
		return "en"
	}
	return web.PickLang(p.cfg.Language(r), "en")
}

func (p *Pages) renderWith(w http.ResponseWriter, r *http.Request, pg page, news NewsFunc, lang string) {
	ctx := r.Context()
	q := r.URL.Query()
	now := p.cfg.Now()
	v := view{Lang: lang, Page: pg.key, NoClose: pg.noClose, FriendID: friendID(q.Get("friendId")), Site: p.site(ctx, lang)}
	title := web.T(lang, pg.titleKey)
	if pg.textKey != "" {
		v.Text = p.text(ctx, pg.textKey, lang)
		if v.Text.Title != "" {
			title = v.Text.Title
		}
	}
	switch pg.key {
	case notice.key:
		v.Empty = web.T(lang, "game.news.empty")
		if news != nil {
			t, empty, posts := news(uint64(now.Unix()), lang)
			// The page of posts.json has only one language, English: its title and its "nothing
			// new" text replace those of the catalog only in English (batch B4). Its
			// announcements may have a French version (X40).
			if t != "" && lang == "en" {
				title = t
			}
			if empty != "" && lang == "en" {
				v.Empty = empty
			}
			v.Posts = posts
		}
	case contact.key:
		v.Contact = contactFrom(q, &v)
	case friend.key:
		// The browser receives friend_id (FriendAddTopScene), not friendId.
		if id := friendID(q.Get("friend_id")); id != "" {
			v.FriendID = id
		}
	case hunter.key:
		v.Hunter = p.hunterView(q, v.FriendID, now, lang)
	case slots.key:
		v.Slots = p.slotsView(lang)
	case gate.key:
		v.Gate = p.gateView(q, v.FriendID)
		if v.Gate != nil && v.Gate.Title != "" {
			title = v.Gate.Title
		}
	}
	v.FriendFoot = v.FriendID != "" && pg.footID
	page := &web.Page{Space: web.SpaceGame, Lang: lang, Title: title, Data: v}
	_ = p.cfg.Engine.Render(w, r, http.StatusOK, "game/"+pg.key, page)
}

// friendID returns the received Friend ID, if it has the right form (digits only); ""
// otherwise. It is public and proves nothing: it is displayed, nothing more.
func friendID(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 20 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	return s
}

// self returns a link to the current page with these parameters (empty values are omitted).
// The values come from us or have been validated (digits): the link stays relative, so on
// the same page, in its "/" form as in its "//" form.
func self(kv ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			q.Set(kv[i], kv[i+1])
		}
	}
	return "?" + q.Encode()
}

// PreviewPages returns the pages for the admin preview (key, title).
func (p *Pages) PreviewPages() [][2]string {
	out := make([][2]string, 0, len(all))
	for _, pg := range all {
		out = append(out, [2]string{pg.key, pg.preview})
	}
	return out
}

// RenderPreview writes a page for the preview (headers set by the admin).
func (p *Pages) RenderPreview(w http.ResponseWriter, r *http.Request, key string) bool {
	for _, pg := range all {
		if pg.key == key {
			p.render(w, r, pg)
			return true
		}
	}
	return false
}

// LanguageFunc returns the language of the player who opens the page, from their request
// (two letters); "": unknown.
type LanguageFunc func(r *http.Request) string

// TextFunc returns the text in service of a web_content key in the language lang: title and
// body (restricted Markdown, or a plain value for a line or an address); false if the key
// has no text in that language.
type TextFunc func(ctx context.Context, key, lang string) (title, body string, ok bool)
