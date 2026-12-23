// Package web is the rendering engine shared by the three web spaces of the server (Go
// extension, docs/web.md): the admin, the public site and the pages opened by the game's
// WebView.
//
//   - Embedded html/template templates (templates/layouts, templates/components), plus
//     those of each module (AddPages), all parsed once at startup: an error stops the server.
//     A page is then built on first use, and the last used are kept (built).
//     Rendering happens in a buffer, never as a half-written page.
//   - Embedded resources (static/): CSS concatenated per space, fingerprint in the name,
//     gzip in memory, immutable cache (assets.go).
//   - Security headers per space (headers.go), i18n en and fr (i18n.go), restricted
//     Markdown (markdown.go), game images used only if they exist (gameart.go).
//
// No external resource: no CDN, no remote font, no analytics.
package web

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/i18n"
)

//go:embed templates
var templatesFS embed.FS

//go:embed static
var staticFS embed.FS

// Spaces (Space): each one has its layout, its style sheet and its headers.
const (
	SpaceAdmin  = "admin"
	SpacePublic = "public"
	SpaceGame   = "game"
)

// Options holds what the engine reads from the server.
type Options struct {
	Log *slog.Logger
	// DevDir is the repository root (BF_WEB_DEV_DIR). Templates and resources are reloaded
	// from it on every request; reserved for development.
	DevDir string
	// Art holds the game images that are present (nil: none, all-CSS rendering).
	Art *Art
	// GameFont is the game font supplied by the operator (nil: free font).
	GameFont *GameFont
	// Version is the server commit, shown in the footer.
	Version string
	// AdminPrefix is the admin path prefix (BF_WEB_ADMIN_PREFIX, in the form of CleanPrefix:
	// "/admin"); "": none. See prefix.go.
	AdminPrefix string
}

// pageSet holds the pages of a module (namespace).
type pageSet struct {
	ns     string
	fsys   fs.FS
	devDir string // template folder relative to DevDir ("": always embedded)
}

// built holds the templates and resources of one generation (only one outside development).
//
// A page is a template set of its own: html/template escapes a set as a whole, and each page
// defines the blocks its layout calls. A page therefore carries a copy of the common templates
// and of the fragments of its module, and all the pages together weigh more than a hundred
// megabytes per language. So a page is built on first use, and only the pageKept last used are
// kept: another one is built again when it is asked for, in a few milliseconds.
//
// The text functions of a page (tr, trs, trn, trParts, lang, decode) are bound to its language
// and to the domain of its module's namespace, url to its prefix: a page is built per language
// and per URL prefix (pageKey). The common templates are parsed once (base) and never run: each
// page takes a copy of them, with its own functions.
type built struct {
	assets *Assets

	mu    sync.Mutex
	sets  []pageSet          // the modules of this generation
	base  *template.Template // the common templates, parsed on first use
	pages map[pageKey]*builtPage
	clock uint64 // counts the page requests (builtPage.used)
}

// pageKey names a built page: its name ("ns/name"), its language, and whether its url function
// adds the admin prefix (prefix.go).
type pageKey struct {
	name     string
	lang     string
	prefixed bool
}

// builtPage is a page ready to run, and the clock of its last use.
type builtPage struct {
	t    *template.Template
	used uint64
}

// pageKept: the built pages kept per generation (a page weighs about half a megabyte, more for
// a module with large fragments). A variable for the tests.
var pageKept = 64

// Engine is the rendering engine.
type Engine struct {
	opts  Options
	log   *slog.Logger
	icons map[string]template.HTML
	i18n  *Catalog

	mu   sync.RWMutex
	sets []pageSet
	cur  *built
}

// New prepares the engine: common templates and resources. The pages of the modules are
// added by AddPages.
func New(o Options) (*Engine, error) {
	prefix, err := CleanPrefix(o.AdminPrefix)
	if err != nil {
		return nil, err
	}
	o.AdminPrefix = prefix
	e := &Engine{opts: o, log: o.Log}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.icons, err = loadIcons(e.staticFS()); err != nil {
		return nil, err
	}
	if e.i18n, err = loadCatalog(); err != nil {
		return nil, err
	}
	if o.DevDir != "" {
		e.log.Warn("web: BF_WEB_DEV_DIR active, templates and assets reloaded from disk on every request (development only)",
			"dir", o.DevDir)
	}
	b, err := e.build()
	if err != nil {
		return nil, err
	}
	// The common templates are parsed at once: an error in them stops startup.
	if _, err := e.common(b); err != nil {
		return nil, err
	}
	e.cur = b
	return e, nil
}

