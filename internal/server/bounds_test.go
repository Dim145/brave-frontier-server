package server

// Batch 128 (review 127, domain 1, and the server part of 6-01): what an anonymous request
// on the game port can cost in computation, memory and log is bounded.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"bfserver/internal/content"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/metrics"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// lockedBuffer is a test log read while the server writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Len()
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// 1-01: weaklyCanonical walked the path up from the end, rereading the whole path at each
// element: a quadratic cost (62 KiB: 6.5 s). It now walks forward from the root.
func TestWeaklyCanonicalLinear(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4000, 8000, 16000, 32000} {
		p := "/content/" + strings.Repeat("a/", n) + "x.png"
		start := time.Now()
		if outsideDocumentRoot(root, p) {
			t.Fatal("path rejected")
		}
		d := time.Since(start)
		t.Logf("%6d elements (%4d KiB): %v", n, len(p)>>10, d.Round(time.Microsecond))
		if d > time.Second {
			t.Errorf("%d elements (%d KiB): %v of computation for a single request", n, len(p)>>10, d.Round(time.Millisecond))
		}
	}
}

// weaklyCanonicalBefore is the algorithm from before batch 128 (from the end), the
// reference for the results.
func weaklyCanonicalBefore(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	existing, rest := abs, ""
	for {
		if resolved, err := storage.EvalSymlinks(existing); err == nil {
			return filepath.Clean(filepath.Join(resolved, rest)), nil
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return filepath.Clean(abs), nil
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
}

// 1-01: the new algorithm returns the same paths as the old one, symbolic links, broken
// links, files and ".." included.
func TestWeaklyCanonicalLikeBefore(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "racine")
	for _, d := range []string{"content/unit/img", "ailleurs/dedans", "mst"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(base, "dehors"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "content", "unit", "a.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"content/lien":      "../ailleurs",
		"content/sortie":    filepath.Join(base, "dehors"),
		"content/casse":     "nulle-part",
		"content/boucle":    ".",
		"content/unit/haut": "..",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Skip("symbolic links unavailable: " + err.Error())
		}
	}
	for _, p := range []string{
		"", "/", "/content", "/content/", "/content/unit/a.png", "/content/unit/a.png/x",
		"/content/absent/x.png", "/content/unit/img/absent.png", "/content/lien/dedans/x.png",
		"/content/lien/absent/y/z", "/content/sortie/x", "/content/sortie/../../racine/content",
		"/content/casse/x.png", "/content/boucle/boucle/boucle/unit/a.png", "/content/unit/haut/unit/haut/mst",
		"/content/../../dehors", "/content/../../../../../../etc/passwd", "/content/./unit//img/./x.png",
		"/content/unit/../../mst/Ver1_x.dat", "/content/" + strings.Repeat("a/", 50) + "x.png",
	} {
		got, err1 := weaklyCanonical(root + p)
		want, err2 := weaklyCanonicalBefore(root + p)
		if got != want || (err1 == nil) != (err2 == nil) {
			t.Errorf("%q: %q (%v), before %q (%v)", p, got, err1, want, err2)
		}
		if outsideDocumentRoot(root, p) != func() bool {
			rootC, _ := weaklyCanonicalBefore(root)
			rel, err := filepath.Rel(rootC, want)
			return err != nil || rel == ".." || strings.HasPrefix(rel, "../")
		}() {
			t.Errorf("%q: different rejection", p)
		}
	}
}

// 1-01, end to end: an anonymous 48 KiB GET through the real HTTP server.
func TestLongPathRequest(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	cs, err := content.New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(Deps{Log: quiet, Content: cs, ContentRoots: []string{root}, DocumentRoot: root}))
	defer ts.Close()
	p := "/content/" + strings.Repeat("a/", 24000) + "x.png"
	start := time.Now()
	resp, err := http.Get(ts.URL + p)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	d := time.Since(start)
	t.Logf("GET of %d KiB: status %d in %v", len(p)>>10, resp.StatusCode, d.Round(time.Millisecond))
	if d > time.Second {
		t.Errorf("an anonymous request of %d KiB keeps the server busy for %v", len(p)>>10, d.Round(time.Millisecond))
	}
	// Beyond PATH_MAX (4,096 bytes), no file can answer: the C++ rejection for a path
	// outside document_root, without drogon's page.
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("path of %d KiB: status %d", len(p)>>10, resp.StatusCode)
	}
}

