package workshop

// The "unit" kind (batch AT5, docs/web/workshop.md § "AT5"): a row of unit_mst, copy of a
// template unit (the columns nobody understands stay its own), of which the administrator
// changes the identity, rarity, element, cost, maximum level, stats, gender, experience curve,
// sale price, texts, skills (chosen among the game's, or copied and modified under a new id),
// the artwork frames and, if wanted, an evolution from or to a unit the client knows.
//
// Published by X9 and X17 (server/client_units_workshop.json): units, rows (unit_mst, unit_cgs_mst,
// unit_comment_mst, copied skills, SP enhancements of an Omni taken from the template,
// evolutions) and the archive record (X10, derived from the row: the unit can be given). Eight
// files (seven for a template without a walk animation) under content/unit/, copied from the
// template (variant) or uploaded: the sprite sheet, the frame layout and the animations must
// compose (internal/unitanim).

import (
	"bytes"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/unitsprite"
)

// unitKindID is the kind's identifier (in the database).
const unitKindID = "unit"

// The range of workshop units: "9", the element (1 to 6), a series of three digits, the
// evolution tier, like the game's 7xxxxx and 8xxxxx units (docs/web/workshop.md, "Id ranges").
// No unit of the server, the client, the layers, the batches or the lists of community creations is in it
// (checked on 2026-11-21); the Forge units (990001 to 990006) come after.
const unitLo, unitHi = 910000, 969999

// unit_mst columns that the form fills in.
const (
	colUnitName    = "utP1c0CD"
	colUnitRarity  = "7ofj5xa1"
	colUnitElement = "iNy0ZU5M"
	colUnitCost    = "gvT2ds0Q"
	colUnitMaxLv   = "EI1DF8Yt"
	colUnitSex     = "9i2xhMaJ"
	colUnitPrice   = "eKtE6k0n"
	colUnitCgg     = "QqfI9mM4"
	colCgsFiles    = "Kn51uR4Y"
	colSkillName   = "0nxpBDz2"
	colLeaderName  = "dJPf9a5v"
	colDescription = "qp37xTDh"
	colParams      = "2Smu5Mtq"
	colLevelInfo   = "Kn51uR4Y"
	colPermanent   = "ToZj4zyn"
)

// unitColumns holds the simple fields and their unit_mst column.
var unitColumns = []struct{ field, col string }{
	{"name", colUnitName}, {"rarity", colUnitRarity}, {"element", colUnitElement}, {"cost", colUnitCost},
	{"max_level", colUnitMaxLv}, {"exp_type", colExpPattern}, {"gender", colUnitSex}, {"price", colUnitPrice},
	{"hp_min", "UZ1Bj7w2"}, {"hp_max", "3WMz78t6"}, {"atk_min", "i9Tn7kYr"}, {"atk_max", "omuyP54D"},
	{"def_min", "q78KoWsg"}, {"def_max", "32INDST4"}, {"rec_min", "92ij6UGB"}, {"rec_max", "X9P3AN5d"},
}

// unitStats holds the stats (level 1 field, maximum level field, label).
var unitStats = []struct {
	min, max string
	label    i18n.Msg
}{
	{"hp_min", "hp_max", tr.N("HP##stat")}, {"atk_min", "atk_max", tr.N("ATK##stat")}, {"def_min", "def_max", tr.N("DEF##stat")},
	{"rec_min", "rec_max", tr.N("REC##stat")},
}

// commentColumns holds the unit's texts (unit_comment_mst; "<br>" breaks the line).
var commentColumns = []struct{ field, col string }{
	{"description", "qp37xTDh"}, {"fusion_line", "gb0qGa1W"}, {"evolution_line", "0pMem1xg"}, {"summon_line", "ZEzhmS53"},
}

// frameFields holds the artwork frames (batch 109) and their field.
var frameFields = []struct {
	field, col string
	label      i18n.Msg
}{
	{"frame_sheet", colFrameDetail, tr.N("Unit sheet")}, {"frame_cutin", colFrameCut, tr.N("Brave Burst cut-in")},
	{"frame_summon", colFrameSummon, tr.N("Summon")}, {"frame_confirm", colFrameConfirm, tr.N("Confirmation")},
	{"frame_squad", colFrameHome, tr.N("Squad crop (home)")},
}

// skillSpec is a skill of the unit.
type skillSpec struct {
	field   string
	label   i18n.Msg
	col     string // the unit_mst column that names it
	table   string // its table (skill_mst, leader_skill_mst, extra_passive_skill_mst)
	idCol   string
	nameCol string
	params  string // the field of numbers (levels of a Brave Burst, parameters otherwise)
	pick    string // the selector's kind
	prefix  string // the id of a copy: prefix + the unit id (the game's convention)
	burst   bool   // a Brave Burst: skill_mst and skill_level_mst
}

var unitSkills = []skillSpec{
	{"bb", tr.N("Brave Burst"), "nj9Lw7mV", skillTable, colSkillID, colSkillName, "bb_levels", "bb", "", true},
	{"sbb", tr.N("Super Brave Burst"), "iEFZ6H19", skillTable, colSkillID, colSkillName, "sbb_levels", "bb", "1", true},
	{"ubb", tr.N("Ultimate Brave Burst"), "cb0P4mp1", skillTable, colSkillID, colSkillName, "ubb_levels", "bb", "2", true},
	{"leader", tr.N("Leader skill"), colLeaderID, leaderTable, colLeaderID, colLeaderName, "leader_parameters", "leaders", "", false},
	{"extra", tr.N("Extra skill"), colExtraID, extraTable, colExtraID, colSkillName, "extra_parameters", "skills", "", false},
}

// Modes of a skill.
const (
	skillGame = "game" // the game's skill, as is
	skillCopy = "copy" // a modified copy, under a new id
)

// copyFold is the folded group of the copy's fields (batch UN1), open in "copy" mode.
var copyFold = tr.N("Texts and numbers of the copy")

// evoSides holds the two optional evolutions (from the unit to another, from another to it):
// the prefix of their fields, their code ("to", "from"), and their texts.
var evoSides = []struct {
	prefix, label                 string
	target, zel, karma, mats, evo i18n.Msg
}{
	{"evo_to", "to", tr.N("The unit it becomes"), tr.N("Zel (to)"), tr.N("Karma (to)"), tr.N("Materials (to)"), tr.N("Evolution (to)")},
	{"evo_from", "from", tr.N("The unit that becomes it"), tr.N("Zel (from)"), tr.N("Karma (from)"), tr.N("Materials (from)"),
		tr.N("Evolution (from)")},
}

type unitKind struct{}

