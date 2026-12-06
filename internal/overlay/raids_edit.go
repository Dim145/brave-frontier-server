package overlay

// server/raids.json through forms (batch AT8a, extension X8: docs/web/challenges.md): the file is
// edited quest by quest and boss by boss. A write replaces a single entry (a quest of "quests",
// the drops of a boss of "drops"); the other entries keep their values, copied as they are (same
// keys, same order, same numbers). The validation stays that of the server's reader
// (raidsVerdict, forge.ValidateRaids), on the whole file.

import (
	"bytes"
	"encoding/json"
	"io"

	"bfserver/internal/forge"
)

// RaidsSkillDoc, RaidsResistsDoc, RaidsMonsterDoc, RaidsGroupDoc, RaidsBossDoc,
// RaidsQuestDoc describe a quest of raids.json as written. The keys and their order are those
// of the converted data set (scripts/raids_origin.py): a route enemy carries unit_id and
// position, a boss part carries element.
type RaidsSkillDoc struct {
	SkillID  uint32 `json:"skill_id"`
	ShowName bool   `json:"show_name"`
}

type RaidsResistsDoc struct {
	Poison    uint32 `json:"poison"`
	Weak      uint32 `json:"weak"`
	Sick      uint32 `json:"sick"`
	Injury    uint32 `json:"injury"`
	Curse     uint32 `json:"curse"`
	Paralysis uint32 `json:"paralysis"`
}

type RaidsMonsterDoc struct {
	ID       uint32           `json:"id"`
	Name     string           `json:"name"`
	UnitID   uint32           `json:"unit_id,omitempty"`
	Position string           `json:"position,omitempty"`
	Element  uint32           `json:"element,omitempty"`
	Hp       uint32           `json:"hp"`
	Atk      uint32           `json:"atk"`
	Def      uint32           `json:"def"`
	AiID     uint32           `json:"ai_id"`
	ActMin   uint32           `json:"act_min"`
	ActMax   uint32           `json:"act_max"`
	Skills   []RaidsSkillDoc  `json:"skills,omitempty"`
	Resists  *RaidsResistsDoc `json:"ailment_resists,omitempty"`
}

type RaidsGroupDoc struct {
	Name     string            `json:"name"`
	Monsters []RaidsMonsterDoc `json:"monsters"`
}

type RaidsBossDoc struct {
	BossID int32             `json:"boss_id"`
	Parts  []RaidsMonsterDoc `json:"parts"`
}

type RaidsQuestDoc struct {
	MissionID int32           `json:"mission_id"`
	Name      string          `json:"name"`
	Route     []RaidsGroupDoc `json:"route,omitempty"`
	Bosses    []RaidsBossDoc  `json:"bosses,omitempty"`
}

// Boss returns the description of the boss in the quest, nil if it has none.
func (q *RaidsQuestDoc) Boss(bossID int32) *RaidsBossDoc {
	for i := range q.Bosses {
		if q.Bosses[i].BossID == bossID {
			return &q.Bosses[i]
		}
	}
	return nil
}

// RaidsDropDoc, RaidsPartDropsDoc, RaidsDropsDoc are the drops of a boss as written; Rate (out
// of 10,000) only for a rolled drop.
type RaidsDropDoc struct {
	ItemID int32  `json:"item_id"`
	Rate   uint32 `json:"rate,omitempty"`
	Count  int32  `json:"count"`
}

type RaidsPartDropsDoc struct {
	MonsterID  uint32         `json:"monster_id"`
	Guaranteed []RaidsDropDoc `json:"guaranteed,omitempty"`
	Random     []RaidsDropDoc `json:"random,omitempty"`
}

type RaidsDropsDoc struct {
	BossID int32               `json:"boss_id"`
	Parts  []RaidsPartDropsDoc `json:"parts"`
}

// Part returns the drops of the part, nil if it has none.
func (d *RaidsDropsDoc) Part(monsterID uint32) *RaidsPartDropsDoc {
	for i := range d.Parts {
		if d.Parts[i].MonsterID == monsterID {
			return &d.Parts[i]
		}
	}
	return nil
}

// RaidsMonsterOf turns a monster of the reader into a written monster.
func RaidsMonsterOf(m forge.RaidMonster) RaidsMonsterDoc {
	out := RaidsMonsterDoc{ID: m.ID, Name: m.Name, UnitID: m.UnitID, Position: m.Position, Element: m.Element, Hp: m.Hp,
		Atk: m.Atk, Def: m.Def, AiID: m.AiID, ActMin: m.ActMin, ActMax: m.ActMax}
	for _, s := range m.Skills {
		out.Skills = append(out.Skills, RaidsSkillDoc{SkillID: uint32(s.SkillID), ShowName: s.ShowName})
	}
	if r := m.Resists; r != nil {
		out.Resists = &RaidsResistsDoc{Poison: uint32(r.Poison), Weak: uint32(r.Weak), Sick: uint32(r.Sick),
			Injury: uint32(r.Injury), Curse: uint32(r.Curse), Paralysis: uint32(r.Paralysis)}
	}
	return out
}

