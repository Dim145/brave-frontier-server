// Package workshop is the content-creation workshop of the web admin (batches AT1 and AT2,
// docs/web/workshop.md): content that the game does not have (event tokens, then tickets,
// items…), created from a template, kept as a draft, and published in one go.
//
//   - Nothing goes out before "Publish": drafts are in the database (admin_workshop_drafts),
//     uploaded files in <balance_root>/workshop/uploads/<sha256> (through internal/storage:
//     disk or bucket), which the game does not serve.
//   - Publish, all or nothing: validation of the complete proposed state by the overlay
//     (overlay.Service.Validate), presence of each requested file, writing of the files
//     into <balance_root>/workshop/content/content/ (once each: a published file
//     is never replaced), writing of the overlay (overlay.Service.Write: versions,
//     audit), drafts marked published and publication recorded (admin_workshop_publications,
//     audit workshop.publish), then the controlled restart.
//   - The root <balance_root>/workshop/content is added last to the content roots
//     when it exists at startup (cmd/bfserver): it hides no game file.
//   - The directories of the code before 2026-12-06, <balance_root>/atelier/depot and
//     <balance_root>/atelier/contenu (and atelier/sprites), are never moved: every lookup tries
//     the English directory, then the old one; the old content root stays a content root; a
//     deletion removes the file where it is. This double read has no end date.
//     Without a publication, nothing is written and nothing changes for the game.
//   - Published content can be modified (new draft of its row) but not withdrawn.
package workshop

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// Workshop directories under the overlay (BF_BALANCE_ROOT). Each has the directory the code
// before 2026-12-06 created (…Legacy): read for good, never written, never moved.
const (
	// UploadDir holds the pending files, named by their SHA-256 digest.
	UploadDir       = overlay.WorkshopDir + "/uploads"
	UploadDirLegacy = overlay.WorkshopDirLegacy + "/depot"
	// ContentDir is the published content root (it contains content/…).
	ContentDir       = overlay.WorkshopDir + "/content"
	ContentDirLegacy = overlay.WorkshopDirLegacy + "/contenu"
)

// ContentRoot returns the content root the workshop publishes into, under the overlay root
// ("": overlay disabled).
func ContentRoot(root string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, filepath.FromSlash(ContentDir))
}

// contentRootsOf returns the workshop's content roots under the overlay root, the one it
// publishes into first, then the one of the code before 2026-12-06 (nil: overlay disabled).
func contentRootsOf(root string) []string {
	if root == "" {
		return nil
	}
	return []string{ContentRoot(root), filepath.Join(root, filepath.FromSlash(ContentDirLegacy))}
}

// ContentRoots returns the content roots roots, plus the roots of the files published by the
// workshop under the overlay root, last, those that exist (a content/ directory inside): they
// hide no game file, and never hold the same path (a published file is never replaced). added:
// a root was added. Without a publication, roots as it is.
func ContentRoots(roots []string, root string) (out []string, added bool) {
	out = roots
	for _, r := range contentRootsOf(root) {
		if st, err := storage.Stat(filepath.Join(r, "content")); err != nil || !st.IsDir() {
			continue
		}
		if slices.ContainsFunc(out, func(x string) bool { return filepath.Clean(x) == filepath.Clean(r) }) {
			continue
		}
		out = append(slices.Clone(out), r)
		added = true
	}
	return out, added
}

