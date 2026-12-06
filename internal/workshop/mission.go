package workshop

// The "mission" kind (batch AT7b): a Vortex mission, a mission_mst row copied from a template
// mission, in a Vortex dungeon of the game or of the workshop; the admin changes the name and
// the description (in clear), the difficulty, the energy, the gains (EXP, zel, karma),
// "Continue", the first-clear rewards, the prerequisites and the music. The rest (rates, Mimic
// chests, fight groups, scenarios…) is the template's.
//
// Its fight (combat.go): a copy of the template's (hand-made, otherwise the archive one, chest
// weights reduced to the cap), which the wave editor (AT7a) modifies in the draft. Published
// with the mission in server/missions/<id>.json; 69vnphig (the number of fights) is taken from
// it.
//
// Published by merge by key into server/mst/mission_mst.json, and to the client through X20
// (server/client_places.json: F_MISSION_MST, about 3.5 MB per player and per version).

import (
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// Range of the workshop missions: 970000 to 979899; those of a workshop dungeon d are d to
// d + 9 (the game's rule: 100660 → 100660, 100661, 100662).
const missionLo, missionHi = 970000, 979899

// missionModelDefault is the template mission offered (Guardians of Lore Lv. 3, proof of AT6).
const missionModelDefault = "100660"

// Columns of mission_mst that the form fills.
const (
	colMissionName   = "0iAIR2LP"
	colDifficulty    = "24biyLHp"
	colBattles       = "69vnphig"
	colEnergy        = "A8DEK5ob"
	colMissionExp    = "d96tuT2E"
	colMissionZel    = "Rs7bCE3t"
	colMissionKarma  = "HTVh8a65"
	colFirstRewards  = "SiYs27Cj"
	colBattleMusic   = "3sRN9BPS"
	colBossMusic     = "nDf28LtU"
	colContinue      = "HeA4I2dN"
	colFixedParty    = "1e6jxQzf"
	soundDir         = "sound/"
	maxMissionReward = 100_000_000 // MissionEnd adds zel and karma as u32 (the fight loader)
)

// missionColumns lists the simple fields and their column.
var missionColumns = []struct{ field, col string }{
	{"name", colMissionName}, {"description", colPlaceDesc}, {"difficulty", colDifficulty}, {"energy", colEnergy},
	{"exp", colMissionExp}, {"zel", colMissionZel}, {"karma", colMissionKarma}, {"continue", colContinue},
	{"rewards", colFirstRewards}, {"prerequisite", colRequires}, {"music", colBattleMusic}, {"boss_music", colBossMusic},
}

type missionKind struct{}

func (missionKind) Info() KindInfo {
	return KindInfo{ID: missionKindID, Label: tr.N("Vortex mission"), Plural: tr.N("Vortex missions"), Icon: "map-pin", Lo: missionLo, Hi: missionHi,
		Noun: tr.N("Vortex mission##noun"), ModelField: "template", Feminine: true, ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 970000 to 979899; in a workshop dungeon, the id of the dungeon plus 0 to 9 (970000 → 970000 to 970009). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template mission"), Type: FieldPick, Pick: "missions", Max: 10, Required: true,
				Hint: tr.N("Its battle is copied (hand-made, otherwise the archive's); its columns the form does not show (rates, Mimic chests, scenarios…) stay its own. No mission with an imposed squad.")},
			{Name: "dungeon", Label: tr.N("Dungeon"), Type: FieldPick, Pick: "dungeons:99", Max: 10, Required: true,
				Hint: tr.N("A Vortex dungeon of the game or of the workshop; the mission takes its area and its land. Fixed once published.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 100, Required: true, Hint: tr.N("In plain text, shown by the client (dungeon screen, victory).")},
			{Name: "description", Label: tr.N("Description"), Type: FieldLong, Max: 400, Hint: tr.N("In plain text; a single line.")},
			{Name: "difficulty", Label: tr.N("Difficulty"), Type: FieldInt, Max: 2, Required: true, Hint: tr.N("From 0 to 10 (1 for most missions).")},
			{Name: "energy", Label: tr.N("Energy"), Type: FieldInt, Max: 4, Required: true,
				Hint: tr.N("From 0 to 9999; its battle takes the same (the quest screen reads one, MissionStart charges the other).")},
			{Name: "exp", Label: tr.N("EXP"), Type: FieldInt, Max: 9, Required: true, Hint: tr.N("From 0 to 100,000,000; also in its battle.")},
			{Name: "zel", Label: tr.N("Zel"), Type: FieldInt, Max: 9, Required: true, Hint: tr.N("From 0 to 100,000,000; also in its battle.")},
			{Name: "karma", Label: tr.N("Karma"), Type: FieldInt, Max: 9, Required: true, Hint: tr.N("From 0 to 100,000,000; also in its battle.")},
			{Name: "continue", Label: tr.N("\"Continue\""), Type: FieldChoice, Max: 1, Required: true,
				Options: []Option{{"1", tr.N("Allowed (gems to revive)")}, {"0", tr.N("Forbidden")}}},
			{Name: "rewards", Label: tr.N("First-clear rewards"), Type: FieldText, Max: 400,
				Hint: tr.N("\"type:id:quantity:0:0\" separated by commas (8:0:1:0:0: one gem; 4:20201:2:0:0: two items); empty: none. An item or a unit the client does not know is rejected (E41, E24).")},
			{Name: "prerequisite", Label: tr.N("Prerequisites"), Type: FieldText, Max: 200,
				Hint: tr.N("0 or empty: none; otherwise mission ids separated by commas (a single one is enough in the Vortex).")},
			{Name: "music", Label: tr.N("Battle music"), Type: FieldText, Max: 100,
				Hint: tr.N("A file of content/sound/ (bf015_map_wilds.mp3…); empty: none.")},
			{Name: "boss_music", Label: tr.N("Boss music"), Type: FieldText, Max: 100, Hint: tr.N("A file of content/sound/ (bf006_btl_boss.mp3…).")},
			{Name: "battle", Label: tr.N("Battle"), Type: FieldLong, Max: 1 << 20, Hidden: true,
				Hint: tr.N("The battle of the wave editor, in JSON; empty: the copy of the template's battle. \"template\" goes back to it.")},
		},
		Help: tr.N("mission_mst and its battle (server/missions/<id>.json): published to the client by X20 (server/client_places.json: F_MISSION_MST downloaded again by each player, about 3.5 MB). Playable at the restart that follows its publication.")}
}

// missionModel returns the row of the template mission (nil: missing).
func missionModel(env *Env, model string) (overlay.Row, error) {
	t, err := env.missionRows()
	if err != nil {
		return nil, err
	}
	return t[model], nil
}

// missionRows returns mission_mst of the next startup, by id (read once).
func (e *Env) missionRows() (map[string]overlay.Row, error) {
	if e.missions != nil {
		return e.missions, nil
	}
	t, err := e.Table(missionTable, colMissionID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]overlay.Row, len(t.Rows))
	for _, r := range t.Rows {
		if id := r.Text(colMissionID); out[id] == nil {
			out[id] = r
		}
	}
	e.missions = out
	return out, nil
}

