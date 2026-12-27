package workshop

// The workshop's content kinds. A kind is a small interface (Kind): its fields (form), the form
// of a new content derived from a template, its checks, the files a content requests (Slot), and
// what it adds to the overlay (Build). The workshop does the rest: drafts, revisions, uploads,
// dry-run validation, publication. How to add a new kind: docs/web/workshop.md § "Adding a kind".

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg" // image.DecodeConfig of the battle backgrounds (batch AT7b)
	"image/png"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/storage"
)

// Form holds the values of a form, by field name. The "id" field is the content id (in the range
// of its kind).
type Form map[string]string

// Get returns the value of field name ("": absent).
func (f Form) Get(name string) string { return f[name] }

// Clone returns a copy.
func (f Form) Clone() Form { return maps.Clone(f) }

// Equal reports the same values, an absent field equalling an empty field (a field added to a
// kind, which the next save sets empty, does not make a content published earlier look modified).
func (f Form) Equal(g Form) bool {
	for k, v := range f {
		if g[k] != v {
			return false
		}
	}
	for k, v := range g {
		if f[k] != v {
			return false
		}
	}
	return true
}

func (f Form) encode() string {
	b, _ := json.Marshal(f) // sorted keys: a stable text
	return string(b)
}

func decodeForm(text string) Form {
	if text == "" {
		return nil
	}
	f := Form{}
	if json.Unmarshal([]byte(text), &f) != nil {
		return Form{}
	}
	return f
}

// Field types.
const (
	FieldID     = "id"     // the content id: a number in the range, frozen after publication
	FieldText   = "text"   // a one-line text
	FieldLong   = "long"   // a long text, without line breaks (text area)
	FieldPick   = "pick"   // an id chosen by the picker data-pick="<Pick>"
	FieldInt    = "int"    // an integer
	FieldChoice = "choice" // a value among Options (list)
)

// Option is a choice of a FieldChoice field: its value, and its label shown in the admin.
type Option struct {
	Value string
	Label i18n.Msg
}

// Field is a field of a kind's form. Label and Hint are shown in the admin.
type Field struct {
	Name        string
	Label, Hint i18n.Msg
	Type        string
	// Pick: the kind of the id picker (docs/web/catalog.md, batch 133); PickBy: the field
	// whose value restricts the picker (data-pick="<Pick>:<valeur>", the item type for
	// example).
	Pick, PickBy string
	// Max: maximum length in characters (0: 64).
	Max      int
	Required bool
	// Options: the choices of a FieldChoice field. Empty: what the empty value of an optional one
	// means (zero: a dash). Groups: by value, the title under which a long list shows the choice,
	// next to the others of the same title.
	Options []Option
	Empty   i18n.Msg
	Groups  map[string]i18n.Msg
	// ReadOnly: shown, not entered (a value taken from the template); the kind checks it.
	ReadOnly bool
	// Images: the content/ directory of which the field names a file (image picker,
	// data-pick="images:<Images>", batch 135). Upload: the name prefix of a PNG uploaded with
	// the form (file field <Name>_file): <Upload><id>_<first 8 characters of its
	// SHA-256>.png; "": no upload.
	Images, Upload string
	// Section: the ID of a section of KindInfo.Sections (a part of the form, the recipe of an
	// item, batch AT4b); "": the main form.
	Section string
	// FileType: the type of the file the field names and the upload accepts (SlotPNG by
	// default; SlotJPG for the battle background of a dungeon, batch AT7b).
	FileType string
	// Hidden: a field the page does not show (the battle of a mission, in JSON, which the wave
	// editor writes, batch AT7b); the kind keeps it from one save to the next (FormPreparer)
	// when the submitted form does not carry it.
	Hidden bool
	// Fold: the title of a collapsed group of its section, where the page puts it (batch UN1:
	// the texts and numbers of a copied skill); FoldOpen ("field=value"): the group opens
	// when that field has that value (the "copy" mode).
	Fold     i18n.Msg
	FoldOpen string
}

// FileExt returns the extension of the file the field names (".png", ".jpg").
func (f Field) FileExt() string {
	if f.FileType == SlotJPG {
		return ".jpg"
	}
	return ".png"
}

// Section is a part of a kind's form, rendered separately (a group of fields with its title and
// its help). Collapsed (batch UN1): collapsed while its fields are empty and without errors (the
// optional evolutions of a unit).
type Section struct {
	ID          string
	Title, Hint i18n.Msg
	Collapsed   bool
	// OpenWhen: "field=value" that opens a collapsed section at render time (lot AA4).
	OpenWhen string
}

// MaxLen returns the maximum length of the field.
func (f Field) MaxLen() int {
	if f.Max > 0 {
		return f.Max
	}
	return 64
}