func (unitKind) Info() KindInfo {
	rarities := []Option{{"1", plain("1★")}, {"2", plain("2★")}, {"3", plain("3★")}, {"4", plain("4★")}, {"5", plain("5★")}, {"6", plain("6★")},
		{"7", plain("7★")}, {"8", plain("Omni")}}
	elements := []Option{{"1", tr.N("Fire")}, {"2", tr.N("Water")}, {"3", tr.N("Earth")}, {"4", tr.N("Thunder")}, {"5", tr.N("Light")},
		{"6", tr.N("Dark")}}
	fields := []Field{
		{Name: "id", Label: tr.N("Id"), Type: FieldID,
			Hint: tr.N("From 910000 to 969999: \"9\", the element, a series of three digits, the evolution tier (the convention of the game's 7xxxxx and 8xxxxx units; the client reads the element and the evolutions in the tables, not in the id). A published content keeps its id.")},
		{Name: "template", Label: tr.N("Template unit"), Type: FieldPick, Pick: "units", Max: 10, Required: true,
			Hint: tr.N("The columns the form does not show (animation markers, movements, voice, series…) stay its own; its files are copied in one click (a variant). An Omni takes over its SP enhancements.")},
		{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true},
		{Name: "rarity", Label: tr.N("Rarity"), Type: FieldChoice, Max: 1, Required: true, Options: rarities,
			Hint: tr.N("An Omni requires SP enhancements: those of the template, which must have some.")},
		{Name: "element", Label: tr.N("Element"), Type: FieldChoice, Max: 1, Required: true, Options: elements},
		{Name: "cost", Label: tr.N("Squad cost"), Type: FieldInt, Max: 3, Required: true, Hint: tr.N("From 1 to 999.")},
		{Name: "max_level", Label: tr.N("Maximum level"), Type: FieldInt, Max: 3, Required: true,
			Hint: tr.N("At most the last level of the experience curve (201 for the game's curves).")},
		{Name: "exp_type", Label: tr.N("Experience curve"), Type: FieldChoice, Max: 3, Required: true,
			Options: []Option{{"10", plain("10")}, {"15", plain("15")}, {"20", plain("20")}, {"25", plain("25")}},
			Hint:    tr.N("The curve of unit_exp_pattern_mst (20 for most units); the template's by default.")},
		{Name: "gender", Label: tr.N("Sex"), Type: FieldChoice, Max: 1, Required: true,
			Options: []Option{{"0", tr.N("None")}, {"1", tr.N("Male")}, {"2", tr.N("Female")}}},
		{Name: "price", Label: tr.N("Sale price (zel)"), Type: FieldInt, Max: 10, Required: true},
	}
	for _, st := range unitStats {
		fields = append(fields,
			Field{Name: st.min, Label: tr.M("%s at level 1", st.label), Type: FieldInt, Max: 8, Required: true},
			Field{Name: st.max, Label: tr.M("%s at the maximum level", st.label), Type: FieldInt, Max: 8, Required: true})
	}
	fields = append(fields,
		Field{Name: "description", Label: tr.N("Description"), Type: FieldLong, Max: 3000, Section: "texts",
			Hint: tr.N("The unit sheet and the unit guide; \"<br>\" breaks the line.")},
		Field{Name: "fusion_line", Label: tr.N("Fusion line"), Type: FieldLong, Max: 400, Section: "texts",
			Hint: tr.N("Said at the end of a fusion (the client crashes without the row of texts: it is always published, even empty).")},
		Field{Name: "evolution_line", Label: tr.N("Evolution line"), Type: FieldLong, Max: 400, Section: "texts"},
		Field{Name: "summon_line", Label: tr.N("Summon line"), Type: FieldLong, Max: 400, Section: "texts"})
	for _, sp := range unitSkills {
		hint := tr.N("A skill of the game (picker or id); empty: none.")
		paramsLabel, paramsHint, paramsMax := tr.N("Parameters (copy)"), tr.N("The parameters (2Smu5Mtq): only the numbers change, the separators stay those of the copied skill."), 400
		if sp.burst {
			paramsLabel, paramsHint, paramsMax = tr.N("Levels (copy)"), tr.N("skill_level_mst: \"level:BC cost:parameters\" separated by \"|\"; only the numbers change, the separators stay those of the copied skill."), 4000
		}
		fields = append(fields,
			Field{Name: sp.field, Label: sp.label, Type: FieldPick, Pick: sp.pick, Max: 10, Section: sp.field, Hint: hint},
			Field{Name: sp.field + "_copy", Label: tr.N("Mode"), Type: FieldChoice, Max: 5, Required: true, Section: sp.field,
				Options: []Option{{skillGame, tr.N("The game's, as is")}, {skillCopy, tr.N("Modified copy (new id: texts and numbers changed)")}},
				Hint:    tr.M("A copy takes the id %s; its effects (types) stay those of the chosen skill.", copyIDText(sp))},
			Field{Name: sp.field + "_name", Label: tr.N("Name (copy)"), Type: FieldText, Max: 100, Section: sp.field, Fold: copyFold, FoldOpen: sp.field + "_copy=" + skillCopy,
				Hint: tr.N("These three fields only serve a modified copy; empty, or left as they are when the chosen skill changes, they take those of the chosen skill.")},
			Field{Name: sp.field + "_description", Label: tr.N("Description (copy)"), Type: FieldLong, Max: 600, Section: sp.field, Fold: copyFold,
				FoldOpen: sp.field + "_copy=" + skillCopy},
			Field{Name: sp.params, Label: paramsLabel, Type: FieldLong, Max: paramsMax, Section: sp.field, Hint: paramsHint, Fold: copyFold,
				FoldOpen: sp.field + "_copy=" + skillCopy})
	}
	for _, fr := range frameFields {
		// Batch UN2: the squad crop is set in the page's framing editor (drag, keyboard,
		// numeric fields), along with the portrait square.
		fields = append(fields, Field{Name: fr.field, Label: fr.label, Type: FieldText, Max: 60, Required: true, Section: "frames",
			Hint: frameHint(fr.col), Hidden: fr.col == colFrameHome})
	}
	// Batch UN2: the battle portrait and the thumbnail, taken from the artwork by a square (by
	// default), or uploaded; set in the page's framing editor.
	sources := []Option{{SourceGenerated, tr.N("Generated from the artwork")}, {SourceSent, tr.N("Sent or copied")}}
	fields = append(fields,
		Field{Name: "portrait", Label: tr.N("Battle portrait"), Type: FieldChoice, Max: 10, Hidden: true, Options: sources},
		Field{Name: "thumbnail", Label: tr.N("Thumbnail"), Type: FieldChoice, Max: 10, Hidden: true, Options: sources},
		Field{Name: "square", Label: tr.N("Square of the portrait and the thumbnail"), Type: FieldText, Max: 40, Hidden: true,
			Hint: tr.N("x,y,side in pixels of the artwork (integers); empty: the rule's proposal.")},
		// Batch UN5: the kept sprite (its digest) and its settings, set in the page's "From a
		// sprite" mode.
		Field{Name: SpriteField, Label: tr.N("Sprite"), Type: FieldText, Max: 64, Hidden: true},
		Field{Name: SpriteTuneField, Label: tr.N("Sprite settings"), Type: FieldText, Max: 200, Hidden: true},
		// Batch IG7: the kept pose sheets (their digests) and their settings.
		Field{Name: PosesSheetPrefix + unitsprite.SheetIdle, Label: SheetTitle(unitsprite.SheetIdle), Type: FieldText, Max: 64, Hidden: true},
		Field{Name: PosesSheetPrefix + unitsprite.SheetAttack, Label: SheetTitle(unitsprite.SheetAttack), Type: FieldText, Max: 64, Hidden: true},
		Field{Name: PosesSheetPrefix + unitsprite.SheetEffects, Label: SheetTitle(unitsprite.SheetEffects), Type: FieldText, Max: 64, Hidden: true},
		Field{Name: PosesTuneField, Label: tr.N("Pose sheet settings"), Type: FieldText, Max: 200, Hidden: true})
	fields = append(fields, hitFields()...) // the effect of the game on the enemy
	// Lot AA4: the alternate artwork (optional), with its Merit Shop offer.
	fields = append(fields, altFields(tr.N("Three more images named after the id with \"_2\" (artwork, battle portrait, thumbnail) and five frames: a player who unlocks it (Merit Shop, gift, admin) switches the unit's look to it in the game (\"Switch Display\"). None: the unit no longer takes its template's."))...)
	for _, side := range evoSides {
		fields = append(fields,
			Field{Name: side.prefix, Label: side.target, Type: FieldPick, Pick: "units", Max: 10, Section: "evolution",
				Hint: tr.N("A unit the client knows (its table, an imported batch, the workshop); empty: none.")},
			Field{Name: side.prefix + "_zel", Label: side.zel, Type: FieldInt, Max: 10, Section: "evolution"},
			Field{Name: side.prefix + "_karma", Label: side.karma, Type: FieldInt, Max: 10, Section: "evolution"},
			Field{Name: side.prefix + "_materials", Label: side.mats, Type: FieldText, Max: 200, Section: "evolution",
				Hint: tr.N("Up to nine, separated by commas: the id of a unit, or \"item:<id>\" for an item (example: 10130, 10130, item:800).")})
	}
	return KindInfo{ID: unitKindID, Label: tr.N("Unit"), Plural: tr.N("Units"), Noun: tr.N("unit"), Icon: "swords", Lo: unitLo, Hi: unitHi, ModelField: "template",
		Feminine: true, Fields: fields,
		Sections: []Section{
			{ID: "texts", Title: tr.N("Unit texts"), Hint: tr.N("unit_comment_mst: published with the unit, even empty (without it, the client crashes at the end of a fusion).")},
			{ID: "bb", Title: tr.N("Brave Burst"), Hint: tr.N("skill_mst and skill_level_mst.")},
			{ID: "sbb", Title: tr.N("Super Brave Burst"), Hint: tr.N("skill_mst and skill_level_mst.")},
			{ID: "ubb", Title: tr.N("Ultimate Brave Burst"), Hint: tr.N("skill_mst and skill_level_mst.")},
			{ID: "leader", Title: tr.N("Leader skill"), Hint: tr.N("leader_skill_mst.")},
			{ID: "extra", Title: tr.N("Extra skill"), Hint: tr.N("extra_passive_skill_mst (the \"Switch\" button of the sheet).")},
			hitSection(),
			{ID: "frames", Title: tr.N("Artwork frames"),
				Hint:      tr.N("Where the client places the whole artwork, screen by screen (x, y, width, height; the screen is 640 wide). The template's as long as the artwork is its own; recomputed by the rule of batch 109 when another artwork is uploaded; editable by hand. The squad crop is set with the portrait, in the framing."),
				Collapsed: true},
			altSection(tr.N("Optional. Upload the alternate artwork in the step's files: its frames and the square of its portrait and thumbnail are computed (editable). Published with the unit (its five \"Ext\" columns); once published, it is withdrawn only through \"Withdraw the alternate artwork\".")),
			{ID: "evolution", Title: tr.N("Evolutions (optional)"),
				Hint:      tr.N("unit_evo_mst: from this unit to another, or from another to it (a unit that does not evolve yet). The client only sees an evolution if it knows everything it names."),
				Collapsed: true},
		},
		Help: tr.N("unit_mst and the tables around it: published to the client by X9 (server/client_units_workshop.json: each player downloads the changed unit tables again), with the archive record that makes the unit giftable (X10). Eight files under content/unit/: copied from the template (a variant) or sent; AI-made images allowed."),
		// Batch UN1: the steps of a unit (docs/web/workshop.md § "The steps").
		Steps: []Step{
			{ID: "identity", Title: tr.N("Identity"), Icon: "pencil", Main: true, Sections: []string{"texts", "evolution"},
				Hint: tr.N("Copy of the template unit: change what makes the unit; the columns the form does not show stay its own.")},
			{ID: "images", Title: tr.N("Images and animations"), Icon: "image", Files: true, Sections: []string{hitSectionID, "frames", altSectionID},
				Hint: tr.N("Eight files under content/unit/, named after the id: the sprite sheet, the frame layout and the battle animations, which compose together, then the three artworks.")},
			{ID: "skills", Title: tr.N("Skills"), Icon: "sparkles", Sections: []string{"bb", "sbb", "ubb", "leader", "extra"},
				Hint: tr.N("Each skill is the game's, as is, or a modified copy under an id derived from that of the unit.")},
		}}
}

