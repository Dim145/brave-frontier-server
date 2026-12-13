package themes

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// Config is what the service reads and writes.
type Config struct {
	DB db.Database
	// BalanceRoot is the balance root; uploaded files go to
	// <BalanceRoot>/themes/uploads/<sha256> ("": upload rejected). Those uploaded before
	// 2026-12-06 stay in <BalanceRoot>/themes/depot/, read for good (nothing is moved).
	BalanceRoot string
	// AssetRoots are the content roots (layers, dump), for the game table (mst/).
	AssetRoots []string
	// MstRoot holds the server tables, including version_info_mst.json.
	MstRoot string
	// TableKey is the AES key of F_RELOAD_FILE_MST ("": that of the 2.19.6.0 client).
	TableKey string
	// Find maps a game file under content/ (relative path) -> its real path
	// (content.Store.Find).
	Find func(rel string) (string, bool)
	Log  *slog.Logger
	// Now, Location: the clock and time zone of the rules (time.Now, time.Local by default).
	Now      func() time.Time
	Location *time.Location
	// Period is the re-examination interval (30 s by default).
	Period time.Duration
	// Repairs gives the replacement images to announce in repair rows (extension X25); nil:
	// no new row (those already written stay published).
	Repairs RepairSource
}

// Service handles the seasonal themes.
type Service struct {
	cfg     Config
	dump    *dumpTable
	dumpErr error
	mu      sync.Mutex // re-examination and writes
	snap    atomic.Pointer[snapshot]
}

// snapshot is what is served, taken from the last switch. Read without lock by requests.
type snapshot struct {
	sw        *Switch
	files     map[string]string // "/content/<path>" -> file served instead
	canon     map[string]bool   // slot paths: never in long cache after a switch
	extra     map[string]string // uploaded title backgrounds: "/content/wallpaper/theme_….jpg" -> file
	table     *publishedTable
	repairs   Repairs
	wallpaper string // bgimage of /dls ("/wallpaper/…"); "": the server's one
	desired   int64  // theme the last re-examination wanted (0: none)
	reason    string
	next      time.Time
	checked   time.Time
}

var current atomic.Pointer[Service]

// Use sets the service read by the server hooks (content, /dls, MST tables) and the admin;
// nil disables everything (C++ server responses).
func Use(s *Service) { current.Store(s) }

// Current returns the service in place (nil: none).
func Current() *Service { return current.Load() }

// New returns the service, with its game table read and its state resumed from the last
// recorded switch. Without the game's F_RELOAD_FILE_MST table, it stays disabled (Problem
// says so): no theme could reach the phones.
func New(ctx context.Context, cfg Config) (*Service, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Period <= 0 {
		cfg.Period = 30 * time.Second
	}
	s := &Service{cfg: cfg}
	s.dump, s.dumpErr = loadDumpTable(cfg.MstRoot, cfg.AssetRoots, cfg.TableKey)
	if s.dumpErr != nil {
		cfg.Log.Warn("themes: disabled, game table not found", "table", ReloadTableID, "reason", s.dumpErr)
	}
	s.snap.Store(&snapshot{})
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Problem says why the service is disabled (zero: it works).
func (s *Service) Problem() i18n.Msg {
	if s.dumpErr != nil {
		return tr.M("The game table %s is not found (%s): no theme can reach the phones.", ReloadTableID, s.dumpErr)
	}
	return i18n.Msg{}
}

// Start re-examines the rules every Period until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(s.cfg.Period)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
					s.cfg.Log.Warn("themes: re-examination", "error", err)
				}
			}
		}
	}()
}

// ---- server hooks (read-only, without lock) ----

// ReloadTable returns the F_RELOAD_FILE_MST published by the last switch and the repair rows;
// false without either.
func ReloadTable() (TableInfo, bool) {
	s := Current()
	if s == nil {
		return TableInfo{}, false
	}
	if p := s.snap.Load(); p.table != nil {
		return p.table.info, true
	}
	return TableInfo{}, false
}

// ReloadPart returns the published part named name (Ver<N>_kpN3M6tK.dat); false otherwise.
func ReloadPart(name string) ([]byte, bool) {
	s := Current()
	if s == nil {
		return nil, false
	}
	if p := s.snap.Load(); p.table != nil && p.table.name == name {
		return p.table.data, true
	}
	return nil, false
}

