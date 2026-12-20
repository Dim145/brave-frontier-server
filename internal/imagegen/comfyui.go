package imagegen

// ComfyUI (https://github.com/comfyanonymous/ComfyUI) on a machine of the operator (batch IG5):
// it runs a workflow stored in the settings (workflows.go). Its HTTP API, as its server.py
// serves it:
//
//   - POST /upload/image (multipart: image, overwrite, type) -> {"name", "subfolder", "type"}:
//     each reference, under a name made of its digest (the same image is uploaded once);
//   - POST /prompt {"prompt": <graph>, "client_id", "prompt_id"} -> 200 {"prompt_id", "number",
//     "node_errors"}; 400 {"error": {...}, "node_errors": {...}} when it refuses the graph (a
//     model file or a node it does not have);
//   - GET /history/<prompt_id> -> {} while the run waits or runs, then {<id>: {"outputs",
//     "status"}}; status_str "error" with an execution_error message when the run failed;
//   - GET /view?filename=&subfolder=&type= -> an image of the outputs;
//   - POST /queue {"delete": [<id>]}, GET /queue and POST /interrupt {"prompt_id"}: drop a run
//     whose job ended (timeout, server stop, error) from the queue, and stop it only if it is
//     the one running (an older ComfyUI ignores the prompt_id and stops whatever runs), best
//     effort;
//   - GET /system_stats -> {"system": {"comfyui_version", …}, "devices": […]} (only the version
//     is shown) and GET /object_info/<class_type> -> {} for a node type it does not know (a
//     custom node not installed): the check.
//
// N images are N runs of the workflow, one after the other, each with its own seed. ComfyUI has
// no authentication of its own: the token is for a reverse proxy in front of it. The inputs
// uploaded and the images drawn stay on the ComfyUI machine (its input/ and output/
// directories): the server does not delete them.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ComfyUI is the ComfyUI provider.
type ComfyUI struct {
	// Client sends the requests; nil: a client that follows no redirect.
	Client *http.Client
	// Poll is the pause between two reads of a run's state (1 s); a test sets its own.
	Poll time.Duration
}

// NewComfyUI returns the ComfyUI provider.
func NewComfyUI() *ComfyUI { return &ComfyUI{} }

// Name returns "comfyui".
func (c *ComfyUI) Name() string { return KindComfyUI }

// Label returns "ComfyUI".
func (c *ComfyUI) Label() string { return "ComfyUI" }

// Families returns the ComfyUI families.
func (c *ComfyUI) Families() []Family { return append([]Family(nil), comfyFamilies...) }

// CheckKey has nothing to check: ComfyUI has no key (CheckServer asks the server).
func (c *ComfyUI) CheckKey(context.Context, string, string) error { return nil }

// Prices: ComfyUI lists no price.
func (c *ComfyUI) Prices(context.Context, string, []string) (map[string]ListedPrice, error) {
	return map[string]ListedPrice{}, nil
}

// maxImagesPerRun bounds the images kept from one run (a workflow that saves a batch).
const maxImagesPerRun = 8

func (c *ComfyUI) call(t Target, method, path, ctype string, body []byte, limit int64) localCall {
	return localCall{client: c.Client, method: method, url: t.BaseURL + path, token: t.Token, ctype: ctype, body: body,
		limit: limit}
}

