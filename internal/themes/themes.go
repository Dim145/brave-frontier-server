// Package themes handles the seasonal themes (Go extension X19, docs/web/themes.md; study
// a private study).
//
// The 2.19.6.0 client draws the background of all menus, the footer and the home frame
// with fixed-name files (common/base.jpg, footer/footer_btn.png…), which it keeps forever
// once downloaded. gumi changed these files on its CDN, then published a new row of the
// client table F_RELOAD_FILE_MST: at the next login, the client deletes its copy of the
// files the row names and downloads them again. The title screen background, for its
// part, is named by /dls (bgimage).
//
// This package does the same, driven by the admin:
//   - a theme: files per slot (game files, or uploaded to the upload store
//     <BF_BALANCE_ROOT>/themes/uploads/<sha256>, or themes/depot/ before 2026-12-06), a title screen background, activation
//     rules (date window, every year, manual, during an event);
//   - a switch: the served theme changes (calendar, manual switch, edit). It is recorded
//     in admin_theme_switches with an increasing id, which serves both as the row id of
//     F_RELOAD_FILE_MST and as the table version;
//   - what is served comes from the last switch only: the files at the canonical paths
//     of /content (internal/content), the F_RELOAD_FILE_MST table (the dump plus the
//     switch row, gme/boot.MstVersions and /mst/), and bgimage of /dls.
//
// Without any recorded switch, nothing changes: C++ server responses (faithful port).
//
// Known limit (seen on the emulator, a private study § 7): a
// non-rebuilt client deletes the files at login but only downloads them again at the next
// startup of the app; the rebuilt client (module reload.c) downloads them again
// right away.
package themes

import (
	"strings"
	"time"

	"bfserver/internal/i18n"
)

// Slot is a themable slot, a fixed-name file of the client.
type Slot struct {
	ID    string   // stable id (forms, database)
	Label i18n.Msg // admin label
	Path  string   // path under content/ (the client requests it as /content/<Path>)
	Name  string   // file name: what the F_RELOAD_FILE_MST row names
	Kind  string   // "jpg" or "png"
	W, H  int      // dimensions of the game file
	Exact bool     // dimensions required (cut sprite sheet, full-screen background)
	Help  i18n.Msg // what to know to draw it
	lower i18n.Msg // Label inside a sentence (lowercase initial)
}

// Slots are the slots, in admin order. The client loads them all through
// CommonUtils::getTextureForResource (a private study § 2.2).
var Slots = []Slot{
	{ID: "background", Label: tr.N("Menu background"), lower: tr.N("menu background"), Path: "common/base.jpg", Name: "base.jpg", Kind: "jpg", W: 640, H: 1136, Exact: true,
		Help: tr.N("Background of all the menus (GameScene::setBaseLayer), JPEG of 640 × 1136.")},
	{ID: "summoner_background", Label: tr.N("Background of the Summoner home"), lower: tr.N("background of the Summoner home"), Path: "common/base2.jpg", Name: "base2.jpg", Kind: "jpg", W: 640, H: 1136, Exact: true,
		Help: tr.N("Background of the home screen when the player has set it to the Summoner, JPEG of 640 × 1136.")},
	{ID: "footer", Label: tr.N("Footer"), lower: tr.N("footer"), Path: "footer/footer_btn.png", Name: "footer_btn.png", Kind: "png", W: 512, H: 872, Exact: true,
		Help: tr.N("Sprite sheet of the footer buttons, cut by footer/footer_btn.plist: keep the same layout, PNG of 512 × 872.")},
	{ID: "squad_frame", Label: tr.N("Squad frame (home)"), lower: tr.N("squad frame (home)"), Path: "home/character_frame.png", Name: "character_frame.png", Kind: "png", W: 644, H: 354,
		Help: tr.N("Frame laid over the five units of the home screen, PNG of about 644 × 354 (gumi's themes go up to 648 × 383).")},
	{ID: "new_button1", Label: tr.N("Home \"New\" button"), lower: tr.N("home \"New\" button"), Path: "home/home_new_btn_box1.png", Name: "home_new_btn_box1.png", Kind: "png", W: 100, H: 80, Exact: true,
		Help: tr.N("Box of the home \"New\" button, PNG of 100 × 80.")},
	{ID: "new_button2", Label: tr.N("\"New\" button pressed"), lower: tr.N("\"New\" button pressed##lower"), Path: "home/home_new_btn_box2.png", Name: "home_new_btn_box2.png", Kind: "png", W: 100, H: 80, Exact: true,
		Help: tr.N("The same box, pressed, PNG of 100 × 80.")},
}