// copyIDText returns the id of a copy, for the help text.
func copyIDText(sp skillSpec) i18n.Msg {
	if sp.prefix == "" {
		return tr.N("of the unit")
	}
	return tr.M("\"%s\" followed by that of the unit", sp.prefix)
}

// frameFormat returns the format of a frame, without a final period.
func frameFormat(col string) i18n.Msg {
	switch col {
	case colFrameSummon:
		return tr.N("x,y,width,height,flag (decimals allowed)")
	case colFrameConfirm:
		return tr.N("x,y,width,height,flag (integers)")
	case colFrameHome:
		return tr.N("x,y,width,height in pixels of the artwork (integers)")
	}
	return tr.N("x,y,width,height (integers)")
}

// frameHint returns the help text of a frame.
func frameHint(col string) i18n.Msg { return tr.M("%s.", frameFormat(col)) }

// ---- the template ----

// unitModel returns the row of the template unit (nil: absent).
func unitModel(env *Env, model string) (overlay.Row, error) {
	t, err := env.unitTable(unitTable)
	if err != nil {
		return nil, err
	}
	if model == "" {
		return nil, nil
	}
	r, _ := t.row(model)
	return r, nil
}

// cgsSeqRe matches a unit animation file (unit_<sequence>_cgs_<id>.csv).
var cgsSeqRe = regexp.MustCompile(`^unit_([a-z]+)_cgs_(\d+)\.csv$`)

// modelAnimations returns the template's animation sequences
// (unit_cgs_mst: "1:unit_idle_cgs_<id>.csv|…"), in order of first mention, and the file of each;
// false with the reason if the template has none or is not animated by CGG and CGS (some units
// are animated by .sam).
func modelAnimations(env *Env, model string) (seqs []string, files map[string]string, why i18n.Msg) {
	t, err := env.unitTable(unitCgsTable)
	if err != nil {
		return nil, nil, tr.M("unit_cgs_mst cannot be read: %v", err)
	}
	r, ok := t.row(model)
	if !ok {
		return nil, nil, tr.M("The template unit %s has no unit_cgs_mst row (its animations).", model)
	}
	files = map[string]string{}
	for _, entry := range strings.Split(r.Text(colCgsFiles), "|") {
		_, name, ok := strings.Cut(entry, ":")
		m := cgsSeqRe.FindStringSubmatch(name)
		if !ok || m == nil {
			return nil, nil, tr.M("The template unit %s is animated otherwise than by CGG and CGS (\"%s\"): choose another one.", model, name)
		}
		if _, seen := files[m[1]]; !seen {
			seqs = append(seqs, m[1])
			files[m[1]] = name
		}
	}
	if len(seqs) == 0 {
		return nil, nil, tr.M("The template unit %s has no animation.", model)
	}
	return seqs, files, i18n.Msg{}
}

func skillID(row overlay.Row, col string) string {
	if v := row.Text(col); notZeroID(v) {
		return v
	}
	return ""
}

func notZeroID(v string) bool { return v != "" && v != "0" }

func (k unitKind) New(env *Env, model string) (Form, error) {
	t, err := env.unitTable(unitTable)
	if err != nil {
		return nil, err
	}
	var row overlay.Row
	if model != "" {
		row, _ = t.row(model)
	} else {
		// The first unit animated by CGG and CGS whose sprite sheet is a game file.
		for _, r := range t.rows {
			id := r.Text(colUnitID)
			if _, _, why := modelAnimations(env, id); why.IsZero() && env.GameFile("unit/img/unit_anime_"+id+".png") {
				row = r
				break
			}
		}
	}
	f := Form{"template": model}
	if row == nil {
		return f, nil
	}
	f["template"] = row.Text(colUnitID)
	for _, c := range unitColumns {
		f[c.field] = row.Text(c.col)
	}
	if ct, err := env.unitTable(unitCommentTable); err == nil {
		if com, ok := ct.row(f["template"]); ok {
			for _, c := range commentColumns {
				f[c.field] = com.Text(c.col)
			}
		}
	}
	for _, sp := range unitSkills {
		f[sp.field], f[sp.field+"_copy"] = skillID(row, sp.col), skillGame
		k.fillSkill(env, sp, f, true)
	}
	for _, fr := range frameFields {
		f[fr.field] = row.Text(fr.col)
	}
	// Batch UN2: the portrait and the thumbnail generated from the artwork, by default (user's
	// decision 5); the square, proposed by the rule when the artwork arrives.
	f["portrait"], f["thumbnail"], f["square"] = SourceGenerated, SourceGenerated, ""
	altPrepare(f, nil, false, nil) // lot AA4: no alternate artwork (the template's is not its own)
	return f, nil
}

