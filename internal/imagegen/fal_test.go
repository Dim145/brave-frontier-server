package imagegen

// The fal provider against a fake fal (httptest): never the real service, which bills each
// image.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/i18n"
)

const testKey = "test-key-id:test-key-secret"

// testPNG returns a w × h PNG, half transparent when alpha.
func testPNG(t *testing.T, w, h int, alpha bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			a := uint8(255)
			if alpha && x < w/2 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 200, a})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// fakeFal records the requests of a test and answers with the handler of the test.
type fakeFal struct {
	mu   sync.Mutex
	reqs []recorded
	srv  *httptest.Server
	fal  *Fal
}

type recorded struct {
	Method, Path, Query string
	Header              http.Header
	Body                map[string]any
}

func newFakeFal(t *testing.T, h func(w http.ResponseWriter, r *http.Request, f *fakeFal)) *fakeFal {
	t.Helper()
	f := &fakeFal{}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rec := recorded{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone()}
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rec.Body)
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, rec)
		f.mu.Unlock()
		h(w, r, f)
	}))
	t.Cleanup(f.srv.Close)
	f.fal = &Fal{RunURL: f.srv.URL, APIURL: f.srv.URL + "/api", Client: f.srv.Client()}
	return f
}

func (f *fakeFal) requests() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.reqs...)
}

// answer writes images as data URIs.
func answer(w http.ResponseWriter, images ...[]byte) {
	var out []map[string]any
	for _, im := range images {
		out = append(out, map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(im),
			"content_type": "image/png", "width": 10, "height": 10})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"images": out, "description": ""})
}

func family(t *testing.T, id string) Family {
	t.Helper()
	f, ok := knownFamily(id)
	if !ok {
		t.Fatalf("family %s unknown", id)
	}
	return f
}

