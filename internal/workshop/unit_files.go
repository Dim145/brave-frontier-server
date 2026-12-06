package workshop

// A unit's files together (batch AT5): the sprite sheet, the frame layout and the animations
// must compose (internal/unitanim, like the public site), otherwise the content is rejected; the
// preview of the battle animation and of the artwork in the draft's page; the one-click copy of
// the template's files (a variant).

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
)

// SafeSheetSide is the safe side of a unit's sprite sheet (batch UN3, maintainer's decision of
// 2026-11-28). Beyond it, the sheet is accepted with a warning; beyond maxSide (4,096), rejected.
// The client checks nothing: a sheet the phone's graphics card does not load closes it on
// entering battle (seen on the emulator at 16,384; an old phone often stops at 4,096). No sprite
// sheet of the game is wider than 2,048 (only one, 2,080 high). a private study
// § 3.
const SafeSheetSide = 2048

// sheetRefusal returns the rejection of a sprite sheet of w × h pixels, larger than maxSide.
func sheetRefusal(w, h int) i18n.Msg {
	return tr.M("The sprite sheet is %d × %d pixels: 4,096 per side at most. Beyond, the game closes without a message when entering the battle on a phone whose graphics card does not load such a large image. Pack the parts tighter, or reduce them: 2,048 per side is the safe size.",
		w, h)
}

// sheetWarning returns the warning for a sprite sheet of w × h pixels, larger than SafeSheetSide.
func sheetWarning(w, h int) i18n.Msg {
	return tr.M("Warning (the publication stays allowed): the sprite sheet is %d × %d pixels, more than 2,048 per side, the safe size, that of the game's sprite sheets. A phone whose graphics card does not load such a large image will close the game when entering the battle.",
		w, h)
}

// sideProblem returns what the safe side of slot sl says of an image of w × h pixels: refuse
// (beyond maxSide) or warn (beyond sl.SafeSide); nothing otherwise.
func sideProblem(sl Slot, w, h int) (refuse, warn i18n.Msg) {
	switch {
	case sl.SafeSide <= 0:
	case w > maxSide || h > maxSide:
		return sheetRefusal(w, h), i18n.Msg{}
	case w > sl.SafeSide || h > sl.SafeSide:
		return i18n.Msg{}, sheetWarning(w, h)
	}
	return i18n.Msg{}, i18n.Msg{}
}

// CheckFiles: the sprite sheet is not larger than maxSide (batch UN3); the sheet and the frame
// layout compose (unitanim); the frame layout does not pick outside the sheet (except the
// template's files as is: the game serves them that way, seven game units have such files); each
// animation composes. A missing file: nothing to say here (validation says it is incomplete).
func (k unitKind) CheckFiles(env *Env, f Form, data func(string) ([]byte, bool)) []i18n.Msg {
	sheet, okS := data("anime")
	cgg, okC := data("cgg")
	if !okS || !okC {
		return nil
	}
	if w, h, ok := imageSize(sheet); ok && (w > maxSide || h > maxSide) {
		return []i18n.Msg{sheetRefusal(w, h)}
	}
	sprite, err := unitanim.New(sheet, cgg)
	if err != nil {
		return []i18n.Msg{tr.M("The sprite sheet and the frame layout do not compose: %v.", err)}
	}
	var out []i18n.Msg
	frames, _ := unitanim.ParseCGG(cgg)
	w, h, _ := imageSize(sheet)
	outside, first := 0, i18n.Msg{}
	for i, fr := range frames {
		for j, p := range fr.Parts {
			if p.Page != 0 || p.Opacity <= 0 || p.Src.Empty() {
				continue
			}
			if p.Src.Min.X < 0 || p.Src.Min.Y < 0 || p.Src.Max.X > w || p.Src.Max.Y > h {
				if outside == 0 {
					first = tr.M("frame %d, part %d: %d,%d, %d × %d", i+1, j+1, p.Src.Min.X, p.Src.Min.Y, p.Src.Dx(), p.Src.Dy())
				}
				outside++
			}
		}
	}
	if outside > 0 && !k.modelPair(env, f, sheet, cgg) {
		out = append(out, tr.M("The frame layout picks outside the sprite sheet (%d part(s); the first one, %s, in a sprite sheet of %d × %d): the sprite sheet is not made for this frame layout.",
			outside, first, w, h))
	}
	for _, sl := range k.Slots(env, f) {
		seq, ok := strings.CutPrefix(sl.Name, "cgs-")
		if !ok {
			continue
		}
		cgs, present := data(sl.Name)
		if !present {
			continue
		}
		if _, err := sprite.Sequence(cgs); err != nil {
			out = append(out, tr.M("The \"%s\" animation does not compose with the frame layout: %v.", seq, err))
		}
	}
	return out
}

