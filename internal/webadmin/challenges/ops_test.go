package challenges

// Operations: the metrics summary, read from the text that the server's registry really
// writes (internal/metrics), and the game files requested and missing.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/metrics"
)

// registryText returns what a registry writes on /metrics.
func registryText(reg *metrics.Registry) string {
	var b bytes.Buffer
	reg.Write(&b)
	return b.String()
}

// oddHandler is a handler name that the text format must escape.
const oddHandler = `odd"name\with` + "\nline"

// testRegistry returns MissionStart (20 requests, 2 errors, 18 at 2 ms, one at 40 ms, one
// at 3 s), a handler whose name must be escaped (one request of one minute), 7 sessions, and
// five HTTP requests on three routes including a 404.
func testRegistry() *metrics.Registry {
	reg := metrics.New()
	reg.SetSessionsFunc(func() int { return 7 })
	for i := 0; i < 18; i++ {
		reg.ObserveHandler("MissionStart", 2*time.Millisecond, false)
	}
	reg.ObserveHandler("MissionStart", 40*time.Millisecond, true)
	reg.ObserveHandler("MissionStart", 3*time.Second, true)
	reg.ObserveHandler(oddHandler, time.Minute, false)
	h := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/content/") {
			http.NotFound(w, r)
		}
	}), nil)
	for _, p := range []string{"/gme/action", "/gme/action", "/gme/action", "/content/x.png", "/users/12345"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	return reg
}

func TestMetricsSummary(t *testing.T) {
	v := summarize(metrics.Parse([]byte(registryText(testRegistry()))))
	if !v.Known || v.GameCalls != 21 || v.GameErrors != 2 || v.Sessions != 7 || v.HTTPCalls != 5 || v.HTTPErrors != 1 || v.InFlight != 0 {
		t.Fatalf("totals: %+v", v)
	}
	if v.ErrorRate != "9.5%" || v.Goroutines <= 0 || v.StartedAt <= 0 || v.Memory == "" || v.Heap == "" {
		t.Errorf("error share, run: %+v", v)
	}
	if len(v.Handlers) != 2 || len(v.MoreHandlers) != 0 {
		t.Fatalf("handlers: %+v", v.Handlers)
	}
	// 95 % of 20 requests: the nineteenth, in the 50 ms bucket.
	want := handlerStat{Name: "MissionStart", Calls: 20, Errors: 2, Rate: "10.0%", Mean: "153.8 ms", P95: "≤ 50 ms"}
	if v.Handlers[0] != want {
		t.Errorf("MissionStart: %+v, want %+v", v.Handlers[0], want)
	}
	// The escaped name comes back as is; one minute falls beyond the last bucket.
	want = handlerStat{Name: oddHandler, Calls: 1, Rate: "0.0%", Mean: "60 s", P95: "more than 30 s"}
	if v.Handlers[1] != want {
		t.Errorf("escaped name: %+v, want %+v", v.Handlers[1], want)
	}
	if len(v.Routes) != 3 {
		t.Fatalf("routes: %+v", v.Routes)
	}
	if r := v.Routes[0]; r.Route != "/gme/action" || r.Total != 3 || r.Errors != 0 || r.Codes != "200 × 3" || r.Mean == "—" || !strings.HasPrefix(r.P95, "≤ ") {
		t.Errorf("most called route: %+v", r)
	}
	// On equal counts, by name; the numeric segment is reduced to {id} by the registry.
	if r := v.Routes[1]; r.Route != "/content/x.png" || r.Total != 1 || r.Errors != 1 || r.Codes != "404 × 1" {
		t.Errorf("route in 404: %+v", r)
	}
	if r := v.Routes[2]; r.Route != "/users/{id}" || r.Errors != 0 {
		t.Errorf("route with an id: %+v", r)
	}

	// Beyond metricsTop, the next ones go into the collapsible section, the most called first.
	reg := metrics.New()
	for i := 0; i < metricsTop+2; i++ {
		for n := 0; n <= i; n++ {
			reg.ObserveHandler("H"+strconv.Itoa(i), time.Millisecond, false)
		}
	}
	v = summarize(metrics.Parse([]byte(registryText(reg))))
	if len(v.Handlers) != metricsTop || len(v.MoreHandlers) != 2 || v.Handlers[0].Name != "H"+strconv.Itoa(metricsTop+1) ||
		v.MoreHandlers[1].Name != "H0" || v.MoreHandlers[1].Calls != 1 {
		t.Errorf("folding: %d at once, %d folded, %+v", len(v.Handlers), len(v.MoreHandlers), v.MoreHandlers)
	}
	if v.Routes != nil || v.HTTPCalls != 0 || v.ErrorRate != "0.0%" {
		t.Errorf("without HTTP request: %+v", v)
	}
}

