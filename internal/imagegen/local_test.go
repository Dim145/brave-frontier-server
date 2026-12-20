package imagegen

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/i18n"
)

// The local image servers (batch IG5): ComfyUI and the OpenAI-compatible images API, each
// played by an httptest server; no real server is called.

// testWorkflow is a generation workflow in ComfyUI's API format: a text, a seed, a size and two
// image inputs.
const testWorkflow = `{
  "3": {"class_type": "KSampler", "inputs": {"seed": "{{seed}}", "steps": 20, "cfg": 7.5, "denoise": 0.6,
        "model": ["4", 0], "positive": ["6", 0], "latent_image": ["5", 0]}},
  "4": {"class_type": "CheckpointLoaderSimple", "inputs": {"ckpt_name": "sd_xl_base_1.0.safetensors"}},
  "5": {"class_type": "EmptyLatentImage", "inputs": {"width": "{{width}}", "height": "{{height}}", "batch_size": 1}},
  "6": {"class_type": "CLIPTextEncode", "inputs": {"text": "masterpiece, {{prompt}}", "clip": ["4", 1]}},
  "10": {"class_type": "LoadImage", "inputs": {"image": "{{image1}}"}},
  "11": {"class_type": "LoadImage", "inputs": {"image": "{{image2}}"}},
  "9": {"class_type": "SaveImage", "inputs": {"filename_prefix": "bf", "images": ["8", 0]}}
}`

// testCutoutWorkflow removes a background: one image, a seed.
const testCutoutWorkflow = `{
  "1": {"class_type": "LoadImage", "inputs": {"image": "{{image1}}"}},
  "2": {"class_type": "RemBG", "inputs": {"image": ["1", 0], "seed": "{{seed}}"}},
  "3": {"class_type": "SaveImage", "inputs": {"images": ["2", 0]}}
}`

// fakeComfy is a ComfyUI server: it records what it receives and answers as ComfyUI does.
type fakeComfy struct {
	t     *testing.T
	mu    sync.Mutex
	token string // the Bearer token it wants ("": none)
	// pending: the history of a run is empty for this many reads, then finished.
	pending int
	// promptStatus, promptBody: the answer to /prompt when it refuses the graph.
	promptStatus int
	promptBody   string
	// history returns the history entry of a finished run ("": a success with one image).
	history func(id string) string
	nodes   map[string]bool // the node types it knows
	// historyFails: the first reads of a run's state answer 502 (a proxy); otherRunning: GET
	// /queue shows another run in progress, not ours.
	historyFails int
	otherRunning bool

	auths       []string
	uploads     []string
	prompts     []map[string]any
	clients     []string
	polls       map[string]int
	views       int
	interrupted []string
	deleted     []string
	// cancels is the order of the calls of a cancel: "delete", "queue", "interrupt".
	cancels []string
	reads   int
}