// PublishedFile reports whether content/<rel> is a file published by the workshop under the
// overlay root (in either of its content roots). It is served only from the startup after its
// publication (the Gates › Tickets page thus accepts an icon published before the restart).
func PublishedFile(root, rel string) bool {
	clean, ok := cleanRel(rel)
	if !ok {
		return false
	}
	for _, r := range contentRootsOf(root) {
		st, err := storage.Stat(filepath.Join(r, "content", filepath.FromSlash(clean)))
		if err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// firstExisting returns the first of paths that exists, otherwise the first one (the one
// written).
func firstExisting(paths ...string) string {
	for _, p := range paths {
		if _, err := storage.Stat(p); err == nil {
			return p
		}
	}
	return paths[0]
}

// Config is what the workshop reads from the server.
type Config struct {
	DB *db.DB
	// Overlay: the overlay (dry-run validation, writing, tables of the next startup);
	// disabled (BF_BALANCE_ROOT empty): the workshop is disabled too.
	Overlay *overlay.Service
	// GameRoots: the game's content roots (BF_ASSETS_DIRS), without the workshop's.
	GameRoots []string
	// GameHasName: does a file with this name exist anywhere under content/ (content index
	// built at startup)? nil: not checked.
	GameHasName func(name string) bool
	Log         *slog.Logger
	// Now: the clock (tests); nil: time.Now.
	Now func() time.Time
	// Kinds: the kinds; nil: DefaultKinds().
	Kinds []Kind
	// ArchivedMission: the archive fight of a mission (the fight copied from a template
	// mission, batch AT7b); nil: the live mission archiver.
	ArchivedMission func(id uint32) (packets.MissionRecord, bool)
	// CheckFight: the validation of a hand-made fight by its loader (the wave editor on a
	// workshop mission); nil: the live archiver's.
	CheckFight func(name string, text []byte, energies map[uint32]int32) string
}

// Service is the workshop.
type Service struct {
	cfg   Config
	log   *slog.Logger
	kinds []Kind
	// mu: one workshop write at a time (draft, upload, publication).
	mu sync.Mutex
	// unitFiles: the ids of the unit range for which a file exists in the content (batch
	// AT5); the name index is built at startup: collected once.
	unitFilesOnce sync.Once
	unitFiles     map[int64]bool
	// frames: the element frames of the thumbnails and the framing proposals (batch UN2).
	frames frameCache
}

// New prepares the workshop.
func New(cfg Config) *Service {
	s := &Service{cfg: cfg, log: cfg.Log, kinds: cfg.Kinds}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.kinds == nil {
		s.kinds = DefaultKinds()
	}
	return s
}

// Enabled reports whether the workshop can write (overlay set).
func (s *Service) Enabled() bool { return s != nil && s.cfg.Overlay.Enabled() }

// OverlayStamp returns the stamp of the overlay the dry runs read (overlay.Service.Stamp): a
// dry run of an unchanged draft stays right as long as it does not change.
func (s *Service) OverlayStamp() (string, error) { return s.cfg.Overlay.Stamp() }

// Root returns the overlay (BF_BALANCE_ROOT resolved).
func (s *Service) Root() string {
	if s.cfg.Overlay == nil {
		return ""
	}
	return s.cfg.Overlay.Root()
}

// RestartEnabled reports whether the controlled restart is allowed (BF_WEB_RESTART).
func (s *Service) RestartEnabled() bool { return s.cfg.Overlay.RestartEnabled() }

func (s *Service) now() time.Time {
	if s.cfg.Now != nil {
		return s.cfg.Now()
	}
	return time.Now()
}

// Kinds returns the kinds, in order.
func (s *Service) Kinds() []Kind { return s.kinds }

// Kind returns the kind with id id.
func (s *Service) Kind(id string) (Kind, bool) {
	id = canonKind(id)
	for _, k := range s.kinds {
		if k.Info().ID == id {
			return k, true
		}
	}
	return nil, false
}

// ---- drafts ----

// States of a content item.
const (
	StatePending   = "pending"   // never published
	StatePublished = "published" // published, nothing pending
	StateModified  = "modified"  // published, modified since
)

// Verdicts of a draft (last dry-run validation).
const (
	VerdictReady      = "ready"
	VerdictIncomplete = "incomplete"
	VerdictRefused    = "rejected"
)

// Draft is a workshop content item (its draft, and what of it is published).
type Draft struct {
	ID    int64
	Kind  string
	Ident string // the content id (the id field)
	Form  Form
	// Published: the published form (nil: never published).
	Published     Form
	Revision      int64
	Verdict       string
	VerdictText   string
	CreatedAt     int64
	CreatedBy     int64
	UpdatedAt     int64
	UpdatedBy     int64
	PublishedAt   int64
	PublicationID int64
	Files         []File
}

// File is a file uploaded for a slot of a content item.
type File struct {
	ID      int64
	DraftID int64
	Slot    string
	Path    string // relative to content/
	SHA     string
	Size    int64
	Width   int
	Height  int
	// Source: "upload" (uploaded), "copy:<game path>", or "generated" (taken from the
	// artwork of a unit, batch UN2).
	Source      string
	CreatedAt   int64
	CreatedBy   int64
	PublishedAt int64
}

// Published reports whether the file is published (written into the workshop root).
func (f File) Published() bool { return f.PublishedAt != 0 }

// IsPublished reports whether the content has been published.
func (d *Draft) IsPublished() bool { return d.Published != nil }

// Pending reports whether something awaits the next publication (new content, form changed
// since the publication, file uploaded since).
func (d *Draft) Pending() bool {
	if d.Published == nil || !d.Form.Equal(d.Published) {
		return true
	}
	for _, f := range d.Files {
		if !f.Published() {
			return true
		}
	}
	return false
}

// State returns StatePending, StatePublished or StateModified.
func (d *Draft) State() string {
	switch {
	case d.Published == nil:
		return StatePending
	case d.Pending():
		return StateModified
	}
	return StatePublished
}

// StateLabel returns the name of the state, shown in the admin.
func (d *Draft) StateLabel() i18n.Msg {
	switch d.State() {
	case StatePending:
		return tr.N("pending")
	case StateModified:
		return tr.N("published and modified")
	}
	return tr.N("published")
}

// File returns the file of the slot slot (false: none).
func (d *Draft) File(slot string) (File, bool) {
	for _, f := range d.Files {
		if f.Slot == slot {
			return f, true
		}
	}
	return File{}, false
}

// HasFile reports whether a file is uploaded or published for the slot slot (a unit's
// thumbnail in the list, batch UN1).
func (d *Draft) HasFile(slot string) bool {
	_, ok := d.File(slot)
	return ok
}

// Name returns the name of the content (field "name"), or its id.
func (d *Draft) Name() string {
	if n := d.Form.Get("name"); n != "" {
		return n
	}
	return d.Ident
}

// ErrNotFound: unknown draft.
var ErrNotFound = tr.Errorf("unknown workshop content")

// ConflictError: the draft has changed since the form was opened (revision).
type ConflictError struct{ Revision int64 }

func (e *ConflictError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the message, for the reader's language (i18n.Localize).
func (e *ConflictError) Unwrap() error {
	return tr.Errorf("this content has been modified since the form was opened (revision %d): reload the page", e.Revision)
}

// InputError: rejected fields.
type InputError struct{ Errors []FieldError }

func (e *InputError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the messages of the fields joined, for the reader's language (i18n.Localize).
func (e *InputError) Unwrap() error {
	var msgs []i18n.Msg
	for _, f := range e.Errors {
		msgs = append(msgs, f.Msg)
	}
	return &i18n.Error{Msg: joinMsgs(msgs)}
}

const draftColumns = "id, kind, ident, form, published_form, revision, verdict, verdict_text, created_at, created_by," +
	" updated_at, updated_by, published_at, publication_id"

const fileColumns = "id, draft_id, slot, path, sha256, size, width, height, source, created_at, created_by, published_at"

func readDrafts(res db.Result) (out []*Draft, err error) {
	defer db.Recover(&err)
	for _, r := range res.Rows() {
		d := &Draft{ID: r.Int64("id"), Kind: r.String("kind"), Ident: r.String("ident"), Form: decodeForm(r.String("form")),
			Published: decodeForm(r.String("published_form")), Revision: r.Int64("revision"), Verdict: r.String("verdict"),
			VerdictText: r.String("verdict_text"), CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"),
			UpdatedAt: r.Int64("updated_at"), UpdatedBy: r.Int64("updated_by"), PublishedAt: r.Int64("published_at"),
			PublicationID: r.Int64("publication_id")}
		if d.Form == nil {
			d.Form = Form{}
		}
		out = append(out, d)
	}
	return out, nil
}

func readFiles(res db.Result) (out []File, err error) {
	defer db.Recover(&err)
	for _, r := range res.Rows() {
		out = append(out, File{ID: r.Int64("id"), DraftID: r.Int64("draft_id"), Slot: r.String("slot"), Path: r.String("path"),
			SHA: r.String("sha256"), Size: r.Int64("size"), Width: int(r.Int64("width")), Height: int(r.Int64("height")),
			Source: r.String("source"), CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"),
			PublishedAt: r.Int64("published_at")})
	}
	return out, nil
}

// List returns all the workshop content (kind, then id), with their files.
func (s *Service) List(ctx context.Context) ([]*Draft, error) { return s.list(ctx, s.cfg.DB) }

func (s *Service) list(ctx context.Context, q db.Database) ([]*Draft, error) {
	res, err := q.Exec(ctx, "SELECT "+draftColumns+" FROM admin_workshop_drafts ORDER BY kind, id;")
	if err != nil {
		return nil, err
	}
	drafts, err := readDrafts(res)
	if err != nil {
		return nil, err
	}
	fres, err := q.Exec(ctx, "SELECT "+fileColumns+" FROM admin_workshop_files ORDER BY draft_id, slot;")
	if err != nil {
		return nil, err
	}
	files, err := readFiles(fres)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*Draft{}
	for _, d := range drafts {
		byID[d.ID] = d
	}
	for _, f := range files {
		if d := byID[f.DraftID]; d != nil {
			d.Files = append(d.Files, f)
		}
	}
	sortDrafts(drafts)
	return drafts, nil
}

// sortDrafts sorts by kind, then by id.
func sortDrafts(drafts []*Draft) {
	sort.SliceStable(drafts, func(i, j int) bool {
		if drafts[i].Kind != drafts[j].Kind {
			return drafts[i].Kind < drafts[j].Kind
		}
		a, _ := strconv.ParseInt(drafts[i].Ident, 10, 64)
		b, _ := strconv.ParseInt(drafts[j].Ident, 10, 64)
		return a < b
	})
}

// Get returns one content item, with its files.
func (s *Service) Get(ctx context.Context, id int64) (*Draft, error) { return s.get(ctx, s.cfg.DB, id) }

func (s *Service) get(ctx context.Context, q db.Database, id int64) (*Draft, error) {
	res, err := q.Exec(ctx, "SELECT "+draftColumns+" FROM admin_workshop_drafts WHERE id = $1;", id)
	if err != nil {
		return nil, err
	}
	drafts, err := readDrafts(res)
	if err != nil {
		return nil, err
	}
	if len(drafts) == 0 {
		return nil, ErrNotFound
	}
	fres, err := q.Exec(ctx, "SELECT "+fileColumns+" FROM admin_workshop_files WHERE draft_id = $1 ORDER BY slot;", id)
	if err != nil {
		return nil, err
	}
	if drafts[0].Files, err = readFiles(fres); err != nil {
		return nil, err
	}
	return drafts[0], nil
}

// Actor is the account acting (audit).
type Actor = overlay.Actor

func entry(a Actor, e audit.Entry) audit.Entry { return a.AuditEntry(e) }

// NewForm returns the form of new content of kind kind, copied from the template model (""
// : the kind's own), with the first free id of its range.
func (s *Service) NewForm(ctx context.Context, kind, model string) (Form, error) {
	return s.NewFormWith(ctx, kind, model, nil)
}

// NewFormWith is NewForm, with values given by the page (batch AT7b: the dungeon of a
// new mission) that the kind takes before the id is suggested (FormSeeder).
func (s *Service) NewFormWith(ctx context.Context, kind, model string, preset Form) (Form, error) {
	k, ok := s.Kind(kind)
	if !ok {
		return nil, ErrNotFound
	}
	env := s.env(ctx)
	f, err := k.New(env, model)
	if err != nil {
		return nil, err
	}
	if f == nil {
		f = Form{}
	}
	if sd, ok := k.(FormSeeder); ok && len(preset) > 0 {
		sd.Seed(env, f, preset)
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	id, err := s.suggestID(env, k, f, drafts)
	if err != nil {
		return nil, err
	}
	f["id"] = strconv.FormatInt(id, 10)
	return f, nil
}

// suggestID returns the id of a new content of kind k filled in as f: the one the game's
// convention gives (batch AT5: a unit's), or the first free one.
func (s *Service) suggestID(env *Env, k Kind, f Form, drafts []*Draft) (int64, error) {
	if sg, ok := k.(IDSuggester); ok {
		used, err := k.Used(env)
		if err != nil {
			return 0, err
		}
		taken := s.takenIDs(k, drafts)
		if id, ok := sg.SuggestID(env, f, func(n int64) bool { return !used[n] && !taken[n] }); ok {
			return id, nil
		}
	}
	return s.freeID(env, k, drafts)
}

// takenIDs returns the ids of the workshop content of kind k.
func (s *Service) takenIDs(k Kind, drafts []*Draft) map[int64]bool {
	taken := map[int64]bool{}
	for _, d := range drafts {
		if d.Kind == k.Info().ID {
			if n, err := strconv.ParseInt(d.Ident, 10, 64); err == nil {
				taken[n] = true
			}
		}
	}
	return taken
}

// freeID returns the first id of k's range that neither the game tables nor a draft
// take.
func (s *Service) freeID(env *Env, k Kind, drafts []*Draft) (int64, error) {
	info := k.Info()
	used, err := k.Used(env)
	if err != nil {
		return 0, err
	}
	taken := map[int64]bool{}
	for _, d := range drafts {
		if d.Kind == info.ID {
			if n, err := strconv.ParseInt(d.Ident, 10, 64); err == nil {
				taken[n] = true
			}
		}
	}
	for n := info.Lo; n <= info.Hi; n++ {
		if !used[n] && !taken[n] {
			return n, nil
		}
	}
	return 0, errNoFreeID
}

// checkForm returns the errors of the form f of a content item of kind k (d: the existing
// content, nil for a new one).
func (s *Service) checkForm(env *Env, k Kind, f Form, d *Draft, drafts []*Draft) []FieldError {
	info := k.Info()
	var errs []FieldError
	id := f.Get("id")
	switch {
	case d != nil && d.IsPublished() && id != d.Ident:
		errs = append(errs, FieldError{"id", tr.N("A published content keeps its id: it cannot be withdrawn.")})
	default:
		n, why := parseID(info, id)
		if !why.IsZero() {
			errs = append(errs, FieldError{"id", why})
			break
		}
		for _, o := range drafts {
			if o.Kind == info.ID && o.Ident == id && (d == nil || o.ID != d.ID) {
				errs = append(errs, FieldError{"id", tr.M("The id %s is already that of another workshop content.", id)})
			}
		}
		if d == nil || !d.IsPublished() {
			used, err := k.Used(env)
			if err != nil {
				errs = append(errs, FieldError{"id", tr.M("The game tables cannot be read: %v", err)})
			} else if used[n] {
				errs = append(errs, FieldError{"id", tr.M("The id %s is already taken in the game tables.", id)})
			}
		}
	}
	for _, fd := range info.Fields {
		v := f.Get(fd.Name)
		if fd.Name == "id" {
			continue
		}
		switch {
		case fd.Required && strings.TrimSpace(v) == "":
			errs = append(errs, FieldError{fd.Name, tr.M("%s: required.", fd.Label)})
		case len([]rune(v)) > fd.MaxLen():
			errs = append(errs, FieldError{fd.Name, tr.M("%s: %d characters at most.", fd.Label, fd.MaxLen())})
		case strings.ContainsAny(v, "\x00\r\n\t"):
			errs = append(errs, FieldError{fd.Name, tr.M("%s: a single line, without control characters.", fd.Label)})
		case fd.Type == FieldInt && v != "":
			if _, err := strconv.ParseInt(v, 10, 64); err != nil {
				errs = append(errs, FieldError{fd.Name, tr.M("%s: an integer.", fd.Label)})
			}
		case fd.Type == FieldChoice && v != "" && !slices.ContainsFunc(fd.Options, func(o Option) bool { return o.Value == v }):
			var vals []string
			for _, o := range fd.Options {
				vals = append(vals, o.Value)
			}
			errs = append(errs, FieldError{fd.Name, tr.M("%s: a value among %s.", fd.Label, strings.Join(vals, ", "))})
		}
	}
	errs = append(errs, k.Check(env, f)...)
	if cc, ok := k.(ChangeChecker); ok && d != nil && d.IsPublished() {
		errs = append(errs, cc.CheckChange(env, f, d.Published)...)
	}
	return errs
}

// normalize returns the form reduced to the kind's fields, without surrounding spaces.
func normalize(k Kind, in Form) Form {
	out := Form{}
	for _, fd := range k.Info().Fields {
		out[fd.Name] = strings.TrimSpace(in.Get(fd.Name))
	}
	return out
}

// Create creates new content of kind kind, validated as a dry run. A field error returns an
// *InputError (nothing is saved).
func (s *Service) Create(ctx context.Context, actor Actor, kind string, in Form) (*Draft, error) {
	return s.CreateWithFiles(ctx, actor, kind, in, nil)
}

// withUploads returns the form f ready for the sent files files (by field name; nil:
// none): their names derived from the id and the content put in their fields, then the form
// checks; an *InputError reports a rejection (nothing is saved).
func (s *Service) withUploads(env *Env, k Kind, f Form, d *Draft, drafts []*Draft, files map[string][]byte) ([]*upload, error) {
	var ups []*upload
	var errs []FieldError
	sent := 0
	for _, data := range files {
		if data != nil {
			sent++
		}
	}
	if sent > 0 {
		ups, errs = prepareUploads(k, f, files)
	}
	errs = append(errs, s.checkForm(env, k, f, d, drafts)...)
	if sent > 0 && len(ups) < sent && len(errs) == 0 {
		fd, _ := UploadField(k)
		errs = append(errs, FieldError{fd.Name + UploadSuffix, uploadRefusal(fd, tr.N("the id of the content is not a number."))})
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	return ups, nil
}

// iconFiles returns the icon icon sent for the first upload field of k (nil: none).
func iconFiles(k Kind, icon []byte) map[string][]byte {
	if icon == nil {
		return nil
	}
	fd, ok := UploadField(k)
	if !ok {
		return map[string][]byte{"": icon} // rejected: the kind takes no file
	}
	return map[string][]byte{fd.Name: icon}
}

// uploadPaths returns the target paths of the files of the upload fields.
func uploadPaths(ups []*upload) map[string]bool {
	out := map[string]bool{}
	for _, up := range ups {
		out[up.rel] = true
	}
	return out
}

// CreateWithIcon is Create, with the icon icon sent in the form (batch 135; nil:
// none): checked like an upload, named after the id and its content, kept with the
// draft in the same transaction.
func (s *Service) CreateWithIcon(ctx context.Context, actor Actor, kind string, in Form, icon []byte) (*Draft, error) {
	k, ok := s.Kind(kind)
	if !ok {
		return nil, ErrNotFound
	}
	return s.CreateWithFiles(ctx, actor, kind, in, iconFiles(k, icon))
}

// CreateWithFiles is Create, with the files sent in the form, by field name (batch
// AT7b: the banner and the background of a dungeon; nil: none).
func (s *Service) CreateWithFiles(ctx context.Context, actor Actor, kind string, in Form, files map[string][]byte) (*Draft, error) {
	return s.CreateWith(ctx, actor, kind, in, Sent{Fields: files})
}

// CreateWith is Create, with the files attached to the form (batch UN1): those of the upload
// fields, those of the slots (chosen in the page or recognised by their name), and the copy
// from the template of what is missing; all kept with the draft in the same transaction. A
// rejection saves nothing (*InputError).
func (s *Service) CreateWith(ctx context.Context, actor Actor, kind string, in Form, sent Sent) (*Draft, error) {
	files := sent.Fields
	k, ok := s.Kind(kind)
	if !ok {
		return nil, ErrNotFound
	}
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := normalize(k, in)
	env := s.env(ctx)
	if fp, ok := k.(FormPreparer); ok {
		fp.PrepareForm(env, f, nil)
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	ups, uerr := s.withUploads(env, k, f, nil, drafts, files)
	// Batch UN4: the fight animation imported frame by frame (before the other files: the
	// copy from the template does not duplicate it).
	fups, ferr := s.frameUploads(env, k, f, nil, sent)
	// Batch UN5: the battle animation generated from a sprite.
	wups, keep, werr := s.wayUploads(env, k, f, nil, sent)
	fups = append(fups, wups...)
	sups, serr := s.slotUploads(env, k, f, nil, sent.Files, sent.CopyModel, uploadPaths(append(slices.Clone(ups), fups...)))
	if err := mergeInput(mergeInput(mergeInput(uerr, ferr), werr), serr); err != nil {
		return nil, err
	}
	sups = append(fups, sups...)
	dropAll := func() {
		for _, up := range ups {
			if up.slot != "" {
				s.dropUpload(ctx, up.sha)
			}
		}
		for _, up := range sups {
			s.dropUpload(ctx, up.sha)
		}
	}
	for _, up := range ups {
		if err := s.stage(env, k, f, nil, up); err != nil {
			dropAll()
			return nil, err
		}
	}
	formFromUploads(env, k, f, sups)
	// Batch UN2: the files derived from the others (the portrait and the thumbnail of a unit).
	gens, err := s.generated(env, k, f, nil, sups)
	if err != nil {
		dropAll()
		return nil, err
	}
	sups = append(sups, gens...)
	for _, up := range sups {
		if err := s.writeUpload(up.rel, up.sha, up.data); err != nil {
			dropAll()
			return nil, err
		}
	}
	if err := s.keepSprites(keep); err != nil {
		dropAll()
		return nil, err
	}
	ups = append(ups, sups...)
	now := s.now().Unix()
	var id int64
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by)"+
			" VALUES($1, $2, $3, $4, $5, $4, $5);", kind, f.Get("id"), f.encode(), now, actor.ID)
		if err != nil {
			return err
		}
		id = res.InsertID()
		_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.draft.create", TargetKind: "workshop",
			TargetID: kind + ":" + f.Get("id"), Summary: i18n.Encode(tr.M("%s %s created as a draft", k.Info().Label, f.Get("id"))), After: f}))
		if err != nil {
			return err
		}
		for _, up := range ups {
			if err := fileRow(ctx, tx, actor, id, kind+":"+f.Get("id"), nil, up.slot, up.rel, up.sha, len(up.data), up.w, up.h, up.src(), now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		dropAll()
		return nil, err
	}
	d, err := s.get(ctx, s.cfg.DB, id)
	if err != nil {
		return nil, err
	}
	s.rejudge(ctx, d)
	return d, nil
}

// Save saves the form of the content id, prepared on revision rev (optimistic
// concurrency), and validates it as a dry run.
func (s *Service) Save(ctx context.Context, actor Actor, id, rev int64, in Form) (*Draft, error) {
	return s.SaveWithFiles(ctx, actor, id, rev, in, nil)
}

// SaveWithIcon is Save, with the icon icon sent in the form (batch 135; nil: none),
// kept in the same transaction as the draft.
func (s *Service) SaveWithIcon(ctx context.Context, actor Actor, id, rev int64, in Form, icon []byte) (*Draft, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, tr.Errorf("unknown kind: %s", d.Kind)
	}
	return s.SaveWithFiles(ctx, actor, id, rev, in, iconFiles(k, icon))
}

// SaveWithFiles is Save, with the files sent in the form, by field name (batch
// AT7b; nil: none), kept in the same transaction as the draft.
func (s *Service) SaveWithFiles(ctx context.Context, actor Actor, id, rev int64, in Form, files map[string][]byte) (*Draft, error) {
	return s.SaveWith(ctx, actor, id, rev, in, Sent{Fields: files})
}

// SaveWith is Save, with the files attached to the form (batch UN1, like CreateWith), kept
// in the same transaction as the draft. A rejection saves nothing (*InputError).
func (s *Service) SaveWith(ctx context.Context, actor Actor, id, rev int64, in Form, sent Sent) (*Draft, error) {
	files := sent.Fields
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, tr.Errorf("unknown kind: %s", d.Kind)
	}
	if d.Revision != rev {
		return nil, &ConflictError{Revision: d.Revision}
	}
	f := normalize(k, in)
	env := s.env(ctx)
	if fp, ok := k.(FormPreparer); ok {
		fp.PrepareForm(env, f, d.Form)
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	ups, uerr := s.withUploads(env, k, f, d, drafts, files)
	// Batch UN4: the fight animation imported frame by frame, or its settings.
	fups, ferr := s.frameUploads(env, k, f, d, sent)
	// Batch UN5: the battle animation generated from a sprite.
	wups, keep, werr := s.wayUploads(env, k, f, d, sent)
	fups = append(fups, wups...)
	sups, serr := s.slotUploads(env, k, f, d, sent.Files, sent.CopyModel, uploadPaths(append(slices.Clone(ups), fups...)))
	if err := mergeInput(mergeInput(mergeInput(uerr, ferr), werr), serr); err != nil {
		return nil, err
	}
	sups = append(fups, sups...)
	var staged []*upload
	dropStaged := func() {
		for _, up := range staged {
			s.dropUpload(ctx, up.sha)
		}
	}
	for _, up := range ups {
		if err := s.stage(env, k, f, d, up); err != nil {
			dropStaged()
			return nil, err
		}
		staged = append(staged, up)
	}
	formFromUploads(env, k, f, sups)
	// Batch UN2: the files derived from the others (the portrait and the thumbnail of a unit).
	gens, err := s.generated(env, k, f, d, sups)
	if err != nil {
		dropStaged()
		return nil, err
	}
	sups = append(sups, gens...)
	for _, up := range sups {
		if err := s.writeUpload(up.rel, up.sha, up.data); err != nil {
			dropStaged()
			return nil, err
		}
		staged = append(staged, up)
	}
	if err := s.keepSprites(keep); err != nil {
		dropStaged()
		return nil, err
	}
	ups = append(ups, sups...)
	sameForm := f.Equal(d.Form)
	sameFiles := true
	for _, up := range ups {
		if up.prev == nil || up.prev.SHA != up.sha {
			sameFiles = false
		}
	}
	if sameForm && sameFiles {
		s.rejudge(ctx, d)
		return d, nil
	}
	now := s.now().Unix()
	var dropped []string // digests of the pending files that are no longer used
	for _, up := range sups {
		if up.prev != nil && !up.prev.Published() && up.prev.SHA != up.sha {
			dropped = append(dropped, up.prev.SHA) // replaced by the attached file (batch UN1)
		}
	}
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if sameForm { // the same form, more files for what it names
			for _, up := range ups {
				if err := fileRow(ctx, tx, actor, id, d.Kind+":"+d.Ident, up.prev, up.slot, up.rel, up.sha, len(up.data), up.w, up.h, up.src(), now); err != nil {
					return err
				}
			}
			return nil
		}
		res, err := tx.Exec(ctx, "UPDATE admin_workshop_drafts SET ident = $1, form = $2, revision = revision + 1, updated_at = $3,"+
			" updated_by = $4 WHERE id = $5 AND revision = $6;", f.Get("id"), f.encode(), now, actor.ID, id, rev)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return &ConflictError{Revision: rev + 1}
		}
		// The target paths of the pending files follow the form (the id, the name of an
		// icon). A pending file leaves the draft when its slot disappears (a renamed
		// icon has another slot) or when the target path becomes a game file (the
		// template's icon reused as is).
		slots := map[string]bool{}
		for _, slot := range k.Slots(env, f) {
			slots[slot.Name] = true
			prev, had := d.File(slot.Name)
			if !had || prev.Published() {
				continue
			}
			if rel, ok := cleanRel(slot.Path); ok && s.gameFile(rel) {
				if _, err := tx.Exec(ctx, "DELETE FROM admin_workshop_files WHERE id = $1 AND published_at = 0;", prev.ID); err != nil {
					return err
				}
				dropped = append(dropped, prev.SHA)
				continue
			}
			if _, err := tx.Exec(ctx, "UPDATE admin_workshop_files SET path = $1 WHERE id = $2 AND published_at = 0;",
				slot.Path, prev.ID); err != nil {
				return err
			}
		}
		for _, file := range d.Files {
			if !file.Published() && !slots[file.Slot] {
				if _, err := tx.Exec(ctx, "DELETE FROM admin_workshop_files WHERE id = $1 AND published_at = 0;", file.ID); err != nil {
					return err
				}
				dropped = append(dropped, file.SHA)
			}
		}
		_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.draft.update", TargetKind: "workshop",
			TargetID: d.Kind + ":" + f.Get("id"), Summary: i18n.Encode(tr.M("%s %s modified as a draft", k.Info().Label, f.Get("id"))),
			Before: d.Form, After: f}))
		if err != nil {
			return err
		}
		for _, up := range ups {
			prev := up.prev
			if prev != nil && !slots[prev.Slot] {
				prev = nil // removed above
			}
			if err := fileRow(ctx, tx, actor, id, d.Kind+":"+f.Get("id"), prev, up.slot, up.rel, up.sha, len(up.data), up.w, up.h, up.src(), now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		dropStaged()
		return nil, err
	}
	for _, sha := range dropped {
		s.dropUpload(ctx, sha)
	}
	s.dropOldSprites(ctx, d.Form, f) // batch UN5: a replaced sprite
	d, err = s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.rejudge(ctx, d)
	return d, nil
}

