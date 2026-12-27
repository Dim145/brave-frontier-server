package themes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/forge"
)

// startWith starts the service of f with the repair source src (nil: none).
func (f *fixture) startWith(src RepairSource) *Service {
	f.t.Helper()
	svc, err := New(ctx, Config{DB: f.db, BalanceRoot: f.balance, AssetRoots: []string{f.assets}, MstRoot: f.mst, Find: f.find,
		Log: quiet, Now: func() time.Time { return f.now }, Location: time.UTC, Repairs: src})
	if err != nil {
		f.t.Fatal(err)
	}
	Use(svc)
	f.t.Cleanup(func() { Use(nil) })
	f.svc = svc
	return svc
}

// publishedRows returns the rows of the published table (id -> names), and its version.
func publishedRows(t *testing.T) (map[string]string, int64, []byte) {
	t.Helper()
	info, ok := ReloadTable()
	if !ok {
		t.Fatal("no table published")
	}
	part, ok := ReloadPart("Ver" + itoa(int64(info.Version)) + "_kpN3M6tK.dat")
	if !ok {
		t.Fatal("published part not found")
	}
	rows, err := forge.DecodeClientPart(part, reloadAESKey)
	if err != nil || int32(len(rows)) != info.RecordNum {
		t.Fatalf("part: %d rows for %d announced, %v", len(rows), info.RecordNum, err)
	}
	out := map[string]string{}
	for _, r := range rows {
		var m map[string]string
		_ = json.Unmarshal(r, &m)
		out[m[reloadColID]] = m[reloadColFiles]
	}
	return out, int64(info.Version), part
}