// modelPair reports whether the sprite sheet and the frame layout are, byte for byte, the
// template's.
func (k unitKind) modelPair(env *Env, f Form, sheet, cgg []byte) bool {
	same := 0
	for _, sl := range k.Slots(env, f) {
		if (sl.Name != "anime" && sl.Name != "cgg") || sl.Model == "" {
			continue
		}
		p, ok := env.s.gamePath(sl.Model)
		if !ok {
			return false
		}
		b, err := storage.ReadFile(p)
		if err != nil {
			return false
		}
		want := sheet
		if sl.Name == "cgg" {
			want = cgg
		}
		if string(b) != string(want) {
			return false
		}
		same++
	}
	return same == 2
}

// slotData returns the bytes of slot slot of content d: its file (pending or published),
// otherwise the game file at its path; withModel: otherwise the template's one (preview of a
// draft that does not have its files yet).
func (s *Service) slotData(env *Env, k Kind, d *Draft, withModel bool) func(string) ([]byte, bool) {
	slots := k.Slots(env, d.Form)
	return func(name string) ([]byte, bool) {
		for _, sl := range slots {
			if sl.Name != name {
				continue
			}
			if file, ok := d.File(name); ok {
				b, err := storage.ReadFile(s.storedUpload(file.SHA))
				if errors.Is(err, fs.ErrNotExist) {
					b, _, err = s.published(file.Path)
				}
				return b, err == nil && b != nil
			}
			if rel, ok := cleanRel(sl.Path); ok {
				if b, present, err := s.published(rel); err == nil && present {
					return b, true
				}
				if p, found := s.gamePath(rel); found {
					b, err := storage.ReadFile(p)
					return b, err == nil
				}
			}
			if withModel && sl.Model != "" {
				if p, found := s.gamePath(sl.Model); found {
					b, err := storage.ReadFile(p)
					return b, err == nil
				}
			}
			return nil, false
		}
		return nil, false
	}
}

// filesProblems returns what kind k says about d's files together (FilesChecker), and what it
// checks at validation only (JudgeChecker, the key of a dungeon).
func (s *Service) filesProblems(env *Env, k Kind, d *Draft) []i18n.Msg {
	var out []i18n.Msg
	if fc, ok := k.(FilesChecker); ok {
		out = fc.CheckFiles(env, d.Form, s.slotData(env, k, d, false))
	}
	if jc, ok := k.(JudgeChecker); ok {
		out = append(out, jc.JudgeProblems(env, d.Form)...)
	}
	return out
}

// Previews of a unit.
const (
	PreviewIllustration = "illustration"
	// attackPause is the pause after an attack replayed in a loop (0.7 s, like the public
	// site).
	attackPause = 42
)

// UnitPreview returns the preview what of a workshop unit: "illustration" (the whole artwork),
// or a sequence of its battle animation ("idle", "atk", "move") composed as an animated PNG. Its
// files, otherwise the template's. ErrNotFound: no unit, no sequence of that name; a *FileError:
// the files do not compose.
func (s *Service) UnitPreview(ctx context.Context, id int64, what string) ([]byte, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok || d.Kind != unitKindID {
		return nil, ErrNotFound
	}
	env := s.env(ctx)
	data := s.slotData(env, k, d, true)
	if what == PreviewIllustration {
		b, ok := data("ills-full")
		if !ok {
			return nil, ErrNotFound
		}
		return b, nil
	}
	cgs, ok := data("cgs-" + what)
	if !ok {
		return nil, ErrNotFound
	}
	sheet, okS := data("anime")
	cgg, okC := data("cgg")
	if !okS || !okC {
		return nil, ErrNotFound
	}
	sprite, err := unitanim.New(sheet, cgg)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	seq, err := sprite.Sequence(cgs)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	if what == "atk" {
		seq.Pause(attackPause)
	}
	return seq.APNG(), nil
}

// UnitPreviewSequences returns the sequences of a workshop unit's animation (those its template
// names), in order: what the previews are made of.
func (s *Service) UnitPreviewSequences(ctx context.Context, d *Draft) []string {
	k, ok := s.Kind(d.Kind)
	if !ok || d.Kind != unitKindID {
		return nil
	}
	var out []string
	for _, sl := range k.Slots(s.env(ctx), d.Form) {
		if seq, ok := strings.CutPrefix(sl.Name, "cgs-"); ok {
			out = append(out, seq)
		}
	}
	return out
}

// IllustrationSize returns the dimensions of a workshop unit's artwork (its own, otherwise the
// template's); false: none.
func (s *Service) IllustrationSize(ctx context.Context, d *Draft) (int, int, bool) {
	k, ok := s.Kind(d.Kind)
	if !ok || d.Kind != unitKindID {
		return 0, 0, false
	}
	b, ok := s.slotData(s.env(ctx), k, d, true)("ills-full")
	if !ok {
		return 0, 0, false
	}
	return imageSize(b)
}

