package missions

// Wave editor for hand-built fights (batch AT7a, docs/web/missions.md): a
// server/missions/<id>.json composed through forms, with no JSON to write. It starts from
// the fight in place, the archive's fight (template) or another mission's fight. All the
// state travels in the form (no draft): the actions on the waves (add, duplicate, move up,
// move down, remove) return the page without writing anything. "Validate as a dry run" and
// "Write" check the fields, have the fight validated by the server's loader
// (archive.ValidateMissionOverlay, via overlay.Service.Validate), show the differences
// with the file in place, then write it through overlay.Service.Write (optimistic
// concurrency, version, audit). The game reloads it within 2 seconds. What the form does
// not show (special visuals, script monsters, Mimic chests) is kept as is in hidden
// fields.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/util"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	editorPath = "/missions/battles/editor"
	// editorMaxBody bounds the form body (180 enemies and their loot fit in less than
	// 1 MiB, plus the hidden visuals and script monsters).
	editorMaxBody = 8 << 20
	// The loader's caps (internal/archive/mission_overlay.go).
	editorMaxWaves     = 30
	editorSlots        = 6
	editorMaxDrops     = 64
	editorMaxReward    = 100_000_000
	editorMaxDropSize  = 1_000_000
	editorMaxDropCount = 30
	editorMaxWeight    = 1000
	editorMaxAmount    = 1_000_000
	editorMaxItems     = 9_999
	// editorFieldBudget: net/url rejects a body of more than 10,000 fields (the CSRF token
	// could no longer be read); a fight that would need more goes through the JSON.
	editorFieldBudget = 9000
	editorMaxSkills   = 32
	editorMaxMonName  = 64
	editorMaxName     = 128
	editorWire        = uint64(2147483647)
	editorU32         = uint64(4294967295)
)

// editorReserved lists the missions the loader never lets be replaced.
var editorReserved = []int32{1, 2, 10, 6000000}

// reservedMission reports whether id is one of them: no page offers to edit or replace its
// battle.
func reservedMission(id int32) bool { return slices.Contains(editorReserved, id) }

// editorLacksUnit is the E24 fix (replaced by the tests).
var editorLacksUnit = forge.ClientLacksUnit

// treasureTypes lists the target_type values of a chest row.
var treasureTypes = []edOption{{"1", tr.N("Zel")}, {"2", tr.N("Karma")}, {"3", tr.N("Crystals")}, {"4", tr.N("Item")}}

// edResists lists the six resistances, in the order of AilmentResists.
var edResists = []struct {
	Key   string
	Label i18n.Msg
}{
	{"poison", tr.N("Poison")}, {"weak", tr.N("Weakness")}, {"sick", tr.N("Sickness")}, {"injury", tr.N("Injury")}, {"curse", tr.N("Curse")},
	{"paralysis", tr.N("Paralysis")},
}

type edOption struct {
	Value string
	Label i18n.Msg
}

// ---- Errors ----------------------------------------------------------------------------

// edErr is an editor error; En: the text is the loader's, in English.
type edErr struct {
	Field, Msg string
	En         bool
	// text is the text of Msg (Msg holds it in English until localize puts it in the language
	// of the request), suffix what follows it; sentence: text is put as a sentence (a text of
	// a package that starts lowercase).
	text     i18n.Msg
	suffix   i18n.Msg
	sentence bool
}

type edErrs []edErr

// add adds the error m on the field field.
func (l *edErrs) add(field string, m i18n.Msg) {
	*l = append(*l, edErr{Field: field, Msg: m.String(), text: m})
}

// addText adds an error made of a text of a package (as a sentence), then suffix.
func (l *edErrs) addText(field string, m i18n.Msg, suffix i18n.Msg) {
	*l = append(*l, edErr{Field: field, Msg: upperFirst(m.String()) + suffix.String(), text: m, suffix: suffix, sentence: true})
}

// localize puts the texts (add, addText) in the language of the request (Ctx.Text).
func (l edErrs) localize(text func(i18n.Msg) string) {
	for i := range l {
		if l[i].text.IsZero() {
			continue
		}
		if l[i].sentence {
			l[i].Msg = upperFirst(text(l[i].text)) + text(l[i].suffix)
		} else {
			l[i].Msg = text(l[i].text)
		}
	}
}

// Find returns the field's error, nil if it has none (templates).
func (l edErrs) Find(field string) *edErr {
	for i := range l {
		if l[i].Field == field {
			return &l[i]
		}
	}
	return nil
}

// Has reports whether an error targets this prefix (a wave "v3", an enemy "v3-e2") or one
// of its fields.
func (l edErrs) Has(prefix string) bool {
	for _, e := range l {
		if e.Field == prefix || strings.HasPrefix(e.Field, prefix+"-") {
			return true
		}
	}
	return false
}

// ---- Form ------------------------------------------------------------------------------

// keptBlocks is what the form keeps as is (hidden field "keep").
type keptBlocks struct {
	ScriptMonsters *[]packets.BattleMonster     `json:"script_monsters,omitempty"`
	RandomMimics   *packets.RandomMimicChests   `json:"random_mimics,omitempty"`
	MimicChests    *[]packets.MissionMimicChest `json:"mimic_chests,omitempty"`
}

// enemyExtra is what an enemy carries without a field of its own (hidden field "-extra"):
// its special visuals, and what is needed to rewrite identically the optional values that
// are present but empty.
type enemyExtra struct {
	Visuals     *packets.MonsterVisuals `json:"visuals,omitempty"`
	SkillsEmpty bool                    `json:"skills_empty,omitempty"`
	ProcsEmpty  bool                    `json:"procs_empty,omitempty"`
	ParamsEmpty bool                    `json:"params_empty,omitempty"`
	CaptureNo   bool                    `json:"authored_false,omitempty"`
	DropType    uint32                  `json:"drop_type,omitempty"`
}

type dropForm struct {
	Prefix                     string
	N                          int
	Type, Item, Amount, Weight string
	ItemName                   string
}

type enemyForm struct {
	Prefix string
	N      int
	Free   bool // free slot (no field filled)
	Open   bool

	// The fields, as typed.
	ID, Name, Unit, Pos, Hp, Atk, Def, Ai  string
	ActMin, ActMax, ActRate, Wait, Skills  string
	Resists                                [6]string
	Procs, Params                          string
	CapUnit, CapLevel, CapChance           string
	CapAuthored                            bool
	ZelMax, ZelCount, KarmaMax, KarmaCount string
	Chest                                  string
	Drops                                  []dropForm

	// Look: "unit" or "visuals" (an enemy that carries special visuals).
	Look  string
	extra enemyExtra

	// Display: unit, AI, captured unit by name; the capture served after the floor.
	UnitName, AiName, CapName string
	AiUnknown                 bool
	Served                    servedCapture
	Raised                    bool
}

// servedCapture is the capture MissionStart serves (Set: computed; None: no capture).
type servedCapture struct {
	Set, None           bool
	Unit, Level, Chance uint32
}

// Special reports whether the enemy has special visuals (unobtainable monster).
func (e enemyForm) Special() bool { return e.extra.Visuals != nil }

// Visuals returns the special visuals (nil: none).
func (e enemyForm) Visuals() *packets.MonsterVisuals { return e.extra.Visuals }

// Extra returns the enemy's hidden field ("": nothing to keep).
func (e enemyForm) Extra() string {
	if e.extra == (enemyExtra{}) {
		return ""
	}
	b, err := json.Marshal(e.extra)
	if err != nil {
		return ""
	}
	return string(b)
}

type edField struct {
	ID    string
	Label i18n.Msg
	Value string
}

// ResistFields returns the six resistance fields.
func (e enemyForm) ResistFields() []edField {
	out := make([]edField, len(edResists))
	for i, r := range edResists {
		out[i] = edField{ID: e.Prefix + "-res-" + r.Key, Label: r.Label, Value: e.Resists[i]}
	}
	return out
}