// File types of a slot.
const (
	SlotPNG = "png" // decoded PNG image
	SlotCGG = "cgg" // CGG animation (internal/unitanim)
	SlotCGS = "cgs" // CGS sequence (internal/unitanim)
	SlotJPG = "jpg" // decoded JPEG image (battle background of a dungeon, batch AT7b)
)

// Slot is a file a content requests.
type Slot struct {
	Name  string // stable id of the slot ("item_icon")
	Label i18n.Msg
	// Path: the target path, relative to content/ ("mytown_top/event_token_9000_item_icon.png").
	Path string
	Type string // SlotPNG, SlotCGG, SlotCGS
	// Model: the game file offered for copy, relative to content/ ("": none); its dimensions
	// serve as reference.
	Model    string
	Required bool
	// W, H: the required dimensions of an image (0: free, only compared with the template); a
	// dungeon banner is 640 × 224, a battle background 640 × 440 (batch AT7b).
	W, H int
	// Group: the group where the page puts the slot ("Battle animation", batch UN1); "": no
	// group.
	Group i18n.Msg
	// SafeSide: the safe side of an image (0: none); beyond it, it is accepted with a warning,
	// and rejected beyond maxSide, with the reason. The sprite sheet of a unit: SafeSheetSide
	// (batch UN3).
	SafeSide int
	// Generated: the file is derived from other files and from the form (FileGenerator, batch
	// UN2: the portrait and the thumbnail of a unit, derived from its artwork); "Copy from the
	// template" does not copy it. A file uploaded for the slot replaces it (the kind notes it).
	Generated bool
}

// Dir returns the directory of the slot, relative to content/ (the image picker for copying a game
// file, batch AT5).
func (s Slot) Dir() string { return path.Dir(s.Path) }

// KindInfo is what a kind says about itself.
type KindInfo struct {
	ID     string   // stable id ("token")
	Label  i18n.Msg // "Event token"
	Plural i18n.Msg // "Event tokens"
	// Noun: the label inside a sentence, lowercase ("event token"); zero: Label.
	Noun i18n.Msg
	Icon string
	// Lo, Hi: the id range (docs/web/workshop.md § "Id ranges").
	Lo, Hi int64
	Fields []Field
	Help   i18n.Msg
	// ModelField: the template field (FieldPick); the page of a new content then offers to
	// start again from another template (the fields fill with its values).
	ModelField string
	// Sections: the parts of the form that the fields name (Field.Section), in the order they
	// are rendered, after the main form.
	Sections []Section
	// Feminine: the label is feminine ("une unité", batch AT5): the messages agree with it.
	Feminine bool
	// ModelFromWorkshop: a published workshop content can serve as a template (its row is in the
	// server tables at next startup); the template picker then offers the published contents
	// of this kind (selecteurs.go). False for the item and the unit, published by X17 outside
	// the tables where their template is read.
	ModelFromWorkshop bool
	// Steps: the flow of a content's page (batch UN1), step by step; nil: the one of all kinds
	// (DefaultSteps).
	Steps []Step
}

// Step is a step of the flow of a content's page (batch UN1, docs/web/workshop.md § "The flow").
// The preview and "Publish" always follow the kind's steps.
type Step struct {
	ID, Icon    string
	Title, Hint i18n.Msg
	// Main: the step carries the fields of the main form (without section); Sections: the
	// sections of KindInfo.Sections it carries, in this order; AllSections: all those no
	// other step carries; Files: the requested files.
	Main        bool
	Sections    []string
	AllSections bool
	Files       bool
}

// StepsOf returns the flow of the kind (KindInfo.Steps), otherwise the one of all kinds: the form,
// then the files.
func StepsOf(info KindInfo) []Step {
	if len(info.Steps) > 0 {
		return info.Steps
	}
	return []Step{
		{ID: "content", Title: tr.N("Content"), Icon: "pencil", Main: true, AllSections: true},
		{ID: "files", Title: tr.N("Files"), Icon: "image", Files: true},
	}
}

// Kind is a content kind.
type Kind interface {
	Info() KindInfo
	// New returns the form of a new content, a copy of the template (model "": the one the kind
	// chooses); without an id (the workshop offers the first free one).
	New(env *Env, model string) (Form, error)
	// Check returns the form errors, field by field (except the id, checked by the workshop).
	Check(env *Env, f Form) []FieldError
	// Slots returns the files the content requests, according to its form.
	Slots(env *Env, f Form) []Slot
	// Contribute adds what the content adds to the overlay.
	Contribute(env *Env, f Form, b *Build) error
	// Used returns the ids the game tables (server and client) already take, in the state at
	// next startup.
	Used(env *Env) (map[int64]bool, error)
}