// SuggestID: the id of a new unit follows the game's convention: 9, the element, a new series,
// tier 1 (910011 for the first Fire unit).
func (unitKind) SuggestID(_ *Env, f Form, free func(int64) bool) (int64, bool) {
	e, err := strconv.Atoi(f.Get("element"))
	if err != nil || e < 1 || e > 6 {
		return 0, false
	}
	for series := int64(1); series <= 999; series++ {
		n := 900000 + int64(e)*10000 + series*10 + 1
		if free(n) {
			return n, true
		}
	}
	return 0, false
}

// ---- the skills ----

// skillSource returns skill id of sp's table (its rows: skill_mst, and skill_level_mst for a
// Brave Burst); false: absent.
func skillSource(env *Env, sp skillSpec, id string) (row, level overlay.Row, ok bool, err error) {
	t, err := env.unitTable(sp.table)
	if err != nil {
		return nil, nil, false, err
	}
	row, ok = t.row(id)
	if !ok || !sp.burst {
		return row, nil, ok, nil
	}
	lt, err := env.unitTable(skillLevelTable)
	if err != nil {
		return nil, nil, false, err
	}
	level, ok = lt.row(id)
	return row, level, ok, nil
}

// skillTexts returns the name, the description and the numbers of a skill.
func skillTexts(sp skillSpec, row, level overlay.Row) (name, desc, params string) {
	name, desc = row.Text(sp.nameCol), row.Text(colDescription)
	if sp.burst {
		return name, desc, level.Text(colLevelInfo)
	}
	return name, desc, row.Text(colParams)
}

// fillSkill fills sp's copy fields from the chosen skill: the empty fields, or all of them
// (force).
func (unitKind) fillSkill(env *Env, sp skillSpec, f Form, force bool) {
	id := f.Get(sp.field)
	if id == "" {
		return
	}
	row, level, ok, err := skillSource(env, sp, id)
	if err != nil || !ok {
		return
	}
	name, desc, params := skillTexts(sp, row, level)
	for _, x := range []struct{ field, value string }{{sp.field + "_name", name}, {sp.field + "_description", desc}, {sp.params, params}} {
		if force || f.Get(x.field) == "" {
			f[x.field] = x.value
		}
	}
}

// PrepareForm: the copy fields of a skill that are empty, or left as they were when the chosen
// skill changes, take those of the chosen skill.
func (k unitKind) PrepareForm(env *Env, f, prev Form) {
	// Batch UN2: the crop fields the page does not send (its editor is only shown with the unit's
	// artwork) stay those of the draft; for new content, portrait and thumbnail generated, the
	// squad crop of the template (an attached artwork redoes it).
	for _, name := range slices.Concat(cropFields, spriteFields, posesFields) { // batches UN5 and IG7: the images kept, their settings
		if f.Get(name) == "" && prev != nil {
			f[name] = prev.Get(name)
		}
	}
	if prev == nil {
		for _, name := range []string{"portrait", "thumbnail"} {
			if f.Get(name) == "" {
				f[name] = SourceGenerated
			}
		}
		if f.Get("frame_squad") == "" {
			if row, _ := unitModel(env, f.Get("template")); row != nil {
				f["frame_squad"] = row.Text(colFrameHome)
			}
		}
	}
	hitPrepare(f, prev)
	altPrepare(f, prev, false, formFrames(f)) // lot AA4: after the squad crop, which it may take
	for _, sp := range unitSkills {
		src := f.Get(sp.field)
		if src == "" {
			continue
		}
		if prev != nil && prev.Get(sp.field) != src && prev.Get(sp.field) != "" {
			row, level, ok, err := skillSource(env, sp, prev.Get(sp.field))
			if err == nil && ok {
				name, desc, params := skillTexts(sp, row, level)
				if f.Get(sp.field+"_name") == name && f.Get(sp.field+"_description") == desc && f.Get(sp.params) == params {
					k.fillSkill(env, sp, f, true)
					continue
				}
			}
		}
		k.fillSkill(env, sp, f, false)
	}
}

// numberRe matches a number in a skill's parameters.
var numberRe = regexp.MustCompile(`-?\d+(?:\.\d+)?`)

// paramShape returns the shape of the parameters: each number replaced by "#" (separators,
// texts, number of groups and of levels kept).
func paramShape(s string) string { return numberRe.ReplaceAllString(s, "#") }

// copyID returns the id of sp's copy for unit unit.
func copyID(sp skillSpec, unit string) string { return sp.prefix + unit }

// checkSkills checks the form's skills: chosen (in the tables of the next startup) or copied
// (new free id, shape of the numbers kept).
func (unitKind) checkSkills(env *Env, f Form) []FieldError {
	var errs []FieldError
	for _, sp := range unitSkills {
		id, mode := f.Get(sp.field), f.Get(sp.field+"_copy")
		if id == "" {
			if mode == skillCopy {
				errs = append(errs, FieldError{sp.field, tr.M("%s: choose the skill to copy.", sp.label)})
			}
			continue
		}
		if n, err := strconv.ParseInt(id, 10, 32); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
			errs = append(errs, FieldError{sp.field, tr.M("%s: a skill id (positive integer).", sp.label)})
			continue
		}
		row, level, ok, err := skillSource(env, sp, id)
		switch {
		case err != nil:
			errs = append(errs, FieldError{sp.field, tr.M("%s cannot be read: %v", sp.table, err)})
			continue
		case !ok && row == nil:
			errs = append(errs, FieldError{sp.field, tr.M("%s: the skill %s is not in %s.", sp.label, id, sp.table)})
			continue
		case !ok:
			errs = append(errs, FieldError{sp.field, tr.M("%s: the skill %s has no skill_level_mst row (its levels).", sp.label, id)})
			continue
		case sp.burst && row.Text(colPermanent) != "1":
			errs = append(errs, FieldError{sp.field, tr.M("%s: the skill %s is a monster skill (ToZj4zyn is not 1: the client forgets it after each battle); choose that of a unit.",
				sp.label, id)})
			continue
		}
		if mode != skillCopy {
			continue
		}
		name, desc, params := f.Get(sp.field+"_name"), f.Get(sp.field+"_description"), f.Get(sp.params)
		_, _, srcParams := skillTexts(sp, row, level)
		switch {
		case strings.TrimSpace(name) == "":
			errs = append(errs, FieldError{sp.field + "_name", tr.M("%s: a copy has a name.", sp.label)})
		case strings.HasPrefix(name, "MST_"):
			errs = append(errs, FieldError{sp.field + "_name", tr.M("%s: the name of a copy is a text, not an \"MST_…\" key (the client would show it as is).", sp.label)})
		}
		if strings.TrimSpace(desc) == "" {
			errs = append(errs, FieldError{sp.field + "_description", tr.M("%s: a copy has a description.", sp.label)})
		}
		if paramShape(params) != paramShape(srcParams) {
			errs = append(errs, FieldError{sp.params, tr.M("%s: the numbers of the copy do not have the shape of those of the skill %s (same \"@\" groups, same separators, same levels; only the numbers change). Empty the field to take its own: %s",
				sp.label, id, clip(srcParams, 200))})
		}
		for _, v := range []string{name, desc, params} {
			if strings.IndexFunc(v, func(c rune) bool { return !unicode.IsPrint(c) }) >= 0 {
				errs = append(errs, FieldError{sp.field + "_name", tr.M("%s: no control character.", sp.label)})
				break
			}
		}
		// The copy's id: free in the server table (image, override, batches) and in the client's
		// one (a row it already has is not replaced).
		unit := f.Get("id")
		if _, err := strconv.ParseInt(unit, 10, 64); err != nil {
			continue
		}
		cid := copyID(sp, unit)
		t, _ := env.unitTable(sp.table)
		taken := t != nil && t.byKey[cid] != nil
		if keys := env.clientTableKeys(sp.table); keys[cid] {
			taken = true
		}
		if sp.burst {
			if lt, _ := env.unitTable(skillLevelTable); lt != nil && lt.byKey[cid] != nil {
				taken = true
			}
		}
		if taken {
			errs = append(errs, FieldError{sp.field + "_copy", tr.M("%s: the id of the copy, %s, is already taken in %s (server or client); keep the game's skill or change the id of the unit.",
				sp.label, cid, sp.table)})
		}
	}
	return errs
}