// ContentOverride returns, for the requested path ("/content/…", cleaned), the theme file to
// serve instead (file), and whether long caching must be forbidden (noCache): a slot changes
// content under the same name from the first switch on.
func ContentOverride(rel string) (file string, noCache bool) {
	s := Current()
	if s == nil {
		return "", false
	}
	p := s.snap.Load()
	if f, ok := p.files[rel]; ok {
		return f, true
	}
	if f, ok := p.extra[rel]; ok {
		return f, false
	}
	return "", p.canon[rel]
}

// TitleWallpaper returns the bgimage of /dls for the served theme ("": the server's one).
func TitleWallpaper() string {
	s := Current()
	if s == nil {
		return ""
	}
	return s.snap.Load().wallpaper
}

// ---- re-examination ----

// Refresh looks at the theme the rules want now; if it differs from what the last switch
// serves, it records a switch; it writes the repair rows due (X25); then it updates what is
// served.
func (s *Service) Refresh(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLocked(ctx, "", 0)
}

// refreshLocked is Refresh; force "": according to the rules, ReasonReload: new switch even
// without change.
func (s *Service) refreshLocked(ctx context.Context, force string, actor int64) error {
	now := s.cfg.Now()
	themes, err := s.list(ctx, s.cfg.DB)
	if err != nil {
		return err
	}
	fo, err := s.force(ctx)
	if err != nil {
		return err
	}
	last, err := s.lastSwitch(ctx)
	if err != nil {
		return err
	}
	want, reason := s.desired(themes, fo, now)
	var wantID int64
	if want != nil {
		wantID = want.ID
	}
	next := nextChange(themes, now, s.cfg.Location)
	if fo.Mode != ForceAuto && fo.Until > now.Unix() && (next.IsZero() || time.Unix(fo.Until, 0).Before(next)) {
		next = time.Unix(fo.Until, 0)
	}

	sw := last
	if s.dump == nil {
		// Without a game table, no theme would serve: nothing is served (C++ server responses).
		sw = nil
	} else {
		files, wallpaper := servedBy(want)
		changed := last == nil && want != nil ||
			last != nil && (last.ThemeID != wantID || signature(last.Files, last.Wallpaper) != signature(files, wallpaper))
		if force == ReasonReload && last != nil {
			changed, reason = true, ReasonReload
		}
		if changed {
			if last != nil && last.ThemeID == wantID && force != ReasonReload {
				reason = ReasonEdit
			}
			name := ""
			if want != nil {
				name = want.Name
			}
			if sw, err = s.addSwitch(ctx, now, last, wantID, name, reason, files, wallpaper, actor); err != nil {
				return err
			}
		}
	}
	var repairs []reloadRow
	if s.dump != nil {
		if _, err := s.announceRepairs(ctx, now); err != nil {
			// The switch is served all the same; the repair waits for the next re-examination.
			s.cfg.Log.Warn("themes: repair rows", "error", err)
		}
		if repairs, err = s.loadRepairs(ctx); err != nil {
			return err
		}
	}
	s.snap.Store(s.build(sw, repairs, themes, wantID, reason, next, now))
	return nil
}

// desired returns the theme the manual switch or the calendar wants at now.
func (s *Service) desired(themes []*Theme, fo Force, now time.Time) (*Theme, string) {
	if fo.Mode != ForceAuto && (fo.Until == 0 || now.Unix() < fo.Until) {
		if fo.Mode == ForceTheme {
			for _, t := range themes {
				if t.ID == fo.ThemeID && t.serves() {
					return t, ReasonManual
				}
			}
		}
		return nil, ReasonManual
	}
	return choose(themes, now, s.cfg.Location), ReasonCalendar
}

// servedBy returns the files and the title background that theme t serves (nil: none).
func servedBy(t *Theme) (map[string]File, File) {
	files := map[string]File{}
	if t == nil {
		return files, File{}
	}
	for _, sl := range Slots {
		if f, ok := t.Files[sl.ID]; ok && !f.Empty() {
			files[sl.ID] = f
		}
	}
	return files, t.Wallpaper
}

