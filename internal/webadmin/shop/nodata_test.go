package shop

import (
	"net/url"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/overlay"
)

// TestNoGameData opens and posts the prices on a new install, without a file of the game: the page
// names the missing file and the setting of its folder, never an internal error.
func TestNoGameData(t *testing.T) {
	e := newEnv(t)
	e.ov = overlay.New(overlay.Config{Root: e.root, MstRoot: t.TempDir(), ArchiveRoot: t.TempDir(), DB: e.db, Log: quiet,
		Now: func() time.Time { return testNow }})
	b := e.owner()
	checkPage(t, "owner", b.get("/shop/expansions"), 200, "A file of the game is missing", "defines_mst.json", `href="/system#BF_MST_ROOT"`)
	checkPage(t, "nothing is written", b.post("/shop", "/shop/expansions", url.Values{"op": {"write"}, "I73XkAQi": {"3"}}), 409, "defines_mst.json")
	checkPage(t, "viewer", e.as("reader", adminauth.RoleViewer).get("/shop/expansions"), 200, "A file of the game is missing")
}
