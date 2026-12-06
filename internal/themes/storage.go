package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// Actor is the account that acts. Entry returns the audit entry in its name (for an admin
// account: overlay.Actor.AuditEntry, which this package cannot import: overlay depends on
// gme/boot, which depends on it); nil: an account with id ID.
type Actor struct {
	ID    int64
	Entry func(audit.Entry) audit.Entry
}

// AuditEntry returns e in the actor's name.
func (a Actor) AuditEntry(e audit.Entry) audit.Entry {
	if a.Entry != nil {
		return a.Entry(e)
	}
	e.ActorKind, e.ActorID = audit.ActorAdmin, strconv.FormatInt(a.ID, 10)
	return e
}

// WallpaperSlot is the slot of the title screen background in admin_theme_files.
const WallpaperSlot = "title"

// MaxFileBytes is the size of an uploaded file (gumi's backgrounds are at most 1.1 MB).
const MaxFileBytes = 4 << 20

const themeColumns = "id, name, description, enabled, priority, rule_kind, starts, ends, condition_kind, condition_ref," +
	" preset, revision, created_at, created_by, updated_at, updated_by, links"

// list returns the themes, by id, with their files.
func (s *Service) list(ctx context.Context, q db.Database) ([]*Theme, error) {
	res, err := q.Exec(ctx, "SELECT "+themeColumns+" FROM admin_themes ORDER BY id;")
	if err != nil {
		return nil, err
	}
	var out []*Theme
	byID := map[int64]*Theme{}
	for _, r := range res.Rows() {
		t := &Theme{ID: r.Int64("id"), Name: r.String("name"), Description: r.String("description"), Enabled: r.Int64("enabled") != 0,
			Priority: r.Int64("priority"), Rule: r.String("rule_kind"), Starts: r.String("starts"), Ends: r.String("ends"),
			Condition: Condition{Kind: r.String("condition_kind"), Ref: r.String("condition_ref")}, Preset: r.String("preset"),
			Revision: r.Int64("revision"), CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"),
			UpdatedAt: r.Int64("updated_at"), UpdatedBy: r.Int64("updated_by"), Files: map[string]File{}}
		if raw := r.String("links"); raw != "" {
			_ = json.Unmarshal([]byte(raw), &t.Links)
		}
		out = append(out, t)
		byID[t.ID] = t
	}
	fres, err := q.Exec(ctx, "SELECT theme_id, slot, source, ref, sha256, size, width, height FROM admin_theme_files ORDER BY theme_id, slot;")
	if err != nil {
		return nil, err
	}
	for _, r := range fres.Rows() {
		t := byID[r.Int64("theme_id")]
		if t == nil {
			continue
		}
		f := File{Source: r.String("source"), Ref: r.String("ref"), SHA: r.String("sha256"), Size: r.Int64("size"),
			W: int(r.Int64("width")), H: int(r.Int64("height"))}
		if slot := r.String("slot"); slot == WallpaperSlot {
			t.Wallpaper = f
		} else {
			t.Files[slot] = f
		}
	}
	return out, nil
}

// List returns the themes, by id.
func (s *Service) List(ctx context.Context) ([]*Theme, error) { return s.list(ctx, s.cfg.DB) }

// Get returns a theme.
func (s *Service) Get(ctx context.Context, id int64) (*Theme, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if t.ID == id {
			return t, nil
		}
	}
	return nil, ErrNotFound
}

// force returns the manual switch (ForceAuto without row).
func (s *Service) force(ctx context.Context) (Force, error) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT mode, theme_id, until_at, updated_at, updated_by FROM admin_theme_force WHERE id = 1;")
	if err != nil {
		return Force{}, err
	}
	if res.Len() == 0 {
		return Force{Mode: ForceAuto}, nil
	}
	r := res.Front()
	return Force{Mode: r.String("mode"), ThemeID: r.Int64("theme_id"), Until: r.Int64("until_at"), At: r.Int64("updated_at"),
		By: r.Int64("updated_by")}, nil
}

const switchColumns = "id, switched_at, reload_id, theme_id, theme_name, reason, files, wallpaper, actor_id"

func readSwitches(res db.Result) []*Switch {
	var out []*Switch
	for _, r := range res.Rows() {
		sw := &Switch{ID: r.Int64("id"), At: r.Int64("switched_at"), ReloadID: r.Int64("reload_id"), ThemeID: r.Int64("theme_id"),
			ThemeName: r.String("theme_name"), Reason: r.String("reason"), ActorID: r.Int64("actor_id"), Files: map[string]File{}}
		_ = json.Unmarshal([]byte(r.String("files")), &sw.Files)
		_ = json.Unmarshal([]byte(r.String("wallpaper")), &sw.Wallpaper)
		out = append(out, sw)
	}
	return out
}

