package imagegen

// The ComfyUI workflows of the local image servers (batch IG5, docs/web/imagegen.md § "Local
// servers"): a list, a form that adds one (a JSON file in ComfyUI's API format, or a pasted
// text), the page of one (its placeholders, its node types, the models that use it), its
// replacement and its deletion, refused while a model uses it. Same rights as the settings:
// owner, sensitive mode.

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	ig "bfserver/internal/imagegen"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// maxWorkflowForm bounds the body of a workflow form: a file and a pasted text, each up to
// ig.MaxWorkflowBytes.
const maxWorkflowForm = 2*ig.MaxWorkflowBytes + 1<<20

func (m *module) mountWorkflows(mux *webadmin.Mux) {
	page := func(h webadmin.HandlerFunc) webadmin.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
			if mux.Reauth(w, r, c) { // the pages only in sensitive mode: their writes need it
				h(w, r, c)
			}
		}
	}
	mux.Page(path+"/workflows", adminauth.PermImageGen, page(m.workflows))
	mux.Upload(path+"/workflows", adminauth.PermImageGen, maxWorkflowForm, true, m.addWorkflow)
	mux.Page(path+"/workflows/{id}", adminauth.PermImageGen, page(m.workflowPage))
	mux.Page(path+"/workflows/{id}/json", adminauth.PermImageGen, page(m.workflowJSON))
	mux.Upload(path+"/workflows/{id}", adminauth.PermImageGen, maxWorkflowForm, true, m.replaceWorkflow)
	mux.Sensitive(path+"/workflows/{id}/delete", adminauth.PermImageGen, m.deleteWorkflow)
}

// workflowLine is a workflow, ready to show.
type workflowLine struct {
	ID, Label, Op, Href string
	Cutout              bool
	// Refs: the references a job gives it ("none", "1 to 3"); Placeholders: those found;
	// KiB: its size; Models: the ids of the models that use it.
	Refs, Placeholders, KiB string
	OwnSize                 bool
	// NoSeed: a generation workflow without {{seed}} (one image per job); Problem: why its
	// stored JSON is no longer accepted (it is not run).
	NoSeed    bool
	Problem   string
	NodeCount int
	Models    []string
}

// workflowForm is the form of a workflow: its values as typed (the JSON only when it comes
// back with an error).
type workflowForm struct {
	ID, Label, Op, JSON string
	Ops                 []option
}

type workflowsView struct {
	List   []workflowLine
	Form   workflowForm
	Errors map[string]string
	Max    int
	Full   bool
	MaxMiB int
}

type workflowView struct {
	W        workflowLine
	Nodes    []string
	Created  int64
	Updated  int64
	JSONHref string
	Form     workflowForm
	Errors   map[string]string
	MaxMiB   int
}

// workflowDone are the notices of ?done=.
var workflowDone = map[string]i18n.Msg{
	"added":    tr.N("Workflow added. A model of the ComfyUI family runs it when its endpoint is the workflow's id."),
	"replaced": tr.N("Workflow replaced: the next jobs run the new version."),
	"deleted":  tr.N("Workflow deleted."),
}

// opOptions returns the operations of a workflow, sel selected.
func opOptions(c *webadmin.Ctx, sel string) []option {
	return []option{{Value: ig.OpGenerate, Label: c.T("Generation (text and references)"), Selected: sel != ig.OpCutout},
		{Value: ig.OpCutout, Label: c.T("Background removal (one image)"), Selected: sel == ig.OpCutout}}
}

// refsLabel describes the references a workflow takes.
func refsLabel(c *webadmin.Ctx, w ig.Workflow) string {
	switch n := w.Info.Images; {
	case n == 0:
		return c.T("none (text only)")
	case n == 1:
		return "1"
	default:
		return c.T("1 to %d", n)
	}
}

func workflowLineOf(c *webadmin.Ctx, st ig.Settings, w ig.Workflow) workflowLine {
	l := workflowLine{ID: w.ID, Label: w.Label, Op: c.Text(opLabels[w.Op]), Href: path + "/workflows/" + w.ID,
		Cutout: w.Op == ig.OpCutout, Refs: refsLabel(c, w), Placeholders: strings.Join(w.Info.Placeholders(), " "),
		KiB: strconv.FormatFloat(float64(len(w.JSON))/1024, 'f', 1, 64), OwnSize: !w.Info.Size, NodeCount: w.Info.NodeCount,
		NoSeed: w.Op == ig.OpGenerate && !w.Info.Seed}
	if w.Problem != nil {
		l.Problem = c.Localize(w.Problem)
	}
	if c.Lang == "fr" {
		l.KiB = strings.Replace(l.KiB, ".", ",", 1)
	}
	for _, md := range st.ModelsUsing(w.ID) {
		l.Models = append(l.Models, md.ID)
	}
	return l
}

