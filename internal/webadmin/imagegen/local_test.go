package imagegen

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	ig "bfserver/internal/imagegen"
)

// The local image servers in the module (batch IG5): their settings, the ComfyUI workflows,
// the providers check and a job on a local model, against httptest servers only.

const testWorkflow = `{
  "3": {"class_type": "KSampler", "inputs": {"seed": "{{seed}}", "steps": 20, "model": ["4", 0], "latent_image": ["5", 0]}},
  "4": {"class_type": "CheckpointLoaderSimple", "inputs": {"ckpt_name": "sd_xl_base_1.0.safetensors"}},
  "5": {"class_type": "EmptyLatentImage", "inputs": {"width": "{{width}}", "height": "{{height}}", "batch_size": 1}},
  "6": {"class_type": "CLIPTextEncode", "inputs": {"text": "{{prompt}}", "clip": ["4", 1]}},
  "10": {"class_type": "LoadImage", "inputs": {"image": "{{image1}}"}},
  "11": {"class_type": "LoadImage", "inputs": {"image": "{{image2}}"}},
  "9": {"class_type": "SaveImage", "inputs": {"filename_prefix": "bf", "images": ["8", 0]}}
}`

// comfyServer is a small ComfyUI: uploads, runs finished at once, one image per run, its
// version and the node types it knows (all but SaveImage).
type comfyServer struct {
	mu    sync.Mutex
	runs  int
	auths []string
}

func newComfyServer(t *testing.T) (*comfyServer, *httptest.Server) {
	c := &comfyServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /upload/image", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(8 << 20)
		_, _ = io.WriteString(w, `{"name": "bf-ref.png", "subfolder": "", "type": "input"}`)
	})
	mux.HandleFunc("POST /prompt", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PromptID string `json:"prompt_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.mu.Lock()
		c.runs++
		c.mu.Unlock()
		_, _ = io.WriteString(w, `{"prompt_id": "`+body.PromptID+`", "number": 1, "node_errors": {}}`)
	})
	mux.HandleFunc("GET /history/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"`+r.PathValue("id")+`": {"outputs": {"9": {"images": [{"filename": "bf_1.png", "subfolder": "", "type": "output"}]}},
			"status": {"status_str": "success", "completed": true, "messages": []}}}`)
	})
	mux.HandleFunc("GET /view", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngOf(48, 40))
	})
	mux.HandleFunc("GET /system_stats", func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.auths = append(c.auths, r.Header.Get("Authorization"))
		c.mu.Unlock()
		_, _ = io.WriteString(w, `{"system": {"comfyui_version": "0.3.75"}, "devices": []}`)
	})
	mux.HandleFunc("GET /object_info/{class}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("class") == "SaveImage" {
			_, _ = io.WriteString(w, "{}")
			return
		}
		_, _ = io.WriteString(w, `{"`+r.PathValue("class")+`": {}}`)
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data": [{"id": "Qwen/Qwen-Image-Edit-2511"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return c, srv
}