// lastSwitch returns the last switch (nil: none).
func (s *Service) lastSwitch(ctx context.Context) (*Switch, error) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT "+switchColumns+" FROM admin_theme_switches ORDER BY reload_id DESC LIMIT 1;")
	if err != nil {
		return nil, err
	}
	if sws := readSwitches(res); len(sws) > 0 {
		return sws[0], nil
	}
	return nil, nil
}

// Switches returns the latest switches, from the most recent to the oldest.
func (s *Service) Switches(ctx context.Context, limit int) ([]*Switch, error) {
	if limit <= 0 {
		limit = 50
	}
	res, err := s.cfg.DB.Exec(ctx, "SELECT "+switchColumns+" FROM admin_theme_switches ORDER BY reload_id DESC LIMIT $1;", limit)
	if err != nil {
		return nil, err
	}
	return readSwitches(res), nil
}

// ---- themes ----

// Input is what a theme's form modifies.
type Input struct {
	Name        string
	Description string
	Enabled     bool
	Priority    int64
	Rule        string
	Starts      string
	Ends        string
	Condition   Condition
	// Links is what goes with the theme; Update replaces them all (nil: none).
	Links []Link
}

func (s *Service) check(in *Input) error {
	in.Rule, in.Condition.Kind = CanonRule(in.Rule), CanonCondition(in.Condition.Kind)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Starts, in.Ends = strings.TrimSpace(in.Starts), strings.TrimSpace(in.Ends)
	if in.Name == "" {
		return invalid(tr.N("Give the theme a name."))
	}
	if utf8.RuneCountInString(in.Name) > 80 {
		return invalid(tr.N("The name fits in 80 characters at most."))
	}
	if utf8.RuneCountInString(in.Description) > 1000 {
		return invalid(tr.N("The description fits in 1,000 characters at most."))
	}
	if in.Priority < -1000 || in.Priority > 1000 {
		return invalid(tr.N("The priority goes from -1000 to 1000."))
	}
	if in.Rule != RuleEvent {
		in.Condition = Condition{}
	}
	if in.Rule == RuleManual || in.Rule == RuleEvent {
		in.Starts, in.Ends = "", ""
	}
	if err := checkLinks(&in.Links); err != nil {
		return err
	}
	return ValidateRule(in.Rule, in.Starts, in.Ends, in.Condition, s.cfg.Location)
}

