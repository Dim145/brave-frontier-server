package imagegen

// ComfyUI workflows (batch IG5, table imagegen_workflows): a graph in ComfyUI's API format,
// exported by the owner (File › Export (API)) and uploaded on the Workflows page. A model of a
// ComfyUI family names one by its id (its endpoint).
//
// The API format is an object of node id -> {"class_type": "KSampler", "inputs": {…}, "_meta":
// {…}}; an input linked to another node is ["4", 0]. The server fills placeholders, JSON
// strings of the inputs:
//
//	"{{prompt}}"               the job's text; also inside a longer text ("anime style, {{prompt}}")
//	"{{seed}}"                 a random seed per image (an integer below 2^48)
//	"{{width}}", "{{height}}"  the size chosen in the form (integers; both or neither: without
//	                           them, the workflow's own size applies)
//	"{{image1}}"…"{{image8}}"  the file names of the references uploaded to ComfyUI, in their
//	                           order; with fewer references, the last one fills the others
//
// A generation workflow needs {{prompt}}; a background removal one takes {{image1}} (and
// {{seed}}), nothing else. The images go from 1 without a gap.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/i18n"
)

// Limits of the workflows.
const (
	MaxWorkflows     = 20
	MaxWorkflowBytes = 1 << 20
	// maxWorkflowImages is the last image placeholder ({{image8}}).
	maxWorkflowImages = 8
)

// Workflow is a stored ComfyUI workflow.
type Workflow struct {
	ID, Label string
	// Op is what it does: OpGenerate or OpCutout.
	Op string
	// JSON is the workflow as uploaded (API format).
	JSON      string
	CreatedAt int64
	UpdatedAt int64
	UpdatedBy int64
	// Info is what the server read from it; Problem: why its stored JSON no longer passes
	// ParseWorkflow (nil: it does). A workflow with a problem is never run.
	Info    WorkflowInfo
	Problem error
}

// SHA256 returns the digest of the workflow's JSON (the audit records it, not the JSON).
func (w Workflow) SHA256() string {
	sum := sha256.Sum256([]byte(w.JSON))
	return hex.EncodeToString(sum[:])
}

// WorkflowInfo is what a workflow holds: its placeholders and its node types.
type WorkflowInfo struct {
	// Images: {{image1}} to {{imageN}}; 0: the workflow takes no reference.
	Images int
	// Prompt, Seed: {{prompt}} and {{seed}} are used; Size: {{width}} and {{height}}.
	Prompt, Seed, Size bool
	// Nodes are its node types (class_type), sorted, once each.
	Nodes []string
	// NodeCount is the number of its nodes.
	NodeCount int
}

// Placeholders lists the placeholders found, in the order of the documentation.
func (i WorkflowInfo) Placeholders() []string {
	var out []string
	if i.Prompt {
		out = append(out, "{{prompt}}")
	}
	if i.Seed {
		out = append(out, "{{seed}}")
	}
	if i.Size {
		out = append(out, "{{width}}", "{{height}}")
	}
	for n := 1; n <= i.Images; n++ {
		out = append(out, "{{image"+strconv.Itoa(n)+"}}")
	}
	return out
}

// placeholderRe finds a placeholder in a string; wholeRe: a string that is one placeholder.
var (
	placeholderRe = regexp.MustCompile(`\{\{([A-Za-z0-9_]+)\}\}`)
	wholeRe       = regexp.MustCompile(`^\{\{([A-Za-z0-9_]+)\}\}$`)
)

// imageIndex returns n for "image<n>" (1 to 8), 0 otherwise.
func imageIndex(name string) int {
	rest, ok := strings.CutPrefix(name, "image")
	if !ok || rest == "" || rest[0] == '0' {
		return 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 || n > maxWorkflowImages {
		return 0
	}
	return n
}

// apiNode is a node of the API format.
type apiNode struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
}

// walkStrings calls fn on every string of v (the inputs of a node: values, lists, objects).
func walkStrings(v any, fn func(string)) {
	switch x := v.(type) {
	case string:
		fn(x)
	case []any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	case map[string]any:
		for _, e := range x {
			walkStrings(e, fn)
		}
	}
}

