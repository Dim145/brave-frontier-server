// Package imagegen is the "Image generation" module of the web admin (docs/web/imagegen.md):
// the state of the AI image generation of the workshop (key, models, the month's spending
// against the cap, the latest jobs and their candidates), its settings, and a trial form that
// sends a job. The module exists only with BF_IMAGEGEN=true (cmd/bfserver/web_imagegen.go).
//
//	GET  /imagegen[?draft=<id>]         state, spending, latest jobs (of a workshop draft) (configuration)
//	GET  /imagegen/settings             the settings form (imagegen: owner, sensitive mode)
//	POST /imagegen/settings             save (owner, sensitive mode)
//	POST /imagegen/check                ask the provider whether the key is accepted (owner, sensitive mode)
//	GET  /imagegen/generate             the form; ?draft=<id>&slot=<path>: bound to a workshop draft's slot (workshop.generate)
//	POST /imagegen/generate             send a job (workshop.generate; references uploaded)
//	GET  /imagegen/jobs/{id}            a job and its candidates (configuration)
//	GET  /imagegen/jobs/{id}/state      its state, JSON, for the page's script (configuration)
//	POST /imagegen/jobs/{id}/delete     delete its candidates (workshop.generate)
//	POST /imagegen/jobs/{id}/cutout     remove the background of one of its candidates: a new job (workshop.generate)
//	POST /imagegen/jobs/{id}/use        put one of its candidates into its draft's slot (content.write)
//	GET  /imagegen/files/{name}         a candidate or its thumbnail, <sha256>[.thumb].png (configuration)
//	GET  /imagegen/imagegen.js          the script of the job page and of the form
//
// Audited: imagegen.settings.update (the columns that changed; the key only by name),
// workshop.imagegen.generate (job, model, endpoint, images, estimated cost, reference digests,
// draft and slot), workshop.imagegen.cutout (the background removal job, its source),
// workshop.imagegen.use (job, candidate, draft, slot, the fitted file's digest; the workshop
// writes its own workshop.file.upload) and workshop.imagegen.delete (job, deleted digests).
package imagegen

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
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
	"bfserver/internal/workshop"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed imagegen.js
var pageJS []byte

// catalogFR is the French catalog of the module's texts (templates and Go): English text ->
// French text.
//
//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the module: also the namespace of its templates.
var tr = i18n.Domain("imagegen")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *ig.Service
	Log     *slog.Logger
	// Drafts returns the workshop, for the jobs bound to a draft (batches IG3 and IG6); nil, or
	// a nil result: no workshop (BF_BALANCE_ROOT empty).
	Drafts func() Drafts
}

type module struct {
	cfg   Config
	s     *ig.Service
	mux   *webadmin.Mux
	jsURL string
}

const (
	path    = "/imagegen"
	perPage = 20
)

// Module is the "Image generation" module, registered by cmd/bfserver/web_imagegen.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, s: cfg.Service}
	if m.cfg.Log == nil {
		m.cfg.Log = slog.Default()
	}
	sum := sha256.Sum256(pageJS)
	m.jsURL = path + "/imagegen.js?v=" + hex.EncodeToString(sum[:4])
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/imagegen/templates"); err != nil {
			panic("imagegen module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "imagegen", Group: webadmin.GroupSystem, Label: tr.N("Image generation"), Icon: "sparkles",
		Path: path, Order: 36, Perm: adminauth.PermConfig, Mount: m.mount, Domain: tr}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermConfig, m.index)
	mux.Page(path+"/settings", adminauth.PermImageGen, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if mux.Reauth(w, r, c) { // the form only in sensitive mode: its save needs it
			m.settingsForm(w, r, c)
		}
	})
	mux.Sensitive(path+"/settings", adminauth.PermImageGen, m.save)
	mux.Sensitive(path+"/check", adminauth.PermImageGen, m.check)
	mux.Page(path+"/generate", adminauth.PermWorkshopGenerate, m.generateForm)
	mux.Upload(path+"/generate", adminauth.PermWorkshopGenerate, ig.MaxRequestBytes, false, m.generate)
	mux.Page(path+"/jobs/{id}", adminauth.PermConfig, m.job)
	mux.Page(path+"/jobs/{id}/state", adminauth.PermConfig, m.jobState)
	mux.Action(path+"/jobs/{id}/delete", adminauth.PermWorkshopGenerate, m.deleteJob)
	mux.Action(path+"/jobs/{id}/cutout", adminauth.PermWorkshopGenerate, m.cutout)
	mux.Action(path+"/jobs/{id}/use", adminauth.PermContentWrite, m.use)
	mux.Page(path+"/files/{name}", adminauth.PermConfig, m.file)
	mux.Page(path+"/imagegen.js", adminauth.PermConfig, m.script)
}

func (m *module) script(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(pageJS)
}

// ---- Shared views ---------------------------------------------------------------------------