func (k missionKind) New(env *Env, model string) (Form, error) {
	rows, err := env.missionRows()
	if err != nil {
		return nil, err
	}
	if model == "" {
		model = missionModelDefault
		if rows[model] == nil {
			model = ""
		}
	}
	f := Form{"template": model, "battle": ""}
	if r := rows[model]; r != nil {
		for _, c := range missionColumns {
			f[c.field] = r.Text(c.col)
		}
		f["dungeon"] = r.Text(colDungeonID)
		f["name"], f["description"] = clearText(f["name"]), clearText(f["description"])
	}
	return f, nil
}

// Seed sets the dungeon given by the page ("New mission in this dungeon").
func (missionKind) Seed(_ *Env, f Form, preset Form) {
	if d := strings.TrimSpace(preset.Get("dungeon")); d != "" {
		f["dungeon"] = d
	}
}

// workshopDungeonID reports whether dungeon d is a workshop dungeon (a draft, or an id of its
// range). Its missions then take d to d + 9.
func (e *Env) workshopDungeonID(d string) (int64, bool) {
	n, ok := placeID(d)
	if !ok {
		return 0, false
	}
	if _, draft := e.placeDrafts(dungeonKindID)[d]; draft || n >= dungeonLo && n <= dungeonHi {
		return n, true
	}
	return 0, false
}

// SuggestID returns, in a workshop dungeon, the first of its ten ids that is free; otherwise,
// the first free id of the range outside the blocks of the workshop dungeons.
func (missionKind) SuggestID(env *Env, f Form, free func(int64) bool) (int64, bool) {
	if d, ok := env.workshopDungeonID(f.Get("dungeon")); ok {
		for n := d; n < d+10; n++ {
			if free(n) {
				return n, true
			}
		}
		return 0, false
	}
	blocks := map[int64]bool{}
	for id := range env.placeDrafts(dungeonKindID) {
		if n, ok := placeID(id); ok {
			blocks[n-n%10] = true
		}
	}
	if g, err := env.geography(); err == nil {
		for id := range g.dByID {
			if n, ok := placeID(id); ok && n >= missionLo && n <= missionHi {
				blocks[n-n%10] = true
			}
		}
	}
	for n := int64(missionLo); n <= missionHi; n++ {
		if !blocks[n-n%10] && free(n) {
			return n, true
		}
	}
	return 0, false
}