type waveForm struct {
	N       int
	Prefix  string
	Origin  string // the rank of the wave the kept Mimic chests come from
	Boss    bool
	First   string
	Enemies []enemyForm
	Open    bool
	Last    bool
}

// Count returns the number of filled enemies of the wave.
func (w waveForm) Count() int {
	n := 0
	for _, e := range w.Enemies {
		if !e.Free {
			n++
		}
	}
	return n
}

type editorForm struct {
	Name, Zel, Karma, Exp, Energy string
	Kept                          keptBlocks
	Waves                         []waveForm
}

type editorView struct {
	Tabs     []tab
	CanWrite bool
	// Start: no mission chosen, the start page only.
	Start       bool
	Mission     string
	MissionID   int32
	MissionName string
	Target      *catalog.MissionState
	Energy      int32
	StartKind   string // place, archive, mission, vide
	From        string // the other mission (depart=mission)
	SourceText  string
	Exists      bool
	InArchive   bool
	Base        string
	editorForm
	KeptJSON string
	KeptText []string
	Ais      []archive.AiName
	Floor    uint32
	Types    []edOption
	Errors   edErrs
	Report   *overlay.Report
	Notices  []string
	TooBig   bool
	Fields   int
	// Workshop: the mission is a workshop content (batch AT7b): the fight is kept in its
	// draft; nil otherwise.
	Workshop *workshopEdit
}

// ---- Numbers ---------------------------------------------------------------------------

// edNumber parses a typed integer, from 0 to max; thousands spaces are tolerated.
func edNumber(text string, max uint64) (uint64, bool) {
	text = strings.NewReplacer(" ", "", " ", "", " ", "").Replace(strings.TrimSpace(text))
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(text, 10, 64)
	return n, err == nil && n <= max
}

// edOptional parses an optional integer (empty: 0).
func edOptional(text string, max uint64) (uint64, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, true
	}
	return edNumber(text, max)
}

func u32s[T ~uint32](n T) string { return strconv.FormatUint(uint64(n), 10) }

