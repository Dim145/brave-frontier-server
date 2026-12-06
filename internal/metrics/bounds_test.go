package metrics

// Batch 128 (review 127, 1-05 and 1-06): the labels taken from the client's request stay
// valid, short UTF-8, and invented paths do not take the place of the server's routes.

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// 1-06: "GET /%ff" made /metrics invalid (Prometheus rejects the whole page), and 64
// invented paths took all the labels.
func TestRouteLabel(t *testing.T) {
	reg := New()
	reg.ReserveRoutes("/bf/gme/action.php", "/dls")
	h := reg.Middleware(http.NotFoundHandler(), nil)
	for i := 0; i < 70; i++ {
		target := "/x" + strconv.Itoa(i)
		if i == 0 {
			target = "/%ff"
		}
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/bf/gme/action.php", nil))
	var b bytes.Buffer
	reg.Write(&b)
	if !utf8.Valid(b.Bytes()) {
		t.Errorf("/metrics: route label not UTF-8 after a single GET %s request", "/%ff")
	}
	if !strings.Contains(b.String(), `route="/bf/gme/action.php"`) {
		t.Error("64 made-up paths: /bf/gme/action.php counted in \"other\"")
	}
	if !strings.Contains(b.String(), `route="other"`) {
		t.Error("made-up paths beyond the cap: \"other\" missing")
	}
}

// 1-06: cutting a long path does not cut a character in two.
func TestRouteLabelCutOnRune(t *testing.T) {
	r := New()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	// 93 bytes, three segments of 30 bytes (under the {id} bound): the cut at 80 bytes falls
	// in the middle of an "é".
	req.URL.Path = "/" + strings.Repeat("é", 15) + "/" + strings.Repeat("é", 15) + "/" + strings.Repeat("é", 15)
	got := r.DefaultRoute(req)
	if !utf8.ValidString(got) || len(got) > 80 {
		t.Errorf("label %q (%d bytes)", got, len(got))
	}
}

// 1-05: an invented handler name (the client's request id) stays short and valid UTF-8.
func TestHandlerLabelBounded(t *testing.T) {
	r := New()
	r.ObserveHandler(strings.Repeat("\xff", 1<<16), time.Millisecond, true)
	r.ObserveHandler("Initialize", time.Millisecond, false)
	out := render(r)
	if !utf8.ValidString(out) {
		t.Error("/metrics contains a non-UTF-8 label")
	}
	if len(out) > 16<<10 {
		t.Errorf("/metrics: %d KiB for two handlers", len(out)>>10)
	}
	if !strings.Contains(out, `bf_game_requests_total{handler="Initialize",result="ok"} 1`) {
		t.Errorf("known handler:\n%s", out)
	}
}
