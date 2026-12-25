// Package atelier is the "Workshop" module of the web admin (batches AT1 and AT2,
// docs/web/workshop.md): content the game does not have, created from a template and kept as a
// draft (internal/workshop), its files uploaded or copied from the game, and publication in one
// go (overlay, published files), followed by the controlled restart.
//
//	GET  /workshop                          contents by kind and by state, publications
//	GET  /workshop/new?kind=&template=  form for new content (content.write; &dungeon= or
//	                                       &zone=: the location of a new mission or dungeon,
//	                                       batch AT7b)
//	POST /workshop/new                  create the draft (content.write; attached files:
//	                                       40 MiB in all, batch UN1)
//	GET  /workshop/publish                  preview of the publication (import)
//	POST /workshop/publish                  publish (import, sensitive mode)
//	GET  /workshop/{id}                     one content: form, dry-run verdict, files
//	POST /workshop/{id}                     save the draft (content.write; attached files:
//	                                       40 MiB)
//	POST /workshop/{id}/delete           delete a never-published draft (content.write)
//	POST /workshop/{id}/file             upload a file (content.write, 9 MiB)
//	POST /workshop/{id}/copy              copy a file from the game (content.write)
//	POST /workshop/{id}/copy-template       copy the missing files from the template
//	                                       (content.write, batch AT5)
//	GET  /workshop/{id}/file/{slot}      the uploaded or published file (preview)
//	GET  /workshop/{id}/preview/{name}        a unit: its composed animation (idle, atk, move)
//	                                       or its artwork (batch AT5); portrait or thumbnail
//	                                       taken from the artwork
//	                                       (?square=x,y,side&element=, batch UN2); the sprite,
//	                                       or an animation generated from it (sprite,
//	                                       sprite-<seq>?sprite_<setting>=, batch UN5)
//	POST /workshop/{id}/duplicate        a new draft with the same values and files (next.go)
//	GET  /workshop/{id}/next/gate             choose the gate whose pool receives a unit
//	GET  /workshop/{id}/next/player           choose the player who receives a creation
//	GET  /workshop/guide/{file}          the numbered guide, the layer or the sheet of a model to repaint
//	                                       (guide_<model>.png, layer_…, sheet_…, batch UN6)
package workshop

import (
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// Service is the workshop, built when the routes are mounted (once all the module
	// factories have run: the shared overlay is set).
	Service func() *core.Service
	Log     *slog.Logger
	// Diag gives the checklist of a draft and the usual figures of a rarity (internal/diag); nil:
	// one of its own, without the game's catalog.
	Diag *diag.Service
	// Catalog is the game's units, for "start from an existing unit"; nil: none.
	Catalog func() *catalog.Snapshot
	// HasFile reports whether content/<rel> is served (the pictures of the cards); nil: none.
	HasFile func(rel string) bool
	// Generation links the draft page to the AI image generation (batches IG3 and IG6); nil:
	// BF_IMAGEGEN off, no link.
	Generation Generation
}

// Generation is the AI image generation seen from the draft page (docs/web/imagegen.md § "From
// a workshop draft"): this module does not import it, cmd/bfserver plugs it in.
type Generation interface {
	// DraftJobs returns the number of generation jobs bound to draft id.
	DraftJobs(ctx context.Context, id int64) (int, error)
	// GenerateURL returns the generation form for the slot of target path slot of draft id;
	// JobsURL, the list of the jobs of draft id.
	GenerateURL(id int64, slot string) string
	JobsURL(id int64) string
}

type module struct {
	cfg  Config
	log  *slog.Logger
	mux  *webadmin.Mux
	once sync.Once
	s    *core.Service
}

// Module is the "Workshop" module, registered by cmd/bfserver/web_workshop.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.cfg.Diag == nil {
		m.cfg.Diag = diag.New(diag.Config{Workshop: m.svc, Log: m.log, Started: time.Now().Unix()})
	}
	if m.cfg.Catalog == nil {
		m.cfg.Catalog = func() *catalog.Snapshot { return nil }
	}
	if m.cfg.HasFile == nil {
		m.cfg.HasFile = func(string) bool { return false }
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/workshop/templates"); err != nil {
			panic("atelier module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "workshop", Group: webadmin.GroupGame, Label: tr.N("Workshop"), Icon: "image", Path: "/workshop",
		Order: 90, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskCreate, Order: 10, Icon: "pencil"}}}
}

// maxUpload is one uploaded file, plus the form envelope.
const maxUpload = core.MaxFileBytes + 1<<20