func edSkillsText(skills *[]packets.MonsterSkill) string {
	if skills == nil {
		return ""
	}
	parts := make([]string, 0, len(*skills))
	for _, s := range *skills {
		t := u32s(s.SkillID)
		if s.ShowName {
			t += ":1"
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, ", ")
}

// edParseSkills parses "2000:1, 6690" (commas, semicolons, @ or spaces).
func edParseSkills(text string) ([]packets.MonsterSkill, bool) {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == ';' || r == '@' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	var out []packets.MonsterSkill
	for _, f := range fields {
		id, flag, hasFlag := strings.Cut(f, ":")
		n, ok := edNumber(id, editorU32)
		if !ok || n == 0 || (hasFlag && flag != "0" && flag != "1") {
			return nil, false
		}
		out = append(out, packets.MonsterSkill{SkillID: packets.U32Int(n), ShowName: hasFlag && flag == "1"})
	}
	return out, len(out) <= editorMaxSkills
}

// edPosition checks "x:y" in digits, the form the loader takes.
func edPosition(position string) bool {
	x, y, ok := strings.Cut(position, ":")
	digits := func(s string) bool {
		for _, c := range s {
			if c < '0' || c > '9' {
				return false
			}
		}
		return s != ""
	}
	return ok && digits(x) && digits(y) && len(position) <= 24
}

// ---- From the fight to the form --------------------------------------------------------

func enemyFormOf(b *packets.BattleMonster) enemyForm {
	f := enemyForm{ID: u32s(b.ID), Name: b.Name, Pos: b.Position, Hp: u32s(b.Hp), Atk: u32s(b.Atk), Def: u32s(b.Def),
		Ai: u32s(b.AiID), ActMin: u32s(b.ActMin), ActMax: u32s(b.ActMax), Wait: strconv.Itoa(int(b.Wait)),
		Skills: edSkillsText(b.Skills), ZelMax: u32s(b.ZelMaxDrop), ZelCount: u32s(b.ZelDropCount),
		KarmaMax: u32s(b.KarmaMaxDrop), KarmaCount: u32s(b.KarmaDropCount), Chest: u32s(b.TreasureChestChance), Look: "unit"}
	if b.UnitID != 0 {
		f.Unit = u32s(b.UnitID)
	}
	if b.Visuals != nil {
		v := *b.Visuals
		f.extra.Visuals, f.Look = &v, "visuals"
	}
	if b.ActRate != nil {
		f.ActRate = strconv.FormatFloat(float64(*b.ActRate), 'f', -1, 32)
	}
	if r := b.AilmentResists; r != nil {
		f.Resists = [6]string{u32s(r.Poison), u32s(r.Weak), u32s(r.Sick), u32s(r.Injury), u32s(r.Curse), u32s(r.Paralysis)}
	}
	f.extra.SkillsEmpty = b.Skills != nil && len(*b.Skills) == 0
	if b.PassiveProcs != nil {
		f.Procs, f.extra.ProcsEmpty = *b.PassiveProcs, *b.PassiveProcs == ""
	}
	if b.PassiveParams != nil {
		f.Params, f.extra.ParamsEmpty = *b.PassiveParams, *b.PassiveParams == ""
	}
	if b.UnitDropID != 0 {
		f.CapUnit = u32s(b.UnitDropID)
	}
	f.CapLevel, f.CapChance = u32s(b.UnitDropLevel), u32s(b.UnitDropChance)
	if b.AuthoredCapture != nil {
		f.CapAuthored, f.extra.CaptureNo = *b.AuthoredCapture, !*b.AuthoredCapture
	}
	f.extra.DropType = uint32(b.UnitDropType)
	for _, d := range b.TreasureDrops {
		amount := u32s(d.Amount)
		if d.AmountMax != nil {
			amount += "-" + u32s(*d.AmountMax)
		}
		f.Drops = append(f.Drops, dropForm{Type: u32s(d.TargetType), Item: d.TargetID, Amount: amount, Weight: u32s(d.Weight)})
	}
	return f
}

func formOfRecord(rec *packets.MissionRecord) editorForm {
	f := editorForm{Name: rec.Name, Zel: u32s(rec.Zel), Karma: u32s(rec.Karma), Exp: u32s(rec.Exp), Energy: u32s(rec.EnergyCost),
		Kept: keptBlocks{ScriptMonsters: rec.ScriptMonsters, RandomMimics: rec.RandomMimics, MimicChests: rec.MimicChests}}
	for s := range rec.Stages {
		st := &rec.Stages[s]
		w := waveForm{Origin: strconv.Itoa(s + 1), Boss: st.IsBoss, First: u32s(st.FirstAttackRate)}
		for i := range st.BattleMonsters {
			w.Enemies = append(w.Enemies, enemyFormOf(&st.BattleMonsters[i]))
		}
		f.Waves = append(f.Waves, w)
	}
	return f
}

// ---- From the submitted form -------------------------------------------------------------

// readEditorForm reads the submitted form, as texts; unreadable hidden data is an
// error.
func readEditorForm(r *http.Request) (editorForm, edErrs) {
	var errs edErrs
	_ = r.ParseForm()
	get := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	has := func(k string) bool { _, ok := r.PostForm[k]; return ok }
	f := editorForm{Name: get("name"), Zel: get("zel"), Karma: get("karma"), Exp: get("exp"), Energy: get("energy")}
	if kept := get("keep"); kept != "" {
		if err := json.Unmarshal([]byte(kept), &f.Kept); err != nil {
			errs.add("keep", tr.N("The data kept as is (script monsters, Mimic chests) can no longer be read: reload the page."))
			f.Kept = keptBlocks{}
		}
	}
	count, _ := strconv.Atoi(get("waves"))
	count = min(max(count, 0), editorMaxWaves+1)
	for w := 1; w <= count; w++ {
		p := "v" + strconv.Itoa(w)
		wave := waveForm{Origin: get(p + "-origin"), Boss: get(p+"-boss") == "1", First: get(p + "-first")}
		for e := 1; e <= editorSlots; e++ {
			ep := p + "-e" + strconv.Itoa(e)
			if !has(ep + "-id") {
				continue
			}
			g := func(s string) string { return get(ep + "-" + s) }
			en := enemyForm{ID: g("id"), Name: g("name"), Unit: g("unit"), Pos: g("position"), Hp: g("hp"), Atk: g("atk"),
				Def: g("def"), Ai: g("ai"), ActMin: g("act-min"), ActMax: g("act-max"), ActRate: g("act-rate"), Wait: g("wait"),
				Skills: g("skills"), Procs: g("passives"), Params: g("passives-params"), CapUnit: g("capture-unit"),
				CapLevel: g("capture-level"), CapChance: g("capture-rate"), CapAuthored: g("capture-authored") == "1",
				ZelMax: g("zel-max"), ZelCount: g("zel-count"), KarmaMax: g("karma-max"), KarmaCount: g("karma-count"),
				Chest: g("chest-rate"), Look: g("look")}
			for i, rr := range edResists {
				en.Resists[i] = g("res-" + rr.Key)
			}
			if x := g("extra"); x != "" {
				if err := json.Unmarshal([]byte(x), &en.extra); err != nil {
					en.extra = enemyExtra{}
					errs.add(ep+"-id", tr.N("The hidden data of this enemy (special visuals) can no longer be read: reload the page."))
				}
			}
			if en.Look != "visuals" || en.extra.Visuals == nil {
				en.Look = "unit"
			}
			for c := 1; c <= editorMaxDrops+1; c++ {
				cp := ep + "-c" + strconv.Itoa(c)
				if !has(cp + "-type") {
					break
				}
				en.Drops = append(en.Drops, dropForm{Type: get(cp + "-type"), Item: get(cp + "-item"), Amount: get(cp + "-quantity"),
					Weight: get(cp + "-weight")})
			}
			wave.Enemies = append(wave.Enemies, en)
		}
		f.Waves = append(f.Waves, wave)
	}
	return f, errs
}

func (e *enemyForm) empty() bool {
	if e.ID != "" || e.Name != "" || e.Unit != "" || e.Pos != "" || e.Hp != "" || e.Atk != "" || e.Def != "" || e.Ai != "" ||
		e.ActMin != "" || e.ActMax != "" || e.ActRate != "" || e.Wait != "" || e.Skills != "" || e.Procs != "" || e.Params != "" ||
		e.CapUnit != "" || e.CapLevel != "" || e.CapChance != "" || e.CapAuthored || e.ZelMax != "" || e.ZelCount != "" ||
		e.KarmaMax != "" || e.KarmaCount != "" || e.Chest != "" {
		return false
	}
	for _, r := range e.Resists {
		if r != "" {
			return false
		}
	}
	for _, d := range e.Drops {
		if !d.empty() {
			return false
		}
	}
	return true
}

func (d *dropForm) empty() bool {
	return d.Type == "" && d.Item == "" && d.Amount == "" && d.Weight == ""
}

// ---- Actions on the waves ----------------------------------------------------------------

// clone returns a copy whose waves, enemies and chest rows are its own.
func (f editorForm) clone() editorForm {
	f.Waves = slices.Clone(f.Waves)
	for w := range f.Waves {
		f.Waves[w].Enemies = slices.Clone(f.Waves[w].Enemies)
		for e := range f.Waves[w].Enemies {
			f.Waves[w].Enemies[e].Drops = slices.Clone(f.Waves[w].Enemies[e].Drops)
		}
	}
	return f
}

// waveOp applies the requested action ("up:3") to the waves; the message says what was
// done.
func (f *editorForm) waveOp(op string) (i18n.Msg, bool) {
	verb, arg, _ := strings.Cut(op, ":")
	n, err := strconv.Atoi(arg)
	switch verb {
	case "add":
		if len(f.Waves) >= editorMaxWaves {
			return tr.M("A battle has 30 waves at most: no wave added."), true
		}
		f.Waves = append(f.Waves, waveForm{First: "0", Open: true})
		return tr.M("Wave %d added, empty: fill in at least one enemy.", len(f.Waves)), true
	case "duplicate", "up", "down", "remove":
	default:
		return i18n.Msg{}, false
	}
	if err != nil || n < 1 || n > len(f.Waves) {
		return tr.M("This wave no longer exists: nothing changed."), true
	}
	i := n - 1
	switch verb {
	case "duplicate":
		if len(f.Waves) >= editorMaxWaves {
			return tr.M("A battle has 30 waves at most: the wave was not duplicated."), true
		}
		dup := f.Waves[i]
		dup.Enemies = slices.Clone(dup.Enemies)
		for k := range dup.Enemies {
			dup.Enemies[k].Drops = slices.Clone(dup.Enemies[k].Drops)
		}
		dup.Origin, dup.Open = "", true
		f.Waves = slices.Insert(f.Waves, i+1, dup)
		return tr.M("Wave %d duplicated: the copy is wave %d.", n, n+1), true
	case "up":
		if i == 0 {
			return tr.M("Wave 1 is already the first."), true
		}
		f.Waves[i-1], f.Waves[i] = f.Waves[i], f.Waves[i-1]
		f.Waves[i-1].Open = true
		return tr.M("Wave %d moved up: it is now wave %d.", n, n-1), true
	case "down":
		if i == len(f.Waves)-1 {
			return tr.M("Wave %d is already the last.", n), true
		}
		f.Waves[i], f.Waves[i+1] = f.Waves[i+1], f.Waves[i]
		f.Waves[i+1].Open = true
		return tr.M("Wave %d moved down: it is now wave %d.", n, n+1), true
	default: // retirer
		f.Waves = slices.Delete(f.Waves, i, i+1)
		return tr.M("Wave %d removed: the next ones take one number less.", n), true
	}
}

// normalize is normalizeNotes with the notes in the default language of the admin
// (webadmin.DefaultLang); a handler uses normalizeNotes and the language of its request.
func (f *editorForm) normalize() []string { return texts(webadmin.DefaultLang, f.normalizeNotes()) }

// texts returns the messages in the language lang.
func texts(lang string, msgs []i18n.Msg) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.In(lang))
	}
	return out
}

// normalizeNotes puts the filled enemies and chest rows first, one free slot per wave (and
// one empty row per enemy), and rebuilds the field names; the kept Mimic chests follow their
// wave (removed: the chest goes with it). It returns what the page notes.
func (f *editorForm) normalizeNotes() []i18n.Msg {
	var notes []i18n.Msg
	moved := map[string]int{}
	for w := range f.Waves {
		wave := &f.Waves[w]
		if wave.Origin != "" {
			moved[wave.Origin] = w + 1
		}
		wave.Origin = strconv.Itoa(w + 1)
		var kept []enemyForm
		for _, e := range wave.Enemies {
			if !e.empty() {
				kept = append(kept, e)
			}
		}
		if len(kept) > editorSlots {
			notes = append(notes, tr.M("Wave %d had %d enemies: only the first 6 are kept (the loader takes no more).", w+1, len(kept)))
			kept = kept[:editorSlots]
		}
		if len(kept) < editorSlots {
			kept = append(kept, enemyForm{Free: true, Look: "unit"})
		}
		wave.Enemies = kept
		wave.N, wave.Prefix, wave.Last = w+1, "v"+strconv.Itoa(w+1), w == len(f.Waves)-1
		for e := range wave.Enemies {
			en := &wave.Enemies[e]
			en.N, en.Prefix = e+1, wave.Prefix+"-e"+strconv.Itoa(e+1)
			en.Free = en.empty()
			var drops []dropForm
			for _, d := range en.Drops {
				if !d.empty() {
					drops = append(drops, d)
				}
			}
			if len(drops) > editorMaxDrops {
				notes = append(notes, tr.M("Enemy %d of wave %d had %d chest rows: only the first 64 are kept.", e+1, w+1, len(drops)))
				drops = drops[:editorMaxDrops]
			}
			if len(drops) < editorMaxDrops {
				drops = append(drops, dropForm{})
			}
			for c := range drops {
				drops[c].N, drops[c].Prefix = c+1, en.Prefix+"-c"+strconv.Itoa(c+1)
			}
			en.Drops = drops
		}
	}
	if f.Kept.MimicChests != nil {
		var chests []packets.MissionMimicChest
		for _, c := range *f.Kept.MimicChests {
			to, ok := moved[u32s(c.Stage)]
			if !ok {
				notes = append(notes, tr.M("The Mimic chest of wave %d went with its wave.", c.Stage))
				continue
			}
			c.Stage = packets.U32Int(to)
			chests = append(chests, c)
		}
		if chests == nil {
			chests = []packets.MissionMimicChest{}
		}
		f.Kept.MimicChests = &chests
	}
	return notes
}

