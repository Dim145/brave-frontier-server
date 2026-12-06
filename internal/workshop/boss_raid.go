package workshop

// The "raid_boss" kind (batch AT8b): a raid boss copied from a game boss (or a workshop one):
// its raid_boss_mst row (name, escape HP; its delays and its music stay the template's) and
// its parts (raid_boss_parts_mst: the template's sprites) under NEW monster ids, B × 100 +
// p (p: the rank of the part, from 1 to 8). Proof P2b showed it: the client names a part
// by its monster id (dictionary MST_MONSTERS_<id>_NAME); a part that keeps the template's
// monster is named like it, a new part takes the name sent by the server.
//
// Its fight numbers (HP, ATK, DEF, AI, actions, element; skills and resistances
// copied) and its drops are written into server/raids.json (X8): starting from the
// template boss's description in raids.json if it has one, otherwise from the code's values
// (InitialBossParts, partMonster); the form shows those of the body. A workshop boss is
// described only in the entry of a workshop quest that places it (the raids.json reader
// requires it): on its own, it has only the code's values. Published to the client by X21
// (server/client_raids.json: F_RAID_BOSS_MST and F_RAID_BOSS_PARTS_MST).

import (
	"encoding/json"
	"slices"
	"strconv"

	"bfserver/internal/overlay"
)

// Range of the workshop bosses: 890000 to 898990, in steps of 10 (899000 to 899990 are kept
// for tests, proof of AT8b); the game's bosses go up to 800514.
const bossRaidLo, bossRaidHi = 890000, 898990

// bossRaidModelDefault is the suggested template boss (Edelma, the Fire Eater boss).
const bossRaidModelDefault = "10000"

// The code's design numbers for a boss without a description (internal/gme/raid
// raid_battles.go: kBossHpPerRc, kBossAtkBase, kBossAtkPerRc, kBossDefPerRc, kBossAiID).
const (
	codeBossHpPerRc  = 40000
	codeBossAtkBase  = 300
	codeBossAtkPerRc = 150
	codeBossDefPerRc = 80
	codeBossAiID     = 1
	maxBossParts     = 8
)

var raidElements = []Option{{"1", tr.N("Fire")}, {"2", tr.N("Water")}, {"3", tr.N("Earth")}, {"4", tr.N("Thunder")}, {"5", tr.N("Light")}, {"6", tr.N("Dark")}}

type bossRaidKind struct{}

func (bossRaidKind) Info() KindInfo {
	return KindInfo{ID: bossRaidKindID, Label: tr.N("Raid boss"), Plural: tr.N("Raid bosses"), Noun: tr.N("raid boss"), Icon: "shield-alert", Lo: bossRaidLo, Hi: bossRaidHi,
		ModelField: "template", ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 890000 to 898990, in steps of 10 (899000 to 899990 are kept for tests); its parts take the monsters id × 100 + 1, + 2… A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template boss"), Type: FieldPick, Pick: "raid_bosses", Max: 10, Required: true,
				Hint: tr.N("A raid boss: its sprites, its delays, its music, its skills and its resistances stay its own. Fixed once published.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: kMaxRaidName, Required: true,
				Hint: tr.N("In plain text: the quest sheet, the field and the battle show it (64 bytes at most).")},
			{Name: "flee", Label: tr.N("Escape HP (%)"), Type: FieldInt, Max: 3, Required: true,
				Hint: tr.N("From 0 to 100: under this percentage of HP, the boss flees to its rest point.")},
			{Name: "element", Label: tr.N("Body element"), Type: FieldChoice, Max: 1, Required: true, Options: raidElements},
			{Name: "hp", Label: tr.N("Body HP"), Type: FieldInt, Max: 10, Required: true, Hint: tr.N("From 1 to 2,147,483,647 (the client reads them as int32).")},
			{Name: "atk", Label: tr.N("Body ATK"), Type: FieldInt, Max: 10, Required: true},
			{Name: "def", Label: tr.N("Body DEF"), Type: FieldInt, Max: 10, Required: true},
			{Name: "ai", Label: tr.N("Body AI"), Type: FieldInt, Max: 10, Required: true,
				Hint: tr.N("An id of the AI archive (ai.json); 1: \"Attack random\", the one of the code.")},
			{Name: "act_min", Label: tr.N("Actions at least"), Type: FieldInt, Max: 2, Required: true},
			{Name: "act_max", Label: tr.N("Actions at most"), Type: FieldInt, Max: 2, Required: true},
			{Name: "parts", Label: tr.N("Parts"), Type: FieldLong, Max: 1 << 18, Hidden: true,
				Hint: tr.N("The figures of all the parts (raids.json), in JSON, started from the template; those of the body come from the fields above.")},
			{Name: "drops", Label: tr.N("Loot"), Type: FieldLong, Max: 1 << 16, Hidden: true,
				Hint: tr.N("The loot of the parts (raids.json), in JSON, copied from the template; empty: none.")},
		},
		Help: tr.N("raid_boss_mst and raid_boss_parts_mst, its figures and its loot in raids.json (X8): published to the client by X21 (server/client_raids.json: F_RAID_BOSS_MST and F_RAID_BOSS_PARTS_MST). It appears in a workshop raid quest that places it, which also carries its battle figures.")}
}