// ChangeChecker is a kind that also checks the modification of a published content (what no
// longer changes once published: the type of an item, for example).
type ChangeChecker interface {
	CheckChange(env *Env, f, published Form) []FieldError
}

// FieldError is an error of a field ("": of the whole form).
type FieldError struct {
	Field string
	Msg   i18n.Msg
}

// Optional extension points of a kind (batch AT5, the unit).

// IDSuggester is a kind that suggests the id of a new content from its form (the unit: the game's
// id convention); free says whether an id is free. False: the first free id of the range.
type IDSuggester interface {
	SuggestID(env *Env, f Form, free func(int64) bool) (int64, bool)
}

// FormPreparer is a kind that completes the submitted form before its checks (prev: the saved
// form, nil for a new content): the texts and numbers of a copied skill, taken from the chosen
// skill.
type FormPreparer interface {
	PrepareForm(env *Env, f, prev Form)
}

// FileFormer is a kind for which an uploaded file changes the form (the frames of a unit's
// artwork, recomputed). Nil: nothing changes.
type FileFormer interface {
	FormForFile(env *Env, f Form, slot Slot, data []byte) Form
}

// FilesChecker is a kind that validates its files together (the sprite sheet, the frame layout and
// the animations of a unit compose); data returns the bytes of a slot (uploaded, published or game
// file at its path; false: absent). The problems reject the content.
type FilesChecker interface {
	CheckFiles(env *Env, f Form, data func(slot string) ([]byte, bool)) []i18n.Msg
}

// FileGenerator is a kind some of whose files are derived from other files and from the form
// (batch UN2: the portrait and the thumbnail of a unit, derived from its artwork by the form's
// square). data returns the bytes of a slot (sent in the same write, uploaded, published, or game
// file at its path; false: absent). Returns the bytes of each generated slot (Slot.Generated) that
// can be generated; the kind may complete f (the square suggested by the rule when the form has
// none).
type FileGenerator interface {
	GenerateFiles(env *Env, f Form, data func(slot string) ([]byte, bool)) map[string][]byte
}

// JudgeChecker is a kind that checks, at validation and publication only (saving passes), what
// depends on other contents not there yet: the missions of the tiers of a dungeon key, the mission
// of a key dungeon (donjon_cle.go). The problems reject the content.
type JudgeChecker interface {
	JudgeProblems(env *Env, f Form) []i18n.Msg
}

// DefaultKinds returns the shipped kinds: the unit (AT5), the alternate artwork of a game unit
// (AA5), the item (AT4), the event token (batches AT1 and AT2), the summon ticket (AT3), then the
// Vortex area, dungeon and mission (AT7b), the quest, the boss and the raid map (AT8b).
func DefaultKinds() []Kind {
	return []Kind{unitKind{}, altArtKind{}, itemKind{}, tokenKind{}, ticketKind{}, zoneKind{}, dungeonKind{}, missionKind{}, raidQuestKind{},
		bossRaidKind{}, raidMapKind{}}
}

// ---- the environment of a kind ----

// Env is what a kind reads (tables in their state at next startup, game files).
type Env struct {
	s      *Service
	ctx    context.Context
	tables map[string]*overlay.MstTable
	// all: the workshop contents (read once); items: the items the client knows and those of
	// server/client_units.json (read once).
	all     []*Draft
	allRead bool
	items   *envItems
	// units: the unit tables read (unite_tables.go, batch AT5); lot: server/client_units.json
	// read once; clientKeys: the keys of the client tables read.
	units      map[string]*unitTab
	batch      *batchFile
	clientKeys map[string]map[string]bool
	usedUnits  map[int64]bool
	// geo: area_mst and dungeon_mst at next startup, indexed; missions: mission_mst by id
	// (batch AT7b, lieux.go).
	geo      *geo
	missions map[string]overlay.Row
}

type envItems struct {
	client map[string]bool // nil: F_ITEM_MST cannot be read
	batch  map[string]bool
}

// drafts returns the workshop contents, read once.
func (e *Env) drafts() ([]*Draft, error) {
	if !e.allRead {
		all, err := e.s.List(e.ctx)
		if err != nil {
			return nil, err
		}
		e.all, e.allRead = all, true
	}
	return e.all, nil
}