// 1-03: each missing path chosen by the client stayed forever in content.Store.misses, and
// the first request wrote the whole path to the log.
func TestContentMissesBounded(t *testing.T) {
	var logs lockedBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	cs, err := content.New([]string{root}, log)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Log: log, Content: cs, ContentRoots: []string{root}, DocumentRoot: root})
	ts := httptest.NewServer(s)
	defer ts.Close()

	// 512 KiB: rejected before internal/content (longer than PATH_MAX); 4,000 bytes:
	// replacement image, as before, but the path is not kept.
	const n = 64
	for i := 0; i < n; i++ {
		for _, size := range []int{512 << 10, 4000} {
			p := "/content/" + strconv.Itoa(i) + strings.Repeat("a", size) + ".png"
			resp, err := http.Get(ts.URL + p)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if want := map[bool]int{true: http.StatusNotFound, false: http.StatusOK}[len(p) > kMaxWebPagePath]; resp.StatusCode != want {
				t.Fatalf("path of %d bytes: status %d, %d expected", len(p), resp.StatusCode, want)
			}
		}
	}
	const size = 512 << 10
	kept := 0
	for k := range cs.Misses() {
		kept += len(k)
	}
	t.Logf("%d requests of %d KiB: %d paths kept (%d KiB), log %d KiB",
		n, size>>10, len(cs.Misses()), kept>>10, logs.Len()>>10)
	if kept > 1<<20 {
		t.Errorf("content.Store.misses keeps %d MiB of client-chosen paths, unbounded", kept>>20)
	}
	if logs.Len() > 1<<20 {
		t.Errorf("log: %d MiB for %d anonymous requests", logs.Len()>>20, n)
	}
	// A real missing file is still recorded, once in the log.
	if r := do(s, http.MethodGet, "/content/unit/img/absent_1.png", ""); r.status != http.StatusOK {
		t.Fatalf("missing image: status %d", r.status)
	}
	do(s, http.MethodGet, "/content/unit/img/absent_1.png", "")
	if got := cs.Misses()["/content/unit/img/absent_1.png"]; got != 2 {
		t.Errorf("missing file counted %d times", got)
	}
}

// 1-04: with the session table full, each request without a known cookie swept the whole
// table under the global lock.
func TestSessionFullTableSweepBounded(t *testing.T) {
	m := newSessionManager(20 * time.Minute)
	now := time.Now()
	for i := 0; i < kMaxSessions; i++ {
		m.get("id-"+strconv.Itoa(i), now)
	}
	const calls = 200
	start := time.Now()
	for i := 0; i < calls; i++ {
		m.get("new-"+strconv.Itoa(i), now)
	}
	full := time.Since(start) / calls

	small := newSessionManager(20 * time.Minute)
	for i := 0; i < 1000; i++ {
		small.get("id-"+strconv.Itoa(i), now)
	}
	start = time.Now()
	for i := 0; i < calls; i++ {
		small.get("new-"+strconv.Itoa(i), now)
	}
	normal := time.Since(start) / calls
	t.Logf("get() of a new id: %v full table, %v normal table", full, normal)
	if full > 100*time.Microsecond {
		t.Errorf("full table: %v per request under the global lock (sweep of %d sessions each time)", full, kMaxSessions)
	}
	// Expired sessions always go, at the latest at the next sweep (one second).
	later := now.Add(21 * time.Minute)
	if s := m.get("after", later); s == nil || m.sessions["after"] == nil || len(m.sessions) != 1 {
		t.Errorf("after expiry: %d sessions kept", len(m.sessions))
	}
}