// Requires returns the workshop dungeon of the mission.
func (missionKind) Requires(env *Env, f Form) []Ref {
	if _, ok := env.placeDrafts(dungeonKindID)[f.Get("dungeon")]; ok {
		return []Ref{{dungeonKindID, f.Get("dungeon")}}
	}
	return nil
}

// PrepareForm keeps the fight from one save to the next (the page does not send it); "template"
// goes back to the copy of the template's fight.
func (missionKind) PrepareForm(_ *Env, f, prev Form) {
	switch f.Get("battle") {
	case "":
		if prev != nil {
			f["battle"] = prev.Get("battle")
		}
	case "template", "modele": // "modele": a page served before 2026-12-06
		f["battle"] = ""
	}
}

func (k missionKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	model, err := missionModel(env, f.Get("template"))
	if err != nil {
		return []FieldError{{"template", tr.M("mission_mst cannot be read: %v", err)}}
	}
	switch {
	case f.Get("template") != "" && model == nil:
		errs = append(errs, FieldError{"template", tr.M("The template mission %s is not in mission_mst.", f.Get("template"))})
	case model != nil && strings.Contains(model.Text(colFixedParty), ":"):
		errs = append(errs, FieldError{"template", tr.M("The template mission %s imposes a squad (1e6jxQzf): the workshop does not copy it yet; choose a mission without an imposed squad.", f.Get("template"))})
	}
	// The dungeon: from the Vortex, of the game or of the workshop; the mission id in its block.
	if dg := f.Get("dungeon"); dg != "" {
		_, land, workshop, ok := env.dungeonPlace(dg)
		g, gerr := env.geography()
		switch {
		case !ok:
			errs = append(errs, FieldError{"dungeon", tr.M("The dungeon %s is neither in dungeon_mst nor a dungeon of the workshop.", dg)})
		case !workshop && gerr == nil && !g.vortexDungeon(dg):
			errs = append(errs, FieldError{"dungeon", tr.M("The dungeon %s is not a Vortex dungeon (land %s): a new mission would not be allowed there.", dg, land)})
		}
		if d, inWorkshop := env.workshopDungeonID(dg); inWorkshop {
			if n, ok := placeID(f.Get("id")); ok && (n < d || n > d+9) {
				errs = append(errs, FieldError{"id", tr.M("The id of a mission of the dungeon %s ranges from %s to %s.", dg, itoa(d), itoa(d+9))})
			}
		}
	}
	for _, name := range []string{"name", "description"} {
		if why := placeTextProblem(f.Get(name)); !why.IsZero() {
			errs = append(errs, FieldError{name, why})
		}
		for _, c := range f.Get(name) {
			if !unicode.IsPrint(c) {
				errs = append(errs, FieldError{name, tr.N("No control character.")})
				break
			}
		}
	}
	for _, fe := range []*FieldError{boundedInt(f, "difficulty", tr.N("The difficulty"), 0, 10), boundedInt(f, "energy", tr.N("The energy"), 0, 9999),
		boundedInt(f, "exp", tr.N("The EXP"), 0, maxMissionReward), boundedInt(f, "zel", tr.N("The zel"), 0, maxMissionReward),
		boundedInt(f, "karma", tr.N("The karma"), 0, maxMissionReward)} {
		if fe != nil {
			errs = append(errs, *fe)
		}
	}
	errs = append(errs, checkRewards(env, f.Get("rewards"))...)
	errs = append(errs, k.checkRequires(env, f)...)
	for _, name := range []string{"music", "boss_music"} {
		v := f.Get(name)
		if v == "" {
			continue
		}
		if why := fileNameProblem(v, ".mp3"); !why.IsZero() {
			errs = append(errs, FieldError{name, why})
		} else if !env.GameFile(soundDir + v) {
			errs = append(errs, FieldError{name, tr.M("content/sound/%s is not a game file.", v)})
		}
	}
	if c := f.Get("battle"); c != "" {
		if _, why := parseFight(c); !why.IsZero() {
			errs = append(errs, FieldError{"battle", tr.M("The saved battle cannot be read (%s): start again from the template's battle in the wave editor.", why)})
		}
	}
	return errs
}

