package players

// Batch AA2: the alternate artworks on the Units tab and on the page of a unit (list, remove,
// the artwork shown, rights). Giving and the bounds are checked in admincore; the game
// tables of this module's tests have no alternate artwork, so giving is rejected here.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// withAltArt gives Fencer Vargas (10011) an alternate artwork in the module's catalog.
func withAltArt(_ *db.DB, cfg *Config) {
	snap := catalog.Build(catalog.Sources{Units: []packets.UnitMst{{ID: 10011, UnitName: "Fencer Vargas", Rarity: 2, Element: 1,
		ExtHomeImgPos: "0:0"}}})
	cfg.Catalog = func() *catalog.Snapshot { return snap }
}

func TestAltArtsTabAndPage(t *testing.T) {
	e := newEnv(t, withAltArt)
	b := e.owner()
	uid := strconv.FormatInt(e.unitOf("P1"), 10)
	page := "/players/P1/units/" + uid

	// Not unlocked: the choice is offered, disabled.
	code, body := b.get(page)
	if code != 200 || !strings.Contains(body, `name="art" value="alt" disabled`) || !strings.Contains(body, "not unlocked: Merit Shop") {
		t.Errorf("unit page before the unlock: %d", code)
	}
	code, body = b.get("/players/P1/units")
	if code != 200 || !strings.Contains(body, `id="alt-arts"`) || !strings.Contains(body, "No alternate artwork unlocked.") {
		t.Errorf("Units tab before the unlock: %d", code)
	}
	// Giving a species that the game tables do not give an alternate artwork: rejected next to
	// its form, audited.
	code, body, _ = b.post("/players/P1/alt-arts/give", url.Values{"species": {"10011"}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "has no alternate artwork") {
		t.Errorf("give: %d", code)
	}
	if v := e.val("SELECT COUNT(*) FROM admin_audit_log WHERE action = 'players.altart.give' AND result = 'refused';"); v != "1" {
		t.Errorf("refusal audited: %s", v)
	}
	code, body, _ = b.post("/players/P1/alt-arts/give", url.Values{"species": {"abc"}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "Alternate artwork: pick a unit.") {
		t.Errorf("give without a unit: %d", code)
	}

	// Unlocked (as the Merit Shop does): the unit shows it, the tab counts it.
	if _, err := e.db.Exec(ctx, "INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ('P1', 10011);"); err != nil {
		t.Fatal(err)
	}
	code, _, h := b.post(page+"/edit", url.Values{"art": {"alt"}, "level": {"1"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=unit-modified") {
		t.Fatalf("edit: %d %s", code, h.Get("Location"))
	}
	if v := e.val("SELECT unit_img_type FROM user_units WHERE user_unit_id = " + uid + ";"); v != "2" {
		t.Fatalf("unit_img_type: %s", v)
	}
	code, body = b.get("/players/P1/units")
	for _, want := range []string{"1 alternate artwork(s) unlocked", `action="/players/P1/alt-arts/remove"`, `name="species" value="10011"`,
		"alternate art", "no alternate frames in unit_mst"} {
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("Units tab: %d, %q missing", code, want)
		}
	}
	if _, body := b.get(page); !strings.Contains(body, `name="art" value="alt" checked`) {
		t.Error("unit page: the alternate artwork is not the one checked")
	}

	// Remove: the unit goes back to the ordinary artwork.
	code, _, h = b.post("/players/P1/alt-arts/remove", url.Values{"species": {"10011"}, "reason": {"test"}})
	if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=altart-removed") {
		t.Fatalf("remove: %d %s", code, h.Get("Location"))
	}
	if e.val("SELECT unit_img_type FROM user_units WHERE user_unit_id = "+uid+";") != "0" ||
		e.val("SELECT COUNT(*) FROM user_unit_alt_art;") != "0" ||
		e.val("SELECT COUNT(*) FROM admin_audit_log WHERE action = 'players.altart.remove' AND result = 'ok';") != "1" {
		t.Error("remove: unlock, artwork or audit left")
	}
	code, body, _ = b.post("/players/P1/alt-arts/remove", url.Values{"species": {"10011"}})
	if code != http.StatusConflict || !strings.Contains(body, "does not have the alternate artwork") {
		t.Errorf("second removal: %d", code)
	}

	// A viewer reads, writes nothing.
	viewer := e.as("viewer", adminauth.RoleViewer)
	if _, body := viewer.get("/players/P1/units"); strings.Contains(body, "/alt-arts/give") {
		t.Error("viewer: give form shown")
	}
	for _, path := range []string{"/players/P1/alt-arts/give", "/players/P1/alt-arts/remove"} {
		if code, _, _ := viewer.post(path, url.Values{"species": {"10011"}}); code != http.StatusForbidden {
			t.Errorf("viewer, %s: %d", path, code)
		}
	}
}