// CopyModelFiles copies from the template each file missing from content id (neither uploaded,
// nor published, nor in the game at its path): a variant in one click. Checked like an upload;
// all or nothing, in a transaction; the form follows (the frames of the template's artwork).
// Returns the number of files copied; a *FileError reports a rejection.
func (s *Service) CopyModelFiles(ctx context.Context, actor Actor, id int64) (int, error) {
	if !s.Enabled() {
		return 0, tr.Errorf("the overlay is disabled (BF_BALANCE_ROOT empty)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return 0, tr.Errorf("unknown kind: %s", d.Kind)
	}
	env := s.env(ctx)
	type copied struct {
		sl         Slot
		rel, sha   string
		data       []byte
		w, h       int
		sourcePath string
	}
	var todo []copied
	for _, sl := range k.Slots(env, d.Form) {
		if sl.Model == "" || sl.Generated {
			continue // batch UN2: a generated file is taken from the artwork, not from the template
		}
		if _, has := d.File(sl.Name); has {
			continue
		}
		rel, ok := cleanRel(sl.Path)
		if !ok {
			continue
		}
		if _, published, err := s.published(rel); err != nil {
			return 0, err
		} else if published || s.gameFile(rel) {
			continue
		}
		p, found := s.gamePath(sl.Model)
		if !found {
			continue
		}
		data, err := storage.ReadFile(p)
		if err != nil {
			return 0, err
		}
		w, h, err := checkSlotData(sl, data)
		if err != nil {
			return 0, fileErr(tr.M("%s: %v", sl.Label, err))
		}
		sha := shaHex(data)
		if why, err := s.pathProblem(rel, sha); err != nil {
			return 0, err
		} else if !why.IsZero() {
			return 0, fileErr(tr.M("%s: %s", sl.Label, why))
		}
		todo = append(todo, copied{sl: sl, rel: rel, sha: sha, data: data, w: w, h: h, sourcePath: sl.Model})
	}
	if len(todo) == 0 {
		return 0, fileErr(tr.N("No file to copy: each requested file is already uploaded, published or in the game, or the template has none."))
	}
	for _, c := range todo {
		if err := s.writeUpload(c.rel, c.sha, c.data); err != nil {
			return 0, err
		}
	}
	nf := d.Form
	if ff, ok := k.(FileFormer); ok {
		for _, c := range todo {
			if g := ff.FormForFile(env, nf, c.sl, c.data); g != nil {
				nf = g
			}
		}
	}
	// Batch UN2: the portrait and the thumbnail taken from the copied artwork, in the same write.
	var ups []*upload
	for _, c := range todo {
		ups = append(ups, &upload{slot: c.sl.Name, data: c.data})
	}
	gens, gf, err := s.generatedWith(env, k, d, nf, ups)
	if err != nil {
		for _, c := range todo {
			s.dropUpload(ctx, c.sha)
		}
		return 0, err
	}
	if gf != nil {
		nf = gf
	}
	now := s.now().Unix()
	target := d.Kind + ":" + d.Ident
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		for _, c := range todo {
			if err := fileRow(ctx, tx, actor, id, target, nil, c.sl.Name, c.rel, c.sha, len(c.data), c.w, c.h, "copy:"+c.sourcePath, now); err != nil {
				return err
			}
		}
		if err := genRows(ctx, tx, actor, d, gens, now); err != nil {
			return err
		}
		return s.formFromFiles(ctx, tx, actor, d, k, nf, now)
	})
	if err != nil {
		for _, c := range todo {
			s.dropUpload(ctx, c.sha)
		}
		s.dropGenerated(ctx, gens, false)
		return 0, err
	}
	s.dropGenerated(ctx, gens, true)
	if d, err = s.Get(ctx, id); err == nil {
		s.rejudge(ctx, d)
	}
	return len(todo), nil
}

// formFromFiles applies, in tx, the form nf that uploaded files give content d (the frames of an
// artwork, FileFormer); nothing if it does not change.
func (s *Service) formFromFiles(ctx context.Context, tx *db.Tx, actor Actor, d *Draft, k Kind, nf Form, now int64) error {
	if nf == nil || nf.Equal(d.Form) {
		return nil
	}
	res, err := tx.Exec(ctx, "UPDATE admin_workshop_drafts SET form = $1, revision = revision + 1, updated_at = $2, updated_by = $3"+
		" WHERE id = $4 AND revision = $5;", nf.encode(), now, actor.ID, d.ID, d.Revision)
	if err != nil {
		return err
	}
	if res.AffectedRows() != 1 {
		return &ConflictError{Revision: d.Revision}
	}
	_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.draft.update", TargetKind: "workshop",
		TargetID: d.Kind + ":" + d.Ident, Summary: i18n.Encode(tr.M("%s %s: artwork frames following the uploaded file", k.Info().Label, d.Ident)),
		Before: d.Form, After: nf}))
	return err
}
