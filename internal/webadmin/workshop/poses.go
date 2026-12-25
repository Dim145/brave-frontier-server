package workshop

// A unit's battle animation made from pose sheets (batch IG7, docs/web/workshop.md § "IG7"): in the
// "Images and animations" step, the "From AI pose sheets" mode: the three sheets (idle and run,
// attack, effects), each generated from the draft (internal/webadmin/imagegen) or uploaded with the
// form; the settings, the kind of attack first; the template's hits the attack is timed on; on the
// draft, the preview of the three animations, which follows the tried settings (nothing is saved
// before "Make and save" or "Save the draft").

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/unitsprite"
	core "bfserver/internal/workshop"
)

// posesView is a unit's "From AI pose sheets" mode.
type posesView struct {
	New bool
	// Ready: the idle and the attack sheets are kept; Active: the battle animation comes from the
	// sheets; Locked: a file of the animation is published; CanWrite: the fields are offered.
	Ready, Active, Locked, CanWrite bool
	Sheets                          []poseSheetView
	Seqs                            []spriteSeqView
	// The field values (those sent, after a rejection).
	Size, Build, Attack, Advance, Reach, Lift, Effects, Light, Outline string
	Flip                                                               bool
	SizeHint, BuildHint                                                string
	// Err: the rejections, by setting key, "image_<sheet>" and "settings" (the rest).
	Err      map[string]string
	HitsText string
	EndText  string
	Ruler    *rulerView
}

// poseSheetView is a sheet of the mode.
type poseSheetView struct {
	Kind, Title, Hint string
	Optional          bool
	Has, Missing      bool
	W, H              int
	// Src: the kept sheet, reduced; Generate: the AI generation form for it ("": not offered);
	// Wait: it would be, once the idle sheet is there.
	Src, Generate string
	Wait          bool
	Err           string
}

// Errs counts the rejected fields of the mode.
func (p *posesView) Errs() int {
	if p == nil {
		return 0
	}
	return len(p.Err)
}

// posesTune returns the settings of the pose sheets sent by the page (poses_<key>); false: none.
func posesTune(values url.Values) (string, bool) {
	return tuneOf(values, core.PosesParamPrefix, unitsprite.PoseKeys)
}

// posesSent returns the sheets attached to a unit's form (poses_image_<sheet>), and "Make"
// (poses_generate); nil: neither.
func posesSent(r *http.Request) (*core.PosesSent, error) {
	ps := &core.PosesSent{Sheets: map[string][]byte{}, Generate: r.PostFormValue("poses_generate") != ""}
	for _, kind := range unitsprite.SheetKinds {
		_, data, err := attachedImage(r, core.PosesImagePrefix+kind)
		if err != nil {
			return nil, err
		}
		if len(data) > 0 {
			ps.Sheets[kind] = data
		}
	}
	if !ps.Generate && len(ps.Sheets) == 0 {
		return nil, nil
	}
	return ps, nil
}