// Generate uploads the references, then runs the workflow once per image asked and returns
// the images of the runs.
func (c *ComfyUI) Generate(ctx context.Context, _ string, req Request) ([]Image, error) {
	t := req.Target
	if t.BaseURL == "" || t.Workflow == nil {
		return nil, tr.Errorf("No ComfyUI server or workflow for this job.")
	}
	var names []string
	for _, ref := range req.References {
		name, err := c.upload(ctx, t, ref)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	var out []Image
	for range max(req.Images, 1) {
		graph, err := t.Workflow.Build(req.Prompt, randomSeed(), Size{req.Params.Width, req.Params.Height}, names)
		if err != nil {
			return nil, err
		}
		images, err := c.run(ctx, t, graph)
		if err != nil {
			return nil, err
		}
		out = append(out, images...)
	}
	return out, nil
}

// upload sends a reference to ComfyUI's input directory and returns the name a LoadImage node
// gives (subfolder/name).
func (c *ComfyUI) upload(ctx context.Context, t Target, png []byte) (string, error) {
	sum := sha256.Sum256(png)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := formFile(mw, "image", "bf-"+hex.EncodeToString(sum[:8])+".png", "image/png", png); err != nil {
		return "", err
	}
	_ = mw.WriteField("overwrite", "true")
	_ = mw.WriteField("type", "input")
	if err := mw.Close(); err != nil {
		return "", err
	}
	status, data, _, err := c.call(t, http.MethodPost, "/upload/image", mw.FormDataContentType(), body.Bytes(), 0).do(ctx)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", localError(status, data)
	}
	var v struct {
		Name      string `json:"name"`
		Subfolder string `json:"subfolder"`
	}
	if err := json.Unmarshal(data, &v); err != nil || v.Name == "" {
		return "", tr.Errorf("Unreadable answer from ComfyUI to the upload of a reference.")
	}
	if v.Subfolder != "" {
		return v.Subfolder + "/" + v.Name, nil
	}
	return v.Name, nil
}

// run queues one run of graph, waits for its end and returns its images; when the wait fails
// (ctx ended: timeout, server stop; the server stopped answering; the run failed), the run is
// dropped from ComfyUI's queue and stopped if it is running.
func (c *ComfyUI) run(ctx context.Context, t Target, graph map[string]any) ([]Image, error) {
	id := newPromptID()
	body, err := json.Marshal(map[string]any{"prompt": graph, "client_id": "bfserver", "prompt_id": id})
	if err != nil {
		return nil, err
	}
	status, data, _, err := c.call(t, http.MethodPost, "/prompt", "application/json", body, 0).do(ctx)
	if err != nil {
		if ctx.Err() != nil { // the request may have reached ComfyUI: its run has our id
			c.cancel(ctx, t, id)
		}
		return nil, err
	}
	if status != http.StatusOK {
		return nil, promptError(status, data)
	}
	var queued struct {
		PromptID string `json:"prompt_id"`
	}
	if json.Unmarshal(data, &queued) == nil && queued.PromptID != "" {
		id = queued.PromptID
	}
	entry, err := c.wait(ctx, t, id)
	if err != nil {
		c.cancel(ctx, t, id)
		return nil, err
	}
	return c.outputs(ctx, t, entry)
}

// historyEntry is a run in ComfyUI's history.
type historyEntry struct {
	Outputs map[string]struct {
		Images []struct {
			Filename  string `json:"filename"`
			Subfolder string `json:"subfolder"`
			Type      string `json:"type"`
		} `json:"images"`
	} `json:"outputs"`
	Status *struct {
		StatusStr string              `json:"status_str"`
		Completed bool                `json:"completed"`
		Messages  [][]json.RawMessage `json:"messages"`
	} `json:"status"`
}

// maxPollFailures is the number of reads of a run's state in a row that may fail for a
// transient reason (no answer, an HTTP 5xx of a proxy or of ComfyUI) before the job fails.
const maxPollFailures = 5

// wait reads the history of run id until it is there, then returns it (an error when the run
// failed). Up to maxPollFailures transient failures in a row are tolerated.
func (c *ComfyUI) wait(ctx context.Context, t Target, id string) (historyEntry, error) {
	poll := c.Poll
	if poll <= 0 {
		poll = time.Second
	}
	pause := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
			return nil
		}
	}
	failures := 0
	for {
		status, data, _, err := c.call(t, http.MethodGet, "/history/"+url.PathEscape(id), "", nil, 0).do(ctx)
		var unreachable unreachableError
		transient := (err != nil && errors.As(err, &unreachable)) || (err == nil && status >= 500)
		if transient && failures < maxPollFailures {
			failures++
			if err := pause(); err != nil {
				return historyEntry{}, err
			}
			continue
		}
		if err != nil {
			return historyEntry{}, err
		}
		if status != http.StatusOK {
			return historyEntry{}, localError(status, data)
		}
		failures = 0
		var h map[string]json.RawMessage
		if err := json.Unmarshal(data, &h); err != nil {
			return historyEntry{}, tr.Errorf("Unreadable answer from ComfyUI: %v", err)
		}
		if raw, ok := h[id]; ok {
			var e historyEntry
			if err := json.Unmarshal(raw, &e); err != nil {
				return historyEntry{}, tr.Errorf("Unreadable answer from ComfyUI: %v", err)
			}
			if e.Status != nil && e.Status.StatusStr == "error" {
				return historyEntry{}, runError(e)
			}
			return e, nil
		}
		if err := pause(); err != nil {
			return historyEntry{}, err
		}
	}
}