// TestFalRequest: method, path, headers (key, the two privacy headers) and body of each
// family; the data URIs of the answer decoded.
func TestFalRequest(t *testing.T) {
	out := testPNG(t, 40, 32, true)
	fake := newFakeFal(t, func(w http.ResponseWriter, _ *http.Request, _ *fakeFal) { answer(w, out, out) })
	ref := testPNG(t, 8, 8, false)
	cases := []struct {
		family string
		params Params
		check  func(t *testing.T, b map[string]any)
	}{
		{"nano-banana-pro", Params{Aspect: "5:4", Resolution: "2K"}, func(t *testing.T, b map[string]any) {
			if b["aspect_ratio"] != "5:4" || b["resolution"] != "2K" {
				t.Errorf("nano: %v", b)
			}
			for _, k := range []string{"image_size", "quality", "background"} {
				if _, ok := b[k]; ok {
					t.Errorf("nano: %s sent", k)
				}
			}
		}},
		{"gpt-image", Params{Width: 2048, Height: 1664, Transparent: true}, func(t *testing.T, b map[string]any) {
			size, _ := b["image_size"].(map[string]any)
			if size["width"] != float64(2048) || size["height"] != float64(1664) {
				t.Errorf("gpt image_size: %v", b["image_size"])
			}
			if b["quality"] != "high" || b["background"] != "transparent" {
				t.Errorf("gpt: %v", b)
			}
			if _, ok := b["aspect_ratio"]; ok {
				t.Error("gpt: aspect_ratio sent")
			}
			if _, ok := b["reasoning_effort"]; ok {
				t.Error("gpt: reasoning_effort sent without one")
			}
		}},
		{"gpt-image", Params{Width: 2304, Height: 1280, Reasoning: "high"}, func(t *testing.T, b map[string]any) {
			if b["reasoning_effort"] != "high" { // a pose sheet (batch IG7)
				t.Errorf("gpt reasoning_effort: %v", b["reasoning_effort"])
			}
		}},
		{"gpt-image", Params{Width: 1024, Height: 1024}, func(t *testing.T, b map[string]any) {
			if b["background"] != "opaque" {
				t.Errorf("gpt opaque: %v", b["background"])
			}
		}},
		{"flux-klein", Params{Width: 1600, Height: 1280}, func(t *testing.T, b map[string]any) {
			size, _ := b["image_size"].(map[string]any)
			if size["width"] != float64(1600) || size["height"] != float64(1280) {
				t.Errorf("klein image_size: %v", b["image_size"])
			}
			if _, ok := b["quality"]; ok {
				t.Error("klein: quality sent")
			}
		}},
	}
	for _, c := range cases {
		fam := family(t, c.family)
		images, err := fake.fal.Generate(context.Background(), testKey, Request{Family: fam.ID, Endpoint: fam.Endpoint,
			Prompt: "a knight", References: [][]byte{ref, ref}, Images: 2, Params: c.params})
		if err != nil {
			t.Fatalf("%s: %v", c.family, err)
		}
		if len(images) != 2 || !bytes.Equal(images[0].Data, out) || images[0].ContentType != "image/png" {
			t.Fatalf("%s: %d images, %q", c.family, len(images), images[0].ContentType)
		}
		reqs := fake.requests()
		r := reqs[len(reqs)-1]
		if r.Method != http.MethodPost || r.Path != "/"+fam.Endpoint {
			t.Errorf("%s: %s %s", c.family, r.Method, r.Path)
		}
		for h, want := range map[string]string{"Authorization": "Key " + testKey, "Content-Type": "application/json",
			"X-Fal-Store-Io": "0", "X-Fal-Object-Lifecycle-Preference": FalLifecycle} {
			if got := r.Header.Get(h); got != want {
				t.Errorf("%s: header %s = %q, want %q", c.family, h, got, want)
			}
		}
		b := r.Body
		if b["prompt"] != "a knight" || b["num_images"] != float64(2) || b["output_format"] != "png" || b["sync_mode"] != true {
			t.Errorf("%s: common fields %v", c.family, b)
		}
		urls, _ := b["image_urls"].([]any)
		if len(urls) != 2 {
			t.Fatalf("%s: image_urls %v", c.family, b["image_urls"])
		}
		u, _ := urls[0].(string)
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "data:image/png;base64,"))
		if !strings.HasPrefix(u, "data:image/png;base64,") || err != nil || !bytes.Equal(data, ref) {
			t.Errorf("%s: reference not sent as a PNG data URI", c.family)
		}
		c.check(t, b)
	}
}

// TestFalFetchURL: an https URL in the answer is fetched, without the key; http is refused.
func TestFalFetchURL(t *testing.T) {
	out := testPNG(t, 12, 10, false)
	fake := newFakeFal(t, func(w http.ResponseWriter, r *http.Request, f *fakeFal) {
		switch r.URL.Path {
		case "/files/out.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(out)
		case "/files/missing.png":
			http.NotFound(w, r)
		case "/fal-ai/nano-banana-pro/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{"images": []map[string]any{{"url": f.srv.URL + "/files/out.png"}}})
		case "/fal-ai/plain/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{"images": []map[string]any{{"url": "http://example.org/out.png"}}})
		case "/fal-ai/missing/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{"images": []map[string]any{{"url": f.srv.URL + "/files/missing.png"}}})
		case "/fal-ai/none/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{"images": []any{}})
		case "/fal-ai/broken/edit":
			_ = json.NewEncoder(w).Encode(map[string]any{"images": []map[string]any{{"url": "data:image/png;base64,@@@"}}})
		}
	})
	req := Request{Family: "nano-banana-pro", Endpoint: "fal-ai/nano-banana-pro/edit", Prompt: "x", Images: 1,
		References: [][]byte{testPNG(t, 4, 4, false)}, Params: Params{Aspect: "1:1", Resolution: "1K"}}
	images, err := fake.fal.Generate(context.Background(), testKey, req)
	if err != nil || len(images) != 1 || !bytes.Equal(images[0].Data, out) {
		t.Fatalf("fetch: %v", err)
	}
	reqs := fake.requests()
	if last := reqs[len(reqs)-1]; last.Path != "/files/out.png" || last.Header.Get("Authorization") != "" ||
		last.Header.Get("X-Fal-Store-Io") != "" {
		t.Errorf("image fetched with %q at %s", last.Header.Get("Authorization"), last.Path)
	}
	for endpoint, want := range map[string]string{
		"fal-ai/plain/edit":   "neither a data URI nor https",
		"fal-ai/missing/edit": "could not be fetched (HTTP 404)",
		"fal-ai/none/edit":    "no image",
		"fal-ai/broken/edit":  "unreadable data URI",
	} {
		req.Endpoint = endpoint
		_, err := fake.fal.Generate(context.Background(), testKey, req)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", endpoint, err, want)
		}
		if IsNotBilled(err) {
			t.Errorf("%s: a bad answer after a 200 counts as billed", endpoint)
		}
	}
}