// ParseWorkflow reads a workflow in ComfyUI's API format for the operation op and returns its
// placeholders and node types, or why it is refused (an *i18n.Error).
func ParseWorkflow(op string, data []byte) (WorkflowInfo, error) {
	if len(data) > MaxWorkflowBytes {
		return WorkflowInfo{}, tr.Errorf("The workflow is larger than %d MiB.", MaxWorkflowBytes>>20)
	}
	if op != OpGenerate && op != OpCutout {
		return WorkflowInfo{}, tr.Errorf("Choose what the workflow does: generation or background removal.")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(data), &top); err != nil {
		return WorkflowInfo{}, tr.Errorf("This is not a ComfyUI workflow in JSON: %v", err)
	}
	if _, nodes := top["nodes"]; nodes {
		if _, links := top["links"]; links {
			return WorkflowInfo{}, tr.Errorf("This is the editor format: export the workflow with File › Export (API).")
		}
	}
	if len(top) == 0 {
		return WorkflowInfo{}, tr.Errorf("The workflow has no node.")
	}
	ids := make([]string, 0, len(top))
	for id := range top {
		ids = append(ids, id)
	}
	sortNodeIDs(ids)
	info := WorkflowInfo{NodeCount: len(ids)}
	images := map[int]bool{}
	var problem error
	width, height := false, false
	for _, id := range ids {
		var n apiNode
		if err := json.Unmarshal(top[id], &n); err != nil || strings.TrimSpace(n.ClassType) == "" || n.Inputs == nil {
			return WorkflowInfo{}, tr.Errorf("Node %s has no class_type or no inputs: this is not the API format (File › Export (API)).", id)
		}
		if !slices.Contains(info.Nodes, n.ClassType) {
			info.Nodes = append(info.Nodes, n.ClassType)
		}
		walkStrings(n.Inputs, func(s string) {
			if problem != nil || !strings.Contains(s, "{{") {
				return
			}
			whole := wholeRe.FindStringSubmatch(s)
			for _, m := range placeholderRe.FindAllStringSubmatch(s, -1) {
				name := m[1]
				switch {
				case name == "prompt":
					info.Prompt = true
					continue
				case name == "seed", name == "width", name == "height", imageIndex(name) > 0:
				default:
					problem = tr.Errorf("Unknown placeholder {{%s}} (node %s): the placeholders are {{prompt}}, {{seed}}, {{width}}, {{height}} and {{image1}} to {{image8}}.", name, id)
					return
				}
				if whole == nil {
					problem = tr.Errorf("{{%s}} must be the whole value of an input (node %s).", name, id)
					return
				}
				switch name {
				case "seed":
					info.Seed = true
				case "width":
					width = true
				case "height":
					height = true
				default:
					images[imageIndex(name)] = true
				}
			}
		})
		if problem != nil {
			return WorkflowInfo{}, problem
		}
	}
	slices.Sort(info.Nodes)
	if width != height {
		return WorkflowInfo{}, tr.Errorf("Give both {{width}} and {{height}}, or neither (the workflow's own size then applies).")
	}
	info.Size = width
	info.Images = len(images)
	for n := 1; n <= len(images); n++ {
		if !images[n] {
			return WorkflowInfo{}, tr.Errorf("The image placeholders go from {{image1}} without a gap: {{image%d}} is missing.", n)
		}
	}
	switch op {
	case OpGenerate:
		if !info.Prompt {
			return WorkflowInfo{}, tr.Errorf("A generation workflow needs {{prompt}} in a text input.")
		}
	case OpCutout:
		if info.Images != 1 || info.Prompt || info.Size {
			return WorkflowInfo{}, tr.Errorf("A background removal workflow takes {{image1}} (and {{seed}} if it wants one): no {{prompt}}, no size, no other image.")
		}
	}
	return info, nil
}

// sortNodeIDs sorts node ids in numeric order ("2" before "10"), the others after, by text.
func sortNodeIDs(ids []string) {
	slices.SortFunc(ids, func(a, b string) int {
		na, ea := strconv.Atoi(a)
		nb, eb := strconv.Atoi(b)
		switch {
		case ea == nil && eb == nil:
			return na - nb
		case ea == nil:
			return -1
		case eb == nil:
			return 1
		}
		return strings.Compare(a, b)
	})
}