// checkLinks cleans the links (empty ones removed, duplicates merged) and validates them.
func checkLinks(links *[]Link) error {
	var out []Link
	seen := map[Link]bool{}
	for _, l := range *links {
		l.Kind, l.Ref = CanonCondition(strings.TrimSpace(l.Kind)), strings.TrimSpace(l.Ref)
		switch {
		case l.Kind == "" && l.Ref == "":
			continue
		case l.Kind == "":
			return invalid(tr.N("Link: choose its kind."))
		case l.Ref == "":
			return invalid(tr.N("Link: choose what it designates."))
		case utf8.RuneCountInString(l.Ref) > 80:
			return invalid(tr.N("Link: what it designates fits in 80 characters at most."))
		}
		if _, ok := conditionKind(l.Kind); !ok {
			return invalid(tr.M("Link: unknown kind (%s).", l.Kind))
		}
		if seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	if len(out) > MaxLinks {
		return invalid(tr.M("Links: %d at most.", MaxLinks))
	}
	*links = out
	return nil
}

// linksJSON returns the links as the links column keeps them ("": none).
func linksJSON(links []Link) string {
	if len(links) == 0 {
		return ""
	}
	b, _ := json.Marshal(links)
	return string(b)
}

// Create makes a new theme (without file).
func (s *Service) Create(ctx context.Context, actor Actor, in Input) (*Theme, error) {
	return s.create(ctx, actor, in, "")
}

func (s *Service) create(ctx context.Context, actor Actor, in Input, preset string) (*Theme, error) {
	if err := s.check(&in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.cfg.Now().Unix()
	var id int64
	err := db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "INSERT INTO admin_themes(name, description, enabled, priority, rule_kind, starts, ends, condition_kind,"+
			" condition_ref, preset, created_at, created_by, updated_at, updated_by, links)"+
			" VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $11, $12, $13);",
			in.Name, in.Description, boolInt(in.Enabled), in.Priority, in.Rule, in.Starts, in.Ends, in.Condition.Kind, in.Condition.Ref,
			preset, now, actor.ID, linksJSON(in.Links))
		if err != nil {
			return err
		}
		id = res.InsertID()
		_, err = audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "themes.create", TargetKind: "theme",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("Theme \"%s\" created", in.Name)), After: in}))
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.refreshLocked(ctx, "", actor.ID); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Update modifies theme id, opened at revision rev (optimistic concurrency).
func (s *Service) Update(ctx context.Context, actor Actor, id, rev int64, in Input) (*Theme, error) {
	if err := s.check(&in); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.cfg.Now().Unix()
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "UPDATE admin_themes SET name = $1, description = $2, enabled = $3, priority = $4, rule_kind = $5,"+
			" starts = $6, ends = $7, condition_kind = $8, condition_ref = $9, links = $10, revision = revision + 1, updated_at = $11,"+
			" updated_by = $12 WHERE id = $13 AND revision = $14;",
			in.Name, in.Description, boolInt(in.Enabled), in.Priority, in.Rule, in.Starts, in.Ends, in.Condition.Kind, in.Condition.Ref,
			linksJSON(in.Links), now, actor.ID, id, rev)
		if err != nil {
			return err
		}
		if res.AffectedRows() == 0 {
			return ErrConflict
		}
		_, err = audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "themes.update", TargetKind: "theme",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("Theme \"%s\" edited", in.Name)), Before: before, After: in}))
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.refreshLocked(ctx, "", actor.ID); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete deletes theme id and its files (the upload store keeps the bytes: a past switch
// still names them). If it was served, the re-examination switches at once.
func (s *Service) Delete(ctx context.Context, actor Actor, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM admin_theme_files WHERE theme_id = $1;", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM admin_themes WHERE id = $1;", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_theme_force SET mode = $1, theme_id = 0 WHERE id = 1 AND mode = $2 AND theme_id = $3;",
			ForceAuto, ForceTheme, id); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "themes.delete", TargetKind: "theme",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("Theme \"%s\" deleted", before.Name)), Before: before}))
		return err
	})
	if err != nil {
		return err
	}
	return s.refreshLocked(ctx, "", actor.ID)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// ---- files ----

// CheckImage reports whether the file suits slot slot (WallpaperSlot: title background).
// It returns its dimensions and a possible warning (dimensions different from the game's
// for a slot that tolerates them).
func CheckImage(slot string, data []byte) (w, h int, warning i18n.Msg, err error) {
	slot = CanonSlot(slot)
	if len(data) == 0 {
		return 0, 0, warning, invalid(tr.N("The file is empty."))
	}
	if len(data) > MaxFileBytes {
		return 0, 0, warning, invalid(tr.N("The file exceeds 4 MiB."))
	}
	kind, ew, eh, exact := "jpg", WallpaperW, WallpaperH, true
	if slot != WallpaperSlot {
		sl, ok := SlotByID(slot)
		if !ok {
			return 0, 0, warning, invalid(tr.M("Unknown slot: %s.", slot))
		}
		kind, ew, eh, exact = sl.Kind, sl.W, sl.H, sl.Exact
	}
	// The header alone gives the dimensions: they are checked before the full decode,
	// which would otherwise allocate whatever size a forged header announces.
	var (
		cfg    image.Config
		decode func(io.Reader) (image.Image, error)
		bad    i18n.Msg
	)
	switch kind {
	case "jpg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
		decode, bad = jpeg.Decode, tr.N("This slot expects a JPEG image (the game loads it under a .jpg name).")
	default:
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
		decode, bad = png.Decode, tr.N("This slot expects a PNG image (the game loads it under a .png name).")
	}
	if err != nil {
		return 0, 0, warning, invalid(bad)
	}
	w, h = cfg.Width, cfg.Height
	if exact && (w != ew || h != eh) {
		return 0, 0, warning, invalid(tr.M("The image is %d × %d; this slot requires %d × %d.", w, h, ew, eh))
	}
	if w > 2048 || h > 2048 {
		return 0, 0, warning, invalid(tr.M("The image is %d × %d: 2048 pixels per side at most.", w, h))
	}
	if _, err = decode(bytes.NewReader(data)); err != nil {
		return 0, 0, warning, invalid(bad)
	}
	if !exact && (w != ew || h != eh) {
		warning = tr.M("The image is %d × %d, the game's %d × %d: check its place on the emulator.", w, h, ew, eh)
	}
	return w, h, warning, nil
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Upload uploads data for slot slot of theme id (WallpaperSlot: title background).
func (s *Service) Upload(ctx context.Context, actor Actor, id int64, slot string, data []byte) (warning i18n.Msg, err error) {
	slot = CanonSlot(slot)
	if s.cfg.BalanceRoot == "" {
		return warning, invalid(tr.N("No balance root (BF_BALANCE_ROOT): the upload is impossible."))
	}
	w, h, warning, err := CheckImage(slot, data)
	if err != nil {
		return i18n.Msg{}, err
	}
	sha := digest(data)
	p := s.uploadPath(sha)
	if _, err := storage.Stat(s.storedUpload(sha)); err != nil { // not yet uploaded, in either directory
		if err := storage.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return i18n.Msg{}, err
		}
		if err := storage.WriteFileAtomic(p, data, 0o644); err != nil {
			return i18n.Msg{}, err
		}
	}
	f := File{Source: SourceUpload, Ref: sha, SHA: sha, Size: int64(len(data)), W: w, H: h}
	return warning, s.setFile(ctx, actor, id, slot, f, tr.N("file uploaded"))
}