// uploadFile sends a multipart form with one file in field.
func (b *browser) uploadFile(from, path string, values url.Values, field, name string, data []byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, vs := range values {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	if field != "" {
		w, _ := mw.CreateFormFile(field, name)
		_, _ = w.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.do(req)
}

// localSettings stores a ComfyUI server (with a token), an OpenAI-compatible one, the workflow
// sdxl and a model on each server, with a cap of 0.
func (e *env) localSettings(base string) {
	e.t.Helper()
	if _, _, err := e.svc.SaveWorkflow(ctx, 1, ig.WorkflowInput{ID: "sdxl", Label: "SDXL", Op: ig.OpGenerate, JSON: []byte(testWorkflow)}, true); err != nil {
		e.t.Fatal(err)
	}
	st := e.settings()
	in := ig.UpdateFrom(st)
	in.MonthlyCap = "0"
	in.Servers = []ig.ServerInput{
		{ID: "lan", Label: "Studio ComfyUI", Kind: ig.KindComfyUI, URL: base, Token: "lan-token-1", Enabled: true, New: true},
		{ID: "vllm", Label: "Omni box", Kind: ig.KindOpenAI, URL: base + "/v1", Enabled: true, New: true}}
	in.Models = append(in.Models,
		ig.ModelInput{ID: "sdxl", Label: "SDXL local", Family: "comfyui", Endpoint: "sdxl", Server: "lan", Enabled: true},
		ig.ModelInput{ID: "qwen-edit", Label: "Qwen edit", Family: "openai-edit", Endpoint: "Qwen/Qwen-Image-Edit-2511", Server: "vllm", Enabled: true})
	if _, err := e.svc.Store().Save(ctx, 1, st.Revision, in); err != nil {
		e.t.Fatal(err)
	}
}

// TestLocalServersSettings: a server added in the form, its write-only token, a model on it.
func TestLocalServersSettings(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	page := b.get("/imagegen/settings")
	form := formOf(page.body)
	if page.code != http.StatusOK || form.Get("servers_count") != "1" || form.Get("server_new_0") != "1" || form.Get("server_kind_0") != "comfyui" ||
		!strings.Contains(page.body, "Check the providers") {
		t.Fatalf("form: %d %v", page.code, form)
	}
	form.Set("server_id_0", "lan")
	form.Set("server_label_0", "Studio ComfyUI")
	form.Set("server_url_0", "http://comfyui.lan:8188/")
	form.Set("server_token_0", "lan-token-1")
	form.Set("server_timeout_0", "5")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	sv, ok := e.settings().Server("lan")
	if !ok || sv.Token != "lan-token-1" || sv.URL != "http://comfyui.lan:8188" || sv.TimeoutMinutes != 5 || !sv.Enabled {
		t.Fatalf("server: %+v", sv)
	}
	if all := e.allAudit(); strings.Contains(all, "lan-token-1") || !strings.Contains(all, `"bearer_set":true`) {
		t.Errorf("audit: %s", all)
	}
	page = b.get("/imagegen/settings")
	checkPage(t, "settings", page.body)
	if strings.Contains(page.body, "lan-token-1") || !strings.Contains(page.body, "Set: leave empty to keep it.") ||
		!strings.Contains(page.body, `name="server_clear_token_0"`) || !strings.Contains(page.body, `<option value="lan">Studio ComfyUI (ComfyUI)</option>`) {
		t.Errorf("settings page after the save")
	}
	// A ComfyUI model needs a stored workflow: add one from a file.
	r := b.uploadFile("/imagegen/workflows", "/imagegen/workflows", url.Values{"wf_id": {"sdxl"}, "wf_label": {"SDXL"}, "wf_op": {"generate"}},
		"wf_file", "sdxl.json", []byte(testWorkflow))
	if r.code != http.StatusSeeOther || r.loc != "/imagegen/workflows?done=added" {
		t.Fatalf("add workflow: %d %q\n%s", r.code, r.loc, r.body)
	}
	if a := e.audits("imagegen.workflow.create"); len(a) != 1 || !strings.Contains(a[0], `"sha256":"`) || !strings.Contains(a[0], `"references":2`) ||
		strings.Contains(a[0], "CheckpointLoaderSimple") {
		t.Errorf("create audit: %v", a)
	}
	form = formOf(b.get("/imagegen/settings").body)
	n := form.Get("models_count")
	last := "4"
	if n != "5" {
		t.Fatalf("models_count %s", n)
	}
	form.Set("model_id_"+last, "sdxl")
	form.Set("model_label_"+last, "SDXL local")
	form.Set("model_family_"+last, "comfyui")
	form.Set("model_server_"+last, "lan")
	form.Set("model_endpoint_"+last, "sdxl")
	form.Set("model_price_"+last, "")
	form.Set("model_enabled_"+last, "1")
	// A family of the other kind is refused on this server, with its field marked.
	form.Set("model_family_"+last, "openai-generate")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, `id="model_server_4" name="model_server_4" aria-invalid="true"`) {
		t.Errorf("model on a server of another kind: %d", r.code)
	}
	form.Set("model_family_"+last, "comfyui")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusSeeOther {
		t.Fatalf("save the model: %d\n%s", r.code, r.body)
	}
	if m, ok := e.settings().Model("sdxl"); !ok || m.Server != "lan" || m.Provider != ig.KindComfyUI || m.PriceMicros != 0 {
		t.Errorf("model: %+v", m)
	}
	if sv, _ := e.settings().Server("lan"); sv.Token != "lan-token-1" {
		t.Error("the token was lost by a save without it")
	}
	index := b.get("/imagegen")
	if !strings.Contains(index.body, "Studio ComfyUI") || !strings.Contains(index.body, ">free<") {
		t.Errorf("index: %d", index.code)
	}
	checkPage(t, "index", index.body)
	// The token is removed with its box.
	form = formOf(b.get("/imagegen/settings").body)
	form.Set("server_clear_token_0", "1")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusSeeOther {
		t.Fatalf("clear the token: %d", r.code)
	}
	if sv, _ := e.settings().Server("lan"); sv.Token != "" {
		t.Error("token kept")
	}
}

// TestWorkflowsPage: add (file or text), the editor format refused, replace, download, a
// deletion refused while a model uses it, the audit without the JSON.
func TestWorkflowsPage(t *testing.T) {
	e := newEnv(t, false)
	_, srv := newComfyServer(t)
	b := e.owner()
	r := b.get("/imagegen/workflows")
	if r.code != http.StatusOK || !strings.Contains(r.body, "No workflow yet") {
		t.Fatalf("empty list: %d", r.code)
	}
	checkPage(t, "workflows", r.body)
	r = b.uploadFile("/imagegen/workflows", "/imagegen/workflows", url.Values{"wf_id": {"draft"}, "wf_label": {"Draft"}, "wf_op": {"generate"},
		"wf_json": {`{"last_node_id": 3, "nodes": [], "links": []}`}}, "", "", nil)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "This is the editor format: export the workflow with File › Export (API).") ||
		!strings.Contains(r.body, `id="wf_json" name="wf_json" rows="8" spellcheck="false" aria-invalid="true"`) {
		t.Errorf("editor format: %d", r.code)
	}
	e.localSettings(srv.URL) // stores sdxl and two models on it
	r = b.get("/imagegen/workflows")
	if !strings.Contains(r.body, `href="/imagegen/workflows/sdxl"`) || !strings.Contains(r.body, "{{prompt}} {{seed}} {{width}} {{height}} {{image1}} {{image2}}") ||
		!strings.Contains(r.body, "1 to 2") {
		t.Errorf("list: %s", r.body)
	}
	if strings.Contains(r.body, "one image per job") {
		t.Error("a workflow with {{seed}} said to give one image per job")
	}
	// Without {{seed}}: one image per job, said in the list and on its page.
	if _, _, err := e.svc.SaveWorkflow(t.Context(), 1, ig.WorkflowInput{ID: "fixed", Label: "Fixed", Op: ig.OpGenerate,
		JSON: []byte(strings.Replace(testWorkflow, `"{{seed}}"`, "42", 1))}, true); err != nil {
		t.Fatal(err)
	}
	if r := b.get("/imagegen/workflows"); !strings.Contains(r.body, "no {{seed}}: one image per job") {
		t.Error("list: the workflow without a seed is not marked")
	}
	if r := b.get("/imagegen/workflows/fixed"); !strings.Contains(r.body, "no {{seed}}: one image per job") {
		t.Error("page: the workflow without a seed is not marked")
	}
	r = b.get("/imagegen/workflows/sdxl")
	if r.code != http.StatusOK || !strings.Contains(r.body, "CheckpointLoaderSimple") || strings.Contains(r.body, "Delete the workflow sdxl?") {
		t.Errorf("workflow page: %d", r.code)
	}
	checkPage(t, "workflow", r.body)
	if r := b.get("/imagegen/workflows/sdxl/json"); r.body != testWorkflow || !strings.Contains(r.header.Get("Content-Disposition"), `filename="sdxl.json"`) {
		t.Errorf("download: %q %q", r.header.Get("Content-Disposition"), r.body)
	}
	if r := b.post("/imagegen/workflows/sdxl", "/imagegen/workflows/sdxl/delete", url.Values{}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "Models use this workflow (sdxl)") {
		t.Errorf("delete while used: %d", r.code)
	}
	// Replace: one image input less; the label alone keeps the JSON.
	one := strings.Replace(testWorkflow, `"11": {"class_type": "LoadImage", "inputs": {"image": "{{image2}}"}},`, "", 1)
	r = b.uploadFile("/imagegen/workflows/sdxl", "/imagegen/workflows/sdxl", url.Values{"wf_label": {"SDXL one"}, "wf_op": {"generate"}}, "wf_file", "one.json", []byte(one))
	if r.code != http.StatusSeeOther {
		t.Fatalf("replace: %d\n%s", r.code, r.body)
	}
	r = b.uploadFile("/imagegen/workflows/sdxl", "/imagegen/workflows/sdxl", url.Values{"wf_label": {"SDXL single"}, "wf_op": {"generate"}}, "", "", nil)
	if r.code != http.StatusSeeOther {
		t.Fatalf("relabel: %d\n%s", r.code, r.body)
	}
	if w, err := e.svc.Store().Workflow(ctx, "sdxl"); err != nil || w.Label != "SDXL single" || w.JSON != one || w.Info.Images != 1 {
		t.Errorf("stored: %+v %v", w, err)
	}
	// Changing what it does is refused while a model uses it.
	r = b.uploadFile("/imagegen/workflows/sdxl", "/imagegen/workflows/sdxl", url.Values{"wf_label": {"x"}, "wf_op": {"cutout"}}, "", "", nil)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "what it does cannot change") {
		t.Errorf("operation changed: %d", r.code)
	}
	// Once its models are gone, it is deleted.
	st := e.settings()
	in := ig.UpdateFrom(st)
	in.Models = in.Models[:len(in.Models)-2]
	if _, err := e.svc.Store().Save(ctx, 1, st.Revision, in); err != nil {
		t.Fatal(err)
	}
	if r := b.post("/imagegen/workflows/sdxl", "/imagegen/workflows/sdxl/delete", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/imagegen/workflows?done=deleted" {
		t.Errorf("delete: %d %q", r.code, r.loc)
	}
	if r := b.get("/imagegen/workflows/sdxl"); r.code != http.StatusNotFound {
		t.Errorf("deleted workflow: %d", r.code)
	}
	for action, n := range map[string]int{"imagegen.workflow.update": 2, "imagegen.workflow.delete": 1} {
		list := e.audits(action)
		if len(list) != n {
			t.Errorf("%s: %v", action, list)
		}
		for _, a := range list {
			if !strings.Contains(a, `"sha256":"`) || strings.Contains(a, "CheckpointLoaderSimple") {
				t.Errorf("%s: %s", action, a)
			}
		}
	}
	// An editor (workshop generation, no image generation settings) sees none of it.
	if r := e.as("editor", adminauth.RoleEditor).get("/imagegen/workflows"); r.code != http.StatusForbidden {
		t.Errorf("editor: %d", r.code)
	}
}