// option is a choice of a select.
type option struct {
	Value, Label string
	Selected     bool
}

type pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

// usd writes an amount in the language of the request.
func usd(c *webadmin.Ctx, micros int64) string { return ig.FormatUSD(micros, c.Lang) }

// stateLabels are the job states as shown.
var stateLabels = map[string]i18n.Msg{
	ig.StateQueued:  tr.N("queued"),
	ig.StateRunning: tr.N("running"),
	ig.StateDone:    tr.N("done"),
	ig.StateError:   tr.N("failed"),
}

var statePills = map[string]string{ig.StateQueued: "info", ig.StateRunning: "info", ig.StateDone: "ok", ig.StateError: "err"}

// jobView is a job, ready to show.
type jobView struct {
	ID          int64
	Href        string
	CreatedAt   int64
	FinishedAt  int64
	By          string
	Model       string
	Endpoint    string
	Provider    string
	State       string
	Pill        string
	Running     bool
	Prompt      string
	Short       string
	Params      string
	Images      int
	Cost        string
	Counted     bool
	Error       string
	Refs        []refView
	Candidates  []candidateView
	Deleted     bool
	DeletedAt   int64
	CanDelete   bool
	Duration    string
	StateURL    string
	RawState    string
	ResultCount int
	// Op: what the job does (label); Cutout: a background removal of the candidate SourceSHA
	// (SourceImage, and SourceJob: the job that drew it).
	Op                     string
	Cutout                 bool
	SourceSHA, SourceImage string
	SourceJob              string
	// DraftID, DraftHref, Slot, Alt: the workshop draft and slot the job is bound to (Alt: the
	// alternate artwork); 0: none.
	DraftID   int64
	DraftHref string
	Slot      string
	Alt       bool
	// CanUse: "Use in the draft" is offered; CanCutout: "Remove background", at CutoutCost.
	CanUse     bool
	CanCutout  bool
	CutoutCost string
}

type refView struct {
	Source, SHA string
	Bytes       int
}

type candidateView struct {
	SHA, Image, Thumb, Record string
	// Transparent: the image has a transparent background (read from its record on the job's
	// page).
	Transparent bool
}

// opLabels are the operations of the jobs as shown.
var opLabels = map[string]i18n.Msg{ig.OpGenerate: tr.N("generation"), ig.OpCutout: tr.N("background removal")}

// jobView returns job j ready to show; detail: for its own page (the candidates' records read,
// the actions on them).
func (m *module) jobView(c *webadmin.Ctx, st ig.Settings, j ig.Job, detail bool) jobView {
	v := jobView{ID: j.ID, Href: path + "/jobs/" + strconv.FormatInt(j.ID, 10), CreatedAt: j.CreatedAt,
		FinishedAt: j.FinishedAt, By: j.CreatedLogin, Model: j.Model, Endpoint: j.Endpoint, Provider: j.Provider,
		State: c.Text(stateLabels[j.State]), Pill: statePills[j.State], Running: !j.Finished(), Prompt: j.Prompt,
		Params: j.Params.Summary(c.Lang), Images: j.Images, Cost: usd(c, j.CostMicros), Counted: j.Counted,
		Deleted: j.DeletedAt != 0, DeletedAt: j.DeletedAt, RawState: j.State, ResultCount: len(j.Results)}
	if v.State == "" {
		v.State, v.Pill = j.State, "info"
	}
	if md, ok := st.Model(j.Model); ok {
		v.Model = md.Label
	}
	if r := []rune(j.Prompt); len(r) > 90 {
		v.Short = string(r[:90]) + "…"
	} else {
		v.Short = j.Prompt
	}
	if j.Error != "" {
		v.Error = c.Decode(j.Error)
	}
	for _, r := range j.Refs {
		v.Refs = append(v.Refs, refView{Source: r.Source, SHA: r.SHA256, Bytes: r.Bytes})
	}
	if !v.Deleted {
		for _, sha := range j.Results {
			v.Candidates = append(v.Candidates, candidateView{SHA: sha, Image: path + "/files/" + sha + ig.FileImage,
				Thumb: path + "/files/" + sha + ig.FileThumb, Record: path + "/files/" + sha + ig.FileJSON})
		}
	}
	if j.StartedAt > 0 && j.FinishedAt >= j.StartedAt {
		v.Duration = strconv.FormatInt(j.FinishedAt-j.StartedAt, 10) + " s"
	}
	v.CanDelete = c.Account.Can(adminauth.PermWorkshopGenerate) && j.Finished() && !v.Deleted && len(j.Results) > 0
	v.StateURL = v.Href + "/state"
	v.Op, v.Cutout = c.Text(opLabels[j.Op]), j.IsCutout()
	if v.Cutout && ig.ValidSHA(j.SourceSHA) {
		v.SourceSHA, v.SourceImage = j.SourceSHA, path+"/files/"+j.SourceSHA+ig.FileImage
		if rec, err := m.s.CandidateRecord(j.SourceSHA); err == nil && rec.Job > 0 {
			v.SourceJob = path + "/jobs/" + strconv.FormatInt(rec.Job, 10)
		}
	}
	if j.DraftID > 0 {
		v.DraftID, v.DraftHref, v.Slot, v.Alt = j.DraftID, draftHref(j.DraftID), j.Slot, isAlt(j.Slot)
	}
	if !detail || len(v.Candidates) == 0 {
		return v
	}
	for i := range v.Candidates {
		if rec, err := m.s.CandidateRecord(v.Candidates[i].SHA); err == nil {
			v.Candidates[i].Transparent = rec.Transparent
		}
	}
	v.CanUse = j.DraftID > 0 && canUse(c) && m.drafts() != nil
	if cm, ok := st.Cutout(); ok && c.Account.Can(adminauth.PermWorkshopGenerate) {
		v.CanCutout, v.CutoutCost = true, usd(c, cm.PriceMicros)
	}
	return v
}

