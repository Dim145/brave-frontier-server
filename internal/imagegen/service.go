package imagegen

// The service: the key, the acceptance of a job (checks, references, estimate against the
// monthly cap), the worker that calls the provider (fal, or a local server: batch IG5) and keeps
// the candidates, the checks of the key and of the servers, the ComfyUI workflows, the deletion
// of candidates, and the metrics.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"bfserver/internal/i18n"
	"bfserver/internal/metrics"
	"bfserver/internal/storage"
)

// Limits of a job.
const (
	MaxPromptRunes = 4000
	MinPromptRunes = 3
	MaxUnits       = 8
	MaxUploads     = 4
	MaxUploadBytes = 6 << 20
	// MaxRequestBytes bounds the body of the form (uploads included): under the 32 MiB the
	// admin's multipart parser keeps in memory.
	MaxRequestBytes = MaxUploads*MaxUploadBytes + 1<<20
	// DefaultTimeout bounds a call to the provider.
	DefaultTimeout = 10 * time.Minute
	defaultWorkers = 2
	defaultQueue   = 16
	refreshEvery   = 30 * time.Second
)

// USD is an amount of micro-USD, written in the reader's language (an i18n.Value).
type USD int64

// In returns the amount in lang.
func (u USD) In(lang string) string { return FormatUSD(int64(u), lang) }

// String returns the amount in English.
func (u USD) String() string { return FormatUSD(int64(u), "") }

// Config is what the service reads from the server.
type Config struct {
	Store *Store
	// Root returns the overlay root (BF_BALANCE_ROOT), where the candidates go; "": none, a job
	// is refused.
	Root func() string
	// FindContent returns the path of the game file content/<rel> (content.Store.Find); nil:
	// no game image can be a reference.
	FindContent func(rel string) (string, bool)
	// KeyFile is BF_IMAGEGEN_FAL_KEY_FILE: when set, the key is read from it at each use and the
	// stored key is not used.
	KeyFile string
	// Providers: nil, fal (NewFal). The local ones (NewComfyUI, NewOpenAI) are added when
	// missing: a test sets its own.
	Providers []Provider
	// Workers: the jobs run at the same time (2); Queue: the jobs waiting (16).
	Workers, Queue int
	// Timeout bounds a call to fal (DefaultTimeout); a local server has its own bound (its
	// settings).
	Timeout time.Duration
	// Location: the time zone of the months of the cap (the server's TZ, time.Local).
	Location *time.Location
	Log      *slog.Logger
}

// Service runs the image generation.
type Service struct {
	cfg       Config
	store     *Store
	providers map[string]Provider
	queue     chan task
	submitMu  sync.Mutex // the cap check and the insert of a job, together
	kick      chan struct{}
	snap      atomic.Pointer[snapshot]
	// flows is the snapshot of the ComfyUI workflows (nil: not read yet), read again after each
	// write: a ComfyUI family's references come from its workflow.
	flows    atomic.Pointer[map[string]*Workflow]
	flowsMu  sync.Mutex
	register sync.Once
	started  atomic.Bool
}

// task is a queued job and its references, ready to send (kept in memory only: a job still
// queued at a restart ends in error).
type task struct {
	job  Job
	refs [][]byte
}

// New returns the service; Run starts its worker.
func New(cfg Config) *Service {
	if cfg.Workers <= 0 {
		cfg.Workers = defaultWorkers
	}
	if cfg.Queue <= 0 {
		cfg.Queue = defaultQueue
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Root == nil {
		cfg.Root = func() string { return "" }
	}
	if len(cfg.Providers) == 0 {
		cfg.Providers = []Provider{NewFal()}
	}
	for _, local := range []Provider{NewComfyUI(), NewOpenAI()} {
		if !slices.ContainsFunc(cfg.Providers, func(p Provider) bool { return p.Name() == local.Name() }) {
			cfg.Providers = append(slices.Clip(cfg.Providers), local)
		}
	}
	s := &Service{cfg: cfg, store: cfg.Store, providers: map[string]Provider{}, queue: make(chan task, cfg.Queue),
		kick: make(chan struct{}, 1)}
	for _, p := range cfg.Providers {
		s.providers[p.Name()] = p
	}
	s.snap.Store(&snapshot{})
	return s
}

// Store returns the store of the service.
func (s *Service) Store() *Store { return s.store }

// Timeout returns the bound of a call to fal.
func (s *Service) Timeout() time.Duration { return s.cfg.Timeout }

// Location returns the time zone of the months.
func (s *Service) Location() *time.Location { return s.cfg.Location }

// Root returns the overlay root of the candidates ("" : none).
func (s *Service) Root() string { return s.cfg.Root() }

// Provider returns a provider by name.
func (s *Service) Provider(name string) (Provider, bool) {
	p, ok := s.providers[name]
	return p, ok
}

// Families returns the families of all the providers.
func (s *Service) Families() []Family {
	var out []Family
	for _, p := range s.cfg.Providers {
		out = append(out, p.Families()...)
	}
	return out
}

// Family returns the family of a model. A ComfyUI family takes its references from the
// model's workflow (its image placeholders: none, no reference; n, 1 to n) and its size too
// (without {{width}} and {{height}}, the workflow's own); false when the workflow is missing or
// does something else.
func (s *Service) Family(m Model) (Family, bool) {
	p, ok := s.providers[m.Provider]
	if !ok {
		return Family{}, false
	}
	for _, f := range p.Families() {
		if f.ID != m.Family {
			continue
		}
		if f.Provider == KindComfyUI {
			w, ok := s.workflow(m.Endpoint)
			if !ok || w.Op != f.Op {
				return Family{}, false
			}
			if f.Op == OpGenerate {
				f.Caps.MinReferences, f.Caps.MaxReferences = min(1, w.Info.Images), w.Info.Images
				f.Caps.OwnSize = !w.Info.Size
				if !w.Info.Seed { // the same graph N times: ComfyUI would give N copies of one image
					f.Caps.MaxImages = 1
				}
			}
		}
		return f, true
	}
	return Family{}, false
}

// ---- Workflows ------------------------------------------------------------------------------

// workflow returns a stored ComfyUI workflow, from the snapshot (read at the first use).
func (s *Service) workflow(id string) (*Workflow, bool) {
	p := s.flows.Load()
	if p == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := s.ReloadWorkflows(ctx)
		cancel()
		if err != nil {
			s.cfg.Log.Warn("imagegen: workflows not read", "error", err)
			return nil, false
		}
		if p = s.flows.Load(); p == nil { // dropped meanwhile by a failed reload
			return nil, false
		}
	}
	w, ok := (*p)[id]
	return w, ok
}