// signature returns what to compare two served states with (digests only).
func signature(files map[string]File, wallpaper File) string {
	m := map[string]string{WallpaperSlot: wallpaper.Source + ":" + wallpaper.SHA}
	for k, f := range files {
		m[k] = f.Source + ":" + f.SHA
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// epochIDs is the origin of switch ids, in minutes (January 1st, 2026, UTC).
var epochIDs = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()

// nextReloadID returns an id larger than all those already served. Taken from the time (in
// minutes), it keeps growing even on a fresh database (relocated server): a phone forever
// ignores an id it has already seen.
func nextReloadID(max int64, now time.Time) int64 {
	id := (now.Unix() - epochIDs) / 60
	if id <= max {
		id = max + 1
	}
	if id < reloadMinID {
		id = reloadMinID
	}
	return id
}

// addSwitch records a switch (and the audit) in a transaction.
func (s *Service) addSwitch(ctx context.Context, now time.Time, last *Switch, themeID int64, name, reason string,
	files map[string]File, wallpaper File, actor int64) (*Switch, error) {
	fb, _ := json.Marshal(files)
	wb, _ := json.Marshal(wallpaper)
	sw := &Switch{At: now.Unix(), ThemeID: themeID, ThemeName: name, Reason: reason, Files: files, Wallpaper: wallpaper, ActorID: actor}
	err := db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		// One sequence with the repair rows (X25).
		top, err := maxReloadID(ctx, tx)
		if err != nil {
			return err
		}
		sw.ReloadID = nextReloadID(top, now)
		ins, err := tx.Exec(ctx, "INSERT INTO admin_theme_switches(switched_at, reload_id, theme_id, theme_name, reason, files, wallpaper, actor_id)"+
			" VALUES($1, $2, $3, $4, $5, $6, $7, $8);", sw.At, sw.ReloadID, themeID, name, reason, string(fb), string(wb), actor)
		if err != nil {
			return err
		}
		sw.ID = ins.InsertID()
		summary := tr.M("Switch %d (%s): no theme: original files", sw.ReloadID, reason)
		if themeID != 0 {
			summary = tr.M("Switch %d (%s): theme \"%s\"", sw.ReloadID, reason, name)
		}
		e := audit.Entry{ActorKind: audit.ActorSystem, ActorName: "themes", Action: "themes.switch", TargetKind: "theme",
			TargetID: strconv.FormatInt(themeID, 10),
			Summary:  i18n.Encode(summary), After: sw}
		if actor != 0 {
			e.ActorKind, e.ActorID, e.ActorName = audit.ActorAdmin, strconv.FormatInt(actor, 10), ""
		}
		_, err = audit.Write(ctx, tx, e)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.cfg.Log.Info("themes: switch", "reload_id", sw.ReloadID, "reason", reason, "theme", themeID, "name", name)
	return sw, nil
}

// build returns what is served according to switch sw and the repair rows (neither: nothing,
// C++ server responses).
func (s *Service) build(sw *Switch, repairs []reloadRow, themes []*Theme, desired int64, reason string, next, now time.Time) *snapshot {
	p := &snapshot{sw: sw, files: map[string]string{}, canon: map[string]bool{}, extra: map[string]string{},
		desired: desired, reason: reason, next: next, checked: now, repairs: summarize(repairs)}
	p.table = s.table(sw, repairs)
	// The uploaded title backgrounds of all themes: their name only serves them, and a
	// phone may still request them after a theme ends.
	for _, t := range themes {
		if t.Wallpaper.Source == SourceUpload && !t.Wallpaper.Empty() {
			p.extra["/content/"+t.Wallpaper.WallpaperPath()] = s.storedUpload(t.Wallpaper.Ref)
		}
	}
	if sw == nil {
		return p
	}
	for _, sl := range Slots {
		rel := "/content/" + sl.Path
		p.canon[rel] = true
		if f, ok := sw.Files[sl.ID]; ok && !f.Empty() {
			if path, ok := s.path(f); ok {
				p.files[rel] = path
			} else {
				s.cfg.Log.Warn("themes: theme file not found, the game's one is served", "slot", sl.ID, "ref", f.Ref)
			}
		}
	}
	if !sw.Wallpaper.Empty() {
		wp := sw.Wallpaper.WallpaperPath()
		p.wallpaper = "/" + wp
		if sw.Wallpaper.Source == SourceUpload {
			p.extra["/content/"+wp] = s.storedUpload(sw.Wallpaper.Ref)
		}
	}
	return p
}

// table returns the F_RELOAD_FILE_MST to publish: the dump rows, the row of switch sw, the repair
// rows (nil: none of them, the game's table is served).
func (s *Service) table(sw *Switch, repairs []reloadRow) *publishedTable {
	if s.dump == nil {
		return nil
	}
	rows := append([]reloadRow(nil), repairs...)
	if sw != nil {
		rows = append(rows, reloadRow{id: sw.ReloadID, names: reloadNames()})
	}
	if len(rows) == 0 {
		return nil
	}
	var version int64
	for _, r := range rows {
		version = max(version, r.id)
	}
	if prev := s.snap.Load(); prev != nil && prev.table != nil && int64(prev.table.info.Version) == version {
		// A version always names the same rows: the previous table is served again.
		return prev.table
	}
	t, err := s.dump.build(rows)
	if err != nil {
		s.cfg.Log.Error("themes: table F_RELOAD_FILE_MST", "error", err)
		return nil
	}
	return t
}

// path returns the real file of a theme file.
func (s *Service) path(f File) (string, bool) {
	switch f.Source {
	case SourceUpload:
		if s.cfg.BalanceRoot == "" {
			return "", false
		}
		return s.storedUpload(f.Ref), true
	case SourceGame:
		if s.cfg.Find == nil {
			return "", false
		}
		return s.cfg.Find(f.Ref)
	}
	return "", false
}

// Theme upload directories under the balance root: the one written, and the one of the code
// before 2026-12-06 (read for good, never written, never moved).
const (
	UploadDir       = "themes/uploads"
	UploadDirLegacy = "themes/depot"
)

// uploadPath returns where the uploaded file with digest sha is written.
func (s *Service) uploadPath(sha string) string {
	return filepath.Join(s.cfg.BalanceRoot, filepath.FromSlash(UploadDir), sha)
}

// storedUpload returns the uploaded file with digest sha: where it is written if it is there,
// otherwise in the directory of the code before 2026-12-06 if it is there, otherwise where it
// is written.
func (s *Service) storedUpload(sha string) string {
	p := s.uploadPath(sha)
	if _, err := storage.Stat(p); err == nil {
		return p
	}
	old := filepath.Join(s.cfg.BalanceRoot, filepath.FromSlash(UploadDirLegacy), sha)
	if _, err := storage.Stat(old); err == nil {
		return old
	}
	return p
}

// ---- state, for the admin ----

// State is what the server serves and why.
type State struct {
	Problem     i18n.Msg
	Served      *Switch // last switch (nil: never, C++ server responses)
	Desired     int64   // theme wanted at the last re-examination (0: none)
	Reason      string
	Force       Force
	Next        time.Time // next start or end, dated or predicted (zero: none within the year)
	Checked     time.Time
	Table       TableInfo
	TableServed bool
	// Repairs: the repair rows published (extension X25).
	Repairs Repairs
}

// State returns the state served at the last re-examination, and the current manual switch.
func (s *Service) State(ctx context.Context) (State, error) {
	p := s.snap.Load()
	st := State{Problem: s.Problem(), Served: p.sw, Desired: p.desired, Reason: p.reason, Next: p.next, Checked: p.checked,
		Repairs: p.repairs}
	if p.table != nil {
		st.Table, st.TableServed = p.table.info, true
	}
	fo, err := s.force(ctx)
	if err != nil {
		return st, err
	}
	st.Force = fo
	return st, nil
}

// CalendarEntry is an occurrence of a theme, dated by its rule, or predicted (Predicted) by
// the game clocks for an event condition.
type CalendarEntry struct {
	Theme     *Theme
	Interval  Interval
	Predicted bool
}

// Calendar returns the theme occurrences between from and to, dated or predicted, by start.
func (s *Service) Calendar(ctx context.Context, from, to time.Time) ([]CalendarEntry, error) {
	themes, err := s.list(ctx, s.cfg.DB)
	if err != nil {
		return nil, err
	}
	var out []CalendarEntry
	for _, t := range themes {
		for _, iv := range t.occurrences(from, to, s.cfg.Location) {
			out = append(out, CalendarEntry{Theme: t, Interval: iv, Predicted: t.Rule == RuleEvent})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Interval.Start.Before(out[j].Interval.Start) })
	return out, nil
}

// Location returns the time zone of the rules.
func (s *Service) Location() *time.Location { return s.cfg.Location }

// Now returns the service time.
func (s *Service) Now() time.Time { return s.cfg.Now() }

// SetServedForTest sets, for the tests of other packages (gme/boot, server), a service without
// database that serves the table info (its part part), the files files ("/content/…" -> file)
// and the title background wallpaper. It returns what restores the previous service.
func SetServedForTest(info TableInfo, part []byte, files map[string]string, wallpaper string) (restore func()) {
	prev := Current()
	s := &Service{}
	p := &snapshot{sw: &Switch{ReloadID: int64(info.Version)}, files: files, canon: map[string]bool{}, extra: map[string]string{},
		wallpaper: wallpaper}
	if p.files == nil {
		p.files = map[string]string{}
	}
	for _, sl := range Slots {
		p.canon["/content/"+sl.Path] = true
	}
	if info.ID != "" {
		p.table = &publishedTable{info: info, name: "Ver" + strconv.FormatInt(int64(info.Version), 10) + "_" + info.FileKey + ".dat", data: part}
	}
	s.snap.Store(p)
	Use(s)
	return func() { Use(prev) }
}