// 1-05 (and 1-08): an unknown request id (up to ~1 MiB, arbitrary bytes) became as is a
// handler name in the metrics and the "timing:" line of the log.
func TestUnknownRequestIDBounded(t *testing.T) {
	var logs lockedBuffer
	prev := handlers.Logger()
	handlers.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	defer handlers.SetLogger(prev)
	s, _ := testServer(t, nil)

	id := strings.Repeat("\xff", 256<<10) // non-UTF-8 bytes, accepted by the decoder
	body := `{"F4q6i9xe":{"Hhgi79M1":"` + id + `","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":"AAAA"}}`
	r := do(s, http.MethodPost, "/bf/gme/action.php", body)
	if r.status != http.StatusOK {
		t.Fatalf("status %d", r.status)
	}
	// The response does not change: the C++ one to a missing request, id echoed.
	if !bytes.Contains(r.body, []byte(featureUnavailable)) || !bytes.Contains(r.body, []byte(`"Hhgi79M1":"`)) {
		t.Errorf("response: %.200q", r.body)
	}
	var b bytes.Buffer
	metrics.Default.Write(&b)
	copies := strings.Count(b.String(), id[:64])
	t.Logf("one request of %d KiB: /metrics is %d KiB, log %d KiB", len(body)>>10, b.Len()>>10, logs.Len()>>10)
	if copies > 0 {
		t.Errorf("the raw id is a /metrics label (%d copies per scrape)", copies)
	}
	if !utf8.Valid(b.Bytes()) {
		t.Error("/metrics contains a non-UTF-8 label: Prometheus rejects the page")
	}
	if !strings.Contains(b.String(), `bf_game_requests_total{handler="unknown",result="error"}`) {
		t.Error("unknown request missing from the metrics")
	}
	if logs.Len() > 64<<10 {
		t.Errorf("log: %d KiB for an unknown request (timing: line unbounded)", logs.Len()>>10)
	}
	if !strings.Contains(logs.String(), "timing: ") {
		t.Error("timing: line missing")
	}
}

// featureUnavailable is the C++ message for a request missing from the table.
const featureUnavailable = "This feature isn't available on this server yet. Returning to Home."

// 1-09: on S3, a request with 200 disjoint ranges on a file of the static router cost 200
// GETs to the S3 service. Like drogon's static router, several ranges give the whole file;
// a single range is still served.
func TestMultiRangeS3(t *testing.T) {
	fake := storagetest.NewFakeS3(t, "bf-jeu")
	fake.Put("game_content/wallpaper/w.jpg", bytes.Repeat([]byte("x"), 100_000))
	fake.Put("game_content/content/.keep", []byte("k"))
	mount := filepath.Join(t.TempDir(), "data")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-jeu",
		Mount: mount, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	root := filepath.Join(mount, "game_content")
	cs, err := content.New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Log: quiet, Content: cs, ContentRoots: []string{root}, DocumentRoot: root,
		Feature: func() *packets.FeatureCheck { return &packets.FeatureCheck{} }})
	var ranges []string
	for i := 0; i < 200; i++ {
		ranges = append(ranges, fmt.Sprintf("%d-%d", i*400, i*400))
	}
	before := fake.Count("GET")
	r := do(s, http.MethodGet, "/wallpaper/w.jpg", "", "Range", "bytes="+strings.Join(ranges, ","))
	gets := fake.Count("GET") - before
	t.Logf("status %d, %d bytes, %d S3 GETs for one request", r.status, len(r.body), gets)
	if gets > 1 {
		t.Errorf("a multi-range request costs %d GETs to the S3 service", gets)
	}
	if r.status != http.StatusOK || len(r.body) != 100_000 {
		t.Errorf("several ranges: status %d, %d bytes (the whole file expected)", r.status, len(r.body))
	}
	// A single range: served as before.
	if r := do(s, http.MethodGet, "/wallpaper/w.jpg", "", "Range", "bytes=10-19"); r.status != http.StatusPartialContent || len(r.body) != 10 {
		t.Errorf("one range: status %d, %d bytes", r.status, len(r.body))
	}
}