// runError returns the error of a failed run: its execution_error message (node, exception),
// or an interruption.
func runError(e historyEntry) *ProviderError {
	for _, m := range e.Status.Messages {
		if len(m) != 2 {
			continue
		}
		var kind string
		if json.Unmarshal(m[0], &kind) != nil {
			continue
		}
		switch kind {
		case "execution_error":
			var v struct {
				NodeID    string `json:"node_id"`
				NodeType  string `json:"node_type"`
				Exception string `json:"exception_type"`
				Message   string `json:"exception_message"`
			}
			_ = json.Unmarshal(m[1], &v)
			parts := []string{}
			for _, p := range []string{v.NodeType, v.Exception, v.Message} {
				if p = strings.TrimSpace(p); p != "" {
					parts = append(parts, p)
				}
			}
			return &ProviderError{Msg: tr.M("ComfyUI could not run the workflow: %s", clip(strings.Join(parts, ": ")))}
		case "execution_interrupted":
			return &ProviderError{Msg: tr.N("The run was interrupted on the ComfyUI machine.")}
		}
	}
	return &ProviderError{Msg: tr.N("ComfyUI reports that the run failed, without saying why.")}
}

// promptError returns the error of a refused graph: ComfyUI's message and its first node
// error ("CheckpointLoaderSimple: Value not in list: ckpt_name: …").
func promptError(status int, body []byte) *ProviderError {
	var v struct {
		Error      json.RawMessage `json:"error"`
		NodeErrors map[string]struct {
			ClassType string `json:"class_type"`
			Errors    []struct {
				Message string `json:"message"`
				Details string `json:"details"`
			} `json:"errors"`
		} `json:"node_errors"`
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden || json.Unmarshal(body, &v) != nil {
		return localError(status, body)
	}
	var parts []string
	var e struct {
		Message string `json:"message"`
	}
	var s string
	switch {
	case json.Unmarshal(v.Error, &e) == nil && e.Message != "":
		parts = append(parts, e.Message)
	case json.Unmarshal(v.Error, &s) == nil && s != "":
		parts = append(parts, s)
	}
	ids := make([]string, 0, len(v.NodeErrors))
	for id := range v.NodeErrors {
		ids = append(ids, id)
	}
	sortNodeIDs(ids)
	for _, id := range ids {
		ne := v.NodeErrors[id]
		if len(ne.Errors) == 0 {
			continue
		}
		text := ne.Errors[0].Message
		if d := strings.TrimSpace(ne.Errors[0].Details); d != "" {
			text += ": " + d
		}
		parts = append(parts, ne.ClassType+" (node "+id+"): "+text)
		break
	}
	if len(parts) == 0 {
		return localError(status, body)
	}
	return &ProviderError{Status: status, Msg: tr.M("ComfyUI refused the workflow (HTTP %d): %s", status, clip(strings.Join(parts, " — ")))}
}

// outputs fetches the images of a finished run: those of type "output" (else "temp"), node by
// node in the order of their ids.
func (c *ComfyUI) outputs(ctx context.Context, t Target, e historyEntry) ([]Image, error) {
	ids := make([]string, 0, len(e.Outputs))
	for id := range e.Outputs {
		ids = append(ids, id)
	}
	sortNodeIDs(ids)
	type ref struct{ name, sub, kind string }
	var found []ref
	for _, kind := range []string{"output", "temp"} {
		for _, id := range ids {
			for _, im := range e.Outputs[id].Images {
				if im.Type == kind && im.Filename != "" {
					found = append(found, ref{im.Filename, im.Subfolder, im.Type})
				}
			}
		}
		if len(found) > 0 {
			break
		}
	}
	if len(found) == 0 {
		return nil, tr.Errorf("The workflow ran but returned no image: it needs a SaveImage (or PreviewImage) node.")
	}
	found = found[:min(len(found), maxImagesPerRun)]
	var out []Image
	for _, f := range found {
		q := url.Values{"filename": {f.name}, "subfolder": {f.sub}, "type": {f.kind}}
		status, data, ctype, err := c.call(t, http.MethodGet, "/view?"+q.Encode(), "", nil, maxLocalImage).do(ctx)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, tr.Errorf("The image %s could not be fetched from ComfyUI (HTTP %d).", f.name, status)
		}
		out = append(out, Image{Data: data, ContentType: ctype})
	}
	return out, nil
}