// ---- the checks ----

func (k unitKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	add := func(fe *FieldError) {
		if fe != nil {
			errs = append(errs, *fe)
		}
	}
	model, err := unitModel(env, f.Get("template"))
	if err != nil {
		return []FieldError{{"template", tr.M("unit_mst cannot be read: %v", err)}}
	}
	switch {
	case f.Get("template") != "" && model == nil:
		errs = append(errs, FieldError{"template", tr.M("The template unit %s is not in unit_mst (nor in an imported batch).", f.Get("template"))})
	case model != nil:
		if _, _, why := modelAnimations(env, f.Get("template")); !why.IsZero() {
			errs = append(errs, FieldError{"template", why})
		}
		if model.Text(colUnitCgg) == "" {
			errs = append(errs, FieldError{"template", tr.M("The template unit %s has no frame layout (%s).", f.Get("template"), colUnitCgg)})
		}
	}
	add(boundedInt(f, "cost", tr.N("Squad cost"), 1, 999))
	add(boundedInt(f, "max_level", tr.N("Maximum level"), 1, 999))
	add(boundedInt(f, "price", tr.N("Sale price"), 0, 2147483647))
	for _, st := range unitStats {
		lo, hi := boundedInt(f, st.min, tr.M("%s at level 1", st.label), 1, 99999999), boundedInt(f, st.max, tr.M("%s at the maximum level", st.label), 1, 99999999)
		add(lo)
		add(hi)
		if lo == nil && hi == nil && f.Get(st.min) != "" && f.Get(st.max) != "" {
			a, _ := strconv.Atoi(f.Get(st.min))
			b, _ := strconv.Atoi(f.Get(st.max))
			if b < a {
				errs = append(errs, FieldError{st.max, tr.M("%s: at the maximum level, at least that of level 1 (%s).", st.label, f.Get(st.min))})
			}
		}
	}
	// The experience curve: in unit_exp_pattern_mst, up to the maximum level.
	if pattern := f.Get("exp_type"); pattern != "" {
		if t, err := env.unitTable(expPatternTable); err == nil {
			top := 0
			for _, r := range t.rows {
				if r.Text(colExpPattern) == pattern {
					if n, err := strconv.Atoi(r.Text(colLevel)); err == nil && n > top {
						top = n
					}
				}
			}
			lv, lverr := strconv.Atoi(f.Get("max_level"))
			switch {
			case top == 0:
				errs = append(errs, FieldError{"exp_type", tr.M("The experience curve %s is not in unit_exp_pattern_mst.", pattern)})
			case lverr == nil && lv > top:
				errs = append(errs, FieldError{"max_level", tr.M("Maximum level: the curve %s stops at level %d (beyond, the server would not find the experience of the level).", pattern, top)})
			}
		}
	}
	if f.Get("rarity") == "8" && model != nil {
		if cats, links := modelSP(env, f.Get("template")); len(links) == 0 || len(cats) == 0 {
			errs = append(errs, FieldError{"rarity", tr.M("An Omni (rarity 8) has SP enhancements: the template unit %s has none; choose an Omni as template.", f.Get("template"))})
		}
	}
	for _, name := range []string{"name", "description", "fusion_line", "evolution_line", "summon_line"} {
		if strings.IndexFunc(f.Get(name), func(c rune) bool { return !unicode.IsPrint(c) }) >= 0 {
			errs = append(errs, FieldError{name, tr.N("No control character.")})
		}
	}
	for _, fr := range frameFields {
		if v := f.Get(fr.field); v != "" && forge.ImageFrameProblem(fr.col, v) != "" {
			errs = append(errs, FieldError{fr.field, tr.M("%s: %s, separated by commas; positive width and height.", fr.label, frameFormat(fr.col))})
		}
	}
	if v := f.Get("square"); v != "" {
		if _, ok := ParseSquare(v); !ok {
			errs = append(errs, FieldError{"square", tr.M("Square of the portrait and the thumbnail: x, y and side in pixels of the artwork, integers (the side from 1 to %d).", maxCropSide)})
		}
	}
	errs = append(errs, hitCheck(env, f)...)
	errs = append(errs, k.checkSkills(env, f)...)
	errs = append(errs, altCheck(f)...) // lot AA4
	if _, has := model[colExtDetail]; altIsOn(f) && model != nil && !has {
		errs = append(errs, FieldError{"alt_art", tr.M("The server's unit_mst has no alternate frame columns (%s): an alternate artwork cannot be published.", colExtDetail)})
	}
	return append(errs, k.checkEvolutions(env, f)...)
}

// CheckChange: a published unit stays an Omni, or does not become one (its SP enhancements
// learned by a player).
func (unitKind) CheckChange(_ *Env, f, published Form) []FieldError {
	var errs []FieldError
	if (f.Get("rarity") == "8") != (published.Get("rarity") == "8") {
		errs = append(errs, FieldError{"rarity", tr.M("A published unit keeps its Omni or non-Omni rarity (%s): a player may hold it, with its SP enhancements.", published.Get("rarity"))})
	}
	// Batch UN2: the published portrait and thumbnail are never replaced (the phone has kept
	// them): their choice, and the square that took them from the artwork, no longer change.
	if illusSource(f, "portrait") != illusSource(published, "portrait") {
		errs = append(errs, FieldError{"portrait", tr.N("The battle portrait is published: it is never replaced (the phone has kept it); \"generated\" or \"sent\" no longer changes.")})
	}
	if illusSource(f, "thumbnail") != illusSource(published, "thumbnail") {
		errs = append(errs, FieldError{"thumbnail", tr.N("The thumbnail is published: it is never replaced (the phone has kept it); \"generated\" or \"sent\" no longer changes.")})
	}
	generated := illusSource(published, "portrait") == SourceGenerated || illusSource(published, "thumbnail") == SourceGenerated
	if generated && published.Get("square") != "" && f.Get("square") != published.Get("square") {
		errs = append(errs, FieldError{"square", tr.M("The portrait and the thumbnail taken from this square are published: they are never replaced (the phone has kept them); the square no longer changes (%s). The squad crop, for its part, still changes.",
			published.Get("square"))})
	}
	return append(errs, altCheckChange(f, published)...) // lot AA4
}

// cropFields holds the framing fields (batch UN2), which the page sets in its editor.
var cropFields = []string{"portrait", "thumbnail", "square", "frame_squad"}

// illusSource returns where the portrait (field "portrait") or the thumbnail ("thumbnail") of a
// unit comes from: SourceGenerated, or SourceSent (empty: a draft from before batch UN2, its files
// uploaded).
func illusSource(f Form, field string) string {
	if f.Get(field) == SourceGenerated {
		return SourceGenerated
	}
	return SourceSent
}

// ---- the evolutions ----

// evoMaterial is an evolution material (kind 1: unit, 2: item).
type evoMaterial struct{ kind, id string }

// parseMaterials parses "10130, 10130, item:800"; why if it does not parse.
func parseMaterials(text string) ([]evoMaterial, i18n.Msg) {
	var out []evoMaterial
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		m := evoMaterial{kind: "1", id: part}
		if rest, ok := strings.CutPrefix(part, "item:"); ok {
			m = evoMaterial{kind: "2", id: strings.TrimSpace(rest)}
		}
		if n, err := strconv.ParseInt(m.id, 10, 32); err != nil || n <= 0 || strconv.FormatInt(n, 10) != m.id {
			return nil, tr.M("\"%s\" is neither the id of a unit nor \"item:<id>\".", part)
		}
		out = append(out, m)
	}
	if len(out) > 9 {
		return nil, tr.M("%d materials: nine at most.", len(out))
	}
	return out, i18n.Msg{}
}

// evoClaims returns the units whose evolution another workshop unit (other than self) already
// declares (its base).
func evoClaims(env *Env, self string) map[string]string {
	out := map[string]string{}
	for id, d := range env.workshopUnits() {
		if id == self {
			continue
		}
		if d.Form.Get("evo_to") != "" {
			out[id] = id
		}
		if base := d.Form.Get("evo_from"); base != "" {
			out[base] = id
		}
	}
	return out
}