// maxForm is the form of a content item and its attached files (batch UN1: the eight files
// of a unit at once, 8 MiB each at most; the game's are under 2 MiB).
const maxForm = 40 << 20

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/workshop", adminauth.PermView, m.list)
	mux.Page("/workshop/new", adminauth.PermContentWrite, m.newForm)
	// Batch 135: the form of an item or a ticket can attach its icon (multipart).
	// Batch UN1: and the files of its slots, all at once.
	mux.Upload("/workshop/new", adminauth.PermContentWrite, maxForm, false, m.create)
	mux.Page("/workshop/publish", adminauth.PermImport, m.preview)
	mux.Sensitive("/workshop/publish", adminauth.PermImport, m.publish)
	mux.Page("/workshop/published/{id}", adminauth.PermView, m.published)
	// The journey of a unit (journey.go).
	mux.Page("/workshop/unit/new", adminauth.PermContentWrite, m.unitNew)
	mux.Action("/workshop/unit/new", adminauth.PermContentWrite, m.unitCreate)
	mux.Page("/workshop/{id}/step/{step}", adminauth.PermView, m.step)
	mux.Upload("/workshop/{id}/step/{step}", adminauth.PermContentWrite, maxForm, false, m.stepSave)
	mux.Page("/workshop/{id}", adminauth.PermView, m.content)
	mux.Upload("/workshop/{id}", adminauth.PermContentWrite, maxForm, false, m.save)
	mux.Action("/workshop/{id}/delete", adminauth.PermContentWrite, m.remove)
	mux.Action("/workshop/{id}/duplicate", adminauth.PermContentWrite, m.duplicate)
	mux.Page("/workshop/{id}/next/gate", adminauth.PermContentWrite, m.pickGate)
	mux.Page("/workshop/{id}/next/player", adminauth.PermPlayersWrite, m.pickPlayer)
	mux.Upload("/workshop/{id}/file", adminauth.PermContentWrite, maxUpload, false, m.deposit)
	mux.Action("/workshop/{id}/copy", adminauth.PermContentWrite, m.copyFile)
	mux.Action("/workshop/{id}/copy-template", adminauth.PermContentWrite, m.copyModel)
	mux.Page("/workshop/{id}/file/{slot}", adminauth.PermView, m.fileData)
	mux.Page("/workshop/{id}/preview/{name}", adminauth.PermView, m.unitPreview)
	mux.Page("/workshop/guide/{file}", adminauth.PermView, m.guide) // batch UN6
}

// svc is the workshop (built once, on first use).
func (m *module) svc() *core.Service {
	m.once.Do(func() {
		if m.cfg.Service != nil {
			m.s = m.cfg.Service()
		}
		if m.s == nil {
			m.s = core.New(core.Config{})
		}
	})
	return m.s
}

func actorOf(c *webadmin.Ctx) core.Actor {
	return core.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"created":       tr.N("Draft created: nothing goes into the game before \"Publish\"."),
	"started":       tr.N("The draft is saved. You can stop at any step and come back from the workshop."),
	"duplicated":    tr.N("Here is the copy, as a draft: give it its own name. The original has not changed."),
	"saved":         tr.N("Draft saved and validated as a dry run: nothing goes into the game before \"Publish\"."),
	"unchanged":     tr.N("Nothing to save: the form is identical to the draft."),
	"deleted":       tr.N("Draft deleted."),
	"file":          tr.N("File uploaded: it waits for the publication (the game does not serve it yet)."),
	"created-icon":  tr.N("Draft created with the uploaded icon: nothing goes into the game before \"Publish\". Its dimensions are compared with the template's in \"Files\"."),
	"icon":          tr.N("Draft saved with the uploaded icon: it waits for the publication (the game does not serve it yet). Its dimensions are compared with the template's in \"Files\"."),
	"template":      tr.N("Template files copied: they wait for the publication (the game does not serve them yet)."),
	"created-files": tr.N("Draft created with the uploaded files: nothing goes into the game before \"Publish\". Their dimensions are checked in \"Files\"."),
	"files-sent":    tr.N("Draft saved with the uploaded files: they wait for the publication (the game does not serve them yet)."),
	// Batch UN1: the files stored in their slots (they are in the files step).
	"created-stored": tr.N("Draft created, its files stored in their slots and renamed to its id: nothing goes into the game before \"Publish\"."),
	"stored":         tr.N("Draft saved, the attached files stored in their slots: they wait for the publication (the game does not serve them yet)."),
	"battle":         tr.N("Battle saved in the draft by the wave editor: it goes with the mission at \"Publish\"."),
	// Batches IG3 and IG6: an AI candidate put into its slot.
	"imagegen": tr.N("Generated image put into its slot, fitted to the reference size: the files and frames taken from it were redone. It waits for the publication (the game does not serve it yet)."),
	// Lots AA4 and AA5: the "Withdraw the alternate artwork" dialog.
	"alt-unpublish": tr.N("Offer of the alternate artwork closed in the draft: the Merit Shop stops selling it after \"Publish\" and the restart; the players keep it."),
	"alt-delete":    tr.N("Alternate artwork deleted in the draft: at \"Publish\", it is taken from its holders (refund and gift as chosen: see the preview of the publication)."),
	// Batch UN4: the battle animation imported frame by frame, or adjusted.
	"created-imported":     tr.N("Draft created, its battle animation imported frame by frame: the sprite sheet, the frame layout and the sequences are stored in their slots, and the preview composes them. Nothing goes into the game before \"Publish\"."),
	"created-imported-gif": tr.N("Draft created, its battle animation imported frame by frame, with a warning for the GIF: all-or-nothing transparency, and a flattened additive blending loses its light there (see \"Frame by frame\"). Nothing goes into the game before \"Publish\"."),
	"imported":             tr.N("Images imported: the sprite sheet, the frame layout and the sequences of the battle animation are stored in their slots, and the preview composes them. Nothing goes into the game before \"Publish\"."),
	"imported-gif":         tr.N("Images imported, with a warning for the GIF: all-or-nothing transparency, and a flattened additive blending loses its light there (see \"Frame by frame\"). The preview composes the animation; nothing goes into the game before \"Publish\"."),
	"rule":                 tr.N("Animation settings saved: the anchor and the durations are in its sequence, and the preview follows them."),
	// Batch UN5: the battle animation generated from a sprite.
	"created-sprite": tr.N("Draft created, its battle animation generated from the sprite: the sprite sheet, the frame layout and the sequences are stored in their slots, the bolt strikes at the template's hits. Nothing goes into the game before \"Publish\"."),
	"sprite":         tr.N("Animation generated from the sprite: the sprite sheet, the frame layout and the sequences are remade, and the preview composes them. Nothing goes into the game before \"Publish\"."),
	// Batch IG7: the battle animation made from pose sheets.
	"created-poses":       tr.N("Draft created, its battle animation made from the pose sheets, the attack timed on the template's hits: the sprite sheet, the frame layout and the sequences are stored in their slots. Nothing goes into the game before \"Publish\"."),
	"poses":               tr.N("Animation made from the pose sheets: the sprite sheet, the frame layout and the sequences are remade, and the preview composes them. Nothing goes into the game before \"Publish\"."),
	"created-poses-sheet": tr.N("Draft created with its pose sheet. The battle animation is made once the idle sheet and the attack sheet are both there."),
	"poses-sheet":         tr.N("Pose sheet kept in the draft. The battle animation is made once the idle sheet and the attack sheet are both there."),
	// Batch UN6: the model's sheet repainted.
	"created-repaint": tr.N("Draft created with the template's sprite sheet repainted, checked: it is stored with the template's frame layout and animations. Nothing goes into the game before \"Publish\"."),
	"repaint":         tr.N("Repainted sprite sheet checked and stored, with the template's frame layout and animations; the preview composes it. Nothing goes into the game before \"Publish\"."),
}

