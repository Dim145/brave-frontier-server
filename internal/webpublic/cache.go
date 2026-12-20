package webpublic

// Render cache (plan § 6.2): a rendered page is kept by path, language and parameters, 60 s
// at most (30 s for the home page and the status, whose counters live 30 s). An entry is only
// valid for the generation that produced it (world.gen): a game switch, a hot reload of the
// rules or of the announcements, a modified text or a replaced catalog change the generation
// and discard it at once. The table is bounded; only the compressed body is kept.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxCached is the number of pages kept.
const maxCached = 512

// entry is a rendered page.
type entry struct {
	status  int
	raw     []byte // body as is, when it is too short to be compressed
	gz      []byte // gzip body (above 1 KiB)
	etag    string
	ctype   string // content type; "": an HTML page
	gen     uint64
	expires time.Time
}

// newEntry returns a rendered page, compressed once.
func newEntry(status int, body []byte) *entry {
	sum := sha256.Sum256(body)
	e := &entry{status: status, etag: `W/"` + hex.EncodeToString(sum[:8]) + `"`}
	if len(body) < 1024 {
		e.raw = body
		return e
	}
	var b bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&b, gzip.DefaultCompression)
	_, _ = zw.Write(body)
	_ = zw.Close()
	e.gz = b.Bytes()
	return e
}

// plain returns the uncompressed body.
func (e *entry) plain() []byte {
	if e.gz == nil {
		return e.raw
	}
	zr, err := gzip.NewReader(bytes.NewReader(e.gz))
	if err != nil {
		return nil
	}
	body, _ := io.ReadAll(zr)
	return body
}

// write sends the page: 304 if the client already has it (If-None-Match), compressed if it
// accepts it.
func (e *entry) write(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	ctype := e.ctype
	if ctype == "" {
		ctype = "text/html; charset=utf-8"
	}
	h.Set("Content-Type", ctype)
	h.Add("Vary", "Accept-Encoding")
	if e.status == http.StatusOK {
		h.Set("ETag", e.etag)
		if etagMatch(r.Header.Get("If-None-Match"), e.etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	body := e.raw
	if e.gz != nil {
		if acceptsGzip(r) {
			body = e.gz
			h.Set("Content-Encoding", "gzip")
		} else {
			body = e.plain()
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(e.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// etagMatch reports whether the If-None-Match header cites this fingerprint (weak comparison).
func etagMatch(header, etag string) bool {
	if header == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == want {
			return true
		}
	}
	return false
}

// acceptsGzip reports whether the client accepts gzip (q=0 taken as a rejection).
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

// renderCache holds the rendered pages, by key. An off cache keeps nothing: in development
// mode (BF_WEB_DEV_DIR) a page kept for a minute would still point at the address of a style
// sheet or script that changed on disk since, which then answers 404.
type renderCache struct {
	mu  sync.Mutex
	max int
	off bool
	m   map[string]*entry
}

func newRenderCache(max int) *renderCache {
	return &renderCache{max: max, m: map[string]*entry{}}
}

// get returns the page kept under key, if it is of generation gen and still fresh.
func (c *renderCache) get(key string, gen uint64, now time.Time) *entry {
	if c.off {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[key]
	if e == nil {
		return nil
	}
	if e.gen != gen || !now.Before(e.expires) {
		delete(c.m, key)
		return nil
	}
	return e
}

// put keeps the page. Table full: the stale entries go first, then an eighth of the others.
func (c *renderCache) put(key string, e *entry, now time.Time) {
	if c.off {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; !ok && len(c.m) >= c.max {
		for k, old := range c.m {
			if old.gen != e.gen || !now.Before(old.expires) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= c.max {
			drop := c.max/8 + 1
			for k := range c.m {
				delete(c.m, k)
				if drop--; drop == 0 {
					break
				}
			}
		}
	}
	c.m[key] = e
}

func (c *renderCache) clear() {
	c.mu.Lock()
	c.m = map[string]*entry{}
	c.mu.Unlock()
}

func (c *renderCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// capture is a response kept in memory (the engine's render, before caching).
type capture struct {
	h    http.Header
	code int
	b    bytes.Buffer
}

func newCapture() *capture { return &capture{h: http.Header{}, code: http.StatusOK} }

func (c *capture) Header() http.Header         { return c.h }
func (c *capture) Write(p []byte) (int, error) { return c.b.Write(p) }
func (c *capture) WriteHeader(code int)        { c.code = code }