// ReloadWorkflows reads the workflows into the snapshot again. A stored workflow that no longer
// passes ParseWorkflow is left out (logged): its models are refused, as if it were missing.
func (s *Service) ReloadWorkflows(ctx context.Context) error {
	s.flowsMu.Lock()
	defer s.flowsMu.Unlock()
	list, err := s.store.Workflows(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]*Workflow, len(list))
	for i := range list {
		if list[i].Problem != nil {
			s.cfg.Log.Warn("imagegen: stored workflow left out", "workflow", list[i].ID,
				"error", i18n.Localize(i18n.Source, list[i].Problem))
			continue
		}
		m[list[i].ID] = &list[i]
	}
	s.flows.Store(&m)
	return nil
}

// reloadAfterWrite reloads the snapshot after a workflow was written; the write stands even if
// the reload fails (the snapshot is then dropped, and read again at its next use).
func (s *Service) reloadAfterWrite(ctx context.Context) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.ReloadWorkflows(rctx); err != nil {
		s.flows.Store(nil)
		s.cfg.Log.Warn("imagegen: workflows not read again after a write", "error", err)
	}
}

// Workflows returns the stored workflows, by id.
func (s *Service) Workflows(ctx context.Context) ([]Workflow, error) { return s.store.Workflows(ctx) }

// SaveWorkflow adds a workflow (create) or replaces one, in the name of the admin account
// actor; it returns the workflow before (zero when created) and after. A *ValidationError for
// the fields (wf_id, wf_label, wf_op, wf_json), ErrNotFound for a replacement of nothing.
func (s *Service) SaveWorkflow(ctx context.Context, actor int64, in WorkflowInput, create bool) (Workflow, Workflow, error) {
	before, after, err := s.store.saveWorkflow(ctx, actor, in, create)
	if err != nil {
		return before, after, err
	}
	s.reloadAfterWrite(ctx)
	return before, after, nil
}

// DeleteWorkflow deletes a workflow that no model uses (an *i18n.Error names those that do);
// it returns the workflow as it was.
func (s *Service) DeleteWorkflow(ctx context.Context, id string) (Workflow, error) {
	w, err := s.store.deleteWorkflow(ctx, id)
	if err != nil {
		return w, err
	}
	s.reloadAfterWrite(ctx)
	return w, nil
}

// target returns what a job of provider on server needs to be sent: the fal key, or the local
// server (its address, token and bound, read from st); an *i18n.Error when it cannot be sent.
func (s *Service) target(st Settings, provider, server string) (string, Target, error) {
	if !IsLocal(provider) {
		ks := s.keyState(st)
		if !ks.Set {
			return "", Target{}, ErrNoKey
		}
		return ks.key, Target{Timeout: s.cfg.Timeout}, nil
	}
	sv, ok := st.Server(server)
	switch {
	case !ok || sv.Kind != provider:
		return "", Target{}, tr.Errorf("The local server %s of this model is no longer in the settings.", server)
	case !sv.Enabled:
		return "", Target{}, tr.Errorf("The local server %s is disabled in the settings.", sv.Label)
	}
	return "", Target{Server: sv.ID, BaseURL: sv.URL, Token: sv.Token, Timeout: sv.Timeout()}, nil
}

// ---- Key ------------------------------------------------------------------------------------