func (unitKind) checkEvolutions(env *Env, f Form) []FieldError {
	var errs []FieldError
	self := f.Get("id")
	units, err := env.unitTable(unitTable)
	if err != nil {
		return nil // reported by Check
	}
	evo, err := env.unitTable(unitEvoTable)
	if err != nil {
		return []FieldError{{"evo_to", tr.M("unit_evo_mst cannot be read: %v", err)}}
	}
	claims := evoClaims(env, self)
	exists := func(id string) bool {
		_, inTable := units.row(id)
		_, inWorkshop := env.workshopUnits()[id]
		return inTable || inWorkshop
	}
	for _, side := range evoSides {
		other := f.Get(side.prefix)
		zel, karma, mats := f.Get(side.prefix+"_zel"), f.Get(side.prefix+"_karma"), f.Get(side.prefix+"_materials")
		if other == "" {
			if zel != "" || karma != "" || mats != "" {
				errs = append(errs, FieldError{side.prefix, tr.M("%s: name the unit, or empty its fields.", side.evo)})
			}
			continue
		}
		label := side.evo
		if n, err := strconv.ParseInt(other, 10, 32); err != nil || n <= 0 || strconv.FormatInt(n, 10) != other {
			errs = append(errs, FieldError{side.prefix, tr.M("%s: a unit id.", label)})
			continue
		}
		switch {
		case other == self:
			errs = append(errs, FieldError{side.prefix, tr.M("%s: a unit does not evolve into itself.", label)})
			continue
		case !exists(other):
			errs = append(errs, FieldError{side.prefix, tr.M("%s: the unit %s is neither in unit_mst, nor in a batch, nor in the workshop.", label, other)})
			continue
		case !env.clientKnowsUnit(other):
			errs = append(errs, FieldError{side.prefix, tr.M("%s: the client does not know the unit %s (neither its table, nor a batch, nor the workshop): an evolution to or from it would crash it.",
				label, other)})
			continue
		}
		base := self
		if side.label == "from" {
			base = other
			for _, r := range evo.rows {
				if r.Text(colUnitID) == other {
					errs = append(errs, FieldError{side.prefix, tr.M("%s: the unit %s already evolves (into %s): a game unit has only one evolution.",
						label, other, r.Text(colEvoTarget))})
					break
				}
			}
		}
		if by, ok := claims[base]; ok {
			errs = append(errs, FieldError{side.prefix, tr.M("%s: the evolution of the unit %s is already declared by the unit %s of the workshop.", label, base, by)})
		}
		for _, x := range []struct{ field, label string }{{"_zel", "zel"}, {"_karma", "karma"}} {
			add := boundedInt(f, side.prefix+x.field, tr.M("%s: %s", label, x.label), 0, 2147483647)
			if add != nil {
				errs = append(errs, *add)
			}
		}
		list, why := parseMaterials(mats)
		if !why.IsZero() {
			errs = append(errs, FieldError{side.prefix + "_materials", tr.M("%s: %s", label, why)})
			continue
		}
		for _, m := range list {
			if m.kind == "1" {
				if !exists(m.id) || !env.clientKnowsUnit(m.id) {
					errs = append(errs, FieldError{side.prefix + "_materials", tr.M("%s: the material %s is not a unit the client knows.", label, m.id)})
				}
				continue
			}
			if !env.itemExists(m.id) {
				errs = append(errs, FieldError{side.prefix + "_materials", tr.M("%s: the item %s is not in item_mst (nor in a batch, nor in the workshop).", label, m.id)})
				continue
			}
			if !env.clientKnowsItem(m.id) {
				errs = append(errs, FieldError{side.prefix + "_materials", tr.M("%s: the client does not know the item %s (fix E41).", label, m.id)})
			}
		}
	}
	return errs
}

// ---- the files ----

// unitFile is a file of a unit, by its id: the slot, its path, the template's one.
type unitFile struct {
	slot        string
	label       i18n.Msg
	typ         string
	path, model string
	group       i18n.Msg
}

// Groups of a unit's files in the page (batch UN1).
var (
	unitGroupCombat = tr.N("Battle animation")
	unitGroupIlls   = tr.N("Artworks")
)

// unitFiles returns the files of a unit with id id copied from template model: the sprite sheet,
// the frame layout, one animation per sequence of the template (the battle animation, which
// composes), then the artwork, the battle portrait and the thumbnail. Unknown template: the game's
// three sequences.
func unitFiles(env *Env, id, model string) []unitFile {
	seqs, names, why := modelAnimations(env, model)
	if !why.IsZero() {
		seqs, names = []string{"idle", "move", "atk"}, nil
	}
	modelCgg := ""
	if row, _ := unitModel(env, model); row != nil {
		modelCgg = row.Text(colUnitCgg)
	}
	img := func(slot string, label i18n.Msg, name string, group i18n.Msg) unitFile {
		return unitFile{slot, label, SlotPNG, "unit/img/" + name + id + ".png", pathIf(model, "unit/img/"+name, ".png"), group}
	}
	out := []unitFile{img("anime", tr.N("Sprite sheet"), "unit_anime_", unitGroupCombat),
		{"cgg", tr.N("Frame layout (CGG)"), SlotCGG, "unit/cgg/unit_cgg_" + id + ".csv", pathIf(modelCgg, "unit/cgg/"), unitGroupCombat}}
	for _, s := range seqs {
		out = append(out, unitFile{"cgs-" + s, tr.M("Animation: %s (CGS)", SeqLabel(s)), SlotCGS, "unit/cgs/unit_" + s + "_cgs_" + id + ".csv",
			pathIf(names[s], "unit/cgs/"), unitGroupCombat})
	}
	return append(out, img("ills-full", tr.N("Whole artwork"), "unit_ills_full_", unitGroupIlls),
		img("ills-battle", tr.N("Battle portrait"), "unit_ills_battle_", unitGroupIlls),
		img("ills-thum", tr.N("Thumbnail"), "unit_ills_thum_", unitGroupIlls))
}

// pathIf returns dir+name+ext, "" without a name.
func pathIf(name, dir string, ext ...string) string {
	if name == "" {
		return ""
	}
	return dir + name + strings.Join(ext, "")
}

func (unitKind) Slots(env *Env, f Form) []Slot {
	id := f.Get("id")
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return nil
	}
	var out []Slot
	for _, uf := range unitFiles(env, id, f.Get("template")) {
		sl := Slot{Name: uf.slot, Label: uf.label, Path: uf.path, Type: uf.typ, Required: true, Group: uf.group}
		if uf.slot == "anime" {
			sl.SafeSide = SafeSheetSide // batch UN3
		}
		// Batch UN2: the portrait and the thumbnail taken from the artwork (by default).
		if (uf.slot == "ills-battle" && f.Get("portrait") == SourceGenerated) || (uf.slot == "ills-thum" && f.Get("thumbnail") == SourceGenerated) {
			sl.Generated = true
		}
		if uf.model != "" && env.GameFile(uf.model) {
			sl.Model = uf.model
		}
		out = append(out, sl)
	}
	return append(out, altSlots(id, f, false)...) // lot AA4: a workshop unit has no "_100" thumbnail
}

