package missions

// The wave editor on a workshop mission (batch AT7b, docs/web/workshop.md § "AT7b"): the
// mission is not yet in mission_mst (or the workshop will republish it); its fight lives in
// its draft (hidden field "battle") and goes with it at "Publish". The editor composes it
// like the others; "Write" keeps it in the draft (validated by the hand-built fight loader
// against the draft's mission) instead of writing server/missions/<id>.json.
//
//   - Starts: the draft's fight ("place"), the copy of the template's ("archive"), that of
//     another mission, an empty fight.
//   - The name, the energy and the published gains are those of the mission form.

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

// archivedMission returns the archive fight of mission id (a copy).
func archivedMission(id uint32) (packets.MissionRecord, bool) {
	return archive.MissionArchiverInstance().ArchivedMission(id)
}

// fitWeights brings the chest weights of rec down to the hand-built fight cap (batch AT6);
// it returns the editor's note, zero if nothing changed.
func fitWeights(rec *packets.MissionRecord) i18n.Msg {
	scaled := archive.FitTreasureWeights(rec)
	if len(scaled) == 0 {
		return i18n.Msg{}
	}
	return tr.M("Chests: weights scaled down (the heaviest to %d, cap of handmade battles) for %d enemy(ies).",
		archive.MaxTreasureWeight, len(scaled))
}

// workshopEdit is the workshop mission the editor composes.
type workshopEdit struct {
	DraftID, Revision int64
	Model             string
	Published         bool
	Edited            bool
}

// Href returns the page of the content in the workshop.
func (a *workshopEdit) Href() string { return "/workshop/" + strconv.FormatInt(a.DraftID, 10) }

// workshopSvc returns the workshop (nil: none).
func (m *module) workshopSvc() *workshop.Service {
	if m.cfg.Workshop == nil {
		return nil
	}
	return m.cfg.Workshop()
}

// workshopTarget returns the workshop mission with id id (nil: it is not one).
func (m *module) workshopTarget(ctx context.Context, id int32) (*workshop.FightTarget, error) {
	s := m.workshopSvc()
	if s == nil {
		return nil, nil
	}
	return s.MissionFightTarget(ctx, id)
}

// workshopView sets the editor view for the workshop mission t.
func workshopView(v *editorView, t *workshop.FightTarget) {
	v.Workshop = &workshopEdit{DraftID: t.DraftID, Revision: t.Revision, Model: t.Model, Published: t.Published, Edited: t.Edited}
	v.Mission, v.MissionID, v.MissionName, v.Energy = strconv.Itoa(int(t.Mission)), t.Mission, t.Name, t.Energy
}

// workshopSource returns the starting fight of a workshop mission; an impossible start falls
// back to the draft's fight, with the reason.
func (m *module) workshopSource(c *webadmin.Ctx, v *editorView, t *workshop.FightTarget, startKind, from string) (packets.MissionRecord, []i18n.Msg, i18n.Msg) {
	var notes []i18n.Msg
	var problem i18n.Msg
	draft := func() (packets.MissionRecord, bool) {
		if !t.HasRecord {
			return packets.MissionRecord{}, false
		}
		v.SourceText = c.T("the draft's battle (%s)", c.Text(t.Source))
		return t.Record, true
	}
	var rec packets.MissionRecord
	ok := false
	switch startKind {
	case "", "place":
		if rec, ok = draft(); !ok {
			problem = tr.M("The draft has no battle yet (its template has none): start from another mission, or from an empty battle.")
		}
		startKind = "place"
	case "archive":
		if t.HasModel {
			rec, ok, v.SourceText = t.ModelRecord, true, c.T("%s (the template)", c.Text(t.ModelSource))
			for _, n := range t.ModelNotes {
				notes = append(notes, tr.M("Copy of the template: %s.", c.Text(n)))
			}
		} else {
			problem = tr.M("The template mission %s has no battle (neither handmade, nor in the archive).", t.Model)
		}
	case "mission":
		other, okID := parseInt32(from)
		v.From = from
		if !okID || other <= 0 {
			problem = tr.M("Give the id of the mission to start from (a number).")
			break
		}
		got, present, why := m.readFightRecord(other)
		switch {
		case present && why.IsZero():
			v.SourceText = c.T("the handmade battle of mission %d", other)
		case present:
			problem = why
		default:
			arch, found := archivedMission(uint32(other))
			if !found {
				problem = tr.M("Mission %d has no battle, neither handmade nor in the archive.", other)
				break
			}
			got, v.SourceText = arch, c.T("the archive's battle of mission %d", other)
			if scaled := fitWeights(&got); !scaled.IsZero() {
				notes = append(notes, scaled)
			}
		}
		if problem.IsZero() {
			rec, ok = got, true
			if rec.ScriptMonsters != nil && len(*rec.ScriptMonsters) > 0 {
				notes = append(notes, tr.M("The script monsters of mission %d are not taken over: they serve its own script.", other))
			}
			rec.ScriptMonsters = nil
		}
	case "empty":
		rec, ok, v.SourceText = packets.MissionRecord{Stages: []packets.MissionStage{{}}}, true, c.T("an empty battle")
	default:
		problem = tr.M("Unknown start: choose the draft's battle, the template's, or that of another mission.")
	}
	if !ok {
		if rec, ok = draft(); ok {
			startKind = "place"
		} else {
			rec, v.SourceText, startKind = packets.MissionRecord{Stages: []packets.MissionStage{{}}}, c.T("an empty battle"), "empty"
		}
	}
	v.StartKind = startKind
	rec.ID, rec.Name, rec.EnergyCost = packets.U32Int(v.MissionID), v.MissionName, packets.U32Int(v.Energy)
	notes = append(notes, tr.M("Workshop mission: \"Write\" keeps this battle in its draft; it goes with it at \"Publish\". Its name, its energy and its published gains are those of the mission form."))
	return rec, notes, problem
}

// saveWorkshopFight handles "Validate as a dry run" or "Write" for the fight rec of a
// workshop mission.
func (m *module) saveWorkshopFight(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v editorView, t *workshop.FightTarget,
	rec packets.MissionRecord, refs edRefs, ais map[uint32]string, op string) {
	s := m.workshopSvc()
	if rev, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64); rev != t.Revision {
		v.Errors.add("name", tr.N("This draft changed since the editor was opened (other tab, other account): nothing was saved. Reopen the editor from the page of the mission."))
		m.renderEditor(w, r, c, http.StatusConflict, v, "")
		return
	}
	if op != "save" {
		if why := s.CheckMissionFight(t, rec); why != "" {
			v.Errors = append(v.Errors, edErr{Field: problemField(why, &v.editorForm, refs, ais), Msg: why, En: true})
			m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
			return
		}
		v.Notices = append(v.Notices, c.T("The loader of handmade battles would take this battle for mission %s.", v.Mission))
		m.renderEditor(w, r, c, http.StatusOK, v, "")
		return
	}
	d, err := s.SaveMissionFight(r.Context(), actorOf(c), t.DraftID, t.Revision, rec)
	var refused *workshop.FightRefusedError
	var conflict *workshop.ConflictError
	switch {
	case errors.As(err, &refused):
		v.Errors = append(v.Errors, edErr{Field: problemField(refused.Why, &v.editorForm, refs, ais), Msg: refused.Why, En: true})
		m.renderEditor(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	case errors.As(err, &conflict):
		m.renderEditor(w, r, c, http.StatusConflict, v, c.T("This draft changed since the editor was opened: nothing was saved."))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/workshop/"+strconv.FormatInt(d.ID, 10)+"?done=battle#combat", http.StatusSeeOther)
}
