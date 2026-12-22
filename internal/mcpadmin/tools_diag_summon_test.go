package mcpadmin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
)

func TestDiagSummonTools(t *testing.T) {
	dir := t.TempDir()
	gate := func(id, name string) string {
		return `{"7Ffmi96v":"` + id + `","4N27mkt1":"` + name + `","03UGMHxF":"5","J3stQ7jd":"0"}`
	}
	for name, text := range map[string]string{
		"mst/gacha_mst.json":            `{"5Y4GJeo3":[` + gate("3000", "Fire") + `,` + gate("4000", "Water") + `]}`,
		"mst/gacha_category_mst.json":   `{"IBs49NiH":[{"vx9uyQVQ":"3","In7lGGLn":"t3.png","2r4EoNt4":2,"3rCmq58M":"3000","qA7M9EjP":0,"SzV0Nps7":2147483647}]}`,
		"mst/summon_ticket_v2_mst.json": `{"hE1d083b":[{"b0D2iq2d":"1","7Ffmi96v":"77","s35idar9":"Spring","b38adb8i":"s.png"}]}`,
		"archive/gacha.json":            `[{"id":3000,"priority":1,"pool":[{"unit_id":10,"weight":1}]},{"id":4000,"priority":2,"pool":[{"unit_id":10,"weight":1}]}]`,
		"archive/summon_rotation.json":  `{"about":"","first_week":"2026-10-26","grace_seconds":900,"default_art":"d.png","after_tile":3,"slot_tiles":[21],"pool":[{"gate":3000,"art":""},{"gate":4000,"art":""}]}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var ov *overlay.Service
	e := newEnv(t, func(cfg *Config) {
		ov = overlay.New(overlay.Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
			DB: cfg.DB, Log: quiet, Restart: func() error { return nil }})
		cfg.Overlay = func() *overlay.Service { return ov }
		snap := catalog.Build(catalog.Sources{})
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Catalog: func() *catalog.Snapshot { return snap },
			HasFile: func(string) bool { return false }, Log: quiet})
	}, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, args map[string]any) (map[string]any, string) {
		t.Helper()
		out, refused := callTool(t, cs, name, args)
		if refused != "" {
			t.Fatalf("%s: %s", name, refused)
		}
		b, _ := json.Marshal(out)
		return out, string(b)
	}
	if _, got := call("rail_board", map[string]any{"weeks": 3}); !strings.Contains(got, "Fire") || !strings.Contains(got, diag.RailNoImage) {
		t.Errorf("rail_board: %s", got)
	}
	if _, got := call("tickets_review", nil); !strings.Contains(got, diag.TicketNoGate) {
		t.Errorf("tickets_review: %s", got)
	}
	for _, args := range []map[string]any{{"change": "swap_gates", "gate": 3000, "with": 3000}, {"change": "swap_weeks"},
		{"change": "image", "gate": 3000, "image": "none.png"}, {"change": "shuffle"}} {
		if _, refused := callTool(t, cs, "rotation_change", args); refused == "" {
			t.Errorf("rotation_change %v accepted", args)
		}
	}
	args := map[string]any{"change": "swap_gates", "gate": 3000, "with": 4000}
	out, got := call("rotation_change", args)
	if out["status"] != "preview" {
		t.Fatalf("preview: %s", got)
	}
	if st, _ := ov.SummonRotation(); st.Rotation.Pool[0].Gate != 3000 {
		t.Fatal("the preview wrote")
	}
	args["confirmation"] = out["confirmation"]
	if out, got = call("rotation_change", args); out["status"] != "done" {
		t.Fatalf("write: %s", got)
	}
	if st, _ := ov.SummonRotation(); st.Rotation.Pool[0].Gate != 4000 {
		t.Errorf("rotation: %+v", st.Rotation.Pool)
	}
}
