package content

// Go extension X42 (docs/intended-deviations.md): a served file that only stands in for a game
// file nobody has is told from the others, by its content or by the stand-ins.json of its root,
// and its path stays among the files still wanted.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

func sumOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// The bodies of the test fillers: the real ones are files of a third party, not kept here.
const (
	testEmptyScene = "*,type=STOP,id=-1,#\r\n*,type=PLAYWAIT,param=0.5,#\r\n"
	testFiller     = "PNG of four pixels, all empty"
)

// withTestPrints adds the test fillers to the known ones for the time of a test.
func withTestPrints(t *testing.T) {
	t.Helper()
	old := standInPrints
	standInPrints = append(slices.Clone(old),
		fingerprint{int64(len(testEmptyScene)), sumOf(testEmptyScene), KindEmptyScene},
		fingerprint{int64(len(testFiller)), sumOf(testFiller), KindFillerImage})
	t.Cleanup(func() { standInPrints = old })
}

func paths(list []StandIn) []string {
	out := make([]string, 0, len(list))
	for _, si := range list {
		out = append(out, si.Path+" "+si.Kind)
	}
	return out
}

// TestStandInPrints: the table of the known fillers is well formed.
func TestStandInPrints(t *testing.T) {
	seen := map[string]bool{}
	for _, fp := range standInPrints {
		if raw, err := hex.DecodeString(fp.sum); err != nil || len(raw) != sha256.Size || fp.sum != strings.ToLower(fp.sum) ||
			fp.size <= 0 || !ValidStandInKind(fp.kind) || seen[fp.sum] {
			t.Errorf("fingerprint %+v", fp)
		}
		seen[fp.sum] = true
	}
}

