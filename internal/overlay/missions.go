package overlay

// Missions as seen by the admin forms (batch W6, docs/web/missions.md): the hand-made
// fights (server/missions/<id>.json, hot-reloaded) and the mission rewards
// (server/mst/mission_mst.json in rows mode, read at startup). The verdict stays that of
// the loaders (archive.ValidateMissionOverlay, forge.ValidateMstOverlay): this file only
// reads, composes the change and states its effects.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// Files and columns of the domain.
const (
	PathMissionMst = "server/mst/mission_mst.json"

	ColMissionID     = "j28VNcUW"
	ColMissionFirst  = "SiYs27Cj" // rewards of the first clear
	ColMissionRepeat = "S2ChOKo6" // rewards of repeated clears

	missionsDir     = "server/missions/"
	missionMstTable = "mission_mst.json"
)

// MissionPath returns server/missions/<id>.json, the hand-made fight of mission id.
func MissionPath(id uint32) string {
	return missionsDir + strconv.FormatUint(uint64(id), 10) + ".json"
}

// ---- Hand-made fights -------------------------------------------------------------------

// MissionFiles returns the state of the files of server/missions, by mission id then by
// name (a misnamed file, which the server ignores, comes last).
func (s *Service) MissionFiles(ctx context.Context) ([]FileState, error) {
	if !s.Enabled() {
		return nil, nil
	}
	paths, err := s.files()
	if err != nil {
		return nil, err
	}
	latest, err := s.LatestVersions(ctx)
	if err != nil {
		return nil, err
	}
	var out []FileState
	for _, p := range paths {
		if strings.HasPrefix(p, missionsDir) {
			out = append(out, s.state(p, latest))
		}
	}
	slices.SortFunc(out, func(a, b FileState) int {
		am, bm := a.Spec.Kind.ID == KindMission, b.Spec.Kind.ID == KindMission
		switch {
		case am != bm:
			if am {
				return -1
			}
			return 1
		case a.Spec.Mission != b.Spec.Mission:
			if a.Spec.Mission < b.Spec.Mission {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Spec.Path, b.Spec.Path)
	})
	return out, nil
}

// FightShape is the shape of a fight (waves, enemies), to summarise it.
type FightShape struct {
	Readable bool
	Name     string
	Waves    int
	Enemies  int
	Boss     bool
}

// ParseFight returns the shape of the fight written in data (a MissionRecord), read as the
// loader reads it; Readable false if it cannot be read.
func ParseFight(data []byte) FightShape {
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith(data, &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true,
		ValidateTrailingWhitespace: true}); err != nil {
		return FightShape{}
	}
	return fightShape(&rec)
}

func fightShape(rec *packets.MissionRecord) FightShape {
	out := FightShape{Readable: true, Name: rec.Name, Waves: len(rec.Stages)}
	for _, st := range rec.Stages {
		out.Enemies += len(st.BattleMonsters)
		out.Boss = out.Boss || st.IsBoss
	}
	return out
}

// Text returns "3 wave(s), 7 enemy(ies), including a boss".
func (f FightShape) Text() i18n.Msg {
	if !f.Readable {
		return tr.N("unreadable")
	}
	if f.Boss {
		return tr.M("%d wave(s), %d enemy(ies), including a boss", f.Waves, f.Enemies)
	}
	return tr.M("%d wave(s), %d enemy(ies)", f.Waves, f.Enemies)
}

// MissionExport returns the fight of mission id, ready to be modified then uploaded: the
// hand-made file as it is written, or (fromArchive) the archive's fight put in the
// hand-made fight format. The export is recorded in the log.
func (s *Service) MissionExport(ctx context.Context, actor Actor, id uint32, fromArchive bool) ([]byte, string, error) {
	var data []byte
	source := "fait main" // a code of the audit entry (After.source)
	name := "combat-" + strconv.FormatUint(uint64(id), 10)
	if fromArchive {
		rec, ok := archive.MissionArchiverInstance().ArchivedMission(id)
		if !ok {
			return nil, "", tr.Errorf("mission %d: no battle in the archive", id)
		}
		var b bytes.Buffer
		if err := json.Indent(&b, packets.Marshal(&rec), "", "  "); err != nil {
			return nil, "", err
		}
		b.WriteByte('\n')
		data, source, name = b.Bytes(), "archive", name+"-archive"
	} else {
		b, present, err := s.readFile(MissionPath(id))
		if err != nil {
			return nil, "", err
		}
		if !present {
			return nil, "", tr.Errorf("mission %d: no hand-made battle", id)
		}
		data = b
	}
	summary := tr.M("export of the battle of mission %d (hand-made)", id)
	if fromArchive {
		summary = tr.M("export of the battle of mission %d (archive)", id)
	}
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.export", TargetKind: "file",
		TargetID: MissionPath(id), Summary: i18n.Encode(summary),
		After: map[string]any{"bytes": len(data), "source": source}}))
	return data, name + ".json", nil
}