// cancel drops run id from ComfyUI's queue, then stops it if it is the run in progress, best
// effort, within its own short bound (ctx may have ended). The queue is read first: an older
// ComfyUI ignores the prompt_id of /interrupt and stops whatever runs, maybe a render of the
// operator's own.
func (c *ComfyUI) cancel(ctx context.Context, t Target, id string) {
	cctx, stop := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
	defer stop()
	if body, err := json.Marshal(map[string]any{"delete": []string{id}}); err == nil {
		_, _, _, _ = c.call(t, http.MethodPost, "/queue", "application/json", body, 0).do(cctx)
	}
	status, data, _, err := c.call(t, http.MethodGet, "/queue", "", nil, 0).do(cctx)
	if err != nil || status != http.StatusOK || !runningNow(data, id) {
		return
	}
	if body, err := json.Marshal(map[string]any{"prompt_id": id}); err == nil {
		_, _, _, _ = c.call(t, http.MethodPost, "/interrupt", "application/json", body, 0).do(cctx)
	}
}

// runningNow reports whether run id is in the queue_running of a GET /queue answer: a list of
// items [number, prompt_id, prompt, extra_data, outputs].
func runningNow(data []byte, id string) bool {
	var q struct {
		Running [][]json.RawMessage `json:"queue_running"`
	}
	if json.Unmarshal(data, &q) != nil {
		return false
	}
	for _, item := range q.Running {
		var pid string
		if len(item) > 1 && json.Unmarshal(item[1], &pid) == nil && pid == id {
			return true
		}
	}
	return false
}

// maxCheckedNodes bounds the node types asked about in a check.
const maxCheckedNodes = 200

// CheckServer asks ComfyUI its version, then whether it knows each node type of the workflows
// of the models (free).
func (c *ComfyUI) CheckServer(ctx context.Context, t Target, models []ModelTarget) ServerCheck {
	out := ServerCheck{}
	status, data, _, err := c.call(t, http.MethodGet, "/system_stats", "", nil, 0).do(ctx)
	if err != nil {
		out.Err = err
		return out
	}
	if status != http.StatusOK {
		out.Err = localError(status, data)
		return out
	}
	var stats struct {
		System struct {
			Version string `json:"comfyui_version"`
		} `json:"system"`
	}
	if err := json.Unmarshal(data, &stats); err != nil {
		out.Err = tr.Errorf("Unreadable answer from ComfyUI: %v", err)
		return out
	}
	out.OK, out.Version = true, stats.System.Version
	known := map[string]bool{}
	asked := 0
	for _, m := range models {
		if m.Workflow == nil {
			out.NoWorkflow = append(out.NoWorkflow, m.Model.Endpoint)
			continue
		}
		for _, node := range m.Workflow.Info.Nodes {
			ok, seen := known[node]
			if !seen {
				if asked >= maxCheckedNodes {
					break
				}
				asked++
				status, data, _, err := c.call(t, http.MethodGet, "/object_info/"+url.PathEscape(node), "", nil, 0).do(ctx)
				if err != nil {
					out.Err = err
					return out
				}
				var info map[string]json.RawMessage
				ok = status == http.StatusOK && json.Unmarshal(data, &info) == nil && len(info) > 0
				known[node] = ok
			}
			if !ok {
				if line := m.Workflow.ID + ": " + node; !slices.Contains(out.Missing, line) {
					out.Missing = append(out.Missing, line)
				}
			}
		}
	}
	return out
}