// Delete deletes the content id, never published (published content cannot be withdrawn),
// and its pending files.
func (s *Service) Delete(ctx context.Context, actor Actor, id, rev int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if d.IsPublished() {
		return tr.Errorf("a published content cannot be withdrawn: a player might hold it")
	}
	if d.Revision != rev {
		return &ConflictError{Revision: d.Revision}
	}
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "DELETE FROM admin_workshop_drafts WHERE id = $1 AND revision = $2 AND published_form = '';", id, rev)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return &ConflictError{Revision: rev}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM admin_workshop_files WHERE draft_id = $1;", id); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.draft.delete", TargetKind: "workshop",
			TargetID: d.Kind + ":" + d.Ident, Summary: i18n.Encode(tr.N("draft deleted")), Before: d.Form}))
		return err
	})
	if err != nil {
		return err
	}
	for _, f := range d.Files {
		s.dropUpload(ctx, f.SHA)
	}
	s.dropOldSprites(ctx, d.Form, nil) // lot UN5
	return nil
}

// rejudge validates the content as a dry run and keeps its verdict (content list).
func (s *Service) rejudge(ctx context.Context, d *Draft) *Judgment {
	j, err := s.Judge(ctx, d)
	if err != nil {
		s.log.Warn("atelier: validation impossible", "content", d.ID, "error", err)
		return nil
	}
	d.Verdict, d.VerdictText = j.Status, storedText(j.Text, 2000)
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_workshop_drafts SET verdict = $1, verdict_text = $2 WHERE id = $3;",
		j.Status, d.VerdictText, d.ID); err != nil {
		s.log.Warn("atelier: verdict not kept", "content", d.ID, "error", err)
	}
	return j
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// uploadPath returns where the pending file with digest sha is written.
func (s *Service) uploadPath(sha string) string {
	return filepath.Join(s.Root(), filepath.FromSlash(UploadDir), sha)
}