// ---- State page -----------------------------------------------------------------------------

type keyView struct {
	Set        bool
	Source     string
	File       string
	FileError  string
	FromFile   bool
	FromDB     bool
	StoredSet  bool
	StoredIdle bool // a stored key that the key file overrides
}

func keyInfo(c *webadmin.Ctx, ks ig.KeyState, st ig.Settings) keyView {
	v := keyView{Set: ks.Set, File: ks.File, FromFile: ks.Source == ig.KeyFromFile, FromDB: ks.Source == ig.KeyFromDatabase,
		StoredSet: st.FalKey != ""}
	v.StoredIdle = v.FromFile && v.StoredSet
	if ks.FileError != nil {
		v.FileError = c.Localize(ks.FileError)
	}
	return v
}

type spendView struct {
	Spent, Cap, Left string
	Pct              float64
	Over, Zero       bool
	From, To         int64
}

func spending(c *webadmin.Ctx, sp ig.Spending) spendView {
	v := spendView{Spent: usd(c, sp.SpentMicros), Cap: usd(c, sp.CapMicros), Zero: sp.CapMicros == 0,
		From: sp.From.Unix(), To: sp.To.Unix()}
	left := max(sp.CapMicros-sp.SpentMicros, 0)
	v.Left = usd(c, left)
	if sp.CapMicros > 0 {
		v.Pct = min(100, float64(sp.SpentMicros)*100/float64(sp.CapMicros))
	}
	v.Over = sp.CapMicros > 0 && sp.SpentMicros >= sp.CapMicros
	return v
}

type modelLine struct {
	Cutout                             bool // a background removal model (Default: the one the settings chose)
	ID, Label, Family, Endpoint, Price string
	Enabled, Default, Listed           bool
}

// draftFilter is the workshop draft the list is limited to.
type draftFilter struct {
	ID         int64
	Href, All  string
	Name, Kind string
	Gone       bool
}

type indexView struct {
	Draft       *draftFilter
	Key         keyView
	Spend       spendView
	Running     bool
	Root        bool
	Models      []modelLine
	Jobs        []jobView
	Pager       pager
	CanGenerate bool
	CanSettings bool
	UpdatedAt   int64
}

// done are the notices of ?done=.
var done = map[string]i18n.Msg{
	"saved":   tr.N("Settings saved."),
	"deleted": tr.N("The images of the job were deleted."),
	"already": tr.N("The images of this job were already deleted."),
}

