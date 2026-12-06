package workshop

// The fight of a workshop mission (batch AT7b): the hidden "battle" field of the draft, in
// JSON (a packets.MissionRecord), which the wave editor (AT7a, internal/webadmin/missions)
// writes; empty, it is a copy of the template mission's fight: its hand-made fight
// (server/missions/<modèle>.json) if it has one, otherwise the archive's, its chest weights
// brought down to the cap of hand-made fights (archive.FitTreasureWeights) and without script
// monsters (they belong to the template's script).
//
// On publication, the fight goes into server/missions/<id>.json with the id, the name, the
// energy and the gains of the form (the quest screen reads mission_mst, MissionStart the
// fight: they must say the same thing); 69vnphig, the row's number of fights, is its number
// of waves. It is validated by the hand-made fight loader against mission_mst of the
// proposed state (extension X20, batch AT6): the mission and its fight are published in one
// go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// maxFightWaves: a fight has 1 to 30 waves (the wave editor).
const maxFightWaves = 30

// parseFight reads a fight written in JSON, as the loader reads it; why: why not.
func parseFight(text string) (packets.MissionRecord, i18n.Msg) {
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith([]byte(text), &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true}); err != nil {
		return rec, errMsg(err)
	}
	if len(rec.Stages) == 0 || len(rec.Stages) > maxFightWaves {
		return rec, tr.M("%d wave(s); from 1 to %d", len(rec.Stages), maxFightWaves)
	}
	return rec, i18n.Msg{}
}

// fightProblem is why a workshop mission has no fight to publish: a clause for an error, the
// same as a sentence for its page (FightSummary.Problem).
type fightProblem struct{ clause, sentence i18n.Msg }

func (p *fightProblem) Error() string { return p.clause.String() }

// Unwrap returns the clause, for the reader's language (i18n.Localize).
func (p *fightProblem) Unwrap() error { return &i18n.Error{Msg: p.clause} }

// encodeFight returns the server/missions/<id>.json file of a fight (as the wave editor
// writes it: indented JSON, one trailing newline).
func encodeFight(rec *packets.MissionRecord) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, packets.Marshal(rec), "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// compactFight returns the fight in compact JSON, for the draft field.
func compactFight(rec *packets.MissionRecord) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, packets.Marshal(rec)); err != nil {
		return string(packets.Marshal(rec))
	}
	return buf.String()
}

// archived returns the archive fight of mission id (Config.ArchivedMission, otherwise the
// live archiver).
func (s *Service) archived(id uint32) (packets.MissionRecord, bool) {
	if s.cfg.ArchivedMission != nil {
		return s.cfg.ArchivedMission(id)
	}
	return archive.MissionArchiverInstance().ArchivedMission(id)
}

// modelFight returns the template mission's fight: hand-made (the overlay), otherwise from
// the archive (copy, chest weights brought down to the cap); source says where from, notes
// what changed; false: it has none.
func (e *Env) modelFight(model string) (rec packets.MissionRecord, source i18n.Msg, notes []i18n.Msg, ok bool) {
	n, err := strconv.ParseUint(model, 10, 32)
	if err != nil {
		return rec, i18n.Msg{}, nil, false
	}
	if ov := e.s.cfg.Overlay; ov != nil {
		if data, present, err := ov.ReadFile(overlay.MissionPath(uint32(n))); err == nil && present {
			if err := packets.UnmarshalWith(data, &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true}); err == nil {
				source = tr.M("the hand-made battle of mission %s", model)
				ok = true
			}
		}
	}
	if !ok {
		got, found := e.s.archived(uint32(n))
		if !found {
			return rec, i18n.Msg{}, nil, false
		}
		rec, source, ok = util.DeepCopy(got), tr.M("the archive battle of mission %s", model), true
		if scaled := archive.FitTreasureWeights(&rec); len(scaled) > 0 {
			notes = append(notes, tr.M("chest weights brought down to the cap of hand-made battles (%d) for %d enemy(ies)",
				archive.MaxTreasureWeight, len(scaled)))
		}
	}
	// Script monsters belong to the template's script (the loader requires them for it).
	if rec.ScriptMonsters != nil {
		rec.ScriptMonsters = nil
		notes = append(notes, tr.N("script monsters of the template not taken over"))
	}
	return rec, source, notes, true
}

// publishedFight returns the hand-made fight of mission id in the overlay (false: none, or
// unreadable).
func (e *Env) publishedFight(id string) (packets.MissionRecord, bool) {
	var rec packets.MissionRecord
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil || e.s.cfg.Overlay == nil {
		return rec, false
	}
	data, present, err := e.s.cfg.Overlay.ReadFile(overlay.MissionPath(uint32(n)))
	if err != nil || !present {
		return rec, false
	}
	if packets.UnmarshalWith(data, &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true}) != nil {
		return rec, false
	}
	return rec, true
}

