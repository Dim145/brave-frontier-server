package challenges

// Generated Arena bots (extension X27, server/arena_bots.json): the "Bots" panel of the Arena
// page, the dry-run validation, the write through the overlay, the form's rejections next to
// their field, the return to the npc_mst bots, the roles.

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

func TestArenaBotsPanel(t *testing.T) {
	e := newEnvWith(t, true)
	prev := forge.BalanceRoot()
	forge.SetBalanceRoot(e.root)
	t.Cleanup(func() {
		forge.SetBalanceRoot(prev)
		forge.GetArenaBots()
	})
	b := e.owner()

	r := b.get(arenaPath)
	checkPage(t, "panel", r, 200, `id="title-bots"`, "npc_mst bots", "Settings of the generated bots", `name="bots-enabled"`,
		`<option value="0" selected>off: the npc_mst bots</option>`, `name="bots-level" type="number" min="10" max="200"`,
		`required value="100"`, `<option value="8" selected>Omni (8)</option>`, `<option value="balanced" selected>`)
	absent(t, "panel", r, "Back to the npc_mst bots")

	form := func(op string, set map[string]string) url.Values {
		v := url.Values{"op": {op}, "bots-enabled": {"1"}, "bots-share": {"20"}, "bots-level": {"110"}, "bots-stats": {"120"},
			"bots-rarity-min": {"6"}, "bots-rarity-max": {"8"}, "bots-style": {"offensive"}, "bots-elements": {"counter"},
			"bots-names": {"Ignis\r\n\r\n  Mère Lune  \n"}}
		for k, val := range set {
			v.Set(k, val)
		}
		return v
	}
	// Dry run: the preview and its effect, nothing written.
	r = b.post(arenaPath, arenaPath, form("check", nil))
	checkPage(t, "preview", r, 200, "Preview", "The server would take this change as soon as it is written, without a restart",
		"Arena bots: the two npc_mst bots → generated squads (6★ to 8★, level 110%, stats 120%, the strongest attackers, the element strong against the player's leader, met in 20% of the searches when a player fits).")
	if e.read(overlay.PathArenaBots) != "" {
		t.Fatal("a dry run wrote")
	}
	// The form's rejections, each next to its field; nothing written.
	for _, c := range []struct{ field, value, want string }{
		{"bots-share", "101", "A whole number from 0 to 100."},
		{"bots-level", "abc", "A whole number from 10 to 200."},
		{"bots-stats", "49", "A whole number from 50 to 300."},
		{"bots-rarity-min", "9", "Pick a rarity from the list."},
		{"bots-rarity-max", "5", "The highest rarity cannot be below the lowest one."},
		{"bots-style", "wild", "Pick a style from the list."},
		{"bots-elements", "", "Pick an element mode from the list."},
		{"bots-names", "A name far too long for a bot", "a name has 1 to 20 characters"},
	} {
		r = b.post(arenaPath, arenaPath, form("save", map[string]string{c.field: c.value}))
		checkPage(t, c.field, r, http.StatusUnprocessableEntity, `id="`+c.field+`-err"`, c.want, `<a href="#`+c.field+`">`)
	}
	if e.read(overlay.PathArenaBots) != "" {
		t.Fatal("a rejection wrote")
	}

	// Write: the file, a version, an audit line; the server takes it at the next search.
	r = b.post(arenaPath, arenaPath, form("save", nil))
	if r.code != 303 || r.loc != arenaPath+"?done=bots#title-bots" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read(overlay.PathArenaBots)
	p := forge.ParseArenaBots([]byte(got))
	if p.Bots == nil || !p.Bots.Enabled || p.Bots.SharePct != 20 || p.Bots.LevelPct != 110 || p.Bots.StatsPct != 120 ||
		p.Bots.RarityMin != 6 || p.Bots.Style != "offensive" || p.Bots.Elements != "counter" ||
		strings.Join(p.Bots.Names, "|") != "Ignis|Mère Lune" {
		t.Fatalf("file %q:\n%s", p.Error, got)
	}
	if a := e.lastAudit("overlay.write"); a.Result != audit.ResultOK || a.TargetID != overlay.PathArenaBots || a.ActorName != "admin" {
		t.Fatalf("audit: %+v", a)
	}
	r = b.get(r.loc)
	checkPage(t, "after the write", r, 200, "Saved in server/arena_bots.json", "generated squads", `required value="110"`,
		"Ignis\nMère Lune</textarea>", "Back to the npc_mst bots", `<option value="counter" selected>`)
	if bots, ok := forge.GetArenaBots(); !ok || bots.LevelPct != 110 {
		t.Fatalf("server: %+v %v", bots, ok)
	}
	if r = b.post(arenaPath, arenaPath, form("save", nil)); r.code != 303 || r.loc != arenaPath+"?done=unchanged#title-bots" {
		t.Fatalf("identical write: %d %s", r.code, r.loc)
	}
	// A form prepared on an outdated version: conflict, nothing written.
	conflict := form("save", map[string]string{"bots-level": "90"})
	conflict.Set("base", "0000")
	checkPage(t, "conflict", b.post(arenaPath, arenaPath, conflict), http.StatusConflict, "Conflict")
	if e.read(overlay.PathArenaBots) != got {
		t.Fatal("a conflict wrote")
	}

	// The viewer reads without a form and does not write.
	v := e.viewer()
	r = v.get(arenaPath)
	checkPage(t, "viewer", r, 200, `id="title-bots"`, "generated squads")
	absent(t, "viewer", r, `name="bots-level"`, "Back to the npc_mst bots")
	if r = v.post(arenaPath, arenaPath, form("save", nil)); r.code != http.StatusForbidden {
		t.Fatalf("viewer: %d", r.code)
	}

	// Back to the npc_mst bots: the file is deleted, a version is kept.
	r = b.post(arenaPath, arenaPath, url.Values{"op": {"remove"}})
	if r.code != 303 || r.loc != arenaPath+"?done=bots-off#title-bots" || e.read(overlay.PathArenaBots) != "" {
		t.Fatalf("remove: %d %s", r.code, r.loc)
	}
	if _, ok := forge.GetArenaBots(); ok {
		t.Fatal("generated bots still in service")
	}
	checkPage(t, "removed", b.get(arenaPath+"?done=bots-off"), 200, "the Arena keeps the npc_mst bots again")
	checkPage(t, "nothing to remove", b.post(arenaPath, arenaPath, url.Values{"op": {"remove"}}), http.StatusUnprocessableEntity,
		"No file sets the bots")
}

// Without an overlay the panel says so and offers no form.
func TestArenaBotsPanelWithoutOverlay(t *testing.T) {
	e := newEnvWith(t, false)
	b := e.owner()
	r := b.get(arenaPath)
	checkPage(t, "no overlay", r, 200, `id="title-bots"`, "The overlay is disabled")
	absent(t, "no overlay", r, `name="bots-level"`)
	if r = b.post(arenaPath, arenaPath, url.Values{"op": {"save"}}); r.code != http.StatusConflict || !strings.Contains(r.body, "Overlay disabled") {
		t.Fatalf("write without overlay: %d", r.code)
	}
}