// UseGameFile sets, for slot slot of theme id, a game file (path under content/).
func (s *Service) UseGameFile(ctx context.Context, actor Actor, id int64, slot, rel string) (warning i18n.Msg, err error) {
	slot = CanonSlot(slot)
	rel = strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(rel)), "/")
	rel = strings.TrimPrefix(rel, "content/")
	if rel == "" || rel == "." || strings.Contains(rel, "..") {
		return warning, invalid(tr.N("Invalid file path."))
	}
	if s.cfg.Find == nil {
		return warning, invalid(tr.N("The game files are not readable here."))
	}
	p, ok := s.cfg.Find(rel)
	if !ok {
		return warning, invalid(tr.M("Game file not found: content/%s.", rel))
	}
	data, err := storage.ReadFile(p)
	if err != nil {
		return i18n.Msg{}, err
	}
	var w, h int
	if slot == WallpaperSlot {
		// A game title background is served as is, under its name (only one is 640 × 960, in
		// PNG or JPEG depending on the background): only its readability matters.
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return warning, invalid(tr.N("This file is not a readable image."))
		}
		w, h = cfg.Width, cfg.Height
	} else if w, h, warning, err = CheckImage(slot, data); err != nil {
		return i18n.Msg{}, err
	}
	f := File{Source: SourceGame, Ref: rel, SHA: digest(data), Size: int64(len(data)), W: w, H: h}
	return warning, s.setFile(ctx, actor, id, slot, f, tr.M("file from the game (content/%s)", rel))
}

// ClearFile removes the file of slot slot of theme id (the game's one will be served).
func (s *Service) ClearFile(ctx context.Context, actor Actor, id int64, slot string) error {
	return s.setFile(ctx, actor, id, CanonSlot(slot), File{}, i18n.Msg{})
}

func (s *Service) setFile(ctx context.Context, actor Actor, id int64, slot string, f File, how i18n.Msg) error {
	if _, ok := SlotByID(slot); !ok && slot != WallpaperSlot {
		return invalid(tr.M("Unknown slot: %s.", slot))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	now := s.cfg.Now().Unix()
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM admin_theme_files WHERE theme_id = $1 AND slot = $2;", id, slot); err != nil {
			return err
		}
		summary := tr.N("file removed")
		if !f.Empty() {
			if _, err := tx.Exec(ctx, "INSERT INTO admin_theme_files(theme_id, slot, source, ref, sha256, size, width, height, created_at, created_by)"+
				" VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);", id, slot, f.Source, f.Ref, f.SHA, f.Size, f.W, f.H, now, actor.ID); err != nil {
				return err
			}
			summary = how
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_themes SET revision = revision + 1, updated_at = $1, updated_by = $2 WHERE id = $3;",
			now, actor.ID, id); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "themes.file.update", TargetKind: "theme",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.M("Theme \"%s\", %s: %s", t.Name, SlotLabel(slot), summary)), After: f}))
		return err
	})
	if err != nil {
		return err
	}
	return s.refreshLocked(ctx, "", actor.ID)
}