// page is a page of the section, with the "Workshop" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Workshop"), Href: "/workshop"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/workshop"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg) + repaintNotice(r, c) // batch UN6: what the repaint check saw
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "workshop/"+name, p)
}

// messageView is a message page.
type messageView struct {
	Icon, Title, Text, Href, Link string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	p := m.page(r, c, v.Title)
	p.Data = v
	m.render(w, r, status, "message", p)
}

func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if errors.Is(err, core.ErrNotFound) {
		m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Not found"),
			Text: c.T("This workshop content does not exist (or no longer exists)."), Href: "/workshop", Link: c.T("Back to the workshop")})
		return
	}
	m.log.Error("atelier: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

// disabled reports that the overlay is disabled (BF_BALANCE_ROOT empty): the workshop
// cannot write anything.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.svc().Enabled() {
		return false
	}
	m.message(w, r, c, http.StatusOK, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the workshop publishes through the balance overlay, which is disabled. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")})
	return true
}

func pathID(r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n, err == nil && n > 0
}

// ---- one content item --------------------------------------------------------------------

type fieldView struct {
	core.Field
	Value  string
	Error  string
	Locked bool
	// PickKind is the value of data-pick (the kind of the selector, restricted by PickBy;
	// "images:<dossier>" for an image field, batch 135).
	PickKind string
	// WorkshopPick is what the selector offers from the workshop (core.PickWorkshop: "all",
	// "published" for the template, "": nothing): data-pick-atelier, and data-pick-atelier-publies.
	WorkshopPick string
	// CanUpload means the file field <Name>_file is offered; UploadError is its rejection;
	// Accept and UploadLabel are the file type it takes (PNG, or JPEG for a dungeon's battle
	// background, batch AT7b).
	CanUpload   bool
	UploadError string
	Accept      string
	UploadLabel string
}

// sectionView is a part of the form (an item's recipe, batch AT4b), rendered in its own field
// group. Batch UN1: Open, a collapsed section (Section.Collapsed) that must be opened (an error,
// a chosen value); Folds, its collapsed groups (Field.Fold).
type sectionView struct {
	core.Section
	Fields []fieldView
	Open   bool
	Folds  []foldView
}

// foldView is a collapsed group of fields of a section (the fields of a copied skill);
// When: "field=value" that opens it (the script follows the field); Open: open at render time.
type foldView struct {
	Title, When string
	Open        bool
	Fields      []fieldView
}

// modelView is the "Start from another template" form of new content.
type modelView struct {
	Label, Pick, Value string
	// WorkshopPick is like fieldView.WorkshopPick ("published": the workshop's published content).
	WorkshopPick string
}

// altWithdrawView is the dialog that withdraws a published alternate artwork.
type altWithdrawView struct {
	OfferOpen bool // its published offer is open (sold)
	Deleting  bool // the draft already deletes it (applied at "Publish")
	Gifts     []core.Option
}