// Key sources.
const (
	KeyFromFile     = "file"
	KeyFromDatabase = "database"
)

// KeyState says whether a key is usable and where it comes from; the key itself stays inside
// the package.
type KeyState struct {
	Set    bool
	Source string // KeyFromFile, KeyFromDatabase, "" (none)
	// File: BF_IMAGEGEN_FAL_KEY_FILE; FileError: why it gives no key.
	File      string
	FileError error
	key       string
}

// keyState returns the key: from the file when one is configured (the stored key is then not
// used), otherwise the stored one.
func (s *Service) keyState(st Settings) KeyState {
	if s.cfg.KeyFile != "" {
		ks := KeyState{Source: KeyFromFile, File: s.cfg.KeyFile}
		data, err := os.ReadFile(s.cfg.KeyFile)
		switch key := strings.TrimSpace(string(data)); {
		case err != nil:
			ks.FileError = tr.Errorf("The key file cannot be read: %v", err)
		case !validKey(key):
			ks.FileError = tr.Errorf("The key file does not hold a key (8 to 512 printable characters, without spaces).")
		default:
			ks.Set, ks.key = true, key
		}
		return ks
	}
	if st.FalKey != "" {
		return KeyState{Set: true, Source: KeyFromDatabase, key: st.FalKey}
	}
	return KeyState{}
}

// Key returns the state of the key.
func (s *Service) Key(ctx context.Context) (KeyState, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return KeyState{}, err
	}
	return s.keyState(st), nil
}

// ---- Jobs -----------------------------------------------------------------------------------

// Upload is an image uploaded as a reference.
type Upload struct {
	Name string
	Data []byte
}

// Given is a reference the caller has already read: a workshop draft's proposed reference
// (batches IG3 and IG6). Source is recorded with the job ("draft:12:ills-full", "unit:10011").
type Given struct {
	Source string
	Data   []byte
	// Whole: reduced to WholeSide only, not to RefSide.
	Whole bool
}

// Input is a submitted generation form.
type Input struct {
	Model  string
	Prompt string
	Images int
	Params Params
	// Given: the references chosen among those proposed for a draft's slot, first.
	Given []Given
	// Units: the game unit ids as typed ("850328, 10011"); WithAlt: their alternate art (_2) too,
	// when they have one.
	Units   string
	WithAlt bool
	Uploads []Upload
	// DraftID, Slot: the workshop draft and the slot (target path) the job is bound to; the
	// caller checked them (0 and "": a trial job).
	DraftID int64
	Slot    string
}

// MaxGiven bounds the proposed references of a draft.
const MaxGiven = 8

// Actor is the admin account that submits a job.
type Actor struct {
	ID    int64
	Login string
}

// Errors of a submission that are not a field of the form.
var (
	ErrNoKey   = tr.Errorf("No API key: an owner sets it in the settings (or BF_IMAGEGEN_FAL_KEY_FILE).")
	ErrNoRoot  = tr.Errorf("No overlay root (BF_BALANCE_ROOT): the images have nowhere to go.")
	ErrBusy    = tr.Errorf("Too many jobs are waiting: try again when some have ended.")
	ErrStopped = tr.Errorf("The generation worker is not running.")
)

// unitIDs reads the unit ids of the form.
func unitIDs(s string) ([]string, bool) {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' }) {
		if len(f) > 10 {
			return nil, false
		}
		for _, r := range f {
			if r < '0' || r > '9' {
				return nil, false
			}
		}
		out = append(out, f)
	}
	return out, true
}

// reference is a reference read for a job: its source and its prepared PNG.
type reference struct {
	ref Ref
	png []byte
}

// readRef prepares a reference and records where it came from.
func readRef(source string, data []byte, side int) (reference, error) {
	png, err := prepare(data, side)
	if err != nil {
		return reference{}, err
	}
	sum := sha256.Sum256(data)
	return reference{ref: Ref{SHA256: hex.EncodeToString(sum[:]), Source: source, Bytes: len(data)}, png: png}, nil
}

