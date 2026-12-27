package challenges

// Operations: a summary of the server metrics (the series of /metrics, read from the
// process registry and summarised here: game requests by handler, errors, durations, HTTP
// by route, sessions, Go runtime) and the "Missing files" page (the game files requested and
// missing, recorded by internal/content: the equivalent of dlc_404.log, with the number of
// requests). The metrics live in memory since the process started; the missing files are kept in
// the database (extension X24), with the reload of the game files (extension X23).

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/content"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/metrics"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// ---- Metrics ----------------------------------------------------------------------------

// histo is a cumulative histogram (le bounds, counts), its sum and its count.
type histo struct {
	bounds []float64 // +Inf: -1
	counts []float64
	sum    float64
	count  float64
}

// quantile returns the bound of the first bucket that holds the share q of the observations;
// ok false without observations; over true when it falls beyond the last bounded bucket,
// whose bound is then bound.
func (h *histo) quantile(q float64) (bound float64, over, ok bool) {
	if h == nil || h.count <= 0 {
		return 0, false, false
	}
	want := q * h.count
	var last float64
	for i, c := range h.counts {
		if h.bounds[i] < 0 {
			break
		}
		if c >= want {
			return h.bounds[i], false, true
		}
		last = h.bounds[i]
	}
	return last, true, true
}

func (h *histo) mean() float64 {
	if h == nil || h.count <= 0 {
		return 0
	}
	return h.sum / h.count
}