func (m *module) workflows(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.renderWorkflows(w, r, c, http.StatusOK, workflowForm{Op: ig.OpGenerate}, nil, "")
}

func (m *module) renderWorkflows(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f workflowForm,
	errs map[string]string, problem string) {
	ctx := r.Context()
	st, err := m.s.Store().Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	list, err := m.s.Workflows(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := workflowsView{Errors: errs, Max: ig.MaxWorkflows, Full: len(list) >= ig.MaxWorkflows, MaxMiB: ig.MaxWorkflowBytes >> 20}
	for _, wf := range list {
		v.List = append(v.List, workflowLineOf(c, st, wf))
	}
	f.Ops = opOptions(c, f.Op)
	v.Form = f
	p := m.mux.NewPage(r, c, c.T("ComfyUI workflows"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("ComfyUI workflows")})
	p.Path = path
	p.Lead = c.T("The recipes your own image server follows.")
	webadmin.NoGuide(p)
	p.Problem = problem
	if msg, ok := workflowDone[r.URL.Query().Get("done")]; ok && status == http.StatusOK {
		p.Notice = c.Text(msg)
	}
	p.Data = v
	m.mux.Render(w, r, status, "imagegen/workflows", p)
}

// readWorkflow reads a submitted workflow form: an uploaded file wins over the pasted text.
func readWorkflow(r *http.Request) (ig.WorkflowInput, workflowForm, error) {
	if r.MultipartForm == nil {
		if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			return ig.WorkflowInput{}, workflowForm{}, err
		}
	}
	in := ig.WorkflowInput{ID: r.PostFormValue("wf_id"), Label: r.PostFormValue("wf_label"), Op: r.PostFormValue("wf_op"),
		JSON: []byte(r.PostFormValue("wf_json"))}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["wf_file"] {
			if fh.Size == 0 {
				continue
			}
			f, err := fh.Open()
			if err != nil {
				return in, workflowForm{}, err
			}
			data, err := io.ReadAll(io.LimitReader(f, ig.MaxWorkflowBytes+1))
			_ = f.Close()
			if err != nil {
				return in, workflowForm{}, err
			}
			in.JSON = data
			break
		}
	}
	f := workflowForm{ID: in.ID, Label: in.Label, Op: in.Op}
	if len(in.JSON) <= ig.MaxWorkflowBytes {
		f.JSON = string(in.JSON)
	}
	return in, f, nil
}

// fieldErrors returns the rejected fields of a form, by field.
func fieldErrors(c *webadmin.Ctx, ve *ig.ValidationError) map[string]string {
	errs := map[string]string{}
	for _, f := range ve.Fields {
		if _, seen := errs[f.Field]; !seen {
			errs[f.Field] = c.Text(f.Msg)
		}
	}
	return errs
}

// auditWorkflow is what the audit log records of a workflow: never its JSON, its digest.
func auditWorkflow(w ig.Workflow) map[string]any {
	return map[string]any{"label": w.Label, "op": w.Op, "references": w.Info.Images, "placeholders": w.Info.Placeholders(),
		"sha256": w.SHA256(), "bytes": len(w.JSON)}
}

func (m *module) addWorkflow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	in, f, err := readWorkflow(r)
	if err != nil {
		m.renderWorkflows(w, r, c, http.StatusBadRequest, f, nil, c.T("Unreadable form."))
		return
	}
	_, after, err := m.s.SaveWorkflow(r.Context(), c.Account.ID, in, true)
	var ve *ig.ValidationError
	switch {
	case errors.As(err, &ve):
		m.renderWorkflows(w, r, c, http.StatusUnprocessableEntity, f, fieldErrors(c, ve), "")
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "imagegen.workflow.create",
		TargetKind: "imagegen_workflow", TargetID: after.ID,
		Summary: i18n.Encode(tr.M("ComfyUI workflow %s added", after.ID)), After: auditWorkflow(after)})
	http.Redirect(w, r, path+"/workflows?done=added", http.StatusSeeOther)
}