// Build returns the graph of one run: the placeholders filled with the text, the seed, the
// size and the names of the uploaded references.
func (w *Workflow) Build(prompt string, seed int64, size Size, images []string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(w.JSON))
	dec.UseNumber() // the workflow's own numbers kept as written
	var graph map[string]any
	if err := dec.Decode(&graph); err != nil {
		return nil, tr.Errorf("The workflow %s cannot be read: %v", w.ID, err)
	}
	if w.Info.Images > 0 && len(images) == 0 {
		return nil, tr.Errorf("The workflow %s needs at least one reference image.", w.ID)
	}
	var missing bool // an image placeholder without any reference (Info out of step)
	fill := func(s string) any {
		if !strings.Contains(s, "{{") {
			return s
		}
		if m := wholeRe.FindStringSubmatch(s); m != nil {
			switch name := m[1]; {
			case name == "prompt":
				return prompt
			case name == "seed":
				return seed
			case name == "width":
				return size.W
			case name == "height":
				return size.H
			case imageIndex(name) > 0:
				if len(images) == 0 {
					missing = true
					return s
				}
				return images[min(imageIndex(name), len(images))-1]
			}
		}
		return strings.ReplaceAll(s, "{{prompt}}", prompt)
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return fill(x)
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		}
		return v
	}
	for _, node := range graph {
		if n, ok := node.(map[string]any); ok {
			if in, ok := n["inputs"]; ok {
				n["inputs"] = walk(in)
			}
		}
	}
	if missing {
		return nil, tr.Errorf("The workflow %s needs at least one reference image.", w.ID)
	}
	return graph, nil
}

// ---- Store ----------------------------------------------------------------------------------

const workflowColumns = "id, label, op, workflow, created_at, updated_at, updated_by"

func readWorkflow(r interface {
	Int64(string) int64
	String(string) string
}) Workflow {
	w := Workflow{ID: r.String("id"), Label: r.String("label"), Op: r.String("op"), JSON: r.String("workflow"),
		CreatedAt: r.Int64("created_at"), UpdatedAt: r.Int64("updated_at"), UpdatedBy: r.Int64("updated_by")}
	w.Info, w.Problem = ParseWorkflow(w.Op, []byte(w.JSON))
	return w
}

// Workflows returns the stored workflows, by id.
func (s *Store) Workflows(ctx context.Context) ([]Workflow, error) {
	res, err := s.db.Exec(ctx, "SELECT "+workflowColumns+" FROM imagegen_workflows ORDER BY id;")
	if err != nil {
		return nil, err
	}
	var out []Workflow
	for _, r := range res.Rows() {
		out = append(out, readWorkflow(r))
	}
	return out, nil
}

// Workflow returns the workflow of this id (ErrNotFound).
func (s *Store) Workflow(ctx context.Context, id string) (Workflow, error) {
	res, err := s.db.Exec(ctx, "SELECT "+workflowColumns+" FROM imagegen_workflows WHERE id = $1;", id)
	if err != nil {
		return Workflow{}, err
	}
	if res.Empty() {
		return Workflow{}, ErrNotFound
	}
	return readWorkflow(res.At(0)), nil
}

// WorkflowInput is a submitted workflow form: the id of a new one, its label, what it does, its
// JSON (an uploaded file or a pasted text).
type WorkflowInput struct {
	ID, Label, Op string
	JSON          []byte
}

// workflowsUsing returns the models of st that run workflow id.
func workflowsUsing(st Settings, id string) []Model {
	var out []Model
	for _, m := range st.Models {
		if m.Provider == KindComfyUI && m.Endpoint == id {
			out = append(out, m)
		}
	}
	return out
}

// ModelsUsing returns the models of st that run workflow id.
func (st Settings) ModelsUsing(workflow string) []Model { return workflowsUsing(st, workflow) }

