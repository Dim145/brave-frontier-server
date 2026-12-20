package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/metrics"
	"bfserver/internal/overlay"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { gme.SetLogger(quiet) }

// testDB returns a migrated SQLite database.
func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv)
	if err := d.Migrate(context.Background(), menv); err != nil {
		t.Fatal(err)
	}
	return d
}

// testClock is a clock the tests set.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// fakeProvider is an in-process provider: it answers with the images or the error of the test,
// after the release of the test when hold is set.
type fakeProvider struct {
	mu     sync.Mutex
	calls  []Request
	keys   []string
	images [][]byte
	err    error
	hold   chan struct{}
	panic  any // Generate panics with it (a provider bug)
}

func (p *fakeProvider) Name() string       { return "fal" }
func (p *fakeProvider) Label() string      { return "fal.ai" }
func (p *fakeProvider) Families() []Family { return append([]Family(nil), falFamilies...) }

func (p *fakeProvider) Generate(ctx context.Context, key string, req Request) ([]Image, error) {
	p.mu.Lock()
	p.calls, p.keys = append(p.calls, req), append(p.keys, key)
	hold, images, err, bug := p.hold, p.images, p.err, p.panic
	p.mu.Unlock()
	if bug != nil {
		panic(bug)
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	var out []Image
	for _, im := range images {
		out = append(out, Image{Data: im, ContentType: "image/png"})
	}
	return out, nil
}

func (p *fakeProvider) CheckKey(context.Context, string, string) error { return nil }
func (p *fakeProvider) Prices(context.Context, string, []string) (map[string]ListedPrice, error) {
	return nil, nil
}

func (p *fakeProvider) requests() []Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Request(nil), p.calls...)
}

type svcEnv struct {
	t     *testing.T
	d     *db.DB
	clock *testClock
	prov  *fakeProvider
	svc   *Service
	root  string
	game  string
}