// clientItems returns the items the client knows (F_ITEM_MST of the content and the items of
// server/client_units.json; nil when the client table cannot be read: nothing is then rejected on
// that ground) and those of server/client_units.json (items and item_mst rows), read once. Copies:
// the caller may complete them.
func (e *Env) clientItems() (client, batch map[string]bool) {
	if e.items == nil {
		it := &envItems{batch: map[string]bool{}}
		if ov := e.s.cfg.Overlay; ov != nil {
			if ids, err := forge.ClientItemIDs(forge.ClientUnitsSource{MstRoot: ov.MstRoot(), AssetRoots: e.s.cfg.GameRoots}); err == nil {
				it.client = ids
			}
			if data, present, err := ov.ReadFile(overlay.PathClientUnits); err == nil && present {
				var f struct {
					Items []string                     `json:"items"`
					Rows  map[string][]json.RawMessage `json:"rows"`
				}
				if json.Unmarshal(data, &f) == nil {
					for _, id := range f.Items {
						it.batch[strings.TrimSpace(id)] = true
					}
					for _, raw := range f.Rows[itemTable] {
						var row map[string]any
						if json.Unmarshal(raw, &row) == nil {
							it.batch[strings.TrimSpace(fmt.Sprint(row[colItemID]))] = true
						}
					}
				}
			}
		}
		e.items = it
	}
	batch = maps.Clone(e.items.batch)
	if e.items.client != nil {
		client = maps.Clone(e.items.client)
		for id := range batch {
			client[id] = true
		}
	}
	return client, batch
}

func (s *Service) env(ctx context.Context) *Env {
	return &Env{s: s, ctx: ctx, tables: map[string]*overlay.MstTable{}}
}

// Context returns the context of the request.
func (e *Env) Context() context.Context { return e.ctx }

// Table returns the server table server/mst/<table> (key key) as the next startup will read it:
// the image, plus the overlay as it is written.
func (e *Env) Table(table, key string) (*overlay.MstTable, error) {
	if t, ok := e.tables[table+"\x00"+key]; ok {
		return t, nil
	}
	if e.s.cfg.Overlay == nil {
		return nil, overlay.ErrDisabled
	}
	t, err := e.s.cfg.Overlay.KeyedTable(table, key)
	if err != nil {
		return nil, err
	}
	e.tables[table+"\x00"+key] = t
	return t, nil
}

// TableCols is Table for a key of one or more columns (town_facility_lv_mst: building and
// level); the table keys are the values joined by overlay.KeySep.
func (e *Env) TableCols(table string, key []string) (*overlay.MstTable, error) {
	if len(key) == 1 {
		return e.Table(table, key[0])
	}
	id := table + "\x00" + strings.Join(key, "\x00")
	if t, ok := e.tables[id]; ok {
		return t, nil
	}
	if e.s.cfg.Overlay == nil {
		return nil, overlay.ErrDisabled
	}
	t, err := e.s.cfg.Overlay.KeyedTableCols(table, key)
	if err != nil {
		return nil, err
	}
	e.tables[id] = t
	return t, nil
}

// GameFile reports whether content/<rel> exists in a game root (outside the workshop).
func (e *Env) GameFile(rel string) bool { return e.s.gameFile(rel) }

// PNGSize returns the dimensions of the game image content/<rel> (false: absent or unreadable).
func (e *Env) PNGSize(rel string) (w, h int, ok bool) {
	p, found := e.s.gamePath(rel)
	if !found {
		return 0, 0, false
	}
	b, err := storage.ReadFile(p)
	if err != nil {
		return 0, 0, false
	}
	c, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return 0, 0, false
	}
	return c.Width, c.Height, true
}

// ImageSize returns the dimensions of the game image content/<rel>, PNG or JPEG (false: absent or
// unreadable; batch AT7b).
func (e *Env) ImageSize(rel string) (w, h int, ok bool) {
	p, found := e.s.gamePath(rel)
	if !found {
		return 0, 0, false
	}
	b, err := storage.ReadFile(p)
	if err != nil {
		return 0, 0, false
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return 0, 0, false
	}
	return c.Width, c.Height, true
}

// ---- what a content adds to the overlay ----

// Build holds the rows and the files that a set of contents adds to the overlay.
type Build struct {
	mst    map[string]*mstPart
	lists  map[string]*listPart
	units  clientUnitsPart
	places clientPlacesPart
	// fights: the hand-made battles of the missions (server/missions/<id>.json, batch AT7b), by
	// id; vortex: the Vortex days of the dungeons (server/vortex.json, extension X6), by id.
	fights map[string][]byte
	vortex map[string]vortexEntry
	// raids: server/client_raids.json (extension X21, batch AT8b); origin: the entries of
	// server/raids.json (X8) of the workshop quests and bosses.
	raids  clientRaidsPart
	origin raidOriginPart
}

// clientRaidsPart is server/client_raids.json (extension X21, batch AT8b): the quests, the bosses
// and the raid maps published to the client.
type clientRaidsPart struct {
	quests, bosses, maps []string
}