func TestParseMetricsLines(t *testing.T) {
	text := "# HELP x A help.\n# TYPE x gauge\n" +
		"go_goroutines 12\n" +
		"bf_game_requests_total{handler=\"A\",result=\"ok\"} 3\n" +
		"bf_game_requests_total{handler=\"a\\\\b\\\"c\\nd\",result=\"error\"} 1e+00\n" +
		"no_value\n" + "unreadable_value{x=\"y\"} abc\n" + "open_brace{x=\"y\n" + "{} 4\n" + "\n" +
		"bf_http_requests_in_flight +Inf\n"
	got := metrics.Parse([]byte(text))
	if len(got) != 5 {
		t.Fatalf("%d series read: %+v", len(got), got)
	}
	if got[0].Name != "go_goroutines" || got[0].Value != 12 || len(got[0].Labels) != 0 {
		t.Errorf("series without label: %+v", got[0])
	}
	if got[1].Labels["handler"] != "A" || got[1].Labels["result"] != "ok" || got[1].Value != 3 {
		t.Errorf("series with labels: %+v", got[1])
	}
	if got[2].Labels["handler"] != "a\\b\"c\nd" || got[2].Labels["result"] != "error" || got[2].Value != 1 {
		t.Errorf("escaped label: %+v", got[2])
	}
	if got[3].Name != "" || got[3].Value != 4 {
		t.Errorf("series without name: %+v", got[3])
	}
	// Nothing, or a text without series: metrics unknown, no panic.
	for _, empty := range []string{"", "# nothing\n", "\n\n"} {
		if v := summarize(metrics.Parse([]byte(empty))); v.Known || v.Handlers != nil || v.ErrorRate != "—" || v.GameMean != "—" {
			t.Errorf("%q: %+v", empty, v)
		}
	}
	// Formats.
	for v, want := range map[float64]string{0: "—", 0.0000004: "less than 1 µs", 0.000002: "2 µs", 0.0004: "400 µs", 0.005: "5 ms", 0.0125: "12.5 ms", 1: "1 s", 2.5: "2.5 s", 30: "30 s"} {
		if got := seconds(v); got != want {
			t.Errorf("seconds(%v) = %q, want %q", v, got, want)
		}
	}
	if got := megabytes(3 << 19); got != "1.5 MiB" {
		t.Errorf("megabytes: %q", got)
	}
	var h *histo
	if _, _, ok := h.quantile(0.95); ok || h.mean() != 0 {
		t.Error("missing histogram: no percentile")
	}
}

func TestMissServed(t *testing.T) {
	for p, want := range map[string]string{
		"/content/unit/img/unit_ills_thum_10011.png": "replacement image",
		"/content/banner/EVENT.PNG":                  "replacement image",
		"/content/a/b.jpg":                           "replacement image",
		"/content/a/b.jpeg":                          "replacement image",
		"/content/.DS_Store":                         "empty response",
		"/content/a/Thumbs.db":                       "empty response",
		"/mst/Ver3_F_UNIT_MST.dat":                   "404",
		"/content/sound/bgm.mp3":                     "404",
		"/content/no-extension":                      "404",
	} {
		if got := missServed(p); got != want {
			t.Errorf("missServed(%q) = %q, want %q", p, got, want)
		}
	}
	// Without a record: unknown.
	if rows, known, _ := (&module{}).missRows(context.Background()); known || rows != nil {
		t.Errorf("without a snapshot: %v, %v", rows, known)
	}
}

