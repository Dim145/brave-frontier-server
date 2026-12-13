package challenge

import (
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/forge"
)

// Extension X27: with arena_bots.json enabled but a pool of fewer than five units (the hand
// cache has no unit with an AI), the Arena keeps its players and its npc_mst bots, even at
// bot_share_pct 100.
func TestArenaGeneratedBotsFallBack(t *testing.T) {
	testCache(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	prev := forge.BalanceRoot()
	root := t.TempDir()
	path := filepath.Join(root, "server", "arena_bots.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"format": 1, "enabled": true, "bot_share_pct": 100}`), 0o644); err != nil {
		t.Fatal(err)
	}
	forge.SetBalanceRoot(root)
	t.Cleanup(func() {
		_ = os.Remove(path)
		forge.GetArenaBots()
		forge.SetBalanceRoot(prev)
	})
	if _, ok := forge.GetArenaBots(); !ok {
		t.Fatal("arena_bots.json not taken")
	}

	a, _ := insertPlayer(t, d, "A", 30)
	insertPlayer(t, d, "B", 20)
	c, _ := insertPlayer(t, d, "C", 30)
	exec(t, d, "INSERT INTO user_arena (user_id, points) VALUES ('A', 1150), ('B', 2100), ('C', 900000);")

	_, m := success(t, ArenaMatching, a.body(""))
	if got := first(t, m, "fQ3XImM2")["h7eY3sAK"]; got != "B" {
		t.Fatalf("a player in range: %v", got)
	}
	_, m = success(t, ArenaMatching, c.body(""))
	if got := first(t, m, "fQ3XImM2")["h7eY3sAK"]; got != "ARENABOT2" {
		t.Fatalf("nobody in range: %v", got)
	}
}