// raidOriginPart is what the workshop quests and bosses write in server/raids.json (X8, batch
// AT8b): the entry of each quest (its route groups), the bosses it places, the figures of the
// parts and the drops of each boss.
type raidOriginPart struct {
	quests map[int32]overlay.RaidsQuestDoc
	placed map[int32][]int32
	bosses map[int32][]overlay.RaidsMonsterDoc
	drops  map[int32]overlay.RaidsDropsDoc
}

// vortexEntry is what a dungeon asks of server/vortex.json: its days (mon … sun), or
// always open, or nothing (clear: its entry leaves the file; its banner and the
// configuration decide, as for a game dungeon).
type vortexEntry struct {
	days   []string
	always bool
}

type mstPart struct {
	key string
	// cols: the columns of a multi-column key (raid_point_mst, raid_boss_parts_mst: batch
	// AT8b); nil: the key column alone.
	cols   []string
	rows   []overlay.Row
	remove []string
}

// keyOf returns the key of row r in p's table (values joined by overlay.KeySep for a multi-column
// key).
func (p *mstPart) keyOf(r overlay.Row) string {
	if p.cols == nil {
		return r.Text(p.key)
	}
	parts := make([]string, len(p.cols))
	for i, c := range p.cols {
		parts[i] = r.Text(c)
	}
	return strings.Join(parts, overlay.KeySep)
}

// listPart holds the values that contents place in a list of one column of a server table (the
// recipe list of a building level, release_receipe, batch AT4b).
type listPart struct {
	key     []string // the key columns of the table
	col     string   // the list column (comma-separated values)
	entries []listEntry
}

// listEntry is the value value in the list of the row with key at (values of the key columns); at
// nil: in no row.
type listEntry struct {
	value string
	at    []string
}

// clientPlacesPart is server/client_places.json (extension X20, batch AT6): the dungeons and the
// missions published to the client; the recipes (batch AT4b): recipes, those of the workshop items
// that carry one, recipeOwned, the id of each workshop item (with or without a recipe: an id of
// the list that none gives comes from outside).
type clientPlacesPart struct {
	dungeons, missions   []string
	recipes, recipeOwned []string
}

// clientUnitsPart is server/client_units_workshop.json (extension X17).
type clientUnitsPart struct {
	units, items []string
	rows         map[string][]json.RawMessage
	archive      []json.RawMessage
}

func newBuild() *Build {
	return &Build{mst: map[string]*mstPart{}, lists: map[string]*listPart{}, units: clientUnitsPart{rows: map[string][]json.RawMessage{}},
		fights: map[string][]byte{}, vortex: map[string]vortexEntry{}}
}

// MissionFight sets the hand-made battle of mission id (server/missions/<id>.json, batch AT7b),
// written as is on publication of the content that gives it.
func (b *Build) MissionFight(id string, content []byte) { b.fights[id] = content }

// VortexDays sets the Vortex days of dungeon id in server/vortex.json (extension X6, batch AT7b):
// days (mon … sun), or always open (always), or neither (its entry leaves the file). Only the
// contents published by the publication touch their entry; the other entries of the file (those
// of the Vortex page) remain.
func (b *Build) VortexDays(id string, days []string, always bool) {
	b.vortex[id] = vortexEntry{days: slices.Clone(days), always: always}
}

func (b *Build) part(table, key string) *mstPart {
	p := b.mst[table]
	if p == nil {
		p = &mstPart{key: key}
		b.mst[table] = p
	}
	return p
}

// UpsertRow sets row row of server/mst/<table>, keyed by column key (merge by key: replaced or
// added, the rest of the file kept).
func (b *Build) UpsertRow(table, key string, row overlay.Row) {
	b.upsert(b.part(table, key), row)
}

// UpsertRowCols is UpsertRow for a table with a multi-column key (the points of a raid map, the
// parts of a boss: batch AT8b).
func (b *Build) UpsertRowCols(table string, cols []string, row overlay.Row) {
	p := b.part(table, strings.Join(cols, "+"))
	p.cols = slices.Clone(cols)
	b.upsert(p, row)
}

func (b *Build) upsert(p *mstPart, row overlay.Row) {
	k := p.keyOf(row)
	p.remove = slices.DeleteFunc(p.remove, func(r string) bool { return r == k })
	for i, r := range p.rows {
		if p.keyOf(r) == k {
			p.rows[i] = row
			return
		}
	}
	p.rows = append(p.rows, row)
}