// references reads the references of a form: the given ones, the units' illustrations, then
// the uploads.
func (s *Service) references(in Input, ve *ValidationError) []reference {
	var out []reference
	if len(in.Given) > MaxGiven {
		ve.add("refs", tr.M("At most %d proposed references.", MaxGiven))
	} else {
		for _, g := range in.Given {
			side := RefSide
			if g.Whole {
				side = WholeSide
			}
			r, err := readRef(g.Source, g.Data, side)
			if err != nil {
				ve.add("refs", tr.M("%s: %s", g.Source, localized(err)))
				continue
			}
			out = append(out, r)
		}
	}
	ids, ok := unitIDs(in.Units)
	switch {
	case !ok:
		ve.add("units", tr.N("Unit ids are numbers, separated by commas or spaces."))
	case len(ids) > MaxUnits:
		ve.add("units", tr.M("At most %d units.", MaxUnits))
	case len(ids) > 0 && s.cfg.FindContent == nil:
		ve.add("units", tr.N("The game images are not available on this server."))
	default:
		for _, id := range ids {
			names := []struct{ rel, source string }{{"unit/img/unit_ills_full_" + id + ".png", "unit:" + id}}
			if in.WithAlt {
				names = append(names, struct{ rel, source string }{"unit/img/unit_ills_full_" + id + "_2.png", "unit:" + id + ":2"})
			}
			for i, n := range names {
				p, found := s.cfg.FindContent(n.rel)
				if !found {
					if i == 0 {
						ve.add("units", tr.M("Unit %s has no illustration in the game files.", id))
					}
					continue
				}
				data, err := storage.ReadFile(p)
				if err != nil {
					ve.add("units", tr.M("The illustration of unit %s cannot be read.", id))
					continue
				}
				r, err := readRef(n.source, data, RefSide)
				if err != nil {
					ve.add("units", tr.M("The illustration of unit %s: %s", id, localized(err)))
					continue
				}
				out = append(out, r)
			}
		}
	}
	if len(in.Uploads) > MaxUploads {
		ve.add("uploads", tr.M("At most %d uploaded images.", MaxUploads))
		return out
	}
	for _, u := range in.Uploads {
		name := cleanName(u.Name)
		if len(u.Data) > MaxUploadBytes {
			ve.add("uploads", tr.M("%s: larger than %d MiB.", name, MaxUploadBytes>>20))
			continue
		}
		r, err := readRef("upload:"+name, u.Data, RefSide)
		if err != nil {
			ve.add("uploads", tr.M("%s: %s", name, localized(err)))
			continue
		}
		out = append(out, r)
	}
	return out
}

// localized returns an error as an i18n argument (its Msg when it has one).
func localized(err error) any {
	var ie *i18n.Error
	if errors.As(err, &ie) {
		return ie.Msg
	}
	return err.Error()
}

// cleanName returns an upload's file name, without its path, at most 80 characters.
func cleanName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	if name == "" {
		name = "image"
	}
	return name
}

// Spending is the month's spending against the cap.
type Spending struct {
	SpentMicros, CapMicros int64
	From, To               time.Time
}

// Spending returns the estimated spending of the current month and the cap.
func (s *Service) Spending(ctx context.Context) (Spending, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return Spending{}, err
	}
	from, to := MonthBounds(s.store.Now(), s.cfg.Location)
	spent, err := s.store.Spent(ctx, from, to)
	if err != nil {
		return Spending{}, err
	}
	return Spending{SpentMicros: spent, CapMicros: st.MonthlyCapMicros, From: from, To: to}, nil
}

// Submit checks a form and queues its job: a *ValidationError for the fields, ErrNoKey,
// ErrNoRoot, ErrBusy, ErrStopped or a cap error (*i18n.Error) otherwise.
func (s *Service) Submit(ctx context.Context, actor Actor, in Input) (Job, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return Job{}, err
	}
	ve := &ValidationError{}
	prompt := strings.TrimSpace(in.Prompt)
	if n := utf8.RuneCountInString(prompt); n < MinPromptRunes || n > MaxPromptRunes {
		ve.add("prompt", tr.M("The text is %d to %d characters.", MinPromptRunes, MaxPromptRunes))
	}
	m, ok := st.Model(in.Model)
	fam, famOK := s.Family(m)
	if !ok || !m.Enabled || !famOK {
		ve.add("model", tr.N("Choose an enabled model."))
		return Job{}, ve
	}
	if in.Images < 1 || in.Images > fam.Caps.MaxImages {
		ve.add("images", tr.M("From 1 to %d images.", fam.Caps.MaxImages))
	}
	params := fam.checkParams(in.Params, ve)
	refs := s.references(in, ve)
	if len(ve.Fields) == 0 {
		switch c := fam.Caps; {
		case c.MaxReferences == 0 && len(refs) > 0:
			ve.add("refs", tr.M("This model takes no reference image: it draws from the text alone (%d given). Untick the proposed references, clear the units and the uploads.", len(refs)))
		case len(refs) < c.MinReferences && c.MinReferences == 1:
			ve.add("refs", tr.N("Give at least one reference: a unit id or an uploaded image."))
		case len(refs) < c.MinReferences:
			ve.add("refs", tr.M("This model takes at least %d references (%d given).", c.MinReferences, len(refs)))
		case len(refs) > c.MaxReferences:
			ve.add("refs", tr.M("This model takes at most %d references (%d given).", c.MaxReferences, len(refs)))
		}
	}
	if err := ve.orNil(); err != nil {
		return Job{}, err
	}
	j := Job{CreatedAt: s.store.Now().Unix(), CreatedBy: actor.ID, CreatedLogin: actor.Login, Op: OpGenerate,
		DraftID: in.DraftID, Slot: in.Slot, Model: m.ID, Provider: m.Provider, Server: m.Server, Endpoint: m.Endpoint,
		Family: m.Family, Prompt: prompt, Params: params, Images: in.Images, CostMicros: Estimate(m, fam, in.Images, params)}
	t := task{}
	for _, r := range refs {
		j.Refs = append(j.Refs, r.ref)
		t.refs = append(t.refs, r.png)
	}
	return s.enqueue(ctx, st, j, t)
}

