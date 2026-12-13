package overlay

// The generated Arena bots (extension X27, server/arena_bots.json): the registry, the file
// written by the overlay, its dry-run verdict (the server's reader), its effects, its state
// once the server has read it again, and the import of a single file by its shape.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

func TestArenaBotsChange(t *testing.T) {
	f := newFixture(t, nil)
	s := f.s
	prev := forge.BalanceRoot()
	forge.SetBalanceRoot(f.root)
	t.Cleanup(func() {
		forge.SetBalanceRoot(prev)
		forge.GetArenaBots()
	})

	if spec, ok := Lookup(PathArenaBots); !ok || spec.Kind.ID != KindArenaBots || spec.Kind.Apply != ApplyHot || !spec.Writable ||
		spec.Domain != DomainChallens || !slices.Contains(FixedPaths(), PathArenaBots) {
		t.Fatalf("registry: %+v %v", spec, ok)
	}
	st, err := s.ArenaBots()
	if err != nil || st.Present || st.Bots.Enabled || st.Bots.LevelPct != 100 {
		t.Fatalf("no file: %+v %v", st, err)
	}
	if fs, err := s.State(ctx, PathArenaBots); err != nil || fs.State != StateAbsent || inEN(fs.Detail) != "The Arena keeps the two npc_mst bots." {
		t.Fatalf("state without a file: %+v %v", fs, err)
	}

	bots := forge.DefaultArenaBots()
	bots.Enabled, bots.SharePct, bots.LevelPct, bots.Style, bots.Names = true, 25, 120, forge.ArenaBotStyleOffensive, []string{"Ignis"}
	ch := s.ArenaBotsChange(bots, false, "")
	if ch.Path != PathArenaBots || !strings.HasPrefix(string(ch.Content), "{\n  \"format\": 1,\n  \"enabled\": true,\n  \"bot_share_pct\": 25,") {
		t.Fatalf("change: %+v", ch)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK || inEN(rep.Files[0].After.Summary) != "generated bots in service" {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if e := strings.Join(inENs(rep.Files[0].Effects), "\n"); !strings.Contains(e,
		"Arena bots: the two npc_mst bots → generated squads (5★ to 8★, level 120%, stats 100%, the strongest attackers, mixed elements, met in 25% of the searches when a player fits).") {
		t.Fatalf("effects: %s", e)
	}
	// What the server's reader rejects is blocked.
	bad := Change{Path: PathArenaBots, Content: []byte(`{"format": 1, "enabled": true, "level_pct": 500}`)}
	if rep, _ := s.Validate(ctx, []Change{bad}); !rep.Blocked || rep.Files[0].After.Error != "level_pct must be a whole number from 10 to 200." {
		t.Fatalf("rejected: %+v", rep.Files[0].After)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{bad}); err == nil {
		t.Fatal("written despite the refusal")
	}

	// Written: taken at the next Arena search, then applied.
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	if st, err = s.ArenaBots(); err != nil || !st.Present || st.SHA != sha(ch.Content) || st.Bots.SharePct != 25 || st.Bots.Names[0] != "Ignis" {
		t.Fatalf("after writing: %+v %v", st, err)
	}
	if b, ok := forge.GetArenaBots(); !ok || b.LevelPct != 120 {
		t.Fatalf("server: %+v %v", b, ok)
	}
	if fs, err := s.State(ctx, PathArenaBots); err != nil || fs.State != StateApplied {
		t.Fatalf("state: %+v %v", fs, err)
	}

	// Disabled: the npc_mst bots again.
	bots.Enabled = false
	off := s.ArenaBotsChange(bots, false, sha(ch.Content))
	rep, _ = s.Validate(ctx, []Change{off})
	if inEN(rep.Files[0].After.Summary) != "generated bots disabled: the npc_mst bots stay" ||
		!strings.Contains(strings.Join(inENs(rep.Files[0].Effects), "\n"), "→ the two npc_mst bots.") {
		t.Fatalf("disabled: %+v", rep.Files[0])
	}

	// A single imported file is placed by its shape.
	var v any
	_ = json.Unmarshal(ch.Content, &v)
	if p, ok := deducePath(v); !ok || p != PathArenaBots {
		t.Fatalf("import by shape: %q %v", p, ok)
	}
	_ = json.Unmarshal([]byte(`{"format": 1, "enabled": true}`), &v)
	if p, ok := deducePath(v); !ok || p != PathArenaBots {
		t.Fatalf("import by shape, short file: %q %v", p, ok)
	}

	// Removed: the file goes, the Arena keeps its npc_mst bots.
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{s.ArenaBotsChange(bots, true, sha(ch.Content))}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.read(PathArenaBots); ok {
		t.Fatal("file still there")
	}
	if _, ok := forge.GetArenaBots(); ok {
		t.Fatal("generated bots still in service")
	}
}
