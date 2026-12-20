package metrics

import (
	"bytes"
	"math"
	"net/http"
	"runtime"
	rtmetrics "runtime/metrics"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Buckets are the bounds (seconds) of the duration histograms. A game request lasts from a
// few ms to a few seconds (Initialize, large tables).
var Buckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// histogram is a lock-free histogram. counts[i] counts the durations <= Buckets[i]
// (not cumulative; accumulation happens at render), the last element is +Inf.
type histogram struct {
	counts []atomic.Uint64
	sumNs  atomic.Uint64
	count  atomic.Uint64
}

func newHistogram() *histogram {
	return &histogram{counts: make([]atomic.Uint64, len(Buckets)+1)}
}

func (h *histogram) observe(d time.Duration) {
	if d < 0 {
		d = 0
	}
	sec := d.Seconds()
	i := sort.SearchFloat64s(Buckets, sec) // first i such that Buckets[i] >= sec
	h.counts[i].Add(1)
	h.sumNs.Add(uint64(d))
	h.count.Add(1)
}

// gameStat holds the counters of a game handler.
type gameStat struct {
	ok, failed atomic.Uint64
	dur        *histogram
}

// httpKey is a series of bf_http_requests_total.
type httpKey struct {
	route string
	code  int
}

// maxRoutes is the cap on distinct routes; beyond it, "other" (bounded cardinality, even
// if the client invents paths). Reserved routes (ReserveRoutes) do not count toward it.
const maxRoutes = 64

// maxRouteLabel, maxHandlerLabel: the length of a label taken from the client's request.
const (
	maxRouteLabel   = 80
	maxHandlerLabel = 64
)

// labelValue returns a label taken from the client's request, as valid UTF-8 (a single
// invalid byte makes Prometheus reject the whole page) and cut at limit bytes on a character
// boundary. Review 127 (1-05, 1-06).
func labelValue(s string, limit int) string {
	s = strings.ToValidUTF8(s, "?")
	if len(s) <= limit {
		return s
	}
	n := limit
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Registry is the set of metrics. Safe for concurrent use.
type Registry struct {
	start time.Time

	game sync.Map // string -> *gameStat
	http sync.Map // httpKey -> *atomic.Uint64
	dur  sync.Map // route -> *histogram

	routesMu sync.Mutex
	routes   map[string]struct{} // labels taken by client paths (maxRoutes at most)
	reserved map[string]struct{} // server routes (ReserveRoutes), always kept

	inFlight atomic.Int64

	gaugesMu sync.RWMutex
	gauges   []gauge

	bufs sync.Pool // *bytes.Buffer of the render

	rtMu      sync.Mutex
	rtSamples []rtmetrics.Sample
}

type gauge struct {
	name, help string
	fn         func() float64
	// labels and vec: a labeled gauge (RegisterGaugeVec), fn nil.
	labels []string
	vec    func() []Sample
}

// Sample is a series of a labeled gauge: its label values, in the order of the gauge's label
// names, and its value.
type Sample struct {
	Labels []string
	Value  float64
}

// New returns a fresh registry.
func New() *Registry {
	r := &Registry{start: time.Now(), routes: map[string]struct{}{}, reserved: map[string]struct{}{}}
	r.bufs.New = func() any { return new(bytes.Buffer) }
	r.rtSamples = []rtmetrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/gc/heap/allocs:bytes"},
	}
	return r
}

// Default is the process registry, the one of the package functions.
var Default = New()

// ObserveHandler is to be called once per game request, with the handler name (the C++
// name, for example "PresentReceipt"), its duration and whether the response is an error.
func (r *Registry) ObserveHandler(name string, d time.Duration, failed bool) {
	name = labelValue(name, maxHandlerLabel)
	v, ok := r.game.Load(name)
	if !ok {
		// Bound: an invented name ("Unsupported request") must not make the table grow.
		if r.countGame() >= 512 {
			name = "other"
		}
		v, _ = r.game.LoadOrStore(name, &gameStat{dur: newHistogram()})
	}
	s := v.(*gameStat)
	if failed {
		s.failed.Add(1)
	} else {
		s.ok.Add(1)
	}
	s.dur.observe(d)
}

func (r *Registry) countGame() int {
	n := 0
	r.game.Range(func(any, any) bool { n++; return true })
	return n
}

// RegisterGauge registers a gauge read by fn at each scrape (fast, without a long lock).
func (r *Registry) RegisterGauge(name, help string, fn func() float64) {
	r.gaugesMu.Lock()
	defer r.gaugesMu.Unlock()
	for i := range r.gauges {
		if r.gauges[i].name == name {
			r.gauges[i] = gauge{name: name, help: help, fn: fn}
			return
		}
	}
	r.gauges = append(r.gauges, gauge{name: name, help: help, fn: fn})
}

// RegisterGaugeVec registers a labeled gauge: fn returns its series at each scrape (fast,
// without a long lock), each with one value per label name. The series are written sorted by
// their label values; a series with a wrong number of values is left out.
func (r *Registry) RegisterGaugeVec(name, help string, labels []string, fn func() []Sample) {
	g := gauge{name: name, help: help, labels: append([]string(nil), labels...), vec: fn}
	r.gaugesMu.Lock()
	defer r.gaugesMu.Unlock()
	for i := range r.gauges {
		if r.gauges[i].name == name {
			r.gauges[i] = g
			return
		}
	}
	r.gauges = append(r.gauges, g)
}

// writeVec writes the series of a labeled gauge.
func writeVec(b *bytes.Buffer, g gauge) {
	samples := g.vec()
	sort.SliceStable(samples, func(i, j int) bool {
		a, c := samples[i].Labels, samples[j].Labels
		for k := 0; k < len(a) && k < len(c); k++ {
			if a[k] != c[k] {
				return a[k] < c[k]
			}
		}
		return len(a) < len(c)
	})
	for _, s := range samples {
		if len(s.Labels) != len(g.labels) {
			continue
		}
		b.WriteString(g.name + "{")
		for i, l := range g.labels {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(l + `="`)
			writeLabel(b, labelValue(s.Labels[i], maxVecLabel))
			b.WriteByte('"')
		}
		b.WriteString("} " + fmtFloat(s.Value) + "\n")
	}
}

// maxVecLabel bounds a label value of a labeled gauge.
const maxVecLabel = 80

// SetSessionsFunc feeds bf_sessions_active with fn (the number of game sessions).
func (r *Registry) SetSessionsFunc(fn func() int) {
	r.RegisterGauge("bf_sessions_active", "Active game sessions (not expired).",
		func() float64 { return float64(fn()) })
}

// RouteFunc gives the "route" label of a request (bounded cardinality!).
type RouteFunc func(*http.Request) string

// DefaultRoute returns the path as is, bounded to maxRoutes distinct values; id paths
// (…/12345) are reduced to their form without the numeric suffix. A reserved route always
// keeps its label.
func (r *Registry) DefaultRoute(req *http.Request) string {
	p := routeLabel(req.URL.Path)
	r.routesMu.Lock()
	defer r.routesMu.Unlock()
	if _, ok := r.reserved[p]; ok {
		return p
	}
	if _, ok := r.routes[p]; ok {
		return p
	}
	if len(r.routes) >= maxRoutes {
		return "other"
	}
	r.routes[p] = struct{}{}
	return p
}

// routeLabel returns the form of a path in the route label: numeric or very long segments
// (hash, ids) reduced to {id}, then labelValue.
func routeLabel(p string) string {
	if p == "" {
		p = "/"
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if s != "" && (isDigits(s) || len(s) > 32) {
			segs[i] = "{id}"
		}
	}
	return labelValue(strings.Join(segs, "/"), maxRouteLabel)
}

// ReserveRoutes registers server routes that always keep their label, outside the maxRoutes
// cap. Review 127 (1-06): 64 invented paths took all the labels, and a route seen afterwards
// (/bf/gme/action.php at startup) fell into "other".
func (r *Registry) ReserveRoutes(paths ...string) {
	r.routesMu.Lock()
	defer r.routesMu.Unlock()
	for _, p := range paths {
		r.reserved[routeLabel(p)] = struct{}{}
	}
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// statusWriter records the code and the size of the response.
type statusWriter struct {
	http.ResponseWriter
	code        int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.code = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.code = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController (Flush, Hijack…) reach the original writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Middleware is the HTTP interceptor. route can be nil (DefaultRoute).
func (r *Registry) Middleware(next http.Handler, route RouteFunc) http.Handler {
	if route == nil {
		route = r.DefaultRoute
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		r.inFlight.Add(1)
		defer func() {
			r.inFlight.Add(-1)
			rt := route(req)
			code := sw.code
			if rec := recover(); rec != nil {
				// Panic: counted as 500 then re-raised (net/http logs it).
				r.observeHTTP(rt, 500, time.Since(start))
				panic(rec)
			}
			r.observeHTTP(rt, code, time.Since(start))
		}()
		next.ServeHTTP(sw, req)
	})
}

func (r *Registry) observeHTTP(route string, code int, d time.Duration) {
	k := httpKey{route, code}
	v, ok := r.http.Load(k)
	if !ok {
		v, _ = r.http.LoadOrStore(k, new(atomic.Uint64))
	}
	v.(*atomic.Uint64).Add(1)

	h, ok := r.dur.Load(route)
	if !ok {
		h, _ = r.dur.LoadOrStore(route, newHistogram())
	}
	h.(*histogram).observe(d)
}

// Handler serves GET /metrics, the Prometheus text format (version 0.0.4).
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		buf := r.bufs.Get().(*bytes.Buffer)
		buf.Reset()
		r.Write(buf)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
		if req.Method != http.MethodHead {
			_, _ = w.Write(buf.Bytes())
		}
		if buf.Cap() <= 1<<20 { // does not keep an oversized buffer
			r.bufs.Put(buf)
		}
	})
}