// RaidsGroupOf turns a group of the reader into a written group.
func RaidsGroupOf(g forge.RaidGroup) RaidsGroupDoc {
	out := RaidsGroupDoc{Name: g.Name}
	for _, m := range g.Monsters {
		out.Monsters = append(out.Monsters, RaidsMonsterOf(m))
	}
	return out
}

// raidsEntry is an entry of "quests" or of "drops", its bytes kept as they are.
type raidsEntry struct {
	id  int32
	raw json.RawMessage
}

// RaidsFile is server/raids.json as the overlay carries it, entry by entry.
type RaidsFile struct {
	Present bool
	SHA     string
	quests  []raidsEntry
	drops   []raidsEntry
}

// RaidsSummary is what a quest of the file describes (read without checks).
type RaidsSummary struct {
	MissionID int32
	Name      string
	Groups    int
	Bosses    []int32
}

// Raids returns server/raids.json of the overlay. A file the forms cannot read (broken JSON,
// unknown key, quest or boss named twice) returns an *ErrForm: it is edited in expert mode.
func (s *Service) Raids() (*RaidsFile, error) {
	b, present, err := s.ReadFile(PathRaids)
	if err != nil {
		return nil, &ErrForm{Path: PathRaids, Why: tr.M("the file cannot be read on the disk (%s)", err.Error())}
	}
	f := &RaidsFile{Present: present}
	if !present {
		return f, nil
	}
	f.SHA = sha(b)
	if err := f.parse(b); err != nil {
		return nil, &ErrForm{Path: PathRaids, Why: errMsg(err)}
	}
	return f, nil
}