// TestFalErrors: the error bodies of fal become readable messages, not billed.
func TestFalErrors(t *testing.T) {
	bodies := map[string]struct {
		status int
		body   string
		want   string
	}{
		"fal-ai/a/edit": {422, `{"detail":[{"loc":["body","image_urls",0],"msg":"Invalid image","type":"value_error"}]}`,
			"fal refused the request (HTTP 422): image_urls: Invalid image"},
		"fal-ai/b/edit": {400, `{"detail":"Prompt is too long"}`, "fal refused the request (HTTP 400): Prompt is too long"},
		"fal-ai/c/edit": {401, `{"error":{"type":"authorization_error","message":"Invalid API key"}}`,
			"fal rejected the API key (HTTP 401): Invalid API key"},
		"fal-ai/d/edit": {500, `<html>oops</html>`, "fal refused the request (HTTP 500): <html>oops</html>"},
		"fal-ai/e/edit": {403, ``, "fal rejected the API key (HTTP 403): Forbidden"},
		"fal-ai/f/edit": {429, `{"message":"Rate limited"}`, "fal refused the request (HTTP 429): Rate limited"},
	}
	fake := newFakeFal(t, func(w http.ResponseWriter, r *http.Request, _ *fakeFal) {
		c := bodies[strings.TrimPrefix(r.URL.Path, "/")]
		w.WriteHeader(c.status)
		_, _ = io.WriteString(w, c.body)
	})
	for endpoint, c := range bodies {
		_, err := fake.fal.Generate(context.Background(), testKey, Request{Family: "flux-klein", Endpoint: endpoint,
			Prompt: "x", Images: 1, References: [][]byte{testPNG(t, 4, 4, false)}, Params: Params{Width: 1024, Height: 1024}})
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", endpoint, err, c.want)
		}
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Status != c.status || !IsNotBilled(err) {
			t.Errorf("%s: not a provider error %v", endpoint, err)
		}
		var ie *i18n.Error
		if !errors.As(err, &ie) {
			t.Errorf("%s: no i18n message", endpoint)
		}
	}
	if long := errorDetail([]byte(`{"detail":"` + strings.Repeat("é", 400) + `"}`)); len([]rune(long)) != 301 {
		t.Errorf("long detail: %d runes", len([]rune(long)))
	}
	if _, err := fake.fal.Generate(context.Background(), testKey, Request{Family: "nano-banana-pro", Endpoint: "../evil"}); err == nil ||
		!strings.Contains(err.Error(), "Invalid endpoint") {
		t.Errorf("bad endpoint: %v", err)
	}
}