// fieldCount returns the number of fields the form will send.
func (f *editorForm) fieldCount() int {
	n := 14
	for _, w := range f.Waves {
		n += 3
		for _, e := range w.Enemies {
			n += 31 + 4*len(e.Drops)
			if e.extra != (enemyExtra{}) {
				n++
			}
		}
	}
	return n
}

// ---- From the form to the fight ----------------------------------------------------------

// edRefs maps each monster of the fight (wave, rank) to its enemy in the form.
type edRefs [][]*enemyForm

// buildRecord builds the fight from the form; the errors go on their field.
func (m *module) buildRecord(f *editorForm, id int32, energy int32, ais map[uint32]string) (packets.MissionRecord, edErrs, edRefs) {
	var errs edErrs
	rec := packets.MissionRecord{ID: packets.U32Int(id), Name: f.Name, ScriptMonsters: f.Kept.ScriptMonsters,
		RandomMimics: f.Kept.RandomMimics, MimicChests: f.Kept.MimicChests}
	if len(f.Name) > editorMaxName {
		errs.add("name", tr.N("The name of the battle is 128 bytes at most."))
	}
	for _, c := range []struct {
		field, text string
		msg         i18n.Msg
		out         *packets.U32Int
	}{
		{"zel", f.Zel, tr.N("The zel of the clear is a whole number from 0 to 100,000,000 (MissionEnd adds it as a u32)."), &rec.Zel},
		{"karma", f.Karma, tr.N("The karma of the clear is a whole number from 0 to 100,000,000 (MissionEnd adds it as a u32)."), &rec.Karma},
		{"exp", f.Exp, tr.N("The EXP of the clear is a whole number from 0 to 100,000,000 (MissionEnd adds it as a u32)."), &rec.Exp},
	} {
		if n, ok := edNumber(c.text, editorMaxReward); ok {
			*c.out = packets.U32Int(n)
		} else {
			errs.add(c.field, c.msg)
		}
	}
	if n, ok := edNumber(f.Energy, editorU32); ok && int64(n) == int64(energy) {
		rec.EnergyCost = packets.U32Int(n)
	} else {
		errs.add("energy", tr.M("The energy is that of mission_mst (energy_use): %d. The quest screen reads one, MissionStart charges the other.", energy))
		if ok {
			rec.EnergyCost = packets.U32Int(n)
		}
	}
	if len(f.Waves) == 0 {
		errs.add("waves", tr.N("A battle has 1 to 30 waves: add a wave."))
	}
	refs := make(edRefs, len(f.Waves))
	for w := range f.Waves {
		wave := &f.Waves[w]
		st := packets.MissionStage{IsBoss: wave.Boss}
		if n, ok := edNumber(wave.First, 100); ok {
			st.FirstAttackRate = packets.U32Int(n)
		} else {
			errs.add(wave.Prefix+"-first", tr.N("The first attack rate is a percentage from 0 to 100 (0: never)."))
		}
		for e := range wave.Enemies {
			en := &wave.Enemies[e]
			if en.Free {
				continue
			}
			st.BattleMonsters = append(st.BattleMonsters, m.readEnemy(en, &errs, ais))
			refs[w] = append(refs[w], en)
		}
		if len(st.BattleMonsters) == 0 {
			errs.add(wave.Prefix, tr.M("Wave %d has no enemy: fill one in, or remove the wave.", wave.N))
		}
		rec.Stages = append(rec.Stages, st)
	}
	return rec, errs, refs
}

