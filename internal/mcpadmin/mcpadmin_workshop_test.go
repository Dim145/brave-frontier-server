package mcpadmin

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/diag"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/overlay"
	"bfserver/internal/workshop"
)

func pngBytes(t *testing.T, w, h int, c uint8) []byte {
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

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// workshopEnv is the MCP server with a workshop: event_token_mst (tokens 1 and 8112) and the
// five files of token 8112 (the template of a new token: it publishes without the unit
// tables).
func workshopEnv(t *testing.T, disabled bool) (*env, string) {
	t.Helper()
	dir := t.TempDir()
	mst, game, root := filepath.Join(dir, "mst"), filepath.Join(dir, "game"), filepath.Join(dir, "balance")
	writeTestFile(t, filepath.Join(mst, "event_token_mst.json"),
		[]byte(`{"l234vdKs":[{"Slkc395l":"1","s35idar9":"ET 0001"},{"Slkc395l":"8112","s35idar9":"Rift Memorial"}]}`))
	for name, size := range map[string][2]int{"event_token_8112_item_icon.png": {98, 98}, "event_token_8112_small_icon.png": {31, 40},
		"event_token_8112_icon.png": {45, 62}, "event_exchange_8112_label1.png": {260, 156}, "event_exchange_8112_label2.png": {260, 156}} {
		writeTestFile(t, filepath.Join(game, "content", "mytown_top", name), pngBytes(t, size[0], size[1], 10))
	}
	e := newEnv(t, func(cfg *Config) {
		ovRoot := root
		if disabled {
			ovRoot = ""
		}
		ov := overlay.New(overlay.Config{Root: ovRoot, MstRoot: mst, ArchiveRoot: filepath.Join(dir, "archive"), DB: cfg.DB, Log: quiet})
		svc := workshop.New(workshop.Config{DB: cfg.DB, Overlay: ov, GameRoots: []string{game}, Log: quiet})
		cfg.Overlay = func() *overlay.Service { return ov }
		cfg.Workshop = func() *workshop.Service { return svc }
		cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Core: cfg.Core, Overlay: cfg.Overlay, Workshop: cfg.Workshop, Log: quiet})
	}, false)
	return e, root
}

