package workshop

// Batch IG7: a unit's battle animation made from pose sheets drawn by AI (docs/web/workshop.md
// § IG7; internal/unitsprite/poses.go). Three sheets, one after the other: the idle sheet (four
// breathing poses, two run poses), the attack sheet (eight moments), the effects sheet (eight
// effects on black, optional). They are generated from the draft (internal/webadmin/imagegen,
// slots "poses/<sheet>") or uploaded with its form, kept in the overlay like the sprites of batch
// UN5 (SpriteDir, under their digest) and named by hidden fields of the draft; the settings are in
// "poses_settings". As soon as the idle and the attack sheets are there, the sprite sheet, the
// frame layout and the sequences are made and go into their slots (source "generated:poses"), in
// the same write as the draft. As long as they are not published, they are redone: another sheet,
// changed settings, or "Generate".
//
// The attack is timed on the template's hits, like the sprite's; without a size, the unit is as
// tall as its build says (unitsprite.PoseParams.Tall).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
	"bfserver/internal/unitsprite"
)

// Fields and names of the pose sheets.
const (
	// SourcePoses is the source of the files made from the pose sheets.
	SourcePoses = SourceGenerated + ":poses"
	// PosesSheetPrefix and the sheet ("idle", "attack", "effects"): the kept sheet (its SHA-256
	// digest; hidden).
	PosesSheetPrefix = "poses_sheet_"
	// PosesTuneField is the settings (unitsprite.PoseParams.String; hidden, the page sets them
	// field by field: PosesParamPrefix and the key), and the rejections of the whole.
	PosesTuneField   = "poses_settings"
	PosesParamPrefix = "poses_"
	// PosesImagePrefix and the sheet: the uploaded sheet, and its rejections.
	PosesImagePrefix = "poses_image_"
	// PreviewPoses, "-" and a sequence: the preview of the animation; "-sheet-" and a sheet: the
	// sheet, reduced; "-style", "-model": the reference images of the generation.
	PreviewPoses = "poses"
	// PosesTarget and the sheet: the slot path of a sheet, for the image generation.
	PosesTarget = "poses/"
)

// posesFields are the hidden fields the page does not always send (kept from the draft).
var posesFields = []string{PosesSheetPrefix + unitsprite.SheetIdle, PosesSheetPrefix + unitsprite.SheetAttack,
	PosesSheetPrefix + unitsprite.SheetEffects, PosesTuneField}

// keptImageFields are the fields that name an image kept under SpriteDir.
var keptImageFields = append([]string{SpriteField}, posesFields[:3]...)

// PosesSent is the pose sheets attached to a unit's form, by sheet ("idle"…); Generate: "Generate"
// (redo the animation, even with nothing changed).
type PosesSent struct {
	Sheets   map[string][]byte
	Generate bool
}

// SheetTitle returns the name of a pose sheet.
func SheetTitle(kind string) i18n.Msg {
	switch kind {
	case unitsprite.SheetIdle:
		return tr.N("Idle and run sheet")
	case unitsprite.SheetAttack:
		return tr.N("Attack sheet")
	case unitsprite.SheetEffects:
		return tr.N("Effects sheet")
	}
	return tr.M("sheet %s", kind)
}

// publishedOf returns the first of the slots whose file is published in draft d.
func publishedOf(d *Draft, slots []Slot) (Slot, bool) {
	if d != nil {
		for _, sl := range slots {
			if file, has := d.File(sl.Name); has && file.Published() {
				return sl, true
			}
		}
	}
	return Slot{}, false
}

// sentTo returns the first file attached to the form that goes to one of the slots wanted (slots:
// all those of the unit; id: its id).
func sentTo(files []SentFile, slots, wanted []Slot, id string) (SentFile, Slot, bool) {
	for _, sf := range files {
		name := sf.Slot
		if name == "" {
			name = MatchSlot(slots, id, sf.Name)
		}
		for _, sl := range wanted {
			if sl.Name == name {
				return sf, sl, true
			}
		}
	}
	return SentFile{}, Slot{}, false
}