func (m *module) modelLines(c *webadmin.Ctx, st ig.Settings) []modelLine {
	def, _ := st.Default()
	var out []modelLine
	for _, md := range st.Models {
		l := modelLine{ID: md.ID, Label: md.Label, Family: md.Family, Endpoint: md.Endpoint, Price: usd(c, md.PriceMicros),
			Enabled: md.Enabled, Default: md.ID == def.ID && md.Enabled, Cutout: md.IsCutout()}
		if l.Cutout {
			l.Default = md.ID == st.CutoutModel && md.Enabled
		}
		if f, ok := m.s.Family(md); ok {
			l.Family = f.Label
			l.Listed = f.PriceListed && f.Endpoint == md.Endpoint && f.Price == md.PriceMicros
		}
		out = append(out, l)
	}
	return out
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	st, err := m.s.Store().Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	ks, err := m.s.Key(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	sp, err := m.s.Spending(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	draft, _ := strconv.ParseInt(r.URL.Query().Get("draft"), 10, 64)
	draft = max(draft, 0)
	jobs, total, err := m.s.Store().Jobs(ctx, draft, perPage, (page-1)*perPage)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := indexView{Key: keyInfo(c, ks, st), Spend: spending(c, sp), Running: m.s.Running(), Root: m.s.Root() != "",
		Models: m.modelLines(c, st), CanGenerate: c.Account.Can(adminauth.PermWorkshopGenerate),
		CanSettings: c.Account.Can(adminauth.PermImageGen), UpdatedAt: st.UpdatedAt}
	if draft > 0 {
		v.Draft = &draftFilter{ID: draft, Href: draftHref(draft), All: path}
		if d := m.drafts(); d != nil {
			if g, err := d.GenerationDraft(ctx, draft); err == nil {
				v.Draft.Name, v.Draft.Kind = g.Name, c.Text(g.KindLabel)
			} else {
				v.Draft.Gone = errors.Is(err, workshop.ErrNotFound)
			}
		}
	}
	for _, j := range jobs {
		v.Jobs = append(v.Jobs, m.jobView(c, st, j, false))
	}
	pages := int((total + perPage - 1) / perPage)
	v.Pager = pager{Page: page, Pages: pages, Total: int(total)}
	base := path + "?"
	if draft > 0 {
		base = path + "?draft=" + strconv.FormatInt(draft, 10) + "&"
	}
	if page > 1 {
		v.Pager.Prev = base + "page=" + strconv.Itoa(page-1)
	}
	if page < pages {
		v.Pager.Next = base + "page=" + strconv.Itoa(page+1)
	}
	p := m.mux.NewPage(r, c, c.T("Image generation"), web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Image generation")})
	p.Path = path
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	p.Data = v
	m.mux.Render(w, r, http.StatusOK, "imagegen/index", p)
}

// ---- Settings -------------------------------------------------------------------------------

type modelRow struct {
	Index                              int
	ID, Label, Family, Endpoint, Price string
	Enabled, New, Remove               bool
	Families                           []option
	Errors                             map[string]string
	Listed                             string // the provider's listed price, after a key check
}

type checkView struct {
	OK, KeyAccepted bool
	Model, Endpoint string
	Message         string
}

type settingsView struct {
	Revision    int64
	Key         keyView
	Rows        []modelRow
	Count       int
	Defaults    []option
	Cutouts     []option
	MonthlyCap  string
	Errors      map[string]string
	Check       *checkView
	MaxModels   int
	FamilyNotes []string
	KeyHint     string
}

func (m *module) settingsForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.Store().Settings(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderSettings(w, r, c, http.StatusOK, ig.UpdateFrom(st), st, nil, "", nil, nil)
}

// renderSettings renders the settings form with the values f (never the key), the stored state
// st, the errors, a problem of the whole form, and the result of a key check.
func (m *module) renderSettings(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f ig.Update,
	st ig.Settings, errs map[string]string, problem string, chk *checkView, prices map[string]ig.ListedPrice) {
	ks, err := m.s.Key(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := settingsView{Revision: st.Revision, Key: keyInfo(c, ks, st), MonthlyCap: f.MonthlyCap, Errors: errs, Check: chk,
		MaxModels: ig.MaxModels}
	v.KeyHint = c.T("Not set. Created in the fal.ai dashboard (Keys), of the form id:secret.")
	if v.Key.StoredSet {
		v.KeyHint = c.T("Set. Leave empty to keep it; type a new key to replace it.")
	}
	families := m.s.Families()
	famOptions := func(sel string) []option {
		var out []option
		for _, fam := range families {
			out = append(out, option{Value: fam.ID, Label: fam.Label, Selected: fam.ID == sel})
		}
		return out
	}
	rowErr := func(i int) map[string]string {
		out := map[string]string{}
		for _, name := range []string{"id", "label", "family", "endpoint", "price"} {
			if msg, ok := errs["model_"+name+"_"+strconv.Itoa(i)]; ok {
				out[name] = msg
			}
		}
		return out
	}
	rows := slices.Clone(f.Models)
	if len(rows) == 0 || !rows[len(rows)-1].New {
		if len(rows) < ig.MaxModels {
			rows = append(rows, ig.ModelInput{New: true, Family: families[0].ID, Enabled: true})
		}
	}
	for i, row := range rows {
		mr := modelRow{Index: i, ID: row.ID, Label: row.Label, Family: row.Family, Endpoint: row.Endpoint, Price: row.Price,
			Enabled: row.Enabled, New: row.New, Remove: row.Remove, Families: famOptions(row.Family), Errors: rowErr(i)}
		if lp, ok := prices[row.Endpoint]; ok && row.Endpoint != "" {
			mr.Listed = c.T("listed by the provider: %s %s per %s", strconv.FormatFloat(lp.UnitPrice, 'f', -1, 64), lp.Currency, billingUnit(lp.Unit))
		}
		v.Rows = append(v.Rows, mr)
	}
	v.Count = len(v.Rows)
	// The default model and the background removal model are chosen among the rows of the form
	// (a model added by this form too), by their family's operation.
	v.Cutouts = []option{{Value: "", Label: c.T("None (background removal off)"), Selected: f.CutoutModel == ""}}
	for _, row := range f.Models {
		id := strings.TrimSpace(row.ID)
		if id == "" || row.Remove {
			continue
		}
		label := strings.TrimSpace(row.Label)
		if label == "" {
			label = id
		}
		if m.familyOp(row.Family) == ig.OpCutout {
			v.Cutouts = append(v.Cutouts, option{Value: id, Label: label, Selected: id == f.CutoutModel})
			continue
		}
		v.Defaults = append(v.Defaults, option{Value: id, Label: label, Selected: id == f.DefaultModel})
	}
	for _, fam := range families {
		if !fam.PriceListed {
			v.FamilyNotes = append(v.FamilyNotes, c.T("%s: the provider does not price it per image; %s per image is an estimate to check on its dashboard.",
				fam.Label, usd(c, fam.Price)))
		}
	}
	p := m.mux.NewPage(r, c, c.T("Image generation settings"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("Settings")})
	p.Path = path
	p.Problem = problem
	p.Data = v
	m.mux.Render(w, r, status, "imagegen/settings", p)
}

// familyOp returns the operation of family id (OpGenerate when unknown).
func (m *module) familyOp(id string) string {
	for _, f := range m.s.Families() {
		if f.ID == id && f.Op != "" {
			return f.Op
		}
	}
	return ig.OpGenerate
}

// readSettings reads the submitted settings and the revision the form was built from.
func readSettings(r *http.Request) (ig.Update, int64) {
	in := ig.Update{FalKey: r.PostFormValue("fal_key"), ClearFalKey: r.PostFormValue("clear_fal_key") == "1",
		DefaultModel: r.PostFormValue("default_model"), CutoutModel: r.PostFormValue("cutout_model"),
		MonthlyCap: r.PostFormValue("monthly_cap")}
	n, _ := strconv.Atoi(r.PostFormValue("models_count"))
	n = min(max(n, 0), ig.MaxModels+1)
	for i := range n {
		k := strconv.Itoa(i)
		row := ig.ModelInput{ID: r.PostFormValue("model_id_" + k), Label: r.PostFormValue("model_label_" + k),
			Family: r.PostFormValue("model_family_" + k), Endpoint: r.PostFormValue("model_endpoint_" + k),
			Price: r.PostFormValue("model_price_" + k), Enabled: r.PostFormValue("model_enabled_"+k) == "1",
			Remove: r.PostFormValue("model_remove_"+k) == "1", New: r.PostFormValue("model_new_"+k) == "1"}
		in.Models = append(in.Models, row)
	}
	rev, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("revision")), 10, 64)
	if err != nil {
		rev = -1
	}
	return in, rev
}

func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	st, err := m.s.Store().Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		m.renderSettings(w, r, c, http.StatusBadRequest, ig.UpdateFrom(st), st, nil, c.T("Unreadable form."), nil, nil)
		return
	}
	in, rev := readSettings(r)
	if rev < 0 {
		rev = st.Revision
	}
	res, err := m.s.Store().Save(ctx, c.Account.ID, rev, in)
	var ve *ig.ValidationError
	switch {
	case errors.As(err, &ve):
		errs := map[string]string{}
		for _, f := range ve.Fields {
			if _, seen := errs[f.Field]; !seen {
				errs[f.Field] = c.Text(f.Msg)
			}
		}
		in.FalKey = ""
		m.renderSettings(w, r, c, http.StatusUnprocessableEntity, in, st, errs, "", nil, nil)
		return
	case errors.Is(err, ig.ErrConflict):
		m.renderSettings(w, r, c, http.StatusConflict, ig.UpdateFrom(st), st, nil,
			c.T("The settings were changed meanwhile, in another session: check them and save again."), nil, nil)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.auditSave(r, c, res)
	m.s.Kick()
	http.Redirect(w, r, path+"?done=saved", http.StatusSeeOther)
}

// auditSave logs a save: the columns that changed, the values of the others; the key only by
// name.
func (m *module) auditSave(r *http.Request, c *webadmin.Ctx, res ig.SaveResult) {
	before, after := map[string]any{}, map[string]any{"changed": res.Changed}
	for _, col := range res.Changed {
		if slices.Contains(ig.Secrets, col) {
			continue
		}
		before[col], after[col] = res.Before.Value(col), res.After.Value(col)
	}
	summary := tr.N("image generation settings saved, no change")
	if len(res.Changed) > 0 {
		summary = tr.M("image generation settings saved: %s", strings.Join(res.Changed, ", "))
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "imagegen.settings.update",
		TargetKind: "imagegen_settings", TargetID: "1", Summary: i18n.Encode(summary), Before: before, After: after})
}