// TestWorkshopTools (batch AT4b) checks the workshop tools. An workshop.read key does not see
// the write ones; kinds and fields (an item's recipe included); new form and dry-run
// validation without saving anything; draft created (unknown field, empty field
// rejected), modified (revision required, conflict), audited in the key's name; files
// uploaded in base64 (unreadable, not a PNG, too large rejected) or copied from the game;
// preview; two-step publication ("import" right, plan changed between the two steps
// rejected, single-use token), files and overlay written, audit workshop.publish in the
// key's name; workshop disabled.
func TestWorkshopTools(t *testing.T) {
	e, root := workshopEnv(t, false)

	// Read only: no write tool.
	_, readSecret := e.key(mcpkeys.ScopeWorkshopRead)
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
	for name, scope := range e.h.Names() {
		if strings.HasPrefix(name, "atelier_") && listed[name] != (scope == mcpkeys.ScopeWorkshopRead) {
			t.Errorf("workshop.read key: %s (%s) listed %v", name, scope, listed[name])
		}
	}
	if _, msg := callTool(t, rs, "workshop_save", map[string]any{"kind": "token", "fields": map[string]any{"name": "x"}}); msg == "" {
		t.Error("workshop_save without the workshop.write scope")
	}
	rs.Close()

	k, secret := e.key(mcpkeys.ScopeWorkshopRead, mcpkeys.ScopeWorkshopWrite)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	out, msg := callTool(t, cs, "workshop_kinds", nil)
	if msg != "" || !strings.Contains(toJSON(out), `"recipe_material1"`) || !strings.Contains(toJSON(out), `"section":"recipe"`) {
		t.Fatalf("workshop_kinds: %s %s", msg, toJSON(out))
	}
	out, msg = callTool(t, cs, "workshop_new_form", map[string]any{"kind": "token"})
	if champs, _ := out["fields"].(map[string]any); msg != "" || champs["id"] != "9000" || champs["template"] != "8112" {
		t.Fatalf("workshop_new_form: %s %v", msg, out)
	}
	out, msg = callTool(t, cs, "workshop_validate", map[string]any{"kind": "token", "fields": map[string]any{"name": "AI token"}})
	if msg != "" || !strings.Contains(toJSON(out), `"status":"incomplete"`) {
		t.Fatalf("workshop_validate (new): %s %s", msg, toJSON(out))
	}
	if out, _ = callTool(t, cs, "workshop_list", nil); len(out["contents"].([]any)) != 0 {
		t.Fatalf("the dry-run validation saved: %v", out)
	}

	// Draft: rejection, then creation.
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"kind": "token", "fields": map[string]any{"name": "x", "intrus": "1"}}, "unknown field(s) for the kind token: intrus"},
		{map[string]any{"kind": "token", "fields": map[string]any{"name": ""}}, "name: Name: required"},
		{map[string]any{"kind": "dragon"}, "unknown kind"},
		{map[string]any{"kind": "token", "icon_png_base64": "AAAA"}, "no icon sent with the form"},
	} {
		if _, msg := callTool(t, cs, "workshop_save", c.args); !strings.Contains(msg, c.want) {
			t.Errorf("%v: %q, expected %q", c.args, msg, c.want)
		}
	}
	out, msg = callTool(t, cs, "workshop_save", map[string]any{"kind": "token", "fields": map[string]any{"name": "AI token"}})
	if msg != "" || out["status"] != "done" {
		t.Fatalf("workshop_save: %s %v", msg, out)
	}
	content := out["content"].(map[string]any)
	id := content["content"].(float64)
	if content["id"] != "9000" || content["verdict"] != "incomplete" || content["state"] != "pending" {
		t.Fatalf("content: %v", content)
	}
	recs, _ := audit.List(ctx, e.d, audit.Filter{Action: "workshop.draft.create", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorMCP || recs[0].ActorName != k.ActorName() {
		t.Fatalf("audit of the creation: %+v", recs)
	}

	// Files.
	icon := base64.StdEncoding.EncodeToString(pngBytes(t, 98, 98, 77))
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"content": id, "slot": "item_icon", "png_base64": "@@"}, "is not readable base64"},
		{map[string]any{"content": id, "slot": "item_icon", "png_base64": base64.StdEncoding.EncodeToString([]byte("texte"))}, "This is not a PNG image"},
		{map[string]any{"content": id, "slot": "item_icon", "png_base64": icon, "copy": "mytown_top/event_token_8112_icon.png"}, "exactly one of"},
		{map[string]any{"content": id, "slot": "item_icon", "png_base64": strings.Repeat("A", 3<<20)}, "exceeds 2 MiB"},
		{map[string]any{"content": id, "slot": "unknown", "png_base64": icon}, "has no slot"},
		{map[string]any{"content": 9999, "slot": "item_icon", "png_base64": icon}, "unknown workshop content"},
	} {
		if _, msg := callTool(t, cs, "workshop_upload", c.args); !strings.Contains(msg, c.want) {
			t.Errorf("workshop_upload %v: %q, expected %q", c.args["slot"], msg, c.want)
		}
	}
	if _, msg = callTool(t, cs, "workshop_upload", map[string]any{"content": id, "slot": "item_icon", "png_base64": icon}); msg != "" {
		t.Fatalf("upload: %s", msg)
	}
	for slot, src := range map[string]string{"icon": "event_token_8112_icon.png", "small_icon": "event_token_8112_small_icon.png",
		"label1": "event_exchange_8112_label1.png", "label2": "event_exchange_8112_label2.png"} {
		if _, msg = callTool(t, cs, "workshop_upload", map[string]any{"content": id, "slot": slot, "copy": "mytown_top/" + src}); msg != "" {
			t.Fatalf("copy of %s: %s", src, msg)
		}
	}
	out, msg = callTool(t, cs, "workshop_view", map[string]any{"content": id})
	if msg != "" || !strings.Contains(toJSON(out), `"status":"ready"`) || strings.Count(toJSON(out), `"state":"to-write"`) != 5 {
		t.Fatalf("workshop_view: %s %s", msg, toJSON(out))
	}
	rev := out["content"].(map[string]any)["revision"].(float64)

	// Modification: revision required, conflict, then saved.
	if _, msg = callTool(t, cs, "workshop_save", map[string]any{"content": id, "fields": map[string]any{"name": "AI token 2"}}); !strings.Contains(msg, "revision") {
		t.Errorf("without revision: %q", msg)
	}
	if _, msg = callTool(t, cs, "workshop_save", map[string]any{"content": id, "revision": rev + 5, "fields": map[string]any{"name": "AI token 2"}}); !strings.Contains(msg, "modified since") {
		t.Errorf("wrong revision: %q", msg)
	}
	if out, msg = callTool(t, cs, "workshop_save", map[string]any{"content": id, "revision": rev, "fields": map[string]any{"name": "AI token 2"}}); msg != "" ||
		out["fields"].(map[string]any)["name"] != "AI token 2" || out["fields"].(map[string]any)["template"] != "8112" {
		t.Fatalf("edit: %s %v", msg, out)
	}
	rev = out["content"].(map[string]any)["revision"].(float64)
	if out, msg = callTool(t, cs, "workshop_validate", map[string]any{"content": id, "fields": map[string]any{"name": ""}}); msg != "" ||
		!strings.Contains(toJSON(out), `"status":"rejected"`) {
		t.Fatalf("validation of a proposed form: %s %s", msg, toJSON(out))
	}

	// Preview, then two-step publication.
	out, msg = callTool(t, cs, "workshop_preview", nil)
	if msg != "" || len(out["preview"].(map[string]any)["files_to_write"].([]any)) != 5 || out["preview"].(map[string]any)["blocked"] != false {
		t.Fatalf("workshop_preview: %s %s", msg, toJSON(out))
	}
	pv, msg := callTool(t, cs, "workshop_publish", nil)
	if msg != "" || pv["status"] != "preview" || pv["confirmation"] == "" {
		t.Fatalf("workshop_publish (preview): %s %v", msg, pv)
	}
	if _, err := os.Stat(filepath.Join(root, "server", "mst", "event_token_mst.json")); err == nil {
		t.Fatal("the preview wrote the overlay")
	}
	// The draft changes between the two steps: rejected.
	if _, msg = callTool(t, cs, "workshop_save", map[string]any{"content": id, "revision": rev, "fields": map[string]any{"name": "AI token 3"}}); msg != "" {
		t.Fatal(msg)
	}
	if _, msg = callTool(t, cs, "workshop_publish", map[string]any{"confirmation": pv["confirmation"]}); !strings.Contains(msg, "has changed since the preview") {
		t.Fatalf("plan changed: %q", msg)
	}
	pv, _ = callTool(t, cs, "workshop_publish", nil)
	out, msg = callTool(t, cs, "workshop_publish", map[string]any{"confirmation": pv["confirmation"]})
	if msg != "" || out["status"] != "done" || len(out["files"].([]any)) != 5 {
		t.Fatalf("publication: %s %v", msg, out)
	}
	if _, msg = callTool(t, cs, "workshop_publish", map[string]any{"confirmation": pv["confirmation"]}); !strings.Contains(msg, "unknown or already used") {
		t.Errorf("token reused: %q", msg)
	}
	if text, err := os.ReadFile(filepath.Join(root, "server", "mst", "event_token_mst.json")); err != nil || !strings.Contains(string(text), "AI token 3") {
		t.Fatalf("overlay: %v %s", err, text)
	}
	if _, err := os.Stat(filepath.Join(workshop.ContentRoot(root), "content", "mytown_top", "event_token_9000_item_icon.png")); err != nil {
		t.Fatalf("published file: %v", err)
	}
	recs, _ = audit.List(ctx, e.d, audit.Filter{Action: "workshop.publish", Limit: 5})
	if len(recs) != 1 || recs[0].ActorKind != audit.ActorMCP || recs[0].Result != audit.ResultOK {
		t.Fatalf("audit of the publication: %+v", recs)
	}
	if _, msg = callTool(t, cs, "workshop_publish", nil); !strings.Contains(msg, "no content is awaiting") {
		t.Errorf("nothing to publish: %q", msg)
	}
	if out, _ = callTool(t, cs, "workshop_list", map[string]any{"state": "published"}); len(out["contents"].([]any)) != 1 {
		t.Fatalf("workshop_list published: %v", out)
	}

	// Publication follows the creator's "import" right (viewer: the scope drops too).
	exec(t, e.d, "UPDATE admin_accounts SET role = $1 WHERE id = $2;", string(adminauth.RoleViewer), e.ops.ID)
	vs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, msg := callTool(t, vs, "workshop_publish", nil); msg == "" {
		t.Error("publication by a key whose creator is a viewer")
	}
	vs.Close()
}

// TestWorkshopToolsDisabled checks that without an overlay, the tools say so.
func TestWorkshopToolsDisabled(t *testing.T) {
	e, _ := workshopEnv(t, true)
	_, secret := e.key(mcpkeys.ScopeWorkshopRead)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if _, msg := callTool(t, cs, "workshop_list", nil); !strings.Contains(msg, "the workshop is disabled") {
		t.Fatalf("workshop disabled: %q", msg)
	}
}