type contentView struct {
	Info   core.KindInfo
	Draft  *core.Draft // nil: new content
	New    bool
	Fields []fieldView
	// Sections are the parts of the form (KindInfo.Sections), their fields removed from Fields.
	Sections  []sectionView
	Errors    []core.FieldError
	Revision  int64
	Judgment  *core.Judgment
	CanWrite  bool
	CanDelete bool
	Enabled   bool
	// Model is nil except for new content of a kind that starts from a template.
	Model *modelView
	// Multipart reports whether the form attaches a file (uploaded icon, batch 135).
	Multipart bool
	// WorkshopID is data-pick-atelier for image fields (0: new content): the selector also
	// offers the workshop's files (published, and pending for this content); and for entity
	// selectors: they also offer the workshop's content, except this one.
	WorkshopID int64
	// CopyModel counts the requested files that are missing and that the template has ("Copy
	// from the template", batch AT5).
	CopyModel int
	// Unit is the preview of a unit (batch AT5); nil for other kinds and for new content.
	Unit *unitView
	// AltWithdraw is the "Withdraw the alternate artwork" dialog (lots AA4 and AA5): nil unless
	// the published content has one and the account may write.
	AltWithdraw *altWithdrawView
	// Fight is the battle of a mission (batch AT7b); nil for other kinds and for new content.
	Fight *core.FightSummary
	// Gen links the draft to the AI image generation (batches IG3 and IG6); nil: off, or no slot
	// it can fill.
	Gen *genView
	// Children are "New mission in this dungeon", "New dungeon in this area" (batch AT7b): the
	// link and its text.
	Children []childLink
	// Batch UN1: the flow. Steps: the form steps; Rail: all of them, with the preview and
	// "Publish" (PreviewNum, PublishNum); CopyChecked: the "copy from the template" box checked.
	Steps                  []stepView
	Rail                   []railItem
	PreviewNum, PublishNum int
	CopyChecked            bool
	// CanPublish reports whether the account publishes (import right); Pending: the content
	// items waiting for "Publish".
	CanPublish bool
	Pending    int
	// text puts a text of the workshop (internal/workshop) in the language of the request; lang
	// is that language ("": English).
	text func(i18n.Msg) string
	lang string
	// Warned reports that a file is accepted with a warning (batch UN3): the verdict says so.
	Warned bool
	// Crop is the crop of a unit (batch UN2: square of the portrait and thumbnail, squad strip);
	// nil for other kinds.
	Crop *cropView
	// AltCrop is the crop of the alternate artwork (lots AA4 and AA5: its square); nil without
	// an alternate artwork file, its text field then in the form.
	AltCrop *cropView
	// Frames is the frame-by-frame import of a unit's battle animation (batch UN4); nil for
	// other kinds.
	Frames *framesView
	// Sprite: the battle animation generated from a sprite (batch UN5); nil for the other kinds.
	Sprite *spriteView
	// Poses: the battle animation made from pose sheets (batch IG7); nil for the other kinds.
	Poses *posesView
	// Repaint is the model's sheet to repaint (batch UN6); nil for the other kinds.
	Repaint *repaintView
	// Art is the address of its picture ("": none).
	Art string
	// Check is the checklist of the draft (readiness.go); nil: new content, or overlay disabled.
	Check *checkView
	// Step is the current page of the journey of a unit (journey.go); "": everything on one page.
	Step string
}

// childLink is a link to new content placed inside this one.
type childLink struct{ Href, Text string }

// unitView is the preview of a unit: its composed battle animation, its artwork placed by its
// frames on the unit page and summon screens (640 × 960), the squad crop.
type unitView struct {
	Seqs         []seqView
	Detail       *frameView
	Summon       *frameView
	Home         *frameView
	ImageW       int
	ImageH       int
	Illustration string // the artwork URL
}

type seqView struct{ Name, Label, Src string }

// frameView is a frame (x, y, width, height).
type frameView struct{ X, Y, W, H float64 }

// frameOf returns the frame read from value (nil: unreadable).
func frameOf(value string) *frameView {
	var v []float64
	for _, p := range strings.Split(value, ",") {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil
		}
		v = append(v, f)
	}
	if len(v) < 4 || v[2] <= 0 || v[3] <= 0 {
		return nil
	}
	return &frameView{v[0], v[1], v[2], v[3]}
}

// seqLabels name the battle sequences of a unit in its preview.
var seqLabels = map[string]i18n.Msg{"idle": tr.N("Idle"), "atk": tr.N("Attack"), "move": tr.N("Move")}

// unitPreviewView returns the preview of unit d (nil: it is not one).
func (m *module) unitPreviewView(r *http.Request, c *webadmin.Ctx, d *core.Draft) *unitView {
	if d == nil || d.Kind != "unit" {
		return nil
	}
	s := m.svc()
	base := "/workshop/" + strconv.FormatInt(d.ID, 10) + "/preview/"
	v := &unitView{Illustration: base + core.PreviewIllustration, Detail: frameOf(d.Form.Get("frame_sheet")),
		Summon: frameOf(d.Form.Get("frame_summon")), Home: frameOf(d.Form.Get("frame_squad"))}
	for _, seq := range s.UnitPreviewSequences(r.Context(), d) {
		label := seq
		if msg, ok := seqLabels[seq]; ok {
			label = c.Text(msg)
		}
		v.Seqs = append(v.Seqs, seqView{Name: seq, Label: label, Src: base + seq})
	}
	v.ImageW, v.ImageH, _ = s.IllustrationSize(r.Context(), d)
	return v
}

// addToSection puts field fv in the section it names (created in the order of
// info.Sections); an unknown section: the main form.
func (v *contentView) addToSection(info core.KindInfo, fv fieldView) {
	for i := range v.Sections {
		if v.Sections[i].ID == fv.Section {
			v.Sections[i].Fields = append(v.Sections[i].Fields, fv)
			return
		}
	}
	for _, sec := range info.Sections {
		if sec.ID == fv.Section {
			v.Sections = append(v.Sections, sectionView{Section: sec, Fields: []fieldView{fv}})
			slices.SortStableFunc(v.Sections, func(a, b sectionView) int {
				return slices.IndexFunc(info.Sections, func(s core.Section) bool { return s.ID == a.ID }) -
					slices.IndexFunc(info.Sections, func(s core.Section) bool { return s.ID == b.ID })
			})
			return
		}
	}
	v.Fields = append(v.Fields, fv)
}

