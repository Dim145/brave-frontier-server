package web

// Embedded static resources (static/): style sheets concatenated per space, scripts, fonts and
// icons, served under /static/ with a fingerprint of their content in the name, compressed once
// in memory, with an immutable cache. Game images (/static/art/…) come from the content, at run
// time (gameart.go).

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/storage"
)

// cssBundles lists the style sheets of each space, in concatenation order.
var cssBundles = map[string][]string{
	"admin.css":  {"css/tokens.css", "css/fonts.css", "css/base.css", "css/layout.css", "css/components.css", "css/admin.css"},
	"public.css": {"css/tokens.css", "css/fonts.css", "css/base.css", "css/layout.css", "css/components.css", "css/public.css"},
	"game.css":   {"css/tokens.css", "css/fonts.css", "css/base.css", "css/components.css", "css/game.css"},
}

// asset is a resource ready to serve.
type asset struct {
	ctype string
	body  []byte
	gz    []byte // nil: no compressed variant
	etag  string
	// rel is a style sheet whose /static/… addresses are relative, served under the admin
	// prefix (prefix.go); nil: the resource as is everywhere.
	rel *asset
}

// Assets holds the resources of one generation, by public path.
type Assets struct {
	files   map[string]*asset // "/static/admin.1a2b3c4d.css" -> resource
	logical map[string]string // "admin.css" -> "/static/admin.1a2b3c4d.css"
	art     *Art
	built   time.Time
}

// GameFont is the game font supplied by the operator (BF_WEB_GAME_FONT), read once at startup
// from the disk or the bucket (internal/storage). Never embedded.
type GameFont struct {
	Data   []byte
	Format string // woff2, woff, truetype, opentype
	Ext    string
}

// LoadGameFont reads the game font; the format comes from the extension.
func LoadGameFont(p string) (*GameFont, error) {
	ext := strings.ToLower(path.Ext(p))
	formats := map[string]string{".woff2": "woff2", ".woff": "woff", ".ttf": "truetype", ".otf": "opentype"}
	format, ok := formats[ext]
	if !ok {
		return nil, fmt.Errorf("BF_WEB_GAME_FONT: woff2, woff, ttf or otf expected, not %q", ext)
	}
	data, err := storage.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("BF_WEB_GAME_FONT: %w", err)
	}
	if len(data) == 0 || len(data) > 32<<20 {
		return nil, fmt.Errorf("BF_WEB_GAME_FONT: invalid size (%d bytes)", len(data))
	}
	return &GameFont{Data: data, Format: format, Ext: ext}, nil
}

func sum8(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:4])
}