// missionFight returns the fight of the mission of form f, ready to publish: the editor's
// (combat field), otherwise the copy of the template's; the id, the name, the energy and the
// gains are the form's. source says where it comes from.
func (e *Env) missionFight(f Form) (packets.MissionRecord, i18n.Msg, error) {
	var rec packets.MissionRecord
	source := tr.N("the battle of the wave editor")
	if c := f.Get("battle"); c != "" {
		got, why := parseFight(c)
		if !why.IsZero() {
			return rec, i18n.Msg{}, &fightProblem{
				tr.M("the saved battle cannot be read (%s): start again from the template's battle in the wave editor", why),
				tr.M("The saved battle cannot be read (%s): start again from the template's battle in the wave editor.", why)}
		}
		rec = got
	} else {
		got, src, _, ok := e.modelFight(f.Get("template"))
		if !ok {
			// The template no longer has a fight (its hand-made fight removed since): an already
			// published mission keeps its own, rather than blocking all publications.
			if own, found := e.publishedFight(f.Get("id")); found {
				got, src, ok = own, tr.M("the published battle of mission %s", f.Get("id")), true
			}
		}
		if !ok {
			return rec, i18n.Msg{}, &fightProblem{
				tr.M("the template mission %s has no battle (neither hand-made, nor in the archive): compose it in the wave editor, or choose another template", f.Get("template")),
				tr.M("The template mission %s has no battle (neither hand-made, nor in the archive): compose it in the wave editor, or choose another template.", f.Get("template"))}
		}
		rec, source = got, src
	}
	num := func(field string) packets.U32Int {
		n, _ := strconv.ParseUint(f.Get(field), 10, 32)
		return packets.U32Int(n)
	}
	id, _ := strconv.ParseUint(f.Get("id"), 10, 32)
	rec.ID, rec.Name, rec.EnergyCost = packets.U32Int(id), f.Get("name"), num("energy")
	rec.Exp, rec.Zel, rec.Karma = num("exp"), num("zel"), num("karma")
	return rec, source, nil
}

// ---- the wave editor on a mission draft ----

// FightTarget is a workshop mission whose fight the wave editor composes.
type FightTarget struct {
	DraftID, Revision int64
	Mission           int32
	Name              string
	Energy            int32
	Model             string
	Published         bool
	// Record: the draft's fight (Edited: written by the editor; otherwise the template's
	// copy); HasRecord false: none (the template has none).
	Record    packets.MissionRecord
	HasRecord bool
	Edited    bool
	Source    i18n.Msg
	// ModelRecord: the copy of the template's fight (HasModel false: it has none), and what the
	// copy changed.
	ModelRecord packets.MissionRecord
	HasModel    bool
	ModelSource i18n.Msg
	ModelNotes  []i18n.Msg
}