func (m *module) check(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	st, err := m.s.Store().Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	res, err := m.s.CheckKey(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := &checkView{OK: res.OK, KeyAccepted: res.KeyAccepted, Model: res.Model.Label, Endpoint: res.Model.Endpoint}
	switch {
	case res.OK:
		v.Message = c.T("The provider accepts the key and knows the endpoint of the default model.")
	case res.Err != nil:
		v.Message = c.Localize(res.Err)
	}
	m.renderSettings(w, r, c, http.StatusOK, ig.UpdateFrom(st), st, nil, "", v, res.Prices)
}

// ---- Generate -------------------------------------------------------------------------------

type generateView struct {
	Models      []option
	Model       ig.Model
	Family      ig.Family
	HasModel    bool
	Prompt      string
	Images      int
	ImageCounts []option
	Aspects     []option
	Resolutions []option
	Sizes       []option
	Transparent bool
	CanAlpha    bool
	Units       string
	WithAlt     bool
	Errors      map[string]string
	Price       string
	PriceMicros int64
	DoubleAt    string
	Estimate    string
	Listed      bool
	Spend       spendView
	Key         keyView
	Running     bool
	Root        bool
	MaxUploads  int
	MaxUploadMB int
	MaxRefs     int
	MaxUnits    int
	JS          string
	// Draft: the workshop draft and slot the job is bound to (batches IG3 and IG6); nil: a
	// trial job.
	Draft *draftView
}

// formInput is what the form shows: the submitted values, or the defaults of the model.
type formInput struct {
	Model, Prompt, Units string
	Images               int
	Params               ig.Params
	WithAlt              bool
	// Draft, Slot: the draft-bound form; Refs: the proposed references kept (nil: all, the
	// first display).
	Draft int64
	Slot  string
	Refs  []string
}

func (m *module) generateForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	in := formInput{Model: q.Get("model"), Units: q.Get("units"), WithAlt: true, Images: 0}
	if d, err := strconv.ParseInt(q.Get("draft"), 10, 64); err == nil && d > 0 {
		in.Draft, in.Slot, in.WithAlt = d, q.Get("slot"), false
	}
	m.renderGenerate(w, r, c, http.StatusOK, in, nil, "")
}

