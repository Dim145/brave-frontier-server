package workshop

// Batch UN5: a unit's battle animation generated from a single still image, its sprite
// (docs/web/workshop.md § UN5; internal/unitsprite). The uploaded sprite (a PNG on a transparent
// background, drawn or made by AI: maintainer decision 7) is kept in the overlay, under its digest
// (atelier/sprites/<sha256>), and named by the draft's hidden "sprite" field; its settings are
// in "sprite_settings". The sprite sheet, frame layout and sequences it makes go into their
// slots like uploaded files (source "generated:sprite"), in the same write as the draft. As long
// as they are not published, they are redone: another sprite, changed settings, or "Generate"
// (after another import, for example). Once published, they no longer change.
//
// The attack's hits are the template's (6Aou5M9r, copied as is into the unit's row, as in batch
// UN4): the lightning bolt strikes at the instant of each, and the attack lasts as long as the
// template's. The Brave Burst replays the same animation, with its own hits.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
	"bfserver/internal/unitsprite"
)

// Fields and paths of a sprite generation.
const (
	// SourceSprite is the source of the files made from the sprite.
	SourceSprite = SourceGenerated + ":sprite"
	// SpriteField is the kept sprite (its SHA-256 digest; hidden); SpriteTuneField is its
	// settings (unitsprite.Params.String; hidden, the page sets them field by field:
	// SpriteParamPrefix and the key).
	SpriteField     = "sprite"
	SpriteTuneField = "sprite_settings"
	// SpriteParamPrefix is the prefix of the settings fields in the page ("sprite_size").
	SpriteParamPrefix = "sprite_"
	// SpriteImageField is the uploaded sprite (and the rejections of the generation as a whole).
	SpriteImageField = "sprite_image"
	// SpriteDir holds the kept sprites, under the overlay.
	SpriteDir = overlay.WorkshopDir + "/sprites"
	// SpriteDirLegacy: the directory of the code before 2026-12-06, read for good.
	SpriteDirLegacy = overlay.WorkshopDirLegacy + "/sprites"
	// PreviewSprite is the preview of the kept sprite ("sprite"), or of a generated animation
	// ("sprite-idle"…).
	PreviewSprite = "sprite"
)

// spriteFields are the hidden fields the page does not always send (kept from the draft).
var spriteFields = []string{SpriteField, SpriteTuneField}

// SpriteSent is the sprite attached to a unit's form; Generate: "Generate" (redo the animation
// of the kept sprite, even with no setting changed).
type SpriteSent struct {
	Name     string
	Data     []byte
	Generate bool
}