// TestStandInDetection: a filler is known by its content under any name, a declared file by the
// stand-ins.json of its root and its SHA-256; both are served like any file. A file of the same
// size or of the same name with another content is a game file.
func TestStandInDetection(t *testing.T) {
	withTestPrints(t)
	first, second := t.TempDir(), t.TempDir()
	same := strings.Repeat("x", len(testEmptyScene)) // the size of a filler, another content
	writeFile(t, first, "content/event/2019_Winter_M02.txt", testEmptyScene)
	writeFile(t, first, "content/event/real_story.txt", same)
	writeFile(t, first, "content/unit/img/unit_anime_810177.png", testFiller)
	writeFile(t, first, "content/dungeon/dungeon_battle_103100.jpg", "copy of another backdrop")
	writeFile(t, first, "content/dungeon/dungeon_battle_80041.jpg", "copy of another backdrop") // the file it copies
	writeFile(t, first, "content/event/FT2_Merged.txt", "the original, found since")
	writeFile(t, first, StandInManifest, `{"files": [
		{"path": "content/dungeon/dungeon_battle_103100.jpg", "sha256": "`+sumOf("copy of another backdrop")+`", "kind": "copy", "note": "byte copy of\n dungeon_battle_80041.jpg"},
		{"path": "/content/event/FT2_Merged.txt", "sha256": "`+strings.ToUpper(sumOf("an assembled scene"))+`", "kind": "assembled"},
		{"path": "content/event/gone.txt", "sha256": "`+sumOf("x")+`"},
		{"path": "mst/Ver1_x.dat", "sha256": "`+sumOf("x")+`"},
		{"path": "content/../secret.txt", "sha256": "`+sumOf("x")+`"},
		{"path": "content/event/short.txt", "sha256": "abc"},
		{"path": "content/event/kind.txt", "sha256": "`+sumOf("x")+`", "kind": "fake"},
		{"path": "content/dungeon/dungeon_battle_103100.jpg", "sha256": "`+sumOf("x")+`"}
	]}`)
	// The second root declares a file the first root serves at the same path: its declaration
	// speaks of its own file, which is not the one served.
	writeFile(t, second, "content/event/real_story.txt", "a stand-in under the first root's file")
	writeFile(t, second, "content/event/Easter2018_01.txt", "an assembled scene")
	writeFile(t, second, StandInManifest, `{"files": [
		{"path": "content/event/real_story.txt", "sha256": "`+sumOf("a stand-in under the first root's file")+`", "kind": "other"},
		{"path": "content/event/Easter2018_01.txt", "sha256": "`+sumOf("an assembled scene")+`", "kind": "assembled"}
	]}`)
	s, err := New([]string{first, second}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/content/dungeon/dungeon_battle_103100.jpg copy", "/content/event/2019_Winter_M02.txt empty-scene",
		"/content/event/Easter2018_01.txt assembled", "/content/unit/img/unit_anime_810177.png filler-image"}
	if got := paths(s.StandIns()); !slices.Equal(got, want) || s.StandInCount() != 4 {
		t.Fatalf("stand-ins: %q", got)
	}
	// Served like any file: the game does not stop.
	if code, body, _ := get(s, "/content/event/2019_Winter_M02.txt"); code != 200 || body != testEmptyScene {
		t.Errorf("served: %d %q", code, body)
	}
	if n, _ := s.MissStats(); n != 0 {
		t.Errorf("%d missing path(s) after a stand-in was served", n)
	}
	si, ok := s.StandInFor("/content/dungeon/dungeon_battle_103100.jpg")
	if !ok || !si.Declared || si.Note != "byte copy of dungeon_battle_80041.jpg" || si.Size != int64(len("copy of another backdrop")) {
		t.Errorf("declared: %+v %v", si, ok)
	}
	if si, ok := s.StandInFor("content/event/2019_Winter_M02.txt"); !ok || si.Declared || si.Kind != KindEmptyScene {
		t.Errorf("by content: %+v %v", si, ok)
	}
	// By its name under another directory, as the server serves it.
	if si, ok := s.StandInFor("/content/_dlcbundle/X/unit_anime_810177.png"); !ok || si.Path != "/content/unit/img/unit_anime_810177.png" {
		t.Errorf("by name: %+v %v", si, ok)
	}
	for _, p := range []string{"/content/event/real_story.txt", "/content/dungeon/dungeon_battle_80041.jpg", "/content/event/FT2_Merged.txt",
		"/content/event/unknown.txt", "/mst/2019_Winter_M02.txt"} {
		if si, ok := s.StandInFor(p); ok {
			t.Errorf("%s: a stand-in (%+v)", p, si)
		}
	}
	stale, problems := s.StandInIssues()
	if len(stale) != 3 || !strings.Contains(stale[0], "content/event/FT2_Merged.txt: the file served has another content") ||
		!strings.Contains(stale[1], "content/event/gone.txt: this root does not serve that path") ||
		!strings.Contains(stale[2], "content/event/real_story.txt: this root does not serve that path") {
		t.Errorf("stale: %q", stale)
	}
	if len(problems) != 5 {
		t.Errorf("problems: %q", problems)
	}
	for i, why := range []string{"the path must be", "the path must be", "sha256 must be", "kind must be", "declared twice"} {
		if i < len(problems) && !strings.Contains(problems[i], why) {
			t.Errorf("problem %d: %q, want %q", i, problems[i], why)
		}
	}

	// A file is read once: the next index takes its SHA-256 from what it kept.
	read := map[string]bool{}
	for p := range s.hashes.sums {
		read[filepath.Base(p)] = true
	}
	if len(read) != 6 || read["dungeon_battle_80041.jpg"] || !read["real_story.txt"] || !read["FT2_Merged.txt"] {
		t.Errorf("files read: %v", read)
	}
	prev := storage.Use(&countingEngine{Engine: storage.Current()})
	counting := storage.Current().(*countingEngine)
	defer storage.Use(prev)
	if st, err := s.Reindex(); err != nil || st.StandIns != 4 || len(st.Problems) != 5 {
		t.Fatalf("reindex: %+v %v", st, err)
	}
	if counting.opens != 0 {
		t.Errorf("%d file(s) read again by an index that changed nothing", counting.opens)
	}

	// The original takes the place of a stand-in: no longer one, with no declaration to edit.
	writeFile(t, first, "content/event/2019_Winter_M02.txt", "the story of the mission, at last, longer than the filler")
	writeFile(t, first, "content/dungeon/dungeon_battle_103100.jpg", "the backdrop of the dungeon")
	if st, err := s.Reindex(); err != nil || st.StandIns != 2 {
		t.Fatalf("reindex after the originals: %+v %v", st, err)
	}
	if counting.opens != 1 { // the declared file: its date changed; the other one has no filler's size
		t.Errorf("%d file(s) read after two files changed", counting.opens)
	}
	if got := paths(s.StandIns()); !slices.Equal(got, want[2:]) {
		t.Errorf("after the originals: %q", got)
	}
	if stale, _ := s.StandInIssues(); len(stale) != 4 || !strings.Contains(stale[0], "dungeon_battle_103100.jpg: the file served has another content") {
		t.Errorf("stale after the originals: %q", stale)
	}
}