// newSvc returns a service on a fresh database, an overlay root and game files with unit 10011
// (its illustration and its alternate one) and unit 20022 (no alternate).
func newSvc(t *testing.T, cfg Config) *svcEnv {
	t.Helper()
	e := &svcEnv{t: t, d: testDB(t), clock: &testClock{t: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)},
		prov: &fakeProvider{}, root: t.TempDir(), game: t.TempDir()}
	for name, w := range map[string]int{"unit_ills_full_10011.png": 64, "unit_ills_full_10011_2.png": 48, "unit_ills_full_20022.png": 2048} {
		p := filepath.Join(e.game, "content", "unit", "img", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, testPNG(t, w, w*6/7, true), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Store = NewStore(e.d, e.clock.now)
	if cfg.Root == nil {
		cfg.Root = func() string { return e.root }
	}
	if cfg.FindContent == nil {
		cfg.FindContent = func(rel string) (string, bool) {
			p := filepath.Join(e.game, "content", filepath.FromSlash(rel))
			_, err := os.Stat(p)
			return p, err == nil
		}
	}
	cfg.Providers = append([]Provider{e.prov}, cfg.Providers...) // the local providers of the test, if any
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	cfg.Log = quiet
	e.svc = New(cfg)
	return e
}

// start runs the worker until the end of the test.
func (e *svcEnv) start() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	e.t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(5 * time.Second)
	for !e.svc.Running() {
		if time.Now().After(deadline) {
			e.t.Fatal("worker not started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// save writes settings with a key and a cap (USD).
func (e *svcEnv) save(key, monthlyCap string, edit func(*Update)) Settings {
	e.t.Helper()
	st, err := e.svc.Store().Settings(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	in := UpdateFrom(st)
	in.FalKey, in.MonthlyCap = key, monthlyCap
	if edit != nil {
		edit(&in)
	}
	res, err := e.svc.Store().Save(context.Background(), 1, st.Revision, in)
	if err != nil {
		e.t.Fatal(err)
	}
	return res.After
}

// wait returns the job once it has ended.
func (e *svcEnv) wait(id int64) Job {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, err := e.svc.Store().Job(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if j.Finished() {
			return j
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job %d still %s", id, j.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var actor = Actor{ID: 1, Login: "admin"}

func validInput() Input {
	return Input{Model: "nano-banana-pro", Prompt: "the knight in the style of the references", Images: 2,
		Params: Params{Aspect: "5:4", Resolution: "2K"}, Units: "10011", WithAlt: true}
}

// TestSubmitAndRun: a job goes to the provider with its references and comes back as
// candidates under the overlay (image, thumbnail, record), never under content/.
func TestSubmitAndRun(t *testing.T) {
	e := newSvc(t, Config{})
	out1, out2 := testPNG(t, 640, 512, true), testJPEG(t, 200, 160)
	e.prov.images = [][]byte{out1, out2}
	e.save(testKey, "20", nil)
	e.start()
	upload := testJPEG(t, 1500, 900)
	in := validInput()
	in.Uploads = []Upload{{Name: `C:\pics\ref one.jpg`, Data: upload}}
	j, err := e.svc.Submit(context.Background(), actor, in)
	if err != nil {
		t.Fatal(err)
	}
	if j.CostMicros != 300_000 || j.Images != 2 || j.Endpoint != "fal-ai/nano-banana-pro/edit" || j.CreatedLogin != "admin" {
		t.Errorf("job: %+v", j)
	}
	if len(j.Refs) != 3 || j.Refs[0].Source != "unit:10011" || j.Refs[1].Source != "unit:10011:2" ||
		j.Refs[2].Source != "upload:ref one.jpg" || j.Refs[2].Bytes != len(upload) || !ValidSHA(j.Refs[2].SHA256) {
		t.Errorf("refs: %+v", j.Refs)
	}
	j = e.wait(j.ID)
	if j.State != StateDone || len(j.Results) != 2 || j.Error != "" || !j.Counted {
		t.Fatalf("job ended %s %q %v", j.State, j.Error, j.Results)
	}
	reqs := e.prov.requests()
	if len(reqs) != 1 || len(reqs[0].References) != 3 || reqs[0].Images != 2 || reqs[0].Params.Aspect != "5:4" ||
		reqs[0].Prompt != in.Prompt || e.prov.keys[0] != testKey {
		t.Fatalf("provider request: %+v", reqs)
	}
	for _, ref := range reqs[0].References {
		img, format, err := decode(ref)
		if err != nil || format != "png" || img.Bounds().Dx() > RefSide || img.Bounds().Dy() > RefSide {
			t.Errorf("reference sent: %v %s %v", err, format, img.Bounds())
		}
		if o, ok := img.(interface{ Opaque() bool }); !ok || !o.Opaque() {
			t.Error("reference not flattened")
		}
	}
	// The PNG kept byte for byte; the JPEG converted.
	first, err := e.svc.Candidate(j.Results[0], FileImage)
	if err != nil || !bytes.Equal(first, out1) {
		t.Errorf("first candidate: %v", err)
	}
	second, err := e.svc.Candidate(j.Results[1], FileImage)
	if _, format, _ := decode(second); err != nil || format != "png" {
		t.Errorf("second candidate: %v %s", err, format)
	}
	thumb, err := e.svc.Candidate(j.Results[0], FileThumb)
	if im, _, derr := decode(thumb); err != nil || derr != nil || im.Bounds().Dx() != ThumbSide {
		t.Errorf("thumbnail: %v %v", err, derr)
	}
	raw, err := e.svc.Candidate(j.Results[0], FileJSON)
	var rec Record
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.Job != j.ID || rec.SHA256 != j.Results[0] ||
		rec.CostMicros != 150_000 || rec.Width != 640 || rec.Height != 512 || len(rec.References) != 3 || rec.Prompt != in.Prompt {
		t.Errorf("record: %s %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "workshop", "generated", j.Results[0]+".png")); err != nil {
		t.Errorf("candidate not under workshop/generated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "content")); !os.IsNotExist(err) {
		t.Errorf("something written under content/: %v", err)
	}
	if _, err := e.svc.Candidate(j.Results[0], ".exe"); !errors.Is(err, ErrNotFound) {
		t.Errorf("other suffix: %v", err)
	}
	if _, err := e.svc.Candidate("../../etc/passwd", FileImage); !errors.Is(err, ErrNotFound) {
		t.Errorf("bad sha: %v", err)
	}

	// Deleting the candidates: files gone, job kept, second time a no-op.
	if _, _, err := e.svc.DeleteCandidates(context.Background(), 999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown: %v", err)
	}
	before, ok, err := e.svc.DeleteCandidates(context.Background(), j.ID, 7)
	if err != nil || !ok || len(before.Results) != 2 {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if _, err := e.svc.Candidate(j.Results[0], FileImage); !errors.Is(err, ErrNotFound) {
		t.Errorf("candidate still there: %v", err)
	}
	if after, _ := e.svc.Store().Job(context.Background(), j.ID); after.DeletedAt == 0 || after.DeletedBy != 7 {
		t.Errorf("deletion not recorded: %+v", after)
	}
	if _, ok, err := e.svc.DeleteCandidates(context.Background(), j.ID, 7); err != nil || ok {
		t.Errorf("second delete: %v %v", ok, err)
	}
}

// TestGeneratedDirIsTheWorkshop: the candidates live in the workshop directory, which the
// overlay never lists nor publishes.
func TestGeneratedDirIsTheWorkshop(t *testing.T) {
	if GeneratedDir != overlay.WorkshopDir+"/generated" || !overlay.IsWorkshopPath(GeneratedDir+"/x.png") {
		t.Errorf("GeneratedDir %q is not under the workshop directory %q", GeneratedDir, overlay.WorkshopDir)
	}
}

// TestSubmitValidation: the fields of the form.
func TestSubmitValidation(t *testing.T) {
	e := newSvc(t, Config{})
	e.save(testKey, "20", nil)
	e.start()
	cases := []struct {
		name  string
		edit  func(*Input)
		field string
	}{
		{"short prompt", func(in *Input) { in.Prompt = " ab " }, "prompt"},
		{"long prompt", func(in *Input) { in.Prompt = strings.Repeat("é", MaxPromptRunes+1) }, "prompt"},
		{"unknown model", func(in *Input) { in.Model = "nope" }, "model"},
		{"images", func(in *Input) { in.Images = 5 }, "images"},
		{"no images", func(in *Input) { in.Images = 0 }, "images"},
		{"aspect", func(in *Input) { in.Params.Aspect = "7:3" }, "aspect"},
		{"resolution", func(in *Input) { in.Params.Resolution = "8K" }, "resolution"},
		{"transparent", func(in *Input) { in.Params.Transparent = true }, "transparent"},
		{"size", func(in *Input) {
			in.Model, in.Params = "gpt-image", Params{Width: 999, Height: 999}
		}, "size"},
		{"unit ids", func(in *Input) { in.Units = "10011, abc" }, "units"},
		{"too many units", func(in *Input) { in.Units = "1 2 3 4 5 6 7 8 9" }, "units"},
		{"unknown unit", func(in *Input) { in.Units = "55555" }, "units"},
		{"no reference", func(in *Input) { in.Units = "" }, "refs"},
		{"bad upload", func(in *Input) { in.Units, in.Uploads = "", []Upload{{Name: "x.gif", Data: []byte("GIF89a")}} }, "uploads"},
		{"too many uploads", func(in *Input) { in.Uploads = make([]Upload, MaxUploads+1) }, "uploads"},
		{"large upload", func(in *Input) { in.Uploads = []Upload{{Name: "big.png", Data: make([]byte, MaxUploadBytes+1)}} }, "uploads"},
	}
	for _, c := range cases {
		in := validInput()
		c.edit(&in)
		_, err := e.svc.Submit(context.Background(), actor, in)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Field(c.field).ID == "" {
			t.Errorf("%s: %v, want a %s error", c.name, err, c.field)
		}
	}
	// Uploaded images alone are references enough.
	in := validInput()
	in.Units = ""
	ref := testPNG(t, 8, 8, false)
	for range MaxUploads {
		in.Uploads = append(in.Uploads, Upload{Name: "r.png", Data: ref})
	}
	if _, err := e.svc.Submit(context.Background(), actor, in); err != nil {
		t.Errorf("four uploads: %v", err)
	}
	if n := e.count(); n != 1 {
		t.Errorf("%d jobs written, 1 expected", n)
	}
	// The disabled model is refused.
	e.save("", "20", func(u *Update) { u.Models[0].Enabled = false; u.DefaultModel = "gpt-image" })
	if _, err := e.svc.Submit(context.Background(), actor, validInput()); err == nil {
		t.Error("disabled model accepted")
	}
}

func (e *svcEnv) count() int64 {
	e.t.Helper()
	res, err := e.d.Exec(context.Background(), "SELECT COUNT(*) AS n FROM imagegen_jobs;")
	if err != nil {
		e.t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

// TestSubmitRefusals: no key, no root, no worker, the cap.
func TestSubmitRefusals(t *testing.T) {
	ctx := context.Background()
	e := newSvc(t, Config{Root: func() string { return "" }})
	if _, err := e.svc.Submit(ctx, actor, validInput()); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
	e.save(testKey, "20", nil)
	if _, err := e.svc.Submit(ctx, actor, validInput()); !errors.Is(err, ErrNoRoot) {
		t.Errorf("no root: %v", err)
	}

	e = newSvc(t, Config{})
	e.save(testKey, "20", nil)
	if _, err := e.svc.Submit(ctx, actor, validInput()); !errors.Is(err, ErrStopped) {
		t.Errorf("no worker: %v", err)
	}
	e.prov.hold = make(chan struct{})
	defer close(e.prov.hold)
	e.start()

	// Cap 0: every job refused.
	e.save("", "0", nil)
	_, err := e.svc.Submit(ctx, actor, validInput())
	if err == nil || !strings.Contains(err.Error(), "monthly cap is 0") {
		t.Errorf("cap 0: %v", err)
	}
	// Cap 1 USD: 0.30 + 0.30 + 0.30 pass, the fourth (1.20 > 1) is refused, in English and French.
	e.save("", "1", nil)
	for i := range 3 {
		if _, err := e.svc.Submit(ctx, actor, validInput()); err != nil {
			t.Fatalf("job %d: %v", i, err)
		}
	}
	_, err = e.svc.Submit(ctx, actor, validInput())
	var ie *i18n.Error
	if !errors.As(err, &ie) {
		t.Fatalf("over the cap: %v", err)
	}
	if got := i18n.Localize("en", err); got != "Refused: this job ($0.30) would take the month's spending to $1.20, over the cap of $1.00 ($0.90 already spent, estimates)." {
		t.Errorf("cap message: %s", got)
	}
	if got := i18n.Localize("fr", err); !strings.Contains(got, "1,20 $") || !strings.Contains(got, "plafond de 1,00 $") {
		t.Errorf("French cap message: %s", got)
	}
	// 4K doubles the estimate.
	in := validInput()
	in.Images, in.Params.Resolution = 1, "4K"
	e.save("", "2", nil)
	j, err := e.svc.Submit(ctx, actor, in)
	if err != nil || j.CostMicros != 300_000 {
		t.Errorf("4K job: %d %v", j.CostMicros, err)
	}
	// Next month: the spending starts again.
	sp, _ := e.svc.Spending(ctx)
	if sp.SpentMicros != 1_200_000 || sp.CapMicros != 2*Micro {
		t.Errorf("spending: %+v", sp)
	}
	e.clock.set(time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC))
	if sp, _ := e.svc.Spending(ctx); sp.SpentMicros != 0 || sp.From.Month() != time.January {
		t.Errorf("next month: %+v", sp)
	}
}

// TestMonthBoundsZone: the month follows the server's time zone.
func TestMonthBoundsZone(t *testing.T) {
	loc := time.FixedZone("UTC-8", -8*3600)
	from, to := MonthBounds(time.Date(2027, 1, 1, 5, 0, 0, 0, time.UTC), loc) // 31 Dec 21:00 at UTC-8
	if from.Month() != time.December || from.Day() != 1 || to.Month() != time.January || from.Location() != loc {
		t.Errorf("bounds: %v %v", from, to)
	}
}

// TestJobErrors: what a failed job says, and whether it counts toward the cap.
func TestJobErrors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		err     error
		timeout time.Duration
		want    string
		counted bool
	}{
		{"provider refusal", falError(422, []byte(`{"detail":"bad"}`)), 0, "fal refused the request (HTTP 422): bad", false},
		{"bad answer", tr.Errorf("fal returned no image."), 0, "fal returned no image.", true},
		{"plain error", errors.New("boom"), 0, "Generation failed: boom", true},
		{"timeout", nil, time.Second, "No answer within 1 s: the job was stopped (the provider may still bill it).", true},
	}
	for _, c := range cases {
		e := newSvc(t, Config{Timeout: c.timeout})
		e.save(testKey, "20", nil)
		e.prov.err = c.err
		if c.timeout > 0 {
			e.prov.hold = make(chan struct{}) // never released: the call times out
		}
		e.start()
		j, err := e.svc.Submit(ctx, actor, validInput())
		if err != nil {
			t.Fatal(err)
		}
		j = e.wait(j.ID)
		if j.State != StateError || i18n.Decode("en", j.Error) != c.want || j.Counted != c.counted {
			t.Errorf("%s: %s %q counted=%v", c.name, j.State, i18n.Decode("en", j.Error), j.Counted)
		}
		sp, _ := e.svc.Spending(ctx)
		if want := map[bool]int64{true: 300_000, false: 0}[c.counted]; sp.SpentMicros != want {
			t.Errorf("%s: spent %d, want %d", c.name, sp.SpentMicros, want)
		}
	}
	// A provider that panics ends its job in error (not counted), not the server; the worker
	// goes on with the next job.
	e := newSvc(t, Config{Workers: 1})
	e.save(testKey, "20", nil)
	e.prov.panic = "index out of range"
	e.start()
	j, err := e.svc.Submit(ctx, actor, validInput())
	if err != nil {
		t.Fatal(err)
	}
	if j = e.wait(j.ID); j.State != StateError || j.Counted ||
		i18n.Decode("en", j.Error) != "The job stopped on an internal error: index out of range" {
		t.Errorf("panic: %s %q counted=%v", j.State, i18n.Decode("en", j.Error), j.Counted)
	}
	e.prov.mu.Lock()
	e.prov.panic, e.prov.images = nil, [][]byte{testPNG(t, 20, 20, false)}
	e.prov.mu.Unlock()
	if j, err = e.svc.Submit(ctx, actor, validInput()); err != nil {
		t.Fatal(err)
	}
	if j = e.wait(j.ID); j.State != StateDone {
		t.Errorf("job after a panic: %s %q", j.State, j.Error)
	}

	// An unusable image ends the job in error and leaves no file behind.
	e = newSvc(t, Config{})
	e.save(testKey, "20", nil)
	e.prov.images = [][]byte{testPNG(t, 20, 20, false), []byte("not an image")}
	e.start()
	if j, err = e.svc.Submit(ctx, actor, validInput()); err != nil {
		t.Fatal(err)
	}
	if j = e.wait(j.ID); j.State != StateError || !strings.Contains(i18n.Decode("en", j.Error), "unusable") {
		t.Errorf("bad image: %s %q", j.State, j.Error)
	}
	if entries, _ := os.ReadDir(filepath.Join(e.root, "workshop", "generated")); len(entries) != 0 {
		t.Errorf("%d files left by a failed job", len(entries))
	}
}

// TestRecovery: at startup, a queued job was never sent (not counted), a running one may have
// been billed (counted).
func TestRecovery(t *testing.T) {
	ctx := context.Background()
	e := newSvc(t, Config{})
	e.save(testKey, "20", nil)
	now := e.clock.now().Unix()
	q, _ := e.svc.Store().insertJob(ctx, Job{CreatedAt: now, Model: "nano-banana-pro", Provider: "fal", CostMicros: 150_000})
	r, _ := e.svc.Store().insertJob(ctx, Job{CreatedAt: now, Model: "nano-banana-pro", Provider: "fal", CostMicros: 150_000})
	if ok, err := e.svc.Store().markRunning(ctx, r.ID); !ok || err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.DeleteCandidates(ctx, r.ID, 1); !errors.Is(err, ErrUnfinished) {
		t.Errorf("delete of a running job: %v", err)
	}
	e.start()
	jq, _ := e.svc.Store().Job(ctx, q.ID)
	jr, _ := e.svc.Store().Job(ctx, r.ID)
	if jq.State != StateError || jq.Counted || !strings.Contains(i18n.Decode("en", jq.Error), "nothing was billed") {
		t.Errorf("queued: %+v", jq)
	}
	if jr.State != StateError || !jr.Counted || !strings.Contains(i18n.Decode("en", jr.Error), "may still bill") {
		t.Errorf("running: %+v", jr)
	}
	if sp, _ := e.svc.Spending(ctx); sp.SpentMicros != 150_000 {
		t.Errorf("spent after recovery: %d", sp.SpentMicros)
	}
}

// TestKeySources: the key file wins over the stored key; a bad file gives no key.
func TestKeySources(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "fal_key")
	e := newSvc(t, Config{KeyFile: file})
	e.save("stored-key-123456", "20", nil)
	ks, _ := e.svc.Key(ctx)
	if ks.Set || ks.Source != KeyFromFile || ks.FileError == nil {
		t.Errorf("missing file: %+v", ks)
	}
	if err := os.WriteFile(file, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ks, _ = e.svc.Key(ctx); ks.Set || ks.FileError == nil {
		t.Errorf("bad file: %+v", ks)
	}
	if err := os.WriteFile(file, []byte(testKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ks, _ = e.svc.Key(ctx); !ks.Set || ks.key != testKey || ks.Source != KeyFromFile {
		t.Errorf("file: %+v", ks)
	}
	e.prov.images = [][]byte{testPNG(t, 10, 10, false)}
	e.start()
	j, err := e.svc.Submit(ctx, actor, validInput())
	if err != nil {
		t.Fatal(err)
	}
	e.wait(j.ID)
	if e.prov.keys[0] != testKey {
		t.Error("the stored key was used despite the key file")
	}
	e2 := newSvc(t, Config{})
	e2.save("stored-key-123456", "20", nil)
	if ks, _ := e2.svc.Key(ctx); !ks.Set || ks.Source != KeyFromDatabase || ks.key != "stored-key-123456" {
		t.Errorf("database: %+v", ks)
	}
}

// TestCheckKey: the check asks the provider of the default model.
func TestCheckKey(t *testing.T) {
	ctx := context.Background()
	e := newSvc(t, Config{})
	res, err := e.svc.CheckKey(ctx)
	if err != nil || res.OK || !errors.Is(res.Err, ErrNoKey) {
		t.Errorf("no key: %+v %v", res, err)
	}
	e.save(testKey, "20", nil)
	if res, err = e.svc.CheckKey(ctx); err != nil || !res.OK || res.Model.ID != "nano-banana-pro" {
		t.Errorf("key: %+v %v", res, err)
	}
}

// TestMetrics: the bf_imagegen_* series after a refresh.
func TestMetrics(t *testing.T) {
	ctx := context.Background()
	e := newSvc(t, Config{})
	e.save(testKey, "20", nil)
	now := e.clock.now().Unix()
	for _, j := range []Job{{CreatedAt: now, Model: "nano-banana-pro", CostMicros: 300_000},
		{CreatedAt: now - 40*86400, Model: "gpt-image", CostMicros: 250_000}} {
		if _, err := e.svc.Store().insertJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	reg := metrics.New()
	e.svc.Register(reg)
	if err := e.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	reg.Write(&b)
	out := b.String()
	for _, want := range []string{"bf_imagegen_enabled 1", `bf_imagegen_jobs{model="gpt-image",state="queued"} 1`,
		`bf_imagegen_jobs{model="nano-banana-pro",state="queued"} 1`, "bf_imagegen_estimated_cost_usd 0.55",
		"bf_imagegen_month_estimated_cost_usd 0.3", "bf_imagegen_monthly_cap_usd 20"} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("metrics: %q missing\n%s", want, out)
		}
	}
	if strings.Contains(out, testKey) {
		t.Error("the key in the metrics")
	}
}