// dropField takes field name out of the form's sections (an editor shows it instead).
func (v *contentView) dropField(name string) {
	for i := range v.Sections {
		v.Sections[i].Fields = slices.DeleteFunc(v.Sections[i].Fields, func(f fieldView) bool { return f.Name == name })
	}
	v.Fields = slices.DeleteFunc(v.Fields, func(f fieldView) bool { return f.Name == name })
}

// ErrFor returns the error of field name.
func (v contentView) ErrFor(name string) string {
	for _, e := range v.Errors {
		if e.Field == name {
			return v.tx(e.Msg)
		}
	}
	return ""
}

// tx returns a text of the workshop in the language of the request (English without one).
func (v contentView) tx(m i18n.Msg) string {
	if v.text == nil {
		return m.String()
	}
	return v.text(m)
}

// decimal writes a decimal number (formatted with a point) in the language of the request:
// a decimal comma in French.
func (v contentView) decimal(s string) string {
	if v.lang == "fr" {
		return strings.Replace(s, ".", ",", 1)
	}
	return s
}

// viewOf builds what the page of a content shows, the steps of its form included.
func (m *module) viewOf(r *http.Request, c *webadmin.Ctx, k core.Kind, d *core.Draft, form core.Form, errs []core.FieldError, j *core.Judgment) contentView {
	info := k.Info()
	v := contentView{text: c.Text, lang: c.Lang, Info: info, Draft: d, New: d == nil, Errors: errs, Judgment: j, Enabled: m.svc().Enabled(),
		CanWrite: c.Account.Can(adminauth.PermContentWrite), CanPublish: c.Account.Can(adminauth.PermImport),
		CopyChecked: r.Method == http.MethodPost && r.PostFormValue(core.CopyModelField) != ""}
	if d != nil {
		v.Revision = d.Revision
		v.CanDelete = v.CanWrite && !d.IsPublished()
		v.WorkshopID = d.ID
		v.Art = m.artOf(d)
		v.Unit = m.unitPreviewView(r, c, d)
		v.Fight = m.svc().MissionFightSummary(r.Context(), d)
		v.Gen = m.genOf(r, c, d, v.Enabled)
		if d.IsPublished() && d.Published.Get("alt_art") == "1" && v.CanWrite && v.Enabled { // lots AA4 and AA5
			v.AltWithdraw = &altWithdrawView{OfferOpen: d.Published.Get("alt_offer") == "1", Deleting: form.Get("alt_withdraw") == "delete" && form.Get("alt_art") != "1",
				Gifts: core.AltGiftOptions()}
		}
		switch d.Kind {
		case "zone":
			v.Children = []childLink{{"/workshop/new?kind=dungeon&zone=" + d.Ident, c.T("New dungeon in this area")}}
		case "dungeon":
			v.Children = []childLink{{"/workshop/new?kind=mission&dungeon=" + d.Ident, c.T("New mission in this dungeon")}}
		}
	}
	if j != nil {
		for _, f := range j.Files {
			if f.State == core.FileMissing && f.File == nil && f.Slot.Model != "" && !f.Slot.Generated {
				v.CopyModel++
			}
		}
	}
	for _, f := range info.Fields {
		if f.Hidden {
			continue // kept by the kind (a mission's battle: the wave editor)
		}
		fv := fieldView{Field: f, Value: form.Get(f.Name), Error: v.ErrFor(f.Name), PickKind: f.Pick, WorkshopPick: core.PickWorkshop(info, f)}
		fv.Locked = f.ReadOnly || (f.Type == core.FieldID && d != nil && d.IsPublished())
		if by := form.Get(f.PickBy); f.PickBy != "" && by != "" {
			fv.PickKind = f.Pick + ":" + by
		}
		if f.Images != "" {
			fv.PickKind = "images:" + f.Images
		}
		if f.Upload != "" && f.Images != "" && v.CanWrite && v.Enabled {
			fv.CanUpload, v.Multipart = true, true
			fv.UploadError = v.ErrFor(f.Name + core.UploadSuffix)
			fv.Accept, fv.UploadLabel = "image/png", c.T("or upload a PNG")
			if f.FileType == core.SlotJPG {
				fv.Accept, fv.UploadLabel = "image/jpeg", c.T("or upload a JPEG")
			}
		}
		if f.Section != "" {
			v.addToSection(info, fv)
		} else {
			v.Fields = append(v.Fields, fv)
		}
		if d == nil && f.Name == info.ModelField && f.Type == core.FieldPick {
			v.Model = &modelView{Label: c.Text(f.Label), Pick: f.Pick, Value: form.Get(f.Name), WorkshopPick: fv.WorkshopPick}
		}
	}
	// Batch UN1: the requested files (the validation, or the new form), then the flow.
	var slots []core.SlotState
	var fileProblems []string
	switch {
	case j != nil:
		slots = j.Files
		for _, p := range j.FileProblems {
			fileProblems = append(fileProblems, c.Text(p))
		}
	case d != nil:
		if jj, err := m.svc().Judge(r.Context(), d); err == nil {
			slots = jj.Files
		}
	case v.Enabled:
		slots, _ = m.svc().FormSlots(r.Context(), info.ID, form)
	}
	for _, st := range slots {
		if st.File == nil && st.State == core.FileMissing && st.Slot.Model != "" && !st.Slot.Generated && d != nil && j == nil {
			v.CopyModel++
		}
	}
	v.Crop = m.cropOf(r, &v, d, form)
	if v.AltCrop = m.altCropOf(r, &v, d, form); v.AltCrop != nil {
		v.dropField("alt_square") // the editor replaces its text field
	}
	if v.Frames = m.framesOf(r, &v, d, form); v.Frames != nil && v.CanWrite {
		v.Multipart = true // batch UN4: the import images go with the form
	}
	if v.Sprite = m.spriteOf(r, &v, d, form); v.Sprite != nil && v.CanWrite {
		v.Multipart = true // batch UN5: the sprite goes with the form
	}
	if v.Poses = m.posesOf(r, &v, d, form); v.Poses != nil && v.CanWrite {
		v.Multipart = true // batch IG7: the sheets go with the form
	}
	if v.Repaint = m.repaintOf(r, &v, d, form); v.Repaint != nil && v.CanWrite {
		v.Multipart = true // batch UN6: the repainted sheet goes with the form
	}
	m.buildSteps(&v, info, form, slots, fileProblems)
	for _, sv := range v.Steps {
		if sv.Files != nil && (sv.Files.Bulk || len(sv.Files.Groups) > 0) && v.CanWrite && v.Enabled {
			for _, g := range sv.Files.Groups {
				for _, row := range g.Rows {
					if row.Upload {
						v.Multipart = true
					}
				}
			}
		}
	}
	if drafts, err := m.svc().List(r.Context()); err == nil {
		for _, o := range drafts {
			if o.Pending() {
				v.Pending++
			}
		}
	}
	if d != nil && j != nil {
		m.readiness(r, c, &v, d, j)
	}
	return v
}