// bossRaidParts returns the parts of the boss model, in z_order order (then table order).
func bossRaidParts(env *Env, model string) ([]overlay.Row, error) {
	t, err := env.TableCols(raidPartsTable, raidPartCols)
	if err != nil {
		return nil, err
	}
	rows := raidRowsOf(t, colRaidBoss, model)
	return numericOrder(rows, colRaidZOrder), nil
}

// bossModelNumbers returns the numbers of the parts of the boss model (by monster, in part
// order) and its drops: its description in raids.json, otherwise the code's values at the
// class of the first quest that places it.
func bossModelNumbers(env *Env, model string, boss overlay.Row, parts []overlay.Row) ([]overlay.RaidsMonsterDoc, *overlay.RaidsDropsDoc) {
	n, _ := strconv.ParseInt(model, 10, 32)
	described := map[uint32]overlay.RaidsMonsterDoc{}
	var drops *overlay.RaidsDropsDoc
	if f := env.raidsFile(); f != nil {
		for _, q := range f.Quests() {
			if !slices.Contains(q.Bosses, int32(n)) {
				continue
			}
			if doc, ok, err := f.Quest(q.MissionID); ok && err == nil {
				if b := doc.Boss(int32(n)); b != nil {
					for _, p := range b.Parts {
						described[p.ID] = p
					}
				}
			}
			break
		}
		if d, ok, err := f.Drops(int32(n)); ok && err == nil {
			drops = &d
		}
	}
	rc := int64(1)
	if placements, err := env.raidTable(raidPlacementTable, colRaidPlacement); err == nil {
		if quests, err := env.raidTable(raidMissionTable, colRaidQuest); err == nil {
			for _, pl := range raidRowsOf(placements, colRaidBoss, model) {
				if q := raidRow(quests, pl.Text(colRaidQuest)); q != nil {
					if c, err := strconv.ParseInt(q.Text(colRaidClass), 10, 64); err == nil {
						rc = min(max(c, 1), 7)
					}
					break
				}
			}
		}
	}
	name := clipRaidName(boss.Text(colRaidBossName))
	if name == "" {
		name = model
	}
	var out []overlay.RaidsMonsterDoc
	for _, p := range parts {
		id, _ := strconv.ParseUint(p.Text(colRaidMonster), 10, 32)
		if d, ok := described[uint32(id)]; ok {
			out = append(out, d)
			continue
		}
		hp := uint32(codeBossHpPerRc * rc)
		if p.Text(colRaidBody) != "1" {
			hp /= 3
		}
		out = append(out, overlay.RaidsMonsterDoc{ID: uint32(id), Name: name, Element: 1, Hp: max(hp, 1),
			Atk: uint32(codeBossAtkBase + codeBossAtkPerRc*rc), Def: uint32(codeBossDefPerRc * rc), AiID: codeBossAiID, ActMin: 1, ActMax: 2})
	}
	return out, drops
}

// bossBody returns the rank of the body among the parts (−1: none).
func bossBody(parts []overlay.Row) int {
	return slices.IndexFunc(parts, func(r overlay.Row) bool { return r.Text(colRaidBody) == "1" })
}

// fillBossNumbers fills the body fields, the parts and the drops of the form, from the
// template.
func fillBossNumbers(env *Env, f Form) {
	model := f.Get("template")
	t, err := env.raidTable(raidBossTable, colRaidBoss)
	if err != nil {
		return
	}
	boss := raidRow(t, model)
	parts, err := bossRaidParts(env, model)
	if boss == nil || err != nil {
		return
	}
	numbers, drops := bossModelNumbers(env, model, boss, parts)
	f["parts"], f["drops"] = jsonText(numbers), ""
	if drops != nil {
		f["drops"] = jsonText(drops)
	}
	if i := bossBody(parts); i >= 0 && i < len(numbers) {
		b := numbers[i]
		f["element"], f["hp"], f["atk"], f["def"] = strconv.Itoa(int(max(b.Element, 1))), strconv.Itoa(int(b.Hp)), strconv.Itoa(int(b.Atk)), strconv.Itoa(int(b.Def))
		f["ai"], f["act_min"], f["act_max"] = strconv.Itoa(int(b.AiID)), strconv.Itoa(int(b.ActMin)), strconv.Itoa(int(b.ActMax))
	}
}