func (f *RaidsFile) parse(b []byte) error {
	var top struct {
		Format json.RawMessage   `json:"format"`
		Quests []json.RawMessage `json:"quests"`
		Drops  []json.RawMessage `json:"drops"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&top); err != nil {
		return tr.Errorf("the file cannot be read (%v)", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return tr.Errorf("the file carries more than one JSON object")
	}
	if string(top.Format) != "1" {
		return tr.Errorf("format is not 1")
	}
	seen := map[int32]bool{}
	for _, raw := range top.Quests {
		var key struct {
			MissionID int32 `json:"mission_id"`
		}
		if err := json.Unmarshal(raw, &key); err != nil || key.MissionID <= 0 {
			return tr.Errorf("a quest has no readable mission_id")
		}
		if seen[key.MissionID] {
			return tr.Errorf("quest %d is written twice", key.MissionID)
		}
		seen[key.MissionID] = true
		f.quests = append(f.quests, raidsEntry{key.MissionID, raw})
	}
	seen = map[int32]bool{}
	for _, raw := range top.Drops {
		var key struct {
			BossID int32 `json:"boss_id"`
		}
		if err := json.Unmarshal(raw, &key); err != nil || key.BossID <= 0 {
			return tr.Errorf("some drops have no readable boss_id")
		}
		if seen[key.BossID] {
			return tr.Errorf("the drops of boss %d are written twice", key.BossID)
		}
		seen[key.BossID] = true
		f.drops = append(f.drops, raidsEntry{key.BossID, raw})
	}
	return nil
}

// raidsStrict reads an entry strictly (unknown key rejected).
func raidsStrict(raw json.RawMessage, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}

func raidsFind(entries []raidsEntry, id int32) int {
	for i, e := range entries {
		if e.id == id {
			return i
		}
	}
	return -1
}

// Quest returns the quest of the mission, false if the file does not describe it. A quest the
// forms cannot read returns an *ErrForm.
func (f *RaidsFile) Quest(missionID int32) (RaidsQuestDoc, bool, error) {
	var q RaidsQuestDoc
	i := raidsFind(f.quests, missionID)
	if i < 0 {
		return q, false, nil
	}
	if err := raidsStrict(f.quests[i].raw, &q); err != nil {
		return q, true, &ErrForm{Path: PathRaids, Why: tr.M("quest %d cannot be read (%s)", missionID, err.Error())}
	}
	return q, true, nil
}

// Drops returns the drops of the boss, false if the file has none.
func (f *RaidsFile) Drops(bossID int32) (RaidsDropsDoc, bool, error) {
	var d RaidsDropsDoc
	i := raidsFind(f.drops, bossID)
	if i < 0 {
		return d, false, nil
	}
	if err := raidsStrict(f.drops[i].raw, &d); err != nil {
		return d, true, &ErrForm{Path: PathRaids, Why: tr.M("the drops of boss %d cannot be read (%s)", bossID, err.Error())}
	}
	return d, true, nil
}

// Quests returns the quests of the file, in its order (read without checks: an entry that
// cannot be read counts as empty).
func (f *RaidsFile) Quests() []RaidsSummary {
	out := make([]RaidsSummary, 0, len(f.quests))
	for _, e := range f.quests {
		var q RaidsQuestDoc
		_ = json.Unmarshal(e.raw, &q)
		sum := RaidsSummary{MissionID: e.id, Name: q.Name, Groups: len(q.Route)}
		for _, b := range q.Bosses {
			sum.Bosses = append(sum.Bosses, b.BossID)
		}
		out = append(out, sum)
	}
	return out
}

// DropBosses returns the bosses that have drops in the file, in its order.
func (f *RaidsFile) DropBosses() []int32 {
	out := make([]int32, 0, len(f.drops))
	for _, e := range f.drops {
		out = append(out, e.id)
	}
	return out
}

// SetQuest replaces the quest of q.MissionID, or appends it. A quest with neither a route group
// nor a boss leaves the file (the reader would reject it): the mission goes back to the values
// of the code.
func (f *RaidsFile) SetQuest(q RaidsQuestDoc) error {
	if len(q.Route) == 0 && len(q.Bosses) == 0 {
		f.RemoveQuest(q.MissionID)
		return nil
	}
	raw, err := marshal(q)
	if err != nil {
		return err
	}
	if i := raidsFind(f.quests, q.MissionID); i >= 0 {
		f.quests[i].raw = raw
		return nil
	}
	f.quests = append(f.quests, raidsEntry{q.MissionID, raw})
	return nil
}

// RemoveQuest removes the quest of the mission (no effect if it is not there).
func (f *RaidsFile) RemoveQuest(missionID int32) {
	if i := raidsFind(f.quests, missionID); i >= 0 {
		f.quests = append(f.quests[:i:i], f.quests[i+1:]...)
	}
}

// SetDrops replaces the drops of d.BossID, or appends them; without a part, they leave the
// file.
func (f *RaidsFile) SetDrops(d RaidsDropsDoc) error {
	if len(d.Parts) == 0 {
		f.RemoveDrops(d.BossID)
		return nil
	}
	raw, err := marshal(d)
	if err != nil {
		return err
	}
	if i := raidsFind(f.drops, d.BossID); i >= 0 {
		f.drops[i].raw = raw
		return nil
	}
	f.drops = append(f.drops, raidsEntry{d.BossID, raw})
	return nil
}

// RemoveDrops removes the drops of the boss.
func (f *RaidsFile) RemoveDrops(bossID int32) {
	if i := raidsFind(f.drops, bossID); i >= 0 {
		f.drops = append(f.drops[:i:i], f.drops[i+1:]...)
	}
}

// Empty reports whether the file no longer describes anything (the reader would reject it: it
// is deleted).
func (f *RaidsFile) Empty() bool { return len(f.quests) == 0 && len(f.drops) == 0 }

// Encode returns the file, indented by one space like the converted data set, UTF-8 without
// escaping; the entries nothing changed keep their values, keys and order.
func (f *RaidsFile) Encode() ([]byte, error) {
	top := struct {
		Format int               `json:"format"`
		Quests []json.RawMessage `json:"quests,omitempty"`
		Drops  []json.RawMessage `json:"drops,omitempty"`
	}{Format: 1}
	for _, e := range f.quests {
		top.Quests = append(top.Quests, e.raw)
	}
	for _, e := range f.drops {
		top.Drops = append(top.Drops, e.raw)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(top); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// RaidsChange returns the change that writes f, prepared on the hash baseSHA; an empty file is
// deleted.
func (s *Service) RaidsChange(f *RaidsFile, baseSHA string) (Change, error) {
	if f.Empty() {
		return Change{Path: PathRaids, Delete: true, BaseSHA: baseSHA}, nil
	}
	b, err := f.Encode()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathRaids, Content: b, BaseSHA: baseSHA}, nil
}

// raidsSourceForTest replaces the source of the verdict (SetRaidsSourceForTest).
var raidsSourceForTest func() forge.RaidsSource

// SetRaidsSourceForTest makes server/raids.json be validated against src instead of the tables
// and archives in service, for the tests of the forms; it returns a way to restore the state.
func SetRaidsSourceForTest(src func() forge.RaidsSource) (restore func()) {
	before := raidsSourceForTest
	raidsSourceForTest = src
	return func() { raidsSourceForTest = before }
}