// ReadFile returns the bytes of a theme file (admin previews).
func (s *Service) ReadFile(f File) ([]byte, error) {
	p, ok := s.path(f)
	if !ok {
		return nil, ErrNotFound
	}
	return storage.ReadFile(p)
}

// ReadGameFile returns the bytes of a game file under content/ (the original file of a
// slot, for the preview).
func (s *Service) ReadGameFile(rel string) ([]byte, error) {
	if s.cfg.Find == nil {
		return nil, ErrNotFound
	}
	p, ok := s.cfg.Find(rel)
	if !ok {
		return nil, ErrNotFound
	}
	return storage.ReadFile(p)
}

// ---- manual switch, reload ----

// SetForce sets the manual switch: ForceAuto (the calendar), ForceTheme (theme themeID),
// ForceNone (no theme), until until (zero: until further notice).
func (s *Service) SetForce(ctx context.Context, actor Actor, mode string, themeID int64, until time.Time) error {
	mode = CanonForce(mode)
	if mode != ForceAuto && mode != ForceTheme && mode != ForceNone {
		return invalid(tr.M("Unknown mode: %s.", mode))
	}
	var u int64
	if !until.IsZero() {
		if !until.After(s.cfg.Now()) {
			return invalid(tr.N("The end of the manual switch must come after now."))
		}
		u = until.Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	summary := tr.N("Manual switch lifted: the calendar decides")
	var untilText i18n.DateTime // in the time zone of the rules
	if u != 0 {
		untilText = i18n.DateTime(time.Unix(u, 0).In(s.cfg.Location))
	}
	switch mode {
	case ForceTheme:
		t, err := s.Get(ctx, themeID)
		if err != nil {
			return err
		}
		if !t.serves() {
			return invalid(tr.N("This theme has no file yet."))
		}
		summary = tr.M("Theme \"%s\" served by hand", t.Name)
		if u != 0 {
			summary = tr.M("Theme \"%s\" served by hand until %s", t.Name, untilText)
		}
	case ForceNone:
		themeID, summary = 0, tr.N("No theme, by hand")
		if u != 0 {
			summary = tr.M("No theme, by hand until %s", untilText)
		}
	default:
		themeID, u = 0, 0
	}
	now := s.cfg.Now().Unix()
	err := db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM admin_theme_force WHERE id = 1;"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO admin_theme_force(id, mode, theme_id, until_at, updated_at, updated_by) VALUES(1, $1, $2, $3, $4, $5);",
			mode, themeID, u, now, actor.ID); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "themes.force", TargetKind: "theme",
			TargetID: strconv.FormatInt(themeID, 10), Summary: i18n.Encode(summary)}))
		return err
	})
	if err != nil {
		return err
	}
	return s.refreshLocked(ctx, "", actor.ID)
}

