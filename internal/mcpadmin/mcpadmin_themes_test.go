package mcpadmin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/themes"
)

func themesWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func themesPNG(t *testing.T, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = c
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func themesJPEG(t *testing.T, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			img.Set(x, y, color.RGBA{c, 0, 0, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// themesEnv is the MCP server with a themes service: the F_RELOAD_FILE_MST table of the
// "game" (two rows) and the files of the 2016 Christmas archive theme (background, footer,
// title background).
func themesEnv(t *testing.T, absent bool) *env {
	t.Helper()
	dir := t.TempDir()
	assets, mst, balance := filepath.Join(dir, "assets"), filepath.Join(dir, "mst"), filepath.Join(dir, "balance")
	themesWriteFile(t, filepath.Join(mst, "version_info_mst.json"),
		[]byte(`{"KeC10fuL":[{"moWQ30GH":"F_RELOAD_FILE_MST","e3QNsuZ8":"RELOAD FILE","d2RFtP8T":"779","H6k1LIxC":"1","5kbnkTp0":"2"}]}`))
	rows := []json.RawMessage{json.RawMessage(`{"92VHUDEC":"3133","6qjD4Jdh":"a.png"}`), json.RawMessage(`{"92VHUDEC":"3134","6qjD4Jdh":"b.png"}`)}
	themesWriteFile(t, filepath.Join(assets, "mst", "Ver779_kpN3M6tK.dat"), forge.EncodeClientPart(rows, "1U9ouXzP"))
	themesWriteFile(t, filepath.Join(assets, "content", "common", "base.jpg"), themesJPEG(t, 640, 1136, 1))
	themesWriteFile(t, filepath.Join(assets, "content", "_Holiday2016", "common", "base.jpg"), themesJPEG(t, 640, 1136, 200))
	themesWriteFile(t, filepath.Join(assets, "content", "_Holiday2016", "footer", "footer_btn.png"), themesPNG(t, 512, 872, 9))
	themesWriteFile(t, filepath.Join(assets, "content", "wallpaper", "xmas_title_zeruiah.jpg"), themesJPEG(t, 640, 1136, 50))
	find := func(rel string) (string, bool) {
		p := filepath.Join(assets, "content", filepath.FromSlash(rel))
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
		return "", false
	}
	return newEnv(t, func(cfg *Config) {
		if absent {
			cfg.Themes = func() *themes.Service { return nil }
			return
		}
		svc, err := themes.New(ctx, themes.Config{DB: cfg.DB, BalanceRoot: balance, AssetRoots: []string{assets}, MstRoot: mst, Find: find,
			Log: quiet, Now: cfg.Now, Location: time.UTC})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Themes = func() *themes.Service { return svc }
	}, false)
}

// TestThemesTools checks the seasonal theme tools. A themes.read key does not see the write
// ones; reference (slots, presets); theme created (name required), image rejected (not a
// JPEG, two sources, unknown slot), image set: the theme active in its window is served
// at once (switch returned, calendar reason); revision required and conflict; preset
// (missing files reported); two-step manual switch (unknown mode rejected, single-use
// token); two-step reload; history, calendar; two-step deletion (theme modified between
// the two: rejected); audit in the key's name.
func TestThemesTools(t *testing.T) {
	e := themesEnv(t, false)

	_, readSecret := e.key(mcpkeys.ScopeThemesRead)
	rs, err := e.client(readSecret)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := rs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, tl := range tools.Tools {
		listed[tl.Name] = true
	}
	n := 0
	for name, scope := range e.h.Names() {
		if scope != mcpkeys.ScopeThemesRead && scope != mcpkeys.ScopeThemesWrite {
			continue
		}
		n++
		if listed[name] != (scope == mcpkeys.ScopeThemesRead) {
			t.Errorf("themes.read key: %s (%s) listed %v", name, scope, listed[name])
		}
	}
	if n != 12 {
		t.Errorf("%d theme tools, 12 expected", n)
	}
	out, msg := callTool(t, rs, "themes_state", nil)
	if state, _ := out["state"].(map[string]any); msg != "" || state["served"] != nil || state["problem"] != "" {
		t.Fatalf("themes_state (no switch): %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, rs, "themes_reference", nil)
	if msg != "" || !strings.Contains(toJSON(out), `"slot":"footer"`) || !strings.Contains(toJSON(out), `"preset":"christmas2016"`) {
		t.Fatalf("themes_reference: %s %s", msg, toJSON(out))
	}
	if _, msg := callTool(t, rs, "theme_save", map[string]any{"name": "x"}); msg == "" {
		t.Error("theme_save without the themes.write scope")
	}
	rs.Close()

	k, secret := e.key(mcpkeys.ScopeThemesRead, mcpkeys.ScopeThemesWrite)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	// New theme, in a window that contains now.
	if _, msg := callTool(t, cs, "theme_save", map[string]any{"description": "no name"}); !strings.Contains(msg, "Give the theme a name") {
		t.Fatalf("theme without a name: %q", msg)
	}
	now := time.Now().UTC()
	out, msg = callTool(t, cs, "theme_save", map[string]any{"name": "Winter", "rule": "window", "enabled": true,
		"start": now.Add(-time.Hour).Format("2006-01-02 15:04"), "end": now.Add(2 * time.Hour).Format("2006-01-02 15:04")})
	th, _ := out["theme"].(map[string]any)
	if msg != "" || th["name"] != "Winter" || out["switch"] != nil {
		t.Fatalf("theme_save (new): %s %s", msg, toJSON(out))
	}
	id := th["theme"].(float64)
	rev := th["revision"].(float64)
	recs, _ := audit.List(ctx, e.d, audit.Filter{Action: "themes.create", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorMCP || recs[0].ActorName != k.ActorName() {
		t.Fatalf("audit of the creation: %+v", recs)
	}

	// Files: rejection, then the background set, served at once.
	img := base64.StdEncoding.EncodeToString(themesJPEG(t, 640, 1136, 120))
	if _, msg := callTool(t, cs, "theme_file", map[string]any{"theme": id, "slot": "background", "image_base64": img, "game": "common/base.jpg"}); !strings.Contains(msg, "exactly one") {
		t.Errorf("two sources: %q", msg)
	}
	if _, msg := callTool(t, cs, "theme_file", map[string]any{"theme": id, "slot": "background",
		"image_base64": base64.StdEncoding.EncodeToString(themesPNG(t, 640, 1136, 3))}); !strings.Contains(msg, "JPEG") {
		t.Errorf("PNG for the background: %q", msg)
	}
	if _, msg := callTool(t, cs, "theme_file", map[string]any{"theme": id, "slot": "toit", "remove": true}); !strings.Contains(msg, "unknown slot") {
		t.Errorf("unknown slot: %q", msg)
	}
	out, msg = callTool(t, cs, "theme_file", map[string]any{"theme": id, "slot": "background", "image_base64": img})
	sw, _ := out["switch"].(map[string]any)
	if msg != "" || sw == nil || sw["theme"] != id || sw["reason"] != themes.ReasonCalendar {
		t.Fatalf("theme_file: %s %s", msg, toJSON(out))
	}
	out, _ = callTool(t, cs, "themes_state", nil)
	if state, _ := out["state"].(map[string]any); state["served"].(map[string]any)["theme"] != id {
		t.Fatalf("themes_state after the switch: %s", toJSON(out))
	}

	// Revision required, conflict.
	if _, msg := callTool(t, cs, "theme_save", map[string]any{"theme": id, "priority": 5}); !strings.Contains(msg, "revision") {
		t.Errorf("modification without revision: %q", msg)
	}
	if _, msg := callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": rev, "priority": 5}); !strings.Contains(msg, "conflict") {
		t.Errorf("stale revision: %q", msg)
	}
	out, msg = callTool(t, cs, "theme_view", map[string]any{"theme": id})
	th, _ = out["theme"].(map[string]any)
	if msg != "" || th["served"] != true || len(out["occurrences"].([]any)) != 1 {
		t.Fatalf("theme_view: %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": th["revision"], "priority": 5})
	if th2, _ := out["theme"].(map[string]any); msg != "" || th2["priority"].(float64) != 5 || th2["name"] != "Winter" || th2["rule"] != "window" {
		t.Fatalf("modification (absent fields kept): %s %s", msg, toJSON(out))
	}

	// Links (batch T4): set, kept when "links" is absent, removed by [].
	themes.RegisterCondition(themes.ConditionKind{Kind: "test_mcp", Label: i18n.Msg{ID: "MCP test"}, Active: func(string, time.Time) bool { return false },
		Options:  func() []themes.ConditionOption { return []themes.ConditionOption{{Ref: "a", Label: "Test A"}} },
		Describe: func(string) string { return "Test A" }, Href: func(ref string) string { return "/test/" + ref }})
	links := func(out map[string]any) []any {
		th, _ := out["theme"].(map[string]any)
		l, _ := th["links"].([]any)
		return l
	}
	revOf := func(out map[string]any) any { return out["theme"].(map[string]any)["revision"] }
	if _, msg := callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": revOf(out),
		"links": []map[string]string{{"kind": "unknown", "ref": "x"}}}); !strings.Contains(msg, "Link: unknown kind") {
		t.Errorf("link of an unknown kind: %q", msg)
	}
	out, msg = callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": revOf(out),
		"links": []map[string]string{{"kind": "test_mcp", "ref": "a"}}})
	if l := links(out); msg != "" || len(l) != 1 || l[0].(map[string]any)["page"] != "/test/a" || l[0].(map[string]any)["name"] != "Test A" {
		t.Fatalf("links set: %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": revOf(out), "priority": 6})
	if msg != "" || len(links(out)) != 1 {
		t.Fatalf("links kept: %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, cs, "theme_save", map[string]any{"theme": id, "revision": revOf(out), "links": []any{}})
	if msg != "" || len(links(out)) != 0 {
		t.Fatalf("links removed: %s %s", msg, toJSON(out))
	}

	// Preset: disabled, game files, missing ones reported.
	if _, msg := callTool(t, cs, "theme_preset", map[string]any{"preset": "paques"}); !strings.Contains(msg, "christmas2016") {
		t.Errorf("unknown preset: %q", msg)
	}
	out, msg = callTool(t, cs, "theme_preset", map[string]any{"preset": "christmas2016"})
	pt, _ := out["theme"].(map[string]any)
	if msg != "" || pt["enabled"] != false || pt["title_background"] != true || len(out["missing_files"].([]any)) != 3 {
		t.Fatalf("theme_preset: %s %s", msg, toJSON(out))
	}
	pid := pt["theme"].(float64)

	// Two-step manual switch.
	if _, msg := callTool(t, cs, "themes_force", map[string]any{"mode": "toujours"}); !strings.Contains(msg, "unknown mode") {
		t.Errorf("unknown mode: %q", msg)
	}
	force := map[string]any{"mode": "theme", "theme": pid, "until": now.Add(24 * time.Hour).Format("2006-01-02 15:04")}
	pv, msg := callTool(t, cs, "themes_force", force)
	if msg != "" || pv["status"] != "preview" || pv["confirmation"] == "" || !strings.Contains(toJSON(pv), "Christmas 2016") {
		t.Fatalf("themes_force (preview): %s %s", msg, toJSON(pv))
	}
	if out, _ := callTool(t, cs, "themes_state", nil); out["state"].(map[string]any)["served"].(map[string]any)["theme"] != id {
		t.Fatal("the preview switched")
	}
	force["confirmation"] = pv["confirmation"]
	out, msg = callTool(t, cs, "themes_force", force)
	if sw, _ := out["switch"].(map[string]any); msg != "" || sw == nil || sw["theme"] != pid || sw["reason"] != themes.ReasonManual {
		t.Fatalf("themes_force: %s %s", msg, toJSON(out))
	}
	if _, msg := callTool(t, cs, "themes_force", force); !strings.Contains(msg, "unknown or already used") {
		t.Errorf("token reused: %q", msg)
	}

	// Two-step reload.
	pv, msg = callTool(t, cs, "themes_reload", nil)
	if msg != "" || pv["status"] != "preview" {
		t.Fatalf("themes_reload (preview): %s %s", msg, toJSON(pv))
	}
	out, msg = callTool(t, cs, "themes_reload", map[string]any{"confirmation": pv["confirmation"]})
	if sw, _ := out["switch"].(map[string]any); msg != "" || sw == nil || sw["reason"] != themes.ReasonReload || sw["theme"] != pid {
		t.Fatalf("themes_reload: %s %s", msg, toJSON(out))
	}

	out, msg = callTool(t, cs, "themes_switches", map[string]any{"count": 10})
	if bs, _ := out["switches"].([]any); msg != "" || len(bs) != 3 || bs[0].(map[string]any)["reason"] != themes.ReasonReload {
		t.Fatalf("themes_switches: %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, cs, "themes_calendar", map[string]any{"from": now.AddDate(0, 0, -1).Format("2006-01-02")})
	if msg != "" || !strings.Contains(toJSON(out), `"name":"Winter"`) || !strings.Contains(toJSON(out), `"name":"Christmas 2016"`) {
		t.Fatalf("themes_calendar: %s %s", msg, toJSON(out))
	}
	if _, msg := callTool(t, cs, "themes_calendar", map[string]any{"from": "2026-01-01", "to": "2030-01-01"}); !strings.Contains(msg, "three years") {
		t.Errorf("calendar too long: %q", msg)
	}

	// Two-step deletion; theme modified between the two: rejected.
	del := map[string]any{"theme": pid}
	pv, msg = callTool(t, cs, "theme_delete", del)
	if msg != "" || pv["status"] != "preview" || !strings.Contains(toJSON(pv), "this theme is served") {
		t.Fatalf("theme_delete (preview): %s %s", msg, toJSON(pv))
	}
	out, _ = callTool(t, cs, "theme_view", map[string]any{"theme": pid})
	if _, msg := callTool(t, cs, "theme_save", map[string]any{"theme": pid, "revision": out["theme"].(map[string]any)["revision"],
		"description": "changed"}); msg != "" {
		t.Fatal(msg)
	}
	del["confirmation"] = pv["confirmation"]
	if _, msg := callTool(t, cs, "theme_delete", del); !strings.Contains(msg, "changed since the preview") {
		t.Fatalf("deletion of a modified theme: %q", msg)
	}
	delete(del, "confirmation")
	pv, _ = callTool(t, cs, "theme_delete", del)
	del["confirmation"] = pv["confirmation"]
	out, msg = callTool(t, cs, "theme_delete", del)
	if sw, _ := out["switch"].(map[string]any); msg != "" || out["deleted"] != pid || sw == nil || sw["theme"] != id {
		t.Fatalf("theme_delete: %s %s", msg, toJSON(out))
	}
	out, _ = callTool(t, cs, "themes_state", nil)
	if fo := out["state"].(map[string]any)["manual_switch"].(map[string]any); fo["mode"] != themes.ForceAuto {
		t.Errorf("manual switch to a deleted theme: %s", toJSON(fo))
	}
	recs, _ = audit.List(ctx, e.d, audit.Filter{Action: "themes.delete", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorMCP {
		t.Fatalf("audit of the deletion: %+v", recs)
	}
}

// TestThemesToolsAbsent checks that without a themes service, the tools say so.
func TestThemesToolsAbsent(t *testing.T) {
	e := themesEnv(t, true)
	_, secret := e.key(mcpkeys.ScopeThemesRead, mcpkeys.ScopeThemesWrite)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for _, name := range []string{"themes_state", "themes_list", "themes_reload"} {
		if _, msg := callTool(t, cs, name, nil); !strings.Contains(msg, "not started") {
			t.Errorf("%s without service: %q", name, msg)
		}
	}
}