// templatesSub and staticFS return the common files, embedded or reloaded from disk.
func (e *Engine) templatesSub() fs.FS {
	if e.opts.DevDir != "" {
		return os.DirFS(filepath.Join(e.opts.DevDir, "internal", "web", "templates"))
	}
	sub, _ := fs.Sub(templatesFS, "templates")
	return sub
}

func (e *Engine) staticFS() fs.FS {
	if e.opts.DevDir != "" {
		return os.DirFS(filepath.Join(e.opts.DevDir, "internal", "web", "static"))
	}
	sub, _ := fs.Sub(staticFS, "static")
	return sub
}

// AddPages registers the pages of a module: each *.html file at the root of fsys becomes the
// page "ns/<name without .html>". ns is also the i18n domain of the texts of these pages
// (tr.go): a module passes string(tr), tr being its i18n.Domain. devDir is the folder of
// these templates relative to the repository root, for BF_WEB_DEV_DIR ("internal/webadmin/templates").
//
// Every template of the module is parsed here once, and none is kept: a template error is
// returned now rather than on the first request.
func (e *Engine) AddPages(ns string, fsys fs.FS, devDir string) error {
	set := pageSet{ns: ns, fsys: fsys, devDir: devDir}
	e.mu.Lock()
	defer e.mu.Unlock()
	b := e.cur
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := e.checkSet(b, set); err != nil {
		return err
	}
	e.sets = append(e.sets, set)
	// A module registered later under the same namespace takes over the pages of the same name.
	b.sets = append(b.sets, set)
	b.pages = map[pageKey]*builtPage{}
	return nil
}