// --- render --------------------------------------------------------------

// escape: label value (\\, \", \n).
func writeLabel(b *bytes.Buffer, v string) {
	for i := 0; i < len(v); i++ {
		switch c := v[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(c)
		}
	}
}

func fmtFloat(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "+Inf"
	case math.IsInf(f, -1):
		return "-Inf"
	case math.IsNaN(f):
		return "NaN"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func header(b *bytes.Buffer, name, help, typ string) {
	b.WriteString("# HELP " + name + " " + help + "\n# TYPE " + name + " " + typ + "\n")
}

func writeHistogram(b *bytes.Buffer, name, labelName, labelValue string, h *histogram) {
	var cum uint64
	prefix := name + "_bucket{" + labelName + "=\""
	for i := 0; i <= len(Buckets); i++ {
		cum += h.counts[i].Load()
		b.WriteString(prefix)
		writeLabel(b, labelValue)
		b.WriteString("\",le=\"")
		if i < len(Buckets) {
			b.WriteString(fmtFloat(Buckets[i]))
		} else {
			b.WriteString("+Inf")
		}
		b.WriteString("\"} " + strconv.FormatUint(cum, 10) + "\n")
	}
	b.WriteString(name + "_sum{" + labelName + "=\"")
	writeLabel(b, labelValue)
	b.WriteString("\"} " + fmtFloat(float64(h.sumNs.Load())/1e9) + "\n")
	b.WriteString(name + "_count{" + labelName + "=\"")
	writeLabel(b, labelValue)
	b.WriteString("\"} " + strconv.FormatUint(h.count.Load(), 10) + "\n")
}

// Write writes all the series into b, sorted (deterministic output).
func (r *Registry) Write(b *bytes.Buffer) {
	// Game requests.
	var names []string
	stats := map[string]*gameStat{}
	r.game.Range(func(k, v any) bool {
		names = append(names, k.(string))
		stats[k.(string)] = v.(*gameStat)
		return true
	})
	sort.Strings(names)

	header(b, "bf_game_requests_total", "Game requests by handler and result.", "counter")
	for _, n := range names {
		s := stats[n]
		for _, res := range [...]struct {
			label string
			v     uint64
		}{{"ok", s.ok.Load()}, {"error", s.failed.Load()}} {
			b.WriteString("bf_game_requests_total{handler=\"")
			writeLabel(b, n)
			b.WriteString("\",result=\"" + res.label + "\"} " + strconv.FormatUint(res.v, 10) + "\n")
		}
	}
	header(b, "bf_game_request_duration_seconds", "Duration of game requests, by handler.", "histogram")
	for _, n := range names {
		writeHistogram(b, "bf_game_request_duration_seconds", "handler", n, stats[n].dur)
	}

	// HTTP.
	var keys []httpKey
	counts := map[httpKey]uint64{}
	r.http.Range(func(k, v any) bool {
		keys = append(keys, k.(httpKey))
		counts[k.(httpKey)] = v.(*atomic.Uint64).Load()
		return true
	})
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		return keys[i].code < keys[j].code
	})
	header(b, "bf_http_requests_total", "HTTP requests by route and code.", "counter")
	for _, k := range keys {
		b.WriteString("bf_http_requests_total{route=\"")
		writeLabel(b, k.route)
		b.WriteString("\",code=\"" + strconv.Itoa(k.code) + "\"} " + strconv.FormatUint(counts[k], 10) + "\n")
	}
	var routes []string
	durs := map[string]*histogram{}
	r.dur.Range(func(k, v any) bool {
		routes = append(routes, k.(string))
		durs[k.(string)] = v.(*histogram)
		return true
	})
	sort.Strings(routes)
	header(b, "bf_http_request_duration_seconds", "Duration of HTTP requests, by route.", "histogram")
	for _, rt := range routes {
		writeHistogram(b, "bf_http_request_duration_seconds", "route", rt, durs[rt])
	}
	header(b, "bf_http_requests_in_flight", "HTTP requests currently being processed.", "gauge")
	b.WriteString("bf_http_requests_in_flight " + strconv.FormatInt(r.inFlight.Load(), 10) + "\n")

	// Supplied gauges.
	r.gaugesMu.RLock()
	gs := append([]gauge(nil), r.gauges...)
	r.gaugesMu.RUnlock()
	sort.Slice(gs, func(i, j int) bool { return gs[i].name < gs[j].name })
	for _, g := range gs {
		header(b, g.name, g.help, "gauge")
		if g.vec != nil {
			writeVec(b, g)
			continue
		}
		b.WriteString(g.name + " " + fmtFloat(g.fn()) + "\n")
	}

	// Go runtime (runtime/metrics: no stop-the-world, unlike ReadMemStats).
	header(b, "go_goroutines", "Goroutines existantes.", "gauge")
	b.WriteString("go_goroutines " + strconv.Itoa(runtime.NumGoroutine()) + "\n")
	header(b, "go_gomaxprocs", "GOMAXPROCS.", "gauge")
	b.WriteString("go_gomaxprocs " + strconv.Itoa(runtime.GOMAXPROCS(0)) + "\n")

	r.rtMu.Lock()
	rtmetrics.Read(r.rtSamples)
	vals := make([]uint64, len(r.rtSamples))
	for i, s := range r.rtSamples {
		if s.Value.Kind() == rtmetrics.KindUint64 {
			vals[i] = s.Value.Uint64()
		}
	}
	r.rtMu.Unlock()
	header(b, "go_memory_heap_objects_bytes", "Memory of heap objects.", "gauge")
	b.WriteString("go_memory_heap_objects_bytes " + strconv.FormatUint(vals[0], 10) + "\n")
	header(b, "go_memory_total_bytes", "Total memory taken from the system by the runtime.", "gauge")
	b.WriteString("go_memory_total_bytes " + strconv.FormatUint(vals[1], 10) + "\n")
	header(b, "go_gc_cycles_total", "Completed GC cycles.", "counter")
	b.WriteString("go_gc_cycles_total " + strconv.FormatUint(vals[2], 10) + "\n")
	header(b, "go_heap_allocated_bytes_total", "Bytes allocated on the heap, cumulative.", "counter")
	b.WriteString("go_heap_allocated_bytes_total " + strconv.FormatUint(vals[3], 10) + "\n")
	header(b, "process_start_time_seconds", "Process start time, Unix seconds.", "gauge")
	b.WriteString("process_start_time_seconds " + strconv.FormatInt(r.start.Unix(), 10) + "\n")
}

// --- package functions (Default registry) ----------------------------------

// ObserveHandler is Default.ObserveHandler.
func ObserveHandler(name string, d time.Duration, failed bool) {
	Default.ObserveHandler(name, d, failed)
}

// Middleware is Default.Middleware with the default route label.
func Middleware(next http.Handler) http.Handler { return Default.Middleware(next, nil) }

// ReserveRoutes is Default.ReserveRoutes.
func ReserveRoutes(paths ...string) { Default.ReserveRoutes(paths...) }

// RegisterGauge is Default.RegisterGauge.
func RegisterGauge(name, help string, fn func() float64) { Default.RegisterGauge(name, help, fn) }

// RegisterGaugeVec is Default.RegisterGaugeVec.
func RegisterGaugeVec(name, help string, labels []string, fn func() []Sample) {
	Default.RegisterGaugeVec(name, help, labels, fn)
}

// SetSessionsFunc is Default.SetSessionsFunc.
func SetSessionsFunc(fn func() int) { Default.SetSessionsFunc(fn) }

// Handler is Default.Handler.
func Handler() http.Handler { return Default.Handler() }
