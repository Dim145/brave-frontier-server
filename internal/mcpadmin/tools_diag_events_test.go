package mcpadmin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

func TestDiagEventTools(t *testing.T) {
	archive, root := t.TempDir(), t.TempDir()
	for name, text := range map[string]string{
		"event_rotation.json": `{"about":"","first_week":"2026-10-26","grace_seconds":900,"pool":[{"name":"Gods","token":48,"payouts":[],"offers":[]},{"name":"Summer","token":50,"payouts":[],"offers":[]}]}`,
		"event_exchange.json": `[]`, "login_campaign.json": `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":2}]}]`,
		"summon_rotation.json": `{"about":"","first_week":"2026-10-26","grace_seconds":900,"default_art":"d.png","after_tile":3,"slot_tiles":[21],"pool":[]}`,
	} {
		if err := os.WriteFile(filepath.Join(archive, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The dry-run validation reads the tokens of the game cache.
	tokens := []packets.EventTokenInfo{{TokenID: 48, Name: "Valiant Medal"}, {TokenID: 50, Name: "Shell"}}
	c := cache.New()
	f := reflect.ValueOf(c).Elem().FieldByName("eventTokenMst")
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(tokens))
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	var ov *overlay.Service
	e := newEnv(t, func(cfg *Config) {
		ov = overlay.New(overlay.Config{Root: root, ArchiveRoot: archive, DB: cfg.DB, Log: quiet, Restart: func() error { return nil }})
		cfg.Overlay = func() *overlay.Service { return ov }
		snap := catalog.Build(catalog.Sources{Tokens: tokens})
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Catalog: func() *catalog.Snapshot { return snap }, Log: quiet})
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
	if _, got := call("event_folder", nil); !strings.Contains(got, `"code":"missions_open"`) || !strings.Contains(got, ` of 6"`) {
		t.Errorf("event_folder: %s", got)
	}
	if _, got := call("weeks_check", map[string]any{"weeks": 3}); !strings.Contains(got, "weeks.event_closed") || strings.Count(got, `"week":`) != 3 {
		t.Errorf("weeks_check: %s", got)
	}
	if _, got := call("login_calendar_review", nil); !strings.Contains(got, `"count":2`) || !strings.Contains(got, `"not_started"`) {
		t.Errorf("login_calendar_review: %s", got)
	}
	if _, got := call("login_calendar_review", map[string]any{"repeat": "loop", "days": []any{map[string]any{"day": 1, "rewards": []any{map[string]any{"kind": "zel", "name": "", "id": 0, "count": 7}}}}}); !strings.Contains(got, `"count":7`) {
		t.Errorf("login_calendar_review of a draft: %s", got)
	}
	for _, args := range []map[string]any{{"weeks": 99}, {"from": "soon"}} {
		if _, refused := callTool(t, cs, "weeks_check", args); refused == "" {
			t.Errorf("weeks_check %v accepted", args)
		}
	}

	day := func(weeks int) string { return e.clk.now().AddDate(0, 0, 7*weeks).Format(time.DateOnly) }
	if _, refused := callTool(t, cs, "event_swap_weeks", map[string]any{"week_a": day(0), "week_b": day(2)}); !strings.Contains(refused, "same event") {
		t.Errorf("swap of the same event: %q", refused)
	}
	args := map[string]any{"week_a": day(1), "week_b": day(2)}
	out, got := call("event_swap_weeks", args)
	if out["status"] != "preview" || !strings.Contains(got, `"every_weeks":2`) {
		t.Fatalf("preview: %s", got)
	}
	if st, _ := ov.EventRotation(); st.FromOverlay {
		t.Fatal("the preview wrote")
	}
	args["confirmation"] = out["confirmation"]
	if out, got = call("event_swap_weeks", args); out["status"] != "done" {
		t.Fatalf("write: %s", got)
	}
	if st, _ := ov.EventRotation(); !st.FromOverlay || st.Rotation.Pool[0].Name != "Summer" {
		t.Errorf("rotation: %+v", st)
	}
}