// workflowOf returns the workflow of the request's id; false: answered (404 or failure).
func (m *module) workflowOf(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (ig.Workflow, bool) {
	wf, err := m.s.Store().Workflow(r.Context(), r.PathValue("id"))
	if errors.Is(err, ig.ErrNotFound) {
		http.NotFound(w, r)
		return ig.Workflow{}, false
	}
	if err != nil {
		m.fail(w, r, c, err)
		return ig.Workflow{}, false
	}
	return wf, true
}

func (m *module) workflowPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	wf, ok := m.workflowOf(w, r, c)
	if !ok {
		return
	}
	m.renderWorkflow(w, r, c, http.StatusOK, wf, workflowForm{Label: wf.Label, Op: wf.Op}, nil, "")
}

func (m *module) renderWorkflow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, wf ig.Workflow,
	f workflowForm, errs map[string]string, problem string) {
	st, err := m.s.Store().Settings(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	f.ID, f.Ops = wf.ID, opOptions(c, f.Op)
	v := workflowView{W: workflowLineOf(c, st, wf), Nodes: slices.Clone(wf.Info.Nodes), Created: wf.CreatedAt,
		Updated: wf.UpdatedAt, JSONHref: path + "/workflows/" + wf.ID + "/json", Form: f, Errors: errs,
		MaxMiB: ig.MaxWorkflowBytes >> 20}
	p := m.mux.NewPage(r, c, c.T("Workflow %s", wf.ID), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("ComfyUI workflows"), Href: path + "/workflows"}, web.Crumb{Label: wf.ID})
	p.Lead = c.T("What this recipe of ComfyUI contains, and which places the server fills in.")
	p.Path = path
	webadmin.NoGuide(p)
	p.Problem = problem
	p.Data = v
	m.mux.Render(w, r, status, "imagegen/workflow", p)
}

// workflowJSON serves the JSON of a workflow, as a download.
func (m *module) workflowJSON(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	wf, ok := m.workflowOf(w, r, c)
	if !ok {
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `attachment; filename="`+wf.ID+`.json"`)
	_, _ = io.WriteString(w, wf.JSON)
}

func (m *module) replaceWorkflow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	wf, ok := m.workflowOf(w, r, c)
	if !ok {
		return
	}
	in, f, err := readWorkflow(r)
	if err != nil {
		m.renderWorkflow(w, r, c, http.StatusBadRequest, wf, workflowForm{Label: wf.Label, Op: wf.Op}, nil, c.T("Unreadable form."))
		return
	}
	in.ID = wf.ID
	if strings.TrimSpace(string(in.JSON)) == "" { // label or operation only: the JSON kept
		in.JSON = []byte(wf.JSON)
	}
	before, after, err := m.s.SaveWorkflow(r.Context(), c.Account.ID, in, false)
	var ve *ig.ValidationError
	switch {
	case errors.As(err, &ve):
		m.renderWorkflow(w, r, c, http.StatusUnprocessableEntity, wf, f, fieldErrors(c, ve), "")
		return
	case errors.Is(err, ig.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "imagegen.workflow.update",
		TargetKind: "imagegen_workflow", TargetID: after.ID,
		Summary: i18n.Encode(tr.M("ComfyUI workflow %s replaced", after.ID)), Before: auditWorkflow(before),
		After: auditWorkflow(after)})
	m.s.Kick()
	http.Redirect(w, r, path+"/workflows?done=replaced", http.StatusSeeOther)
}

func (m *module) deleteWorkflow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	wf, ok := m.workflowOf(w, r, c)
	if !ok {
		return
	}
	before, err := m.s.DeleteWorkflow(r.Context(), wf.ID)
	switch {
	case errors.Is(err, ig.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil && isRefusal(err):
		m.renderWorkflow(w, r, c, http.StatusUnprocessableEntity, wf, workflowForm{Label: wf.Label, Op: wf.Op}, nil, c.Localize(err))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "imagegen.workflow.delete",
		TargetKind: "imagegen_workflow", TargetID: before.ID,
		Summary: i18n.Encode(tr.M("ComfyUI workflow %s deleted", before.ID)), Before: auditWorkflow(before)})
	http.Redirect(w, r, path+"/workflows?done=deleted", http.StatusSeeOther)
}
