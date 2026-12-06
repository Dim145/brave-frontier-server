package workshop

// Batch UN6: repainting the model's sheet (docs/web/workshop.md § UN6; internal/unitguide). The
// guide (the model's sheet enlarged, its rectangles outlined and numbered), the layer (the
// rectangles alone, at the sheet's size) and the sheet itself are downloaded per model; the
// repainted sheet comes back attached to a unit's form (field "repaint") and is checked: same size,
// no rectangle emptied, something repainted; whatever is painted outside the rectangles is put back
// as in the model's sheet. It then takes the place of the sheet (source "repainted"), with the
// model's layout and animations (source "copy:<path>"), in the same write as the draft. Once
// published, they never change.
//
// Messages returned in an *InputError are shown in the admin pages: i18n messages.

import (
	"context"
	"errors"
	"path"
	"strings"
	"sync"

	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitguide"
)

// Repaint field and source.
const (
	// RepaintField: the repainted sheet attached to the form (and the repaint's refusals).
	RepaintField = "repaint"
	// SourceRepaint: the source of the repainted sheet.
	SourceRepaint = "repainted"
)

// The files of a model's guide (UnitGuide).
const (
	GuideImage = "guide" // the enlarged sheet, its rectangles outlined and numbered
	GuideLayer = "layer" // the rectangles alone, at the sheet's size
	GuideSheet = "sheet" // the model's sheet, to repaint
)

// RepaintSent is the repainted sheet attached to a unit's form. Report holds what the check saw
// (filled in when the repaint is accepted, for the page's message).
type RepaintSent struct {
	Name   string
	Data   []byte
	Report *unitguide.Report
}

// modelGuide is a model unit's sheet and layout, and its rectangles.
type modelGuide struct {
	Sheet, CGG []byte
	W, H       int
	Rects      []unitguide.Rect
}

// modelGuideOf returns the sheet and layout of model (game files); why says why it cannot be
// repainted (shown in the page; zero: it can).
func (s *Service) modelGuideOf(env *Env, model string) (*modelGuide, i18n.Msg) {
	if row, _ := unitModel(env, model); row == nil {
		return nil, tr.M("the template \"%s\" is not a known unit", model)
	}
	var sheetRel, cggRel string
	for _, uf := range unitFiles(env, "1", model) {
		switch uf.slot {
		case "anime":
			sheetRel = uf.model
		case "cgg":
			cggRel = uf.model
		}
	}
	read := func(rel string) ([]byte, bool) {
		if rel == "" {
			return nil, false
		}
		p, ok := s.gamePath(rel)
		if !ok {
			return nil, false
		}
		b, err := storage.ReadFile(p)
		return b, err == nil
	}
	sheet, okS := read(sheetRel)
	cgg, okC := read(cggRel)
	if !okS || !okC {
		return nil, tr.M("the sprite sheet or the frame layout of template %s are not in the game files", model)
	}
	w, h, ok := imageSize(sheet)
	if !ok {
		return nil, tr.M("the sprite sheet of template %s cannot be read", model)
	}
	rects, err := unitguide.Rects(cgg, w, h)
	switch {
	case errors.Is(err, unitguide.ErrOutside):
		return nil, tr.M("the frame layout of template %s takes parts from outside its sprite sheet: a repainted sprite sheet would not pass the validation (only the template's sprite sheet and frame layout as they are pass it)", model)
	case err != nil || len(rects) == 0:
		return nil, tr.M("the frame layout of template %s cannot be read", model)
	}
	return &modelGuide{Sheet: sheet, CGG: cgg, W: w, H: h, Rects: rects}, i18n.Msg{}
}

// guideMemo keeps the guides and layers already made (game files do not change while the server
// runs), a few of them.
var guideMemo struct {
	sync.Mutex
	m map[string][]byte
}

// UnitGuide returns file what (GuideImage, GuideLayer, GuideSheet) of the guide of model unit
// model. ErrNotFound: the model cannot be repainted, or what is unknown.
func (s *Service) UnitGuide(ctx context.Context, model, what string) ([]byte, error) {
	if what != GuideImage && what != GuideLayer && what != GuideSheet {
		return nil, ErrNotFound
	}
	g, why := s.modelGuideOf(s.env(ctx), model)
	if !why.IsZero() {
		return nil, ErrNotFound
	}
	if what == GuideSheet {
		return g.Sheet, nil
	}
	key := model + "/" + what + "/" + shaHex(g.Sheet)
	guideMemo.Lock()
	b, ok := guideMemo.m[key]
	guideMemo.Unlock()
	if ok {
		return b, nil
	}
	var err error
	if what == GuideImage {
		b, err = unitguide.Guide(g.Sheet, g.Rects)
	} else {
		b, err = unitguide.Layer(g.W, g.H, g.Rects)
	}
	if err != nil {
		return nil, err
	}
	guideMemo.Lock()
	if guideMemo.m == nil || len(guideMemo.m) >= 16 {
		guideMemo.m = map[string][]byte{}
	}
	guideMemo.m[key] = b
	guideMemo.Unlock()
	return b, nil
}