func (m *module) contentPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, k core.Kind, d *core.Draft,
	form core.Form, errs []core.FieldError, j *core.Judgment, problem string) {
	if step := r.PathValue("step"); step != "" && d != nil { // a refusal in the journey stays in the journey
		m.stepPage(w, r, c, status, k, d, form, errs, j, problem, step)
		return
	}
	v := m.viewOf(r, c, k, d, form, errs, j)
	info := v.Info
	title := c.T("New: %s", strings.ToLower(c.Text(info.Label)))
	crumb := web.Crumb{Label: c.T("New")}
	if d != nil {
		title = d.Name()
		crumb = web.Crumb{Label: title}
	}
	p := m.page(r, c, title, crumb)
	p.Lead = c.Text(purposes[info.ID].Text)
	m.guideFor(p, c, v)
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "content", p)
}

// formOf returns the submitted form, field by field (id selector included).
func formOf(r *http.Request, info core.KindInfo) core.Form {
	f := core.Form{}
	for _, fd := range info.Fields {
		f[fd.Name] = strings.TrimSpace(r.PostFormValue(fd.Name))
	}
	if info.ID == "unit" || info.ID == "altart" {
		cropInputs(r, f) // batch UN2: the numeric crop fields; lots AA4 and AA5: the alternate square
	}
	if info.ID == "unit" {
		if tune, ok := spriteTune(r.PostForm); ok {
			f[core.SpriteTuneField] = tune // batch UN5: the sprite settings
		}
		if tune, ok := posesTune(r.PostForm); ok {
			f[core.PosesTuneField] = tune // batch IG7: the settings of the pose sheets
		}
	}
	return f
}

// filesOf returns the files attached to the form (fields <field>_file: the icon, batch 135;
// a dungeon's banner and background, batch AT7b), by field name; nil: none.
func filesOf(r *http.Request, k core.Kind) (map[string][]byte, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	var out map[string][]byte
	for _, fd := range core.UploadFields(k) {
		file, _, err := r.FormFile(fd.Name + core.UploadSuffix)
		if errors.Is(err, http.ErrMissingFile) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
		file.Close()
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string][]byte{}
		}
		out[fd.Name] = data
	}
	return out, nil
}

// rolesRefused reports that the chosen roles no longer match the uploaded files (batch UN1).
func rolesRefused() []core.FieldError {
	return []core.FieldError{{Field: core.BulkField, Msg: tr.N("The chosen roles no longer match the uploaded files: choose the files and their roles again.")}}
}

// refusedWith says the rejected form had attached files (files), which the browser does
// not keep.
func refusedWith(files map[string][]byte) i18n.Msg {
	if _, icon := files["icon"]; icon && len(files) == 1 {
		return tr.N("Nothing was saved. Attach the icon again: a browser does not keep the chosen file.")
	}
	return tr.N("Nothing was saved. Attach the files again: a browser does not keep the chosen files.")
}

