package challenges

import (
	"net/http"
	"path/filepath"
	"testing"

	"bfserver/internal/cache"
)

// TestNoGameData: without any table of the game, with and without the overlay, no page fails.
func TestNoGameData(t *testing.T) {
	noGame = true
	t.Cleanup(func() { noGame = false })
	for _, root := range []string{"", filepath.Join(t.TempDir(), "balance")} {
		c := cache.New()
		prev := cache.Instance()
		cache.SetInstance(c)
		t.Cleanup(func() { cache.SetInstance(prev) })
		none := filepath.Join(t.TempDir(), "none")
		e := newEnvOn(t, c, root, none, none)
		b, v := e.owner(), e.viewer()
		for _, p := range []string{"/challenges", "/challenges/raids", "/challenges/raids/content", "/challenges/raids/content/2000", "/challenges/frontier-gate",
			"/challenges/frontier-hunter", "/challenges/frontier-hunter/event", "/challenges/frontier-hunter/rewards", "/challenges/frontier-hunter/rewards?line=new",
			"/challenges/frontier-hunter/plan", "/challenges/frontier-hunter/plan/when?event=97", "/challenges/frontier-hunter/plan/check?event=97",
			"/challenges/colosseum", "/challenges/arena", "/challenges/tasks", "/challenges/players/P1/raid", "/challenges/players/P1/frontier-gate",
			"/challenges/players/P1/frontier-hunter", "/challenges/players/P1/colosseum", "/challenges/players/P1/arena", "/challenges/players/P1/tasks",
			"/operations", "/operations/missing-files"} {
			for who, x := range map[string]*browser{"owner": b, "viewer": v} {
				if r := x.get(p); r.code >= http.StatusInternalServerError {
					t.Errorf("%s (%s, overlay %q): %d", p, who, root, r.code)
				}
			}
		}
		checkPage(t, "tasks", b.get("/challenges/tasks"), 200, "No task today", `href="/operations/missing-files"`)
		if root != "" {
			checkPage(t, "rewards", b.get("/challenges/frontier-hunter/rewards"), http.StatusConflict, "A table of the game is missing", `href="/operations/missing-files"`)
		}
		checkPage(t, "raids", b.get("/challenges/raids/content"), 200, "No raid quest", `href="/operations/missing-files"`)
	}
}