// repaintUploads returns the repainted sheet attached to unit form f (d: the draft, nil for a new
// one), checked against the model's sheet, with the model's layout and animations; all checked like
// a deposit. An *InputError carries the refusals; nothing is written here.
func (s *Service) repaintUploads(env *Env, k Kind, f Form, d *Draft, sent Sent) ([]*upload, error) {
	rp := sent.Repaint
	if k.Info().ID != unitKindID || rp == nil || len(rp.Data) == 0 {
		return nil, nil
	}
	refuse := func(msg i18n.Msg) error { return &InputError{[]FieldError{{RepaintField, msg}}} }
	slots := k.Slots(env, f)
	sheetSl, cggSl, seqSls, ok := combatSlots(slots)
	if !ok {
		return nil, refuse(tr.N("Repaint the template: this unit has no animation slots (its id is not valid, or its template is not animated by CGG and CGS)."))
	}
	combat := append([]Slot{sheetSl, cggSl}, seqSls...)
	if d != nil {
		for _, sl := range combat {
			if file, has := d.File(sl.Name); has && file.Published() {
				return nil, refuse(tr.M("Repaint rejected: \"%s\" is published, and a published file never changes (the phone has kept it). For another sprite sheet, create another unit.", sl.Label))
			}
		}
	}
	switch {
	case sent.Frames.HasFiles():
		return nil, refuse(tr.N("The repainted sprite sheet and the frame-by-frame import both make the battle animation: send one or the other."))
	case sent.Sprite != nil && (len(sent.Sprite.Data) > 0 || sent.Sprite.Generate):
		return nil, refuse(tr.N("The repainted sprite sheet and the sprite both make the battle animation: send one or the other."))
	}
	id := f.Get("id")
	for _, sf := range sent.Files {
		name := sf.Slot
		if name == "" {
			name = MatchSlot(slots, id, sf.Name)
		}
		for _, sl := range combat {
			if sl.Name == name {
				return nil, refuse(tr.M("\"%s\" goes to \"%s\", which the repaint already makes (the repainted sprite sheet, the template's frame layout and animations): send one or the other.", sf.Name, sl.Label))
			}
		}
	}
	if len(rp.Data) > MaxFileBytes {
		return nil, refuse(tr.N("The repainted sprite sheet is more than 8 MiB."))
	}
	g, why := s.modelGuideOf(env, f.Get("template"))
	if !why.IsZero() {
		return nil, refuse(tr.M("Repaint the template: %s.", why))
	}
	fixed, rep, err := unitguide.Check(g.Sheet, rp.Data, g.Rects)
	var refusal *unitguide.Refusal
	if errors.As(err, &refusal) {
		return nil, refuse(tr.M("Repaint rejected: %s.", refusal.Msg))
	} else if err != nil {
		return nil, err
	}
	var out []*upload
	add := func(sl Slot, data []byte, source string) error {
		rel, ok := cleanRel(sl.Path)
		if !ok {
			return refuse(tr.M("The target path %s is not a content path.", sl.Path))
		}
		w, h, err := checkSlotData(sl, data)
		if err != nil {
			return refuse(tr.M("%s of the repaint: %v", sl.Label, err))
		}
		sha := shaHex(data)
		if why, err := s.pathProblem(rel, sha); err != nil {
			return err
		} else if !why.IsZero() {
			return refuse(tr.M("%s: %s", sl.Label, why))
		}
		up := &upload{data: data, sha: sha, rel: rel, w: w, h: h, slot: sl.Name, source: source, name: path.Base(rel), sl: sl}
		if d != nil {
			if prev, ok := d.File(sl.Name); ok {
				up.prev = &prev
			}
		}
		out = append(out, up)
		return nil
	}
	if err := add(sheetSl, fixed, SourceRepaint); err != nil {
		return nil, err
	}
	if err := add(cggSl, g.CGG, "copy:"+cggSl.Model); err != nil {
		return nil, err
	}
	for _, sl := range seqSls {
		p, found := s.gamePath(sl.Model)
		if sl.Model == "" || !found {
			return nil, refuse(tr.M("Repaint the template: its \"%s\" animation is not in the game files.", SeqLabel(strings.TrimPrefix(sl.Name, "cgs-"))))
		}
		data, err := storage.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if err := add(sl, data, "copy:"+sl.Model); err != nil {
			return nil, err
		}
	}
	rp.Report = &rep
	return out, nil
}

// RepaintState is a unit's sheet repaint, for its page (batch UN6).
type RepaintState struct {
	// Model is the model unit; Why says why it cannot be repainted (zero: it can).
	Model string
	Why   i18n.Msg
	// W, H: its sheet; Rects, Effects: its rectangles, and those of the effects (additive).
	W, H, Rects, Effects int
	// Active: the unit's sheet comes from a repaint; Locked: a file of the combat animation is
	// published.
	Active, Locked bool
}

// UnitRepaint returns the repaint state of unit d (nil: a new one, with form f); false: not a
// unit, or it has no animation slots.
func (s *Service) UnitRepaint(ctx context.Context, d *Draft, f Form) (RepaintState, bool) {
	kind := unitKindID
	if d != nil {
		kind, f = d.Kind, d.Form
	}
	k, ok := s.Kind(kind)
	if !ok || kind != unitKindID || !s.Enabled() {
		return RepaintState{}, false
	}
	env := s.env(ctx)
	sheetSl, cggSl, seqSls, ok := combatSlots(k.Slots(env, f))
	if !ok {
		return RepaintState{}, false
	}
	st := RepaintState{Model: f.Get("template")}
	if g, why := s.modelGuideOf(env, st.Model); !why.IsZero() {
		st.Why = why
	} else {
		st.W, st.H, st.Rects = g.W, g.H, len(g.Rects)
		for _, r := range g.Rects {
			if r.Effect {
				st.Effects++
			}
		}
	}
	if d != nil {
		if file, has := d.File("anime"); has && file.Source == SourceRepaint {
			st.Active = true
		}
		for _, sl := range append([]Slot{sheetSl, cggSl}, seqSls...) {
			if file, has := d.File(sl.Name); has && file.Published() {
				st.Locked = true
			}
		}
	}
	return st, true
}
