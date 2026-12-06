package themes

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { audit.SetLogger(quiet) }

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

func jpegOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			img.Set(x, y, color.RGBA{c, 0, 0, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{c, c, c, 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// fixture is a content root with the "game" F_RELOAD_FILE_MST table (two rows) and archived
// theme files, a balance root, an adjustable clock.
type fixture struct {
	t       *testing.T
	db      *db.DB
	assets  string
	mst     string
	balance string
	now     time.Time
	svc     *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, db: testDB(t), assets: t.TempDir(), mst: t.TempDir(), balance: t.TempDir(),
		now: time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)}
	write := func(p string, b []byte) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(f.mst, "version_info_mst.json"),
		[]byte(`{"KeC10fuL":[{"moWQ30GH":"F_RELOAD_FILE_MST","e3QNsuZ8":"RELOAD FILE","d2RFtP8T":"779","H6k1LIxC":"1","5kbnkTp0":"2"}]}`))
	rows := []json.RawMessage{json.RawMessage(`{"92VHUDEC":"3133","6qjD4Jdh":"a.png"}`), json.RawMessage(`{"92VHUDEC":"3134","6qjD4Jdh":"b.png"}`)}
	write(filepath.Join(f.assets, "mst", "Ver779_kpN3M6tK.dat"), forge.EncodeClientPart(rows, reloadAESKey))
	write(filepath.Join(f.assets, "content", "common", "base.jpg"), jpegOf(t, 640, 1136, 1))
	write(filepath.Join(f.assets, "content", "_Holiday2016", "common", "base.jpg"), jpegOf(t, 640, 1136, 200))
	write(filepath.Join(f.assets, "content", "_Holiday2016", "footer", "footer_btn.png"), pngOf(t, 512, 872, 9))
	write(filepath.Join(f.assets, "content", "wallpaper", "xmas_title_zeruiah.jpg"), jpegOf(t, 640, 1136, 50))
	return f
}

func (f *fixture) find(rel string) (string, bool) {
	p := filepath.Join(f.assets, "content", filepath.FromSlash(rel))
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		return p, true
	}
	return "", false
}

func (f *fixture) start() *Service {
	f.t.Helper()
	svc, err := New(ctx, Config{DB: f.db, BalanceRoot: f.balance, AssetRoots: []string{f.assets}, MstRoot: f.mst, Find: f.find,
		Log: quiet, Now: func() time.Time { return f.now }, Location: time.UTC})
	if err != nil {
		f.t.Fatal(err)
	}
	Use(svc)
	f.t.Cleanup(func() { Use(nil) })
	f.svc = svc
	return svc
}

var admin = Actor{ID: 1}