// refuse renders a refusal of the form that leaves nothing to show (a draft or slot that
// cannot be bound).
func (m *module) refuse(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, msg string) {
	p := m.mux.NewPage(r, c, c.T("Generate images"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("Generate")})
	p.Path = path
	p.Problem = msg
	p.Data = nil
	m.mux.Render(w, r, http.StatusUnprocessableEntity, "imagegen/error", p)
}

func (m *module) renderGenerate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, in formInput,
	errs map[string]string, problem string) {
	ctx := r.Context()
	st, err := m.s.Store().Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	ks, err := m.s.Key(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	sp, err := m.s.Spending(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := generateView{Prompt: in.Prompt, Units: in.Units, WithAlt: in.WithAlt, Errors: errs, Spend: spending(c, sp),
		Key: keyInfo(c, ks, st), Running: m.s.Running(), Root: m.s.Root() != "", MaxUploads: ig.MaxUploads,
		MaxUploadMB: ig.MaxUploadBytes >> 20, MaxUnits: ig.MaxUnits, JS: m.jsURL}
	if in.Draft > 0 {
		dv, msg, err := m.draftOf(ctx, c, in.Draft, in.Slot, in.Refs)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if msg != "" {
			m.refuse(w, r, c, msg)
			return
		}
		v.Draft = dv
	}
	first := status == http.StatusOK && in.Prompt == ""
	md, ok := st.Model(in.Model)
	if !ok || !md.Enabled {
		md, ok = st.Default()
	}
	if ok {
		if fam, famOK := m.s.Family(md); famOK {
			v.Model, v.Family, v.HasModel = md, fam, true
		}
	}
	for _, e := range st.Enabled() {
		v.Models = append(v.Models, option{Value: e.ID, Label: e.Label, Selected: e.ID == v.Model.ID})
	}
	if v.HasModel {
		caps := v.Family.Caps
		v.Images = in.Images
		if v.Images < 1 || v.Images > caps.MaxImages {
			v.Images = min(2, caps.MaxImages)
		}
		for i := 1; i <= caps.MaxImages; i++ {
			v.ImageCounts = append(v.ImageCounts, option{Value: strconv.Itoa(i), Label: strconv.Itoa(i), Selected: i == v.Images})
		}
		p := in.Params
		if v.Draft != nil && first { // fitted to the slot: the ratio of its reference image, 2K
			p.Aspect = nearestAspect(caps.Aspects, v.Draft.W, v.Draft.H)
			if slices.Contains(caps.Resolutions, "2K") {
				p.Resolution = "2K"
			}
			if sz := nearestSize(caps.Sizes, v.Draft.W, v.Draft.H); sz.W > 0 {
				p.Width, p.Height = sz.W, sz.H
			}
		}
		if p.Aspect == "" {
			p.Aspect = caps.Aspect
		}
		if p.Resolution == "" {
			p.Resolution = caps.Resolution
		}
		if p.Width == 0 {
			p.Width, p.Height = caps.Size.W, caps.Size.H
		}
		for _, a := range caps.Aspects {
			v.Aspects = append(v.Aspects, option{Value: a, Label: a, Selected: a == p.Aspect})
		}
		for _, res := range caps.Resolutions {
			label := res
			if res == caps.DoubleAt {
				label = c.T("%s (price × 2)", res)
			}
			v.Resolutions = append(v.Resolutions, option{Value: res, Label: label, Selected: res == p.Resolution})
		}
		for _, s := range caps.Sizes {
			v.Sizes = append(v.Sizes, option{Value: s.String(), Label: s.Label(), Selected: s.W == p.Width && s.H == p.Height})
		}
		v.CanAlpha = caps.Transparency
		v.Transparent = caps.Transparency && (p.Transparent || first)
		if v.Draft != nil && first {
			v.Prompt = promptSkeleton(v.Draft, v.Transparent)
		}
		v.MaxRefs = caps.MaxReferences
		v.Price, v.PriceMicros, v.DoubleAt = usd(c, v.Model.PriceMicros), v.Model.PriceMicros, caps.DoubleAt
		v.Listed = v.Family.PriceListed && v.Family.Price == v.Model.PriceMicros
		est := p
		if caps.PixelSized() {
			est.Resolution = ""
		}
		v.Estimate = usd(c, ig.Estimate(v.Model, v.Family, v.Images, est))
	}
	p := m.mux.NewPage(r, c, c.T("Generate images"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("Generate")})
	p.Path = path
	p.Problem = problem
	p.Data = v
	m.mux.Render(w, r, status, "imagegen/generate", p)
}

// readGenerate reads the submitted form, its uploads included.
func readGenerate(r *http.Request) (ig.Input, formInput, error) {
	in := ig.Input{Model: r.PostFormValue("model"), Prompt: r.PostFormValue("prompt"), Units: r.PostFormValue("units"),
		WithAlt: r.PostFormValue("with_alt") == "1"}
	in.Images, _ = strconv.Atoi(r.PostFormValue("images"))
	in.Params = ig.Params{Aspect: r.PostFormValue("aspect"), Resolution: r.PostFormValue("resolution"),
		Transparent: r.PostFormValue("transparent") == "1"}
	if size := r.PostFormValue("size"); size != "" {
		if s, ok := ig.ParseSize(size); ok {
			in.Params.Width, in.Params.Height = s.W, s.H
		} else {
			in.Params.Width, in.Params.Height = -1, -1
		}
	}
	fi := formInput{Model: in.Model, Prompt: in.Prompt, Units: in.Units, Images: in.Images, Params: in.Params, WithAlt: in.WithAlt}
	if d, err := strconv.ParseInt(r.PostFormValue("draft"), 10, 64); err == nil && d > 0 {
		in.DraftID, in.Slot = d, r.PostFormValue("slot")
		fi.Draft, fi.Slot, fi.Refs = d, in.Slot, append([]string{}, r.PostForm["ref"]...)
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["uploads"] {
			if fh.Size == 0 && fh.Filename == "" {
				continue
			}
			f, err := fh.Open()
			if err != nil {
				return in, fi, err
			}
			data, err := io.ReadAll(io.LimitReader(f, ig.MaxUploadBytes+1))
			_ = f.Close()
			if err != nil {
				return in, fi, err
			}
			if len(data) == 0 {
				continue
			}
			in.Uploads = append(in.Uploads, ig.Upload{Name: fh.Filename, Data: data})
		}
	}
	return in, fi, nil
}

func (m *module) generate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	if r.MultipartForm == nil {
		if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			m.renderGenerate(w, r, c, http.StatusBadRequest, formInput{}, nil, c.T("Unreadable form."))
			return
		}
	}
	in, fi, err := readGenerate(r)
	if err != nil {
		m.renderGenerate(w, r, c, http.StatusBadRequest, fi, nil, c.T("Unreadable form."))
		return
	}
	if in.DraftID > 0 { // bound to a draft's slot: checked, its chosen references read
		_, msg, err := m.draftOf(ctx, c, in.DraftID, in.Slot, fi.Refs)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if msg != "" {
			m.refuse(w, r, c, msg)
			return
		}
		if in.Given, err = m.given(ctx, in.DraftID, in.Slot, fi.Refs); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	job, err := m.s.Submit(ctx, ig.Actor{ID: c.Account.ID, Login: c.Account.Login}, in)
	var ve *ig.ValidationError
	switch {
	case errors.As(err, &ve):
		errs := map[string]string{}
		for _, f := range ve.Fields {
			if prev, seen := errs[f.Field]; seen {
				errs[f.Field] = prev + " " + c.Text(f.Msg)
			} else {
				errs[f.Field] = c.Text(f.Msg)
			}
		}
		m.renderGenerate(w, r, c, http.StatusUnprocessableEntity, fi, errs,
			c.T("Nothing was sent: correct the fields marked below (uploaded images must be chosen again)."))
		return
	case err != nil && isRefusal(err):
		m.renderGenerate(w, r, c, http.StatusUnprocessableEntity, fi, nil, c.Localize(err))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	var refs []string
	for _, ref := range job.Refs {
		refs = append(refs, ref.SHA256)
	}
	m.mux.Auth().WriteAudit(ctx, c.Account, c.IP, audit.Entry{Action: "workshop.imagegen.generate",
		TargetKind: "imagegen_job", TargetID: strconv.FormatInt(job.ID, 10),
		Summary: i18n.Encode(tr.M("image generation job %d: %d image(s) with %s, estimated %s", job.ID, job.Images, job.Model,
			ig.USD(job.CostMicros))),
		After: map[string]any{"job": job.ID, "model": job.Model, "provider": job.Provider, "endpoint": job.Endpoint,
			"images": job.Images, "estimated_cost_micro_usd": job.CostMicros, "params": job.Params, "references": refs,
			"draft": job.DraftID, "slot": job.Slot}})
	http.Redirect(w, r, path+"/jobs/"+strconv.FormatInt(job.ID, 10), http.StatusSeeOther)
}

// isRefusal reports whether a submission error is a refusal to show on the form (no key, cap,
// queue full…), not a server failure.
func isRefusal(err error) bool {
	var ie *i18n.Error
	return errors.As(err, &ie)
}

// ---- Jobs -----------------------------------------------------------------------------------

func (m *module) jobID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

type jobPage struct {
	J  jobView
	JS string
}

func (m *module) job(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.jobID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	j, err := m.s.Store().Job(r.Context(), id)
	if errors.Is(err, ig.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderJob(w, r, c, http.StatusOK, j, "")
}

// jobState answers the page's script: {"state": "running", "finished": false}.
func (m *module) jobState(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.jobID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	j, err := m.s.Store().Job(r.Context(), id)
	if errors.Is(err, ig.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"state": j.State, "finished": j.Finished(), "images": len(j.Results)})
}

func (m *module) deleteJob(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.jobID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	j, deleted, err := m.s.DeleteCandidates(ctx, id, c.Account.ID)
	switch {
	case errors.Is(err, ig.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, ig.ErrUnfinished):
		http.Redirect(w, r, path+"/jobs/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	target := path + "/jobs/" + strconv.FormatInt(id, 10)
	if !deleted {
		http.Redirect(w, r, target+"?done=already", http.StatusSeeOther)
		return
	}
	m.mux.Auth().WriteAudit(ctx, c.Account, c.IP, audit.Entry{Action: "workshop.imagegen.delete",
		TargetKind: "imagegen_job", TargetID: strconv.FormatInt(id, 10),
		Summary: i18n.Encode(tr.M("images of image generation job %d deleted (%d)", id, len(j.Results))),
		Before:  map[string]any{"images": j.Results}})
	m.s.Kick()
	http.Redirect(w, r, target+"?done=deleted", http.StatusSeeOther)
}

// file serves a candidate, its thumbnail or its record; never cached (the admin's
// Cache-Control: no-store).
func (m *module) file(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	name := r.PathValue("name")
	var sha, suffix, ctype string
	for _, s := range []struct{ suffix, ctype string }{{ig.FileThumb, "image/png"}, {ig.FileImage, "image/png"},
		{ig.FileJSON, "application/json; charset=utf-8"}} {
		if base, ok := strings.CutSuffix(name, s.suffix); ok {
			sha, suffix, ctype = base, s.suffix, s.ctype
			break
		}
	}
	if !ig.ValidSHA(sha) {
		http.NotFound(w, r)
		return
	}
	data, err := m.s.Candidate(sha, suffix)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	if suffix == ig.FileImage {
		h.Set("Content-Disposition", `inline; filename="`+sha[:16]+`.png"`)
	}
	_, _ = w.Write(data)
}

// billingUnit returns the unit of a listed price in the singular: fal lists "images", "units",
// "megapixels" ("0.15 USD per image").
func billingUnit(u string) string {
	if len(u) > 2 && strings.HasSuffix(u, "s") && !strings.HasSuffix(u, "ss") {
		return strings.TrimSuffix(u, "s")
	}
	return u
}

// ---- Errors ---------------------------------------------------------------------------------

func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	m.cfg.Log.Error("imagegen: error", "request", c.RequestID, "error", err)
	p := m.mux.NewPage(r, c, c.T("Server error"), web.Crumb{Label: c.T("Image generation"), Href: path})
	p.Path = path
	p.Problem = c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)
	p.Data = nil
	m.mux.Render(w, r, http.StatusInternalServerError, "imagegen/error", p)
}