// current returns the generation in service (rebuilt on each call in development).
func (e *Engine) current() (*built, error) {
	if e.opts.DevDir != "" {
		return e.build()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cur, nil
}

// build prepares the resources of a new generation; its templates are parsed on first use
// (common, page).
func (e *Engine) build() (*built, error) {
	assets, err := buildAssets(e.staticFS(), e.opts.GameFont, e.opts.Art, e.opts.AdminPrefix != "")
	if err != nil {
		return nil, err
	}
	e.mu.RLock()
	sets := append([]pageSet(nil), e.sets...)
	e.mu.RUnlock()
	return &built{assets: assets, sets: sets, pages: map[pageKey]*builtPage{}}, nil
}

// common returns the common templates of the generation b (layouts and components), parsed on
// first use. They are never run, so that each page can take a copy. Under b.mu, or before b is
// shared.
func (e *Engine) common(b *built) (*template.Template, error) {
	if b.base != nil {
		return b.base, nil
	}
	// The functions only have to exist here: each copy gets its own (moduleBase).
	base := template.New("base").Funcs(e.funcs(b.assets, "", i18n.Source, tr))
	tfs := e.templatesSub()
	for _, dir := range []string{"layouts", "components"} {
		files, err := fs.Glob(tfs, dir+"/*.html")
		if err != nil {
			return nil, err
		}
		sort.Strings(files)
		for _, f := range files {
			text, err := fs.ReadFile(tfs, f)
			if err != nil {
				return nil, err
			}
			if _, err := base.New(f).Parse(string(text)); err != nil {
				return nil, fmt.Errorf("web: template %s: %w", f, err)
			}
		}
	}
	b.base = base
	return base, nil
}

// files returns the templates of a module, embedded or reloaded from disk.
func (e *Engine) files(set pageSet) fs.FS {
	if e.opts.DevDir != "" && set.devDir != "" {
		return os.DirFS(filepath.Join(e.opts.DevDir, filepath.FromSlash(set.devDir)))
	}
	return set.fsys
}

// moduleBase returns a copy of the common templates plus the fragments of a module (its
// "_*.html" files, shared by its pages). Its url function adds prefix ("": the path as is), its
// text functions (tr.go) use lang and the domain of the module's namespace; the copy has one
// function map, so the layouts and the components run with them too. Under b.mu.
func (e *Engine) moduleBase(b *built, set pageSet, prefix, lang string) (*template.Template, error) {
	base, err := e.common(b)
	if err != nil {
		return nil, err
	}
	t, err := base.Clone()
	if err != nil {
		return nil, err
	}
	t.Funcs(e.funcs(b.assets, prefix, lang, tr)).Funcs(trFuncs(lang, i18n.Domain(set.ns)))
	fsys := e.files(set)
	frags, err := fs.Glob(fsys, "_*.html")
	if err != nil {
		return nil, err
	}
	sort.Strings(frags)
	for _, f := range frags {
		text, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		if _, err := t.New(set.ns + "/" + f).Parse(string(text)); err != nil {
			return nil, fmt.Errorf("web: template %s/%s: %w", set.ns, f, err)
		}
	}
	return t, nil
}

// parsePage adds the page of file f to t, a moduleBase of its module, under the name "ns/name".
func (e *Engine) parsePage(t *template.Template, set pageSet, f string) error {
	text, err := fs.ReadFile(e.files(set), f)
	if err != nil {
		return err
	}
	name := set.ns + "/" + strings.TrimSuffix(f, ".html")
	if _, err := t.New(name).Parse(string(text)); err != nil {
		return fmt.Errorf("web: page %s: %w", name, err)
	}
	return nil
}

// checkSet parses every template of a module as page will, and keeps none. Under b.mu.
func (e *Engine) checkSet(b *built, set pageSet) error {
	mod, err := e.moduleBase(b, set, "", i18n.Source)
	if err != nil {
		return err
	}
	files, err := fs.Glob(e.files(set), "*.html")
	if err != nil {
		return err
	}
	for _, f := range files {
		if strings.HasPrefix(f, "_") {
			continue
		}
		t, err := mod.Clone()
		if err != nil {
			return err
		}
		if err := e.parsePage(t, set, f); err != nil {
			return err
		}
	}
	return nil
}

// locate returns the module and the file of the page "ns/name": name.html at the root of the
// last module registered under ns that has it. Under b.mu.
func (e *Engine) locate(b *built, name string) (pageSet, string, bool) {
	cut := strings.LastIndexByte(name, '/')
	if cut < 0 || cut == len(name)-1 || name[cut+1] == '_' {
		return pageSet{}, "", false
	}
	ns, f := name[:cut], name[cut+1:]+".html"
	if !fs.ValidPath(f) {
		return pageSet{}, "", false
	}
	for i := len(b.sets) - 1; i >= 0; i-- {
		if b.sets[i].ns != ns {
			continue
		}
		if fi, err := fs.Stat(e.files(b.sets[i]), f); err == nil && !fi.IsDir() {
			return b.sets[i], f, true
		}
	}
	return pageSet{}, "", false
}

// page returns the page name of the generation b for a language and a prefix, built on first
// use. An unknown language takes the English page; an unknown page gives ErrNoPage.
func (e *Engine) page(b *built, name, lang string, prefixed bool) (*template.Template, error) {
	if !i18n.Valid(lang) {
		lang = i18n.Source
	}
	prefix := ""
	if prefixed {
		prefix = e.opts.AdminPrefix
	}
	key := pageKey{name: name, lang: lang, prefixed: prefix != ""}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock++
	if p := b.pages[key]; p != nil {
		p.used = b.clock
		return p.t, nil
	}
	set, f, ok := e.locate(b, name)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoPage, name)
	}
	t, err := e.moduleBase(b, set, prefix, lang)
	if err != nil {
		return nil, err
	}
	if err := e.parsePage(t, set, f); err != nil {
		return nil, err
	}
	// The least recently used pages leave; one still running stays alive until it is done.
	for len(b.pages) >= pageKept && len(b.pages) > 0 {
		var oldest pageKey
		first := true
		for k, p := range b.pages {
			if first || p.used < b.pages[oldest].used {
				oldest, first = k, false
			}
		}
		delete(b.pages, oldest)
	}
	b.pages[key] = &builtPage{t: t, used: b.clock}
	return t, nil
}

// Assets returns the resources of the generation in service.
func (e *Engine) Assets() *Assets {
	b, err := e.current()
	if err != nil {
		e.log.Error("web: assets", "error", err)
		e.mu.RLock()
		defer e.mu.RUnlock()
		return e.cur.assets
	}
	return b.assets
}

// Art returns the game images that are present.
func (e *Engine) Art() *Art { return e.opts.Art }

// Version returns the displayed commit.
func (e *Engine) Version() string { return e.opts.Version }

// Dev reports whether templates and resources are reloaded from disk (BF_WEB_DEV_DIR): the
// resources' fingerprinted addresses can then change at any request.
func (e *Engine) Dev() bool { return e.opts.DevDir != "" }

// AdminPrefix returns the admin path prefix ("": none).
func (e *Engine) AdminPrefix() string { return e.opts.AdminPrefix }

// HasPage reports whether the page is registered.
func (e *Engine) HasPage(name string) bool {
	b, err := e.current()
	if err != nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, ok := e.locate(b, name)
	return ok
}

