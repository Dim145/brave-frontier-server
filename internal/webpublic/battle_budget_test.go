package webpublic

// Battle animations (batch 128, review 5-02): an anonymous client browsing more animations
// than the cache keeps (on the real content, ~387 MiB of sequences for a 32 MiB cache)
// triggered a composition on every request: 11 ms on average, up to 0.4 s, 1 to 2 cores
// busy. New compositions now have a budget per address.

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestBattleCompositionsBoundedPerAddress(t *testing.T) {
	f := newFixture(t, "en", nil)
	const units = 40
	for i := 0; i < units; i++ {
		f.sprite(strconv.Itoa(1001+i), map[string]string{"idle": testIdle})
	}
	b := f.site.battles
	first := f.do(http.MethodGet, "/img/unit/1001-battle.png", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("first animation: %d", first.Code)
	}
	// The cache keeps two images here.
	b.mu.Lock()
	b.maxBytes = 2 * first.Body.Len()
	b.mu.Unlock()
	codes := map[int]int{}
	requests := 1
	for round := 0; round < 3; round++ {
		for i := 0; i < units; i++ {
			w := f.do(http.MethodGet, "/img/unit/"+strconv.Itoa(1001+i)+"-battle.png", nil)
			codes[w.Code]++
			requests++
			if w.Code == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		}
	}
	_, _, composed := b.stats()
	t.Logf("%d requests from one address: codes %v, %d compositions", requests, codes, composed)
	if composed > battleBurst+1 {
		t.Errorf("an anonymous client had %d animations composed in %d requests (bound: %d)", composed, requests, battleBurst+1)
	}
	if codes[http.StatusTooManyRequests] == 0 {
		t.Error("no request refused beyond the budget")
	}
	// Another address keeps its budget.
	r := httptest.NewRequest(http.MethodGet, "/img/unit/1040-battle.png", nil)
	r.RemoteAddr = "203.0.113.9:4444"
	w := httptest.NewRecorder()
	f.site.ServeWeb(w, r, r.URL.Path)
	if w.Code != http.StatusOK {
		t.Errorf("other address: %d", w.Code)
	}
}
