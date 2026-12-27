package mcpadmin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
)

// TestTickets: 200 tickets, three of which players hold; the totals count every ticket, whatever the
// page and the filter.
func TestTickets(t *testing.T) {
	dir := t.TempDir()
	rows := []string{`{"b0D2iq2d":"0","7Ffmi96v":"0","s35idar9":"Any Ticket","b38adb8i":"a.png"}`}
	for i := 1; i < 200; i++ {
		gate := "3000"
		if i > 150 {
			gate = "77"
		}
		rows = append(rows, fmt.Sprintf(`{"b0D2iq2d":"%d","7Ffmi96v":"%s","s35idar9":"Festival Ticket %d","b38adb8i":"s.png"}`, i, gate, i))
	}
	for name, text := range map[string]string{
		"mst/gacha_mst.json":            `{"5Y4GJeo3":[{"7Ffmi96v":"3000","4N27mkt1":"Fire Gate","03UGMHxF":"5","J3stQ7jd":"0"}]}`,
		"mst/gacha_category_mst.json":   `{"IBs49NiH":[]}`,
		"mst/summon_ticket_v2_mst.json": `{"hE1d083b":[` + strings.Join(rows, ",") + `]}`,
		"archive/gacha.json":            `[{"id":3000,"priority":1,"pool":[{"unit_id":10,"weight":1}]}]`,
		"archive/summon_rotation.json":  `{"about":"","first_week":"2026-10-26","grace_seconds":900,"default_art":"d.png","after_tile":3,"slot_tiles":[21],"pool":[{"gate":3000,"art":""}]}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t, func(cfg *Config) {
		ov := overlay.New(overlay.Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"), DB: cfg.DB, Log: quiet})
		cfg.Overlay = func() *overlay.Service { return ov }
		snap := catalog.Build(catalog.Sources{})
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Catalog: func() *catalog.Snapshot { return snap },
			HasFile: func(string) bool { return true }, Log: quiet})
	}, false)
	for _, r := range []struct {
		player    string
		id, count int
	}{{"P1", 5, 2}, {"P1", 199, 30}, {"P2", 5, 1}, {"P2", 0, 4}} {
		exec(t, e.d, "INSERT INTO user_summon_tickets_v2(user_id, ticket_id, count) VALUES ($1, $2, $3);", r.player, r.id, r.count)
	}
	exec(t, e.d, "UPDATE user_info SET summon_tickets = 6 WHERE id = 'P1';")
	_, secret := e.key("game.read")
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(args map[string]any) ticketsAnswer {
		t.Helper()
		out, refused := callTool(t, cs, "tickets_review", args)
		if refused != "" {
			t.Fatalf("%v: %s", args, refused)
		}
		if n := size(t, out); n > 10_000 {
			t.Errorf("%v: %d characters", args, n)
		}
		var got ticketsAnswer
		decode(t, out, &got)
		if got.AllHeld != 43 || got.Universal != 6 || got.UniversalPlayers != 1 || got.KindsHeld != 3 || got.Issues[diag.TicketNoGate] != 49 {
			t.Errorf("%v: totals %+v", args, got)
		}
		return got
	}
	seen := map[string]bool{}
	for offset := 0; ; {
		got := call(map[string]any{"offset": offset})
		for _, l := range got.Tickets {
			seen[l.ID] = true
		}
		if got.Total != 200 {
			t.Fatalf("page: %+v", got.listPage)
		}
		if offset = got.NextOffset; offset == 0 {
			break
		}
	}
	if len(seen) != 200 {
		t.Errorf("%d tickets over the pages", len(seen))
	}
	first := call(nil)
	if l := first.Tickets[0]; !l.Any || l.Gate != nil || l.Held != 4 || l.Name != "Any Ticket" {
		t.Errorf("ticket of every gate: %+v", l)
	}
	if l := first.Tickets[5]; l.Any || l.Gate == nil || l.Gate.Name != "Fire Gate" || l.Held != 3 || l.Owned != 2 || !l.OnRail || l.Issues != nil {
		t.Errorf("held ticket: %+v", l)
	}
	if got := call(map[string]any{"list": "held"}); got.Total != 3 || got.Tickets[0].ID != "199" || got.Tickets[1].ID != "0" || got.Tickets[2].ID != "5" {
		t.Errorf("held: %+v", got.Tickets)
	}
	if got := call(map[string]any{"list": "issues", "limit": 1}); got.Total != 49 || got.Tickets[0].ID != "151" {
		t.Errorf("issues: %+v", got)
	}
	if got := call(map[string]any{"query": "ticket 199"}); got.Total != 1 || got.Tickets[0].ID != "199" {
		t.Errorf("query: %+v", got.Tickets)
	}
	// id 0 is a ticket like the others.
	for id, name := range map[int]string{0: "Any Ticket", 5: "Festival Ticket 5"} {
		if out, refused := callTool(t, cs, "tickets_review", map[string]any{"id": id}); refused != "" || out["name"] != name || !strings.HasPrefix(fmt.Sprint(out["icon"]), "summon_ticket_v2/") {
			t.Errorf("ticket %d: %s %v", id, refused, out)
		}
	}
	for want, args := range map[string]map[string]any{"not both": {"id": 0, "list": "held"}, "unknown list": {"list": "owned"}, "no ticket 999": {"id": 999}} {
		if _, refused := callTool(t, cs, "tickets_review", args); !strings.Contains(refused, want) {
			t.Errorf("%v: %q, expected %q", args, refused, want)
		}
	}
}