// fingerprinted maps "css/x.css" to "/static/css/x.<sha8>.css".
func fingerprinted(name string, body []byte) string {
	ext := path.Ext(name)
	return "/static/" + strings.TrimSuffix(name, ext) + "." + sum8(body) + ext
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

func compressible(ctype string) bool {
	return strings.HasPrefix(ctype, "text/") || ctype == "image/svg+xml" || ctype == "application/json"
}

func newAsset(name string, body []byte) *asset {
	a := &asset{ctype: contentType(name), body: body, etag: `"` + sum8(body) + `"`}
	if compressible(a.ctype) && len(body) >= 256 {
		var b bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		_, _ = zw.Write(body)
		_ = zw.Close()
		if b.Len() < len(body) {
			a.gz = b.Bytes()
		}
	}
	return a
}

// buildAssets prepares the resources of static/ (fsys), the game font and the concatenated
// style sheets; relative: each sheet also gets its variant with relative addresses.
func buildAssets(fsys fs.FS, font *GameFont, art *Art, relative bool) (*Assets, error) {
	a := &Assets{files: map[string]*asset{}, logical: map[string]string{}, art: art, built: time.Now()}
	add := func(logical string, body []byte) {
		p := fingerprinted(logical, body)
		a.files[p] = newAsset(logical, body)
		a.logical[logical] = p
	}
	// 1. The files as they are (fonts, icons, scripts…), except style sheets.
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasPrefix(p, "css/") || strings.HasSuffix(p, ".md") {
			return nil
		}
		body, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		add(p, body)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 2. The game font, if it is supplied.
	fontFace := ""
	if font != nil {
		add("fonts/game"+font.Ext, font.Data)
		fontFace = "@font-face{font-family:\"BF Game\";src:url(" + a.logical["fonts/game"+font.Ext] +
			") format(\"" + font.Format + "\");font-display:swap}\n"
	}
	// 3. The style sheets of each space: concatenated, with the /static/… addresses of static/
	//    replaced by their fingerprinted name.
	names := make([]string, 0, len(cssBundles))
	for name := range cssBundles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		var b strings.Builder
		b.WriteString("/* Brave Frontier, private server: " + name + " (generated at startup from internal/web/static/css) */\n")
		for _, part := range cssBundles[name] {
			text, err := fs.ReadFile(fsys, part)
			if err != nil {
				return nil, fmt.Errorf("web: stylesheet %s: %w", part, err)
			}
			b.Write(text)
			b.WriteString("\n")
			if part == "css/fonts.css" {
				b.WriteString(fontFace)
			}
		}
		css := b.String()
		for logical, p := range a.logical {
			css = strings.ReplaceAll(css, "url(/static/"+logical+")", "url("+p+")")
		}
		add(name, []byte(css))
		if relative {
			a.files[a.logical[name]].rel = newAsset(name, []byte(relativeCSS(css)))
		}
	}
	return a, nil
}

// relativeCSS returns the sheet with its /static/… addresses made relative to /static/, where
// all sheets are served (/static/admin.<fingerprint>.css): "url(fonts/x.woff2)" leads to
// /static/fonts/x.woff2 without a prefix, to /admin/static/fonts/x.woff2 under /admin.
func relativeCSS(css string) string {
	for _, q := range []string{"", `"`, "'"} {
		css = strings.ReplaceAll(css, "url("+q+"/static/", "url("+q)
	}
	return css
}

// URL returns the public path of a logical resource ("admin.css", "js/admin.js"), "" if it
// does not exist.
func (a *Assets) URL(logical string) string { return a.logical[logical] }

// Has reports whether the path is a resource (or a game image that is present).
func (a *Assets) Has(p string) bool {
	if _, ok := a.files[p]; ok {
		return true
	}
	if key, ok := strings.CutPrefix(p, "/static/art/"); ok {
		return a.art.serveable(key)
	}
	return false
}

// Size returns the size of a logical resource, raw and compressed (budget tests).
func (a *Assets) Size(logical string) (raw, gz int) {
	f := a.files[a.logical[logical]]
	if f == nil {
		return 0, 0
	}
	if f.gz == nil {
		return len(f.body), len(f.body)
	}
	return len(f.body), len(f.gz)
}

// Paths returns the public paths, sorted (tests).
func (a *Assets) Paths() []string {
	out := make([]string, 0, len(a.files))
	for p := range a.files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ServeHTTP serves a resource: GET or HEAD, If-None-Match, gzip variant. An unknown path
// returns 404. The security headers are set by the serving space. Under the admin prefix
// (UnderAdminPrefix), a style sheet is served in its variant with relative addresses.
func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if key, ok := strings.CutPrefix(r.URL.Path, "/static/art/"); ok {
		a.art.serve(w, r, key)
		return
	}
	f := a.files[r.URL.Path]
	if f == nil {
		http.NotFound(w, r)
		return
	}
	if f.rel != nil && underAdminPrefix(r) {
		f = f.rel
	}
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("ETag", f.etag)
	h.Set("X-Content-Type-Options", "nosniff")
	if f.gz != nil {
		h.Add("Vary", "Accept-Encoding")
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, f.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := f.body
	if f.gz != nil && acceptsGzip(r) {
		body = f.gz
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// etagMatch reports whether If-None-Match contains the ETag (or "*").
func etagMatch(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		part = strings.TrimPrefix(part, "W/")
		if part == "*" || part == etag {
			return true
		}
	}
	return false
}