// readEnemy reads the monster of a form enemy; the errors go into errs.
func (m *module) readEnemy(e *enemyForm, errs *edErrs, ais map[uint32]string) packets.BattleMonster {
	field := func(s string) string { return e.Prefix + "-" + s }
	var b packets.BattleMonster
	if n, ok := edNumber(e.ID, editorU32); ok && n > 0 {
		b.ID = packets.U32Int(n)
	} else {
		errs.add(field("id"), tr.N("The monster id is a whole number from 1 to 4,294,967,295: it names its monster row in the battle."))
	}
	if e.Name == "" || len(e.Name) > editorMaxMonName {
		errs.add(field("name"), tr.N("The name is 1 to 64 bytes (a Japanese character counts as 3)."))
	}
	b.Name = e.Name
	units := archive.UnitArchiverInstance()
	if e.Look == "visuals" && e.extra.Visuals != nil {
		v := *e.extra.Visuals
		b.Visuals = &v
		if n, ok := edOptional(e.Unit, editorU32); ok {
			b.UnitID = packets.U32Int(n)
		} else {
			errs.add(field("unit"), tr.N("With special visuals, the unit stays empty (0)."))
		}
	} else if n, ok := edNumber(e.Unit, editorWire); ok && n > 0 {
		b.UnitID = packets.U32Int(n)
		switch {
		case len(units.Givable()) > 0 && !units.Contains(archive.UnitID(n)):
			errs.add(field("unit"), tr.M("Unit %s is not in the unit archive (unit.json): the battle would not start.", e.Unit))
		case editorLacksUnit(uint32(n)):
			// Fix E24: a unit the client does not know.
			errs.add(field("unit"), tr.M("Unit %s unknown to the client: showing it in battle (and capturing it at the floor) would crash its game (fix E24); first import its batch (server/client_units.json) or publish it through the workshop.", e.Unit))
		}
	} else {
		errs.add(field("unit"), tr.N("The unit is the id of a unit of the archive (unit.json): it draws the enemy and gives its element."))
	}
	if !edPosition(e.Pos) {
		errs.add(field("position"), tr.N("The position is written \"x:y\" in digits, like 180:302."))
	}
	b.Position = e.Pos
	if n, ok := edNumber(e.Hp, editorWire); ok && n >= 1 {
		b.Hp = packets.U32Int(n)
	} else {
		errs.add(field("hp"), tr.N("The HP are a whole number from 1 to 2,147,483,647 (the client reads them as an int32)."))
	}
	if n, ok := edNumber(e.Atk, editorWire); ok {
		b.Atk = packets.U32Int(n)
	} else {
		errs.add(field("atk"), tr.N("The ATK is a whole number from 0 to 2,147,483,647."))
	}
	if n, ok := edNumber(e.Def, editorWire); ok {
		b.Def = packets.U32Int(n)
	} else {
		errs.add(field("def"), tr.N("The DEF is a whole number from 0 to 2,147,483,647."))
	}
	if n, ok := edNumber(e.Ai, editorWire); ok && n >= 1 {
		b.AiID = packets.U32Int(n)
		if _, found := ais[uint32(n)]; !found && len(ais) > 0 {
			errs.add(field("ai"), tr.M("AI %s is not in service (ai.json): the battle would not start.", e.Ai))
		}
	} else {
		errs.add(field("ai"), tr.N("The AI is the id of an AI of ai.json in service, 1 or more."))
	}
	lo, okMin := edNumber(e.ActMin, editorU32)
	hi, okMax := edNumber(e.ActMax, editorU32)
	switch {
	case !okMin:
		errs.add(field("act-min"), tr.N("The minimum number of actions is a whole number, 0 or more."))
	case !okMax:
		errs.add(field("act-max"), tr.N("The maximum number of actions is a whole number, 0 or more."))
	case lo > hi:
		errs.add(field("act-min"), tr.M("The minimum of actions does not exceed the maximum (%s).", e.ActMax))
	}
	b.ActMin, b.ActMax = packets.U32Int(lo), packets.U32Int(hi)
	if e.ActRate != "" {
		rate, err := strconv.ParseFloat(strings.ReplaceAll(e.ActRate, ",", "."), 32)
		if err != nil || rate < 0 || rate > 100 {
			errs.add(field("act-rate"), tr.N("The action rate is a percentage from 0 to 100; empty: 100 (always the maximum of actions)."))
		} else {
			r := packets.F32Int(rate)
			b.ActRate = &r
		}
	}
	if e.Wait == "" {
		b.Wait = 0
	} else if n, err := strconv.ParseInt(e.Wait, 10, 32); err == nil {
		b.Wait = packets.I32Int(n)
	} else {
		errs.add(field("wait"), tr.N("The wait is a whole number (often 5)."))
	}
	if skills, ok := edParseSkills(e.Skills); !ok {
		errs.add(field("skills"), tr.N("The skills are ids of skill_mst separated by commas, 32 at most; \":1\" after an id shows its name in battle (example: 2000:1, 6690)."))
	} else if len(skills) > 0 || e.extra.SkillsEmpty {
		if skills == nil {
			skills = []packets.MonsterSkill{}
		}
		b.Skills = &skills
	}
	empty := true
	for _, v := range e.Resists {
		empty = empty && v == ""
	}
	if !empty {
		var six [6]packets.U32Int
		ok := true
		for i, v := range e.Resists {
			n, valid := edNumber(v, editorWire)
			ok = ok && valid
			six[i] = packets.U32Int(n)
		}
		if ok {
			b.AilmentResists = &packets.AilmentResists{Poison: six[0], Weak: six[1], Sick: six[2], Injury: six[3], Curse: six[4], Paralysis: six[5]}
		} else {
			errs.add(field("res-poison"), tr.N("The resistances are six percentages, 0 or more (100 and more: immunity; the archive sometimes writes 1000), all filled in or all empty."))
		}
	}
	if e.Procs != "" || e.extra.ProcsEmpty {
		p := e.Procs
		b.PassiveProcs = &p
	}
	if e.Params != "" || e.extra.ParamsEmpty {
		p := e.Params
		b.PassiveParams = &p
	}
	m.readCapture(e, &b, errs)
	for _, c := range []struct {
		field, text string
		msg         i18n.Msg
		max         uint64
		out         *packets.U32Int
	}{
		{"zel-max", e.ZelMax, tr.N("The zel dropped is a whole number from 0 to 1,000,000."), editorMaxDropSize, &b.ZelMaxDrop},
		{"zel-count", e.ZelCount, tr.N("The zel draws are a whole number from 0 to 30."), editorMaxDropCount, &b.ZelDropCount},
		{"karma-max", e.KarmaMax, tr.N("The karma dropped is a whole number from 0 to 1,000,000."), editorMaxDropSize, &b.KarmaMaxDrop},
		{"karma-count", e.KarmaCount, tr.N("The karma draws are a whole number from 0 to 30."), editorMaxDropCount, &b.KarmaDropCount},
		{"chest-rate", e.Chest, tr.N("The chest chance is a percentage from 0 to 100."), 100, &b.TreasureChestChance},
	} {
		if n, ok := edOptional(c.text, c.max); ok {
			*c.out = packets.U32Int(n)
		} else {
			errs.add(field(c.field), c.msg)
		}
	}
	b.TreasureDrops = []packets.TreasureDrop{}
	for i := range e.Drops {
		d := &e.Drops[i]
		if d.empty() {
			continue
		}
		b.TreasureDrops = append(b.TreasureDrops, readDrop(d, errs))
	}
	return b
}

// readCapture reads the captured unit (unit_drop_*) and the wanted rate.
func (m *module) readCapture(e *enemyForm, b *packets.BattleMonster, errs *edErrs) {
	field := func(s string) string { return e.Prefix + "-" + s }
	unit, okUnit := edOptional(e.CapUnit, editorWire)
	level, okLevel := edOptional(e.CapLevel, editorU32)
	chance, okChance := edOptional(e.CapChance, 100)
	if !okUnit {
		errs.add(field("capture-unit"), tr.N("The captured unit is the id of a unit of the archive; empty: none."))
	}
	if !okLevel {
		errs.add(field("capture-level"), tr.N("The level of the captured unit is a whole number, 1 or more."))
	}
	if !okChance {
		errs.add(field("capture-rate"), tr.N("The capture rate is a percentage from 0 to 100."))
	}
	b.UnitDropID, b.UnitDropLevel, b.UnitDropChance = packets.U32Int(unit), packets.U32Int(level), packets.U32Int(chance)
	b.UnitDropType = packets.U32Int(e.extra.DropType)
	switch {
	case e.CapAuthored:
		t := true
		b.AuthoredCapture = &t
	case e.extra.CaptureNo:
		f := false
		b.AuthoredCapture = &f
	}
	if !okUnit || !okLevel || !okChance || unit == 0 {
		if okUnit && unit == 0 && okChance && chance > 0 {
			errs.add(field("capture-unit"), tr.N("A capture rate without a captured unit: give the unit, or a rate of 0."))
		}
		return
	}
	units := archive.UnitArchiverInstance()
	switch {
	case chance > 0 && level < 1:
		errs.add(field("capture-level"), tr.N("The captured unit has a level of 1 or more."))
	case len(units.Givable()) > 0 && !units.Contains(archive.UnitID(unit)):
		errs.add(field("capture-unit"), tr.M("Unit %s is not in the unit archive (unit.json): MissionEnd would not know how to give it.", e.CapUnit))
	case editorLacksUnit(uint32(unit)):
		// Fix E24: a captured unit the client does not know.
		errs.add(field("capture-unit"), tr.M("Unit %s unknown to the client: giving it would crash its game (fix E24); first import its batch (server/client_units.json) or publish it through the workshop.", e.CapUnit))
	}
}

// readDrop reads a chest row.
func readDrop(d *dropForm, errs *edErrs) packets.TreasureDrop {
	field := func(s string) string { return d.Prefix + "-" + s }
	var out packets.TreasureDrop
	t, ok := edNumber(d.Type, 4)
	if !ok || t < 1 {
		errs.add(field("type"), tr.N("Choose what the row gives: zel, karma, crystals or item."))
	}
	out.TargetType, out.TargetID = packets.U32Int(t), d.Item
	maxAmount := uint64(editorMaxAmount)
	if t == 4 {
		maxAmount = editorMaxItems
		if n, ok := edNumber(d.Item, editorU32); !ok || n == 0 || d.Item[0] == '0' {
			errs.add(field("item"), tr.N("The item is the id of an item of item_mst."))
		} else if err := admincore.CheckItemKnownToClient(int64(n)); err != nil {
			// Fix E41: a loot item the client does not know.
			errs.addText(field("item"), admincore.ItemUnknownToClientText(int64(n)), tr.N(" (fix E41)."))
		}
	}
	lo, hi, ranged := strings.Cut(d.Amount, "-")
	a, okA := edNumber(lo, maxAmount)
	if !okA || a < 1 {
		errs.add(field("quantity"), tr.M("The amount is a whole number from 1 to %d, or a range \"1-3\".", maxAmount))
	}
	out.Amount = packets.U32Int(a)
	if ranged {
		b, okB := edNumber(hi, maxAmount)
		if !okB || b < a {
			errs.add(field("quantity"), tr.M("A range goes from an amount to a larger one, %d at most (\"1-3\").", maxAmount))
		}
		v := packets.U32Int(b)
		out.AmountMax = &v
	}
	if w, ok := edNumber(d.Weight, editorMaxWeight); ok && w >= 1 {
		out.Weight = packets.U32Int(w)
	} else {
		errs.add(field("weight"), tr.N("The weight of the row is a whole number from 1 to 1,000 (the rows are drawn by their weight)."))
	}
	return out
}

