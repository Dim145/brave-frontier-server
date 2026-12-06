package workshop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
}

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

// pngOf returns a PNG image of w × h pixels (colour c, for different bytes).
func pngOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = c
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func writeFile(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	t     *testing.T
	s     *Service
	ov    *overlay.Service
	db    *db.DB
	dir   string
	root  string // the overlay
	game  string // a game content root
	actor Actor
	model []byte // the icon of the template token 8112
}

// newFixture: the image's event_token_mst (1, 8112, and 9000 already taken), the icons of
// token 8112 and a game file named after a token 9005; a file "event_token_9006…" elsewhere
// in the content (name index).
func newFixture(t *testing.T, kinds ...Kind) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, db: testDB(t), dir: dir, root: filepath.Join(dir, "balance"), game: filepath.Join(dir, "game"),
		actor: Actor{ID: 1, Login: "admin", IP: "127.0.0.1"}}
	writeFile(t, filepath.Join(dir, "mst", "event_token_mst.json"),
		[]byte(`{"l234vdKs":[{"Slkc395l":"1","s35idar9":"ET 0001"},{"Slkc395l":"8112","s35idar9":"Rift Memorial"},{"Slkc395l":"9000","s35idar9":"Taken"}]}`))
	f.model = pngOf(t, 98, 98, 10)
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_token_8112_item_icon.png"), f.model)
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_token_8112_small_icon.png"), pngOf(t, 31, 40, 10))
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_token_8112_icon.png"), pngOf(t, 45, 62, 10))
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_exchange_8112_label1.png"), pngOf(t, 260, 156, 10))
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_exchange_8112_label2.png"), pngOf(t, 260, 156, 11))
	writeFile(t, filepath.Join(f.game, "content", "mytown_top", "event_token_9005_item_icon.png"), pngOf(t, 98, 98, 20))
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
	f.ov = overlay.New(overlay.Config{Root: f.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: f.db, Log: quiet, Now: now})
	names := map[string]bool{"event_token_9006_item_icon.png": true, "event_token_8112_item_icon.png": true}
	cfg := Config{DB: f.db, Overlay: f.ov, GameRoots: []string{f.game}, GameHasName: func(n string) bool { return names[n] },
		Log: quiet, Now: now}
	if len(kinds) > 0 {
		cfg.Kinds = kinds
	}
	f.s = New(cfg)
	return f
}

func (f *fixture) count(sql string, args ...any) int64 {
	f.t.Helper()
	res, err := f.db.Exec(ctx, sql, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

func (f *fixture) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(rel)))
	return err == nil
}

// copyModel copies the files of the template token 8112 into the slots slots of content id.
func (f *fixture) copyModel(id int64, slots ...string) {
	f.t.Helper()
	for _, slot := range slots {
		for _, tf := range tokenFiles {
			if tf.name == slot {
				if _, err := f.s.CopyGameFile(ctx, f.actor, id, slot, fmt.Sprintf(tf.pattern, 8112)); err != nil {
					f.t.Fatal(err)
				}
			}
		}
	}
}

// allSlots returns the five slots of a token.
func allSlots() []string {
	var out []string
	for _, tf := range tokenFiles {
		out = append(out, tf.name)
	}
	return out
}

// token returns a draft token, its five files copied from the template if icons.
func (f *fixture) token(id, name string, icons bool) *Draft {
	f.t.Helper()
	d, err := f.s.Create(ctx, f.actor, "token", Form{"id": id, "template": "8112", "name": name})
	if err != nil {
		f.t.Fatal(err)
	}
	if icons {
		f.copyModel(d.ID, allSlots()...)
		if d, err = f.s.Get(ctx, d.ID); err != nil {
			f.t.Fatal(err)
		}
	}
	return d
}

func fieldErrors(err error) string {
	var in *InputError
	if !errors.As(err, &in) {
		return ""
	}
	var out []string
	for _, e := range in.Errors {
		out = append(out, e.Field+": "+en(e.Msg))
	}
	return strings.Join(out, " | ")
}