// countingEngine counts the files opened.
type countingEngine struct {
	storage.Engine
	opens int
}

func (e *countingEngine) Open(name string) (storage.File, error) {
	e.opens++
	return e.Engine.Open(name)
}

// TestStandInManifestRejected: a stand-ins.json the server cannot read declares nothing, and
// says so; the fillers known by their content still count.
func TestStandInManifestRejected(t *testing.T) {
	withTestPrints(t)
	root := t.TempDir()
	writeFile(t, root, "content/event/a.txt", testEmptyScene)
	writeFile(t, root, StandInManifest, `{"files": [`)
	s, err := New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if _, problems := s.StandInIssues(); len(problems) != 1 || !strings.Contains(problems[0], StandInManifest+": not read") {
		t.Errorf("problems: %q", problems)
	}
	if got := paths(s.StandIns()); !slices.Equal(got, []string{"/content/event/a.txt empty-scene"}) {
		t.Errorf("stand-ins: %q", got)
	}
	writeFile(t, root, StandInManifest, strings.Repeat(" ", kManifestMaxBytes+1))
	if st, err := s.Reindex(); err != nil || len(st.Problems) != 1 || !strings.Contains(st.Problems[0], "not a file of at most") {
		t.Errorf("too large: %+v %v", st, err)
	}
}