// enqueue checks what any job needs (key or local server, overlay root, worker, room in the
// queue, monthly cap) and queues j with its task. A job estimated at 0 (a free local model) is
// never refused by the cap.
func (s *Service) enqueue(ctx context.Context, st Settings, j Job, t task) (Job, error) {
	if _, _, err := s.target(st, j.Provider, j.Server); err != nil {
		return Job{}, err
	}
	if s.cfg.Root() == "" {
		return Job{}, ErrNoRoot
	}
	if !s.started.Load() {
		return Job{}, ErrStopped
	}
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	if len(s.queue) >= cap(s.queue) {
		return Job{}, ErrBusy
	}
	if cost := j.CostMicros; cost > 0 {
		from, to := MonthBounds(s.store.Now(), s.cfg.Location)
		spent, err := s.store.Spent(ctx, from, to)
		if err != nil {
			return Job{}, err
		}
		if st.MonthlyCapMicros == 0 {
			return Job{}, tr.Errorf("The monthly cap is 0: every paid job is refused. An owner raises it in the settings.")
		}
		if spent+cost > st.MonthlyCapMicros {
			return Job{}, tr.Errorf("Refused: this job (%s) would take the month's spending to %s, over the cap of %s (%s already spent, estimates).",
				USD(cost), USD(spent+cost), USD(st.MonthlyCapMicros), USD(spent))
		}
	}
	var err error
	if j, err = s.store.insertJob(ctx, j); err != nil {
		return Job{}, err
	}
	t.job = j
	s.queue <- t // never blocks: only enqueue adds, under submitMu, after the room check
	s.Kick()
	return j, nil
}

// Errors of a background removal.
var (
	ErrNoCutout           = tr.Errorf("No background removal model: an owner chooses one in the settings.")
	ErrCandidateGone      = tr.Errorf("This image no longer exists: its job's images were deleted.")
	ErrAlreadyTransparent = tr.Errorf("This image already has a transparent background: no background removal is needed.")
)

// CutoutCost returns the estimated cost of a background removal (false: no removal model).
func (s *Service) CutoutCost(ctx context.Context) (int64, bool, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return 0, false, err
	}
	m, ok := st.Cutout()
	if !ok {
		return 0, false, nil
	}
	return m.PriceMicros, true, nil
}

// SubmitCutout queues the background removal of candidate sha of job src (a finished job that
// still has it): one image, the candidate at full size (CutoutSide at most), bound to the same
// draft and slot. ErrNoCutout, ErrCandidateGone, ErrAlreadyTransparent, and the refusals of any
// job (key, root, worker, queue, cap).
func (s *Service) SubmitCutout(ctx context.Context, actor Actor, src Job, sha string) (Job, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return Job{}, err
	}
	m, ok := st.Cutout()
	fam, famOK := s.Family(m)
	if !ok || !famOK || fam.Op != OpCutout {
		return Job{}, ErrNoCutout
	}
	if !src.HasResult(sha) {
		return Job{}, ErrCandidateGone
	}
	data, err := readCandidate(s.cfg.Root(), sha, FileImage)
	if errors.Is(err, ErrNotFound) {
		return Job{}, ErrCandidateGone
	}
	if err != nil {
		return Job{}, err
	}
	if clear, err := HasTransparency(data); err != nil {
		return Job{}, err
	} else if clear {
		return Job{}, ErrAlreadyTransparent
	}
	input, err := prepareCutoutInput(data)
	if err != nil {
		return Job{}, err
	}
	j := Job{CreatedAt: s.store.Now().Unix(), CreatedBy: actor.ID, CreatedLogin: actor.Login, Op: OpCutout,
		SourceSHA: sha, DraftID: src.DraftID, Slot: src.Slot, Model: m.ID, Provider: m.Provider, Server: m.Server,
		Endpoint: m.Endpoint, Family: m.Family, Images: 1, CostMicros: Estimate(m, fam, 1, Params{}),
		Refs: []Ref{{SHA256: sha, Source: "candidate:" + sha, Bytes: len(data)}}}
	return s.enqueue(ctx, st, j, task{refs: [][]byte{input}})
}

// Run recovers the jobs a stopped server left, then runs the workers and the metrics refresh
// until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if err := s.ReloadWorkflows(ctx); err != nil {
		s.cfg.Log.Error("imagegen: workflows not read", "error", err)
	}
	if n, err := s.store.recoverJobs(ctx, i18n.Encode(tr.N("The server restarted before the job was sent: nothing was billed.")),
		i18n.Encode(tr.N("The server restarted during the job (the provider may still bill it).")),
		i18n.Encode(tr.N("The server restarted during the job (the image server may still be drawing it)."))); err != nil {
		s.cfg.Log.Error("imagegen: recovery of the interrupted jobs", "error", err)
	} else if n > 0 {
		s.cfg.Log.Warn("imagegen: jobs interrupted by a restart, ended in error", "jobs", n)
	}
	s.started.Store(true)
	defer s.started.Store(false)
	var wg sync.WaitGroup
	for range s.cfg.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case t := <-s.queue:
					s.run(ctx, t)
				}
			}
		}()
	}
	_ = s.Refresh(ctx)
	tick := time.NewTicker(refreshEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-tick.C:
		case <-s.kick:
		}
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			s.cfg.Log.Warn("imagegen: metrics refresh", "error", err)
		}
	}
}