// TestFalTimeout: a provider that does not answer in time ends the call with the context's
// error (the worker turns it into its timeout message); an unreachable one says so.
func TestFalTimeout(t *testing.T) {
	release := make(chan struct{})
	fake := newFakeFal(t, func(w http.ResponseWriter, r *http.Request, _ *fakeFal) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := fake.fal.Generate(ctx, testKey, Request{Family: "flux-klein", Endpoint: "x/y", Prompt: "x", Images: 1,
		References: [][]byte{testPNG(t, 4, 4, false)}, Params: Params{Width: 1024, Height: 1024}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	if IsNotBilled(err) {
		t.Error("a timeout counts as not billed")
	}
	down := &Fal{RunURL: "https://127.0.0.1:1", APIURL: "https://127.0.0.1:1", Client: fake.srv.Client()}
	_, err = down.Generate(context.Background(), testKey, Request{Family: "flux-klein", Endpoint: "x/y", Prompt: "x",
		Images: 1, References: [][]byte{testPNG(t, 4, 4, false)}, Params: Params{Width: 1024, Height: 1024}})
	if err == nil || !strings.Contains(err.Error(), "fal could not be reached") {
		t.Errorf("unreachable: %v", err)
	}
}

// TestFalCheckKeyAndPrices: the free key check (GET /v1/models) and the listed prices.
func TestFalCheckKeyAndPrices(t *testing.T) {
	fake := newFakeFal(t, func(w http.ResponseWriter, r *http.Request, _ *fakeFal) {
		if r.Header.Get("Authorization") != "Key "+testKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"type":"authorization_error","message":"Invalid API key"}}`)
			return
		}
		ep := r.URL.Query().Get("endpoint_id")
		if strings.HasPrefix(ep, "fal-ai/unknown") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"type":"not_found","message":"Endpoint(s) not found"}}`)
			return
		}
		switch r.URL.Path {
		case "/api/v1/models":
			_, _ = io.WriteString(w, `{"models":[{"endpoint_id":"`+ep+`"}]}`)
		case "/api/v1/models/pricing":
			_, _ = io.WriteString(w, `{"prices":[{"endpoint_id":"`+ep+`","unit_price":0.15,"unit":"images","currency":"USD"}]}`)
		}
	})
	ctx := context.Background()
	if err := fake.fal.CheckKey(ctx, testKey, "fal-ai/nano-banana-pro/edit"); err != nil {
		t.Fatalf("good key: %v", err)
	}
	r := fake.requests()[0]
	if r.Method != http.MethodGet || r.Path != "/api/v1/models" || r.Query != "endpoint_id=fal-ai%2Fnano-banana-pro%2Fedit" {
		t.Errorf("check request: %s %s?%s", r.Method, r.Path, r.Query)
	}
	err := fake.fal.CheckKey(ctx, "wrong-key-123", "fal-ai/nano-banana-pro/edit")
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.KeyAccepted || pe.Status != 401 || !strings.Contains(err.Error(), "rejected the API key") {
		t.Errorf("bad key: %v", err)
	}
	err = fake.fal.CheckKey(ctx, testKey, "fal-ai/unknown/edit")
	if !errors.As(err, &pe) || !pe.KeyAccepted || !strings.Contains(err.Error(), "does not know the endpoint fal-ai/unknown/edit") {
		t.Errorf("unknown endpoint: %v", err)
	}
	prices, err := fake.fal.Prices(ctx, testKey, []string{"fal-ai/nano-banana-pro/edit", "fal-ai/unknown/edit",
		"fal-ai/nano-banana-pro/edit", "not an endpoint"})
	if err != nil || len(prices) != 1 || prices["fal-ai/nano-banana-pro/edit"].UnitPrice != 0.15 ||
		prices["fal-ai/nano-banana-pro/edit"].Unit != "images" {
		t.Errorf("prices: %v %v", prices, err)
	}
	for _, r := range fake.requests() {
		if r.Method != http.MethodGet {
			t.Errorf("a key check sent %s %s", r.Method, r.Path)
		}
	}
}

// TestParseDataURI: the forms of a data URI.
func TestParseDataURI(t *testing.T) {
	raw := []byte("\x89PNG-ish")
	for _, s := range []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(raw),
		"data:image/png;base64," + base64.RawStdEncoding.EncodeToString(raw)} {
		im, err := parseDataURI(s)
		if err != nil || !bytes.Equal(im.Data, raw) || im.ContentType != "image/png" {
			t.Errorf("%s: %v %q", s, err, im.ContentType)
		}
	}
	for _, s := range []string{"data:image/png,plain", "data:image/png;base64", "data:;base64,***"} {
		if _, err := parseDataURI(s); err == nil {
			t.Errorf("%s accepted", s)
		}
	}
}
