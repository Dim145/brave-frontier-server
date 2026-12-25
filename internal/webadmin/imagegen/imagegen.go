// Package imagegen is the "Image generation" module of the web admin (docs/web/imagegen.md):
// the state of the AI image generation of the workshop (key, local servers, models, the month's
// spending against the cap, the latest jobs and their candidates), its settings, the ComfyUI
// workflows of the local servers (batch IG5), and a trial form that sends a job. The module
// exists only with BF_IMAGEGEN=true (cmd/bfserver/web_imagegen.go).
//
//	GET  /imagegen[?draft=<id>]         state, spending, latest jobs (of a workshop draft) (configuration)
//	GET  /imagegen/settings             the settings form (imagegen: owner, sensitive mode)
//	POST /imagegen/settings             save (owner, sensitive mode)
//	POST /imagegen/check                check the providers: the fal key, each enabled local server (owner, sensitive mode)
//	GET  /imagegen/workflows            the ComfyUI workflows and the form that adds one (owner, sensitive mode)
//	POST /imagegen/workflows            add a workflow (owner, sensitive mode; a JSON file or a pasted text)
//	GET  /imagegen/workflows/{id}       a workflow: placeholders, nodes, models using it, replace and delete forms (owner, sensitive mode)
//	GET  /imagegen/workflows/{id}/json  its JSON, as a download (owner, sensitive mode)
//	POST /imagegen/workflows/{id}       replace it (owner, sensitive mode)
//	POST /imagegen/workflows/{id}/delete  delete it, refused while a model uses it (owner, sensitive mode)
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
// Audited: imagegen.settings.update (the columns that changed; the key only by name, the
// servers' tokens only as set or not), imagegen.workflow.create, .update and .delete (label,
// operation, references, the SHA-256 of the JSON, never the JSON),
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
	"bfserver/internal/unitsprite"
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
		Path: path, Order: 36, Perm: adminauth.PermConfig, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskCreate, Order: 30, Icon: "image"}}}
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
	m.mountWorkflows(mux)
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
	Free        bool // its estimate is 0 (a free local model): "not counted" says nothing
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
	// SlotKind: what the slot holds; Sheet: a pose sheet (batch IG7); UseLabel: the button that
	// puts an image into it.
	SlotKind, UseLabel string
	Sheet              string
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

// costText returns an estimated cost as shown: "free" for 0 (a local model), the amount
// otherwise.
func costText(c *webadmin.Ctx, micros int64) string {
	if micros == 0 {
		return c.T("free")
	}
	return usd(c, micros)
}

