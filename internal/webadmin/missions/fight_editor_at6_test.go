package missions

import (
	"strings"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/packets"
)

// TestFightEditorArchiveWeights (batch AT6) covers this case: the archive fight of 100660
// has a chest of weight 2,500, beyond the hand-built fight cap (1,000, the C++ server's):
// copying it as is was rejected by the loader (AT6's proof). The editor brings the weights
// down to the cap and says so; the fight validates; the archive fight, served to the
// game, does not change.
func TestFightEditorArchiveWeights(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	a := archive.MissionArchiverInstance()
	src, ok := a.ArchivedMission(100660)
	if !ok {
		t.Skip("100660 missing from the archive")
	}
	before := string(packets.Marshal(&src))
	if why := a.ValidateMissionOverlay("100660.json", packets.Marshal(&src)); !strings.Contains(why, "treasure weight") {
		t.Skipf("the battle of 100660 passes the loader as is (%q)", why)
	}
	page := editorPath + "?mission=100660"
	r := b.get(page)
	checkPage(t, "editor", r, 200, "Start: the archive's battle (template).",
		"Chests: the archive has weights beyond the cap of handmade battles (1 to 1000, that of the C", // "++": &#43;
		"wave 2, enemy 3 (monster 22000): 1 chest row(s), the heaviest 2500 → 1000")
	form := formValues(t, r.body, "editor")
	if form.Get("v2-e3-c1-weight") != "1000" {
		t.Errorf("chest weight: %q", form.Get("v2-e3-c1-weight"))
	}
	checkPage(t, "dry-run validation", b.submit(form, "check"), 200, "The server would take this change")
	noFight(t, e, 100660, "dry-run validation")
	if again, _ := a.ArchivedMission(100660); string(packets.Marshal(&again)) != before {
		t.Fatal("the archive's battle changed")
	}
	// The fight in place (hand-built) is not touched: only the archive one is.
	checkPage(t, "empty battle", b.get(page+"&start=empty"), 200, "Start: an empty battle.")
}