// FormForFile: an uploaded artwork changes the frames: the template's if it is the template's own
// (same bytes), otherwise those of the rule of batch 109. Batch UN2: it also changes the portrait
// square and the squad crop, proposed on the face (for the template's artwork: the square of its
// own portrait, and its crop); an uploaded portrait or thumbnail replaces the ones taken from the
// artwork.
func (unitKind) FormForFile(env *Env, f Form, slot Slot, data []byte) Form {
	if strings.HasPrefix(slot.Name, "alt-") { // lot AA4: from the unit's own frames
		return altFormForFile(f, slot, data, formFrames(f))
	}
	switch slot.Name {
	case "ills-battle", "ills-thum":
		field := "portrait"
		if slot.Name == "ills-thum" {
			field = "thumbnail"
		}
		if f.Get(field) != SourceGenerated {
			return nil
		}
		out := f.Clone()
		out[field] = SourceSent
		return out
	case "ills-full":
	default:
		return nil
	}
	model, err := unitModel(env, f.Get("template"))
	if err != nil || model == nil {
		return nil
	}
	frames := map[string]string{}
	for _, fr := range frameFields {
		frames[fr.col] = model.Text(fr.col)
	}
	same := false
	if slot.Model != "" {
		if p, ok := env.s.gamePath(slot.Model); ok {
			if b, err := storage.ReadFile(p); err == nil && bytes.Equal(b, data) {
				same = true
			}
		}
	}
	if !same {
		computed, ok, err := illustrationFrames(data, frames)
		if err != nil || !ok {
			return nil
		}
		frames = computed
	}
	out := f.Clone()
	for _, fr := range frameFields {
		if v, ok := frames[fr.col]; ok && v != "" {
			out[fr.field] = v
		}
	}
	if img, err := decodeNRGBA(data); err == nil {
		if p, ok := proposeOn(img); ok {
			out["square"] = p.Square.SquareText()
			if !same {
				out["frame_squad"] = p.Band.BandText()
			}
		}
		if same {
			if bp, ok := env.s.gamePath("unit/img/unit_ills_battle_" + f.Get("template") + ".png"); ok {
				if bb, err := storage.ReadFile(bp); err == nil {
					if sq, ok := modelSquare(img, bb); ok {
						out["square"] = sq.SquareText()
					}
				}
			}
		}
	}
	if out.Equal(f) {
		return nil
	}
	return out
}

// GenerateFiles (batch UN2) returns the battle portrait (108 × 108) and the thumbnail (102 × 102,
// the element frame laid on it) taken from the unit's artwork by the form's square, for those
// that are "generated"; without a square, the one the rule proposes (kept in f). Nothing without
// an artwork of its own.
func (k unitKind) GenerateFiles(env *Env, f Form, data func(string) ([]byte, bool)) map[string][]byte {
	out := k.generateMain(env, f, data)
	// Lot AA4: the alternate portrait and thumbnail, from the alternate artwork.
	if alt := altGenerate(f, data, env.s.elementFrame(env, f.Get("element")), nil, false); len(alt) > 0 {
		if out == nil {
			out = map[string][]byte{}
		}
		maps.Copy(out, alt)
	}
	return out
}

// generateMain returns the ordinary portrait and thumbnail (GenerateFiles).
func (unitKind) generateMain(env *Env, f Form, data func(string) ([]byte, bool)) map[string][]byte {
	portrait, thumb := f.Get("portrait") == SourceGenerated, f.Get("thumbnail") == SourceGenerated
	if !portrait && !thumb {
		return nil
	}
	full, ok := data("ills-full")
	if !ok {
		return nil
	}
	img, err := decodeNRGBA(full)
	if err != nil {
		return nil
	}
	sq, ok := ParseSquare(f.Get("square"))
	if !ok {
		p, found := proposeOn(img)
		if !found {
			return nil
		}
		sq = p.Square
		f["square"] = sq.SquareText()
	}
	out := map[string][]byte{}
	if portrait {
		out["ills-battle"] = encodePNG(cropScaled(img, sq, PortraitSide))
	}
	if thumb {
		th := cropScaled(img, sq, ThumbSide)
		overFrame(th, env.s.elementFrame(env, f.Get("element")))
		out["ills-thum"] = encodePNG(th)
	}
	return out
}

// ---- the publication ----

// unitRow returns the form's unit_mst row: the template's, with the form's columns replaced, all
// as text.
func unitRow(model overlay.Row, f Form) map[string]string {
	out := map[string]string{}
	for col := range model {
		out[col] = model.Text(col)
	}
	id := f.Get("id")
	for _, c := range unitColumns {
		out[c.col] = f.Get(c.field)
	}
	out[colUnitID] = id
	out[colUnitCgg] = "unit_cgg_" + id + ".csv"
	for _, sp := range unitSkills {
		v := f.Get(sp.field)
		switch {
		case v == "":
			v = "0"
		case f.Get(sp.field+"_copy") == skillCopy:
			v = copyID(sp, id)
		}
		out[sp.col] = v
	}
	for _, fr := range frameFields {
		out[fr.col] = f.Get(fr.field)
	}
	setAltColumns(out, f) // lot AA4: the alternate frames, or none
	return out
}

// textRow returns a row (all columns as text), copy of r, with columns replaced.
func textRow(r overlay.Row, set map[string]string) map[string]string {
	out := map[string]string{}
	for col := range r {
		out[col] = r.Text(col)
	}
	maps.Copy(out, set)
	return out
}

// modelSP returns the template's SP enhancements: its categories and its links (rows of the
// tables of the next startup, in their order).
func modelSP(env *Env, model string) (cats, links []overlay.Row) {
	for _, x := range []struct {
		table string
		dst   *[]overlay.Row
	}{{unitFeCatTable, &cats}, {unitFeSkillTable, &links}} {
		t, err := env.unitTable(x.table)
		if err != nil {
			continue
		}
		for _, r := range t.rows {
			if r.Text(colUnitID) == model {
				*x.dst = append(*x.dst, r)
			}
		}
	}
	return cats, links
}

// archiveRecord returns the archive record of the row (X10; the rules of scripts/units_archive.py:
// Brave Burst and SBB empty for 0, after_image 1, cursor_disp_pos "0,0", the level 1 stats, the
// animation markers without line breaks).
func archiveRecord(row map[string]string) ([]byte, error) {
	u32 := func(col string) packets.U32Int {
		n, _ := strconv.ParseUint(row[col], 10, 32)
		return packets.U32Int(n)
	}
	i32 := func(col string) packets.I32Int {
		n, _ := strconv.ParseInt(row[col], 10, 32)
		return packets.I32Int(n)
	}
	skill := func(col string) string {
		if notZeroID(row[col]) {
			return row[col]
		}
		return ""
	}
	flat := func(s string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(s) }
	rec := packets.UnitRecord{ID: u32(colUnitID), Name: row[colUnitName], Rarity: u32(colUnitRarity), Element: u32(colUnitElement),
		BbID: skill("nj9Lw7mV"), SbbID: skill("iEFZ6H19"), EffectFrame: flat(row[colHitEffect]), DamageFrame: flat(row[colHits]),
		DropCheckCount: u32("n9h7p02P"), MoveSpeed: i32("J2hPXGo5"), AttackMoveType: i32("mv4o39Uz"), BackMoveType: i32("h2L1YI90"),
		AfterImage: 1, SkillMoveType: i32("XE7Yi5c3"), CursorDispPos: "0,0",
		Stats: []packets.UnitRecordStats{{Hp: u32("UZ1Bj7w2"), Atk: u32("i9Tn7kYr"), Def: u32("q78KoWsg"), Rec: u32("92ij6UGB")}}}
	return rec.MarshalJSON()
}