func TestRules(t *testing.T) {
	loc := time.UTC
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	win := &Theme{ID: 1, Enabled: true, Rule: RuleWindow, Starts: "2026-12-01 00:00", Ends: "2026-12-31 23:59", Files: map[string]File{"background": {Ref: "x"}}}
	if ok, _ := win.activeAt(at("2026-11-30 23:59"), loc); ok {
		t.Error("window active before its start")
	}
	if ok, _ := win.activeAt(at("2026-12-31 23:59"), loc); !ok {
		t.Error("the last minute of a window is included")
	}
	if ok, _ := win.activeAt(at("2027-01-01 00:00"), loc); ok {
		t.Error("window active after its end")
	}
	// Every year, straddling the new year.
	ny := &Theme{ID: 2, Enabled: true, Priority: 5, Rule: RuleYearly, Starts: "12-20 00:00", Ends: "01-05 23:59", Files: map[string]File{"background": {Ref: "y"}}}
	for _, s := range []string{"2026-12-25 10:00", "2027-01-03 10:00", "2030-12-20 00:00"} {
		if ok, _ := ny.activeAt(at(s), loc); !ok {
			t.Errorf("yearly across the new year: inactive on %s", s)
		}
	}
	if ok, _ := ny.activeAt(at("2027-01-06 00:00"), loc); ok {
		t.Error("yearly active after its end")
	}
	// Priority: the theme with priority 5 comes before the window.
	if got := choose([]*Theme{win, ny}, at("2026-12-24 12:00"), loc); got == nil || got.ID != 2 {
		t.Errorf("choice: %v, expected theme 2", got)
	}
	// At equal priority: the most recent occurrence.
	ny.Priority = 0
	if got := choose([]*Theme{win, ny}, at("2026-12-24 12:00"), loc); got == nil || got.ID != 2 {
		t.Errorf("choice at equal priority: %v, expected the theme started last (2)", got)
	}
	// A theme without a file serves nothing.
	empty := &Theme{ID: 3, Enabled: true, Priority: 99, Rule: RuleManual, Files: map[string]File{}}
	if got := choose([]*Theme{empty}, at("2026-12-24 12:00"), loc); got != nil {
		t.Error("a theme without a file is chosen")
	}
	if n := nextChange([]*Theme{win}, at("2026-11-21 12:00"), loc); !n.Equal(at("2026-12-01 00:00")) {
		t.Errorf("next switch: %v", n)
	}
	for _, c := range []struct{ rule, a, b string }{{RuleWindow, "2026-12-31 00:00", "2026-12-01 00:00"}, {RuleWindow, "1/12", "2026-12-01 00:00"},
		{RuleYearly, "13-01 00:00", "12-01 00:00"}, {"autre", "", ""}} {
		if err := ValidateRule(c.rule, c.a, c.b, Condition{}, loc); err == nil {
			t.Errorf("rule %v accepted", c)
		}
	}
}

func TestNothingWithoutSwitch(t *testing.T) {
	f := newFixture(t)
	f.start()
	if _, ok := ReloadTable(); ok {
		t.Error("table published without a switch")
	}
	if file, nc := ContentOverride("/content/common/base.jpg"); file != "" || nc {
		t.Errorf("replacement without a switch: %q %v", file, nc)
	}
	if w := TitleWallpaper(); w != "" {
		t.Errorf("title background without a switch: %q", w)
	}
	// A disabled theme changes nothing either.
	if _, _, err := f.svc.FromPreset(ctx, admin, "christmas2016"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Error("table published for a disabled theme")
	}
}