// ---- Mission rewards --------------------------------------------------------------------

// MissionRewards is the rewards of a mission as the next startup will read them (the
// image's mission_mst, then the rows override as it is written).
type MissionRewards struct {
	ID int32
	// First, Repeat: first clear (SiYs27Cj) and repeated clears (S2ChOKo6).
	First, Repeat string
	// ImageFirst, ImageRepeat: the image's values.
	ImageFirst, ImageRepeat string
	// Overridden: the override carries a row for this mission; Removed: it removes it
	// from the table.
	Overridden, Removed bool
	// SHA: the override's digest ("": absent); Problem: it cannot be read in rows mode
	// (the forms do not write it: expert mode).
	SHA     string
	Problem i18n.Msg
}

// Changed reports whether the rewards differ from the image's.
func (m MissionRewards) Changed() bool {
	return m.First != m.ImageFirst || m.Repeat != m.ImageRepeat
}

// missionRows returns the image's row and, if there is one, the override's.
func (s *Service) missionRows(id int32) (base, over Row, f *mstRowsFile, info MissionRewards, err error) {
	info.ID = id
	key := strconv.Itoa(int(id))
	rows, err := s.mstBaseRows(missionMstTable)
	if err != nil {
		return nil, nil, nil, info, err
	}
	for _, r := range rows {
		if r.Text(ColMissionID) == key {
			base = r
			break
		}
	}
	if base == nil {
		return nil, nil, nil, info, tr.Errorf("mission %d: not in mission_mst", id)
	}
	info.ImageFirst, info.ImageRepeat = base.Text(ColMissionFirst), base.Text(ColMissionRepeat)
	info.First, info.Repeat = info.ImageFirst, info.ImageRepeat
	data, present, err := s.readFile(PathMissionMst)
	if err != nil {
		return nil, nil, nil, info, err
	}
	if !present {
		return base, nil, nil, info, nil
	}
	info.SHA = sha(data)
	f, ferr := parseRowsFile(PathMissionMst, data)
	if ferr != nil {
		info.Problem = errMsg(ferr)
		var form *ErrForm
		if errors.As(ferr, &form) {
			info.Problem = form.Why
		}
		return base, nil, nil, info, nil
	}
	for _, raw := range f.Rows {
		r, derr := decodeRow(raw)
		if derr != nil || r.Text(ColMissionID) != key {
			continue
		}
		over = r
		info.Overridden = true
		info.First, info.Repeat = r.Text(ColMissionFirst), r.Text(ColMissionRepeat)
		break
	}
	for _, d := range f.Delete {
		if rawText(d) == key {
			info.Removed = true
		}
	}
	return base, over, f, info, nil
}

// MissionRewards returns the rewards of mission id at the next startup.
func (s *Service) MissionRewards(id int32) (MissionRewards, error) {
	_, _, _, info, err := s.missionRows(id)
	return info, err
}