// RemoveRow removes the row with key id from server/mst/<table> (the recipe of an item that no
// longer carries one); a key absent from the file changes nothing. Only a row the overlay adds is
// removed: the workshop removes no game row (its ranges are outside the game tables).
func (b *Build) RemoveRow(table, key, id string) {
	p := b.part(table, key)
	p.rows = slices.DeleteFunc(p.rows, func(r overlay.Row) bool { return r.Text(key) == id })
	if !slices.Contains(p.remove, id) {
		p.remove = append(p.remove, id)
	}
}

// ListEntry sets the content's value value in the list of column col of server/mst/<table> (key
// of one or more columns key): on publication, value enters the list of the row with key at (its
// values, in the order of key) and leaves that of any other row; at nil: it leaves all lists. The
// other values of the lists (those of the game, of the other contents) remain. The recipe of an
// item and the building level that unlocks it (batch AT4b).
func (b *Build) ListEntry(table string, key []string, col, value string, at []string) {
	p := b.lists[table]
	if p == nil {
		p = &listPart{key: slices.Clone(key), col: col}
		b.lists[table] = p
	}
	p.entries = slices.DeleteFunc(p.entries, func(e listEntry) bool { return e.value == value })
	p.entries = append(p.entries, listEntry{value: value, at: slices.Clone(at)})
}

// ClientUnit adds a unit to server/client_units_workshop.json (units).
func (b *Build) ClientUnit(id string) { b.units.units = append(b.units.units, id) }

// ClientItem adds an item to server/client_units_workshop.json (items).
func (b *Build) ClientItem(id string) { b.units.items = append(b.units.items, id) }

// ClientRows adds rows to server/client_units_workshop.json (rows.<table>).
func (b *Build) ClientRows(table string, rows ...json.RawMessage) {
	b.units.rows[table] = append(b.units.rows[table], rows...)
}

// ClientDungeon adds a dungeon to server/client_places.json (dungeons, extension X20): its server
// dungeon_mst row (UpsertRow, or a game row) is published in the client's F_DUNGEON_MST.
func (b *Build) ClientDungeon(id string) { b.places.dungeons = append(b.places.dungeons, id) }

// ClientMission adds a mission to server/client_places.json (missions, extension X20): its server
// mission_mst row is published in the client's F_MISSION_MST.
func (b *Build) ClientMission(id string) { b.places.missions = append(b.places.missions, id) }

// ClientRecipe sets recipe id of a workshop item in server/client_places.json (recipes, extension
// X20, batch AT4b): its server recipe_mst row is published in the client's F_RECIPE_MST. has
// false: the item carries no recipe; its id leaves the list.
func (b *Build) ClientRecipe(id string, has bool) {
	b.places.recipeOwned = append(b.places.recipeOwned, id)
	if has {
		b.places.recipes = append(b.places.recipes, id)
	}
}

// ClientRaidQuest, ClientRaidBoss, ClientRaidMap add a quest, a boss, a raid map to
// server/client_raids.json (extension X21, batch AT8b): their rows of the server raid tables (and
// their child rows) are published in the client's F_RAID_* tables.
func (b *Build) ClientRaidQuest(id string) { b.raids.quests = append(b.raids.quests, id) }

func (b *Build) ClientRaidBoss(id string) { b.raids.bosses = append(b.raids.bosses, id) }

func (b *Build) ClientRaidMap(id string) { b.raids.maps = append(b.raids.maps, id) }

// RaidQuest sets the entry of quest doc.MissionID in server/raids.json (X8, batch AT8b): its
// route groups; placed: the bosses it places, in order (the publication describes there the
// workshop bosses of which it is the first quest).
func (b *Build) RaidQuest(doc overlay.RaidsQuestDoc, placed []int32) {
	if b.origin.quests == nil {
		b.origin.quests, b.origin.placed = map[int32]overlay.RaidsQuestDoc{}, map[int32][]int32{}
	}
	b.origin.quests[doc.MissionID] = doc
	b.origin.placed[doc.MissionID] = slices.Clone(placed)
}

// RaidBoss sets the figures of the parts of workshop boss boss (X8), and its drops (nil: none).
func (b *Build) RaidBoss(boss int32, parts []overlay.RaidsMonsterDoc, drops *overlay.RaidsDropsDoc) {
	if b.origin.bosses == nil {
		b.origin.bosses, b.origin.drops = map[int32][]overlay.RaidsMonsterDoc{}, map[int32]overlay.RaidsDropsDoc{}
	}
	b.origin.bosses[boss] = slices.Clone(parts)
	if drops != nil {
		b.origin.drops[boss] = *drops
	}
}

