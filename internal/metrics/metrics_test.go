package metrics

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func render(r *Registry) string {
	var b bytes.Buffer
	r.Write(&b)
	return b.String()
}

func TestObserveHandler(t *testing.T) {
	r := New()
	r.ObserveHandler("PresentReceipt", 3*time.Millisecond, false)
	r.ObserveHandler("PresentReceipt", 20*time.Millisecond, false)
	r.ObserveHandler("PresentReceipt", time.Second, true)
	out := render(r)
	for _, want := range []string{
		`bf_game_requests_total{handler="PresentReceipt",result="ok"} 2`,
		`bf_game_requests_total{handler="PresentReceipt",result="error"} 1`,
		// 3 ms -> <= 0.005; 20 ms -> <= 0.025; 1 s -> <= 1 (cumulative).
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="0.0025"} 0`,
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="0.005"} 1`,
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="0.025"} 2`,
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="0.5"} 2`,
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="1"} 3`,
		`bf_game_request_duration_seconds_bucket{handler="PresentReceipt",le="+Inf"} 3`,
		`bf_game_request_duration_seconds_count{handler="PresentReceipt"} 3`,
		`bf_game_request_duration_seconds_sum{handler="PresentReceipt"} 1.023`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("series missing: %s\n%s", want, out)
		}
	}
}

func TestMiddleware(t *testing.T) {
	r := New()
	h := r.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/bf/gme/action.php":
			_, _ = w.Write([]byte("ok")) // implicit 200
		case "/missing/123456", "/missing/987":
			http.NotFound(w, req)
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}), nil)
	for _, p := range []string{"/bf/gme/action.php", "/bf/gme/action.php", "/missing/123456", "/missing/987", "/x"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", p, nil))
	}
	out := render(r)
	for _, want := range []string{
		`bf_http_requests_total{route="/bf/gme/action.php",code="200"} 2`,
		`bf_http_requests_total{route="/missing/{id}",code="404"} 2`,
		`bf_http_requests_total{route="/x",code="418"} 1`,
		`bf_http_request_duration_seconds_count{route="/bf/gme/action.php"} 2`,
		`bf_http_requests_in_flight 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("series missing: %s\n%s", want, out)
		}
	}
}

func TestMiddlewarePanic(t *testing.T) {
	r := New()
	h := r.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boum") }), nil)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic must propagate")
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/p", nil))
	}()
	if out := render(r); !strings.Contains(out, `route="/p",code="500"} 1`) || !strings.Contains(out, "bf_http_requests_in_flight 0") {
		t.Errorf("panic not counted:\n%s", out)
	}
}

func TestRouteCardinalityBounded(t *testing.T) {
	r := New()
	for i := 0; i < maxRoutes+50; i++ {
		req := httptest.NewRequest("GET", "/x", nil)
		req.URL.Path = "/r" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		r.DefaultRoute(req)
	}
	if len(r.routes) > maxRoutes {
		t.Errorf("%d routes, cap %d", len(r.routes), maxRoutes)
	}
	req := httptest.NewRequest("GET", "/x", nil)
	req.URL.Path = "/yet-another-one"
	if got := r.DefaultRoute(req); got != "other" {
		t.Errorf("route %q, expected other", got)
	}
}

func TestGaugesAndRuntime(t *testing.T) {
	r := New()
	r.SetSessionsFunc(func() int { return 7 })
	r.RegisterGauge("bf_test", "A test.", func() float64 { return 1.5 })
	out := render(r)
	for _, want := range []string{
		"bf_sessions_active 7\n", "bf_test 1.5\n", "go_goroutines ", "go_memory_heap_objects_bytes ",
		"go_gc_cycles_total ", "process_start_time_seconds ", "# TYPE bf_game_requests_total counter",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing: %q\n%s", want, out)
		}
	}
}

// TestGaugeVec: a labeled gauge, its series sorted, escaped, those of a wrong shape left out.
func TestGaugeVec(t *testing.T) {
	r := New()
	r.RegisterGaugeVec("bf_test_jobs", "Jobs.", []string{"model", "state"}, func() []Sample {
		return []Sample{{Labels: []string{"b", "done"}, Value: 2}, {Labels: []string{"a\"x", "error"}, Value: 1},
			{Labels: []string{"a\"x", "done"}, Value: 3}, {Labels: []string{"only one"}, Value: 9}}
	})
	out := render(r)
	want := "# HELP bf_test_jobs Jobs.\n# TYPE bf_test_jobs gauge\n" +
		`bf_test_jobs{model="a\"x",state="done"} 3` + "\n" +
		`bf_test_jobs{model="a\"x",state="error"} 1` + "\n" +
		`bf_test_jobs{model="b",state="done"} 2` + "\n"
	if !strings.Contains(out, want) {
		t.Errorf("labeled gauge:\n%s", out)
	}
	if strings.Contains(out, "only one") {
		t.Errorf("a series with a wrong number of labels is written:\n%s", out)
	}
	// Registered again: replaced, not doubled; no series: the header only.
	r.RegisterGaugeVec("bf_test_jobs", "Jobs.", []string{"model", "state"}, func() []Sample { return nil })
	out = render(r)
	if strings.Count(out, "# TYPE bf_test_jobs gauge") != 1 || strings.Contains(out, "bf_test_jobs{") {
		t.Errorf("registered again:\n%s", out)
	}
}

func TestLabelEscape(t *testing.T) {
	r := New()
	r.ObserveHandler("a\"b\\c\nd", time.Millisecond, false)
	if out := render(r); !strings.Contains(out, `handler="a\"b\\c\nd"`) {
		t.Errorf("escaping:\n%s", out)
	}
}

func TestHandler(t *testing.T) {
	r := New()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("code %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: code %d", rec.Code)
	}
}

// Concurrency: to run with -race if available; at least, no lost count.
func TestConcurrent(t *testing.T) {
	r := New()
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				r.ObserveHandler("H", time.Millisecond, i%10 == 0)
				r.observeHTTP("/r", 200, time.Millisecond)
				if i%100 == 0 {
					_ = render(r)
				}
			}
		}()
	}
	wg.Wait()
	out := render(r)
	if !strings.Contains(out, `bf_game_requests_total{handler="H",result="ok"} 7200`) ||
		!strings.Contains(out, `bf_game_requests_total{handler="H",result="error"} 800`) ||
		!strings.Contains(out, `bf_http_requests_total{route="/r",code="200"} 8000`) {
		t.Errorf("comptes perdus:\n%s", out)
	}
}

func BenchmarkObserveHandler(b *testing.B) {
	r := New()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		r.ObserveHandler("PresentReceipt", time.Millisecond, false)
	}
}