// Reload makes a new switch without changing theme: each phone downloads the slot files
// again at its next login (remedy for a file wrongly kept).
func (s *Service) Reload(ctx context.Context, actor Actor) error {
	if s.dump == nil {
		return ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	last, err := s.lastSwitch(ctx)
	if err != nil {
		return err
	}
	if last == nil {
		return invalid(tr.N("No switch has taken place yet: the phones have the original files."))
	}
	return s.refreshLocked(ctx, ReasonReload, actor.ID)
}

// ---- presets ----

// FromPreset makes a new, disabled theme from the files of an archived game theme.
func (s *Service) FromPreset(ctx context.Context, actor Actor, key string) (*Theme, []i18n.Msg, error) {
	p, ok := PresetByKey(key)
	if !ok {
		return nil, nil, ErrNotFound
	}
	t, err := s.create(ctx, actor, Input{Name: p.Name, Description: p.Description, Rule: RuleYearly, Starts: p.Starts, Ends: p.Ends}, p.Key)
	if err != nil {
		return nil, nil, err
	}
	var missing []i18n.Msg
	for _, sl := range Slots {
		rel, ok := p.Files[sl.ID]
		if !ok {
			continue
		}
		if _, err := s.UseGameFile(ctx, actor, t.ID, sl.ID, rel); err != nil {
			missing = append(missing, tr.M("content/%s (%s)", rel, err))
		}
	}
	if p.Wallpaper != "" {
		if _, err := s.UseGameFile(ctx, actor, t.ID, WallpaperSlot, p.Wallpaper); err != nil {
			missing = append(missing, tr.M("content/%s (%s)", p.Wallpaper, err))
		}
	}
	t, err = s.Get(ctx, t.ID)
	return t, missing, err
}

// ---- export and import ----

// exportDoc is the theme.json of an export.
type exportDoc struct {
	Format      int               `json:"format"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Priority    int64             `json:"priority"`
	Rule        string            `json:"rule"`
	Starts      string            `json:"starts"`
	Ends        string            `json:"ends"`
	Condition   Condition         `json:"condition"`
	Links       []Link            `json:"links,omitempty"`
	Files       map[string]string `json:"files"` // slot -> name in the zip
}

// Export returns theme id as a zip (theme.json and its files), and a file name.
func (s *Service) Export(ctx context.Context, id int64) ([]byte, string, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, "", err
	}
	doc := exportDoc{Format: 1, Name: t.Name, Description: t.Description, Priority: t.Priority, Rule: t.Rule, Starts: t.Starts,
		Ends: t.Ends, Condition: t.Condition, Links: t.Links, Files: map[string]string{}}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(slot string, f File, ext string) error {
		data, err := s.ReadFile(f)
		if err != nil {
			return fmt.Errorf("%s: %w", SlotLabel(slot), err)
		}
		name := "files/" + slot + ext
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		doc.Files[slot] = name
		return nil
	}
	for _, sl := range Slots {
		if f, ok := t.Files[sl.ID]; ok && !f.Empty() {
			if err := add(sl.ID, f, "."+sl.Kind); err != nil {
				return nil, "", err
			}
		}
	}
	if !t.Wallpaper.Empty() {
		if err := add(WallpaperSlot, t.Wallpaper, path.Ext(t.Wallpaper.WallpaperPath())); err != nil {
			return nil, "", err
		}
	}
	jb, _ := json.MarshalIndent(doc, "", "  ")
	w, err := zw.Create("theme.json")
	if err != nil {
		return nil, "", err
	}
	if _, err := w.Write(jb); err != nil {
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "theme-" + strconv.FormatInt(id, 10) + ".zip", nil
}

// Import makes a new, disabled theme from an export; its files go to the upload store.
func (s *Service) Import(ctx context.Context, actor Actor, data []byte) (*Theme, []i18n.Msg, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, invalid(tr.N("This is not a theme export zip."))
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, invalid(tr.M("File missing from the zip: %s.", name))
		}
		if f.UncompressedSize64 > MaxFileBytes {
			return nil, invalid(tr.M("File too big in the zip: %s.", name))
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, MaxFileBytes+1))
	}
	jb, err := read("theme.json")
	if err != nil {
		return nil, nil, err
	}
	var doc exportDoc
	if err := json.Unmarshal(jb, &doc); err != nil || doc.Format != 1 {
		return nil, nil, invalid(tr.N("theme.json unreadable (format 1 expected)."))
	}
	in := Input{Name: doc.Name, Description: doc.Description, Priority: doc.Priority, Rule: doc.Rule, Starts: doc.Starts, Ends: doc.Ends,
		Condition: doc.Condition}
	// A link of a kind this server does not have is left, and reported.
	var warnings []i18n.Msg
	for _, l := range doc.Links {
		if _, ok := conditionKind(CanonCondition(strings.TrimSpace(l.Kind))); !ok {
			warnings = append(warnings, tr.M("Link left out: unknown kind (%s).", l.Kind))
			continue
		}
		in.Links = append(in.Links, l)
	}
	if err := s.check(&in); err != nil {
		return nil, nil, err
	}
	// The files are validated before creation: a rejected zip leaves nothing.
	type up struct {
		slot string
		data []byte
	}
	var ups []up
	for slot, name := range doc.Files {
		slot = CanonSlot(slot) // an export written before 2026-12-06 ("background", "title"…)
		b, err := read(name)
		if err != nil {
			return nil, nil, err
		}
		if _, _, _, err := CheckImage(slot, b); err != nil {
			return nil, nil, invalid(tr.M("%s: %s", SlotLabel(slot), err))
		}
		ups = append(ups, up{slot, b})
	}
	t, err := s.create(ctx, actor, in, "")
	if err != nil {
		return nil, nil, err
	}
	for _, u := range ups {
		w, err := s.Upload(ctx, actor, t.ID, u.slot, u.data)
		if err != nil {
			return nil, nil, err
		}
		if !w.IsZero() {
			warnings = append(warnings, tr.M("%s: %s", SlotLabel(u.slot), w))
		}
	}
	t, err = s.Get(ctx, t.ID)
	return t, warnings, err
}
