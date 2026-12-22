package summon

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/catalog"
)

// TestNoGameData renders every page of the section on a new install, without a file of the game: the
// page names the missing file and the setting of its folder, never an internal error.
func TestNoGameData(t *testing.T) {
	e := newEnvFrom(t, nil, catalog.Build(catalog.Sources{}))
	b, reader := e.owner(), e.viewer()
	for path, file := range map[string]string{"/gates": "gacha.json", "/gates?tab=fix": "gacha.json", "/gates?view=table": "gacha.json",
		"/gates/new": "gacha.json", "/gates/1000": "gacha.json", "/gates/1000/weights": "gacha.json", "/gates/1000/created": "gacha.json",
		"/gates/1000/export": "gacha.json", "/gates/tiles": "gacha_category_mst.json", "/gates/tickets": "summon_ticket_v2_mst.json",
		"/rotation": "gacha.json", "/rotation/pool": "summon_rotation.json", "/rotation/plan": "gacha.json",
		"/rotation/export": "summon_rotation.json", "/gates/import": "", "/gates/import/done": ""} {
		r := b.get(path)
		if r.code >= 300 && r.code < 400 {
			continue
		}
		if file == "" {
			checkPage(t, path, r)
			continue
		}
		checkPage(t, path, r, "A file of the game is missing", file, `href="/system#BF_`)
		if v := reader.get(path); v.code != 403 && (v.code != 200 || !strings.Contains(v.body, "A file of the game is missing")) {
			t.Errorf("%s for a viewer: %d", path, v.code)
		}
	}
	// A write says the same, and is not taken for a success.
	if r := b.post("/gates", "/gates/tiles", url.Values{}); r.code != http.StatusConflict || !strings.Contains(r.body, "gacha_category_mst.json") {
		t.Errorf("tiles written without a table: %d", r.code)
	}
}