// decimal formats a number with at most prec decimals, in the language lang ("0.4", "12",
// "2.5"; French "0,4", "2,5").
func decimal(lang string, v float64, prec int) string {
	s := strconv.FormatFloat(v, 'f', prec, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if lang == "fr" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

// secondsText formats a duration in seconds, readable, in the language lang ("40 µs",
// "12.5 ms", "1.5 s"); a dash for zero.
func secondsText(lang string, v float64) string {
	switch {
	case v <= 0:
		return "—"
	case v < 0.000001:
		return tr.T(lang, "less than 1 µs")
	case v < 0.001:
		return decimal(lang, v*1e6, 0) + " µs"
	case v < 1:
		return decimal(lang, v*1000, 1) + " ms"
	}
	return decimal(lang, v, 2) + " s"
}

// percent formats a share in percent ("1.3%"; French "1,3 %", narrow no-break space); a
// dash without a total.
func percent(lang string, part, whole float64) string {
	if whole <= 0 {
		return "—"
	}
	return web.Percent(lang, part*100/whole)
}

// megabytesText formats a size in mebibytes ("1.5 MiB", French "1,5 Mio").
func megabytesText(lang string, v float64) string {
	return tr.T(lang, "%s MiB", decimal(lang, v/(1<<20), 1))
}

type handlerStat struct {
	Name   string
	Calls  int64
	Errors int64
	Rate   string // error share
	Mean   string
	P95    string // bound of the bucket that holds 95 % of the requests
}

type routeStat struct {
	Route  string
	Total  int64
	Errors int64 // 4xx and 5xx
	Codes  string
	Mean   string
	P95    string
}

type metricsView struct {
	Health     *healthView // health.go; nil without the diagnostics
	Tabs       []tab
	Known      bool
	GameCalls  int64
	GameErrors int64
	ErrorRate  string
	GameMean   string
	HTTPCalls  int64
	HTTPErrors int64
	InFlight   int64
	Sessions   int64
	Goroutines int64
	Heap       string
	Memory     string
	GCs        int64
	StartedAt  int64
	// The handlers and the routes, the most called first: the first ones up front, the
	// next ones in a collapsible section.
	Handlers     []handlerStat
	MoreHandlers []handlerStat
	Routes       []routeStat
	MoreRoutes   []routeStat
}

// metricsTop is the number of rows shown up front; the next ones are in a collapsible section.
const metricsTop = 6

func p95Text(lang string, h *histo) string {
	bound, over, ok := h.quantile(0.95)
	switch {
	case !ok:
		return "—"
	case over:
		return tr.T(lang, "more than %s", secondsText(lang, bound))
	}
	return "≤ " + secondsText(lang, bound)
}

// summarizeIn returns the summary of the series, its texts in the language lang.
func summarizeIn(lang string, samples []metrics.Series) metricsView {
	v := metricsView{Known: len(samples) > 0}
	type hstat struct {
		ok, failed float64
		dur        *histo
	}
	handlers := map[string]*hstat{}
	handler := func(name string) *hstat {
		if handlers[name] == nil {
			handlers[name] = &hstat{dur: &histo{}}
		}
		return handlers[name]
	}
	type rstat struct {
		codes map[string]float64
		dur   *histo
	}
	routes := map[string]*rstat{}
	route := func(name string) *rstat {
		if routes[name] == nil {
			routes[name] = &rstat{codes: map[string]float64{}, dur: &histo{}}
		}
		return routes[name]
	}
	bucket := func(h *histo, le string, n float64) {
		bound := -1.0
		if le != "+Inf" {
			bound, _ = strconv.ParseFloat(le, 64)
		}
		h.bounds, h.counts = append(h.bounds, bound), append(h.counts, n)
	}
	var total histo
	for _, s := range samples {
		switch s.Name {
		case "bf_game_requests_total":
			if s.Labels["result"] == "error" {
				handler(s.Labels["handler"]).failed = s.Value
			} else {
				handler(s.Labels["handler"]).ok = s.Value
			}
		case "bf_game_request_duration_seconds_bucket":
			bucket(handler(s.Labels["handler"]).dur, s.Labels["le"], s.Value)
		case "bf_game_request_duration_seconds_sum":
			handler(s.Labels["handler"]).dur.sum = s.Value
			total.sum += s.Value
		case "bf_game_request_duration_seconds_count":
			handler(s.Labels["handler"]).dur.count = s.Value
			total.count += s.Value
		case "bf_http_requests_total":
			route(s.Labels["route"]).codes[s.Labels["code"]] += s.Value
		case "bf_http_request_duration_seconds_bucket":
			bucket(route(s.Labels["route"]).dur, s.Labels["le"], s.Value)
		case "bf_http_request_duration_seconds_sum":
			route(s.Labels["route"]).dur.sum = s.Value
		case "bf_http_request_duration_seconds_count":
			route(s.Labels["route"]).dur.count = s.Value
		case "bf_http_requests_in_flight":
			v.InFlight = int64(s.Value)
		case "bf_sessions_active":
			v.Sessions = int64(s.Value)
		case "go_goroutines":
			v.Goroutines = int64(s.Value)
		case "go_memory_heap_objects_bytes":
			v.Heap = megabytesText(lang, s.Value)
		case "go_memory_total_bytes":
			v.Memory = megabytesText(lang, s.Value)
		case "go_gc_cycles_total":
			v.GCs = int64(s.Value)
		case "process_start_time_seconds":
			v.StartedAt = int64(s.Value)
		}
	}
	for name, h := range handlers {
		calls := h.ok + h.failed
		v.GameCalls += int64(calls)
		v.GameErrors += int64(h.failed)
		v.Handlers = append(v.Handlers, handlerStat{Name: name, Calls: int64(calls), Errors: int64(h.failed),
			Rate: percent(lang, h.failed, calls), Mean: secondsText(lang, h.dur.mean()), P95: p95Text(lang, h.dur)})
	}
	sort.Slice(v.Handlers, func(i, j int) bool {
		if v.Handlers[i].Calls != v.Handlers[j].Calls {
			return v.Handlers[i].Calls > v.Handlers[j].Calls
		}
		return v.Handlers[i].Name < v.Handlers[j].Name
	})
	v.ErrorRate, v.GameMean = percent(lang, float64(v.GameErrors), float64(v.GameCalls)), secondsText(lang, total.mean())
	for name, r := range routes {
		rs := routeStat{Route: name, Mean: secondsText(lang, r.dur.mean()), P95: p95Text(lang, r.dur)}
		codes := make([]string, 0, len(r.codes))
		for code := range r.codes {
			codes = append(codes, code)
		}
		sort.Strings(codes)
		var parts []string
		for _, code := range codes {
			n := int64(r.codes[code])
			rs.Total += n
			if code >= "400" {
				rs.Errors += n
			}
			parts = append(parts, code+" × "+web.Number(lang, n))
		}
		rs.Codes = strings.Join(parts, ", ")
		v.HTTPCalls += rs.Total
		v.HTTPErrors += rs.Errors
		v.Routes = append(v.Routes, rs)
	}
	sort.Slice(v.Routes, func(i, j int) bool {
		if v.Routes[i].Total != v.Routes[j].Total {
			return v.Routes[i].Total > v.Routes[j].Total
		}
		return v.Routes[i].Route < v.Routes[j].Route
	})
	if len(v.Handlers) > metricsTop {
		v.Handlers, v.MoreHandlers = v.Handlers[:metricsTop], v.Handlers[metricsTop:]
	}
	if len(v.Routes) > metricsTop {
		v.Routes, v.MoreRoutes = v.Routes[:metricsTop], v.Routes[metricsTop:]
	}
	return v
}

func (m *module) metrics(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v metricsView
	if m.cfg.Metrics != nil {
		var b bytes.Buffer
		m.cfg.Metrics(&b)
		v = summarizeIn(c.Lang, metrics.Parse(b.Bytes()))
	}
	v.Tabs = tabs(sectionOps, sectionOps)
	p := m.page(r, c, sectionOps, c.T("Server health"))
	if m.diag != nil {
		h := m.diag.Health(r.Context(), m.now())
		v.Health = m.health(c, h)
		p.Lead = uptime(c, h)
		if h.Severity != diag.Info {
			webadmin.NoGuide(p) // nothing beside the problem
		}
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "metrics", p)
}

// ---- Missing files ------------------------------------------------------------------------

// missesPerPage is the number of files per page (about thirty stacked rows fit on a
// phone).
const missesPerPage = 30

type missRow struct {
	Path  string
	Count int
	// Served is what the client received instead (internal/content): a code of missServed.
	Served string
	// The record (extension X24); zero without it. Found: when the server found the file
	// again; Announced: the F_RELOAD_FILE_MST row that told the phones (X25).
	FirstSeen, LastSeen, Found time.Time
	Announced                  int64
	// StandIn is the kind of the stand-in the server serves at this path (extension X42; "":
	// none): the game is served, the original is still wanted. Declared: named by a
	// stand-ins.json, with Note; otherwise known by its content.
	StandIn  string
	Declared bool
	Note     string
	// Replaced is the kind of the stand-in the file found again took the place of ("": none).
	Replaced string
}

// Label is what the client received instead, as a text: for a file found again that nobody
// asked for while it was missing, the stand-in it took the place of.
func (r missRow) Label() i18n.Msg {
	if r.Served == servedStandIn {
		if r.StandIn == "" {
			return standInLabel(r.Replaced)
		}
		return standInLabel(r.StandIn)
	}
	return missServedLabel(r.Served)
}

// Missing reports whether the server serves nothing at this path.
func (r missRow) Missing() bool { return r.StandIn == "" && r.Found.IsZero() }

// Wanted reports whether the game file is still wanted: missing, or served by a stand-in.
func (r missRow) Wanted() bool { return r.StandIn != "" || r.Found.IsZero() }

// State is the state of the row: a code of the miss states.
func (r missRow) State() string {
	switch {
	case r.StandIn != "":
		return stateStandIn
	case r.Found.IsZero():
		return stateMissing
	}
	return stateFound
}

// PhoneNote reports whether the row says what the phones were told (X25): an image the server
// serves again (a stand-in only when a phone asked for it while it was missing), and any file
// whose original took the place of a stand-in (X42).
func (r missRow) PhoneNote() bool {
	if r.Found.IsZero() {
		return false
	}
	return r.Replaced != "" || content.Placeholder(r.Path) && (r.StandIn == "" || r.Count > 0)
}

// States of a row, as the "state" filter of the page names them.
const (
	stateMissing = "missing"
	stateStandIn = "stand-in"
	stateFound   = "found"
)

// stateRank orders the states: missing, served by a stand-in, found again.
func stateRank(state string) int {
	switch state {
	case stateMissing:
		return 0
	case stateStandIn:
		return 1
	}
	return 2
}

// standInLabel returns the name of a kind of stand-in (content.Kind…).
func standInLabel(kind string) i18n.Msg {
	switch kind {
	case content.KindEmptyScene:
		return tr.N("empty scene")
	case content.KindFillerImage:
		return tr.N("filler image")
	case content.KindCopy:
		return tr.N("copy of another file")
	case content.KindAssembled:
		return tr.N("assembled scene")
	}
	return tr.N("stand-in")
}

type missingView struct {
	Tabs     []tab
	Known    bool
	Recorded bool // the record in the database (X24): history across restarts
	Rows     []missRow
	Files    int // distinct files still wanted: missing, or served by a stand-in
	Requests int // requests in all
	Images   int // missing files that received a replacement image
	NotFound int // missing files that received a 404
	StandIns int // files served by a stand-in (extension X42)
	Found    int // files found again
	Shown    int
	Total    int // rows, found again included
	Filter   string
	// State is the state the page keeps ("": all of them); States, the choices.
	State  string
	States []stateChoice
	Pager  pager
	// Stale and Problems: what the declarations of stand-ins leave to look at (stand-ins.json).
	Stale, Problems []string
	// Repair: a missing image found again is announced to the phones (X25).
	Repair bool
	Reload reloadView
}

// reloadView is the state of the reload of the game files (extension X23).
type reloadView struct {
	Available bool // the server reloads (Config.Reload)
	CanReload bool // the account may ask for it
	HasLast   bool
	Last      content.ReloadReport
	Next      time.Time // zero: no periodic reload
}

// Who returns who asked for the last reload, empty for the periodic one.
func (v reloadView) Who() string { return v.Last.By }

// FoundCount returns the number of missing files found again by the last reload.
func (v reloadView) FoundCount() int { return len(v.Last.Found) }

// stateChoice is a choice of the "state" filter.
type stateChoice struct {
	Label   i18n.Msg
	Href    string
	Count   int
	Current bool
}

// Codes of what internal/content answers for a missing file; servedStandIn: the file the
// server serves is a stand-in (extension X42).
const (
	servedImage   = "image"
	servedEmpty   = "empty"
	served404     = "404"
	servedStandIn = "stand-in"
)

// missServedCode returns what internal/content answers for a missing file: a generated image
// for .png and .jpg, an empty response for .DS_Store and Thumbs.db, otherwise a 404.
func missServedCode(p string) string {
	base := path.Base(p)
	if content.Placeholder(p) {
		return servedImage
	}
	if base == ".DS_Store" || base == "Thumbs.db" {
		return servedEmpty
	}
	return served404
}

// missServedLabel returns the text of a code of missServedCode.
func missServedLabel(code string) i18n.Msg {
	switch code {
	case servedImage:
		return tr.N("replacement image")
	case servedEmpty:
		return tr.N("empty response")
	}
	return same(code)
}

// missRows returns the misses: those still missing, the most requested first (then by path),
// then those a stand-in serves, then those found again, the latest first. recorded: from the
// record in the database; without it, the list in memory and the stand-ins of the index.
func (m *module) missRows(ctx context.Context) (rows []missRow, known, recorded bool) {
	if m.cfg.Record != nil {
		rec, ok, err := m.cfg.Record(ctx)
		if err != nil {
			m.log.Warn("missing-files record unreadable: the list in memory is shown", "error", err)
		}
		if ok && err == nil {
			rows = make([]missRow, 0, len(rec))
			for _, r := range rec {
				row := missRow{Path: r.Path, Count: int(r.Requests), Served: missServedCode(r.Path),
					FirstSeen: r.FirstSeen, LastSeen: r.LastSeen, Found: r.Found, Announced: r.Announced,
					StandIn: r.StandIn, Declared: r.Declared, Note: r.Note, Replaced: r.Replaced}
				// Never asked for while it was missing: the phones only ever got the stand-in.
				if row.StandIn != "" || row.Replaced != "" && row.Count == 0 {
					row.Served = servedStandIn
				}
				rows = append(rows, row)
			}
			known, recorded = true, true
		}
	}
	if !recorded {
		if m.cfg.Misses == nil {
			return nil, false, false
		}
		misses := m.cfg.Misses()
		rows = make([]missRow, 0, len(misses))
		for p, n := range misses {
			rows = append(rows, missRow{Path: p, Count: n, Served: missServedCode(p)})
		}
		if m.cfg.StandIns != nil {
			for _, si := range m.cfg.StandIns() {
				rows = append(rows, missRow{Path: si.Path, Served: servedStandIn, StandIn: si.Kind, Declared: si.Declared, Note: si.Note})
			}
		}
		known = true
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if ra, rb := stateRank(a.State()), stateRank(b.State()); ra != rb {
			return ra < rb
		}
		if a.State() == stateFound && !a.Found.Equal(b.Found) {
			return a.Found.After(b.Found)
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Path < b.Path
	})
	return rows, known, recorded
}

func (m *module) missing(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	rows, known, recorded := m.missRows(r.Context())
	v := missingView{Tabs: tabs(sectionOps, "/operations/missing-files"), Known: known, Recorded: recorded, Total: len(rows),
		Filter: strings.TrimSpace(r.URL.Query().Get("filter")), Repair: m.cfg.Repair, Reload: m.reloadState(c)}
	switch state := r.URL.Query().Get("state"); state {
	case stateMissing, stateStandIn, stateFound:
		v.State = state
	}
	if m.cfg.StandInIssues != nil {
		v.Stale, v.Problems = m.cfg.StandInIssues()
	}
	needle := strings.ToLower(v.Filter)
	var shown []missRow
	matching := map[string]int{} // rows that match the path filter, by state
	for _, row := range rows {
		v.Requests += row.Count
		switch row.State() {
		case stateMissing:
			v.Files++
			switch row.Served {
			case servedImage:
				v.Images++
			case served404:
				v.NotFound++
			}
		case stateStandIn:
			v.Files++
			v.StandIns++
		default:
			v.Found++
		}
		if needle != "" && !strings.Contains(strings.ToLower(row.Path), needle) {
			continue
		}
		matching[row.State()]++
		matching[""]++
		if v.State == "" || v.State == row.State() {
			shown = append(shown, row)
		}
	}
	link := func(state string, page int) string {
		q := url.Values{}
		if v.Filter != "" {
			q.Set("filter", v.Filter)
		}
		if state != "" {
			q.Set("state", state)
		}
		if page > 0 {
			q.Set("page", strconv.Itoa(page))
		}
		if len(q) == 0 {
			return "/operations/missing-files"
		}
		return "/operations/missing-files?" + q.Encode()
	}
	for _, st := range []struct {
		code  string
		label i18n.Msg
	}{{"", tr.N("All##files")}, {stateMissing, tr.N("Missing##files")}, {stateStandIn, tr.N("Stand-ins")}, {stateFound, tr.N("Found again")}} {
		if st.code == stateStandIn && v.StandIns == 0 || st.code == stateFound && v.Found == 0 {
			continue // a state the list never had
		}
		v.States = append(v.States, stateChoice{Label: st.label, Href: link(st.code, 0), Count: matching[st.code], Current: st.code == v.State})
	}
	v.Shown = len(shown)
	var from, to int
	v.Pager, from, to = paginate(len(shown), missesPerPage, pageParam(r), func(page int) string { return link(v.State, page) })
	v.Rows = shown[from:to]
	p := m.page(r, c, sectionOps, c.T("Missing files"), web.Crumb{Label: c.T("Missing files")})
	p.Data = v
	m.render(w, r, http.StatusOK, "missing-files", p)
}

// reloadState returns the state of the reload for the page.
func (m *module) reloadState(c *webadmin.Ctx) reloadView {
	v := reloadView{Available: m.cfg.Reload != nil}
	v.CanReload = v.Available && c.Account.Can(adminauth.PermContentWrite)
	if m.cfg.LastReload != nil {
		v.Last, v.HasLast = m.cfg.LastReload()
	}
	if m.cfg.NextReload != nil {
		v.Next = m.cfg.NextReload()
	}
	return v
}

// kReloadTimeout bounds a reload asked from the page; it goes on if the browser leaves.
const kReloadTimeout = 2 * time.Minute

// reloadFiles reloads the game files (extension X23): the relisting of the storage and of the
// content names, the missing files found again, ai.json and raids.json. Nothing is written:
// the server log says who asked.
func (m *module) reloadFiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.cfg.Reload == nil {
		m.message(w, r, c, sectionOps, http.StatusNotFound, messageView{Icon: "refresh-cw", Title: c.T("Reload unavailable"),
			Text: c.T("This server does not reload its game files from the web admin."),
			Href: "/operations/missing-files", Link: c.T("Missing files")})
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), kReloadTimeout)
	defer cancel()
	rep := m.cfg.Reload(ctx, admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP))
	code := "reload"
	if len(rep.Errors) > 0 {
		code = "reload-errors"
	}
	seeOther(w, r, "/operations/missing-files?done="+code)
}

// missingText writes the files still wanted as text, one line per file ("requests<TAB>path", by
// path; a file the server serves with a stand-in has a third field, "stand-in:<kind>"): the
// inventory to give to whoever looks for the files.
func (m *module) missingText(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	rows, _, _ := m.missRows(r.Context())
	sort.Slice(rows, func(i, j int) bool { return rows[i].Path < rows[j].Path })
	var b bytes.Buffer
	for _, row := range rows {
		if !row.Wanted() {
			continue
		}
		b.WriteString(strconv.Itoa(row.Count))
		b.WriteByte('\t')
		b.WriteString(strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(row.Path))
		if row.StandIn != "" {
			b.WriteString("\tstand-in:" + row.StandIn)
		}
		b.WriteByte('\n')
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="missing-files.txt"`)
	_, _ = w.Write(b.Bytes())
}