// ---- Names and served capture -------------------------------------------------------------

// names resolves what the typed unit, AI, captured unit and items designate.
func (m *module) names(f *editorForm, ais map[uint32]string) {
	cat := m.catalog()
	unitName := func(text string) string {
		if n, ok := edNumber(text, editorWire); ok && n > 0 {
			if u, found := cat.Unit(int32(n)); found {
				return u.Name
			}
		}
		return ""
	}
	for w := range f.Waves {
		for e := range f.Waves[w].Enemies {
			en := &f.Waves[w].Enemies[e]
			en.UnitName, en.CapName, en.AiName, en.AiUnknown = unitName(en.Unit), unitName(en.CapUnit), "", false
			if n, ok := edNumber(en.Ai, editorWire); ok && n > 0 {
				name, found := ais[uint32(n)]
				en.AiName, en.AiUnknown = name, !found && len(ais) > 0
			}
			for d := range en.Drops {
				dr := &en.Drops[d]
				dr.ItemName = ""
				if n, ok := edNumber(dr.Item, editorWire); ok && n > 0 && dr.Type == "4" {
					if it, found := cat.Item(int32(n)); found {
						dr.ItemName = it.Name
					}
				}
			}
		}
	}
}

// served computes the capture MissionStart will serve, after the tuning.json floor.
func served(rec *packets.MissionRecord, refs edRefs, floor uint32) {
	checked := util.DeepCopy(*rec)
	archive.MissionArchiverInstance().ApplyCaptureFloor(&checked, floor)
	for s := range checked.Stages {
		for i := range checked.Stages[s].BattleMonsters {
			if s >= len(refs) || i >= len(refs[s]) {
				continue
			}
			en, after, before := refs[s][i], &checked.Stages[s].BattleMonsters[i], &rec.Stages[s].BattleMonsters[i]
			en.Raised = after.UnitDropChance != before.UnitDropChance || after.UnitDropID != before.UnitDropID
			if after.UnitDropID == 0 || after.UnitDropChance == 0 {
				en.Served = servedCapture{Set: true, None: true}
				continue
			}
			en.Served = servedCapture{Set: true, Unit: uint32(after.UnitDropID), Level: uint32(after.UnitDropLevel), Chance: uint32(after.UnitDropChance)}
		}
	}
}

// keptText describes what is kept as is, in plain text, in the language lang.
func keptText(lang string, k keptBlocks) []string {
	var out []string
	if k.ScriptMonsters != nil && len(*k.ScriptMonsters) > 0 {
		ids := make([]string, 0, len(*k.ScriptMonsters))
		for _, m := range *k.ScriptMonsters {
			ids = append(ids, u32s(m.ID))
		}
		out = append(out, tr.T(lang, "%d script monster(s) (%s): described to the client by MissionStart, no wave places them.",
			len(ids), strings.Join(ids, ", ")))
	}
	if k.MimicChests != nil && len(*k.MimicChests) > 0 {
		for _, c := range *k.MimicChests {
			out = append(out, tr.T(lang, "Fixed Mimic chest: wave %d, enemy %d, %d%% (monster %d). It follows its wave when it moves.",
				c.Stage, c.MonsterOrder+1, c.Chance, c.Monster.ID))
		}
	}
	if k.RandomMimics != nil {
		out = append(out, tr.T(lang, "Drawn Mimics of this battle: %d%% of the chests, %d candidate(s).", k.RandomMimics.Chance, len(k.RandomMimics.Monsters)))
	} else {
		out = append(out, tr.T(lang, "Drawn Mimics: the shared policy (archive/mimic.json)."))
	}
	return out
}

// ---- Loader rejections, on their field ------------------------------------------------------

var (
	edWaveEnemyRe = regexp.MustCompile(`^wave (\d+) enemy (\d+) \(monster \d+\): (.*)$`)
	edWaveRe      = regexp.MustCompile(`^wave (\d+) `)
	edItemRe      = regexp.MustCompile(`treasure item "([^"]*)"`)
)

// problemField returns the field a loader rejection targets.
func problemField(msg string, f *editorForm, refs edRefs, ais map[uint32]string) string {
	if m := edWaveEnemyRe.FindStringSubmatch(msg); m != nil {
		s, _ := strconv.Atoi(m[1])
		i, _ := strconv.Atoi(m[2])
		if s < 1 || s > len(refs) || i < 1 || i > len(refs[s-1]) {
			return "waves"
		}
		return enemyField(refs[s-1][i-1], m[3])
	}
	if m := edWaveRe.FindStringSubmatch(msg); m != nil {
		s, _ := strconv.Atoi(m[1])
		if s >= 1 && s <= len(f.Waves) {
			if strings.Contains(msg, "first_attack_rate") {
				return f.Waves[s-1].Prefix + "-first"
			}
			return f.Waves[s-1].Prefix
		}
	}
	switch {
	case strings.Contains(msg, "energy_cost"):
		return "energy"
	case strings.Contains(msg, "zel/karma/exp"):
		return "zel"
	case strings.Contains(msg, " waves ("):
		return "waves"
	case strings.HasPrefix(msg, "mimic chest"), strings.HasPrefix(msg, "random mimic"), strings.HasPrefix(msg, "script monster"),
		strings.Contains(msg, "script_monsters"), strings.Contains(msg, "mission_num"):
		return "keep"
	case strings.Contains(msg, "dry run: ais"):
		return culprit(refs, "-ai", func(e *enemyForm) bool { n, _ := edNumber(e.Ai, editorWire); _, ok := ais[uint32(n)]; return !ok })
	case strings.Contains(msg, "dry run: monsters"):
		units := archive.UnitArchiverInstance()
		return culprit(refs, "-unit", func(e *enemyForm) bool {
			n, _ := edNumber(e.Unit, editorWire)
			return e.Look != "visuals" && !units.Contains(archive.UnitID(n))
		})
	case strings.Contains(msg, "dry run: battle_skills"):
		known := skillIndex()
		return culprit(refs, "-skills", func(e *enemyForm) bool {
			skills, _ := edParseSkills(e.Skills)
			for _, s := range skills {
				if !known[int32(s.SkillID)] {
					return true
				}
			}
			return false
		})
	case strings.Contains(msg, "dry run"):
		return "waves"
	}
	return "name"
}

// enemyField returns the field of an enemy that a loader rejection on this monster targets.
func enemyField(e *enemyForm, p string) string {
	field := func(s string) string { return e.Prefix + "-" + s }
	firstDrop := func(s string) string {
		for _, d := range e.Drops {
			if !d.empty() {
				return d.Prefix + "-" + s
			}
		}
		return field("chest-rate")
	}
	switch {
	case strings.HasPrefix(p, "monster id"):
		return field("id")
	case strings.HasPrefix(p, "position"):
		return field("position")
	case strings.HasPrefix(p, "hp "):
		return field("hp")
	case strings.HasPrefix(p, "act_min"):
		return field("act-min")
	case strings.HasPrefix(p, "unit_drop_chance"):
		return field("capture-rate")
	case strings.HasPrefix(p, "capture of unit"):
		return field("capture-level")
	case strings.HasPrefix(p, "capture unit"), strings.HasPrefix(p, "unit_drop_type"):
		return field("capture-unit")
	case strings.HasPrefix(p, "zel/karma_max_drop"):
		return field("zel-max")
	case strings.HasPrefix(p, "zel/karma_drop_count"):
		return field("zel-count")
	case strings.Contains(p, "passive"):
		return field("passives")
	case strings.HasPrefix(p, "treasure_chest_chance"), strings.Contains(p, "treasure rows"):
		return field("chest-rate")
	case strings.HasPrefix(p, "treasure item"):
		if m := edItemRe.FindStringSubmatch(p); m != nil {
			for _, d := range e.Drops {
				if d.Item == m[1] {
					return d.Prefix + "-item"
				}
			}
		}
		return firstDrop("item")
	case strings.HasPrefix(p, "treasure target_type"):
		return firstDrop("type")
	case strings.HasPrefix(p, "treasure weight"):
		return firstDrop("weight")
	case strings.HasPrefix(p, "treasure amount"):
		return firstDrop("quantity")
	}
	return field("id")
}