// Running reports whether the worker runs (Run started, its context not ended).
func (s *Service) Running() bool { return s.started.Load() }

// Kick asks for a refresh of the metrics.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// run executes a job: the call to the provider, then the candidates.
func (s *Service) run(ctx context.Context, t task) {
	j := t.job
	log := s.cfg.Log.With("job", j.ID, "model", j.Model)
	// The writes that end a job are done even if the server is stopping.
	done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	defer s.Kick()
	if ok, err := s.store.markRunning(ctx, j.ID); err != nil || !ok {
		if err != nil {
			log.Error("imagegen: job not started", "error", err)
		}
		return
	}
	// A job ends with all its images or none: those written before a failure are removed.
	var results []string
	discard := func() {
		for _, sha := range results {
			if err := removeCandidate(s.cfg.Root(), sha); err != nil {
				log.Warn("imagegen: candidate of a failed job not removed", "sha256", sha, "error", err)
			}
		}
	}
	// A bug (of a provider, of an image decoder) ends the job in error, never the server.
	finished := false
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		log.Error("imagegen: job panicked", "panic", r, "stack", string(debug.Stack()))
		if finished {
			return
		}
		discard()
		msg := i18n.Encode(tr.M("The job stopped on an internal error: %s", clip(fmt.Sprint(r))))
		if err := s.store.fail(done, j.ID, msg, false); err != nil {
			log.Error("imagegen: job state not written", "error", err)
		}
	}()
	local := IsLocal(j.Provider)
	failWith := func(err error) {
		stored, counted := s.errorText(err, local)
		log.Warn("imagegen: job failed", "error", err, "counted", counted)
		if err := s.store.fail(done, j.ID, stored, counted); err != nil {
			log.Error("imagegen: job state not written", "error", err)
		}
	}
	st, err := s.store.Settings(ctx)
	if err != nil {
		failWith(err)
		return
	}
	key, target, err := s.target(st, j.Provider, j.Server)
	prov, ok := s.providers[j.Provider]
	switch {
	case err != nil:
		failWith(notSent{err})
		return
	case !ok:
		failWith(notSent{tr.Errorf("Unknown provider %s.", j.Provider)})
		return
	}
	if j.Provider == KindComfyUI {
		w, ok := s.workflow(j.Endpoint)
		if !ok {
			failWith(notSent{tr.Errorf("The workflow %s is no longer stored: nothing was sent.", j.Endpoint)})
			return
		}
		target.Workflow = w
	}
	root := s.cfg.Root()
	if root == "" {
		failWith(notSent{ErrNoRoot})
		return
	}
	call, stop := context.WithTimeout(ctx, target.Timeout)
	defer stop()
	started := time.Now()
	images, err := prov.Generate(call, key, Request{Family: j.Family, Endpoint: j.Endpoint, Prompt: j.Prompt,
		References: t.refs, Images: j.Images, Params: j.Params, Target: target})
	if err != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		err = timeoutError{target.Timeout}
	}
	stop()
	if err != nil {
		failWith(err)
		return
	}
	per := j.CostMicros / int64(max(len(images), 1))
	for _, im := range images {
		c, err := prepareCandidate(im.Data)
		if err != nil {
			discard()
			failWith(tr.Errorf("An image of the answer is unusable: %v", err))
			return
		}
		sum := sha256.Sum256(c.PNG)
		sha := hex.EncodeToString(sum[:])
		rec := Record{SHA256: sha, Job: j.ID, Provider: j.Provider, Server: j.Server, Model: j.Model, Endpoint: j.Endpoint,
			Family: j.Family, Prompt: j.Prompt, References: j.Refs, Params: j.Params, CostMicros: per,
			CreatedAt: s.store.Now().Unix(), Width: c.Width, Height: c.Height, Op: j.Op, Source: j.SourceSHA,
			Transparent: c.Transparent, DraftID: j.DraftID, Slot: j.Slot}
		if err := writeCandidate(root, sha, c, rec); err != nil {
			discard()
			failWith(tr.Errorf("The images could not be written under the overlay: %v", err))
			return
		}
		results = append(results, sha)
	}
	finished = true
	if err := s.store.finish(done, j.ID, results); err != nil {
		log.Error("imagegen: job state not written", "error", err)
		return
	}
	log.Info("imagegen: job done", "images", len(results), "seconds", int(time.Since(started).Seconds()))
}

// notSent is an error raised before the provider was asked: nothing can have been billed.
type notSent struct{ err error }