// TestStandInRecord: the record keeps a path a stand-in serves among the files still wanted,
// whether a phone asked for it or not, even when it was marked found before; the day the
// original takes the place, the path is found again and the phones are told (X25).
func TestStandInRecord(t *testing.T) {
	withTestPrints(t)
	ctx := context.Background()
	d := testDB(t)
	root := t.TempDir()
	writeFile(t, root, "content/area/a.jpg", "jpg")
	// A stand-in nobody ever asked for while it was missing.
	writeFile(t, root, "content/event/Easter2018_01.txt", testEmptyScene)
	open := func() (*Store, context.CancelFunc) {
		s, err := New([]string{root}, quiet)
		if err != nil {
			t.Fatal(err)
		}
		c, cancel := context.WithCancel(ctx)
		if err := s.SetInventory(c, d); err != nil {
			t.Fatal(err)
		}
		return s, cancel
	}
	row := func(s *Store, p string) MissRecord {
		t.Helper()
		rec, _, err := s.Record(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rec {
			if r.Path == p {
				return r
			}
		}
		t.Fatalf("no row for %s in %+v", p, rec)
		return MissRecord{}
	}
	const script, image, bundle = "/content/event/2019_Winter_M02.txt", "/content/unit/img/unit_anime_810177.png", "/content/_dlcbundle/X/gacha_bg_1.png"
	s, stop := open()
	for range 2 {
		get(s, script)
	}
	get(s, image)
	get(s, bundle)
	// The mission stopped on a failed download: a script of this name is put, an empty scene;
	// two filler images too, one found by its name.
	writeFile(t, root, "content/event/2019_Winter_M02.txt", testEmptyScene)
	writeFile(t, root, "content/unit/img/unit_anime_810177.png", testFiller)
	writeFile(t, root, "content/gacha/gacha_bg_1.png", testFiller)
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now()
	res, err := s.CheckRecord(ctx, t1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Found) != 0 || len(res.Gone) != 0 || !slices.Equal(res.StandIns, []string{bundle, script, "/content/event/Easter2018_01.txt", image}) {
		t.Fatalf("check: %+v", res)
	}
	if code, body, _ := get(s, script); code != 200 || body != testEmptyScene {
		t.Fatalf("the game is not served: %d %q", code, body)
	}
	if m := s.Misses(); len(m) != 0 {
		t.Errorf("served paths still in memory: %v", m)
	}
	if r := row(s, script); r.StandIn != KindEmptyScene || r.Missing() || !r.Wanted() || r.Requests != 2 || r.Found.Unix() != t1.Unix() {
		t.Errorf("script: %+v", r)
	}
	if r := row(s, bundle); r.StandIn != KindFillerImage || !r.Wanted() {
		t.Errorf("image found by its name: %+v", r)
	}
	if r := row(s, "/content/event/Easter2018_01.txt"); r.StandIn != KindEmptyScene || r.Requests != 0 || !r.Wanted() {
		t.Errorf("never asked for: %+v", r)
	}
	// One row per stand-in: the image found by its name has the row of the path asked for.
	if rec, _, _ := s.Record(ctx); len(rec) != 4 {
		t.Errorf("%d rows: %+v", len(rec), rec)
	}
	// A second check changes nothing.
	if res, err := s.CheckRecord(ctx, t1.Add(time.Minute)); err != nil || len(res.Found)+len(res.StandIns)+len(res.Gone) != 0 {
		t.Errorf("second check: %+v %v", res, err)
	}
	if r := row(s, script); r.Found.Unix() != t1.Unix() {
		t.Errorf("date of the stand-in moved: %+v", r)
	}
	// The phones that kept the server's replacement image are told (X25), as for a file found
	// again; a script is not an image.
	due, err := s.RepairsDue(ctx, d, t1.Add(PlaceholderMaxAge*time.Second))
	if err != nil || !slices.Equal(due, []string{bundle, image}) {
		t.Fatalf("due: %v %v", due, err)
	}
	if err := s.RepairsAnnounced(ctx, d, due, 470000); err != nil {
		t.Fatal(err)
	}
	stop()

	// After a restart: the stand-ins are not missing paths of the memory, and stay wanted.
	s, stop = open()
	defer stop()
	if m := s.Misses(); len(m) != 0 {
		t.Errorf("memory after a restart: %v", m)
	}
	if res, err := s.CheckRecord(ctx, t1.Add(2*time.Minute)); err != nil || len(res.Found)+len(res.StandIns)+len(res.Gone) != 0 {
		t.Errorf("check after a restart: %+v %v", res, err)
	}

	// A record older than X42 marked the script found: a check marks it wanted again, at the
	// date it has.
	if _, err := d.Exec(ctx, "UPDATE content_misses SET stand_in = '' WHERE path = $1;", script); err != nil {
		t.Fatal(err)
	}
	if r := row(s, script); r.Wanted() {
		t.Fatalf("before the check: %+v", r)
	}
	if res, err := s.CheckRecord(ctx, t1.Add(3*time.Minute)); err != nil || !slices.Equal(res.StandIns, []string{script}) {
		t.Errorf("old record: %+v %v", res, err)
	}
	if r := row(s, script); r.StandIn != KindEmptyScene || r.Found.Unix() != t1.Unix() {
		t.Errorf("old record, after: %+v", r)
	}

	// The originals arrive: found again, at that date, and the phones that hold a stand-in are
	// told, image or script; the image nobody had asked for too, now.
	writeFile(t, root, "content/event/2019_Winter_M02.txt", "the story of the mission, at last")
	writeFile(t, root, "content/unit/img/unit_anime_810177.png", "the real sprite sheet")
	writeFile(t, root, "content/gacha/gacha_bg_1.png", "the real backdrop")
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(time.Hour)
	res, err = s.CheckRecord(ctx, t2)
	if err != nil || !slices.Equal(res.Found, []string{bundle, script, image}) || len(res.StandIns)+len(res.Gone) != 0 {
		t.Fatalf("originals: %+v %v", res, err)
	}
	if r := row(s, script); r.StandIn != "" || r.Replaced != KindEmptyScene || r.Wanted() || r.Found.Unix() != t2.Unix() {
		t.Errorf("script found: %+v", r)
	}
	if r := row(s, image); r.Wanted() || r.Replaced != KindFillerImage || r.Announced != 0 {
		t.Errorf("image found: %+v", r)
	}
	if due, _ := s.RepairsDue(ctx, d, t2.Add(PlaceholderMaxAge*time.Second-time.Second)); len(due) != 0 {
		t.Errorf("due before the delay: %v", due)
	}
	due, err = s.RepairsDue(ctx, d, t2.Add(PlaceholderMaxAge*time.Second))
	if err != nil || !slices.Equal(due, []string{bundle, script, image}) {
		t.Fatalf("due after the originals: %v %v", due, err)
	}
	if err := s.RepairsAnnounced(ctx, d, due, 470001); err != nil {
		t.Fatal(err)
	}
	if r := row(s, script); r.Announced != 470001 || r.Replaced != KindEmptyScene {
		t.Errorf("script announced: %+v", r)
	}
	// Later checks leave the rows found again alone.
	if res, err := s.CheckRecord(ctx, t2.Add(10*time.Second)); err != nil || len(res.Found)+len(res.StandIns)+len(res.Gone) != 0 {
		t.Errorf("check after the originals: %+v %v", res, err)
	}
	const other = "/content/event/Easter2018_01.txt"
	if r := row(s, other); !r.Wanted() || r.Replaced != "" {
		t.Errorf("the other stand-in left the list: %+v", r)
	}

	// Another stand-in takes the place of the empty scene nobody had asked for, a scene made
	// of two others: still wanted, since that day, and the phones that hold the empty scene
	// are told, though no phone met the path missing.
	const assembled = "*,type=TALK,id=1,#\r\n*,type=TALK,id=2,#\r\n"
	declare := func(kind string) {
		writeFile(t, root, StandInManifest, `{"files": [{"path": "content/event/Easter2018_01.txt", "sha256": "`+
			sumOf(assembled)+`", "kind": "`+kind+`"}]}`)
		if _, err := s.Reindex(); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, root, "content/event/Easter2018_01.txt", assembled)
	declare(KindAssembled)
	t3 := t2.Add(30 * time.Second)
	if res, err := s.CheckRecord(ctx, t3); err != nil || !slices.Equal(res.StandIns, []string{other}) || len(res.Found)+len(res.Gone) != 0 {
		t.Fatalf("another stand-in: %+v %v", res, err)
	}
	if r := row(s, other); r.StandIn != KindAssembled || r.Replaced != KindEmptyScene || !r.Wanted() || r.Found.Unix() != t3.Unix() || r.Requests != 0 {
		t.Errorf("another stand-in, row: %+v", r)
	}
	if due, _ := s.RepairsDue(ctx, d, t3.Add(PlaceholderMaxAge*time.Second)); !slices.Equal(due, []string{other}) {
		t.Errorf("due after another stand-in: %v", due)
	}
	if err := s.RepairsAnnounced(ctx, d, []string{other}, 470002); err != nil {
		t.Fatal(err)
	}
	// Its declaration is corrected, the file is the same: nothing more to tell the phones.
	declare(KindCopy)
	if res, err := s.CheckRecord(ctx, t3.Add(time.Second)); err != nil || len(res.Found)+len(res.StandIns)+len(res.Gone) != 0 {
		t.Errorf("declaration corrected: %+v %v", res, err)
	}
	if r := row(s, other); r.StandIn != KindCopy || r.Replaced != KindEmptyScene || r.Announced != 470002 || r.Found.Unix() != t3.Unix() {
		t.Errorf("declaration corrected, row: %+v", r)
	}

	// A stand-in is deleted and nothing takes its place: missing again, in the record and in
	// the memory.
	if err := os.Remove(filepath.Join(root, "content", "event", "Easter2018_01.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	if res, err := s.CheckRecord(ctx, t2.Add(time.Minute)); err != nil || !slices.Equal(res.Gone, []string{"/content/event/Easter2018_01.txt"}) {
		t.Errorf("gone: %+v %v", res, err)
	}
	if r := row(s, "/content/event/Easter2018_01.txt"); !r.Missing() || r.StandIn != "" || r.Replaced != "" || r.Announced != 0 {
		t.Errorf("gone, after: %+v", r)
	}
	// The row remembers the stand-in that left: a phone may hold it.
	kept := func(p string) string {
		t.Helper()
		q, err := d.Exec(ctx, "SELECT stand_in_sum, replaced_stand_in FROM content_misses WHERE path = $1 AND found_at = 0;", p)
		if err != nil || q.Len() != 1 || q.Front().String("stand_in_sum") != "" {
			t.Fatalf("missing row of %s: %v", p, err)
		}
		return q.Front().String("replaced_stand_in")
	}
	if k := kept("/content/event/Easter2018_01.txt"); k != KindCopy {
		t.Errorf("gone: the row remembers %q", k)
	}
	if _, ok := s.Misses()["/content/event/Easter2018_01.txt"]; !ok {
		t.Error("gone: not back in memory")
	}

	// Deleted and asked for before any check: the request alone makes the row missing again.
	writeFile(t, root, "content/event/Easter2018_02.txt", testEmptyScene)
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckRecord(ctx, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if r := row(s, "/content/event/Easter2018_02.txt"); r.StandIn != KindEmptyScene {
		t.Fatalf("new stand-in: %+v", r)
	}
	if err := os.Remove(filepath.Join(root, "content", "event", "Easter2018_02.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	get(s, "/content/event/Easter2018_02.txt")
	if r := row(s, "/content/event/Easter2018_02.txt"); !r.Missing() || r.StandIn != "" || r.Requests != 1 {
		t.Errorf("asked for after the stand-in left: %+v", r)
	}
	if k := kept("/content/event/Easter2018_02.txt"); k != KindEmptyScene {
		t.Errorf("asked for after the stand-in left: the row remembers %q", k)
	}

	// The originals arrive after the paths were missing for a while: the phones that hold the
	// stand-ins that left are told, though these are scripts.
	writeFile(t, root, "content/event/Easter2018_01.txt", "the first story, at last")
	writeFile(t, root, "content/event/Easter2018_02.txt", "the second story, at last")
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	t4 := time.Now().Add(-time.Second) // before the request that follows
	if res, err := s.CheckRecord(ctx, t4); err != nil || !slices.Equal(res.Found, []string{"/content/event/Easter2018_01.txt", "/content/event/Easter2018_02.txt"}) {
		t.Fatalf("originals after a gap: %+v %v", res, err)
	}
	if r := row(s, "/content/event/Easter2018_02.txt"); r.Wanted() || r.Replaced != KindEmptyScene {
		t.Errorf("original after a gap: %+v", r)
	}
	due, err = s.RepairsDue(ctx, d, t4.Add(PlaceholderMaxAge*time.Second))
	if err != nil || !slices.Equal(due, []string{"/content/event/Easter2018_01.txt", "/content/event/Easter2018_02.txt"}) {
		t.Fatalf("due after a gap: %v %v", due, err)
	}
	// Told, then missing and found once more: the phones hold the original, nothing to tell.
	if err := s.RepairsAnnounced(ctx, d, due, 470003); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "content", "event", "Easter2018_02.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	get(s, "/content/event/Easter2018_02.txt")
	if err := s.FlushMisses(ctx); err != nil {
		t.Fatal(err)
	}
	if k := kept("/content/event/Easter2018_02.txt"); k != "" {
		t.Errorf("an original that left: the row remembers %q", k)
	}
	writeFile(t, root, "content/event/Easter2018_02.txt", "the second story, at last")
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	t5 := time.Now()
	if res, err := s.CheckRecord(ctx, t5); err != nil || !slices.Equal(res.Found, []string{"/content/event/Easter2018_02.txt"}) {
		t.Fatalf("original back: %+v %v", res, err)
	}
	if due, _ := s.RepairsDue(ctx, d, t5.Add(PlaceholderMaxAge*time.Second)); len(due) != 0 {
		t.Errorf("due for an original the phones hold: %v", due)
	}

	// Without a database: the stand-ins come from the index alone, the memory forgets the path.
	plain, err := New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	get(plain, "/content/event/GuiltyGear17_01.txt")
	writeFile(t, root, "content/event/GuiltyGear17_01.txt", testEmptyScene)
	if _, err := plain.Reindex(); err != nil {
		t.Fatal(err)
	}
	if res, err := plain.CheckRecord(ctx, time.Now()); err != nil || !slices.Equal(res.StandIns, []string{"/content/event/GuiltyGear17_01.txt"}) || len(plain.Misses()) != 0 {
		t.Errorf("without a database: %+v %v %v", res, err, plain.Misses())
	}
}

// TestStandInRealFiles checks the known fillers on real files: BF_STANDIN_DATA names a folder
// of files fetched from such a file server (out of git).
// Says how many files of each kind it holds; fails when it holds none.
func TestStandInRealFiles(t *testing.T) {
	dir := os.Getenv("BF_STANDIN_DATA")
	if dir == "" {
		t.Skip("BF_STANDIN_DATA is not set")
	}
	kinds := map[string]int{}
	var cache hashCache
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		for _, fp := range standInPrints {
			if fp.size != info.Size() {
				continue
			}
			sum, err := cache.sum(p, info)
			if err != nil {
				return err
			}
			if sum == fp.sum {
				kinds[fp.kind]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %v", dir, kinds)
	if len(kinds) == 0 {
		t.Errorf("no known filler under %s", dir)
	}
}

// TestStandInsFromS3: in a bucket, the sizes come from the listing. Telling the stand-ins reads
// the declaration file and the files that have the size of a filler or are declared, each once:
// a reload that changes nothing reads at most the declaration file (the engine keeps a small
// file it read), and no other object ever.
func TestStandInsFromS3(t *testing.T) {
	withTestPrints(t)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	fake := storagetest.NewFakeS3(t, "bf-game")
	for i := range 300 {
		fake.Put(fmt.Sprintf("game_content/content/unit/img/unit_%03d.png", i), []byte(strings.Repeat("u", 200+i)))
	}
	fake.Put("game_content/content/event/2019_Winter_M02.txt", []byte(testEmptyScene))
	fake.Put("game_content/content/event/same_size.txt", []byte(strings.Repeat("s", len(testEmptyScene))))
	fake.Put("game_content/content/event/FR7_2_1c.txt", []byte("the scene of FR7_2_1a"))
	fake.Put("game_content/"+StandInManifest, []byte(`{"files": [{"path": "content/event/FR7_2_1c.txt", "sha256": "`+
		sumOf("the scene of FR7_2_1a")+`", "kind": "copy"}]}`))
	mount := filepath.Join(t.TempDir(), "data")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-game",
		Mount: mount, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	gets := fake.Count("GET")
	s, err := New([]string{filepath.Join(mount, "game_content")}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/content/event/2019_Winter_M02.txt empty-scene", "/content/event/FR7_2_1c.txt copy"}
	if got := paths(s.StandIns()); !slices.Equal(got, want) {
		t.Fatalf("stand-ins: %v", got)
	}
	// The declaration file, the empty scene, the file of the same size and the declared copy.
	if n := fake.Count("GET") - gets; n != 4 {
		t.Errorf("%d objects read at startup, want 4", n)
	}
	// A reload that changes nothing: the bucket listed again, no game file read.
	gets = fake.Count("GET")
	if _, _, err := storage.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st, err := s.Reindex(); err != nil || st.StandIns != 2 {
		t.Fatalf("reindex: %+v %v", st, err)
	}
	if n := fake.Count("GET") - gets; n > 1 {
		t.Errorf("%d objects read by a reload that changes nothing, want the declaration file at most", n)
	}
	// The original takes the place of the empty scene: one object read again, and it leaves.
	fake.Put("game_content/content/event/2019_Winter_M02.txt", []byte(strings.Repeat("o", len(testEmptyScene))))
	gets = fake.Count("GET")
	if _, _, err := storage.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reindex(); err != nil {
		t.Fatal(err)
	}
	if got := paths(s.StandIns()); !slices.Equal(got, want[1:]) {
		t.Errorf("stand-ins after the original: %v", got)
	}
	if n := fake.Count("GET") - gets; n < 1 || n > 2 {
		t.Errorf("%d objects read after one file changed, want the file, and the declaration file at most", n)
	}
}