// culprit returns the first enemy bad designates, otherwise the first enemy (field suffix).
func culprit(refs edRefs, suffix string, bad func(*enemyForm) bool) string {
	first := ""
	for _, wave := range refs {
		for _, e := range wave {
			if first == "" {
				first = e.Prefix + suffix
			}
			if bad(e) {
				return e.Prefix + suffix
			}
		}
	}
	if first == "" {
		return "waves"
	}
	return first
}

// skillIndex returns the ids of the running skill_mst.
func skillIndex() map[int32]bool {
	out := map[int32]bool{}
	if c := cache.Instance(); c != nil {
		for _, s := range c.SkillMst() {
			out[int32(s.ID)] = true
		}
	}
	return out
}

// ---- Pages ---------------------------------------------------------------------------------

// aiNames returns the running AIs, by id.
func aiNames() ([]archive.AiName, map[uint32]string) {
	list := archive.MissionArchiverInstance().AiNames()
	byID := make(map[uint32]string, len(list))
	for _, a := range list {
		byID[a.ID] = a.Name
	}
	return list, byID
}

func (m *module) editorBase(r *http.Request, c *webadmin.Ctx) editorView {
	return editorView{Tabs: m.tabs("/missions/battles"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(),
		Types: treasureTypes, Floor: forge.GetTuning().CaptureFloorPct}
}

// editorTarget returns the targeted mission, and what prevents it from having a hand-built
// fight (zero: nothing).
func (m *module) editorTarget(v *editorView, id int32) i18n.Msg {
	ms, ok := m.catalog().Mission(id)
	if !ok {
		return tr.M("Mission %d is not in mission_mst: the server would reject its battle.", id)
	}
	if slices.Contains(editorReserved, id) {
		return tr.M("Missions 1, 2, 10 and 6000000 (tutorial, fallback template, punching bag) cannot be replaced.")
	}
	v.Mission, v.MissionID, v.MissionName, v.Energy = strconv.Itoa(int(id)), id, ms.Name, ms.Energy
	eval := m.catalog().MissionEval(m.live, m.now())
	if st, ok := eval.State(id); ok {
		v.Target = &st
	}
	_, v.InArchive = archive.MissionArchiverInstance().ArchivedMission(uint32(id))
	cur, present, err := m.s.ReadFile(overlay.MissionPath(uint32(id)))
	if err == nil && present {
		v.Exists, v.Base = true, overlay.SHA(cur)
	}
	return i18n.Msg{}
}

// readFightRecord reads the mission's hand-built fight, as the loader reads it; why: it
// cannot be read (zero: it can).
func (m *module) readFightRecord(id int32) (packets.MissionRecord, bool, i18n.Msg) {
	data, present, err := m.s.ReadFile(overlay.MissionPath(uint32(id)))
	if err != nil || !present {
		return packets.MissionRecord{}, false, i18n.Msg{}
	}
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith(data, &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true,
		ValidateTrailingWhitespace: true}); err != nil {
		return rec, true, tr.M("The handmade battle of mission %d cannot be read: fix it through the JSON upload.", id)
	}
	return rec, true, i18n.Msg{}
}