// posesOf returns the "From AI pose sheets" mode of unit d (nil: new, from form form); nil: it is
// not a unit, or it has no animation slots.
func (m *module) posesOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *posesView {
	if v.Info.ID != "unit" || !v.Enabled {
		return nil
	}
	st, ok := m.svc().UnitPoses(r.Context(), d, form)
	if !ok {
		return nil
	}
	pv := &posesView{New: d == nil, Ready: st.Ready, Active: st.Active, Locked: st.Locked, CanWrite: v.CanWrite, Err: map[string]string{}}
	p := st.Params
	if p.Height > 0 {
		pv.Size = strconv.Itoa(p.Height)
	}
	pv.Build, pv.Attack, pv.Flip, pv.Advance, pv.Reach = p.Build, p.Attack, p.Flip, strconv.Itoa(p.Advance), strconv.Itoa(p.Reach)
	pv.Lift, pv.Effects, pv.Light, pv.Outline = strconv.Itoa(p.Lift), strconv.Itoa(p.Effects), strconv.Itoa(p.Light), strconv.Itoa(p.Outline)
	if r.Method == http.MethodPost {
		if _, posted := posesTune(r.PostForm); posted {
			get := func(key string) string { return strings.TrimSpace(r.PostFormValue(core.PosesParamPrefix + key)) }
			pv.Size, pv.Build, pv.Attack, pv.Advance, pv.Reach, pv.Lift = get("size"), get("build"), get("attack"), get("advance"), get("reach"), get("lift")
			pv.Effects, pv.Light, pv.Outline, pv.Flip = get("effects"), get("light"), get("outline"), get("flip") != ""
		}
	}
	for _, key := range append([]string{"settings"}, unitsprite.PoseKeys...) {
		if e := v.ErrFor(core.PosesParamPrefix + key); e != "" {
			pv.Err[key] = e
		}
	}
	base := ""
	if d != nil {
		base = "/workshop/" + strconv.FormatInt(d.ID, 10) + "/preview/" + core.PreviewPoses + "-"
	}
	hints := map[string]string{
		unitsprite.SheetIdle:    v.tx(tr.N("Six poses of the whole character on a transparent background: four of a slow breathing, then two of a run (always the last two).")),
		unitsprite.SheetAttack:  v.tx(tr.N("Eight moments of one attack, four per row, starting from the battle stance and coming back to it, on a transparent background.")),
		unitsprite.SheetEffects: v.tx(tr.N("Eight effects on flat black, four per row: their light is added to the scene. Without this sheet, the attack has no effects.")),
	}
	for _, sh := range st.Sheets {
		sv := poseSheetView{Kind: sh.Kind, Title: v.tx(sh.Label), Hint: hints[sh.Kind], Optional: sh.Kind == unitsprite.SheetEffects,
			Has: sh.Has, Missing: sh.Missing, W: sh.W, H: sh.H, Err: v.ErrFor(core.PosesImagePrefix + sh.Kind)}
		if sv.Err != "" {
			pv.Err["image_"+sh.Kind] = sv.Err
		}
		if sh.Has && base != "" {
			sv.Src = base + "sheet-" + sh.Kind + "?v=" + sh.SHA[:12]
		}
		if v.Gen != nil && v.CanWrite {
			sv.Generate = v.Gen.Slots["poses-"+sh.Kind]
			if sh.Kind == unitsprite.SheetAttack && !st.Sheets[0].Has && sv.Generate != "" {
				sv.Generate, sv.Wait = "", true
			}
		}
		pv.Sheets = append(pv.Sheets, sv)
	}
	pv.SizeHint = v.tx(tr.M("Empty: %d on foot, %d mounted or massive. The game shows it at half size.", st.Foot, st.Large))
	if st.Template > 0 {
		pv.BuildHint = v.tx(tr.M("The template's sprite is %d pixels high, its mount and its scenery included.", st.Template))
	}
	if len(st.Hits) > 0 {
		pv.HitsText = listText(v, st.Hits)
	}
	if st.End > 0 {
		pv.EndText = ticksText(v, st.End)
	}
	if base != "" && st.Ready {
		for _, seq := range st.Seqs {
			pv.Seqs = append(pv.Seqs, spriteSeqView{Name: seq, Title: v.tx(core.SeqTitle(seq)), Src: base + seq})
		}
	}
	hits, end, marks := rulerOf(st.Hits, st.End)
	pv.Ruler = &rulerView{Title: v.tx(tr.M("The attack, from 0 to %d sixtieths: the blows land at %s", end, listText(v, hits))), Marks: marks}
	return pv
}

// posesDone returns the page code after a save that made the animation from the sheets ("poses"),
// or that kept a sheet ("poses-sheet"); "" otherwise.
func posesDone(before, after *core.Draft) string {
	if madeBy(before, after, core.SourcePoses) {
		return "poses"
	}
	for _, kind := range unitsprite.SheetKinds {
		sha, was := after.Form.Get(core.PosesSheetPrefix+kind), ""
		if before != nil {
			was = before.Form.Get(core.PosesSheetPrefix + kind)
		}
		if sha != "" && sha != was {
			return "poses-sheet"
		}
	}
	return ""
}
