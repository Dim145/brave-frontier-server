package missions

import (
	"strings"
	"testing"

	"bfserver/internal/cache"
)

// TestNoGameData renders every page of the section on a new install, without a table of the game: an
// empty state or a sentence that says what is missing, never an internal error.
func TestNoGameData(t *testing.T) {
	e := newEnvOn(t, cache.New(), nil)
	b, reader := e.owner(), e.viewer()
	for _, path := range []string{"/missions", "/missions?q=cave", "/missions?state=closed", "/missions?filter=boss", "/missions/1",
		"/missions/rewards/1", "/missions/battles/editor?mission=1", "/missions/battles", "/missions/rules", "/missions/rules?tab=problem", "/missions/rules/window?id=x",
		"/missions/rules/remove?kind=window&id=x", "/missions/vortex", "/missions/vortex/calendar", "/missions/vortex/edit?dungeon=1", "/missions/open",
		"/missions/open?q=cave", "/missions/open/when?what=mission-1", "/missions/open/check?what=mission-1&model=always", "/missions/open/done"} {
		for who, r := range map[string]resp{"owner": b.get(path), "viewer": reader.get(path)} {
			if r.code >= 500 || strings.TrimSpace(r.body) == "" && r.code < 300 {
				t.Errorf("%s (%s): %d\n%s", path, who, r.code, r.body)
			}
		}
	}
	checkPage(t, "/missions", b.get("/missions"), 200, "mission_mst.json")
}