func (m *module) fightEditor(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v := m.editorBase(r, c)
	q := r.URL.Query()
	id, ok := parseInt32(q.Get("mission"))
	if q.Get("mission") == "" {
		v.Start = true
		m.renderEditor(w, r, c, http.StatusOK, v, "")
		return
	}
	if !ok || id <= 0 {
		v.Start = true
		v.Errors.add("start-mission", tr.N("Give the id of a mission of mission_mst (a number)."))
		m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	// Batch AT7b: a workshop mission is composed in its draft.
	t, terr := m.workshopTarget(r.Context(), id)
	if terr != nil {
		m.fail(w, r, c, terr)
		return
	}
	var rec packets.MissionRecord
	var notes []i18n.Msg
	var err i18n.Msg
	if t != nil {
		workshopView(&v, t)
		rec, notes, err = m.workshopSource(c, &v, t, q.Get("start"), q.Get("from"))
	} else {
		if why := m.editorTarget(&v, id); !why.IsZero() {
			v.Start = true
			v.Mission = strconv.Itoa(int(id))
			v.Errors.add("start-mission", why)
			m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
			return
		}
		rec, notes, err = m.editorSource(&v, q.Get("start"), q.Get("from"), c.Lang)
	}
	if !err.IsZero() {
		v.Errors.add("start-from", err)
	}
	v.Notices = append(v.Notices, texts(c.Lang, notes)...)
	v.editorForm = formOfRecord(&rec)
	v.Notices = append(v.Notices, texts(c.Lang, v.normalizeNotes())...)
	_, ais := aiNames()
	built, _, refs := m.buildRecord(&v.editorForm, v.MissionID, v.Energy, ais)
	served(&built, refs, v.Floor)
	m.renderEditor(w, r, c, http.StatusOK, v, "")
}

// editorSource returns the starting fight (in place, archive, other mission or empty), set
// to the targeted mission; an impossible start falls back to the default, with the reason.
// The texts are in the language lang.
func (m *module) editorSource(v *editorView, startKind, from, lang string) (packets.MissionRecord, []i18n.Msg, i18n.Msg) {
	var notes []i18n.Msg
	var problem i18n.Msg
	empty := func() packets.MissionRecord {
		return packets.MissionRecord{ID: packets.U32Int(v.MissionID), Name: v.MissionName, EnergyCost: packets.U32Int(v.Energy),
			Stages: []packets.MissionStage{{}}}
	}
	if startKind == "" {
		switch {
		case v.Exists:
			startKind = "place"
		case v.InArchive:
			startKind = "archive"
		default:
			startKind = "empty"
		}
	}
	arch := archive.MissionArchiverInstance()
	var rec packets.MissionRecord
	// fromArchive: rec is an archive fight, which has not passed the hand-built fight loader
	// (batch AT6: its chest weights are brought down to the cap, further down).
	fromArchive := false
	switch startKind {
	case "place":
		got, present, why := m.readFightRecord(v.MissionID)
		if present && why.IsZero() {
			rec, v.SourceText = got, tr.T(lang, "the handmade battle in place")
			break
		}
		problem = why
		if problem.IsZero() {
			problem = tr.M("This mission has no handmade battle in place.")
		}
		startKind = ""
	case "archive":
		got, ok := arch.ArchivedMission(uint32(v.MissionID))
		if ok {
			rec, v.SourceText, fromArchive = got, tr.T(lang, "the archive's battle (template)"), true
			break
		}
		problem, startKind = tr.M("The archive has no battle for this mission."), ""
	case "mission":
		other, ok := parseInt32(from)
		v.From = strings.TrimSpace(from)
		if !ok || other <= 0 {
			problem, startKind = tr.M("Give the id of the mission to start from (a number)."), ""
			break
		}
		got, present, why := m.readFightRecord(other)
		switch {
		case present && why.IsZero():
			v.SourceText = tr.T(lang, "the handmade battle of mission %d", other)
		case present:
			problem, startKind = why, ""
		default:
			got, ok = arch.ArchivedMission(uint32(other))
			if !ok {
				problem, startKind = tr.M("Mission %d has no battle, neither handmade nor in the archive.", other), ""
				break
			}
			v.SourceText, fromArchive = tr.T(lang, "the archive's battle of mission %d", other), true
		}
		if startKind == "" {
			break
		}
		rec = got
		if v.MissionName != "" {
			rec.Name = v.MissionName
		}
		// The script monsters belong to the targeted mission's script: those of its archive
		// fight (the loader requires these ids), otherwise none.
		var script *[]packets.BattleMonster
		if base, ok := arch.ArchivedMission(uint32(v.MissionID)); ok {
			script = base.ScriptMonsters
		}
		if rec.ScriptMonsters != nil && len(*rec.ScriptMonsters) > 0 && script == nil {
			notes = append(notes, tr.M("The script monsters of mission %d are not taken over: they serve its own script.", other))
		}
		rec.ScriptMonsters = script
	case "empty":
		rec, v.SourceText = empty(), tr.T(lang, "an empty battle")
	default:
		problem, startKind = tr.M("Unknown start: choose the battle in place, the archive's, or that of another mission."), ""
	}
	if startKind == "" {
		// The default.
		if got, present, why := m.readFightRecord(v.MissionID); present && why.IsZero() {
			rec, v.SourceText, startKind = got, tr.T(lang, "the handmade battle in place"), "place"
		} else if got, ok := arch.ArchivedMission(uint32(v.MissionID)); ok {
			rec, v.SourceText, startKind, fromArchive = got, tr.T(lang, "the archive's battle (template)"), "archive", true
		} else {
			rec, v.SourceText, startKind = empty(), tr.T(lang, "an empty battle"), "empty"
		}
	}
	v.StartKind = startKind
	if fromArchive {
		// Batch AT6: the archive serves chest weights beyond the hand-built fight cap (2,500
		// for a fight of 100660); a copy would not pass the loader. They are brought down to
		// the cap, proportions kept, and the editor says so.
		// On a copy: the waves of the archive fight are those the game serves.
		own := util.DeepCopy(rec)
		if scaled := archive.FitTreasureWeights(&own); len(scaled) > 0 {
			rec = own
			var where []string
			for _, sc := range scaled {
				where = append(where, sc.Text().In(lang))
			}
			notes = append(notes, tr.M("Chests: the archive has weights beyond the cap of handmade battles (1 to %d, that of the C++ server); for %d enemy(ies), the weights are scaled down, the heaviest to %d, proportions kept: %s.",
				archive.MaxTreasureWeight, len(scaled), archive.MaxTreasureWeight, strings.Join(where, tr.T(lang, "; ##list"))))
		}
	}
	rec.ID = packets.U32Int(v.MissionID)
	if int64(rec.EnergyCost) != int64(v.Energy) {
		notes = append(notes, tr.M("Energy: %s carried %d; the form takes that of mission_mst, %d.", v.SourceText, rec.EnergyCost, v.Energy))
		rec.EnergyCost = packets.U32Int(v.Energy)
	}
	return rec, notes, problem
}

func (m *module) saveFightEditor(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v := m.editorBase(r, c)
	id, ok := parseInt32(r.PostFormValue("mission"))
	if !ok || id <= 0 {
		m.notFound(w, r, c, c.T("This mission does not exist."))
		return
	}
	// Batch AT7b: a workshop mission is composed in its draft.
	t, terr := m.workshopTarget(r.Context(), id)
	if terr != nil {
		m.fail(w, r, c, terr)
		return
	}
	if t != nil {
		workshopView(&v, t)
	} else if why := m.editorTarget(&v, id); !why.IsZero() {
		m.notFound(w, r, c, c.Text(why))
		return
	}
	// The file's fingerprint when the editor was opened, kept from one submission to the next.
	v.Base = r.PostFormValue("base")
	v.StartKind, v.From, v.SourceText = r.PostFormValue("start"), r.PostFormValue("from"), r.PostFormValue("source")
	form, readErrs := readEditorForm(r)
	v.editorForm = form
	op := r.PostFormValue("op")
	next := v.editorForm.clone()
	if note, done := next.waveOp(op); done {
		notes := next.normalizeNotes()
		if next.fieldCount() > editorFieldBudget {
			v.Notices = []string{c.T("The form would exceed what a submission can carry: nothing changed. A battle of this size goes through the JSON upload.")}
			v.normalizeNotes()
		} else {
			v.editorForm = next
			v.Notices = append(append(v.Notices, c.Text(note)), texts(c.Lang, notes)...)
		}
		_, ais := aiNames()
		built, _, refs := m.buildRecord(&v.editorForm, v.MissionID, v.Energy, ais)
		served(&built, refs, v.Floor)
		v.Errors = readErrs
		m.renderEditor(w, r, c, http.StatusOK, v, "")
		return
	}
	v.Notices = append(v.Notices, texts(c.Lang, v.normalizeNotes())...)
	_, ais := aiNames()
	rec, errs, refs := m.buildRecord(&v.editorForm, v.MissionID, v.Energy, ais)
	served(&rec, refs, v.Floor)
	errs = append(readErrs, errs...)
	errs.localize(c.Text)
	if len(errs) > 0 {
		v.Errors = errs
		m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if t != nil {
		m.saveWorkshopFight(w, r, c, v, t, rec, refs, ais, op)
		return
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, packets.Marshal(&rec), "", "  "); err != nil {
		m.fail(w, r, c, err)
		return
	}
	buf.WriteByte('\n')
	change := overlay.Change{Path: overlay.MissionPath(uint32(id)), Content: buf.Bytes(), BaseSHA: v.Base}
	rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	for _, f := range rep.Files {
		if f.Changed && f.Blocking && f.After.Error != "" {
			errs = append(errs, edErr{Field: problemField(f.After.Error, &v.editorForm, refs, ais), Msg: f.After.Error, En: true})
		}
	}
	if len(errs) > 0 {
		v.Errors = errs
		m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if op != "save" {
		m.renderEditor(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin,
		i18n.Encode(tr.M("handmade battle of mission %d (wave editor)", id)), []overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderEditor(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "battle"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, editorPath+"?mission="+v.Mission+"&done="+code, http.StatusSeeOther)
}

func (m *module) renderEditor(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v editorView, problem string) {
	title := c.T("Wave editor")
	if v.Mission != "" && !v.Start {
		title = c.T("Wave editor: mission %s", v.Mission)
	}
	p := m.page(r, c, title, web.Crumb{Label: c.T("Handmade battles"), Href: "/missions/battles"}, web.Crumb{Label: c.T("Wave editor")})
	p.Lead = c.T("Compose a battle wave by wave: its enemies, its loot. Nothing is written before you confirm.")
	webadmin.Guide(p, c.T("Start gently and keep the strongest for the last wave."), web.MoodNeutral)
	v.Errors.localize(c.Text)
	if problem != "" {
		p.Problem = problem
	}
	if problem == "" && v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	if !v.Start {
		list, ais := aiNames()
		v.Ais = list
		m.names(&v.editorForm, ais)
		for w := range v.Waves {
			wave := &v.Waves[w]
			wave.Open = wave.Open || len(v.Waves) <= 3 || v.Errors.Has(wave.Prefix)
			for e := range wave.Enemies {
				en := &wave.Enemies[e]
				en.Open = !en.Free || v.Errors.Has(en.Prefix)
			}
		}
		if kept, err := json.Marshal(v.editorForm.Kept); err == nil && string(kept) != "{}" {
			v.KeptJSON = string(kept)
		}
		v.KeptText = keptText(c.Lang, v.editorForm.Kept)
		v.Fields = v.fieldCount()
		v.TooBig = v.Fields > editorFieldBudget
	}
	p.Data = v
	m.render(w, r, status, "battle-editor", p)
}
