package content

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// The X19 extension (seasonal themes): a file served instead of the game's one, and the long
// cache removed from the slots a theme changes under the same name.
func TestOverride(t *testing.T) {
	s := setup(t)
	themed := filepath.Join(t.TempDir(), "noel.jpg")
	if err := os.WriteFile(themed, []byte("noel"), 0o644); err != nil {
		t.Fatal(err)
	}
	serve := func(p string) (string, string) {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec.Body.String(), rec.Header().Get("Cache-Control")
	}
	if body, cc := serve("/content/area/a.jpg?v=132"); body != "jpg" || cc != cacheLong {
		t.Fatalf("without override: %q %q", body, cc)
	}
	s.SetOverride(func(rel string) (string, bool) {
		switch rel {
		case "/content/area/a.jpg":
			return themed, true
		case "/content/sam/X/x_64.png":
			return "", true // slot without a theme file: the game's one, to revalidate
		}
		return "", false
	})
	if body, cc := serve("/content/area/a.jpg?v=132"); body != "noel" || cc != cacheRevalidate {
		t.Errorf("overridden: %q %q", body, cc)
	}
	if body, cc := serve("/content/sam/X/x_64.png"); body != "png-by-name" || cc != cacheRevalidate {
		t.Errorf("to revalidate: %q %q", body, cc)
	}
	if body, cc := serve("/mst/Ver1_abc.dat"); body != "mst" || cc != cacheLong {
		t.Errorf("outside the theme: %q %q", body, cc)
	}
	s.SetOverride(nil)
	if body, cc := serve("/content/area/a.jpg"); body != "jpg" || cc != cacheLong {
		t.Errorf("override removed: %q %q", body, cc)
	}
}