func newFakeComfy(t *testing.T) (*fakeComfy, *httptest.Server) {
	f := &fakeComfy{t: t, polls: map[string]int{}, nodes: map[string]bool{}}
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.auths = append(f.auths, r.Header.Get("Authorization"))
			token := f.token
			f.mu.Unlock()
			if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
				http.Error(w, `{"error": "bad token"}`, http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("POST /upload/image", auth(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fh := r.MultipartForm.File["image"]
		if len(fh) != 1 || r.FormValue("overwrite") != "true" || r.FormValue("type") != "input" {
			http.Error(w, "bad upload", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.uploads = append(f.uploads, fh[0].Filename)
		f.mu.Unlock()
		writeJSON(w, map[string]any{"name": fh[0].Filename, "subfolder": "bf", "type": "input"})
	}))
	mux.HandleFunc("POST /prompt", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Prompt   map[string]any `json:"prompt"`
			ClientID string         `json:"client_id"`
			PromptID string         `json:"prompt_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		status, refusal := f.promptStatus, f.promptBody
		if status == 0 {
			f.prompts = append(f.prompts, body.Prompt)
			f.clients = append(f.clients, body.ClientID)
		}
		n := len(f.prompts)
		f.mu.Unlock()
		if status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, refusal)
			return
		}
		writeJSON(w, map[string]any{"prompt_id": body.PromptID, "number": n, "node_errors": map[string]any{}})
	}))
	mux.HandleFunc("GET /history/{id}", auth(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f.mu.Lock()
		f.reads++
		failing := f.reads <= f.historyFails
		if !failing {
			f.polls[id]++
		}
		waiting := f.polls[id] <= f.pending
		history := f.history
		f.mu.Unlock()
		if failing {
			http.Error(w, "<html>502 Bad Gateway</html>", http.StatusBadGateway)
			return
		}
		if waiting {
			_, _ = io.WriteString(w, "{}")
			return
		}
		entry := `{"outputs": {"9": {"images": [{"filename": "bf_00001_.png", "subfolder": "", "type": "output"}]},
			"8": {"images": [{"filename": "preview.png", "subfolder": "", "type": "temp"}]}},
			"status": {"status_str": "success", "completed": true, "messages": []}}`
		if history != nil {
			entry = history(id)
		}
		_, _ = io.WriteString(w, `{"`+id+`": `+entry+`}`)
	}))
	mux.HandleFunc("GET /view", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") != "output" || r.URL.Query().Get("filename") == "" {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		f.views++
		n := f.views
		f.mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(testPNG(t, 16+n, 16, false)) // a different image at each view
	}))
	mux.HandleFunc("POST /interrupt", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PromptID string `json:"prompt_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.interrupted = append(f.interrupted, body.PromptID)
		f.cancels = append(f.cancels, "interrupt")
		f.mu.Unlock()
	}))
	mux.HandleFunc("POST /queue", auth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Delete []string `json:"delete"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.deleted = append(f.deleted, body.Delete...)
		f.cancels = append(f.cancels, "delete")
		f.mu.Unlock()
	}))
	mux.HandleFunc("GET /queue", auth(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.cancels = append(f.cancels, "queue")
		running := "another-run"
		for id := range f.polls { // the run being polled
			if !f.otherRunning {
				running = id
			}
		}
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"queue_running": [[7, "`+running+`", {}, {"client_id": "x"}, ["9"]]], "queue_pending": []}`)
	}))
	mux.HandleFunc("GET /system_stats", auth(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"system": {"os": "posix", "comfyui_version": "0.3.75", "python_version": "3.12"},
			"devices": [{"name": "cuda:0", "type": "cuda", "vram_total": 1, "vram_free": 1}]}`)
	}))
	mux.HandleFunc("GET /object_info/{class}", auth(func(w http.ResponseWriter, r *http.Request) {
		class := r.PathValue("class")
		f.mu.Lock()
		known := f.nodes[class]
		f.mu.Unlock()
		if !known {
			_, _ = io.WriteString(w, "{}")
			return
		}
		writeJSON(w, map[string]any{class: map[string]any{"input": map[string]any{}, "output": []string{"IMAGE"}}})
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// testFlow returns the stored form of a workflow.
func testFlow(t *testing.T, id, op, data string) *Workflow {
	t.Helper()
	info, err := ParseWorkflow(op, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return &Workflow{ID: id, Label: id, Op: op, JSON: data, Info: info}
}

// TestParseWorkflow: the placeholders a workflow uses, and the workflows refused with their
// reason.
func TestParseWorkflow(t *testing.T) {
	info, err := ParseWorkflow(OpGenerate, []byte(testWorkflow))
	if err != nil {
		t.Fatal(err)
	}
	if info.Images != 2 || !info.Prompt || !info.Seed || !info.Size || info.NodeCount != 7 {
		t.Errorf("info: %+v", info)
	}
	if want := []string{"CLIPTextEncode", "CheckpointLoaderSimple", "EmptyLatentImage", "KSampler", "LoadImage", "SaveImage"}; !slices.Equal(info.Nodes, want) {
		t.Errorf("nodes: %v", info.Nodes)
	}
	if got := strings.Join(info.Placeholders(), " "); got != "{{prompt}} {{seed}} {{width}} {{height}} {{image1}} {{image2}}" {
		t.Errorf("placeholders: %s", got)
	}
	if info, err := ParseWorkflow(OpCutout, []byte(testCutoutWorkflow)); err != nil || info.Images != 1 || info.Size {
		t.Errorf("cutout: %+v %v", info, err)
	}
	// A text-only workflow without a size: no reference, its own size.
	textOnly := `{"1": {"class_type": "CLIPTextEncode", "inputs": {"text": "{{prompt}}"}}, "2": {"class_type": "SaveImage", "inputs": {}}}`
	if info, err := ParseWorkflow(OpGenerate, []byte(textOnly)); err != nil || info.Images != 0 || info.Size {
		t.Errorf("text only: %+v %v", info, err)
	}
	node := func(inputs string) string {
		return `{"1": {"class_type": "CLIPTextEncode", "inputs": {"text": "{{prompt}}"}}, "2": {"class_type": "X", "inputs": ` + inputs + `}}`
	}
	cases := []struct {
		name, op, data, want string
	}{
		{"not JSON", OpGenerate, `{"1": `, "This is not a ComfyUI workflow in JSON"},
		{"editor format", OpGenerate, `{"last_node_id": 9, "nodes": [], "links": []}`, "This is the editor format: export the workflow with File › Export (API)."},
		{"empty", OpGenerate, `{}`, "The workflow has no node."},
		{"no class_type", OpGenerate, `{"1": {"inputs": {}}}`, "Node 1 has no class_type or no inputs"},
		{"unknown placeholder", OpGenerate, node(`{"a": "{{steps}}"}`), "Unknown placeholder {{steps}} (node 2)"},
		{"seed inside a text", OpGenerate, node(`{"a": "seed {{seed}}"}`), "{{seed}} must be the whole value of an input (node 2)."},
		{"width alone", OpGenerate, node(`{"w": "{{width}}"}`), "Give both {{width}} and {{height}}"},
		{"image gap", OpGenerate, node(`{"a": "{{image2}}"}`), "{{image1}} is missing."},
		{"no prompt", OpGenerate, `{"1": {"class_type": "X", "inputs": {"seed": "{{seed}}"}}}`, "A generation workflow needs {{prompt}}"},
		{"cutout with a prompt", OpCutout, node(`{"a": "{{image1}}"}`), "A background removal workflow takes {{image1}}"},
		{"cutout without image", OpCutout, `{"1": {"class_type": "X", "inputs": {"seed": "{{seed}}"}}}`, "A background removal workflow takes {{image1}}"},
		{"unknown operation", "upscale", testWorkflow, "Choose what the workflow does"},
		{"too large", OpGenerate, `{"1": {"class_type": "X", "inputs": {"t": "{{prompt}}", "pad": "` + strings.Repeat("a", MaxWorkflowBytes) + `"}}}`, "The workflow is larger than 1 MiB."},
	}
	for _, c := range cases {
		_, err := ParseWorkflow(c.op, []byte(c.data))
		if err == nil || !strings.Contains(i18n.Localize("en", err), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestWorkflowBuild: the placeholders are filled: numbers as numbers, the text inside its
// input, the missing images by the last reference.
func TestWorkflowBuild(t *testing.T) {
	w := testFlow(t, "sdxl", OpGenerate, testWorkflow)
	graph, err := w.Build(`a "knight", {{seed}}`, 123456789012, Size{1280, 1024}, []string{"bf/a.png"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(graph)
	var g map[string]struct {
		Inputs map[string]any `json:"inputs"`
	}
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	if v := g["3"].Inputs["seed"]; v != float64(123456789012) {
		t.Errorf("seed: %#v", v)
	}
	if g["3"].Inputs["denoise"] != 0.6 || g["3"].Inputs["steps"] != float64(20) {
		t.Errorf("numbers of the workflow: %v", g["3"].Inputs)
	}
	if g["5"].Inputs["width"] != float64(1280) || g["5"].Inputs["height"] != float64(1024) {
		t.Errorf("size: %v", g["5"].Inputs)
	}
	if got := g["6"].Inputs["text"]; got != `masterpiece, a "knight", {{seed}}` {
		t.Errorf("text: %#v", got)
	}
	if g["10"].Inputs["image"] != "bf/a.png" || g["11"].Inputs["image"] != "bf/a.png" {
		t.Errorf("images: %v %v", g["10"].Inputs, g["11"].Inputs)
	}
	if _, err := w.Build("x", 1, Size{}, nil); err == nil {
		t.Error("a workflow with images built without any")
	}
	// Its information out of step with its JSON (a stored workflow that no longer parses): an
	// error, not a panic.
	stale := &Workflow{ID: "stale", Op: OpGenerate, JSON: testWorkflow}
	if _, err := stale.Build("x", 1, Size{1024, 1024}, nil); err == nil {
		t.Error("image placeholders filled without any reference")
	}
	if !strings.Contains(string(data), `["4",0]`) {
		t.Errorf("links lost: %s", data)
	}
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// TestComfyUIGenerate: the references are uploaded once each, the workflow runs once per
// image with its own seed, and the "output" images come back.
func TestComfyUIGenerate(t *testing.T) {
	f, srv := newFakeComfy(t)
	f.token, f.pending = "lan-token-1", 2
	c := &ComfyUI{Poll: 5 * time.Millisecond}
	ref := testPNG(t, 8, 8, false)
	images, err := c.Generate(context.Background(), "", Request{Family: "comfyui", Endpoint: "sdxl", Prompt: "a knight",
		References: [][]byte{ref}, Images: 2, Params: Params{Width: 1280, Height: 1024},
		Target: Target{Server: "lan", BaseURL: srv.URL, Token: "lan-token-1", Workflow: testFlow(t, "sdxl", OpGenerate, testWorkflow)}})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(images) != 2 || f.views != 2 {
		t.Fatalf("%d images, %d views (the temp image must be left)", len(images), f.views)
	}
	if len(f.uploads) != 1 || !regexp.MustCompile(`^bf-[0-9a-f]{16}\.png$`).MatchString(f.uploads[0]) {
		t.Errorf("uploads: %v", f.uploads)
	}
	if len(f.prompts) != 2 {
		t.Fatalf("%d runs", len(f.prompts))
	}
	var seeds []any
	for id, n := range f.polls {
		if !uuidRe.MatchString(id) || n != 3 {
			t.Errorf("run %s read %d times", id, n)
		}
	}
	for i, p := range f.prompts {
		in := func(node string) map[string]any { return p[node].(map[string]any)["inputs"].(map[string]any) }
		seeds = append(seeds, in("3")["seed"])
		if in("10")["image"] != "bf/"+f.uploads[0] || in("11")["image"] != "bf/"+f.uploads[0] || in("6")["text"] != "masterpiece, a knight" ||
			in("5")["width"] != float64(1280) || f.clients[i] != "bfserver" {
			t.Errorf("run %d: %v", i, p)
		}
	}
	if seeds[0] == seeds[1] {
		t.Errorf("same seed twice: %v", seeds)
	}
	for _, a := range f.auths {
		if a != "Bearer lan-token-1" {
			t.Fatalf("authorization %q", a)
		}
	}
}

// TestComfyUIErrors: a refused graph, a failed run, a run without image, a wrong token, an
// address that redirects.
func TestComfyUIErrors(t *testing.T) {
	flow := testFlow(t, "sdxl", OpGenerate, testWorkflow)
	run := func(f *fakeComfy, srv *httptest.Server, token string) error {
		_, err := (&ComfyUI{Poll: time.Millisecond}).Generate(context.Background(), "", Request{Prompt: "x",
			References: [][]byte{testPNG(t, 8, 8, false)}, Images: 1, Params: Params{Width: 1024, Height: 1024},
			Target: Target{BaseURL: srv.URL, Token: token, Workflow: flow}})
		return err
	}
	f, srv := newFakeComfy(t)
	f.promptStatus = 400
	f.promptBody = `{"error": {"type": "prompt_outputs_failed_validation", "message": "Prompt outputs failed validation", "details": ""},
		"node_errors": {"4": {"errors": [{"type": "value_not_in_list", "message": "Value not in list",
		"details": "ckpt_name: 'sd_xl_base_1.0.safetensors' not in []"}], "dependent_outputs": ["9"], "class_type": "CheckpointLoaderSimple"}}}`
	err := run(f, srv, "")
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != 400 {
		t.Fatalf("refused graph: %v", err)
	}
	if got := i18n.Localize("en", err); got != "ComfyUI refused the workflow (HTTP 400): Prompt outputs failed validation — CheckpointLoaderSimple (node 4): Value not in list: ckpt_name: 'sd_xl_base_1.0.safetensors' not in []" {
		t.Errorf("refused graph: %s", got)
	}
	if !IsNotBilled(err) {
		t.Error("a refused graph is counted")
	}

	f, srv = newFakeComfy(t)
	f.history = func(id string) string {
		return `{"outputs": {}, "status": {"status_str": "error", "completed": false, "messages": [
			["execution_start", {"prompt_id": "` + id + `"}],
			["execution_error", {"prompt_id": "` + id + `", "node_id": "3", "node_type": "KSampler", "exception_type": "ValueError",
			 "exception_message": "bad sampler", "traceback": []}]]}}`
	}
	if got := i18n.Localize("en", run(f, srv, "")); got != "ComfyUI could not run the workflow: KSampler: ValueError: bad sampler" {
		t.Errorf("failed run: %s", got)
	}

	f, srv = newFakeComfy(t)
	f.history = func(string) string {
		return `{"outputs": {}, "status": {"status_str": "success", "completed": true, "messages": []}}`
	}
	if got := i18n.Localize("en", run(f, srv, "")); !strings.Contains(got, "returned no image") {
		t.Errorf("no image: %s", got)
	}

	f, srv = newFakeComfy(t)
	f.token = "right"
	if got := i18n.Localize("en", run(f, srv, "wrong")); got != "The image server rejected the token (HTTP 401): bad token" {
		t.Errorf("wrong token: %s", got)
	}

	moved := httptest.NewServer(http.RedirectHandler("http://example.invalid/", http.StatusFound))
	defer moved.Close()
	if got := i18n.Localize("en", run(nil, moved, "")); !strings.Contains(got, "answered with a redirect (HTTP 302)") {
		t.Errorf("redirect: %s", got)
	}
}

// TestComfyUICancel: a run still drawing when the job ends is interrupted and dropped from
// the queue.
func TestComfyUICancel(t *testing.T) {
	f, srv := newFakeComfy(t)
	f.pending = 1 << 30
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := (&ComfyUI{Poll: 5 * time.Millisecond}).Generate(ctx, "", Request{Prompt: "x", Images: 1,
		References: [][]byte{testPNG(t, 8, 8, false)}, Params: Params{Width: 1024, Height: 1024},
		Target: Target{BaseURL: srv.URL, Workflow: testFlow(t, "sdxl", OpGenerate, testWorkflow)}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var id string
	for k := range f.polls {
		id = k
	}
	if id == "" || !slices.Equal(f.interrupted, []string{id}) || !slices.Equal(f.deleted, []string{id}) ||
		!slices.Equal(f.cancels, []string{"delete", "queue", "interrupt"}) {
		t.Errorf("run %s: interrupted %v, deleted %v, calls %v", id, f.interrupted, f.deleted, f.cancels)
	}
}

// TestComfyUICancelOtherRun: when another run is in progress (the operator's own, say), only
// ours is dropped from the queue: /interrupt, which an older ComfyUI applies to whatever runs,
// is not sent.
func TestComfyUICancelOtherRun(t *testing.T) {
	f, srv := newFakeComfy(t)
	f.pending, f.otherRunning = 1<<30, true
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := (&ComfyUI{Poll: 5 * time.Millisecond}).Generate(ctx, "", Request{Prompt: "x", Images: 1,
		References: [][]byte{testPNG(t, 8, 8, false)}, Params: Params{Width: 1024, Height: 1024},
		Target: Target{BaseURL: srv.URL, Workflow: testFlow(t, "sdxl", OpGenerate, testWorkflow)}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deleted) != 1 || len(f.interrupted) != 0 || !slices.Equal(f.cancels, []string{"delete", "queue"}) {
		t.Errorf("deleted %v, interrupted %v, calls %v", f.deleted, f.interrupted, f.cancels)
	}
}

// TestComfyUIPollFailures: up to five failed reads of the run's state in a row (a proxy's
// 502) are waited out; the sixth fails the job, and the run is dropped from the queue.
func TestComfyUIPollFailures(t *testing.T) {
	flow := testFlow(t, "sdxl", OpGenerate, testWorkflow)
	run := func(fails int) (*fakeComfy, error) {
		f, srv := newFakeComfy(t)
		f.historyFails = fails
		_, err := (&ComfyUI{Poll: time.Millisecond}).Generate(context.Background(), "", Request{Prompt: "x", Images: 1,
			References: [][]byte{testPNG(t, 8, 8, false)}, Params: Params{Width: 1024, Height: 1024},
			Target: Target{BaseURL: srv.URL, Workflow: flow}})
		return f, err
	}
	if f, err := run(maxPollFailures); err != nil || len(f.deleted) != 0 {
		t.Errorf("%d failures: %v, deleted %v", maxPollFailures, err, f.deleted)
	}
	f, err := run(maxPollFailures + 1)
	if got := i18n.Localize("en", err); !strings.Contains(got, "The image server refused the request (HTTP 502)") {
		t.Errorf("%d failures: %s", maxPollFailures+1, got)
	}
	if len(f.deleted) != 1 {
		t.Errorf("run not dropped: %v", f.deleted)
	}
	// A run that fails on ComfyUI is dropped too (nothing left to stop: no /interrupt).
	f, srv := newFakeComfy(t)
	f.otherRunning = true
	f.history = func(id string) string {
		return `{"outputs": {}, "status": {"status_str": "error", "messages": [["execution_error", {"node_type": "KSampler", "exception_message": "x"}]]}}`
	}
	if _, err := (&ComfyUI{Poll: time.Millisecond}).Generate(context.Background(), "", Request{Prompt: "x", Images: 1,
		References: [][]byte{testPNG(t, 8, 8, false)}, Params: Params{Width: 1024, Height: 1024},
		Target: Target{BaseURL: srv.URL, Workflow: flow}}); err == nil || len(f.deleted) != 1 || len(f.interrupted) != 0 {
		t.Errorf("failed run: %v, deleted %v, interrupted %v", err, f.deleted, f.interrupted)
	}
}

// TestLocalHTTPNoProxy: the calls to a local server never go through a proxy of the
// environment.
func TestLocalHTTPNoProxy(t *testing.T) {
	tr, ok := localHTTP.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Errorf("transport %T, proxy set: %v", localHTTP.Transport, ok && tr.Proxy != nil)
	}
	if http.DefaultTransport.(*http.Transport).Proxy == nil {
		t.Error("the default transport was changed")
	}
}

// TestComfyUICheck: the version, the node types it lacks, the workflows not stored.
func TestComfyUICheck(t *testing.T) {
	f, srv := newFakeComfy(t)
	f.token = "lan-token-1"
	for _, n := range []string{"KSampler", "CheckpointLoaderSimple", "EmptyLatentImage", "CLIPTextEncode", "LoadImage", "SaveImage"} {
		f.nodes[n] = true
	}
	models := []ModelTarget{{Model: Model{Endpoint: "sdxl"}, Workflow: testFlow(t, "sdxl", OpGenerate, testWorkflow)},
		{Model: Model{Endpoint: "rembg"}, Workflow: testFlow(t, "rembg", OpCutout, testCutoutWorkflow)},
		{Model: Model{Endpoint: "gone"}}}
	res := (&ComfyUI{}).CheckServer(context.Background(), Target{BaseURL: srv.URL, Token: "lan-token-1"}, models)
	if !res.OK || res.Err != nil || res.Version != "0.3.75" || !slices.Equal(res.Missing, []string{"rembg: RemBG"}) ||
		!slices.Equal(res.NoWorkflow, []string{"gone"}) {
		t.Errorf("check: %+v", res)
	}
	if res := (&ComfyUI{}).CheckServer(context.Background(), Target{BaseURL: srv.URL}, nil); res.OK ||
		!strings.Contains(i18n.Localize("en", res.Err), "rejected the token") {
		t.Errorf("check without the token: %+v", res)
	}
	if res := (&ComfyUI{}).CheckServer(context.Background(), Target{BaseURL: "http://127.0.0.1:1"}, nil); res.OK ||
		!strings.Contains(i18n.Localize("en", res.Err), "could not be reached") {
		t.Errorf("check of nothing: %+v", res)
	}
}

// fakeOpenAI is a server of the OpenAI images API (vLLM-Omni's routes).
type fakeOpenAI struct {
	mu      sync.Mutex
	token   string
	status  int // its answer to an image request when it refuses
	body    string
	urlOnly bool // it answers with an address instead of b64_json
	gens    []map[string]any
	edits   []map[string]string
	files   [][]string
	auths   []string
	png     func(i int) []byte
}

func newFakeOpenAI(t *testing.T) (*fakeOpenAI, *httptest.Server) {
	o := &fakeOpenAI{png: func(i int) []byte { return testPNG(t, 20+i, 20, false) }}
	answer := func(w http.ResponseWriter, n int) {
		o.mu.Lock()
		status, body, urlOnly := o.status, o.body, o.urlOnly
		o.mu.Unlock()
		if status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		var data []map[string]any
		for i := range n {
			if urlOnly {
				data = append(data, map[string]any{"url": "http://example.invalid/" + strconv.Itoa(i) + ".png"})
			} else {
				data = append(data, map[string]any{"b64_json": base64.StdEncoding.EncodeToString(o.png(i)), "revised_prompt": nil})
			}
		}
		writeJSON(w, map[string]any{"created": 1, "data": data})
	}
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			o.mu.Lock()
			o.auths = append(o.auths, r.Header.Get("Authorization"))
			token := o.token
			o.mu.Unlock()
			if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error": {"message": "Unauthorized", "type": "AuthenticationError"}}`)
				return
			}
			h(w, r)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", auth(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		o.mu.Lock()
		o.gens = append(o.gens, body)
		o.mu.Unlock()
		n, _ := body["n"].(float64)
		answer(w, int(n))
	}))
	mux.HandleFunc("POST /v1/images/edits", auth(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fields := map[string]string{}
		for k, v := range r.MultipartForm.Value {
			fields[k] = strings.Join(v, ",")
		}
		var names []string
		for _, fh := range r.MultipartForm.File["image"] {
			names = append(names, fh.Filename+":"+fh.Header.Get("Content-Type"))
		}
		o.mu.Lock()
		o.edits, o.files = append(o.edits, fields), append(o.files, names)
		o.mu.Unlock()
		n, _ := strconv.Atoi(fields["n"])
		answer(w, n)
	}))
	mux.HandleFunc("GET /v1/models", auth(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"object": "list", "data": [{"id": "Qwen/Qwen-Image-Edit-2511", "object": "model", "owned_by": "vllm-omni"}]}`)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return o, srv
}

// TestOpenAIGenerate: a text-only request in JSON, a request from references in multipart,
// the token, the errors.
func TestOpenAIGenerate(t *testing.T) {
	o, srv := newFakeOpenAI(t)
	o.token = "vllm-key-1"
	p := &OpenAI{}
	target := Target{Server: "vllm", BaseURL: srv.URL, Token: "vllm-key-1"}
	images, err := p.Generate(context.Background(), "", Request{Family: "openai-generate", Endpoint: "Qwen/Qwen-Image",
		Prompt: "a knight", Images: 2, Params: Params{Width: 1280, Height: 1024}, Target: target})
	if err != nil || len(images) != 2 {
		t.Fatalf("generations: %d %v", len(images), err)
	}
	g := o.gens[0]
	if g["model"] != "Qwen/Qwen-Image" || g["prompt"] != "a knight" || g["n"] != float64(2) || g["size"] != "1280x1024" ||
		g["response_format"] != "b64_json" {
		t.Errorf("generations body: %v", g)
	}
	if s, ok := g["seed"].(float64); !ok || s < 0 || s >= 1<<48 {
		t.Errorf("seed: %v", g["seed"])
	}
	images, err = p.Generate(context.Background(), "", Request{Family: "openai-edit", Endpoint: "Qwen/Qwen-Image-Edit-2511",
		Prompt: "the two of them", Images: 1, References: [][]byte{testPNG(t, 8, 8, false), testPNG(t, 9, 9, false)},
		Params: Params{Width: 1024, Height: 1024}, Target: target})
	if err != nil || len(images) != 1 {
		t.Fatalf("edits: %d %v", len(images), err)
	}
	e := o.edits[0]
	if e["model"] != "Qwen/Qwen-Image-Edit-2511" || e["prompt"] != "the two of them" || e["n"] != "1" || e["size"] != "1024x1024" ||
		e["response_format"] != "b64_json" || e["output_format"] != "png" || e["seed"] == "" {
		t.Errorf("edits fields: %v", e)
	}
	if !slices.Equal(o.files[0], []string{"ref-1.png:image/png", "ref-2.png:image/png"}) {
		t.Errorf("edits images: %v", o.files[0])
	}
	for _, a := range o.auths {
		if a != "Bearer vllm-key-1" {
			t.Fatalf("authorization %q", a)
		}
	}

	cases := []struct {
		name, token string
		status      int
		body        string
		urlOnly     bool
		want        string
	}{
		{"unknown model", "vllm-key-1", 404, `{"error": {"message": "The model ` + "`x`" + ` does not exist.", "type": "NotFoundError", "code": 404}}`, false,
			"The image server refused the request (HTTP 404): The model `x` does not exist."},
		{"detail", "vllm-key-1", 400, `{"detail": "size must be WxH"}`, false, "The image server refused the request (HTTP 400): size must be WxH"},
		{"wrong token", "other", 0, "", false, "The image server rejected the token (HTTP 401): Unauthorized"},
		{"address only", "vllm-key-1", 0, "", true, "addresses are not fetched"},
	}
	for _, c := range cases {
		o.mu.Lock()
		o.status, o.body, o.urlOnly = c.status, c.body, c.urlOnly
		o.mu.Unlock()
		target.Token = c.token
		_, err := p.Generate(context.Background(), "", Request{Family: "openai-generate", Endpoint: "x", Prompt: "a", Images: 1,
			Params: Params{Width: 1024, Height: 1024}, Target: target})
		if got := i18n.Localize("en", err); !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// TestOpenAICheck: the models served, the enabled ones it does not serve.
func TestOpenAICheck(t *testing.T) {
	o, srv := newFakeOpenAI(t)
	o.token = "vllm-key-1"
	res := (&OpenAI{}).CheckServer(context.Background(), Target{BaseURL: srv.URL, Token: "vllm-key-1"},
		[]ModelTarget{{Model: Model{Endpoint: "Qwen/Qwen-Image-Edit-2511"}}, {Model: Model{Endpoint: "other/model"}}})
	if !res.OK || !slices.Equal(res.Served, []string{"Qwen/Qwen-Image-Edit-2511"}) || !slices.Equal(res.NotServed, []string{"other/model"}) {
		t.Errorf("check: %+v", res)
	}
	if res := (&OpenAI{}).CheckServer(context.Background(), Target{BaseURL: srv.URL}, nil); res.OK || res.Err == nil {
		t.Errorf("check without the token: %+v", res)
	}
}

// TestNormalizeServerURL: the address of a local server.
func TestNormalizeServerURL(t *testing.T) {
	cases := []struct {
		kind, in, want string
		ok             bool
	}{
		{KindComfyUI, "http://comfyui.lan:8188/", "http://comfyui.lan:8188", true},
		{KindComfyUI, " https://gpu.lan/comfy/ ", "https://gpu.lan/comfy", true},
		{KindOpenAI, "http://vllm.lan:8091/v1", "http://vllm.lan:8091", true},
		{KindOpenAI, "http://vllm.lan:8091/v1/", "http://vllm.lan:8091", true},
		{KindComfyUI, "http://comfyui.lan:8188/v1", "http://comfyui.lan:8188/v1", true},
		{KindComfyUI, "ftp://host", "", false},
		{KindComfyUI, "http://user:pass@host", "", false},
		{KindComfyUI, "http://host/?a=1", "", false},
		{KindComfyUI, "http://host/#x", "", false},
		{KindComfyUI, "http:///path", "", false},
		{KindComfyUI, "comfyui.lan:8188", "", false},
	}
	for _, c := range cases {
		got, ok := NormalizeServerURL(c.kind, c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%s %q: %q %v", c.kind, c.in, got, ok)
		}
	}
}

// localEnv is a service with a ComfyUI server and an OpenAI-compatible server, a workflow and
// a model on each; no fal key.
type localEnv struct {
	*svcEnv
	comfy  *fakeComfy
	openai *fakeOpenAI
}

func newLocalEnv(t *testing.T, cfg Config) *localEnv {
	t.Helper()
	f, csrv := newFakeComfy(t)
	o, osrv := newFakeOpenAI(t)
	f.token = "lan-token-1"
	if cfg.Providers == nil {
		cfg.Providers = []Provider{&ComfyUI{Poll: 5 * time.Millisecond}}
	}
	e := &localEnv{svcEnv: newSvc(t, cfg), comfy: f, openai: o}
	ctx := context.Background()
	if _, _, err := e.svc.SaveWorkflow(ctx, 1, WorkflowInput{ID: "sdxl", Label: "SDXL", Op: OpGenerate, JSON: []byte(testWorkflow)}, true); err != nil {
		t.Fatal(err)
	}
	e.save("", "0", func(u *Update) {
		u.Servers = []ServerInput{
			{ID: "lan", Label: "Studio ComfyUI", Kind: KindComfyUI, URL: csrv.URL + "/", Token: "lan-token-1", Enabled: true, New: true},
			{ID: "vllm", Label: "vLLM", Kind: KindOpenAI, URL: osrv.URL + "/v1", Enabled: true, New: true}}
		u.Models = append(u.Models,
			ModelInput{ID: "sdxl", Label: "SDXL", Family: "comfyui", Endpoint: "sdxl", Server: "lan", Enabled: true},
			ModelInput{ID: "qwen-t2i", Label: "Qwen text", Family: "openai-generate", Endpoint: "Qwen/Qwen-Image", Server: "vllm", Enabled: true})
	})
	return e
}

// TestLocalJobs: jobs on local servers need no fal key, cost nothing and pass a cap of 0; the
// references follow the model (the workflow's inputs, none for a text-only model).
func TestLocalJobs(t *testing.T) {
	ctx := context.Background()
	e := newLocalEnv(t, Config{})
	e.start()
	in := Input{Model: "sdxl", Prompt: "a knight in a garden", Images: 2, Params: Params{Width: 1280, Height: 1024}, Units: "10011"}
	j, err := e.svc.Submit(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	if j.CostMicros != 0 || j.Server != "lan" || j.Provider != KindComfyUI {
		t.Errorf("job: %+v", j)
	}
	j = e.wait(j.ID)
	if j.State != StateDone || len(j.Results) != 2 || j.Server != "lan" {
		t.Fatalf("job ended %s %q %v", j.State, i18n.Decode("en", j.Error), j.Results)
	}
	rec, err := e.svc.CandidateRecord(j.Results[0])
	if err != nil || rec.Server != "lan" || rec.Provider != KindComfyUI || rec.CostMicros != 0 {
		t.Errorf("record: %+v %v", rec, err)
	}
	if n := len(e.comfy.prompts); n != 2 {
		t.Errorf("%d runs", n)
	}

	// The references follow the workflow: at least one, at most two.
	for _, c := range []struct{ units, want string }{
		{"", "Give at least one reference"},
		{"10011 20022 10011", "This model takes at most 2 references (3 given)."},
	} {
		bad := in
		bad.Units = c.units
		_, err := e.svc.Submit(ctx, actor, bad)
		var ve *ValidationError
		if !errors.As(err, &ve) || !strings.Contains(ve.Field("refs").In("en"), c.want) {
			t.Errorf("refs %q: %v", c.units, err)
		}
	}

	// A text-only model refuses references, and draws without them.
	text := Input{Model: "qwen-t2i", Prompt: "a castle at dusk", Images: 1, Units: "10011", Params: Params{Width: 1024, Height: 1024}}
	_, err = e.svc.Submit(ctx, actor, text)
	var ve *ValidationError
	if !errors.As(err, &ve) || !strings.Contains(ve.Field("refs").In("en"), "takes no reference image") {
		t.Errorf("text-only model with a reference: %v", err)
	}
	text.Units = ""
	j, err = e.svc.Submit(ctx, actor, text)
	if err != nil {
		t.Fatal(err)
	}
	if j = e.wait(j.ID); j.State != StateDone || len(j.Results) != 1 || j.Server != "vllm" {
		t.Errorf("text-only job: %s %q", j.State, i18n.Decode("en", j.Error))
	}
	if len(e.openai.gens) != 1 || e.openai.gens[0]["model"] != "Qwen/Qwen-Image" {
		t.Errorf("generations: %v", e.openai.gens)
	}
	if len(e.prov.requests()) != 0 {
		t.Error("fal called for a local job")
	}
	if sp, _ := e.svc.Spending(ctx); sp.SpentMicros != 0 {
		t.Errorf("spent %d", sp.SpentMicros)
	}

	// A price set by the owner makes a local job paid: the cap of 0 refuses it.
	e.save("", "0", func(u *Update) {
		for i := range u.Models {
			if u.Models[i].ID == "qwen-t2i" {
				u.Models[i].Price = "0.01"
			}
		}
	})
	if _, err := e.svc.Submit(ctx, actor, text); err == nil || !strings.Contains(i18n.Localize("en", err), "every paid job is refused") {
		t.Errorf("paid local job under a cap of 0: %v", err)
	}
}

// TestLocalJobServerGone: a job whose server is disabled or removed before it runs is not
// sent and counts nothing; a local failure counts nothing either.
func TestLocalJobServerGone(t *testing.T) {
	ctx := context.Background()
	e := newLocalEnv(t, Config{Workers: 1})
	e.save(testKey, "20", nil)
	e.prov.hold = make(chan struct{})
	e.start()
	// A fal job holds the only worker; the local job waits behind it.
	held, err := e.svc.Submit(ctx, actor, validInput())
	if err != nil {
		t.Fatal(err)
	}
	j, err := e.svc.Submit(ctx, actor, Input{Model: "sdxl", Prompt: "a knight", Images: 1, Params: Params{Width: 1024, Height: 1024}, Units: "10011"})
	if err != nil {
		t.Fatal(err)
	}
	e.save("", "20", func(u *Update) { u.Servers[0].Enabled = false })
	close(e.prov.hold)
	e.wait(held.ID)
	j = e.wait(j.ID)
	if j.State != StateError || j.Counted || i18n.Decode("en", j.Error) != "The local server Studio ComfyUI is disabled in the settings." {
		t.Errorf("job: %s %q counted=%v", j.State, i18n.Decode("en", j.Error), j.Counted)
	}
	if len(e.comfy.prompts) != 0 {
		t.Error("the job was sent")
	}
	// A refused graph and a timeout: errors, never counted.
	e.save("", "20", func(u *Update) { u.Servers[0].Enabled = true })
	e.comfy.mu.Lock()
	e.comfy.promptStatus, e.comfy.promptBody = 400, `{"error": {"message": "Prompt outputs failed validation"}, "node_errors": {}}`
	e.comfy.mu.Unlock()
	j, err = e.svc.Submit(ctx, actor, Input{Model: "sdxl", Prompt: "a knight", Images: 1, Params: Params{Width: 1024, Height: 1024}, Units: "10011"})
	if err != nil {
		t.Fatal(err)
	}
	if j = e.wait(j.ID); j.State != StateError || j.Counted || !strings.Contains(i18n.Decode("en", j.Error), "ComfyUI refused the workflow (HTTP 400)") {
		t.Errorf("refused: %s %q", j.State, i18n.Decode("en", j.Error))
	}
	stopped, text := e.svc.errorText(timeoutError{10 * time.Minute}, true)
	if text || i18n.Decode("en", stopped) != "No answer within 10 min: the job was stopped (the image server may still be drawing it)." {
		t.Errorf("timeout: %q %v", i18n.Decode("en", stopped), text)
	}
	// The workflow is deleted once no model uses it; until then it is refused.
	if _, err := e.svc.DeleteWorkflow(ctx, "sdxl"); err == nil || !strings.Contains(i18n.Localize("en", err), "Models use this workflow (sdxl)") {
		t.Errorf("delete of a used workflow: %v", err)
	}
}

// TestLocalRecovery: a local job running at a restart ends in error, not counted.
func TestLocalRecovery(t *testing.T) {
	ctx := context.Background()
	e := newLocalEnv(t, Config{})
	now := e.clock.now().Unix()
	r, _ := e.svc.Store().insertJob(ctx, Job{CreatedAt: now, Model: "sdxl", Provider: KindComfyUI, Server: "lan"})
	if ok, err := e.svc.Store().markRunning(ctx, r.ID); !ok || err != nil {
		t.Fatal(err)
	}
	e.start()
	j, _ := e.svc.Store().Job(ctx, r.ID)
	if j.State != StateError || j.Counted || !strings.Contains(i18n.Decode("en", j.Error), "image server may still be drawing it") || j.Server != "lan" {
		t.Errorf("running local job: %+v", j)
	}
}

// TestCheckProviders: the fal key only when a fal model is enabled; each enabled local server.
func TestCheckProviders(t *testing.T) {
	ctx := context.Background()
	e := newLocalEnv(t, Config{})
	for _, n := range []string{"KSampler", "CheckpointLoaderSimple", "EmptyLatentImage", "CLIPTextEncode", "LoadImage"} {
		e.comfy.nodes[n] = true
	}
	res, err := e.svc.CheckProviders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fal == nil || !errors.Is(res.Fal.Err, ErrNoKey) || len(res.Servers) != 2 {
		t.Fatalf("check: %+v", res)
	}
	lan, vllm := res.Servers[0], res.Servers[1]
	if !lan.OK || lan.Version != "0.3.75" || !slices.Equal(lan.Missing, []string{"sdxl: SaveImage"}) || lan.Server.Token != "" {
		t.Errorf("comfyui: %+v", lan)
	}
	if !vllm.OK || !slices.Equal(vllm.NotServed, []string{"Qwen/Qwen-Image"}) {
		t.Errorf("openai: %+v", vllm)
	}
	// fal models disabled, the OpenAI-compatible server off: one line.
	e.save("", "0", func(u *Update) {
		u.Servers[1].Enabled = false
		for i := range u.Models {
			u.Models[i].Enabled = strings.HasPrefix(u.Models[i].ID, "sdxl") || u.Models[i].ID == "qwen-t2i"
		}
		u.DefaultModel, u.CutoutModel = "sdxl", ""
	})
	res, err = e.svc.CheckProviders(ctx)
	if err != nil || res.Fal != nil || len(res.Servers) != 1 || res.Servers[0].Server.ID != "lan" {
		t.Errorf("check: %+v %v", res, err)
	}
}

// TestServerSettings: the local servers of the settings (their checks, the write-only token,
// the audit value) and the models that run on them.
func TestServerSettings(t *testing.T) {
	ctx := context.Background()
	e := newLocalEnv(t, Config{})
	st, err := e.svc.Store().Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lan, _ := st.Server("lan")
	vllm, _ := st.Server("vllm")
	if lan.Token != "lan-token-1" || lan.TimeoutMinutes != DefaultServerTimeout || strings.HasSuffix(lan.URL, "/") ||
		strings.HasSuffix(vllm.URL, "/v1") || vllm.Token != "" {
		t.Errorf("servers: %+v %+v", lan, vllm)
	}
	if m, _ := st.Model("sdxl"); m.Provider != KindComfyUI || m.Server != "lan" || m.PriceMicros != 0 {
		t.Errorf("model: %+v", m)
	}
	// The audit value names the token only as set.
	data, _ := json.Marshal(st.Value("servers"))
	if strings.Contains(string(data), "lan-token-1") || !strings.Contains(string(data), `"bearer_set":true`) {
		t.Errorf("audit value: %s", data)
	}
	// The form never carries the token; an empty field keeps it, the box removes it.
	u := UpdateFrom(st)
	if u.Servers[0].Token != "" {
		t.Fatal("token in the form")
	}
	res, err := e.svc.Store().Save(ctx, 1, st.Revision, u)
	if err != nil {
		t.Fatal(err)
	}
	if sv, _ := res.After.Server("lan"); sv.Token != "lan-token-1" || slices.Contains(res.Changed, "servers") {
		t.Errorf("kept: %+v %v", sv, res.Changed)
	}
	// The stored token follows a new path, not a new scheme, host or port: there it must be
	// typed again (or removed).
	lanURL := u.Servers[0].URL
	for _, c := range []struct {
		url, token string
		clear      bool
		ok         bool
	}{
		{strings.Replace(lanURL, "127.0.0.1", "localhost", 1), "", false, false},
		{strings.Replace(lanURL, "http://", "https://", 1), "", false, false},
		{"http://127.0.0.1:1", "", false, false},
		{lanURL + "/comfy", "", false, true},
		{"http://127.0.0.1:1", "lan-token-2", false, true},
		{"http://127.0.0.1:1", "", true, true},
	} {
		u := UpdateFrom(res.After)
		u.Servers[0].URL, u.Servers[0].Token, u.Servers[0].ClearToken = c.url, c.token, c.clear
		var ve ValidationError
		out := mergeServers(res.After, u.Servers, &ve)
		if (len(ve.Fields) == 0) != c.ok || (!c.ok && ve.Field("server_token_0").ID == "") {
			t.Errorf("address %s, token %q, remove %v: %v", c.url, c.token, c.clear, ve.Error())
		}
		if c.ok && c.token == "" && !c.clear && out[0].Token != "lan-token-1" {
			t.Errorf("address %s: token not kept", c.url)
		}
	}
	u.Servers[0].ClearToken = true
	res, err = e.svc.Store().Save(ctx, 1, res.After.Revision, u)
	if sv, _ := res.After.Server("lan"); err != nil || sv.Token != "" || !slices.Contains(res.Changed, "servers") {
		t.Errorf("cleared: %+v %v %v", sv, res.Changed, err)
	}

	base := UpdateFrom(res.After)
	cases := []struct {
		name  string
		edit  func(*Update)
		field string
	}{
		{"server id", func(u *Update) { u.Servers[0].ID = "Bad Id" }, "server_id_0"},
		{"same id", func(u *Update) { u.Servers[1].ID = "lan" }, "server_id_1"},
		{"label", func(u *Update) { u.Servers[0].Label = "" }, "server_label_0"},
		{"kind", func(u *Update) { u.Servers[0].Kind = "ollama" }, "server_kind_0"},
		{"address with a user", func(u *Update) { u.Servers[0].URL = "http://me:pw@comfyui.lan:8188" }, "server_url_0"},
		{"address with a query", func(u *Update) { u.Servers[0].URL = "http://comfyui.lan:8188/?x=1" }, "server_url_0"},
		{"timeout", func(u *Update) { u.Servers[0].Timeout = "61" }, "server_timeout_0"},
		{"token", func(u *Update) { u.Servers[0].Token = "a b" }, "server_token_0"},
		{"too many servers", func(u *Update) {
			for i := range MaxServers {
				u.Servers = append(u.Servers, ServerInput{ID: "s" + strconv.Itoa(i), Label: "S", Kind: KindOpenAI, URL: "http://box.lan", Enabled: true, New: true})
			}
		}, "servers"},
		{"ComfyUI model on fal", func(u *Update) { u.Models[len(u.Models)-2].Server = "" }, "model_server_" + strconv.Itoa(len(base.Models)-2)},
		{"ComfyUI model on an OpenAI server", func(u *Update) { u.Models[len(u.Models)-2].Server = "vllm" }, "model_server_" + strconv.Itoa(len(base.Models)-2)},
		{"fal model on a local server", func(u *Update) { u.Models[0].Server = "lan" }, "model_server_0"},
		{"server removed under its model", func(u *Update) { u.Servers[1].Remove = true }, "model_server_" + strconv.Itoa(len(base.Models)-1)},
		{"OpenAI endpoint", func(u *Update) { u.Models[len(u.Models)-1].Endpoint = "Qwen Image" }, "model_endpoint_" + strconv.Itoa(len(base.Models)-1)},
		{"unknown workflow", func(u *Update) { u.Models[len(u.Models)-2].Endpoint = "nope" }, "model_endpoint_" + strconv.Itoa(len(base.Models)-2)},
		{"generation workflow as a cutout", func(u *Update) {
			u.Models = append(u.Models, ModelInput{ID: "comfy-cut", Label: "Cut", Family: "comfyui-cutout", Endpoint: "sdxl", Server: "lan", Enabled: true, New: true})
		}, "model_endpoint_" + strconv.Itoa(len(base.Models))},
	}
	for _, c := range cases {
		u := UpdateFrom(res.After)
		c.edit(&u)
		_, err := e.svc.Store().Save(ctx, 1, res.After.Revision, u)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Field(c.field).ID == "" {
			t.Errorf("%s: %v, want a %s error", c.name, err, c.field)
		}
	}
	// A workflow's operation cannot change while a model uses it; its replacement can.
	_, _, err = e.svc.SaveWorkflow(ctx, 1, WorkflowInput{ID: "sdxl", Label: "SDXL", Op: OpCutout, JSON: []byte(testCutoutWorkflow)}, false)
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Field("wf_op").ID == "" {
		t.Errorf("operation changed under a model: %v", err)
	}
	before, after, err := e.svc.SaveWorkflow(ctx, 2, WorkflowInput{ID: "sdxl", Label: "SDXL 2", Op: OpGenerate,
		JSON: []byte(strings.Replace(testWorkflow, `"11": {"class_type": "LoadImage", "inputs": {"image": "{{image2}}"}},`, "", 1))}, false)
	if err != nil || before.Info.Images != 2 || after.Info.Images != 1 || after.UpdatedBy != 2 || after.Label != "SDXL 2" {
		t.Fatalf("replace: %+v %+v %v", before.Info, after.Info, err)
	}
	if f, ok := e.svc.Family(Model{Provider: KindComfyUI, Family: "comfyui", Endpoint: "sdxl"}); !ok || f.Caps.MaxReferences != 1 || f.Caps.OwnSize {
		t.Errorf("family after the replacement: %+v %v", f.Caps, ok)
	}
	// Without {{seed}}, the runs of a job would give the same image: one image per job.
	if _, _, err := e.svc.SaveWorkflow(ctx, 1, WorkflowInput{ID: "fixed", Label: "Fixed seed", Op: OpGenerate,
		JSON: []byte(strings.Replace(testWorkflow, `"{{seed}}"`, "42", 1))}, true); err != nil {
		t.Fatal(err)
	}
	if f, ok := e.svc.Family(Model{Provider: KindComfyUI, Family: "comfyui", Endpoint: "fixed"}); !ok || f.Caps.MaxImages != 1 {
		t.Errorf("family without a seed: %+v %v", f.Caps, ok)
	}
	if f, _ := e.svc.Family(Model{Provider: KindComfyUI, Family: "comfyui", Endpoint: "sdxl"}); f.Caps.MaxImages <= 1 {
		t.Errorf("family with a seed: %+v", f.Caps)
	}
	// A stored workflow that no longer parses is left out of the snapshot (its models are
	// refused); a dropped snapshot is read again at its next use.
	if _, err := e.d.Exec(ctx, "UPDATE imagegen_workflows SET workflow = '{\"nodes\": []}' WHERE id = 'fixed';"); err != nil {
		t.Fatal(err)
	}
	e.svc.flows.Store(nil)
	if _, ok := e.svc.Family(Model{Provider: KindComfyUI, Family: "comfyui", Endpoint: "fixed"}); ok {
		t.Error("an unparsable workflow is usable")
	}
	if _, ok := e.svc.Family(Model{Provider: KindComfyUI, Family: "comfyui", Endpoint: "sdxl"}); !ok {
		t.Error("the snapshot was not read again")
	}
	if w, err := e.svc.Store().Workflow(ctx, "fixed"); err != nil || w.Problem == nil {
		t.Errorf("stored workflow: %v %v", w.Problem, err)
	}
	if _, err := e.svc.DeleteWorkflow(ctx, "fixed"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		in    WorkflowInput
		field string
	}{
		{"same id", WorkflowInput{ID: "sdxl", Label: "x", Op: OpGenerate, JSON: []byte(testWorkflow)}, "wf_id"},
		{"bad id", WorkflowInput{ID: "Bad", Label: "x", Op: OpGenerate, JSON: []byte(testWorkflow)}, "wf_id"},
		{"no label", WorkflowInput{ID: "w2", Op: OpGenerate, JSON: []byte(testWorkflow)}, "wf_label"},
		{"no JSON", WorkflowInput{ID: "w2", Label: "x", Op: OpGenerate}, "wf_json"},
		{"editor format", WorkflowInput{ID: "w2", Label: "x", Op: OpGenerate, JSON: []byte(`{"nodes": [], "links": []}`)}, "wf_json"},
	} {
		_, _, err := e.svc.SaveWorkflow(ctx, 1, c.in, true)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Field(c.field).ID == "" {
			t.Errorf("%s: %v, want a %s error", c.name, err, c.field)
		}
	}
	// Twenty workflows at most.
	for i := 1; i < MaxWorkflows; i++ {
		if _, _, err := e.svc.SaveWorkflow(ctx, 1, WorkflowInput{ID: "w" + strconv.Itoa(i), Label: "x", Op: OpCutout, JSON: []byte(testCutoutWorkflow)}, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.SaveWorkflow(ctx, 1, WorkflowInput{ID: "w99", Label: "x", Op: OpCutout, JSON: []byte(testCutoutWorkflow)}, true); err == nil {
		t.Error("a 21st workflow added")
	}
	if w, err := e.svc.DeleteWorkflow(ctx, "w1"); err != nil || w.ID != "w1" {
		t.Errorf("delete: %+v %v", w, err)
	}
	if _, err := e.svc.DeleteWorkflow(ctx, "w1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete again: %v", err)
	}
}

// TestExampleWorkflows: the example workflows of the documentation (docs/web/examples) are
// accepted, with the placeholders the documentation names. Skipped where the docs are not
// there (a copy of the code alone).
func TestExampleWorkflows(t *testing.T) {
	want := map[string]string{
		"comfyui-sdxl-txt2img.json": "{{prompt}} {{seed}} {{width}} {{height}}",
		"comfyui-sdxl-img2img.json": "{{prompt}} {{seed}} {{width}} {{height}} {{image1}}",
	}
	for name, placeholders := range want {
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", "web", "examples", name))
		if errors.Is(err, os.ErrNotExist) {
			t.Skip("no docs/web/examples here")
		}
		if err != nil {
			t.Fatal(err)
		}
		info, err := ParseWorkflow(OpGenerate, data)
		if err != nil {
			t.Fatalf("%s: %s", name, i18n.Localize("en", err))
		}
		if got := strings.Join(info.Placeholders(), " "); got != placeholders {
			t.Errorf("%s: %s", name, got)
		}
	}
}