func (e notSent) Error() string { return e.err.Error() }
func (e notSent) Unwrap() error { return e.err }

// timeoutError: the provider did not answer within the bound.
type timeoutError struct{ d time.Duration }

func (e timeoutError) Error() string { return "no answer within " + e.d.String() }

// errorText returns the stored message of a failed job (i18n.Encode) and whether it counts
// toward the month's spending; local: the job ran on a local server (nothing billed, never
// counted).
func (s *Service) errorText(err error, local bool) (string, bool) {
	var ns notSent
	var te timeoutError
	var ie *i18n.Error
	counted := !local
	var msg i18n.Msg
	switch {
	case errors.As(err, &te) && local:
		msg = tr.M("No answer within %s: the job was stopped (the image server may still be drawing it).", minutes(te.d))
	case errors.As(err, &te):
		msg = tr.M("No answer within %s: the job was stopped (the provider may still bill it).", minutes(te.d))
	case (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && local:
		msg = tr.N("The server stopped during the job (the image server may still be drawing it).")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		msg = tr.N("The server stopped during the job (the provider may still bill it).")
	case errors.As(err, &ie):
		msg = ie.Msg
	default:
		msg = tr.M("Generation failed: %s", err.Error())
	}
	if errors.As(err, &ns) || IsNotBilled(err) {
		counted = false
	}
	return i18n.Encode(msg), counted
}

// minutes writes a duration in minutes ("10 min"), or seconds under a minute.
func minutes(d time.Duration) string {
	if d >= time.Minute {
		return strconv.Itoa(int(d/time.Minute)) + " min"
	}
	return strconv.Itoa(int(d/time.Second)) + " s"
}

// ---- Candidates -----------------------------------------------------------------------------

// Candidate returns a file of a candidate (FileImage, FileThumb, FileJSON).
func (s *Service) Candidate(sha, suffix string) ([]byte, error) {
	switch suffix {
	case FileImage, FileThumb, FileJSON:
	default:
		return nil, ErrNotFound
	}
	return readCandidate(s.cfg.Root(), sha, suffix)
}

// CandidateRecord returns the record of a candidate (ErrNotFound).
func (s *Service) CandidateRecord(sha string) (Record, error) { return readRecord(s.cfg.Root(), sha) }

// ErrUnfinished: the candidates of a job that has not ended cannot be deleted.
var ErrUnfinished = tr.Errorf("The job has not ended yet: wait for it before deleting its images.")

// DeleteCandidates deletes the candidates of a finished job and records it; it returns the job
// as it was (its results: the deleted images), and false if they were already deleted.
func (s *Service) DeleteCandidates(ctx context.Context, id, actor int64) (Job, bool, error) {
	j, err := s.store.Job(ctx, id)
	if err != nil {
		return Job{}, false, err
	}
	if !j.Finished() {
		return j, false, ErrUnfinished
	}
	if j.DeletedAt != 0 {
		return j, false, nil
	}
	root := s.cfg.Root()
	for _, sha := range j.Results {
		if err := removeCandidate(root, sha); err != nil {
			return j, false, err
		}
	}
	ok, err := s.store.markDeleted(ctx, id, actor)
	return j, ok, err
}

// ---- Key check ------------------------------------------------------------------------------

// Check is the result of a key check.
type Check struct {
	// OK: the provider accepts the key and knows the default model's endpoint; KeyAccepted:
	// the key is accepted (the endpoint may be unknown).
	OK, KeyAccepted bool
	Model           Model
	Err             error
	// Prices: the provider's listed price of each enabled model's endpoint, by endpoint.
	Prices map[string]ListedPrice
}

// falModel returns the fal model a key check is about: the default model when it is a fal one,
// otherwise the first enabled fal generation model, otherwise the first enabled fal one.
func falModel(st Settings) (Model, bool) {
	if m, ok := st.Default(); ok && !IsLocal(m.Provider) {
		return m, true
	}
	for _, cutout := range []bool{false, true} {
		for _, m := range st.Models {
			if m.Enabled && !IsLocal(m.Provider) && m.IsCutout() == cutout {
				return m, true
			}
		}
	}
	return Model{}, false
}

// CheckKey asks fal whether the key is accepted and knows the endpoint of the default model
// (or of the first enabled fal model), then reads the listed prices of the enabled models. Both
// cost nothing.
func (s *Service) CheckKey(ctx context.Context) (Check, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return Check{}, err
	}
	ks := s.keyState(st)
	m, ok := falModel(st)
	if !ok {
		return Check{Err: tr.Errorf("No enabled fal.ai model.")}, nil
	}
	out := Check{Model: m}
	if !ks.Set {
		out.Err = ErrNoKey
		if ks.FileError != nil {
			out.Err = ks.FileError
		}
		return out, nil
	}
	prov, ok := s.providers[m.Provider]
	if !ok {
		out.Err = tr.Errorf("Unknown provider %s.", m.Provider)
		return out, nil
	}
	cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	err = prov.CheckKey(cctx, ks.key, m.Endpoint)
	var pe *ProviderError
	switch {
	case err == nil:
		out.OK, out.KeyAccepted = true, true
	case errors.As(err, &pe) && pe.KeyAccepted:
		out.KeyAccepted, out.Err = true, err
	default:
		out.Err = err
		return out, nil
	}
	var endpoints []string
	for _, em := range st.Enabled() {
		if em.Provider == m.Provider {
			endpoints = append(endpoints, em.Endpoint)
		}
	}
	if prices, err := prov.Prices(cctx, ks.key, endpoints); err == nil {
		out.Prices = prices
	} else {
		s.cfg.Log.Warn("imagegen: listed prices not read", "error", err)
	}
	return out, nil
}

