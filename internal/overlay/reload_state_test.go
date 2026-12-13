package overlay

import (
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// TestHotAIState checks the state of server/archive/ai.json, read again within 2 s (extension
// X23): written, reload imminent; taken by the forge, applied; rejected, the AIs in service do
// not change. The other archives stay read at startup.
func TestHotAIState(t *testing.T) {
	const path = "server/archive/ai.json"
	if spec, ok := Lookup(path); !ok || spec.Kind.ID != KindRecords || spec.Kind.Apply != ApplyHot {
		t.Fatalf("ai.json: %+v %v", spec, ok)
	}
	if spec, ok := Lookup("server/archive/gacha.json"); !ok || spec.Kind.Apply != ApplyBoot {
		t.Fatalf("gacha.json: %+v %v", spec, ok)
	}
	forge.ClearArchiveStatus("ai.json")
	t.Cleanup(func() { forge.ClearArchiveStatus("ai.json") })
	f := newFixture(t, map[string]string{path: `{"format": 1, "file": "ai.json", "records": []}`})
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "ai.json"), "[]") // the game's own AIs
	st, err := f.s.State(ctx, path)
	if err != nil || st.State != StateReload || st.Pending {
		t.Fatalf("written: %+v %v", st, err)
	}
	forge.SetArchiveStatus("ai.json", forge.ArchiveStatus{Sha256: st.SHA, Mode: "records", Applied: true})
	if st, err = f.s.State(ctx, path); err != nil || st.State != StateApplied || !strings.Contains(inEN(st.Detail), "within 2 s") {
		t.Fatalf("taken: %+v %v", st, err)
	}
	forge.SetArchiveStatus("ai.json", forge.ArchiveStatus{Sha256: st.SHA, Mode: "records", Error: "format must be 1."})
	if st, err = f.s.State(ctx, path); err != nil || st.State != StateRefused || !strings.Contains(inEN(st.Detail), "The AIs in service do not change") {
		t.Fatalf("rejected: %+v %v", st, err)
	}
}