// KeptPlaces is what server/client_places.json carries without any workshop content giving it (a
// file imported by hand, batch AT7b): the workshop keeps it as is on each publication, and the
// "Publish" preview shows it.
type KeptPlaces struct {
	Dungeons, Missions []string
	Lands              int
	// Batch AT4b: the recipes of server/client_places.json that no workshop item gives.
	Recipes []string
	// Batch AT8b: what server/client_raids.json (X21) carries without coming from the workshop.
	RaidQuests, RaidBosses, RaidMaps []string
	RaidLocks                        int
}

// Any reports whether something is kept.
func (k *KeptPlaces) Any() bool {
	return k != nil && (len(k.Dungeons) > 0 || len(k.Missions) > 0 || k.Lands > 0 || len(k.Recipes) > 0 || k.AnyRaid())
}

// AnyRaid reports whether something of server/client_raids.json is kept.
func (k *KeptPlaces) AnyRaid() bool {
	return k != nil && (len(k.RaidQuests) > 0 || len(k.RaidBosses) > 0 || len(k.RaidMaps) > 0 || k.RaidLocks > 0)
}

// clientRaidsFile returns the content of server/client_raids.json (extension X21, batch AT8b), nil
// if nothing feeds it; cur: the current file (present false: absent). Like clientPlacesFile: the
// ids no workshop content gives (a file imported by hand) and the element locks (no kind writes
// them) are kept as is, noted in kept; a file whose lists do not change is returned as is.
func (b *Build) clientRaidsFile(cur []byte, present bool, kept *KeptPlaces) ([]byte, error) {
	var file struct {
		Format int               `json:"format"`
		Quests []string          `json:"quests,omitempty"`
		Bosses []string          `json:"bosses,omitempty"`
		Maps   []string          `json:"maps,omitempty"`
		Locks  []json.RawMessage `json:"elemental_locks,omitempty"`
	}
	if present {
		dec := json.NewDecoder(bytes.NewReader(cur))
		if err := dec.Decode(&file); err != nil {
			return nil, tr.Errorf("%s cannot be read (%v): the workshop keeps the raids it carries without giving them; fix it first (Overlay page)",
				overlay.PathClientRaids, err)
		}
	}
	merge := func(fileIDs, own []string, keptIDs *[]string) []string {
		mine := map[string]bool{}
		for _, id := range own {
			mine[id] = true
		}
		for _, id := range fileIDs {
			if !mine[id] && !slices.Contains(*keptIDs, id) {
				*keptIDs = append(*keptIDs, id)
			}
		}
		return append(slices.Clone(*keptIDs), slices.SortedFunc(maps.Keys(mine), byNumericID)...)
	}
	r := b.raids
	quests := merge(file.Quests, r.quests, &kept.RaidQuests)
	bosses := merge(file.Bosses, r.bosses, &kept.RaidBosses)
	mapIDs := merge(file.Maps, r.maps, &kept.RaidMaps)
	kept.RaidLocks = len(file.Locks)
	if len(quests) == 0 && len(bosses) == 0 && len(mapIDs) == 0 && len(file.Locks) == 0 {
		return nil, nil
	}
	if present && slices.Equal(quests, file.Quests) && slices.Equal(bosses, file.Bosses) && slices.Equal(mapIDs, file.Maps) {
		return cur, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	file.Format, file.Quests, file.Bosses, file.Maps = 1, quests, bosses, mapIDs
	if err := enc.Encode(file); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// clientPlacesFile returns the content of server/client_places.json, nil if nothing feeds it; cur:
// the current file (present false: absent).
//
// The workshop regenerates only the ids of its contents (batch AT7b): an id of the file that no
// workshop content gives (a file imported by hand) is kept, in its place, before the workshop's;
// the lands too (no kind writes them). A published content keeps its id and cannot be removed:
// the set of workshop ids is safe. When the lists do not change, the current file is returned as
// is (its versions of the client tables do not move).
func (b *Build) clientPlacesFile(cur []byte, present bool) ([]byte, *KeptPlaces, error) {
	p := b.places
	kept := &KeptPlaces{}
	var file struct {
		Format   int               `json:"format"`
		Dungeons []string          `json:"dungeons,omitempty"`
		Missions []string          `json:"missions,omitempty"`
		Lands    []json.RawMessage `json:"lands,omitempty"`
		Recipes  []string          `json:"recipes,omitempty"`
	}
	if present {
		dec := json.NewDecoder(bytes.NewReader(cur))
		if err := dec.Decode(&file); err != nil {
			return nil, nil, tr.Errorf("%s cannot be read (%v): the workshop keeps the places it carries without giving them; fix it first (Overlay page)",
				overlay.PathClientPlaces, err)
		}
	}
	owned := func(ids []string) map[string]bool {
		out := map[string]bool{}
		for _, id := range ids {
			out[id] = true
		}
		return out
	}
	ownDungeons, ownMissions := owned(p.dungeons), owned(p.missions)
	for _, id := range file.Dungeons {
		if !ownDungeons[id] && !slices.Contains(kept.Dungeons, id) {
			kept.Dungeons = append(kept.Dungeons, id)
		}
	}
	for _, id := range file.Missions {
		if !ownMissions[id] && !slices.Contains(kept.Missions, id) {
			kept.Missions = append(kept.Missions, id)
		}
	}
	kept.Lands = len(file.Lands)
	// The recipes (batch AT4b): the id of a workshop item belongs to it, with or without a recipe
	// (an item that loses its recipe removes it from the list).
	ownedRecipes, ownRecipes := owned(p.recipeOwned), owned(p.recipes)
	for _, id := range file.Recipes {
		if !ownedRecipes[id] && !slices.Contains(kept.Recipes, id) {
			kept.Recipes = append(kept.Recipes, id)
		}
	}
	// In id order: the published rows, hence the versions of the client tables, do not depend on
	// the order of the contents.
	dungeons := append(slices.Clone(kept.Dungeons), slices.SortedFunc(maps.Keys(ownDungeons), byNumericID)...)
	missions := append(slices.Clone(kept.Missions), slices.SortedFunc(maps.Keys(ownMissions), byNumericID)...)
	recipes := append(slices.Clone(kept.Recipes), slices.SortedFunc(maps.Keys(ownRecipes), byNumericID)...)
	if len(dungeons) == 0 && len(missions) == 0 && len(file.Lands) == 0 && len(recipes) == 0 {
		return nil, kept, nil
	}
	if present && slices.Equal(dungeons, file.Dungeons) && slices.Equal(missions, file.Missions) && slices.Equal(recipes, file.Recipes) {
		return cur, kept, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	file.Format, file.Dungeons, file.Missions, file.Recipes = 1, dungeons, missions, recipes
	if err := enc.Encode(file); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), kept, nil
}

// ClientArchive adds archive records to server/client_units_workshop.json (archive, X10).
func (b *Build) ClientArchive(records ...json.RawMessage) {
	b.units.archive = append(b.units.archive, records...)
}

// clientUnitsFile returns the content of server/client_units_workshop.json, nil if nothing feeds
// it.
func (b *Build) clientUnitsFile() ([]byte, error) {
	u := b.units
	if len(u.units) == 0 && len(u.items) == 0 && len(u.rows) == 0 && len(u.archive) == 0 {
		return nil, nil
	}
	type file struct {
		Format  int                          `json:"format"`
		Units   []string                     `json:"units,omitempty"`
		Items   []string                     `json:"items,omitempty"`
		Rows    map[string][]json.RawMessage `json:"rows,omitempty"`
		Archive []json.RawMessage            `json:"archive,omitempty"`
	}
	f := file{Format: 1, Units: u.units, Items: u.items, Archive: u.archive}
	if len(u.rows) > 0 {
		f.Rows = u.rows
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// tables returns the touched tables, sorted.
func (b *Build) tables() []string {
	out := make([]string, 0, len(b.mst))
	for t := range b.mst {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// listTables returns the tables whose lists are touched, sorted.
func (b *Build) listTables() []string {
	out := make([]string, 0, len(b.lists))
	for t := range b.lists {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// ---- ids ----

// parseID parses an id in the range of k (zero Msg: valid; otherwise why it is not).
func parseID(info KindInfo, text string) (int64, i18n.Msg) {
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != text {
		return 0, tr.N("The id is an integer, without a leading zero.")
	}
	if n < info.Lo || n > info.Hi {
		// French agrees the article with the gender of the kind (KindInfo.Feminine).
		if info.Feminine {
			return 0, tr.M("The %s id ranges from %d to %d.##feminine", info.noun(), info.Lo, info.Hi)
		}
		return 0, tr.M("The %s id ranges from %d to %d.", info.noun(), info.Lo, info.Hi)
	}
	return n, i18n.Msg{}
}

// noun returns the label of the kind inside a sentence (Noun, otherwise Label).
func (k KindInfo) noun() i18n.Msg {
	if !k.Noun.IsZero() {
		return k.Noun
	}
	return k.Label
}

// errNoFreeID: the range is full.
var errNoFreeID = tr.Errorf("no free id left in the range of this kind")

// cleanRel returns a clean path relative to content/ ("a/b.png"), or false.
func cleanRel(rel string) (string, bool) {
	rel = strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/")), "content/")
	if rel == "" || len(rel) > 200 || strings.ContainsAny(rel, "\x00\r\n\t") || strings.HasPrefix(rel, "/") {
		return "", false
	}
	if c := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))); c != rel {
		return "", false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	return rel, true
}