func (k bossRaidKind) New(env *Env, model string) (Form, error) {
	if model == "" {
		model = bossRaidModelDefault
	}
	f := Form{"template": model, "parts": "", "drops": ""}
	t, err := env.raidTable(raidBossTable, colRaidBoss)
	if err != nil {
		return nil, err
	}
	if r := raidRow(t, model); r != nil {
		f["name"], f["flee"] = r.Text(colRaidBossName), r.Text(colRaidEscape)
		fillBossNumbers(env, f)
	}
	return f, nil
}

// SuggestID returns the first free id in steps of 10.
func (bossRaidKind) SuggestID(_ *Env, _ Form, free func(int64) bool) (int64, bool) {
	for n := int64(bossRaidLo); n <= bossRaidHi; n += 10 {
		if free(n) {
			return n, true
		}
	}
	return 0, false
}

// PrepareForm: the parts and the drops are kept from one save to the next (the page does
// not send them); another template takes them from itself.
func (bossRaidKind) PrepareForm(env *Env, f, prev Form) {
	if prev != nil && f.Get("template") != prev.Get("template") {
		fillBossNumbers(env, f)
		return
	}
	for _, name := range []string{"parts", "drops"} {
		if f.Get(name) == "" && prev != nil {
			f[name] = prev.Get(name)
		}
	}
	if f.Get("parts") == "" {
		keep := Form{"element": f["element"], "hp": f["hp"], "atk": f["atk"], "def": f["def"], "ai": f["ai"], "act_min": f["act_min"], "act_max": f["act_max"]}
		fillBossNumbers(env, f)
		for name, v := range keep {
			if v != "" {
				f[name] = v
			}
		}
	}
}

// bossParts returns the numbers of the form's parts (nil: unreadable).
func bossParts(f Form) ([]overlay.RaidsMonsterDoc, error) {
	var out []overlay.RaidsMonsterDoc
	if f.Get("parts") == "" {
		return nil, nil
	}
	err := json.Unmarshal([]byte(f.Get("parts")), &out)
	return out, err
}

func (k bossRaidKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	if n, ok := placeID(f.Get("id")); ok && n%10 != 0 {
		errs = append(errs, FieldError{"id", tr.N("The id of a boss goes in steps of 10 (890000, 890010…).")})
	}
	t, err := env.raidTable(raidBossTable, colRaidBoss)
	if err != nil {
		return append(errs, FieldError{"template", tr.M("raid_boss_mst cannot be read: %v", err)})
	}
	model := f.Get("template")
	parts, perr := bossRaidParts(env, model)
	switch {
	case model != "" && raidRow(t, model) == nil:
		errs = append(errs, FieldError{"template", tr.M("The template boss %s is not in raid_boss_mst.", model)})
	case perr != nil:
		errs = append(errs, FieldError{"template", tr.M("raid_boss_parts_mst cannot be read: %v", perr)})
	case model != "" && (len(parts) == 0 || bossBody(parts) < 0):
		errs = append(errs, FieldError{"template", tr.M("The template boss %s has no part, or no body, in raid_boss_parts_mst.", model)})
	case len(parts) > maxBossParts:
		errs = append(errs, FieldError{"template", tr.M("The template boss %s has %d parts: 8 at most.", model, len(parts))})
	}
	if why := raidTextProblem(f.Get("name")); !why.IsZero() {
		errs = append(errs, FieldError{"name", why})
	}
	for _, fe := range []*FieldError{boundedInt(f, "flee", tr.N("The escape HP"), 0, 100), boundedInt(f, "element", tr.N("The element"), 1, 6),
		boundedInt(f, "hp", tr.N("The HP"), 1, kMaxRaidWire), boundedInt(f, "atk", tr.N("The ATK"), 0, kMaxRaidWire), boundedInt(f, "def", tr.N("The DEF"), 0, kMaxRaidWire),
		boundedInt(f, "ai", tr.N("The AI"), 1, kMaxRaidWire), boundedInt(f, "act_min", tr.N("The actions at least"), 0, 99),
		boundedInt(f, "act_max", tr.N("The actions at most"), 1, 99)} {
		if fe != nil {
			errs = append(errs, *fe)
		}
	}
	if lo, err1 := strconv.Atoi(f.Get("act_min")); err1 == nil {
		if hi, err2 := strconv.Atoi(f.Get("act_max")); err2 == nil && lo > hi {
			errs = append(errs, FieldError{"act_min", tr.N("The actions at least do not exceed the actions at most.")})
		}
	}
	numbers, err := bossParts(f)
	switch {
	case err != nil:
		errs = append(errs, FieldError{"template", tr.M("The figures of the parts cannot be read (%v): start again from the template (\"Start from another template\").", err)})
	case len(parts) > 0 && f.Get("parts") != "" && len(numbers) != len(parts):
		errs = append(errs, FieldError{"template", tr.N("The figures of the parts are not those of the template boss: start again from the template (\"Start from another template\").")})
	}
	if b := f.Get("drops"); b != "" {
		var d overlay.RaidsDropsDoc
		if err := json.Unmarshal([]byte(b), &d); err != nil {
			errs = append(errs, FieldError{"template", tr.M("The loot cannot be read (%v).", err)})
		}
	}
	return errs
}