// uploadPaths returns where the pending file with digest sha may be: where it is written,
// then the directory of the code before 2026-12-06.
func (s *Service) uploadPathsOf(sha string) []string {
	return []string{s.uploadPath(sha), filepath.Join(s.Root(), filepath.FromSlash(UploadDirLegacy), sha)}
}

// storedUpload returns the pending file with digest sha, where it is (uploadPath if nowhere).
func (s *Service) storedUpload(sha string) string {
	return firstExisting(s.uploadPathsOf(sha)...)
}

// publishedPath returns where the published file content/<rel> is written.
func (s *Service) publishedPath(rel string) string {
	return filepath.Join(ContentRoot(s.Root()), "content", filepath.FromSlash(rel))
}

// storedPublished returns the published file content/<rel>, in the content root that has it
// (publishedPath if none).
func (s *Service) storedPublished(rel string) string {
	var ps []string
	for _, r := range contentRootsOf(s.Root()) {
		ps = append(ps, filepath.Join(r, "content", filepath.FromSlash(rel)))
	}
	if len(ps) == 0 {
		return s.publishedPath(rel)
	}
	return firstExisting(ps...)
}

// dropUpload removes the pending file sha if no content uses it any more.
func (s *Service) dropUpload(ctx context.Context, sha string) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_workshop_files WHERE sha256 = $1;", sha)
	if err != nil || res.Front().Int64("n") > 0 {
		return
	}
	for _, p := range s.uploadPathsOf(sha) { // where it is
		if err := storage.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Debug("atelier: pending file not removed", "sha256", sha, "error", err)
		}
	}
}