func TestOpsPages(t *testing.T) {
	e := newEnv(t)

	// Without a session: the login.
	for _, p := range []string{"/operations", "/operations/missing-files", "/operations/missing-files.txt"} {
		if r := e.browser().get(p); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/login") {
			t.Errorf("%s without a session: %d to %q", p, r.code, r.loc)
		}
	}

	// The reader reads everything: nothing is written here.
	v := e.viewer()
	r := v.get("/operations")
	checkPage(t, "unknown metrics", r, 200, "Server health", "Metrics unavailable", `href="/operations/missing-files"`,
		`<a href="/operations" aria-current="page">`, "Operations")
	r = v.get("/operations/missing-files")
	checkPage(t, "no gap", r, 200, "Missing files", "No missing file", "dlc_404.log", "Filling a gap",
		`<a href="/operations/missing-files" aria-current="page">`)
	absent(t, "no gap", r, "Filter by path", "Download the whole list")

	// The metrics: the registry's text, summarised.
	e.setMetrics(registryText(testRegistry()))
	r = v.get("/operations")
	checkPage(t, "metrics", r, 200, "Game requests by handler", "MissionStart", "153.8 ms", "≤ 50 ms", "10.0%",
		"more than 30 s", "Players in the game", "<strong>7</strong>", "too few requests to judge", "9.5%", "HTTP requests by route", "/gme/action", "200 × 3", "404 × 1",
		"/users/{id}", "Tasks in progress", "MiB", "normal: up to")
	absent(t, "metrics", r, "Metrics unavailable", "See the", oddHandler)
	// The name to escape comes out escaped, without breaking the page.
	if !strings.Contains(r.body, "odd&#34;name\\with") {
		t.Error("the handler name is not escaped as expected")
	}
	before(t, "handlers", r.body, ">MissionStart<", "odd&#34;name")

	// The missing files: the most requested first, what the client received.
	e.setMisses(map[string]int{
		"/content/unit/img/unit_ills_thum_10011.png": 12,
		"/mst/Ver3_F_UNIT_MST.dat":                   40,
		"/content/.DS_Store":                         3,
		"/content/<script>alert(1)</script>.jpg":     1,
		"/content/next\nline\there.dat":              2,
	})
	r = v.get("/operations/missing-files")
	checkPage(t, "gaps", r, 200, "/mst/Ver3_F_UNIT_MST.dat", "unit_ills_thum_10011.png", "replacement image", "empty response",
		"Filter by path", `href="/operations/missing-files.txt"`, "&lt;script&gt;alert(1)&lt;/script&gt;.jpg",
		`<span class="stat-value">5</span>`, `<span class="stat-value">58</span>`, `<span class="stat-value">2</span>`)
	absent(t, "gaps", r, "<script>alert(1)", "No missing file", "Page 1 of")
	before(t, "order of the gaps", r.body, "Ver3_F_UNIT_MST.dat", "unit_ills_thum_10011.png")
	before(t, "order of the gaps", r.body, "unit_ills_thum_10011.png", "/content/.DS_Store")
	if n := strings.Count(r.body, `<td data-label="Requests" class="num">`); n != 5 {
		t.Errorf("%d row(s), want 5", n)
	}

	// The filter: case-insensitive, on the path.
	r = v.get("/operations/missing-files?filter=UNIT")
	checkPage(t, "filter", r, 200, "2 file(s) out of 5", "Ver3_F_UNIT_MST.dat", "unit_ills_thum_10011.png", `value="UNIT"`, "All the files")
	absent(t, "filter", r, ".DS_Store</th>")
	r = v.get("/operations/missing-files?filter=introuvable")
	checkPage(t, "filter without result", r, 200, "No file matches", "All the files")

	// The list as text: one line per file, by path, tabs and line breaks neutralised.
	res, err := v.c.Get(e.srv.URL + "/operations/missing-files.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	wantText := "3\t/content/.DS_Store\n" + "1\t/content/<script>alert(1)</script>.jpg\n" + "2\t/content/next line here.dat\n" +
		"12\t/content/unit/img/unit_ills_thum_10011.png\n" + "40\t/mst/Ver3_F_UNIT_MST.dat\n"
	if res.StatusCode != 200 || string(body) != wantText {
		t.Errorf("text list: %d\n%q\nwant\n%q", res.StatusCode, body, wantText)
	}
	if ct, cd := res.Header.Get("Content-Type"), res.Header.Get("Content-Disposition"); ct != "text/plain; charset=utf-8" ||
		cd != `attachment; filename="missing-files.txt"` {
		t.Errorf("headers of the list: %q, %q", ct, cd)
	}

	// The pages: 30 files per page, the filter kept in the links.
	many := map[string]int{"/content/other.dat": 1}
	for i := 0; i < 120; i++ {
		many["/content/img/f"+strconv.Itoa(1000+i)+".png"] = 200 - i
	}
	e.setMisses(many)
	r = v.get("/operations/missing-files")
	checkPage(t, "page 1", r, 200, "Page 1 of 5 · 121 result(s)", "f1000.png", "f1029.png", `href="/operations/missing-files?page=2"`)
	absent(t, "page 1", r, "f1030.png")
	if n := strings.Count(r.body, `<td data-label="Requests" class="num">`); n != missesPerPage {
		t.Errorf("page 1: %d row(s)", n)
	}
	r = v.get("/operations/missing-files?filter=png&page=4")
	checkPage(t, "filtered page 4", r, 200, "Page 4 of 4 · 120 result(s)", "f1090.png", "f1119.png",
		`href="/operations/missing-files?filter=png&amp;page=3"`, "120 file(s) out of 121")
	absent(t, "filtered page 4", r, "other.dat</th>", "f1089.png")
	// A page out of bounds: the last one.
	checkPage(t, "page out of bounds", v.get("/operations/missing-files?page=99"), 200, "Page 5 of 5", "other.dat")

	// The menu carries the section, and the challenges pages do not change.
	checkPage(t, "menu", v.get("/challenges"), 200, `href="/operations"`, "Server health")
}