// MissionRewardsChange returns the change of server/mst/mission_mst.json that gives these
// rewards to mission id. The row written is the whole row (the override's if it exists,
// otherwise the image's); a row that becomes the image's again leaves the override, and an
// empty override is deleted. The rest of the file is kept.
func (s *Service) MissionRewardsChange(id int32, first, repeat, baseSHA string) (Change, error) {
	base, over, f, info, err := s.missionRows(id)
	if err != nil {
		return Change{}, err
	}
	if !info.Problem.IsZero() {
		return Change{}, &ErrForm{PathMissionMst, info.Problem}
	}
	if f == nil {
		f = &mstRowsFile{Format: json.RawMessage("1"), Table: missionMstTable}
	}
	key := strconv.Itoa(int(id))
	row := base.Clone()
	if over != nil {
		row = over.Clone()
	}
	row[ColMissionFirst], row[ColMissionRepeat] = first, repeat
	rowJSON, err := marshal(row)
	if err != nil {
		return Change{}, err
	}
	baseJSON, err := marshal(base)
	if err != nil {
		return Change{}, err
	}
	keyOf := func(raw json.RawMessage) string {
		r, err := decodeRow(raw)
		if err != nil {
			return ""
		}
		return r.Text(ColMissionID)
	}
	at := slices.IndexFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == key })
	switch {
	case bytes.Equal(rowJSON, baseJSON):
		if at >= 0 {
			f.Rows = slices.Delete(f.Rows, at, at+1)
		}
	case at >= 0:
		f.Rows[at] = rowJSON
	default:
		f.Rows = append(f.Rows, rowJSON)
	}
	if len(f.Rows) == 0 && len(f.Delete) == 0 {
		return Change{Path: PathMissionMst, Delete: true, BaseSHA: baseSHA}, nil
	}
	if f.Rows == nil {
		f.Rows = []json.RawMessage{}
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathMissionMst, Content: out, BaseSHA: baseSHA}, nil
}

// ---- Effects in the preview -------------------------------------------------------------

func init() { domainEffects = append(domainEffects, missionsDomainEffects) }

func missionsDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	switch {
	case spec.Path == PathMissionMst:
		return capEffects(missionMstEffects(cur, next))
	case spec.Kind.ID == KindMission:
		return fightEffects(spec, next)
	}
	return nil
}

// missionMstEffects returns the missions whose rewards change at the next startup.
func missionMstEffects(cur, next *env) []i18n.Msg {
	before, ok1 := mergedRows[packets.MissionMst](cur, missionMstTable)
	after, ok2 := mergedRows[packets.MissionMst](next, missionMstTable)
	if !ok1 || !ok2 {
		return nil
	}
	type rewards struct{ first, repeat string }
	old := make(map[int32]rewards, len(before))
	for i := range before {
		if _, dup := old[int32(before[i].ID)]; !dup {
			old[int32(before[i].ID)] = rewards{before[i].ClearRewards, before[i].RepeatClearBonus}
		}
	}
	show := func(v string) i18n.Msg {
		if v == "" {
			return tr.N("none##reward")
		}
		return Raw(v)
	}
	var out []i18n.Msg
	seen := map[int32]bool{}
	for i := range after {
		m := &after[i]
		id := int32(m.ID)
		if seen[id] {
			continue
		}
		seen[id] = true
		o, ok := old[id]
		if !ok {
			out = append(out, tr.M("Mission %d added to the table.", id))
			continue
		}
		label := tr.M("Mission %d", id)
		if m.NameKey != "" {
			label = tr.M("Mission %d \"%s\"", id, m.NameKey)
		}
		if o.first != m.ClearRewards {
			out = append(out, tr.M("%s, first clear: %s → %s", label, show(o.first), show(m.ClearRewards)))
		}
		if o.repeat != m.RepeatClearBonus {
			out = append(out, tr.M("%s, repeated clears: %s → %s", label, show(o.repeat), show(m.RepeatClearBonus)))
		}
	}
	for id := range old {
		if !seen[id] {
			out = append(out, tr.M("Mission %d removed from the table.", id))
		}
	}
	if len(out) == 0 {
		out = append(out, tr.N("No mission reward changes."))
	}
	return out
}

// fightEffects returns what becomes of the mission of a hand-made fight written or removed.
func fightEffects(spec Spec, next *env) []i18n.Msg {
	_, inArchive := archive.MissionArchiverInstance().ArchivedMission(spec.Mission)
	data, present, err := next.read(spec.Path)
	if err != nil {
		return nil
	}
	if !present {
		if inArchive {
			return []i18n.Msg{tr.N("The archive's battle is served again, within 2 seconds.")}
		}
		return []i18n.Msg{tr.N("The archive has no battle for this mission: its tile leaves the game, within 2 seconds.")}
	}
	shape := ParseFight(data)
	if !shape.Readable {
		return nil
	}
	if inArchive {
		return []i18n.Msg{tr.M("This battle (%s) replaces the archive's at MissionStart.", shape.Text())}
	}
	return []i18n.Msg{tr.M("This battle (%s) gives a battle to a mission that has none in the archive: its tile may appear.", shape.Text())}
}