// MissionDrafts returns the missions the workshop owns (its content of kind "mission",
// published or draft), by mission id: the content number. The Hand-made fights page
// neither uploads nor removes their fight: the workshop rewrites it at each publication of
// the mission.
func (s *Service) MissionDrafts(ctx context.Context) (map[int32]int64, error) {
	out := map[int32]int64{}
	if s == nil || s.cfg.DB == nil {
		return out, nil
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range drafts {
		if n, err := strconv.ParseInt(d.Ident, 10, 32); err == nil && d.Kind == missionKindID {
			out[int32(n)] = d.ID
		}
	}
	return out, nil
}

// MissionFightTarget returns the workshop mission with id mission (nil, nil: no workshop
// content provides it: its fight is composed like that of a game mission).
func (s *Service) MissionFightTarget(ctx context.Context, mission int32) (*FightTarget, error) {
	if s == nil || !s.Enabled() {
		return nil, nil
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	ident := strconv.Itoa(int(mission))
	for _, d := range drafts {
		if d.Kind == missionKindID && d.Ident == ident {
			return s.fightTarget(ctx, d), nil
		}
	}
	return nil, nil
}

func (s *Service) fightTarget(ctx context.Context, d *Draft) *FightTarget {
	env := s.env(ctx)
	f := d.Form
	energy, _ := strconv.ParseInt(f.Get("energy"), 10, 32)
	id, _ := strconv.ParseInt(d.Ident, 10, 32)
	t := &FightTarget{DraftID: d.ID, Revision: d.Revision, Mission: int32(id), Name: f.Get("name"), Energy: int32(energy),
		Model: f.Get("template"), Published: d.IsPublished(), Edited: f.Get("battle") != ""}
	t.ModelRecord, t.ModelSource, t.ModelNotes, t.HasModel = env.modelFight(f.Get("template"))
	if rec, src, err := env.missionFight(f); err == nil {
		t.Record, t.Source, t.HasRecord = rec, src, true
	}
	return t
}

// fightEnergies returns mission_mst as the loader will see it for this fight: the draft's
// mission and its energy.
func fightEnergies(t *FightTarget) map[uint32]int32 {
	return map[uint32]int32{uint32(t.Mission): t.Energy}
}

// CheckMissionFight says why the hand-made fight loader would reject rec for mission t
// (in English, its sentence); "": it would serve it. The id, the name, the energy and the
// gains are the draft's.
func (s *Service) CheckMissionFight(t *FightTarget, rec packets.MissionRecord) string {
	rec.ID, rec.EnergyCost = packets.U32Int(t.Mission), packets.U32Int(t.Energy)
	data, err := encodeFight(&rec)
	if err != nil {
		return err.Error()
	}
	name := strconv.Itoa(int(t.Mission)) + ".json"
	if s.cfg.CheckFight != nil {
		return s.cfg.CheckFight(name, data, fightEnergies(t))
	}
	return archive.MissionArchiverInstance().ValidateMissionOverlayWith(name, data, fightEnergies(t))
}

// FightRefusedError: the hand-made fight loader would reject the fight (Why, in English).
type FightRefusedError struct{ Why string }

func (e *FightRefusedError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the message, for the reader's language (i18n.Localize).
func (e *FightRefusedError) Unwrap() error {
	return tr.Errorf("the server would reject this battle: %s", e.Why)
}

// SaveMissionFight stores the fight rec in the draft of mission draftID, prepared on
// revision rev (optimistic concurrency): validated by the hand-made fight loader, then
// kept in the combat field (next revision, audit workshop.draft.update) and the
// draft revalidated. Nothing goes out before "Publish".
func (s *Service) SaveMissionFight(ctx context.Context, actor Actor, draftID, rev int64, rec packets.MissionRecord) (*Draft, error) {
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.Get(ctx, draftID)
	if err != nil {
		return nil, err
	}
	if d.Kind != missionKindID {
		return nil, ErrNotFound
	}
	if d.Revision != rev {
		return nil, &ConflictError{Revision: d.Revision}
	}
	t := s.fightTarget(ctx, d)
	if why := s.CheckMissionFight(t, rec); why != "" {
		return nil, &FightRefusedError{Why: why}
	}
	rec.ID, rec.EnergyCost = packets.U32Int(t.Mission), packets.U32Int(t.Energy)
	nf := d.Form.Clone()
	nf["battle"] = compactFight(&rec)
	if nf.Equal(d.Form) {
		return d, nil
	}
	k, _ := s.Kind(d.Kind)
	now := s.now().Unix()
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "UPDATE admin_workshop_drafts SET form = $1, revision = revision + 1, updated_at = $2, updated_by = $3"+
			" WHERE id = $4 AND revision = $5;", nf.encode(), now, actor.ID, d.ID, d.Revision)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return &ConflictError{Revision: d.Revision}
		}
		_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.draft.update", TargetKind: "workshop",
			TargetID: d.Kind + ":" + d.Ident, Summary: i18n.Encode(tr.M("%s %s: battle composed in the wave editor (%d wave(s))",
				k.Info().Label, d.Ident, len(rec.Stages)))}))
		return err
	})
	if err != nil {
		return nil, err
	}
	if d, err = s.Get(ctx, draftID); err != nil {
		return nil, err
	}
	s.rejudge(ctx, d)
	return d, nil
}

// FightSummary is the fight of a workshop mission, for its page.
type FightSummary struct {
	Source  i18n.Msg // where it comes from
	Edited  bool     // written by the wave editor
	Waves   int
	Enemies int
	Problem i18n.Msg // why there is none
	Href    string   // the wave editor on this fight
}

// MissionFightSummary returns the fight of mission d (nil: it is not a mission).
func (s *Service) MissionFightSummary(ctx context.Context, d *Draft) *FightSummary {
	if d == nil || d.Kind != missionKindID {
		return nil
	}
	env := s.env(ctx)
	out := &FightSummary{Edited: d.Form.Get("battle") != "", Href: "/missions/battles/editor?mission=" + d.Ident}
	rec, src, err := env.missionFight(d.Form)
	if err != nil {
		var fp *fightProblem
		if errors.As(err, &fp) {
			out.Problem = fp.sentence
		} else {
			out.Problem = errMsg(err)
		}
		return out
	}
	out.Source, out.Waves = src, len(rec.Stages)
	for _, st := range rec.Stages {
		out.Enemies += len(st.BattleMonsters)
	}
	return out
}