// TestOpsRecordAndReload checks the record of the missing files (extension X24): the files
// still missing first, then those found again with what the phones were told (X25); the text
// list keeps the files still missing. And the reload of the game files (extension X23): its
// report, the button for content.write only, the reload asked and logged by name.
func TestOpsRecordAndReload(t *testing.T) {
	e := newEnv(t)
	at := func(s int64) time.Time { return time.Unix(t0+s, 0) }
	e.setMisses(map[string]int{"/content/memory-only.png": 9})
	e.setRecord([]content.MissRecord{
		{Path: "/content/unit/u1.png", FirstSeen: at(-7200), LastSeen: at(-60), Requests: 4},
		{Path: "/mst/Ver3_F_X.dat", FirstSeen: at(-7200), LastSeen: at(-120), Requests: 11},
		{Path: "/content/unit/u2.png", FirstSeen: at(-9000), LastSeen: at(-3600), Requests: 2, Found: at(-600), Announced: 10123},
		{Path: "/content/unit/u3.jpg", FirstSeen: at(-9000), LastSeen: at(-3600), Requests: 1, Found: at(-60)},
		{Path: "/content/sound/a.mp3", FirstSeen: at(-9000), LastSeen: at(-3600), Requests: 1, Found: at(-30)},
	})
	v := e.viewer()
	r := v.get("/operations/missing-files")
	checkPage(t, "record", r, 200, "Found again", "since the record began", "still missing", "u1.png", "Ver3_F_X.dat",
		"phones told (F_RELOAD_FILE_MST row 10123)", "phones told within 5 minutes", "Reload of the game files",
		"No reload since the startup.", "Next automatic reload")
	absent(t, "record", r, "memory-only.png", "Reload the game files now", "phones not told")
	before(t, "missing first", r.body, "Ver3_F_X.dat", "u1.png")
	before(t, "then found again, the latest first", r.body, "u1.png", "a.mp3")
	before(t, "found again, the latest first", r.body, "a.mp3", "u3.jpg")
	before(t, "found again, the latest first", r.body, "u3.jpg", "u2.png")
	if n := strings.Count(r.body, "phones told"); n != 2 {
		t.Errorf("%d phone notes, want 2 (images only)", n)
	}

	res, err := v.c.Get(e.srv.URL + "/operations/missing-files.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if want := "4\t/content/unit/u1.png\n11\t/mst/Ver3_F_X.dat\n"; string(body) != want {
		t.Errorf("text list: %q, want %q", body, want)
	}

	// The viewer cannot reload; the editor can, and the report follows.
	if r := v.post("/operations/missing-files", "/operations/missing-files/reload", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("viewer reload: %d", r.code)
	}
	m := e.manager()
	r = m.get("/operations/missing-files")
	checkPage(t, "editor", r, 200, "Reload the game files now", `action="/operations/missing-files/reload"`)
	r = m.post("/operations/missing-files", "/operations/missing-files/reload", url.Values{})
	if r.code != http.StatusSeeOther || r.loc != "/operations/missing-files?done=reload" {
		t.Fatalf("reload: %d to %q", r.code, r.loc)
	}
	e.opsMu.Lock()
	reloads := slices.Clone(e.reloads)
	e.opsMu.Unlock()
	if len(reloads) != 1 || reloads[0] != "admin manager" {
		t.Errorf("reloads: %q", reloads)
	}
	r = m.get(r.loc)
	checkPage(t, "report", r, 200, "The game files are reloaded", "admin manager", "1,234 object(s): 3 added, 0 removed, 0 changed",
		"900 file(s), 850 name(s): 2 new, 0 gone")
}

