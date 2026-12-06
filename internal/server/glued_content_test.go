package server

import (
	"net/http"
	"testing"
)

// TestGluedContentE42 (intended deviation E42): the client asks for the event Bazaar labels
// at "/content" glued to the file name. The content file is served (by its name, or by its
// path under content/); a document_root file under that exact name stays the static
// router's; an unknown name, a path that leaves or a normal "/content/" keep the previous
// response.
func TestGluedContentE42(t *testing.T) {
	s, _ := testServer(t, map[string]string{
		"content/mytown_top/event_exchange_9001_label1.png": "LABEL1",
		"content/mytown_top/event_exchange_9002_label2.png": "LABEL2",
		"contentevent_exchange_9002_label2.png":             "RACINE",
		"content/x.png":                                     "X",
	})
	for _, c := range []struct {
		target string
		status int
		body   string
	}{
		// The name, found by the content index.
		{"/contentevent_exchange_9001_label1.png", http.StatusOK, "LABEL1"},
		{"/CONTENTevent_exchange_9001_label1.png", http.StatusOK, "LABEL1"},
		// A path under content/, glued.
		{"/contentmytown_top/event_exchange_9001_label1.png", http.StatusOK, "LABEL1"},
		// The document_root file under that exact name: the C++ path.
		{"/contentevent_exchange_9002_label2.png", http.StatusOK, "RACINE"},
		// The normal path, unchanged.
		{"/content/mytown_top/event_exchange_9001_label1.png", http.StatusOK, "LABEL1"},
	} {
		r := do(s, http.MethodGet, c.target, "")
		if r.status != c.status || string(r.body) != c.body {
			t.Errorf("%s: %d %q, want %d %q", c.target, r.status, r.body, c.status, c.body)
		}
	}
	// As before: 404 (no replacement image) for an unknown name, a path that leaves,
	// "/content" alone, a POST.
	for _, target := range []string{"/contentevent_exchange_9999_label1.png", "/content..%2fx.png", "/contentx/../x.png", "/content"} {
		if r := do(s, http.MethodGet, target, ""); r.status != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", target, r.status)
		}
	}
	if r := do(s, http.MethodPost, "/contentevent_exchange_9001_label1.png", ""); r.status == http.StatusOK {
		t.Errorf("POST served: %d", r.status)
	}
}