// checkRewards checks the list of first-clear rewards: the shape the forge reads
// (RewardListError), an item (types 4, 5, 7) or a unit (type 6) that exists and that the client
// knows (E41, E24: otherwise its game would crash when opening the Presents box).
func checkRewards(env *Env, text string) []FieldError {
	if text == "" {
		return nil
	}
	if why, bad := forge.RewardListError(text, false); bad {
		return []FieldError{{"rewards", tr.M("The rewards: %s (in English, the forge's rule).", why)}}
	}
	for _, entry := range strings.Split(text, ",") {
		parts := strings.Split(entry, ":")
		id := parts[1]
		switch parts[0] {
		case "4", "5", "7":
			switch {
			case !env.itemExists(id):
				return []FieldError{{"rewards", tr.M("Reward \"%s\": the item %s is not in item_mst.", entry, id)}}
			case !env.clientKnowsItem(id):
				return []FieldError{{"rewards", tr.M("Reward \"%s\": item %s unknown to the client (E41): it would crash when opening the Presents box; publish it first.", entry, id)}}
			}
		case "6":
			t, err := env.unitTable(unitTable)
			if err == nil {
				if _, ok := t.row(id); !ok && env.workshopUnits()[id] == nil {
					return []FieldError{{"rewards", tr.M("Reward \"%s\": the unit %s is not in unit_mst.", entry, id)}}
				}
			}
			if !env.clientKnowsUnit(id) {
				return []FieldError{{"rewards", tr.M("Reward \"%s\": unit %s unknown to the client (E24): publish it first.", entry, id)}}
			}
		}
	}
	return nil
}

// checkRequires checks the prerequisites, missions of mission_mst or of the workshop.
func (missionKind) checkRequires(env *Env, f Form) []FieldError {
	v := f.Get("prerequisite")
	if v == "" || v == "0" {
		return nil
	}
	rows, err := env.missionRows()
	if err != nil {
		return []FieldError{{"prerequisite", tr.M("mission_mst cannot be read: %v", err)}}
	}
	missions := env.placeDrafts(missionKindID)
	seen := map[string]bool{}
	for _, id := range strings.Split(v, ",") {
		if _, ok := placeID(id); !ok || id == "0" {
			return []FieldError{{"prerequisite", tr.N("The prerequisites are mission ids separated by commas, without spaces (0 or empty: none).")}}
		}
		switch {
		case id == f.Get("id"):
			return []FieldError{{"prerequisite", tr.N("A mission does not require itself.")}}
		case seen[id]:
			return []FieldError{{"prerequisite", tr.M("The mission %s is given twice.", id)}}
		case rows[id] == nil && missions[id] == nil:
			return []FieldError{{"prerequisite", tr.M("The mission %s is neither in mission_mst nor a mission of the workshop.", id)}}
		}
		seen[id] = true
	}
	return nil
}

// CheckChange checks that a published mission keeps its dungeon.
func (missionKind) CheckChange(_ *Env, f, published Form) []FieldError {
	if f.Get("dungeon") != published.Get("dungeon") {
		return []FieldError{{"dungeon", tr.M("A published mission keeps its dungeon (%s).", published.Get("dungeon"))}}
	}
	return nil
}

// Slots returns no file (the music and the images are those of the game or of its dungeon).
func (missionKind) Slots(*Env, Form) []Slot { return nil }

func (k missionKind) Contribute(env *Env, f Form, b *Build) error {
	model, err := missionModel(env, f.Get("template"))
	if err != nil {
		return err
	}
	if model == nil {
		return errNoModel(tr.N("the mission"), f.Get("template"), "mission_mst")
	}
	zone, land, _, ok := env.dungeonPlace(f.Get("dungeon"))
	if !ok {
		return errNoModel(tr.N("the dungeon"), f.Get("dungeon"), tr.N("dungeon_mst nor in the workshop"))
	}
	rec, _, err := env.missionFight(f)
	if err != nil {
		return err
	}
	content, err := encodeFight(&rec)
	if err != nil {
		return err
	}
	id := f.Get("id")
	row := allTextRow(model)
	for _, c := range missionColumns {
		row[c.col] = f.Get(c.field)
	}
	for _, s := range []struct{ col, value string }{{colMissionID, id}, {colDungeonID, f.Get("dungeon")}, {colAreaID, zone},
		{colLandID, land}, {colBattles, strconv.Itoa(len(rec.Stages))}} {
		row[s.col] = s.value
	}
	b.UpsertRow(missionTable, colMissionID, row)
	b.ClientMission(id)
	b.MissionFight(id, content)
	return nil
}

// missionTaken returns the mission ids taken (mission_mst of the next startup, F_MISSION_MST of
// the client, drafts).
func missionTaken(env *Env) map[int64]bool {
	out, _ := missionKind{}.Used(env)
	if out == nil {
		out = map[int64]bool{}
	}
	for id := range env.placeDrafts(missionKindID) {
		if n, ok := placeID(id); ok {
			out[n] = true
		}
	}
	return out
}

// Used returns mission_mst of the next startup and F_MISSION_MST of the client.
func (missionKind) Used(env *Env) (map[int64]bool, error) {
	rows, err := env.missionRows()
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	add := func(id string) {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out[n] = true
		}
	}
	for id := range rows {
		add(id)
	}
	for id := range env.clientTableKeys(missionTable) {
		add(id)
	}
	return out, nil
}