// Crumb is an item of the breadcrumb trail (empty Href: the current page).
type Crumb struct {
	Label string
	Href  string
}

// Banner is a global banner (Kind: info, warn, err).
type Banner struct {
	Kind string
	Text string
	Href string
	Link string
}

// Alternate is a language variant of the page (hreflang).
type Alternate struct {
	Lang string
	Href string
}

// Page is what each template receives. Shell carries the skin specific to the space (admin
// menu, site navigation); Data, the data of the page.
type Page struct {
	Space      string // SpaceAdmin, SpacePublic, SpaceGame
	Lang       string // en or fr
	Title      string
	Desc       string
	Path       string // requested path (active menu)
	CSRF       string // form token (admin)
	Notice     string // success message (aria-live)
	Problem    string // error message (role=alert)
	Banners    []Banner
	Crumbs     []Crumb
	Alternates []Alternate
	RequestID  string
	Shell      any
	Data       any
	// Lead is the sentence under the title in the header band of the admin: what the page is
	// for, or its state. "": none.
	Lead string

	// Filled in by Render.
	Version   string
	ArtClass  string
	GameFont  bool
	BodyClass string
}

// T returns the text of a key in the language of the page.
func (p *Page) T(key string, args ...any) string { return defaultCatalog.T(p.Lang, key, args...) }

// Tr returns an English text (an internal/i18n msgid of the admin core: domain i18n.Admin,
// then i18n.Web) in the language of the page.
func (p *Page) Tr(msgid string, args ...any) string { return i18n.Admin.T(p.Lang, msgid, args...) }

// NewRequestID returns a request id (8 bytes in hexadecimal), repeated in the log and on the
// 500 page.
func NewRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ErrNoPage is returned for a page unknown to the engine.
var ErrNoPage = errors.New("web: unknown page")

// Render writes the page name with the given status, built for p.Lang (the language of tr and
// lang; "" or unknown: English). Rendering happens in a buffer: on error,
// nothing of the page is sent, a minimal 500 page replaces it (with the request id) and the
// error is returned. The body is compressed if the client accepts gzip.
func (e *Engine) Render(w http.ResponseWriter, r *http.Request, status int, name string, p *Page) error {
	if p.Lang == "" {
		p.Lang = "en"
	}
	b, err := e.current()
	var t *template.Template
	if err == nil {
		t, err = e.page(b, name, p.Lang, underAdminPrefix(r))
	}
	var buf bytes.Buffer
	if err == nil {
		p.Version = e.opts.Version
		p.ArtClass = e.opts.Art.Class()
		p.GameFont = e.opts.GameFont != nil
		err = t.ExecuteTemplate(&buf, name, p)
	}
	if err != nil {
		if p.RequestID == "" {
			p.RequestID = NewRequestID()
		}
		e.log.Error("web: rendering failed", "page", name, "request", p.RequestID, "error", err)
		WriteMinimalError(w, http.StatusInternalServerError, p.Lang, p.RequestID)
		return err
	}
	writeHTML(w, r, status, buf.Bytes())
	return nil
}

// writeHTML sends an HTML body, compressed if the client accepts it and if it exceeds 1 KiB.
func writeHTML(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Add("Vary", "Accept-Encoding")
	if len(body) >= 1024 && r != nil && acceptsGzip(r) {
		var zb bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&zb, gzip.BestSpeed)
		_, _ = zw.Write(body)
		_ = zw.Close()
		body = zb.Bytes()
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// acceptsGzip reports whether the client accepts gzip (q=0 read as a refusal).
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		params = strings.ReplaceAll(strings.TrimSpace(params), " ", "")
		return params != "q=0" && params != "q=0.0" && params != "q=0.00" && params != "q=0.000"
	}
	return false
}

// WriteMinimalError writes an error page without a template (fallback when rendering fails).
func WriteMinimalError(w http.ResponseWriter, status int, lang, requestID string) {
	title, msg := tr.T(lang, "Server error"), tr.T(lang, "Something went wrong. Please try again later.")
	if status == http.StatusNotFound {
		title, msg = tr.T(lang, "Page not found"), tr.T(lang, "This page does not exist.")
	}
	body := "<!doctype html><html lang=\"" + template.HTMLEscapeString(lang) + "\"><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>" + title + "</title>" +
		"<body><h1>" + title + "</h1><p>" + msg + "</p>"
	if requestID != "" {
		body += "<p>Ref. <code>" + template.HTMLEscapeString(requestID) + "</code></p>"
	}
	body += "</body></html>\n"
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
