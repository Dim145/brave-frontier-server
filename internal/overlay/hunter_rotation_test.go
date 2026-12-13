package overlay

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestHunterRotationChange: format 2 of frontier_hunter.json (extension X30) is checked event
// by event, previewed, written, read back, and placed by its shape at import.
func TestHunterRotationChange(t *testing.T) {
	f := newFixture(t, nil)
	hunterImage(t, f)
	s := f.s
	ctx := context.Background()
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "mission.json"), `[{"id": 5001}, {"id": 5002}, {"id": 5003}]`)

	bad, err := s.HunterRotationChange([]int32{97, 61}, 1, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep, _ := s.Validate(ctx, []Change{bad}); !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, "61") {
		t.Fatalf("rotation with an event without a dungeon: %+v", rep.Files[0].After)
	}
	ch, err := s.HunterRotationChange([]int32{97, 60}, 2, 2900, "")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked {
		t.Fatalf("rotation: %+v %v", rep, err)
	}
	var effects []string
	for _, m := range rep.Files[0].Effects {
		effects = append(effects, m.String())
	}
	all := strings.Join(effects, "\n")
	for _, want := range []string{"events 97, 60 in turn, 2 week(s) each, the first one in game week 2900", "With a rotation, the event changes on Monday"} {
		if !strings.Contains(all, want) {
			t.Errorf("effects without %q:\n%s", want, all)
		}
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	tab, err := s.HunterEvents()
	if err != nil || !slices.Equal(tab.Rotation, []int32{97, 60}) || tab.Weeks != 2 || tab.FirstWeek != 2900 || tab.File != 97 || tab.Next != 97 || !tab.ByFile {
		t.Fatalf("table: %+v %v", tab, err)
	}
	var v any
	_ = json.Unmarshal(ch.Content, &v)
	if p, ok := deducePath(v); !ok || p != PathHunterEvent {
		t.Fatalf("import by shape: %q %v", p, ok)
	}
	_ = json.Unmarshal([]byte(`{"format": 2, "rotation": [1, 2], "first_week": 0, "colour": 1}`), &v)
	if p, _ := deducePath(v); p == PathHunterEvent {
		t.Error("a foreign field placed as the Frontier Hunter event")
	}
}