// saveWorkflow validates and writes a workflow: a new one (create) or a replacement of id.
func (s *Store) saveWorkflow(ctx context.Context, actor int64, in WorkflowInput, create bool) (Workflow, Workflow, error) {
	ve := &ValidationError{}
	w := Workflow{ID: strings.TrimSpace(in.ID), Label: strings.TrimSpace(in.Label), Op: in.Op, JSON: string(bytes.TrimSpace(in.JSON))}
	var before Workflow
	list, err := s.Workflows(ctx)
	if err != nil {
		return Workflow{}, Workflow{}, err
	}
	if create {
		switch {
		case !modelIDRe.MatchString(w.ID):
			ve.add("wf_id", tr.N("The id is 1 to 40 lower-case letters, digits and hyphens."))
		case slices.ContainsFunc(list, func(x Workflow) bool { return x.ID == w.ID }):
			ve.add("wf_id", tr.N("Another workflow has this id."))
		case len(list) >= MaxWorkflows:
			ve.add("wf_id", tr.M("At most %d workflows.", MaxWorkflows))
		}
	} else {
		i := slices.IndexFunc(list, func(x Workflow) bool { return x.ID == w.ID })
		if i < 0 {
			return Workflow{}, Workflow{}, ErrNotFound
		}
		before = list[i]
	}
	if n := utf8.RuneCountInString(w.Label); n < 1 || n > maxLabelRunes {
		ve.add("wf_label", tr.N("The label is 1 to 60 characters."))
	}
	if w.Op != OpGenerate && w.Op != OpCutout {
		ve.add("wf_op", tr.N("Choose what the workflow does: generation or background removal."))
	} else if !create && w.Op != before.Op {
		st, err := s.Settings(ctx)
		if err != nil {
			return Workflow{}, Workflow{}, err
		}
		if used := workflowsUsing(st, w.ID); len(used) > 0 {
			ve.add("wf_op", tr.M("Models use this workflow (%s): what it does cannot change.", modelIDs(used)))
		}
	}
	switch {
	case w.JSON == "":
		ve.add("wf_json", tr.N("Upload the workflow's JSON file, or paste it."))
	case w.Op == OpGenerate || w.Op == OpCutout:
		info, err := ParseWorkflow(w.Op, []byte(w.JSON))
		if err != nil {
			ve.add("wf_json", msgOf(err))
		}
		w.Info = info
	}
	if err := ve.orNil(); err != nil {
		return Workflow{}, Workflow{}, err
	}
	now := s.now().Unix()
	w.UpdatedAt, w.UpdatedBy = now, actor
	if create {
		w.CreatedAt = now
		if _, err := s.db.Exec(ctx, "INSERT INTO imagegen_workflows ("+workflowColumns+") VALUES ($1, $2, $3, $4, $5, $6, $7);",
			w.ID, w.Label, w.Op, w.JSON, w.CreatedAt, w.UpdatedAt, w.UpdatedBy); err != nil {
			return Workflow{}, Workflow{}, err
		}
		return Workflow{}, w, nil
	}
	w.CreatedAt = before.CreatedAt
	if _, err := s.db.Exec(ctx, "UPDATE imagegen_workflows SET label = $1, op = $2, workflow = $3, updated_at = $4, updated_by = $5"+
		" WHERE id = $6;", w.Label, w.Op, w.JSON, w.UpdatedAt, w.UpdatedBy, w.ID); err != nil {
		return Workflow{}, Workflow{}, err
	}
	return before, w, nil
}

// deleteWorkflow deletes workflow id, refused while a model uses it; it returns the workflow as
// it was.
func (s *Store) deleteWorkflow(ctx context.Context, id string) (Workflow, error) {
	w, err := s.Workflow(ctx, id)
	if err != nil {
		return Workflow{}, err
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return Workflow{}, err
	}
	if used := workflowsUsing(st, id); len(used) > 0 {
		return w, tr.Errorf("Models use this workflow (%s): remove them or point them to another workflow first.", modelIDs(used))
	}
	if _, err := s.db.Exec(ctx, "DELETE FROM imagegen_workflows WHERE id = $1;", id); err != nil {
		return Workflow{}, err
	}
	return w, nil
}

// msgOf returns the message of an error of ParseWorkflow.
func msgOf(err error) i18n.Msg {
	var ie *i18n.Error
	if errors.As(err, &ie) {
		return ie.Msg
	}
	return tr.N("This is not a ComfyUI workflow in the API format.")
}

// modelIDs returns the ids of models, separated by commas.
func modelIDs(list []Model) string {
	ids := make([]string, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	return strings.Join(ids, ", ")
}