// 1-08 and 6-01: an anonymous request to a missing path wrote its whole path to the log
// ("http" line of logRequest, Warn level for a 404).
func TestLogRequestPathBounded(t *testing.T) {
	var logs lockedBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	root := t.TempDir()
	ts := httptest.NewServer(New(Deps{Log: log, DocumentRoot: root}))
	defer ts.Close()
	p := "/x" + strings.Repeat("b", 900<<10)
	resp, err := http.Get(ts.URL + p)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	t.Logf("GET of %d KiB: status %d, log %d bytes: %s", len(p)>>10, resp.StatusCode, logs.Len(), logs.String())
	if logs.Len() > 4<<10 {
		t.Errorf("log: %d KiB for a single anonymous GET", logs.Len()>>10)
	}
	if !strings.Contains(logs.String(), "(+"+strconv.Itoa(len(p)-kMaxLoggedPath)+" bytes)") {
		t.Error("the cut length is not stated")
	}
}

// TestLogBoundedPerRequest (6-01, server part) checks that an anonymous request on the
// game port writes only one bounded log line, at info level by default, in text as in JSON,
// invalid bytes included. A real http.Server, a raw request over TCP; MaxHeaderBytes left at
// the net/http default (1 MiB): the bound comes from the log itself.
func TestLogBoundedPerRequest(t *testing.T) {
	const bound = 8 << 10 // 8 KiB of log per request: ample for a normal line
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			s, _ := testServer(t, nil)
			var j lockedBuffer
			opts := &slog.HandlerOptions{Level: slog.LevelInfo} // BF_LOG_LEVEL=info, the default
			var h slog.Handler = slog.NewTextHandler(&j, opts)
			if format == "json" {
				h = slog.NewJSONHandler(&j, opts)
			}
			s.log = slog.New(h)
			srv := httptest.NewUnstartedServer(s)
			srv.Config.ReadHeaderTimeout = 10 * time.Second
			srv.Start()
			defer srv.Close()
			for _, c := range []struct{ name, path string }{
				{"unknown path", "/" + strings.Repeat("A", 1_000_000)},
				{"invalid bytes", "/" + strings.Repeat("%FF", 330_000)},
				{"outside document_root", "/bf/web/../" + strings.Repeat("B", 1_000_000)},
			} {
				before := j.Len()
				conn, err := net.Dial("tcp", srv.Listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
				if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: bf.example.org\r\nConnection: close\r\n\r\n", c.path); err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				conn.Close()
				written := j.Len() - before
				t.Logf("%s: request line of %d bytes, status %d, %d bytes written to the log",
					c.name, len(c.path)+len("GET  HTTP/1.1"), resp.StatusCode, written)
				if written > bound {
					t.Errorf("%s: %d bytes of log for a single anonymous request (bound %d)", c.name, written, bound)
				}
			}
		})
	}
}

// 1-07: summonUnits.php (public, no account) recomputed its list on every GET (15.7 ms on
// the oracle's data). The text is kept for the current game week, one minute at most.
func TestSummonUnitsCached(t *testing.T) {
	calls := 0
	week := int64(0)
	s := New(Deps{Log: quiet, SummonUnitsJSON: func(now int64) string {
		calls++
		return `{"week":` + strconv.FormatInt(week, 10) + `}`
	}})
	clock := time.Unix(1_793_000_000, 0)
	s.now = func() time.Time { return clock }
	get := func() string {
		r := do(s, http.MethodGet, "/bf/gme/summonUnits.php", "")
		if r.status != http.StatusOK {
			t.Fatalf("status %d", r.status)
		}
		return string(r.body)
	}
	for i := 0; i < 100; i++ {
		if got := get(); got != `{"week":0}` {
			t.Fatalf("texte %q", got)
		}
	}
	if calls != 1 {
		t.Errorf("100 GETs: %d computations", calls)
	}
	// After one minute, recomputed (data reloaded in the meantime).
	week = 1
	clock = clock.Add(61 * time.Second)
	if got := get(); got != `{"week":1}` || calls != 2 {
		t.Errorf("after one minute: %q, %d computations", got, calls)
	}
	// Game week switch: recomputed right away.
	week = 2
	clock = time.Unix(gme.GameWeekStart(gme.GameWeekAt(clock.Unix())+1), 0)
	if got := get(); got != `{"week":2}` || calls != 3 {
		t.Errorf("new week: %q, %d computations", got, calls)
	}
}