// CheckChange: a published boss keeps its template (its parts and their monsters come from
// it).
func (bossRaidKind) CheckChange(_ *Env, f, published Form) []FieldError {
	if f.Get("template") != published.Get("template") {
		return []FieldError{{"template", tr.M("A published boss keeps its template boss (%s): its parts come from it.", published.Get("template"))}}
	}
	return nil
}

// Slots: no file (the sprites are the template boss's).
func (bossRaidKind) Slots(*Env, Form) []Slot { return nil }

// bossMonster returns the monster of the part of rank i (from 0) of boss id: id × 100 + i + 1.
func bossMonster(id int64, i int) uint32 { return uint32(id*100 + int64(i) + 1) }

func (k bossRaidKind) Contribute(env *Env, f Form, b *Build) error {
	t, err := env.raidTable(raidBossTable, colRaidBoss)
	if err != nil {
		return err
	}
	model := raidRow(t, f.Get("template"))
	if model == nil {
		return errNoModel(tr.N("the boss"), f.Get("template"), "raid_boss_mst")
	}
	parts, err := bossRaidParts(env, f.Get("template"))
	if err != nil {
		return err
	}
	id, ok := placeID(f.Get("id"))
	if !ok {
		return errNoModel(tr.N("the boss"), f.Get("id"), tr.N("the range"))
	}
	row := allTextRow(model)
	row[colRaidBoss], row[colRaidBossName], row[colRaidEscape] = f.Get("id"), f.Get("name"), f.Get("flee")
	b.UpsertRow(raidBossTable, colRaidBoss, row)

	numbers, err := bossParts(f)
	if err != nil {
		return err
	}
	byModel := map[uint32]overlay.RaidsMonsterDoc{}
	for _, n := range numbers {
		byModel[n.ID] = n
	}
	remap := map[uint32]uint32{}
	var docs []overlay.RaidsMonsterDoc
	for i, p := range parts {
		pr := allTextRow(p)
		monster := bossMonster(id, i)
		old, _ := strconv.ParseUint(p.Text(colRaidMonster), 10, 32)
		remap[uint32(old)] = monster
		pr[colRaidBoss], pr[colRaidMonster] = f.Get("id"), strconv.FormatUint(uint64(monster), 10)
		b.UpsertRowCols(raidPartsTable, raidPartCols, pr)
		doc, ok := byModel[uint32(old)]
		if !ok {
			doc = overlay.RaidsMonsterDoc{Name: f.Get("name"), Element: 1, Hp: 1, AiID: codeBossAiID, ActMin: 1, ActMax: 1}
		}
		doc.ID, doc.UnitID, doc.Position = monster, 0, ""
		if p.Text(colRaidBody) == "1" {
			doc.Name = clipRaidName(f.Get("name"))
			for _, s := range []struct {
				dst   *uint32
				field string
			}{{&doc.Element, "element"}, {&doc.Hp, "hp"}, {&doc.Atk, "atk"}, {&doc.Def, "def"}, {&doc.AiID, "ai"}, {&doc.ActMin, "act_min"}, {&doc.ActMax, "act_max"}} {
				if v, err := strconv.ParseUint(f.Get(s.field), 10, 32); err == nil {
					*s.dst = uint32(v)
				}
			}
		}
		if doc.Name == "" {
			doc.Name = clipRaidName(f.Get("name"))
		}
		docs = append(docs, doc)
	}
	var drops *overlay.RaidsDropsDoc
	if text := f.Get("drops"); text != "" {
		var d overlay.RaidsDropsDoc
		if err := json.Unmarshal([]byte(text), &d); err != nil {
			return err
		}
		d.BossID = int32(id)
		var kept []overlay.RaidsPartDropsDoc
		for _, p := range d.Parts {
			if m, ok := remap[p.MonsterID]; ok {
				p.MonsterID = m
				kept = append(kept, p)
			}
		}
		if d.Parts = kept; len(kept) > 0 {
			drops = &d
		}
	}
	b.ClientRaidBoss(f.Get("id"))
	b.RaidBoss(int32(id), docs, drops)
	return nil
}

// Used: raid_boss_mst of the next startup and the client's F_RAID_BOSS_MST.
func (bossRaidKind) Used(env *Env) (map[int64]bool, error) {
	return env.raidIDs(raidBossTable, colRaidBoss)
}