// spriteKeep is the sprite to keep once the write is done.
type spriteKeep struct {
	sha  string
	data []byte
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// spritePath returns where the kept sprite with digest sha is written.
func (s *Service) spritePath(sha string) string {
	return filepath.Join(s.Root(), filepath.FromSlash(SpriteDir), sha+".png")
}

// spritePaths returns where the kept sprite with digest sha may be: where it is written, then
// the directory of the code before 2026-12-06.
func (s *Service) spritePaths(sha string) []string {
	return []string{s.spritePath(sha), filepath.Join(s.Root(), filepath.FromSlash(SpriteDirLegacy), sha+".png")}
}

// keepSprites keeps the images of list (a sprite, pose sheets), except those already there.
func (s *Service) keepSprites(list []*spriteKeep) error {
	for _, k := range list {
		p := s.spritePath(k.sha)
		if _, err := storage.Stat(firstExisting(s.spritePaths(k.sha)...)); err == nil {
			continue // already kept (in either directory)
		}
		if err := storage.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := storage.WriteFileAtomic(p, k.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// dropOldSprites removes the images (the sprite, the pose sheets) that form before named, when
// after no longer names them (nil: the draft is deleted) and no other content does.
func (s *Service) dropOldSprites(ctx context.Context, before, after Form) {
	named := func(f Form, sha string) bool {
		return slices.ContainsFunc(keptImageFields, func(field string) bool { return f.Get(field) == sha })
	}
	var drafts []*Draft
	for _, field := range keptImageFields {
		old := before.Get(field)
		if !shaRe.MatchString(old) || named(after, old) {
			continue
		}
		if drafts == nil {
			var err error
			if drafts, err = s.List(ctx); err != nil {
				return
			}
		}
		if slices.ContainsFunc(drafts, func(d *Draft) bool { return named(d.Form, old) || (d.Published != nil && named(d.Published, old)) }) {
			continue
		}
		for _, p := range s.spritePaths(old) { // where it is
			if err := storage.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.log.Debug("atelier: sprite not removed", "sha256", old, "error", err)
			}
		}
	}
}

// modelTiming returns the attack timing of the template unit: the instants of its hits
// (6Aou5M9r), the duration of its attack (its "atk" sequence in the game), and whether it attacks
// from its place (attack move type 3; 1 and 2 go next to the enemy).
func (s *Service) modelTiming(env *Env, model string) unitsprite.Timing {
	var t unitsprite.Timing
	row, _ := unitModel(env, model)
	if row == nil {
		return t
	}
	t.Hits = hitFrames(row.Text("6Aou5M9r"))
	t.Stays = strings.TrimSpace(row.Text("mv4o39Uz")) == "3"
	if _, names, why := modelAnimations(env, model); why.IsZero() && names["atk"] != "" {
		if p, found := s.gamePath("unit/cgs/" + names["atk"]); found {
			if b, err := storage.ReadFile(p); err == nil {
				if steps, err := unitanim.ParseCGS(b); err == nil {
					for _, x := range steps {
						t.End += max(x.Ticks, 0)
					}
				}
			}
		}
	}
	return t
}

// sameTune reports whether two settings say the same thing.
func sameTune(a, b string) bool {
	pa, ea := unitsprite.Parse(a)
	pb, eb := unitsprite.Parse(b)
	if len(ea) > 0 || len(eb) > 0 {
		return a == b
	}
	return pa == pb
}

// tuneErrors returns the settings rejections, each on its field of the page.
func tuneErrors(errs []unitsprite.ParamError) []FieldError {
	var out []FieldError
	for _, e := range errs {
		field := SpriteTuneField
		if e.Key != "" {
			field = SpriteParamPrefix + e.Key
		}
		out = append(out, FieldError{field, tr.M("Sprite, %s", e.Clause)})
	}
	return out
}

// loadSprite returns the kept sprite with digest sha, decoded; nil: no longer there.
func (s *Service) loadSprite(sha string) ([]byte, error) {
	if !shaRe.MatchString(sha) {
		return nil, fs.ErrNotExist
	}
	return storage.ReadFile(firstExisting(s.spritePaths(sha)...))
}

// spriteUploads returns a unit's battle animation generated from its sprite (the sprite
// attached to form f, otherwise the one f names), when needed: an uploaded sprite, "Generate",
// or settings changed since draft d. It puts the sprite's digest and the resolved settings in
// f; it returns the files made, checked like an upload, and the sprite to keep. An *InputError
// gives the rejections; nothing is written here.
func (s *Service) spriteUploads(env *Env, k Kind, f Form, d *Draft, sent Sent) ([]*upload, *spriteKeep, error) {
	if k.Info().ID != unitKindID {
		return nil, nil, nil
	}
	refuse := func(field string, msg i18n.Msg) error { return &InputError{[]FieldError{{field, msg}}} }
	sp := sent.Sprite
	img := sp != nil && len(sp.Data) > 0
	sha := f.Get(SpriteField)
	if !img && sha == "" {
		f[SpriteTuneField] = "" // no sprite: nothing to set
		return nil, nil, nil
	}
	var prev Form
	if d != nil {
		prev = d.Form
	}
	params, perrs := unitsprite.Parse(f.Get(SpriteTuneField))
	trigger := img || (sp != nil && sp.Generate) || prev == nil ||
		prev.Get(SpriteField) != sha || !sameTune(prev.Get(SpriteTuneField), f.Get(SpriteTuneField))
	if len(perrs) > 0 {
		return nil, nil, &InputError{tuneErrors(perrs)}
	}
	if !trigger {
		f[SpriteTuneField] = prev.Get(SpriteTuneField)
		return nil, nil, nil
	}
	slots := k.Slots(env, f)
	sheetSl, cggSl, seqSls, ok := combatSlots(slots)
	if !ok {
		return nil, nil, refuse(SpriteImageField, tr.N("From a sprite: this unit has no animation slots (its id is not valid, or its template is not animated by CGG and CGS)."))
	}
	combat := append([]Slot{sheetSl, cggSl}, seqSls...)
	if sl, yes := publishedOf(d, combat); yes {
		return nil, nil, refuse(SpriteImageField, tr.M("Generation rejected: \"%s\" is published, and a published file never changes (the phone has kept it). The sprite remakes the sprite sheet, the frame layout and all the animations: for another animation, create another unit.",
			sl.Label))
	}
	if sent.Frames.HasFiles() {
		return nil, nil, refuse(SpriteImageField, tr.N("The sprite and the frame-by-frame import both make the battle animation: send one or the other."))
	}
	if sf, sl, yes := sentTo(sent.Files, slots, combat, f.Get("id")); yes {
		return nil, nil, refuse(SpriteImageField, tr.M("\"%s\" goes to \"%s\", which the sprite already makes: send one or the other.", sf.Name, sl.Label))
	}
	var data []byte
	var keep *spriteKeep
	if img {
		if len(sp.Data) > MaxFileBytes {
			return nil, nil, refuse(SpriteImageField, tr.N("The sprite is more than 8 MiB."))
		}
		data, sha = sp.Data, shaHex(sp.Data)
		keep = &spriteKeep{sha, data}
	} else {
		b, err := s.loadSprite(sha)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, refuse(SpriteImageField, tr.N("The sprite of this unit is no longer in the overlay: send it again."))
		} else if err != nil {
			return nil, nil, err
		}
		data = b
	}
	fig, err := unitsprite.Decode(data)
	if err != nil {
		return nil, nil, refuse(SpriteImageField, tr.M("Sprite rejected: %v.", err))
	}
	res, err := unitsprite.MakeFrom(fig, params, s.modelTiming(env, f.Get("template")), seqNames(seqSls))
	if err != nil {
		field := SpriteImageField
		// The size is to reduce (err.Error() is the English text of unitsprite).
		if strings.Contains(err.Error(), " wide") || strings.Contains(err.Error(), "reduce the size") {
			field = SpriteParamPrefix + "size"
		}
		return nil, nil, refuse(field, tr.M("From a sprite: %v.", err))
	}
	out, err := s.battleUploads(d, sheetSl, cggSl, seqSls, res, SourceSprite, func(m i18n.Msg) error { return refuse(SpriteImageField, m) })
	if err != nil {
		return nil, nil, err
	}
	f[SpriteField], f[SpriteTuneField] = sha, res.Params.String()
	return out, keep, nil
}

// wayUploads returns the other ways of making a unit's battle animation, attached to the form:
// from a sprite (batch UN5), the template's sprite sheet repainted (batch UN6), from pose sheets
// (batch IG7). One at a time. It also returns the images to keep (the sprite, the sheets).
func (s *Service) wayUploads(env *Env, k Kind, f Form, d *Draft, sent Sent) ([]*upload, []*spriteKeep, error) {
	sups, sprite, serr := s.spriteUploads(env, k, f, d, sent)
	rups, rerr := s.repaintUploads(env, k, f, d, sent)
	pups, keep, perr := s.posesUploads(env, k, f, d, sent)
	if err := mergeInput(mergeInput(serr, rerr), perr); err != nil {
		return nil, nil, err
	}
	if len(sups) > 0 && len(rups) > 0 {
		return nil, nil, &InputError{[]FieldError{{RepaintField, tr.N("The repainted sprite sheet and the sprite both make the battle animation (a changed sprite setting remakes it): send one or the other.")}}}
	}
	if len(pups) > 0 && len(sups)+len(rups) > 0 {
		return nil, nil, &InputError{[]FieldError{{PosesTuneField, tr.N("The pose sheets and another way (the sprite, the repainted sprite sheet) both make the battle animation (a changed setting remakes it): send one or the other.")}}}
	}
	if sprite != nil {
		keep = append(keep, sprite)
	}
	return append(append(sups, rups...), pups...), keep, nil
}

// ---- the preview and the page ----

// spriteMemo is the last preview generation (the three animations of a tried setting are
// requested together).
var spriteMemo struct {
	sync.Mutex
	key string
	res *unitsprite.Result
}

// UnitSpritePreview returns the preview of the sprite generation of unit id: seq empty, the
// kept sprite itself; otherwise animation seq ("idle"…) generated with settings tune (empty:
// the draft's), composed as an animated PNG. Nothing is written. ErrNotFound: no unit, no
// sprite, no sequence of that name; a *FileError: rejected settings.
func (s *Service) UnitSpritePreview(ctx context.Context, id int64, seq, tune string) ([]byte, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok || d.Kind != unitKindID {
		return nil, ErrNotFound
	}
	sha := d.Form.Get(SpriteField)
	data, err := s.loadSprite(sha)
	if err != nil {
		return nil, ErrNotFound
	}
	if seq == "" {
		return data, nil
	}
	env := s.env(ctx)
	_, _, seqSls, ok := combatSlots(k.Slots(env, d.Form))
	if !ok {
		return nil, ErrNotFound
	}
	var seqs []string
	for _, sl := range seqSls {
		seqs = append(seqs, strings.TrimPrefix(sl.Name, "cgs-"))
	}
	if !strings.Contains(" "+strings.Join(seqs, " ")+" ", " "+seq+" ") {
		return nil, ErrNotFound
	}
	if strings.TrimSpace(tune) == "" {
		tune = d.Form.Get(SpriteTuneField)
	}
	params, perrs := unitsprite.Parse(tune)
	if len(perrs) > 0 {
		return nil, &FileError{perrs[0].Msg}
	}
	timing := s.modelTiming(env, d.Form.Get("template"))
	key := fmt.Sprint(sha, params, seqs, timing.Hits, timing.End)
	spriteMemo.Lock()
	res := spriteMemo.res
	if spriteMemo.key != key {
		res = nil
	}
	spriteMemo.Unlock()
	if res == nil {
		if res, err = unitsprite.Make(data, params, timing, seqs); err != nil {
			return nil, &FileError{errMsg(err)}
		}
		spriteMemo.Lock()
		spriteMemo.key, spriteMemo.res = key, res
		spriteMemo.Unlock()
	}
	sp, err := unitanim.New(res.Sheet, res.CGG)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	q, err := sp.Sequence(res.CGS[seq])
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	if seq == "atk" {
		q.Pause(attackPause)
	}
	return q.APNG(), nil
}

// SpriteState is a unit's sprite generation, for its page (batch UN5).
type SpriteState struct {
	// Has: a sprite is kept (SHA); Missing: it is named but no longer in the overlay; W, H: its
	// size, cropped to what is visible.
	Has, Missing bool
	SHA          string
	W, H         int
	// Params: the saved settings (the default ones without a sprite); Height: the proposed
	// height for the kept sprite.
	Params unitsprite.Params
	Auto   int
	// Active: the sprite sheet, the frame layout and all the sequences come from the sprite;
	// Locked: a file of the battle animation is published.
	Active, Locked bool
	// Hits: the template's hits (sixtieths); End: the duration of its attack (0: unknown).
	Hits []int
	End  int
	// Seqs: the unit's animations ("idle"…), in the template's order.
	Seqs []string
}

// UnitSprite returns the sprite generation of unit d (nil: new, from form f); false: it is not
// a unit, or it has no animation slots.
func (s *Service) UnitSprite(ctx context.Context, d *Draft, f Form) (SpriteState, bool) {
	kind := unitKindID
	if d != nil {
		kind, f = d.Kind, d.Form
	}
	k, ok := s.Kind(kind)
	if !ok || kind != unitKindID || !s.Enabled() {
		return SpriteState{}, false
	}
	env := s.env(ctx)
	sheetSl, cggSl, seqSls, ok := combatSlots(k.Slots(env, f))
	if !ok {
		return SpriteState{}, false
	}
	st := SpriteState{Params: unitsprite.Defaults()}
	t := s.modelTiming(env, f.Get("template"))
	st.Hits, st.End = t.Hits, t.End
	for _, sl := range seqSls {
		st.Seqs = append(st.Seqs, strings.TrimPrefix(sl.Name, "cgs-"))
	}
	if p, errs := unitsprite.Parse(f.Get(SpriteTuneField)); len(errs) == 0 && f.Get(SpriteTuneField) != "" {
		st.Params = p
	}
	if sha := f.Get(SpriteField); sha != "" {
		st.SHA = sha
		if b, err := s.loadSprite(sha); err == nil {
			st.Has = true
			if fig, err := unitsprite.Decode(b); err == nil {
				st.W, st.H = fig.Rect.Dx(), fig.Rect.Dy()
				st.Auto = unitsprite.AutoHeight(st.H)
			}
		} else {
			st.Missing = true
		}
	}
	if d != nil {
		st.Active = true
		for _, sl := range append([]Slot{sheetSl, cggSl}, seqSls...) {
			file, has := d.File(sl.Name)
			if !has || file.Source != SourceSprite {
				st.Active = false
			}
			if has && file.Published() {
				st.Locked = true
			}
		}
	}
	return st, true
}