// jobView returns job j ready to show; detail: for its own page (the candidates' records read,
// the actions on them).
func (m *module) jobView(c *webadmin.Ctx, st ig.Settings, j ig.Job, detail bool) jobView {
	v := jobView{ID: j.ID, Href: path + "/jobs/" + strconv.FormatInt(j.ID, 10), CreatedAt: j.CreatedAt,
		FinishedAt: j.FinishedAt, By: j.CreatedLogin, Model: j.Model, Endpoint: j.Endpoint, Provider: j.Provider,
		State: c.Text(stateLabels[j.State]), Pill: statePills[j.State], Running: !j.Finished(), Prompt: j.Prompt,
		Params: j.Params.Summary(c.Lang), Images: j.Images, Cost: costText(c, j.CostMicros), Counted: j.Counted,
		Free:    j.CostMicros == 0,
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
		v.SlotKind, v.Sheet, v.UseLabel = slotKind(c, j.Slot), sheetOf(j.Slot), c.Text(useLabel(j.Slot))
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
	if cm, ok := st.Cutout(); ok && c.Account.Can(adminauth.PermWorkshopGenerate) && v.Sheet != unitsprite.SheetEffects { // an effects sheet stays on black
		v.CanCutout, v.CutoutCost = true, costText(c, cm.PriceMicros)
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
	// Server: where it runs ("fal.ai", or a local server's label); ServerOff: that server is
	// disabled or gone; Free: a local model at $0.
	Server          string
	ServerOff, Free bool
}

// serverLine is a local server on the state page.
type serverLine struct {
	ID, Label, Kind, URL string
	Enabled, TokenSet    bool
}

// draftFilter is the workshop draft the list is limited to.
type draftFilter struct {
	ID         int64
	Href, All  string
	Name, Kind string
	Gone       bool
}

type indexView struct {
	Draft *draftFilter
	Key   keyView
	// NeedsKey: an enabled model runs on fal (the key matters); Servers: the local servers.
	NeedsKey    bool
	Servers     []serverLine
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

// kindLabels are the kinds of local server as shown.
var kindLabels = map[string]i18n.Msg{ig.KindComfyUI: tr.N("ComfyUI"), ig.KindOpenAI: tr.N("OpenAI-compatible images API")}

// kindLabel returns a kind of server as shown.
func kindLabel(c *webadmin.Ctx, kind string) string {
	if msg, ok := kindLabels[kind]; ok {
		return c.Text(msg)
	}
	return kind
}

// familyLabel returns a family as shown: its translated text (a local family), or the model's
// own name.
func familyLabel(c *webadmin.Ctx, f ig.Family) string {
	if !f.Text.IsZero() {
		return c.Text(f.Text)
	}
	return f.Label
}

// serverOf returns where model md runs, as shown, and whether that server is off (disabled or
// gone).
func serverOf(st ig.Settings, md ig.Model) (string, bool) {
	if !ig.IsLocal(md.Provider) {
		return "fal.ai", false
	}
	sv, ok := st.Server(md.Server)
	if !ok {
		return md.Server, true
	}
	return sv.Label, !sv.Enabled
}

func (m *module) modelLines(c *webadmin.Ctx, st ig.Settings) []modelLine {
	def, _ := st.Default()
	var out []modelLine
	for _, md := range st.Models {
		l := modelLine{ID: md.ID, Label: md.Label, Family: md.Family, Endpoint: md.Endpoint, Price: usd(c, md.PriceMicros),
			Enabled: md.Enabled, Default: md.ID == def.ID && md.Enabled, Cutout: md.IsCutout(),
			Free: ig.IsLocal(md.Provider) && md.PriceMicros == 0}
		l.Server, l.ServerOff = serverOf(st, md)
		if l.Cutout {
			l.Default = md.ID == st.CutoutModel && md.Enabled
		}
		if f, ok := m.s.Family(md); ok {
			l.Family = familyLabel(c, f)
			l.Listed = f.PriceListed && f.Endpoint == md.Endpoint && f.Price == md.PriceMicros
		}
		out = append(out, l)
	}
	return out
}

// needsKey reports whether an enabled model runs on fal.
func needsKey(st ig.Settings) bool {
	for _, md := range st.Models {
		if md.Enabled && !ig.IsLocal(md.Provider) {
			return true
		}
	}
	return false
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
	page = min(max(page, 1), 1<<31/perPage) // beyond: the offset would overflow
	draft, _ := strconv.ParseInt(r.URL.Query().Get("draft"), 10, 64)
	draft = max(draft, 0)
	jobs, total, err := m.s.Store().Jobs(ctx, draft, perPage, (page-1)*perPage)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := indexView{Key: keyInfo(c, ks, st), Spend: spending(c, sp), Running: m.s.Running(), Root: m.s.Root() != "",
		Models: m.modelLines(c, st), CanGenerate: c.Account.Can(adminauth.PermWorkshopGenerate),
		CanSettings: c.Account.Can(adminauth.PermImageGen), UpdatedAt: st.UpdatedAt, NeedsKey: needsKey(st)}
	for _, sv := range st.Servers {
		v.Servers = append(v.Servers, serverLine{ID: sv.ID, Label: sv.Label, Kind: kindLabel(c, sv.Kind), URL: sv.URL,
			Enabled: sv.Enabled, TokenSet: sv.Token != ""})
	}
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
	p.Lead = c.T("Images drawn from a text and references, for the creations of the workshop. Players see none of them until you put one in a draft and publish it.")
	webadmin.Guide(p, c.T("Start from the draft you want to illustrate: its references and its text are proposed for you. The cost is shown before each job."), web.MoodNeutral)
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
	// Servers: "fal.ai" and the local servers of the form, the one of the row selected.
	Servers []option
	Errors  map[string]string
	Listed  string // the provider's listed price, after a key check
}

// serverRow is a row of the local servers table of the form (never its token).
type serverRow struct {
	Index                         int
	ID, Label, Kind, URL, Timeout string
	Enabled, New, Remove          bool
	// TokenSet: a token is stored (the hint says so, "Remove the stored token" shows).
	TokenSet bool
	Kinds    []option
	Errors   map[string]string
}

// checkView is the result of "Check the providers".
type checkView struct {
	// Fal: the key check (nil: no enabled fal model); Servers: each enabled local server;
	// Nothing: neither.
	Fal     *falCheckView
	Servers []serverCheckView
	Nothing bool
}

type falCheckView struct {
	OK, KeyAccepted bool
	Model, Endpoint string
	Message         string
}

// serverCheckView is the check of a local server: OK (it answered and has what the enabled
// models need), Warn (it answered, something is missing), or an error.
type serverCheckView struct {
	Label, Kind, URL string
	OK, Warn         bool
	Message          string
	Details          []string
}

type settingsView struct {
	Revision int64
	Key      keyView
	// Servers: the local servers table (the last row, blank, adds one).
	Servers     []serverRow
	ServerCount int
	MaxServers  int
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

// serverRows returns the local servers table of the form f (a blank row added to add one).
func serverRows(c *webadmin.Ctx, f ig.Update, st ig.Settings, errs map[string]string) []serverRow {
	rows := slices.Clone(f.Servers)
	if (len(rows) == 0 || !rows[len(rows)-1].New) && len(rows) < ig.MaxServers {
		rows = append(rows, ig.ServerInput{New: true, Kind: ig.KindComfyUI, Timeout: strconv.Itoa(ig.DefaultServerTimeout),
			Enabled: true})
	}
	var out []serverRow
	for i, row := range rows {
		sr := serverRow{Index: i, ID: row.ID, Label: row.Label, Kind: row.Kind, URL: row.URL, Timeout: row.Timeout,
			Enabled: row.Enabled, New: row.New, Remove: row.Remove, Errors: map[string]string{}}
		if sv, ok := st.Server(strings.TrimSpace(row.ID)); ok && !row.New {
			sr.TokenSet = sv.Token != ""
		}
		for _, k := range ig.ServerKinds {
			sr.Kinds = append(sr.Kinds, option{Value: k, Label: kindLabel(c, k), Selected: k == row.Kind})
		}
		for _, name := range []string{"id", "label", "kind", "url", "token", "timeout"} {
			if msg, ok := errs["server_"+name+"_"+strconv.Itoa(i)]; ok {
				sr.Errors[name] = msg
			}
		}
		out = append(out, sr)
	}
	return out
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
		MaxModels: ig.MaxModels, MaxServers: ig.MaxServers, Servers: serverRows(c, f, st, errs)}
	v.ServerCount = len(v.Servers)
	v.KeyHint = c.T("Not set. Created in the fal.ai dashboard (Keys), of the form id:secret.")
	if v.Key.StoredSet {
		v.KeyHint = c.T("Set. Leave empty to keep it; type a new key to replace it.")
	}
	families := m.s.Families()
	famOptions := func(sel string) []option {
		var out []option
		for _, fam := range families {
			out = append(out, option{Value: fam.ID, Label: familyLabel(c, fam), Selected: fam.ID == sel})
		}
		return out
	}
	serverOptions := func(sel string) []option {
		out := []option{{Value: "", Label: "fal.ai", Selected: sel == ""}}
		for _, row := range f.Servers {
			id := strings.TrimSpace(row.ID)
			if id == "" || row.Remove {
				continue
			}
			label := strings.TrimSpace(row.Label)
			if label == "" {
				label = id
			}
			out = append(out, option{Value: id, Label: label + " (" + kindLabel(c, row.Kind) + ")", Selected: id == sel})
		}
		return out
	}
	rowErr := func(i int) map[string]string {
		out := map[string]string{}
		for _, name := range []string{"id", "label", "family", "server", "endpoint", "price"} {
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
			Enabled: row.Enabled, New: row.New, Remove: row.Remove, Families: famOptions(row.Family),
			Servers: serverOptions(strings.TrimSpace(row.Server)), Errors: rowErr(i)}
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
		if !fam.PriceListed && !fam.Local() {
			v.FamilyNotes = append(v.FamilyNotes, c.T("%s: the provider does not price it per image; %s per image is an estimate to check on its dashboard.",
				fam.Label, usd(c, fam.Price)))
		}
	}
	p := m.mux.NewPage(r, c, c.T("Image generation settings"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("Settings")})
	p.Path = path
	p.Lead = c.T("Who draws the images, with which models, and how much it may spend in a month.")
	webadmin.Guide(p, c.T("Set the monthly cap first: no job goes past it."), web.MoodNeutral)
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
	ns, _ := strconv.Atoi(r.PostFormValue("servers_count"))
	ns = min(max(ns, 0), ig.MaxServers+1)
	for i := range ns {
		k := strconv.Itoa(i)
		in.Servers = append(in.Servers, ig.ServerInput{ID: r.PostFormValue("server_id_" + k),
			Label: r.PostFormValue("server_label_" + k), Kind: r.PostFormValue("server_kind_" + k),
			URL: r.PostFormValue("server_url_" + k), Token: r.PostFormValue("server_token_" + k),
			Timeout: r.PostFormValue("server_timeout_" + k), ClearToken: r.PostFormValue("server_clear_token_"+k) == "1",
			Enabled: r.PostFormValue("server_enabled_"+k) == "1", Remove: r.PostFormValue("server_remove_"+k) == "1",
			New: r.PostFormValue("server_new_"+k) == "1"})
	}
	n, _ := strconv.Atoi(r.PostFormValue("models_count"))
	n = min(max(n, 0), ig.MaxModels+1)
	for i := range n {
		k := strconv.Itoa(i)
		row := ig.ModelInput{ID: r.PostFormValue("model_id_" + k), Label: r.PostFormValue("model_label_" + k),
			Family: r.PostFormValue("model_family_" + k), Endpoint: r.PostFormValue("model_endpoint_" + k),
			Price: r.PostFormValue("model_price_" + k), Server: r.PostFormValue("model_server_" + k),
			Enabled: r.PostFormValue("model_enabled_"+k) == "1", Remove: r.PostFormValue("model_remove_"+k) == "1",
			New: r.PostFormValue("model_new_"+k) == "1"}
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
		for i := range in.Servers {
			in.Servers[i].Token = ""
		}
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
// name, the servers with their tokens only as set or not (Settings.Value).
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
	res, err := m.s.CheckProviders(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := &checkView{Nothing: res.Fal == nil && len(res.Servers) == 0}
	var prices map[string]ig.ListedPrice
	if f := res.Fal; f != nil {
		fv := &falCheckView{OK: f.OK, KeyAccepted: f.KeyAccepted, Model: f.Model.Label, Endpoint: f.Model.Endpoint}
		switch {
		case f.OK:
			fv.Message = c.T("The provider accepts the key and knows the endpoint of the default model.")
		case f.Err != nil:
			fv.Message = c.Localize(f.Err)
		}
		v.Fal, prices = fv, f.Prices
	}
	for _, sc := range res.Servers {
		v.Servers = append(v.Servers, serverCheck(c, sc))
	}
	m.renderSettings(w, r, c, http.StatusOK, ig.UpdateFrom(st), st, nil, "", v, prices)
}

// serverCheck returns the check of a local server as shown.
func serverCheck(c *webadmin.Ctx, sc ig.ServerCheck) serverCheckView {
	v := serverCheckView{Label: sc.Server.Label, Kind: kindLabel(c, sc.Server.Kind), URL: sc.Server.URL}
	if sc.Err != nil {
		v.Message = c.T("%s does not answer as expected: %s", sc.Server.Label, c.Localize(sc.Err))
		return v
	}
	switch sc.Server.Kind {
	case ig.KindComfyUI:
		v.Message = c.T("%s answers: ComfyUI %s.", sc.Server.Label, sc.Version)
		if len(sc.Missing) > 0 {
			v.Details = append(v.Details, c.T("Node types it does not know (custom nodes to install, or a typo): %s.", strings.Join(sc.Missing, "; ")))
		}
		if len(sc.NoWorkflow) > 0 {
			v.Details = append(v.Details, c.T("Workflows of enabled models that are not stored: %s.", strings.Join(sc.NoWorkflow, ", ")))
		}
	default:
		served := strings.Join(sc.Served, ", ")
		if served == "" {
			served = c.T("none")
		}
		v.Message = c.T("%s answers and serves: %s.", sc.Server.Label, served)
		if len(sc.NotServed) > 0 {
			v.Details = append(v.Details, c.T("Enabled models it does not serve: %s.", strings.Join(sc.NotServed, ", ")))
		}
	}
	v.OK, v.Warn = len(v.Details) == 0, len(v.Details) > 0
	return v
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
	MinRefs     int
	MaxRefs     int
	MaxUnits    int
	JS          string
	// Fal: the model runs on fal (the key matters); Local: on a local server (ServerLabel;
	// ServerProblem: why it cannot take a job now); Free: a local model at $0; OwnSize: the
	// workflow sets the size itself; Fill: a ComfyUI workflow with several image inputs (the
	// last reference fills the missing ones).
	Fal, Local, Free, OwnSize, Fill bool
	ServerLabel, ServerProblem      string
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
		if md, ok = st.Default(); ok && v.Draft != nil && v.Draft.Sheet != "" {
			md = m.sheetModel(st, md)
		}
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
		v.Local, v.Fal = ig.IsLocal(v.Model.Provider), !ig.IsLocal(v.Model.Provider)
		if v.Local {
			sv, ok := st.Server(v.Model.Server)
			v.ServerLabel = v.Model.Server
			switch {
			case !ok:
				v.ServerProblem = c.T("The local server of this model is no longer in the settings: jobs are refused.")
			case !sv.Enabled:
				v.ServerLabel = sv.Label
				v.ServerProblem = c.T("The local server %s is disabled: jobs are refused until an owner enables it.", sv.Label)
			default:
				v.ServerLabel = sv.Label
			}
			v.Free = v.Model.PriceMicros == 0
		}
	}
	if v.HasModel {
		caps := v.Family.Caps
		v.Images = in.Images
		if v.Images < 1 || v.Images > caps.MaxImages {
			v.Images = min(2, caps.MaxImages)
			if v.Draft != nil && v.Draft.Sheet == unitsprite.SheetEffects {
				v.Images = 1
			}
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
		v.OwnSize = caps.OwnSize
		for _, s := range caps.Sizes {
			if caps.OwnSize {
				break
			}
			v.Sizes = append(v.Sizes, option{Value: s.String(), Label: s.Label(), Selected: s.W == p.Width && s.H == p.Height})
		}
		v.CanAlpha = caps.Transparency
		black := v.Draft != nil && v.Draft.Sheet == unitsprite.SheetEffects // effects are drawn on black
		v.Transparent = caps.Transparency && (p.Transparent || first && !black)
		if v.Draft != nil && first {
			v.Prompt = promptSkeleton(v.Draft, v.Transparent)
		}
		v.MinRefs, v.MaxRefs = caps.MinReferences, caps.MaxReferences
		v.Fill = v.Model.Provider == ig.KindComfyUI && caps.MaxReferences > 1
		if v.Draft != nil && in.Refs == nil && caps.MaxReferences == 0 { // a text-only model: nothing proposed is ticked
			for i := range v.Draft.Refs {
				v.Draft.Refs[i].Checked = false
			}
		}
		v.Price, v.PriceMicros, v.DoubleAt = usd(c, v.Model.PriceMicros), v.Model.PriceMicros, caps.DoubleAt
		v.Listed = v.Family.PriceListed && v.Family.Price == v.Model.PriceMicros
		est := p
		if caps.PixelSized() || caps.OwnSize {
			est.Resolution = ""
		}
		v.Estimate = usd(c, ig.Estimate(v.Model, v.Family, v.Images, est))
	}
	p := m.mux.NewPage(r, c, c.T("Generate images"), web.Crumb{Label: c.T("Image generation"), Href: path},
		web.Crumb{Label: c.T("Generate")})
	p.Path = path
	switch {
	case v.Draft != nil && v.Draft.Sheet != "" && v.Local:
		p.Lead = c.T("Your image server %s draws one sheet of the unit's battle animation from the text and the references proposed below; on the job's page, the chosen one goes into the draft, which cuts it out.", v.ServerLabel)
	case v.Draft != nil && v.Draft.Sheet != "":
		p.Lead = c.T("The provider draws one sheet of the unit's battle animation from the text and the references proposed below. Each image costs money; on the job's page, the chosen one goes into the draft, which cuts it out.")
	case v.Local && v.Draft != nil:
		p.Lead = c.T("Your image server %s draws from the text and the references proposed below; on the job's page, \"Use as artwork\" or \"Use as alternate artwork\" puts the chosen one into the draft.", v.ServerLabel)
	case v.Local:
		p.Lead = c.T("Your image server %s draws from the text and the reference images, if the model takes any; the images come back on the job's page.", v.ServerLabel)
	case v.Draft != nil:
		p.Lead = c.T("The provider draws from the text and the references proposed below. Each image costs money; on the job's page, \"Use as artwork\" or \"Use as alternate artwork\" puts the chosen one into the draft.")
	default:
		p.Lead = c.T("The provider draws from the text and the reference images: the illustrations of game units, your own images, or both. Each image costs money; the images come back on the job's page.")
	}
	if v.Draft != nil && v.Draft.Sheet != "" {
		webadmin.Guide(p, c.T("The text is ready: only add what the artwork does not show well, such as the weapon. Keep the grid and the poses as they are, the animation counts on them."), web.MoodNeutral)
	} else {
		webadmin.Guide(p, c.T("Say who the character is, then the pose, then the light. Two images are enough for a first try."), web.MoodNeutral)
	}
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
		if sheetOf(in.Slot) != "" {
			in.Params.Reasoning = sheetReasoning
		}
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