// TestOpsStandIns checks the files a stand-in serves (extension X42) on the missing files page:
// they stay among the files still wanted, apart from the missing ones and from those found
// again, with their kind and since when; the state filter; the text list names them; what the
// phones were told only when a phone had asked for the image; what the declarations leave to
// look at. And without a record, the stand-ins of the index next to the list in memory.
func TestOpsStandIns(t *testing.T) {
	e := newEnv(t)
	at := func(s int64) time.Time { return time.Unix(t0+s, 0) }
	e.setRecord([]content.MissRecord{
		{Path: "/content/unit/u1.png", FirstSeen: at(-7200), LastSeen: at(-60), Requests: 4},
		{Path: "/content/event/2019_Winter_M02.txt", FirstSeen: at(-7200), LastSeen: at(-3600), Requests: 6, Found: at(-1800), StandIn: content.KindEmptyScene},
		{Path: "/content/event/Easter2018_01.txt", FirstSeen: at(-1800), LastSeen: at(-1800), Found: at(-1800), StandIn: content.KindEmptyScene},
		{Path: "/content/event/FR7_2_1c.txt", FirstSeen: at(-1800), LastSeen: at(-1800), Found: at(-1800), StandIn: content.KindCopy,
			Declared: true, Note: "byte copy of FR7_2_1a.txt"},
		{Path: "/content/unit/asked.png", FirstSeen: at(-9000), LastSeen: at(-3600), Requests: 2, Found: at(-1800), StandIn: content.KindFillerImage, Announced: 10200},
		{Path: "/content/unit/never.png", FirstSeen: at(-1800), LastSeen: at(-1800), Found: at(-1800), StandIn: content.KindFillerImage},
		{Path: "/content/unit/u2.png", FirstSeen: at(-9000), LastSeen: at(-3600), Requests: 2, Found: at(-600), Announced: 10123},
		// A better stand-in took the place of an empty scene; an original, of its stand-in.
		{Path: "/content/event/Easter2018_02.txt", FirstSeen: at(-9000), LastSeen: at(-9000), Found: at(-900), StandIn: content.KindAssembled,
			Replaced: content.KindEmptyScene, Announced: 10250},
		{Path: "/content/event/FT2_Outro.txt", FirstSeen: at(-9000), LastSeen: at(-9000), Found: at(-300), Replaced: content.KindAssembled},
	})
	e.setStandIns(nil, []string{"game/content/event/old.txt: the file served has another content"},
		[]string{`game/stand-ins.json: file 2 ("x"): sha256 must be the SHA-256 of the stand-in, 64 hexadecimal digits`})
	v := e.viewer()
	r := v.get("/operations/missing-files")
	checkPage(t, "stand-ins", r, 200, "still wanted: missing, or served by a stand-in", "served, the original still wanted",
		"original wanted", "empty scene", "copy of another file", "filler image", "declared in stand-ins.json", "byte copy of FR7_2_1a.txt",
		"never while it was missing", "stand-in since", "phones told (F_RELOAD_FILE_MST row 10200)",
		"assembled scene", "phones told (F_RELOAD_FILE_MST row 10250)", "in place of a stand-in", "phones told within 5 minutes",
		"A phone keeps a stand-in it downloaded too, script or image.",
		"Download the list of the files still wanted (text)", `href="/operations/missing-files?state=stand-in"`,
		"the file served has another content", "declarations not used", "sha256 must be the SHA-256",
		"then those a stand-in serves")
	// Seven files still wanted (one missing, six served by a stand-in), two found again.
	for _, tile := range []string{`<span class="stat-value">7</span><span class="stat-hint">still wanted`, `<span class="stat-value">6</span><span class="stat-hint">served, the original still wanted`,
		`<span class="stat-value">2</span><span class="stat-hint">served since`} {
		if !strings.Contains(r.body, tile) {
			t.Errorf("tile %q missing", tile)
		}
	}
	before(t, "missing first", r.body, "u1.png</th>", "2019_Winter_M02.txt</th>")
	before(t, "stand-ins, the most requested first", r.body, "2019_Winter_M02.txt</th>", "asked.png</th>")
	before(t, "then found again", r.body, "never.png</th>", "u2.png</th>")
	// The phones: told for the image they asked for and for the one found again, not for the
	// image nobody asked for (no phone holds a replacement); told for the two scripts that took
	// the place of a stand-in, not for the other scripts.
	if n := strings.Count(r.body, "phones told"); n != 4 {
		t.Errorf("%d phone notes, want 4", n)
	}
	// The original that took the place of a stand-in nobody had asked for while the file was
	// missing: the phones received that stand-in, not a 404.
	if i := strings.Index(r.body, "FT2_Outro.txt</th>"); i < 0 {
		t.Error("row of FT2_Outro.txt missing")
	} else if row := r.body[i : i+strings.Index(r.body[i:], "</tr>")]; !strings.Contains(row, "assembled scene") || strings.Contains(row, "404") {
		t.Errorf("row of FT2_Outro.txt: %s", row)
	}

	// The state filter, alone and with the path filter.
	r = v.get("/operations/missing-files?state=stand-in")
	checkPage(t, "state filter", r, 200, "Easter2018_01.txt</th>", "6 file(s) out of 9", `aria-current="true"`, `name="state" value="stand-in"`)
	absent(t, "state filter", r, "u1.png</th>", "u2.png</th>")
	r = v.get("/operations/missing-files?state=stand-in&filter=event")
	checkPage(t, "both filters", r, 200, "FR7_2_1c.txt</th>", "4 file(s) out of 9")
	absent(t, "both filters", r, "asked.png</th>")
	checkPage(t, "unknown state", v.get("/operations/missing-files?state=nope"), 200, "u1.png</th>", "u2.png</th>")
	absent(t, "missing only", v.get("/operations/missing-files?state=missing"), "2019_Winter_M02.txt</th>", "u2.png</th>")

	res, err := v.c.Get(e.srv.URL + "/operations/missing-files.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	want := "6\t/content/event/2019_Winter_M02.txt\tstand-in:empty-scene\n0\t/content/event/Easter2018_01.txt\tstand-in:empty-scene\n" +
		"0\t/content/event/Easter2018_02.txt\tstand-in:assembled\n0\t/content/event/FR7_2_1c.txt\tstand-in:copy\n2\t/content/unit/asked.png\tstand-in:filler-image\n" +
		"0\t/content/unit/never.png\tstand-in:filler-image\n4\t/content/unit/u1.png\n"
	if string(body) != want {
		t.Errorf("text list: %q, want %q", body, want)
	}

	// Without a record: the list in memory, and the stand-ins the index knows.
	e2 := newEnv(t)
	e2.setMisses(map[string]int{"/content/unit/u9.png": 3})
	e2.setStandIns([]content.StandIn{{Path: "/content/event/GuiltyGear17_01.txt", Kind: content.KindEmptyScene},
		{Path: "/content/dungeon/d.jpg", Kind: content.KindCopy, Declared: true}}, nil, nil)
	r = e2.viewer().get("/operations/missing-files")
	checkPage(t, "without a record", r, 200, "u9.png</th>", "GuiltyGear17_01.txt</th>", "d.jpg</th>", "original wanted", "empty scene",
		"declared in stand-ins.json", `<span class="stat-value">3</span><span class="stat-hint">still wanted`)
	absent(t, "without a record", r, "Found again", "stand-in since")

	// No stand-in: the page of before X42.
	e3 := newEnv(t)
	e3.setRecord([]content.MissRecord{{Path: "/content/unit/u1.png", FirstSeen: at(-7200), LastSeen: at(-60), Requests: 4}})
	r = e3.viewer().get("/operations/missing-files")
	checkPage(t, "no stand-in", r, 200, "still missing", "Download the list of the files still missing (text)")
	absent(t, "no stand-in", r, "original wanted", "state=stand-in", "title-stand-ins")
}