func writeAsset(t *testing.T, f *fixture, rel string) {
	t.Helper()
	p := filepath.Join(f.assets, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, pngOf(t, 4, 4, 7), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRepairRows (extension X25): replacement images served for missing files, then found
// again, get a repair row of F_RELOAD_FILE_MST once their cache lifetime is over. The table is
// published without a switch; switches and repairs share one growing sequence; a restart
// publishes the same table; without a source nothing new is announced.
func TestRepairRows(t *testing.T) {
	f := newFixture(t)
	cs, err := content.New([]string{f.assets}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := cs.SetInventory(c, f.db); err != nil {
		t.Fatal(err)
	}
	get := func(p string) int {
		rec := httptest.NewRecorder()
		cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec.Code
	}
	// A phone gets the replacement image of two missing images, and a 404 for a script.
	for _, p := range []string{"/content/unit/unit_ills_full_1.png", "/content/unit/unit_ills_full_1.png",
		"/content/unit/thum/unit_ills_thum_1.png", "/content/script/x.txt"} {
		get(p)
	}
	if err := cs.FlushMisses(ctx); err != nil {
		t.Fatal(err)
	}
	svc := f.startWith(cs)
	if _, ok := ReloadTable(); ok {
		t.Fatal("table published while the files are still missing")
	}

	// The files arrive: found at the next reload of the game files.
	writeAsset(t, f, "content/unit/unit_ills_full_1.png")
	writeAsset(t, f, "content/unit/thum/unit_ills_thum_1.png")
	writeAsset(t, f, "content/script/x.txt")
	if _, err := cs.Reindex(); err != nil {
		t.Fatal(err)
	}
	if found, err := cs.CheckFound(ctx, f.now); err != nil || len(found) != 3 {
		t.Fatalf("found: %v %v", found, err)
	}
	// Not before the replacement image's cache lifetime is over.
	f.now = f.now.Add(content.PlaceholderMaxAge*time.Second - time.Second)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Fatal("repair row before the end of the cache lifetime")
	}
	f.now = f.now.Add(time.Second)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	rows, repair, _ := publishedRows(t)
	if len(rows) != 3 || rows["3133"] != "a.png" || rows[itoa(repair)] != "unit_ills_full_1.png,unit_ills_thum_1.png" || repair < reloadMinID {
		t.Fatalf("table after the repair (version %d): %v", repair, rows)
	}
	if file, nc := ContentOverride("/content/common/base.jpg"); file != "" || nc {
		t.Errorf("a repair serves a theme slot: %q %v", file, nc)
	}
	st, err := svc.State(ctx)
	if err != nil || st.Served != nil || st.Repairs.Rows != 1 || st.Repairs.Names != 2 || st.Repairs.LastID != repair || !st.TableServed {
		t.Fatalf("state: %+v %v", st, err)
	}
	rec, _, err := cs.Record(ctx)
	if err != nil || len(rec) != 3 {
		t.Fatalf("record: %+v %v", rec, err)
	}
	for _, r := range rec {
		if want := repair; r.Path == "/content/script/x.txt" && r.Announced != 0 || r.Path != "/content/script/x.txt" && r.Announced != want {
			t.Errorf("announced: %+v", r)
		}
	}
	if n := count(t, f.db, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'files.repair';"); n != 1 {
		t.Errorf("audit entries: %d", n)
	}
	// Once only.
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, v, _ := publishedRows(t); v != repair {
		t.Errorf("second re-examination: version %d", v)
	}

	// A switch in the same minute: the next id; the table keeps the repair row.
	th, _, err := svc.FromPreset(ctx, admin, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: th.Name, Enabled: true, Rule: RuleManual}); err != nil {
		t.Fatal(err)
	}
	rows, sw, _ := publishedRows(t)
	if sw != repair+1 || len(rows) != 4 || rows[itoa(repair)] == "" {
		t.Fatalf("after the switch (version %d): %v", sw, rows)
	}

	// The image goes missing again, then comes back: a new row, after the switch.
	if err := os.Remove(filepath.Join(f.assets, "content", "unit", "unit_ills_full_1.png")); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Reindex(); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Minute)
	get("/content/unit/unit_ills_full_1.png")
	if err := cs.FlushMisses(ctx); err != nil {
		t.Fatal(err)
	}
	writeAsset(t, f, "content/unit/unit_ills_full_1.png")
	if found, err := cs.CheckFound(ctx, f.now); err != nil || len(found) != 1 {
		t.Fatalf("found again: %v %v", found, err)
	}
	f.now = f.now.Add(10 * time.Minute)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	rows, second, part := publishedRows(t)
	if second <= sw || len(rows) != 5 || rows[itoa(second)] != "unit_ills_full_1.png" {
		t.Fatalf("second repair (version %d): %v", second, rows)
	}

	// A restart publishes the same table; without a source, nothing new is announced.
	cs2, err := content.New([]string{f.assets}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs2.SetInventory(c, f.db); err != nil {
		t.Fatal(err)
	}
	f.startWith(nil)
	if _, v, again := publishedRows(t); v != second || !bytes.Equal(again, part) {
		t.Fatalf("after a restart: version %d (%d), same bytes %v", v, second, bytes.Equal(again, part))
	}
	rec2 := httptest.NewRecorder()
	cs2.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/content/unit/unit_ills_full_2.png", nil))
	writeAsset(t, f, "content/unit/unit_ills_full_2.png")
	if found, err := cs2.CheckFound(ctx, f.now); err != nil || len(found) != 1 {
		t.Fatalf("found without a source: %v %v", found, err)
	}
	f.now = f.now.Add(10 * time.Minute)
	if err := f.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, v, _ := publishedRows(t); v != second {
		t.Errorf("a row without a source: version %d", v)
	}
}

// TestRepairRowsStandIn: a file that takes the place of a stand-in is named by a repair row,
// though it is a script no phone ever met missing (extension X42): the phones may hold the
// stand-in.
func TestRepairRowsStandIn(t *testing.T) {
	f := newFixture(t)
	const story, standIn = "/content/event/story.txt", "a scene assembled from two others"
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(f.assets, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.Sum256([]byte(standIn))
	put("content/event/story.txt", standIn)
	put(content.StandInManifest, `{"files": [{"path": "content/event/story.txt", "sha256": "`+hex.EncodeToString(sum[:])+`", "kind": "assembled"}]}`)
	cs, err := content.New([]string{f.assets}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := cs.SetInventory(c, f.db); err != nil {
		t.Fatal(err)
	}
	if res, err := cs.CheckRecord(ctx, f.now); err != nil || len(res.StandIns) != 1 || res.StandIns[0] != story {
		t.Fatalf("stand-in: %+v %v", res, err)
	}
	svc := f.startWith(cs)
	// A stand-in that came where nothing was asked for: no phone holds anything to delete.
	f.now = f.now.Add(10 * time.Minute)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Fatal("repair row for a stand-in nobody asked for")
	}

	// The original arrives.
	put("content/event/story.txt", "the story of the mission, at last")
	if _, err := cs.Reindex(); err != nil {
		t.Fatal(err)
	}
	if res, err := cs.CheckRecord(ctx, f.now); err != nil || len(res.Found) != 1 || res.Found[0] != story {
		t.Fatalf("original: %+v %v", res, err)
	}
	f.now = f.now.Add(content.PlaceholderMaxAge*time.Second - time.Second)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Fatal("repair row before the delay")
	}
	f.now = f.now.Add(time.Second)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	rows, repair, _ := publishedRows(t)
	if len(rows) != 3 || rows[itoa(repair)] != "story.txt" || repair < reloadMinID {
		t.Fatalf("table after the repair (version %d): %v", repair, rows)
	}
	rec, _, err := cs.Record(ctx)
	if err != nil || len(rec) != 1 || rec[0].Announced != repair || rec[0].Replaced != content.KindAssembled || rec[0].Wanted() {
		t.Fatalf("record: %+v %v", rec, err)
	}
	// The audit entry does not speak of images.
	if n := count(t, f.db, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'files.repair' AND summary LIKE '%their copy of%';"); n != 1 {
		t.Errorf("audit entries that speak of files: %d", n)
	}
	// Once only.
	f.now = f.now.Add(time.Hour)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, v, _ := publishedRows(t); v != repair {
		t.Errorf("second re-examination: version %d", v)
	}
}

// TestRepairRowsSplit: more names than one row holds go to rows of consecutive ids, each path
// marked with the row naming it; a name shared by two paths is named once.
func TestRepairRowsSplit(t *testing.T) {
	f := newFixture(t)
	src := &fakeRepairs{}
	for i := range kRepairNamesPerRow + 1 {
		src.due = append(src.due, "/content/unit/u_"+strconv.Itoa(1000+i)+".png")
	}
	src.due = append(src.due, "/content/other/u_1000.png")
	f.startWith(src)
	rows, version, _ := publishedRows(t)
	first := version - 1
	if len(rows) != 4 || len(strings.Split(rows[itoa(first)], ",")) != kRepairNamesPerRow || rows[itoa(version)] != "u_1900.png" {
		t.Fatalf("rows (version %d): %d", version, len(rows))
	}
	if src.marked["/content/other/u_1000.png"] != first || src.marked["/content/unit/u_1000.png"] != first ||
		src.marked["/content/unit/u_1900.png"] != version || len(src.marked) != len(src.due) {
		t.Fatalf("marked: %d paths", len(src.marked))
	}
}

// fakeRepairs is a source whose paths are due until announced.
type fakeRepairs struct {
	due    []string
	marked map[string]int64
}

func (r *fakeRepairs) RepairsDue(context.Context, db.Database, time.Time) ([]string, error) {
	if r.marked != nil {
		return nil, nil
	}
	return r.due, nil
}

func (r *fakeRepairs) RepairsAnnounced(_ context.Context, _ db.Database, paths []string, id int64) error {
	if r.marked == nil {
		r.marked = map[string]int64{}
	}
	for _, p := range paths {
		r.marked[p] = id
	}
	return nil
}

func count(t *testing.T, d *db.DB, q string) int64 {
	t.Helper()
	res, err := d.Exec(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return res.Front().Int64("n")
}