func (k unitKind) Contribute(env *Env, f Form, b *Build) error {
	id, model := f.Get("id"), f.Get("template")
	mrow, err := unitModel(env, model)
	if err != nil {
		return err
	}
	if mrow == nil {
		return errNoModel(tr.N("the unit"), model, "unit_mst")
	}
	add := func(table string, row map[string]string) error {
		raw, err := encodeRow(row)
		if err != nil {
			return err
		}
		b.ClientRows(table, raw)
		return nil
	}
	b.ClientUnit(id)
	row := unitRow(mrow, f)
	var other overlay.Row
	if f.Get(hitField) == hitOther {
		if other, err = unitModel(env, f.Get(hitUnitField)); err != nil {
			return err
		}
		if other == nil {
			return errNoModel(tr.N("the unit"), f.Get(hitUnitField), "unit_mst")
		}
	}
	if f.Get(hitField) != "" {
		row[colHitEffect] = hitEffect(mrow, other, f)
	}
	if err := add(unitTable, row); err != nil {
		return err
	}
	// The animations: the template's row, its files renamed after the id.
	cgs, err := env.unitTable(unitCgsTable)
	if err != nil {
		return err
	}
	crow, ok := cgs.row(model)
	if !ok {
		return tr.Errorf("the template unit %s has no unit_cgs_mst row", model)
	}
	var files []string
	for _, entry := range strings.Split(crow.Text(colCgsFiles), "|") {
		n, name, _ := strings.Cut(entry, ":")
		if m := cgsSeqRe.FindStringSubmatch(name); m != nil {
			name = "unit_" + m[1] + "_cgs_" + id + ".csv"
		}
		files = append(files, n+":"+name)
	}
	if err := add(unitCgsTable, textRow(crow, map[string]string{colUnitID: id, colCgsFiles: strings.Join(files, "|")})); err != nil {
		return err
	}
	// The texts: the template's row (or the table's shape), the form's texts.
	ct, err := env.unitTable(unitCommentTable)
	if err != nil {
		return err
	}
	com, ok := ct.row(model)
	set := map[string]string{colUnitID: id}
	if !ok && len(ct.rows) > 0 { // the table's shape, its texts emptied
		com = ct.rows[0]
		for col := range com {
			set[col] = ""
		}
		set[colUnitID] = id
	}
	if com == nil {
		return tr.Errorf("unit_comment_mst has no row")
	}
	for _, c := range commentColumns {
		set[c.col] = f.Get(c.field)
	}
	if err := add(unitCommentTable, textRow(com, set)); err != nil {
		return err
	}
	// The copied skills: the row of the chosen skill, id, texts and numbers changed.
	for _, sp := range unitSkills {
		src := f.Get(sp.field)
		if src == "" || f.Get(sp.field+"_copy") != skillCopy {
			continue
		}
		srow, level, ok, err := skillSource(env, sp, src)
		if err != nil {
			return err
		}
		if !ok {
			return tr.Errorf("%s: the skill %s has disappeared from %s", sp.label, src, sp.table)
		}
		cid := copyID(sp, id)
		set := map[string]string{sp.idCol: cid, sp.nameCol: f.Get(sp.field + "_name"), colDescription: f.Get(sp.field + "_description")}
		if !sp.burst {
			set[colParams] = f.Get(sp.params)
		}
		if err := add(sp.table, textRow(srow, set)); err != nil {
			return err
		}
		if sp.burst {
			if err := add(skillLevelTable, textRow(level, map[string]string{colSkillID: cid, colLevelInfo: f.Get(sp.params)})); err != nil {
				return err
			}
		}
	}
	// An Omni: the template's SP enhancements, attached to the unit.
	if f.Get("rarity") == "8" {
		cats, links := modelSP(env, model)
		for _, r := range cats {
			if err := add(unitFeCatTable, textRow(r, map[string]string{colUnitID: id})); err != nil {
				return err
			}
		}
		for _, r := range links {
			if err := add(unitFeSkillTable, textRow(r, map[string]string{colUnitID: id})); err != nil {
				return err
			}
		}
	}
	// The evolutions.
	if err := k.contributeEvolutions(env, f, mrow, add); err != nil {
		return err
	}
	rec, err := archiveRecord(row)
	if err != nil {
		return err
	}
	b.ClientArchive(rec)
	// Lot AA4: the Merit Shop offer of the alternate artwork.
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return tr.Errorf("invalid id %q", id)
	}
	return altContributeOffer(env, f, n, f.Get("name"), b)
}

// PlayerChange (lot AA4): turning off a published alternate artwork takes it from its holders.
func (unitKind) PlayerChange(_ *Env, f, published Form) *PlayerChange {
	return altPlayerChange(f.Get("id"), f, published)
}

// evoKindCols, evoMatCols are the nine material places of an evolution (kind, id).
var (
	evoKindCols = []string{"Xyt6rhx2", "0tna4Idu", "6GwnugW3", "hdF8ND2H", "nB7pFdR0", "IZUvR489", "bNRUuatB", "2BFgYLjg", "18Oz7z8k"}
	evoMatCols  = []string{"85X6JHQA", "wh3YRU08", "7MxucW2J", "j7fTS3ca", "Hb8yfmv7", "Voht18AP", "3g8brFoq", "agp4CKEV", "eKPWNoLn"}
)

// contributeEvolutions returns the form's unit_evo_mst rows, on the shape of an evolution of the
// template (or of the first one of the table); an empty material place: kind 1, id 0 (like the
// game's rows).
func (unitKind) contributeEvolutions(env *Env, f Form, model overlay.Row, add func(string, map[string]string) error) error {
	if f.Get("evo_to") == "" && f.Get("evo_from") == "" {
		return nil
	}
	evo, err := env.unitTable(unitEvoTable)
	if err != nil {
		return err
	}
	var tmpl overlay.Row
	for _, r := range evo.rows {
		if r.Text(colUnitID) == model.Text(colUnitID) || r.Text(colEvoTarget) == model.Text(colUnitID) {
			tmpl = r
			break
		}
	}
	if tmpl == nil && len(evo.rows) > 0 {
		tmpl = evo.rows[0]
	}
	if tmpl == nil {
		return tr.Errorf("unit_evo_mst has no row")
	}
	id := f.Get("id")
	for _, side := range evoSides {
		other := f.Get(side.prefix)
		if other == "" {
			continue
		}
		base, target := id, other
		if side.label == "from" {
			base, target = other, id
		}
		zel, karma := f.Get(side.prefix+"_zel"), f.Get(side.prefix+"_karma")
		if zel == "" {
			zel = "0"
		}
		if karma == "" {
			karma = "0"
		}
		set := map[string]string{colUnitID: base, colEvoTarget: target, "Rs7bCE3t": zel, "HTVh8a65": karma}
		mats, _ := parseMaterials(f.Get(side.prefix + "_materials"))
		for i := range evoKindCols {
			set[evoKindCols[i]], set[evoMatCols[i]] = "1", "0"
			if i < len(mats) {
				set[evoKindCols[i]], set[evoMatCols[i]] = mats[i].kind, mats[i].id
			}
		}
		if err := add(unitEvoTable, textRow(tmpl, set)); err != nil {
			return err
		}
	}
	return nil
}

// Used returns the server's unit_mst (image, override, imported batches), the client's unit table,
// the units of the batches, and the ids for which a unit file already exists in the content
// (layers included: the phone may have kept it).
func (unitKind) Used(env *Env) (map[int64]bool, error) {
	if env.usedUnits != nil {
		return env.usedUnits, nil
	}
	t, err := env.unitTable(unitTable)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	add := func(id string) {
		if n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64); err == nil {
			out[n] = true
		}
	}
	for _, r := range t.rows {
		add(r.Text(colUnitID))
	}
	for id := range env.clientTableKeys(unitTable) {
		add(id)
	}
	for id := range env.batchRows().units {
		add(id)
	}
	workshop := env.workshopUnits()
	for n := range env.s.unitFileIDs() {
		if _, mine := workshop[itoa(n)]; !mine { // its published files are in the content index
			out[n] = true
		}
	}
	env.usedUnits = out
	return out, nil
}

// unitFileIDs returns the ids of the unit range for which one of the eight unit files exists in
// the content (name index, built at startup: read once).
func (s *Service) unitFileIDs() map[int64]bool {
	s.unitFilesOnce.Do(func() {
		s.unitFiles = map[int64]bool{}
		has := s.cfg.GameHasName
		if has == nil {
			return
		}
		names := [][2]string{{"unit_anime_", ".png"}, {"unit_ills_full_", ".png"}, {"unit_ills_battle_", ".png"}, {"unit_ills_thum_", ".png"},
			{"unit_cgg_", ".csv"}, {"unit_idle_cgs_", ".csv"}, {"unit_move_cgs_", ".csv"}, {"unit_atk_cgs_", ".csv"}}
		for n := int64(unitLo); n <= unitHi; n++ {
			id := itoa(n)
			for _, nm := range names {
				if has(nm[0] + id + nm[1]) {
					s.unitFiles[n] = true
					break
				}
			}
		}
	})
	return s.unitFiles
}