// TestCheckProviders: the fal line and one line per enabled local server.
func TestCheckProviders(t *testing.T) {
	e := newEnv(t, false)
	comfy, srv := newComfyServer(t)
	e.localSettings(srv.URL)
	b := e.owner()
	r := b.post("/imagegen/settings", "/imagegen/check", url.Values{})
	if r.code != http.StatusOK {
		t.Fatalf("check: %d", r.code)
	}
	for _, want := range []string{"fal.ai: No API key", "Studio ComfyUI answers: ComfyUI 0.3.75.",
		"Node types it does not know (custom nodes to install, or a typo): sdxl: SaveImage.", "Omni box answers and serves: Qwen/Qwen-Image-Edit-2511."} {
		if !strings.Contains(r.body, want) {
			t.Errorf("check: no %q", want)
		}
	}
	checkPage(t, "check", r.body)
	if strings.Contains(r.body, "lan-token-1") || len(comfy.auths) == 0 || comfy.auths[0] != "Bearer lan-token-1" {
		t.Errorf("token: %v", comfy.auths)
	}
}

// TestLocalGenerate: the form of a local model (free, references from the workflow) and its
// job, under a cap of 0 and without a fal key.
func TestLocalGenerate(t *testing.T) {
	e := newEnv(t, true)
	comfy, srv := newComfyServer(t)
	e.localSettings(srv.URL)
	b := e.owner()
	r := b.get("/imagegen/generate?model=sdxl")
	if r.code != http.StatusOK {
		t.Fatalf("form: %d", r.code)
	}
	for _, want := range []string{"Free: this model runs on your own server (Studio ComfyUI)", "From 1 to 2. They are reduced",
		"The workflow has 2 image inputs", `<option value="1280x1024" selected>`, "server Studio ComfyUI"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("form: no %q", want)
		}
	}
	if strings.Contains(r.body, "No API key") {
		t.Error("the key warning shows for a local model")
	}
	checkPage(t, "generate", r.body)
	r = b.upload("/imagegen/generate?model=sdxl", "/imagegen/generate", url.Values{"model": {"sdxl"}, "prompt": {"a knight in a garden"},
		"images": {"1"}, "size": {"1280x1024"}}, file{"ref.png", pngOf(64, 64)})
	if r.code != http.StatusSeeOther || r.loc != "/imagegen/jobs/1" {
		t.Fatalf("generate: %d %q\n%s", r.code, r.loc, r.body)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		j, err := e.svc.Store().Job(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if j.Finished() {
			if j.State != ig.StateDone || len(j.Results) != 1 || j.Server != "lan" {
				t.Errorf("job: %+v", j)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job not finished")
		}
	}
	if comfy.runs != 1 || e.prov.calls != 0 {
		t.Errorf("%d runs, %d fal calls", comfy.runs, e.prov.calls)
	}
	// A free job's estimate says so, without "not counted".
	if r := b.get("/imagegen/jobs/1"); !strings.Contains(r.body, "<dt>Estimated cost</dt><dd>free</dd>") {
		t.Errorf("job page: %d", r.code)
	}
	// The OpenAI-compatible edit model: two references at most, the sizes of its family.
	r = b.get("/imagegen/generate?model=qwen-edit")
	if !strings.Contains(r.body, "From 1 to 4.") || !strings.Contains(r.body, `<option value="1536x1536">`) {
		t.Errorf("edit form: %d", r.code)
	}
	// A disabled server: the form says why its jobs are refused.
	st := e.settings()
	in := ig.UpdateFrom(st)
	in.Servers[0].Enabled = false
	if _, err := e.svc.Store().Save(ctx, 1, st.Revision, in); err != nil {
		t.Fatal(err)
	}
	if r := b.get("/imagegen/generate?model=sdxl"); !strings.Contains(r.body, "The local server Studio ComfyUI is disabled: jobs are refused until an owner enables it.") {
		t.Error("no warning for the disabled server")
	}
}