func TestSwitchAndBack(t *testing.T) {
	f := newFixture(t)
	svc := f.start()
	th, missing, err := svc.FromPreset(ctx, admin, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	// The fixture only has the background, the footer and the title background of Christmas 2016.
	if len(missing) != 3 {
		t.Errorf("missing files: %v", missing)
	}
	in := Input{Name: th.Name, Enabled: true, Rule: RuleManual}
	if th, err = svc.Update(ctx, admin, th.ID, th.Revision, in); err != nil {
		t.Fatal(err)
	}
	info, ok := ReloadTable()
	if !ok {
		t.Fatal("no table after the activation")
	}
	first := int64(info.Version)
	if first < reloadMinID || info.RecordNum != 3 || info.FileCount != 1 {
		t.Errorf("table: %+v", info)
	}
	part, ok := ReloadPart("Ver" + itoa(first) + "_kpN3M6tK.dat")
	if !ok {
		t.Fatal("published part not found")
	}
	rows, err := forge.DecodeClientPart(part, reloadAESKey)
	if err != nil || len(rows) != 3 {
		t.Fatalf("part: %d rows, %v", len(rows), err)
	}
	var last map[string]string
	_ = json.Unmarshal(rows[2], &last)
	if last[reloadColID] != itoa(first) || !strings.Contains(last[reloadColFiles], "base.jpg") || !strings.Contains(last[reloadColFiles], "footer_btn.png") {
		t.Errorf("row of the switch: %v", last)
	}
	file, nc := ContentOverride("/content/common/base.jpg")
	if !strings.HasSuffix(file, filepath.FromSlash("_Holiday2016/common/base.jpg")) || !nc {
		t.Errorf("served background: %q %v", file, nc)
	}
	if file, nc := ContentOverride("/content/home/character_frame.png"); file != "" || !nc {
		t.Errorf("slot without a file: %q %v (expected: the game's, without long cache)", file, nc)
	}
	if file, nc := ContentOverride("/content/unit/unit_1.png"); file != "" || nc {
		t.Errorf("file outside the theme: %q %v", file, nc)
	}
	if w := TitleWallpaper(); w != "/wallpaper/xmas_title_zeruiah.jpg" {
		t.Errorf("title background: %q", w)
	}
	// A re-examination without change records nothing.
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if info2, _ := ReloadTable(); int64(info2.Version) != first {
		t.Errorf("switch recorded without a change: %d then %d", first, info2.Version)
	}
	// Disabled: back to the original files through a new switch.
	in.Enabled = false
	f.now = f.now.Add(time.Minute)
	if _, err = svc.Update(ctx, admin, th.ID, th.Revision, in); err != nil {
		t.Fatal(err)
	}
	info, _ = ReloadTable()
	if int64(info.Version) <= first {
		t.Errorf("switch back: version %d, not after %d", info.Version, first)
	}
	if file, nc := ContentOverride("/content/common/base.jpg"); file != "" || !nc {
		t.Errorf("after the switch back: %q %v", file, nc)
	}
	if w := TitleWallpaper(); w != "" {
		t.Errorf("title background after the switch back: %q", w)
	}
	// Reload: one more switch, same content.
	back := int64(info.Version)
	if err := svc.Reload(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if info, _ = ReloadTable(); int64(info.Version) <= back {
		t.Errorf("reload without a new switch: %d", info.Version)
	}
	sws, err := svc.Switches(ctx, 10)
	if err != nil || len(sws) != 3 || sws[0].Reason != ReasonReload || sws[1].ThemeID != 0 || sws[2].ThemeID != th.ID {
		t.Fatalf("switches: %d, %v", len(sws), err)
	}
	// A restart resumes the last switch.
	f.start()
	if info2, ok := ReloadTable(); !ok || info2.Version != info.Version {
		t.Errorf("after restart: %+v %v", info2, ok)
	}
}

func TestForceAndCalendar(t *testing.T) {
	f := newFixture(t)
	svc := f.start()
	th, _, err := svc.FromPreset(ctx, admin, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	// Enabled, every year from December 1st to 31st: nothing on November 21.
	if th, err = svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: th.Name, Enabled: true, Rule: RuleYearly, Starts: "12-01 00:00", Ends: "12-31 23:59"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Fatal("switch before the date")
	}
	st, _ := svc.State(ctx)
	if !st.Next.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("next switch: %v", st.Next)
	}
	// Manual until November 25.
	until := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	if err := svc.SetForce(ctx, admin, ForceTheme, th.ID, until); err != nil {
		t.Fatal(err)
	}
	sw := mustServed(t, svc)
	if sw.ThemeID != th.ID || sw.Reason != ReasonManual {
		t.Errorf("manual switch: %+v", sw)
	}
	// On the 25th: the manual switch expires, the calendar resumes (nothing in November).
	f.now = until.Add(time.Second)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if sw = mustServed(t, svc); sw.ThemeID != 0 || sw.Reason != ReasonCalendar {
		t.Errorf("after expiry: %+v", sw)
	}
	// December 1st: the calendar.
	f.now = time.Date(2026, 12, 1, 0, 0, 30, 0, time.UTC)
	if err := svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if sw = mustServed(t, svc); sw.ThemeID != th.ID || sw.Reason != ReasonCalendar {
		t.Errorf("on 1 December: %+v", sw)
	}
	// No theme, manual, despite the calendar.
	if err := svc.SetForce(ctx, admin, ForceNone, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if sw = mustServed(t, svc); sw.ThemeID != 0 {
		t.Errorf("forced to none: %+v", sw)
	}
	cal, err := svc.Calendar(ctx, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(cal) != 2 {
		t.Errorf("calendar: %d occurrences, %v", len(cal), err)
	}
}

func mustServed(t *testing.T, svc *Service) *Switch {
	t.Helper()
	st, err := svc.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Served == nil {
		t.Fatal("no switch")
	}
	return st.Served
}

func TestUploadChecksAndExport(t *testing.T) {
	f := newFixture(t)
	svc := f.start()
	th, err := svc.Create(ctx, admin, Input{Name: "Snow", Rule: RuleManual})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(ctx, admin, th.ID, "background", pngOf(t, 640, 1136, 1)); err == nil {
		t.Error("a PNG accepted for a .jpg background")
	}
	if _, err := svc.Upload(ctx, admin, th.ID, "footer", pngOf(t, 500, 872, 1)); err == nil {
		t.Error("a footer sprite sheet of the wrong size accepted")
	}
	w, err := svc.Upload(ctx, admin, th.ID, "squad_frame", pngOf(t, 648, 383, 2))
	if err != nil || w.IsZero() {
		t.Errorf("frame of a nearby size: warning %q, error %v", w, err)
	}
	if _, err := svc.Upload(ctx, admin, th.ID, "background", jpegOf(t, 640, 1136, 77)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(ctx, admin, th.ID, WallpaperSlot, jpegOf(t, 640, 1136, 99)); err != nil {
		t.Fatal(err)
	}
	th, _ = svc.Get(ctx, th.ID)
	if th.Files["background"].Source != SourceUpload || !strings.HasPrefix(th.Wallpaper.WallpaperPath(), "wallpaper/theme_") {
		t.Errorf("files: %+v, title background %+v", th.Files, th.Wallpaper)
	}
	// Enabled: the uploaded title background is served under its new name.
	if _, err := svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: th.Name, Enabled: true, Rule: RuleManual}); err != nil {
		t.Fatal(err)
	}
	wp := TitleWallpaper()
	if file, nc := ContentOverride("/content" + wp); file == "" || nc {
		t.Errorf("uploaded title background %s: %q %v", wp, file, nc)
	}
	zip, name, err := svc.Export(ctx, th.ID)
	if err != nil || !strings.HasSuffix(name, ".zip") {
		t.Fatal(err)
	}
	imp, warnings, err := svc.Import(ctx, admin, zip)
	if err != nil {
		t.Fatal(err)
	}
	if imp.Enabled || len(imp.Files) != 2 || imp.Wallpaper.Empty() || imp.Files["background"].SHA != th.Files["background"].SHA || len(warnings) != 1 {
		t.Errorf("import: %+v, warnings %v", imp, warnings)
	}
	if _, _, err := svc.Import(ctx, admin, []byte("not a zip")); err == nil {
		t.Error("a file that is not a zip is imported")
	}
	// Deleting the served theme: back to the original files.
	if err := svc.Delete(ctx, admin, th.ID); err != nil {
		t.Fatal(err)
	}
	if sw := mustServed(t, svc); sw.ThemeID != 0 {
		t.Errorf("after deletion: %+v", sw)
	}
}

func TestNoGameTable(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.assets, "mst", "Ver779_kpN3M6tK.dat")); err != nil {
		t.Fatal(err)
	}
	svc := f.start()
	if svc.Problem().IsZero() {
		t.Error("no problem reported without the game table")
	}
	th, _, err := svc.FromPreset(ctx, admin, "christmas2016")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, admin, th.ID, th.Revision, Input{Name: th.Name, Enabled: true, Rule: RuleManual}); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReloadTable(); ok {
		t.Error("table published without the game table")
	}
	if file, _ := ContentOverride("/content/common/base.jpg"); file != "" {
		t.Error("file replaced without the game table: the phone would never see it")
	}
}

func TestNextReloadID(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	a := nextReloadID(0, now)
	if a < reloadMinID {
		t.Errorf("first id %d", a)
	}
	if b := nextReloadID(a, now); b != a+1 {
		t.Errorf("same minute: %d then %d", a, b)
	}
	if c := nextReloadID(a+500000, now); c != a+500001 {
		t.Errorf("after a greater id: %d", c)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