// SlotByID returns the slot with id id.
func SlotByID(id string) (Slot, bool) {
	id = CanonSlot(id)
	for _, s := range Slots {
		if s.ID == id {
			return s, true
		}
	}
	return Slot{}, false
}

// Wallpaper is the title screen background, 640 × 1136 (only one game background is 640 × 960).
const (
	WallpaperW = 640
	WallpaperH = 1136
)

// Activation rules of a theme.
const (
	RuleManual = "manual" // active as long as it is enabled
	RuleWindow = "window" // from Starts to Ends ("2026-12-01 00:00")
	RuleYearly = "yearly" // every year, from Starts to Ends ("12-01 00:00"), straddling the new year possible
	RuleEvent  = "event"  // during a game event (Condition), see RegisterCondition
)

// Sources of a theme file.
const (
	SourceUpload = "upload" // uploaded: <BF_BALANCE_ROOT>/themes/uploads/<sha256> ("depot" before 06122026_StoredValuesEnglish)
	SourceGame   = "game"   // a game file (dump, layers): its path under content/
)

// Theme is a theme of the admin.
type Theme struct {
	ID          int64
	Name        string
	Description string
	Enabled     bool
	Priority    int64
	Rule        string
	Starts      string
	Ends        string
	Condition   Condition
	Wallpaper   File // title screen background (empty Ref: the server's one, BF_WALLPAPER)
	Preset      string
	Revision    int64
	CreatedAt   int64
	CreatedBy   int64
	UpdatedAt   int64
	UpdatedBy   int64
	Files       map[string]File // slot -> file
	Links       []Link          // what goes with the theme, in admin order
}

// Condition is the condition of a theme with rule RuleEvent.
type Condition struct {
	Kind string `json:"kind"` // name registered by RegisterCondition
	Ref  string `json:"ref"`  // what it designates (an event, a window, a gate, an announcement)
}

// Link is what goes with a theme (batch T4): an event, a rules.json window, a gate, an
// announcement. Kind is a registered condition kind (RegisterCondition). A link only points:
// the admin shows it with the theme and in the calendars; activating what it designates
// remains the business of its module.
type Link struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// MaxLinks is the maximum number of links of a theme.
const MaxLinks = 8

// LinkInfo is a link as the admin shows it.
type LinkInfo struct {
	Link
	KindLabel i18n.Msg // "Event of the week", …
	Name      string   // what Ref designates (Ref as is without a known name)
	Href      string   // its page in the admin ("": none)
	Known     bool     // the kind is registered
}

// DescribeLink returns link l, with its page.
func DescribeLink(l Link) LinkInfo {
	info := LinkInfo{Link: l, Name: l.Ref}
	k, ok := conditionKind(l.Kind)
	if !ok {
		info.KindLabel = tr.M("unknown kind (%s)", l.Kind)
		return info
	}
	info.Known, info.KindLabel, info.Name = true, k.Label, refName(k, l.Ref)
	if k.Href != nil {
		info.Href = k.Href(l.Ref)
	}
	return info
}

// LinkOccurrences returns the predicted occurrences of what l designates between from and to.
func LinkOccurrences(l Link, from, to time.Time) []Interval {
	return ConditionOccurrences(Condition(l), from, to)
}

// File is a theme file.
type File struct {
	Source string `json:"source"`         // SourceUpload ou SourceGame
	Ref    string `json:"ref"`            // digest (upload store) or path under content/ (game)
	SHA    string `json:"sha256"`         // content digest
	Size   int64  `json:"size,omitempty"` // bytes
	W      int    `json:"w,omitempty"`
	H      int    `json:"h,omitempty"`
}

// Empty reports no file.
func (f File) Empty() bool { return f.Ref == "" }

// WallpaperPath returns the path of the title screen background under content/ (without a
// leading "/"), as /dls names it ("": none). An uploaded background takes a new name derived
// from its digest: the client keeps a file forever under its name.
func (f File) WallpaperPath() string {
	switch {
	case f.Ref == "":
		return ""
	case f.Source == SourceGame:
		return strings.TrimPrefix(f.Ref, "/")
	default:
		return "wallpaper/theme_" + shortSHA(f.SHA) + ".jpg"
	}
}

func shortSHA(sha string) string {
	if len(sha) > 16 {
		return sha[:16]
	}
	return sha
}

// Switch is a recorded switch. What is served comes from the last one.
type Switch struct {
	ID        int64
	At        int64
	ReloadID  int64 // id of the F_RELOAD_FILE_MST row and table version
	ThemeID   int64 // 0: no theme (original files)
	ThemeName string
	Reason    string // ReasonCalendar, ReasonManual, ReasonEdit, ReasonReload
	Files     map[string]File
	Wallpaper File
	ActorID   int64
}