// TestDrafts (batch AT2) checks the first free id of the range (neither in the tables nor in
// a draft), the form checks, optimistic concurrency, the free deletion of a never-published
// draft; the dry-run verdict kept.
func TestDrafts(t *testing.T) {
	f := newFixture(t)
	form, err := f.s.NewForm(ctx, "token", "")
	if err != nil || form.Get("id") != "9001" || form.Get("template") != "8112" {
		t.Fatalf("new form: %v %v", form, err)
	}
	for _, c := range []struct {
		form Form
		want string
	}{
		{Form{"id": "8999", "template": "8112", "name": "A"}, "id: The event token id ranges from 9000 to 9999."},
		{Form{"id": "09001", "template": "8112", "name": "A"}, "id: The id is an integer"},
		{Form{"id": "9000", "template": "8112", "name": "A"}, "id: The id 9000 is already taken in the game tables."},
		{Form{"id": "9001", "template": "8112", "name": ""}, "name: Name: required."},
		{Form{"id": "9001", "template": "77", "name": "A"}, "template: The template token 77 is not in event_token_mst."},
		{Form{"id": "9001", "template": "8112", "name": "A\tB"}, "name: Name: a single line"},
	} {
		if _, err := f.s.Create(ctx, f.actor, "token", c.form); !strings.HasPrefix(fieldErrors(err), c.want) {
			t.Errorf("%v: %v, want %q", c.form, err, c.want)
		}
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;"); n != 0 {
		t.Fatalf("%d draft(s) after refusals", n)
	}

	d := f.token("9001", "Test token", false)
	if d.State() != StatePending || d.Revision != 1 || d.Verdict != VerdictIncomplete || !strings.Contains(enStored(d.VerdictText), "icon") {
		t.Fatalf("draft: %+v", d)
	}
	if _, err := f.s.Create(ctx, f.actor, "token", Form{"id": "9001", "template": "8112", "name": "B"}); !strings.Contains(fieldErrors(err), "another workshop content") {
		t.Fatalf("id of another draft: %v", err)
	}
	if form, _ = f.s.NewForm(ctx, "token", ""); form.Get("id") != "9002" {
		t.Fatalf("id proposed after a draft: %v", form)
	}
	var conflict *ConflictError
	if _, err := f.s.Save(ctx, f.actor, d.ID, 7, Form{"id": "9001", "template": "8112", "name": "X"}); !errors.As(err, &conflict) {
		t.Fatalf("stale revision: %v", err)
	}
	d, err = f.s.Save(ctx, f.actor, d.ID, 1, Form{"id": "9003", "template": "8112", "name": "Renamed"})
	if err != nil || d.Revision != 2 || d.Ident != "9003" || d.Name() != "Renamed" {
		t.Fatalf("save: %+v %v", d, err)
	}
	if same, err := f.s.Save(ctx, f.actor, d.ID, 2, d.Form); err != nil || same.Revision != 2 {
		t.Fatalf("identical save: %+v %v", same, err)
	}
	if err := f.s.Delete(ctx, f.actor, d.ID, 1); !errors.As(err, &conflict) {
		t.Fatalf("delete on a stale revision: %v", err)
	}
	if err := f.s.Delete(ctx, f.actor, d.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Get(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action LIKE 'workshop.draft.%';"); n != 3 {
		t.Fatalf("%d draft audit row(s)", n)
	}
}

// TestDeposit (batch AT1) checks: PNG decoded and bounded, dimensions compared with the
// template, copy of a game file; rejection of a game name (exact path, or same name
// elsewhere); the file kept in the overlay's upload area, which the game does not serve.
func TestDeposit(t *testing.T) {
	f := newFixture(t)
	d := f.token("9001", "Jeton", false)
	var fe *FileError
	for _, c := range []struct {
		name, slot string
		data       []byte
		want       string
	}{
		{"not a PNG", "item_icon", []byte("GIF89a…"), "This is not a PNG image"},
		{"truncated PNG", "item_icon", pngOf(t, 98, 98, 1)[:60], "The PNG image cannot be"},
		{"empty", "item_icon", nil, "The file is empty."},
		{"too big", "item_icon", make([]byte, MaxFileBytes+1), "MiB at most"},
		{"unknown slot", "background", pngOf(t, 4, 4, 1), "has no slot \"background\""},
	} {
		if _, err := f.s.Deposit(ctx, f.actor, d.ID, c.slot, c.data, "upload"); !errors.As(err, &fe) || !strings.Contains(en(fe.Msg), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	small := pngOf(t, 50, 50, 3)
	file, err := f.s.Deposit(ctx, f.actor, d.ID, "small_icon", small, "upload")
	if err != nil || file.Width != 50 || file.Path != "mytown_top/event_token_9001_small_icon.png" || file.Published() {
		t.Fatalf("deposit: %+v %v", file, err)
	}
	if !f.exists("workshop/uploads/" + file.SHA) {
		t.Fatal("file missing from the depot")
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, "item_icon", "mytown_top/event_token_8112_item_icon.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, "item_icon", "../secret.png"); !errors.As(err, &fe) {
		t.Fatalf("copy outside the content: %v", err)
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, "item_icon", "mytown_top/absent.png"); !errors.As(err, &fe) {
		t.Fatalf("copy of a missing file: %v", err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	j, err := f.s.Judge(ctx, d)
	if err != nil || j.Status != VerdictIncomplete || len(j.Files) != 5 || !strings.Contains(en(j.Text), "Event Bazaar button") {
		t.Fatalf("incomplete judgement: %+v %v", j, err)
	}
	f.copyModel(d.ID, "icon", "label1", "label2")
	d, _ = f.s.Get(ctx, d.ID)
	j, err = f.s.Judge(ctx, d)
	if err != nil || j.Status != VerdictReady || len(j.Files) != 5 {
		t.Fatalf("judgement: %+v %v", j, err)
	}
	for _, st := range j.Files {
		switch st.Slot.Name {
		case "item_icon":
			if st.State != FileToWrite || st.DimsDiffer || st.File.Source != "copy:mytown_top/event_token_8112_item_icon.png" {
				t.Errorf("icon: %+v", st)
			}
		case "small_icon":
			if st.State != FileToWrite || !st.DimsDiffer || st.ModelW != 31 || st.ModelH != 40 {
				t.Errorf("small icon: %+v", st)
			}
		}
	}
	// The same file a second time: nothing changes; another one replaces the old pending one.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "small_icon", small, "upload"); err != nil {
		t.Fatal(err)
	}
	other := pngOf(t, 31, 40, 4)
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "small_icon", other, "upload"); err != nil {
		t.Fatal(err)
	}
	if f.exists("workshop/uploads/" + file.SHA) {
		t.Error("the old pending file, no longer used, stayed in the depot")
	}
	data, got, err := f.s.FileData(ctx, d.ID, "small_icon")
	if err != nil || !bytes.Equal(data, other) || got.Width != 31 {
		t.Fatalf("preview: %v %+v", err, got)
	}

	// A game name: exact path (9005), or same name elsewhere in the content (9006).
	for id, want := range map[string]string{"9005": "is a game file", "9006": "A game file is already called"} {
		g := f.token(id, "Jeton "+id, false)
		if _, err := f.s.Deposit(ctx, f.actor, g.ID, "item_icon", pngOf(t, 98, 98, 9), "upload"); !errors.As(err, &fe) || !strings.Contains(en(fe.Msg), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.file.upload';"); n != 6 {
		t.Fatalf("%d deposit audit row(s)", n)
	}
}

// TestPublish (batch AT2) checks all-or-nothing publication. Missing file, content rejected
// by the overlay, different published file at this path, plan changed since the preview:
// nothing is written. Then the publication: files written once, row merged by key, drafts
// published, publication and audit; a published file can no longer be replaced, published
// content cannot be withdrawn but can be modified.
func TestPublish(t *testing.T) {
	f := newFixture(t)
	d := f.token("9001", "Test token", false)
	nothingWritten := func(what string) {
		t.Helper()
		if f.exists("server/mst/event_token_mst.json") || f.exists("workshop/content") || f.count("SELECT COUNT(*) AS n FROM admin_workshop_publications;") != 0 {
			t.Fatalf("%s: something was written", what)
		}
	}

	// Missing file.
	p, err := f.s.Plan(ctx)
	if err != nil || len(p.Contents) != 1 || !p.Blocked() || !strings.Contains(strings.Join(ens(p.Problems), " "), "to upload or to copy") {
		t.Fatalf("plan without icons: %+v %v", p, err)
	}
	var refused *RefusedError
	if _, err := f.s.Publish(ctx, f.actor, p.Key); !errors.As(err, &refused) {
		t.Fatalf("publication without icons: %v", err)
	}
	nothingWritten("missing file")
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.publish' AND result = 'refused';"); n != 1 {
		t.Fatalf("%d refusal(s) in the log", n)
	}

	f.copyModel(d.ID, allSlots()...)
	p, err = f.s.Plan(ctx)
	if err != nil || p.Blocked() || len(p.Changes) != 1 || len(p.ToWrite()) != 5 || p.Report == nil || p.Report.Blocked {
		t.Fatalf("plan: %+v %v", p, err)
	}
	var changed *PlanChangedError
	if _, err := f.s.Publish(ctx, f.actor, "autre"); !errors.As(err, &changed) {
		t.Fatalf("plan of another preview: %v", err)
	}
	nothingWritten("other plan")

	// Content rejected by the overlay: an event_token_mst override that the server
	// would reject (unknown column); the token's row is merged into it, the whole is rejected.
	bad := []byte(`{"format": 1, "table": "event_token_mst.json", "key": ["Slkc395l"], "rows": [{"Slkc395l": "7", "unknown": "x"}]}`)
	writeFile(t, filepath.Join(f.root, "server", "mst", "event_token_mst.json"), bad)
	if _, err := f.s.Publish(ctx, f.actor, p.Key); !errors.As(err, &changed) {
		t.Fatalf("overlay changed since the preview: %v", err)
	}
	p, _ = f.s.Plan(ctx)
	if !p.Blocked() || !strings.Contains(strings.Join(ens(p.Problems), " "), "server/mst/event_token_mst.json would be rejected") {
		t.Fatalf("plan rejected by the overlay: %+v", p.Problems)
	}
	if _, err := f.s.Publish(ctx, f.actor, p.Key); !errors.As(err, &refused) {
		t.Fatalf("publication rejected by the overlay: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.root, "server", "mst", "event_token_mst.json")); !bytes.Equal(b, bad) || f.exists("workshop/content") {
		t.Fatal("rejected content: something was written")
	}
	if err := os.Remove(filepath.Join(f.root, "server", "mst", "event_token_mst.json")); err != nil {
		t.Fatal(err)
	}

	// A file already published at this path with other bytes.
	taken := filepath.Join(ContentRoot(f.root), "content", "mytown_top", "event_token_9001_item_icon.png")
	writeFile(t, taken, pngOf(t, 98, 98, 77))
	p, _ = f.s.Plan(ctx)
	if _, err := f.s.Publish(ctx, f.actor, p.Key); !errors.As(err, &refused) ||
		!strings.Contains(strings.Join(ens(p.Problems), " "), "is already published by the workshop with other bytes") {
		t.Fatalf("file conflict: %v %v", err, p.Problems)
	}
	if f.exists("server/mst/event_token_mst.json") || f.exists("workshop/content/content/mytown_top/event_token_9001_small_icon.png") {
		t.Fatal("file conflict: something was written")
	}
	if err := os.RemoveAll(ContentRoot(f.root)); err != nil {
		t.Fatal(err)
	}

	// A failure to record the publication rolls everything back: files removed, overlay restored.
	if _, err := f.db.Exec(ctx, "ALTER TABLE admin_workshop_publications RENAME TO cachee;"); err != nil {
		t.Fatal(err)
	}
	p, _ = f.s.Plan(ctx)
	if _, err := f.s.Publish(ctx, f.actor, p.Key); err == nil {
		t.Fatal("publication without the publications table")
	}
	if f.exists("server/mst/event_token_mst.json") || f.exists("workshop/content/content/mytown_top/event_token_9001_item_icon.png") {
		t.Fatal("failed registration: files not given back")
	}
	if _, err := f.db.Exec(ctx, "ALTER TABLE cachee RENAME TO admin_workshop_publications;"); err != nil {
		t.Fatal(err)
	}

	// The publication.
	p, _ = f.s.Plan(ctx)
	pub, err := f.s.Publish(ctx, f.actor, p.Key)
	if err != nil || pub.ID == 0 || len(pub.Contents) != 1 || len(pub.Files) != 5 || !pub.Files[0].Written || len(pub.Versions) != 1 {
		t.Fatalf("publication: %+v %v", pub, err)
	}
	icon, err := os.ReadFile(filepath.Join(ContentRoot(f.root), "content", "mytown_top", "event_token_9001_item_icon.png"))
	if err != nil || !bytes.Equal(icon, f.model) {
		t.Fatalf("published icon: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ContentRoot(f.root), "content", "mytown_top", "event_exchange_9001_label1.png")); err != nil {
		t.Fatalf("published label: %v", err)
	}
	text, _ := os.ReadFile(filepath.Join(f.root, "server", "mst", "event_token_mst.json"))
	var file struct {
		Key  []string          `json:"key"`
		Rows []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(text, &file); err != nil || len(file.Key) != 1 || file.Key[0] != "Slkc395l" || len(file.Rows) != 1 ||
		!strings.Contains(string(file.Rows[0]), `"Test token"`) {
		t.Fatalf("override: %v %s", err, text)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if d.State() != StatePublished || d.PublicationID != pub.ID || !d.Files[0].Published() {
		t.Fatalf("after publication: %+v", d)
	}
	// Two workshop versions (the test rolled back, then the publication), and the rollback.
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = 'server/mst/event_token_mst.json' AND origin = 'workshop';"); n != 2 {
		t.Fatalf("%d workshop version(s)", n)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = 'server/mst/event_token_mst.json' AND origin = 'rollback';"); n != 1 {
		t.Fatalf("%d rollback(s)", n)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.publish' AND result = 'ok';"); n != 1 {
		t.Fatalf("%d publication(s) in the log", n)
	}
	if _, err := f.s.Publish(ctx, f.actor, ""); !errors.Is(err, ErrNothing) {
		t.Fatalf("nothing to publish: %v", err)
	}
	if pubs, err := f.s.Publications(ctx, 5); err != nil || len(pubs) != 1 || pubs[0].Contents[0].Ident != "9001" {
		t.Fatalf("publications: %+v %v", pubs, err)
	}

	// Published: the file can no longer be replaced (the same one is accepted), the content
	// cannot be withdrawn and keeps its id; it can be modified and republished without
	// rewriting its files.
	var fe *FileError
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "item_icon", pngOf(t, 98, 98, 5), "upload"); !errors.As(err, &fe) ||
		!strings.Contains(en(fe.Msg), "is already published by the workshop with other bytes") {
		t.Fatalf("published file replaced: %v", err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "item_icon", f.model, "upload"); err != nil {
		t.Fatalf("same file: %v", err)
	}
	if err := f.s.Delete(ctx, f.actor, d.ID, d.Revision); err == nil {
		t.Fatal("published content deleted")
	}
	if _, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, Form{"id": "9002", "template": "8112", "name": "X"}); !strings.Contains(fieldErrors(err), "keeps its id") {
		t.Fatalf("id of a published content changed: %v", err)
	}
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, Form{"id": "9001", "template": "8112", "name": "Renamed token"}); err != nil || d.State() != StateModified {
		t.Fatalf("change: %+v %v", d, err)
	}
	p, _ = f.s.Plan(ctx)
	if len(p.ToWrite()) != 0 || p.Blocked() {
		t.Fatalf("second plan: %+v", p)
	}
	pub, err = f.s.Publish(ctx, f.actor, p.Key)
	if err != nil || len(pub.Files) != 5 || pub.Files[0].Written || pub.Files[4].Written {
		t.Fatalf("second publication: %+v %v", pub, err)
	}
	if text, _ = os.ReadFile(filepath.Join(f.root, "server", "mst", "event_token_mst.json")); !strings.Contains(string(text), "Renamed token") ||
		strings.Contains(string(text), "Test token") {
		t.Fatalf("override after change: %s", text)
	}
}

// fakeItem is a test kind that publishes an item through server/client_units_workshop.json
// (extension X17), to exercise the regeneration of the file.
type fakeItem struct{}

func (fakeItem) Info() KindInfo {
	return KindInfo{ID: "item", Label: plain("Item"), Plural: plain("Items"), Icon: "gem", Lo: 900001, Hi: 999999,
		Fields: []Field{{Name: "id", Label: plain("Id"), Type: FieldID}, {Name: "name", Label: plain("Name"), Type: FieldText, Required: true}}}
}
func (fakeItem) New(*Env, string) (Form, error)    { return Form{"name": ""}, nil }
func (fakeItem) Check(*Env, Form) []FieldError     { return nil }
func (fakeItem) Slots(*Env, Form) []Slot           { return nil }
func (fakeItem) Used(*Env) (map[int64]bool, error) { return map[int64]bool{}, nil }
func (fakeItem) Contribute(_ *Env, f Form, b *Build) error {
	b.ClientItem(f.Get("id"))
	row, _ := json.Marshal(map[string]string{"kixHbe54": f.Get("id"), "c7Z6xDB2": f.Get("name")})
	b.ClientRows("item_mst.json", row)
	return nil
}

// TestClientUnitsWorkshopFile (extension X17) checks that the workshop regenerates
// server/client_units_workshop.json entirely from all its content (published and to be
// published); without content feeding it, it removes it; an identical file is not rewritten.
func TestClientUnitsWorkshopFile(t *testing.T) {
	f := newFixture(t, tokenKind{}, fakeItem{})
	a, err := f.s.Create(ctx, f.actor, "item", Form{"id": "900001", "name": "First"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.s.Create(ctx, f.actor, "item", Form{"id": "900002", "name": "Second"})
	if err != nil {
		t.Fatal(err)
	}
	// a published (by hand, for the test), b pending: the file carries both.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = $1;", a.ID); err != nil {
		t.Fatal(err)
	}
	drafts, _ := f.s.List(ctx)
	changes, err := f.s.changes(f.s.env(ctx), drafts, map[int64]bool{b.ID: true})
	if err != nil || len(changes) != 1 || changes[0].Path != overlay.PathClientUnitsWorkshop || changes[0].Delete {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	want := "{\n  \"format\": 1,\n  \"items\": [\n    \"900001\",\n    \"900002\"\n  ],\n  \"rows\": {\n    \"item_mst.json\": [\n" +
		"      {\n        \"c7Z6xDB2\": \"First\",\n        \"kixHbe54\": \"900001\"\n      },\n" +
		"      {\n        \"c7Z6xDB2\": \"Second\",\n        \"kixHbe54\": \"900002\"\n      }\n    ]\n  }\n}\n"
	if string(changes[0].Content) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", changes[0].Content, want)
	}
	// The same file already there: nothing to write.
	writeFile(t, filepath.Join(f.root, filepath.FromSlash(overlay.PathClientUnitsWorkshop)), changes[0].Content)
	if changes, err = f.s.changes(f.s.env(ctx), drafts, map[int64]bool{b.ID: true}); err != nil || len(changes) != 0 {
		t.Fatalf("identical file: %+v %v", changes, err)
	}
	// No content feeds it: it is removed.
	f.s.kinds = []Kind{tokenKind{}}
	if changes, err = f.s.changes(f.s.env(ctx), nil, nil); err != nil || len(changes) != 1 || !changes[0].Delete {
		t.Fatalf("without content: %+v %v", changes, err)
	}
}

// TestContentRoots (batches AT1 and AT2) checks that the root of the published files is added
// last, only if it exists.
func TestContentRoots(t *testing.T) {
	dir := t.TempDir()
	roots := []string{"/data/game_content", "/data/couches"}
	if got, added := ContentRoots(roots, filepath.Join(dir, "balance")); added || len(got) != 2 {
		t.Fatalf("without publication: %v %v", got, added)
	}
	if got, added := ContentRoots(roots, ""); added || len(got) != 2 {
		t.Fatalf("overlay off: %v %v", got, added)
	}
	// A root published by the code before 2026-12-06 (atelier/contenu), then the current one too:
	// both are content roots, the current one first.
	writeFile(t, filepath.Join(dir, "balance", "atelier", "contenu", "content", "a.png"), []byte("x"))
	got, added := ContentRoots(roots, filepath.Join(dir, "balance"))
	if !added || len(got) != 3 || got[2] != filepath.Join(dir, "balance", "atelier", "contenu") || got[0] != roots[0] {
		t.Fatalf("with an old publication: %v %v", got, added)
	}
	writeFile(t, filepath.Join(dir, "balance", "workshop", "content", "content", "b.png"), []byte("y"))
	got, added = ContentRoots(roots, filepath.Join(dir, "balance"))
	if !added || len(got) != 4 || got[2] != filepath.Join(dir, "balance", "workshop", "content") ||
		got[3] != filepath.Join(dir, "balance", "atelier", "contenu") {
		t.Fatalf("with both: %v %v", got, added)
	}
	if again, added := ContentRoots(got, filepath.Join(dir, "balance")); added || len(again) != 4 {
		t.Fatalf("roots already there: %v %v", again, added)
	}
	for rel, want := range map[string]bool{"a.png": true, "b.png": true, "c.png": false, "../x": false} {
		if PublishedFile(filepath.Join(dir, "balance"), rel) != want {
			t.Errorf("PublishedFile(%s) != %v", rel, want)
		}
	}
	if len(roots) != 2 {
		t.Fatal("the original roots changed")
	}
}