// battleUploads returns the files of res, a battle animation made by the server, for their slots:
// checked like an upload, with source source. refuse makes the refusal of a file.
func (s *Service) battleUploads(d *Draft, sheetSl, cggSl Slot, seqSls []Slot, res *unitsprite.Result, source string,
	refuse func(i18n.Msg) error) ([]*upload, error) {
	var out []*upload
	add := func(sl Slot, b []byte) error {
		rel, ok := cleanRel(sl.Path)
		if !ok {
			return refuse(tr.M("The target path %s is not a content path.", sl.Path))
		}
		w, h, err := checkSlotData(sl, b)
		if err != nil {
			return refuse(tr.M("%s: %v", sl.Label, err))
		}
		sum := shaHex(b)
		if why, err := s.pathProblem(rel, sum); err != nil {
			return err
		} else if !why.IsZero() {
			return refuse(tr.M("%s: %s", sl.Label, why))
		}
		up := &upload{data: b, sha: sum, rel: rel, w: w, h: h, slot: sl.Name, source: source, name: path.Base(rel), sl: sl}
		if d != nil {
			if prev, ok := d.File(sl.Name); ok {
				up.prev = &prev
			}
		}
		out = append(out, up)
		return nil
	}
	if err := add(sheetSl, res.Sheet); err != nil {
		return nil, err
	}
	if err := add(cggSl, res.CGG); err != nil {
		return nil, err
	}
	for _, sl := range seqSls {
		if err := add(sl, res.CGS[strings.TrimPrefix(sl.Name, "cgs-")]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// seqNames returns the names of the sequences of slots seqSls ("idle"…).
func seqNames(seqSls []Slot) []string {
	var out []string
	for _, sl := range seqSls {
		out = append(out, strings.TrimPrefix(sl.Name, "cgs-"))
	}
	return out
}

// samePoses reports whether two settings say the same thing.
func samePoses(a, b string) bool {
	pa, ea := unitsprite.ParsePoses(a)
	pb, eb := unitsprite.ParsePoses(b)
	if len(ea) > 0 || len(eb) > 0 {
		return a == b
	}
	return pa == pb
}

// posesErrors returns the settings rejections, each on its field of the page.
func posesErrors(errs []unitsprite.ParamError) []FieldError {
	var out []FieldError
	for _, e := range errs {
		field := PosesTuneField
		if e.Key != "" {
			field = PosesParamPrefix + e.Key
		}
		out = append(out, FieldError{field, tr.M("Pose sheets, %s", e.Clause)})
	}
	return out
}

// modelTall returns the height of the template's resting body (0: unknown).
func (s *Service) modelTall(env *Env, model string) int {
	g, why := s.modelGuideOf(env, model)
	if !why.IsZero() {
		return 0
	}
	_, names, _ := modelAnimations(env, model)
	p, found := s.gamePath("unit/cgs/" + names["idle"])
	if names["idle"] == "" || !found {
		return 0
	}
	cgs, err := storage.ReadFile(p)
	if err != nil {
		return 0
	}
	return unitsprite.Tall(g.Sheet, g.CGG, cgs)
}

// posesUploads returns a unit's battle animation made from its pose sheets (those attached to
// form f, otherwise those f names), when needed: a new sheet, "Generate", or settings changed
// since draft d. It puts the digests and the settings in f; it returns the files made and the
// sheets to keep (without the idle or the attack sheet, the sheets only). An *InputError gives the
// rejections; nothing is written here.
func (s *Service) posesUploads(env *Env, k Kind, f Form, d *Draft, sent Sent) ([]*upload, []*spriteKeep, error) {
	if k.Info().ID != unitKindID {
		return nil, nil, nil
	}
	refuse := func(field string, msg i18n.Msg) error { return &InputError{[]FieldError{{field, msg}}} }
	ps := sent.Poses
	if ps == nil {
		ps = &PosesSent{}
	}
	params, perrs := unitsprite.ParsePoses(f.Get(PosesTuneField))
	if len(perrs) > 0 {
		return nil, nil, &InputError{posesErrors(perrs)}
	}
	var prev Form
	if d != nil {
		prev = d.Form
	}
	named, trigger, attached := false, ps.Generate, false
	for _, kind := range unitsprite.SheetKinds {
		field := PosesSheetPrefix + kind
		named = named || f.Get(field) != ""
		trigger = trigger || f.Get(field) != prev.Get(field)
		if len(ps.Sheets[kind]) > 0 {
			attached = true
		}
	}
	tune := func() { // the settings kept: "" as long as they are the default ones, without a sheet
		if f[PosesTuneField] = params.String(); !named && !attached && params == unitsprite.PoseDefaults() {
			f[PosesTuneField] = ""
		}
	}
	if !named && !attached {
		tune()
		if ps.Generate {
			return nil, nil, refuse(PosesTuneField, tr.N("From pose sheets: the idle sheet and the attack sheet come first."))
		}
		return nil, nil, nil
	}
	if !trigger && !attached && samePoses(prev.Get(PosesTuneField), f.Get(PosesTuneField)) {
		f[PosesTuneField] = prev.Get(PosesTuneField)
		return nil, nil, nil
	}
	slots := k.Slots(env, f)
	sheetSl, cggSl, seqSls, ok := combatSlots(slots)
	if !ok {
		return nil, nil, refuse(PosesTuneField, tr.N("From pose sheets: this unit has no animation slots (its id is not valid, or its template is not animated by CGG and CGS)."))
	}
	combat := append([]Slot{sheetSl, cggSl}, seqSls...)
	if sl, yes := publishedOf(d, combat); yes {
		return nil, nil, refuse(PosesTuneField, tr.M("Pose sheets rejected: \"%s\" is published, and a published file never changes (the phone has kept it). For another animation, create another unit.", sl.Label))
	}

	// The sheets: those attached, checked, then those kept.
	set := map[string]*unitsprite.Sheet{}
	var keep []*spriteKeep
	var bad []FieldError
	for _, kind := range unitsprite.SheetKinds {
		field := PosesImagePrefix + kind
		data, sha := ps.Sheets[kind], f.Get(PosesSheetPrefix+kind)
		if len(data) > MaxFileBytes {
			bad = append(bad, FieldError{field, tr.M("%s: more than 8 MiB.", SheetTitle(kind))})
			continue
		}
		if len(data) == 0 {
			if sha == "" {
				continue
			}
			b, err := s.loadSprite(sha)
			if errors.Is(err, fs.ErrNotExist) {
				bad = append(bad, FieldError{field, tr.M("%s: no longer in the overlay, send it again.", SheetTitle(kind))})
				continue
			} else if err != nil {
				return nil, nil, err
			}
			data = b
		} else {
			sha = shaHex(data)
			keep = append(keep, &spriteKeep{sha, data})
		}
		sheet, err := unitsprite.DecodeSheet(kind, data)
		if err != nil {
			bad = append(bad, FieldError{field, tr.M("%s: %v.", SheetTitle(kind), err)})
			continue
		}
		set[kind], f[PosesSheetPrefix+kind] = sheet, sha
	}
	if len(bad) > 0 {
		return nil, nil, &InputError{bad}
	}
	tune()
	if set[unitsprite.SheetIdle] == nil || set[unitsprite.SheetAttack] == nil {
		if ps.Generate {
			return nil, nil, refuse(PosesTuneField, tr.N("From pose sheets: the idle sheet and the attack sheet are both needed to make the animation."))
		}
		return nil, keep, nil // the animation waits for the other sheet
	}
	if sent.Frames.HasFiles() {
		return nil, nil, refuse(PosesTuneField, tr.N("The pose sheets and the frame-by-frame import both make the battle animation: send one or the other."))
	}
	if sf, sl, yes := sentTo(sent.Files, slots, combat, f.Get("id")); yes {
		return nil, nil, refuse(PosesTuneField, tr.M("\"%s\" goes to \"%s\", which the pose sheets already make: send one or the other.", sf.Name, sl.Label))
	}
	res, err := unitsprite.BuildPoses(unitsprite.PoseSet{Idle: set[unitsprite.SheetIdle], Attack: set[unitsprite.SheetAttack],
		Effects: set[unitsprite.SheetEffects]}, params, s.modelTiming(env, f.Get("template")), s.modelTall(env, f.Get("template")), seqNames(seqSls))
	if err != nil {
		field := PosesTuneField
		if strings.Contains(err.Error(), "reduce the size") { // the English text of unitsprite
			field = PosesParamPrefix + "size"
		}
		return nil, nil, refuse(field, tr.M("From pose sheets: %v.", err))
	}
	ups, err := s.battleUploads(d, sheetSl, cggSl, seqSls, res, SourcePoses, func(m i18n.Msg) error { return refuse(PosesTuneField, m) })
	if err != nil {
		return nil, nil, err
	}
	return ups, keep, nil
}

// ---- the preview and the page ----

// posesMemo keeps the work of the preview: the cut sheets of the unit being set (they weigh tens
// of megabytes: let go after posesMemoFor without a request) and the last animation made (its
// three sequences are asked for together). The lock is held while they are made: one at a time.
var posesMemo struct {
	sync.Mutex
	setKey string
	set    unitsprite.PoseSet
	resKey string
	res    *unitsprite.Result
	timer  *time.Timer
}

// posesMemoFor is how long the cut sheets are kept after a preview.
const posesMemoFor = 2 * time.Minute

// posesResult returns the animation made from the kept sheets of form f with params.
func (s *Service) posesResult(env *Env, f Form, params unitsprite.PoseParams, seqs []string) (*unitsprite.Result, error) {
	timing, tall := s.modelTiming(env, f.Get("template")), s.modelTall(env, f.Get("template"))
	var shas []string
	for _, kind := range unitsprite.SheetKinds {
		shas = append(shas, f.Get(PosesSheetPrefix+kind))
	}
	if shas[0] == "" || shas[1] == "" {
		return nil, ErrNotFound
	}
	setKey := strings.Join(shas, "/")
	resKey := fmt.Sprint(setKey, params, seqs, timing.Hits, timing.End, tall)
	posesMemo.Lock()
	defer posesMemo.Unlock()
	if posesMemo.res != nil && posesMemo.resKey == resKey {
		return posesMemo.res, nil
	}
	if posesMemo.setKey != setKey {
		posesMemo.set, posesMemo.setKey = unitsprite.PoseSet{}, ""
		sheets := make([]*unitsprite.Sheet, len(shas))
		for i, sha := range shas {
			if sha == "" {
				continue
			}
			data, err := s.loadSprite(sha)
			if err != nil {
				return nil, ErrNotFound
			}
			if sheets[i], err = unitsprite.DecodeSheet(unitsprite.SheetKinds[i], data); err != nil {
				return nil, &FileError{errMsg(err)}
			}
		}
		posesMemo.set, posesMemo.setKey = unitsprite.PoseSet{Idle: sheets[0], Attack: sheets[1], Effects: sheets[2]}, setKey
	}
	if posesMemo.timer != nil {
		posesMemo.timer.Stop()
	}
	posesMemo.timer = time.AfterFunc(posesMemoFor, func() {
		posesMemo.Lock()
		defer posesMemo.Unlock()
		posesMemo.set, posesMemo.setKey = unitsprite.PoseSet{}, ""
	})
	res, err := unitsprite.BuildPoses(posesMemo.set, params, timing, tall, seqs)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	posesMemo.res, posesMemo.resKey = res, resKey
	return res, nil
}

// posesThumbSide is the longest side of a sheet shown on the page.
const posesThumbSide = 900

// UnitPosesPreview returns an image of the pose sheets of unit id: "sheet-<sheet>", a kept sheet,
// reduced; "style" and "model", the reference images of the generation; a sequence ("idle"…), the
// animation made with settings tune (empty: the draft's), composed as an animated PNG. Nothing is
// written. ErrNotFound: no unit, no such image; a *FileError: rejected settings.
func (s *Service) UnitPosesPreview(ctx context.Context, id int64, name, tune string) ([]byte, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok || d.Kind != unitKindID {
		return nil, ErrNotFound
	}
	env := s.env(ctx)
	if kind, yes := strings.CutPrefix(name, "sheet-"); yes {
		if !slices.Contains(unitsprite.SheetKinds, kind) {
			return nil, ErrNotFound
		}
		data, err := s.loadSprite(d.Form.Get(PosesSheetPrefix + kind))
		if err != nil {
			return nil, ErrNotFound
		}
		if thumb := unitsprite.SheetThumb(data, posesThumbSide); thumb != nil {
			return thumb, nil
		}
		return nil, ErrNotFound
	}
	if name == posesStyleRef || name == posesModelRef {
		return s.posesReference(env, d.Form, name)
	}
	_, _, seqSls, ok := combatSlots(k.Slots(env, d.Form))
	if !ok || !slices.Contains(seqNames(seqSls), name) {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(tune) == "" {
		tune = d.Form.Get(PosesTuneField)
	}
	params, perrs := unitsprite.ParsePoses(tune)
	if len(perrs) > 0 {
		return nil, &FileError{perrs[0].Msg}
	}
	res, err := s.posesResult(env, d.Form, params, seqNames(seqSls))
	if err != nil {
		return nil, err
	}
	sp, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	q, err := sp.Sequence(res.CGS[name])
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	if name == "atk" {
		q.Pause(attackPause)
	}
	return q.APNG(), nil
}

// PoseSheet is a pose sheet of a unit, for its page.
type PoseSheet struct {
	Kind  string
	Label i18n.Msg
	SHA   string
	// Has: kept (W × H pixels); Missing: named, but no longer in the overlay.
	Has, Missing bool
	W, H         int
}

// PosesState is a unit's animation from pose sheets, for its page (batch IG7).
type PosesState struct {
	Sheets []PoseSheet
	// Ready: the idle and the attack sheets are kept: the animation can be made.
	Ready bool
	// Params: the saved settings (the default ones without a sheet); Foot, Large: the height of the
	// unit without a size, by build; Template: that of the template's sprite, with its mount or its
	// scenery (0: unknown).
	Params                unitsprite.PoseParams
	Foot, Large, Template int
	// Active: the battle animation comes from the sheets; Locked: a file of it is published.
	Active, Locked bool
	// Hits: the template's hits (sixtieths); End: the duration of its attack (0: unknown).
	Hits []int
	End  int
	// Seqs: the unit's animations ("idle"…), in the template's order.
	Seqs []string
}

// sheetSizes remembers the size of the kept sheets, by digest.
var sheetSizes sync.Map

// UnitPoses returns the pose sheets of unit d (nil: new, from form f); false: it is not a unit, or
// it has no animation slots.
func (s *Service) UnitPoses(ctx context.Context, d *Draft, f Form) (PosesState, bool) {
	kind := unitKindID
	if d != nil {
		kind, f = d.Kind, d.Form
	}
	k, ok := s.Kind(kind)
	if !ok || kind != unitKindID || !s.Enabled() {
		return PosesState{}, false
	}
	env := s.env(ctx)
	sheetSl, cggSl, seqSls, ok := combatSlots(k.Slots(env, f))
	if !ok {
		return PosesState{}, false
	}
	tall := s.modelTall(env, f.Get("template"))
	st := PosesState{Params: unitsprite.PoseDefaults(), Template: tall, Seqs: seqNames(seqSls),
		Foot: unitsprite.PoseParams{Build: unitsprite.BuildFoot}.Tall(tall), Large: unitsprite.PoseParams{Build: unitsprite.BuildLarge}.Tall(tall)}
	t := s.modelTiming(env, f.Get("template"))
	st.Hits, st.End = t.Hits, t.End
	if p, errs := unitsprite.ParsePoses(f.Get(PosesTuneField)); len(errs) == 0 {
		st.Params = p
	}
	for _, name := range unitsprite.SheetKinds {
		sh := PoseSheet{Kind: name, Label: SheetTitle(name), SHA: f.Get(PosesSheetPrefix + name)}
		if sh.SHA != "" {
			size, known := sheetSizes.Load(sh.SHA)
			if known {
				_, err := storage.Stat(firstExisting(s.spritePaths(sh.SHA)...))
				known = err == nil
			} else if b, err := s.loadSprite(sh.SHA); err == nil {
				if cfg, err := png.DecodeConfig(bytes.NewReader(b)); err == nil {
					size, known = image.Pt(cfg.Width, cfg.Height), true
					sheetSizes.Store(sh.SHA, size)
				}
			}
			if known {
				sh.Has, sh.W, sh.H = true, size.(image.Point).X, size.(image.Point).Y
			} else {
				sh.Missing = true
			}
		}
		st.Sheets = append(st.Sheets, sh)
	}
	st.Ready = st.Sheets[0].Has && st.Sheets[1].Has
	if d != nil {
		combat := append([]Slot{sheetSl, cggSl}, seqSls...)
		_, st.Locked = publishedOf(d, combat)
		st.Active = !slices.ContainsFunc(combat, func(sl Slot) bool {
			file, has := d.File(sl.Name)
			return !has || file.Source != SourcePoses
		})
	}
	return st, true
}

// ---- the image generation ----

// The reference images made by the server for the generation of a sheet.
const (
	posesStyleRef = "style" // three game units, without their effects
	posesModelRef = "model" // the resting pose and a run pose of the kept idle sheet
)

// The game units shown for the style: those of the pilots first, slender or massive like the unit to draw; the other
// ones replace those the game files lack.
var (
	styleSmall = []string{"820808", "830858", "810808"}
	styleLarge = []string{"860578", "820418", "810808"}
)

// styleUnits returns the game units whose sprite is shown for the style of the unit of form f:
// three at most, of its build first, the evolution line of its template left out.
func (s *Service) styleUnits(env *Env, f Form) ([]string, []unitsprite.StyleUnit) {
	list := append(slices.Clone(styleSmall), styleLarge...)
	if p, _ := unitsprite.ParsePoses(f.Get(PosesTuneField)); p.Build == unitsprite.BuildLarge {
		list = append(slices.Clone(styleLarge), styleSmall...)
	}
	own := line(env, f.Get("template"))
	var ids []string
	var units []unitsprite.StyleUnit
	for _, id := range list {
		if len(units) == 3 {
			break
		}
		if slices.Contains(own, id) || slices.Contains(ids, id) {
			continue
		}
		g, why := s.modelGuideOf(env, id)
		_, names, bad := modelAnimations(env, id)
		if !why.IsZero() || !bad.IsZero() {
			continue
		}
		u := unitsprite.StyleUnit{Sheet: g.Sheet, CGG: g.CGG}
		for seq, to := range map[string]*[]byte{"idle": &u.Idle, "move": &u.Move, "atk": &u.Atk} {
			if p, found := s.gamePath("unit/cgs/" + names[seq]); names[seq] != "" && found {
				if b, err := storage.ReadFile(p); err == nil {
					*to = b
				}
			}
		}
		if u.Idle != nil {
			ids, units = append(ids, id), append(units, u)
		}
	}
	return ids, units
}

// posesReference returns reference image name ("style" or "model") of the unit of form f (PNG).
func (s *Service) posesReference(env *Env, f Form, name string) ([]byte, error) {
	var out []byte
	switch name {
	case posesStyleRef:
		_, units := s.styleUnits(env, f)
		out = unitsprite.StyleSheet(units)
	case posesModelRef:
		data, err := s.loadSprite(f.Get(PosesSheetPrefix + unitsprite.SheetIdle))
		if err != nil {
			return nil, ErrNotFound
		}
		sheet, err := unitsprite.DecodeSheet(unitsprite.SheetIdle, data)
		if err != nil {
			return nil, &FileError{errMsg(err)}
		}
		if p, _ := unitsprite.ParsePoses(f.Get(PosesTuneField)); p.Flip {
			sheet = sheet.Flipped() // the attack is drawn facing the enemy
		}
		out = sheet.Model()
	}
	if out == nil {
		return nil, ErrNotFound
	}
	return out, nil
}

// posesSizes are the sizes asked for the sheets (the pilots').
var posesSizes = map[string]image.Point{
	unitsprite.SheetIdle:    {X: 2048, Y: 1360},
	unitsprite.SheetAttack:  {X: 2304, Y: 1280},
	unitsprite.SheetEffects: {X: 2048, Y: 1024},
}

// posesTargets returns the pose sheets of unit draft d as targets of the image generation (none:
// it has no animation slots).
func (s *Service) posesTargets(env *Env, k Kind, d *Draft) []GenTarget {
	sheetSl, cggSl, seqSls, ok := combatSlots(k.Slots(env, d.Form))
	if !ok {
		return nil
	}
	_, frozen := publishedOf(d, append([]Slot{sheetSl, cggSl}, seqSls...))
	params, _ := unitsprite.ParsePoses(d.Form.Get(PosesTuneField))
	tall := params.Tall(s.modelTall(env, d.Form.Get("template")))
	var out []GenTarget
	for _, kind := range unitsprite.SheetKinds {
		size := posesSizes[kind]
		out = append(out, GenTarget{Slot: Slot{Name: "poses-" + kind, Path: PosesTarget + kind, Label: SheetTitle(kind), Type: SlotPNG},
			Sheet: kind, Attack: params.Attack, Large: params.Build == unitsprite.BuildLarge, Tall: tall, Frozen: frozen, W: size.X, H: size.Y})
	}
	return out
}

// posesReferences returns the references made by the server for sheet kind of unit draft d: for the
// attack, the unit's approved sprite (the other sheets start from its artwork); then, except for the
// effects, the style of the game.
func (s *Service) posesReferences(env *Env, d *Draft, kind string) []GenReference {
	base := "/workshop/" + fmt.Sprint(d.ID) + "/preview/" + PreviewPoses + "-"
	var out []GenReference
	if kind == unitsprite.SheetAttack {
		out = append(out, GenReference{Key: "poses:" + posesModelRef, Source: "draft:" + fmt.Sprint(d.ID) + ":poses-idle",
			Label: tr.N("This unit's sprite, from its idle sheet"), Preview: base + posesModelRef, Whole: true})
	}
	if kind != unitsprite.SheetEffects {
		if ids, units := s.styleUnits(env, d.Form); len(units) > 0 {
			out = append(out, GenReference{Key: "poses:" + posesStyleRef, Source: "sprites:" + strings.Join(ids, ","),
				Label: tr.M("The game's style: the sprites of units %s", strings.Join(ids, ", ")), Preview: base + posesStyleRef, Whole: true})
		}
	}
	return out
}

// usePoses puts candidate, a sheet drawn by AI, into draft id: checked and kept like an uploaded
// sheet; the animation is made if the idle and the attack sheets are there.
func (s *Service) usePoses(ctx context.Context, actor Actor, id int64, kind string, candidate []byte) (UseResult, error) {
	for try := 0; ; try++ {
		d, err := s.Get(ctx, id)
		if err != nil {
			return UseResult{}, err
		}
		in := Form{}
		for name, v := range d.Form {
			in[name] = v
		}
		nd, err := s.SaveWith(ctx, actor, id, d.Revision, in, Sent{Poses: &PosesSent{Sheets: map[string][]byte{kind: candidate}}})
		var conflict *ConflictError
		if errors.As(err, &conflict) && try < 3 {
			continue // saved by someone else meanwhile: again on its new state
		}
		if err != nil {
			return UseResult{}, err
		}
		size := posesSizes[kind]
		if cfg, err := png.DecodeConfig(bytes.NewReader(candidate)); err == nil {
			size = image.Pt(cfg.Width, cfg.Height)
		}
		out := UseResult{Fit: Fit{W: size.X, H: size.Y, ImageW: size.X, ImageH: size.Y, Scale: 1}, SHA: shaHex(candidate), Sheet: kind}
		file, has := nd.File("anime")
		out.Animated = has && file.Source == SourcePoses
		return out, nil
	}
}