// Reasons for a switch.
const (
	ReasonCalendar = "calendar"
	ReasonManual   = "manual"
	ReasonEdit     = "edit"
	ReasonReload   = "reload"
)

// Force is the manual switch of the admin, which takes precedence over the calendar.
type Force struct {
	Mode    string // ForceAuto, ForceTheme, ForceNone
	ThemeID int64
	Until   int64 // 0: until further notice
	At      int64
	By      int64
}

// Modes of the manual switch.
const (
	ForceAuto  = "auto"
	ForceTheme = "theme"
	ForceNone  = "none"
)

// Errors.
var (
	ErrNotFound = tr.Errorf("themes: not found")
	ErrConflict = tr.Errorf("themes: the theme has changed since the form was opened")
	ErrDisabled = tr.Errorf("themes: service disabled (game table F_RELOAD_FILE_MST not found)")
)

// InvalidError is a rejected input, stated for the admin. Error is the English text;
// i18n.Localize (Ctx.Localize) gives it in the reader's language.
type InvalidError struct{ Msg i18n.Msg }

func (e *InvalidError) Error() string { return e.Msg.String() }

// Unwrap returns the message as an *i18n.Error, for i18n.Localize.
func (e *InvalidError) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

func invalid(msg i18n.Msg) error { return &InvalidError{Msg: msg} }

// SlotLabel returns the label of a slot (or of the title screen background) inside a
// sentence, with a lowercase initial; an unknown slot: its id.
func SlotLabel(slot string) i18n.Msg {
	if slot == WallpaperSlot {
		return tr.N("title screen background")
	}
	if sl, ok := SlotByID(slot); ok {
		return sl.lower
	}
	return i18n.Msg{Domain: tr, ID: slot} // not a msgid: shown as it is
}

// Preset is an archived theme, made of game files (underscore directories of the dump:
// archive copies by BluuArc, a private study).
type Preset struct {
	Key         string
	Name        string
	Description string
	Files       map[string]string // slot -> path under content/
	Wallpaper   string            // path under content/
	Starts      string            // yearly rule
	Ends        string
}

// Presets are the four archived themes of the game.
var Presets = []Preset{
	{Key: "christmas2016", Name: "Christmas 2016", Description: "Snowy background, holly and bells on the frame, Christmas footer (gumi, December 2016).",
		Files: map[string]string{"background": "_Holiday2016/common/base.jpg", "footer": "_Holiday2016/footer/footer_btn.png",
			"squad_frame": "_Holiday2016/home/character_frame.png", "new_button1": "_Holiday2016/home/home_new_btn_box1.png",
			"new_button2": "_Holiday2016/home/home_new_btn_box2.png"},
		Wallpaper: "wallpaper/xmas_title_zeruiah.jpg", Starts: "12-01 00:00", Ends: "12-31 23:59"},
	{Key: "christmas2015", Name: "Christmas 2015", Description: "The Christmas 2015 theme (same background and footer as in 2016).",
		Files: map[string]string{"background": "_Holiday2015/common/base.jpg", "footer": "_Holiday2015/footer/footer_btn.png",
			"squad_frame": "_Holiday2015/home/character_frame.png"},
		Wallpaper: "wallpaper/title_logo20151201.jpg", Starts: "12-01 00:00", Ends: "12-31 23:59"},
	{Key: "halloween2015", Name: "Halloween 2015", Description: "The Halloween 2015 theme.",
		Files: map[string]string{"background": "_Halloween2015/common/base.jpg", "footer": "_Halloween2015/footer/footer_btn.png",
			"squad_frame": "_Halloween2015/home/character_frame.png"},
		Wallpaper: "wallpaper/title_logo20151028.jpg", Starts: "10-24 00:00", Ends: "11-01 23:59"},
	{Key: "anniversary2015", Name: "2nd anniversary (2015)", Description: "The second anniversary theme (November 2015).",
		Files: map[string]string{"background": "_SecondAnniversary2015/common/base.jpg", "footer": "_SecondAnniversary2015/footer/footer_btn.png",
			"squad_frame": "_SecondAnniversary2015/home/character_frame.png"},
		Wallpaper: "wallpaper/title_logo20151105.jpg", Starts: "11-05 00:00", Ends: "11-29 23:59"},
}

// PresetByKey returns the preset with key key.
func PresetByKey(key string) (Preset, bool) {
	key = CanonPreset(key)
	for _, p := range Presets {
		if p.Key == key {
			return p, true
		}
	}
	return Preset{}, false
}