func (m *module) newForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	s := m.svc()
	k, ok := s.Kind(r.URL.Query().Get("kind"))
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	// Batch AT7b: the place of new content ("New mission in this dungeon").
	preset := core.Form{}
	// URL parameter -> form field (the draft keeps its field names).
	for param, name := range map[string]string{"dungeon": "dungeon", "zone": "zone"} {
		if v := strings.TrimSpace(r.URL.Query().Get(param)); v != "" {
			preset[name] = v
		}
	}
	f, err := s.NewFormWith(r.Context(), k.Info().ID, strings.TrimSpace(r.URL.Query().Get("template")), preset)
	if err != nil {
		m.message(w, r, c, http.StatusConflict, messageView{Icon: "triangle-alert", Title: c.T("Cannot create new content"),
			Text: c.Localize(err), Href: "/workshop", Link: c.T("Back to the workshop")})
		return
	}
	m.contentPage(w, r, c, http.StatusOK, k, nil, f, nil, nil, "")
}

func (m *module) create(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	s := m.svc()
	// Reserved name: a kind can have its own "kind" field (the item, AT4).
	k, ok := s.Kind(r.PostFormValue("workshop_kind"))
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	f := formOf(r, k.Info())
	sent, err := sentOf(r, k)
	if errors.Is(err, errRoles) {
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, nil, f, rolesRefused(), nil, c.Text(refusedWith(nil)))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	icon := sent.Fields
	d, err := s.CreateWith(r.Context(), actorOf(c), k.Info().ID, f, sent)
	var input *core.InputError
	switch {
	case errors.As(err, &input):
		problem := ""
		if sentAny(sent) {
			problem = c.Text(refusedWith(icon))
			if sentCount(sent) > 0 {
				problem = c.Text(refusedWith(nil))
			}
		}
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, nil, f, input.Errors, nil, problem)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	code := "created"
	if icon != nil {
		code = "created-icon"
		if _, isIcon := icon["icon"]; !isIcon {
			code = "created-files"
		}
	}
	if sentCount(sent) > 0 || sent.CopyModel {
		code = "created-stored"
	}
	if fc := framesDone(sent.Frames, true); fc != "" && fc != "rule" {
		code = "created-" + fc
	}
	if spriteDone(nil, d) != "" {
		code = "created-sprite"
	}
	if pc := posesDone(nil, d); pc != "" {
		code = "created-" + pc
	}
	if rc := repaintDone(sent.Repaint); rc != "" {
		code = "created-" + rc
	}
	http.Redirect(w, r, "/workshop/"+strconv.FormatInt(d.ID, 10)+"?done="+code, http.StatusSeeOther)
}

// draft returns the content of the route, and its kind; otherwise the error page is written.
func (m *module) draft(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (*core.Draft, core.Kind, bool) {
	id, ok := pathID(r)
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return nil, nil, false
	}
	d, err := m.svc().Get(r.Context(), id)
	if err != nil {
		m.fail(w, r, c, err)
		return nil, nil, false
	}
	k, ok := m.svc().Kind(d.Kind)
	if !ok {
		m.fail(w, r, c, core.ErrNotFound)
		return nil, nil, false
	}
	return d, k, true
}

func (m *module) content(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	var j *core.Judgment
	if m.svc().Enabled() {
		var err error
		if j, err = m.svc().Judge(r.Context(), d); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	m.contentPage(w, r, c, http.StatusOK, k, d, d.Form, nil, j, "")
}

func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	rev, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	f := formOf(r, k.Info())
	if step := r.PathValue("step"); step != "" {
		f = stepForm(k.Info(), d.Form, f, step)
	}
	// Lots AA4 and AA5: the "Withdraw the alternate artwork" dialog.
	altAction := r.PostFormValue("alt_action")
	switch altAction {
	case "unpublish":
		core.AltUnpublish(f, time.Now())
	case "delete":
		core.AltDelete(f, r.PostFormValue("withdraw_refund") == "1", r.PostFormValue("withdraw_gift_type"), r.PostFormValue("withdraw_gift_count"))
	}
	// Batch UN2: "Restore the rule's proposal" (the square and the strip of the crop).
	if r.PostFormValue("crop") == "rule" {
		if cp, ok := m.svc().UnitCrop(r.Context(), d); ok && cp.Proposed {
			f["square"], f["frame_squad"] = cp.Proposal.Square.SquareText(), cp.Proposal.Band.BandText()
		}
	}
	// Lots AA4 and AA5: the same for the square of the alternate artwork.
	if r.PostFormValue("alt_crop") == "rule" {
		if cp, ok := m.svc().AltCrop(r.Context(), d); ok && cp.Proposed {
			f["alt_square"] = cp.Proposal.Square.SquareText()
		}
	}
	sent, err := sentOf(r, k)
	if errors.Is(err, errRoles) {
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, d, f, rolesRefused(), j, c.Text(refusedWith(nil)))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	icon := sent.Fields
	before := d.Revision
	nd, err := m.svc().SaveWith(r.Context(), actorOf(c), d.ID, rev, f, sent)
	var input *core.InputError
	var conflict *core.ConflictError
	switch {
	case errors.As(err, &input):
		problem := ""
		if sentAny(sent) {
			problem = c.Text(refusedWith(icon))
			if sentCount(sent) > 0 {
				problem = c.Text(refusedWith(nil))
			}
		}
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, d, f, input.Errors, j, problem)
		return
	case errors.As(err, &conflict):
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, http.StatusConflict, k, d, d.Form, nil, j,
			c.T("Conflict: this content was changed since this page was opened (another tab, another account). Nothing was saved: here is its current state."))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	switch {
	case repaintDone(sent.Repaint) != "" && !sameFiles(d, nd):
		code = repaintDone(sent.Repaint)
	case spriteDone(d, nd) != "":
		code = "sprite"
	case posesDone(d, nd) != "":
		code = posesDone(d, nd)
	case framesDone(sent.Frames, !sameFiles(d, nd) && sentCount(sent) == 0 && !sent.CopyModel) != "":
		code = framesDone(sent.Frames, !sameFiles(d, nd) && sentCount(sent) == 0 && !sent.CopyModel)
	case (sentCount(sent) > 0 || sent.CopyModel) && (nd.Revision != before || !sameFiles(d, nd)):
		code = "stored"
	case icon != nil && (nd.Revision != before || !sameFiles(d, nd)):
		code = "icon"
		if _, isIcon := icon["icon"]; !isIcon {
			code = "files-sent"
		}
	case nd.Revision == before:
		code = "unchanged"
	case altAction == "unpublish" || altAction == "delete":
		code = "alt-" + altAction
	}
	http.Redirect(w, r, m.after(r, d.ID, code), http.StatusSeeOther)
}