// ProvidersCheck is the result of "Check the providers": the fal key (nil: no enabled fal
// model) and each enabled local server, in the order of the settings.
type ProvidersCheck struct {
	Fal     *Check
	Servers []ServerCheck
}

// CheckProviders checks the fal key when a fal model is enabled (CheckKey), and asks each
// enabled local server, at the same time, whether it answers and runs what its enabled models
// need (ComfyUI: its version and the node types of their workflows; OpenAI-compatible: the
// models it serves). All free: nothing is generated.
func (s *Service) CheckProviders(ctx context.Context) (ProvidersCheck, error) {
	st, err := s.store.Settings(ctx)
	if err != nil {
		return ProvidersCheck{}, err
	}
	var out ProvidersCheck
	if _, ok := falModel(st); ok {
		c, err := s.CheckKey(ctx)
		if err != nil {
			return ProvidersCheck{}, err
		}
		out.Fal = &c
	}
	type check struct {
		checker ServerChecker
		target  Target
		models  []ModelTarget
	}
	var checks []check
	for _, sv := range st.Servers {
		if !sv.Enabled {
			continue
		}
		res := ServerCheck{Server: sv}
		res.Server.Token = ""
		out.Servers = append(out.Servers, res)
		checker, ok := s.providers[sv.Kind].(ServerChecker)
		if !ok {
			out.Servers[len(out.Servers)-1].Err = tr.Errorf("Unknown provider %s.", sv.Kind)
		}
		c := check{checker: checker, target: Target{Server: sv.ID, BaseURL: sv.URL, Token: sv.Token, Timeout: CheckTimeout}}
		for _, m := range st.Models {
			if !m.Enabled || m.Server != sv.ID {
				continue
			}
			mt := ModelTarget{Model: m}
			if m.Provider == KindComfyUI {
				mt.Workflow, _ = s.workflow(m.Endpoint)
			}
			c.models = append(c.models, mt)
		}
		checks = append(checks, c)
	}
	var wg sync.WaitGroup
	for i, c := range checks {
		if c.checker == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
			defer cancel()
			r := c.checker.CheckServer(cctx, c.target, c.models)
			r.Server = out.Servers[i].Server
			out.Servers[i] = r
		}()
	}
	wg.Wait()
	return out, nil
}

// ---- Metrics --------------------------------------------------------------------------------

// snapshot is what the metrics show, read every 30 seconds and after each job.
type snapshot struct {
	counts              []Count
	total, month, limit int64
}

// Refresh reads the metrics again.
func (s *Service) Refresh(ctx context.Context) error {
	counts, total, err := s.store.counts(ctx)
	if err != nil {
		return err
	}
	sp, err := s.Spending(ctx)
	if err != nil {
		return err
	}
	s.snap.Store(&snapshot{counts: counts, total: total, month: sp.SpentMicros, limit: sp.CapMicros})
	return nil
}

// Register adds the bf_imagegen_* series to reg (nil: metrics.Default), once.
func (s *Service) Register(reg *metrics.Registry) {
	if reg == nil {
		reg = metrics.Default
	}
	s.register.Do(func() {
		usd := func(v int64) float64 { return float64(v) / Micro }
		reg.RegisterGauge("bf_imagegen_enabled", "1 when the image generation is on (BF_IMAGEGEN).",
			func() float64 { return 1 })
		reg.RegisterGaugeVec("bf_imagegen_jobs", "Image generation jobs, by model and state.", []string{"model", "state"},
			func() []metrics.Sample {
				var out []metrics.Sample
				for _, c := range s.snap.Load().counts {
					out = append(out, metrics.Sample{Labels: []string{c.Model, c.State}, Value: float64(c.N)})
				}
				return out
			})
		reg.RegisterGauge("bf_imagegen_estimated_cost_usd", "Estimated cost of all the image generation jobs that count, in US dollars.",
			func() float64 { return usd(s.snap.Load().total) })
		reg.RegisterGauge("bf_imagegen_month_estimated_cost_usd", "Estimated cost of this month's image generation jobs, in US dollars.",
			func() float64 { return usd(s.snap.Load().month) })
		reg.RegisterGauge("bf_imagegen_monthly_cap_usd", "Monthly cap of the image generation, in US dollars.",
			func() float64 { return usd(s.snap.Load().limit) })
	})
}