func (m *module) remove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	rev, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	if err := m.svc().Delete(r.Context(), actorOf(c), d.ID, rev); err != nil {
		var conflict *core.ConflictError
		status := http.StatusConflict
		if !errors.As(err, &conflict) && !d.IsPublished() {
			m.fail(w, r, c, err)
			return
		}
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, status, k, d, d.Form, nil, j, c.T("Deletion rejected: %s.", c.Localize(err)))
		return
	}
	http.Redirect(w, r, "/workshop?done=deleted", http.StatusSeeOther)
}

// fileResult is the content page after an upload (rejection shown at the top).
func (m *module) fileResult(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, d *core.Draft, k core.Kind, err error) {
	var fe *core.FileError
	if errors.As(err, &fe) {
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, d, d.Form, nil, j, c.T("File rejected: %s", fe.Msg))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, backTo(r, d.ID)+"?done=file#files", http.StatusSeeOther)
}

func (m *module) deposit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		m.fileResult(w, r, c, d, k, &core.FileError{Msg: tr.N("Choose a file to upload.")})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	_, err = m.svc().Deposit(r.Context(), actorOf(c), d.ID, r.PostFormValue("slot"), data, "upload")
	m.fileResult(w, r, c, d, k, err)
}

func (m *module) copyFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	_, err := m.svc().CopyGameFile(r.Context(), actorOf(c), d.ID, r.PostFormValue("slot"), r.PostFormValue("source"))
	m.fileResult(w, r, c, d, k, err)
}

func (m *module) copyModel(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	_, err := m.svc().CopyModelFiles(r.Context(), actorOf(c), d.ID)
	if err == nil {
		http.Redirect(w, r, backTo(r, d.ID)+"?done=template#files", http.StatusSeeOther)
		return
	}
	m.fileResult(w, r, c, d, k, err)
}

// unitPreview is the preview of a unit (batch AT5): its composed animation as an animated
// PNG, or its artwork; 404 if it has none (files missing or that do not compose).
func (m *module) unitPreview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var err error
	switch name := r.PathValue("name"); name {
	case core.PreviewPortrait, core.PreviewThumb: // batch UN2: a crop being tried, nothing saved
		q := r.URL.Query()
		data, err = m.svc().UnitCropImage(r.Context(), id, name, q.Get("square"), q.Get("element"))
	case core.PreviewAltPortrait, core.PreviewAltThumb: // lots AA4 and AA5: the alternate square being tried
		q := r.URL.Query()
		data, err = m.svc().AltCropImage(r.Context(), id, strings.TrimPrefix(name, "alt-"), q.Get("square"), q.Get("element"))
	case core.PreviewSprite, core.PreviewSprite + "-idle", core.PreviewSprite + "-move", core.PreviewSprite + "-atk":
		// Batch UN5: the kept sprite, or an animation generated with the tried settings.
		tune, _ := spriteTune(r.URL.Query())
		data, err = m.svc().UnitSpritePreview(r.Context(), id, strings.TrimPrefix(strings.TrimPrefix(name, core.PreviewSprite), "-"), tune)
	default:
		if what, ok := strings.CutPrefix(name, core.PreviewPoses+"-"); ok {
			// Batch IG7: a sheet, an animation made with the tried settings, a reference image.
			tune, _ := posesTune(r.URL.Query())
			data, err = m.svc().UnitPosesPreview(r.Context(), id, what, tune)
			break
		}
		data, err = m.svc().UnitPreview(r.Context(), id, name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(data)
}

func (m *module) fileData(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, f, err := m.svc().FileData(r.Context(), id, r.PathValue("slot"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := "text/plain; charset=utf-8"
	switch strings.ToLower(path.Ext(f.Path)) {
	case ".png":
		ctype = "image/png"
	case ".jpg", ".jpeg":
		ctype = "image/jpeg" // a dungeon's battle background (batch AT7b)
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Content-Disposition", "inline; filename=\""+path.Base(f.Path)+"\"")
	_, _ = w.Write(data)
}

// sameFiles reports whether the two states of the content have the same files (slot, hash).
func sameFiles(a, b *core.Draft) bool {
	if len(a.Files) != len(b.Files) {
		return false
	}
	for _, f := range a.Files {
		if g, ok := b.File(f.Slot); !ok || g.SHA != f.SHA {
			return false
		}
	}
	return true
}
