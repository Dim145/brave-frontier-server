package workshop

// Batch UN4: a unit's battle animation imported frame by frame (docs/web/workshop.md § UN4): for
// each animation (idle, walk, attack), a GIF, an APNG, a series of PNGs or an Aseprite export
// (sheet and JSON, its tags). internal/unitframes makes the sprite sheet, the frame layout (one
// piece per frame, the anchor on the ground under the unit) and the sequences out of them; they
// enter their slots like uploaded files (source "imported", "imported:<format>" for a sequence),
// in the same write as the draft. As long as they are not published, they can be replaced
// (another import) or tuned: the anchor and the durations of an imported animation are changed
// in its sequence, without sending the frames again. Once published, they no longer change.
//
// The attack hits: those of the template unit (6Aou5M9r of unit_mst, copied as is into the unit's
// row, with the effect the game plays on them, unit_hit.go) are kept, not realigned on the length
// of the imported attack. They are
// battle data (the damage split, the sparks between units, the BC drops), and the "game's"
// Brave Bursts have their own, in skill_mst, which the workshop does not change: realigning the
// attack alone would put it out of step with the Brave Burst, which replays the same animation.
// The page shows the moments of the hits so the drawing can be timed on them, and says when the
// imported attack ends before the last hit (the game does so for 123 of its 2,132 units: the
// last damage lands after the animation).

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"image"
	"path"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
	"bfserver/internal/unitframes"
)

// Fields of the frame-by-frame import page.
const (
	// SourceImported is the source of a file made by the import ("imported:<format>" for the
	// sequence of an animation: the format of its frames).
	SourceImported = "imported"
	// FramesField holds the rejections of the whole import (sheet too large, a published file).
	FramesField = "frame_by_frame"
	// FramesFilesPrefix, FramesTicksPrefix, FramesTagPrefix: per animation ("images_idle"): its
	// files, its durations, its Aseprite tag.
	FramesFilesPrefix = "images_"
	FramesTicksPrefix = "durations_"
	FramesTagPrefix   = "label_"
	// FramesScaleField is the enlargement of the frames (1 to 4, nearest neighbour).
	FramesScaleField = "scale"
	// FramesTunePrefix: the settings of an imported animation: setting_<seq>_x, _y (the anchor in
	// the composed frame), _durations.
	FramesTunePrefix = "setting_"
)

// FramesImport is the frame-by-frame import attached to a unit's form.
type FramesImport struct {
	// Seqs: per sequence ("idle"): its files, its durations, its tag.
	Seqs map[string]FramesInput
	// Scale: the enlargement ("", "1" to "4").
	Scale string
	// Tune: the settings of the already imported animations, per sequence.
	Tune map[string]FramesTune
}

// FramesInput holds an animation's files, its durations ("6" or "6, 6, 10"; empty: those of the
// file), the Aseprite tag (empty: the one bearing the sequence's name).
type FramesInput struct {
	Files []unitframes.File
	Ticks string
	Tag   string
}

// FramesTune holds the settings of an imported animation: the anchor (x, y in the composed frame
// of the preview) and the durations of its frames.
type FramesTune struct{ X, Y, Ticks string }

// HasFiles reports whether frames are uploaded (an import, not just settings).
func (fi *FramesImport) HasFiles() bool {
	if fi == nil {
		return false
	}
	for _, in := range fi.Seqs {
		if len(in.Files) > 0 {
			return true
		}
	}
	return false
}

// HasGIF reports whether a GIF is among the uploaded frames (its warning).
func (fi *FramesImport) HasGIF() bool {
	if fi == nil {
		return false
	}
	for _, in := range fi.Seqs {
		for _, f := range in.Files {
			if bytes.HasPrefix(f.Data, []byte("GIF8")) {
				return true
			}
		}
	}
	return false
}

// Imported reports whether the file comes from the frame-by-frame import (batch UN4).
func (f File) Imported() bool {
	return f.Source == SourceImported || strings.HasPrefix(f.Source, SourceImported+":")
}

// ImportFormat returns the format of the frames of an imported animation ("gif", "apng", "png",
// "aseprite"); "": not an imported animation.
func (f File) ImportFormat() string {
	format, _ := strings.CutPrefix(f.Source, SourceImported+":")
	if format == f.Source {
		return ""
	}
	return format
}

// SeqLabel returns the name of a unit animation sequence, inside a sentence ("idle"); an
// unknown sequence: its code.
func SeqLabel(seq string) i18n.Msg {
	switch seq {
	case "idle":
		return tr.N("idle")
	case "move":
		return tr.N("walk")
	case "atk":
		return tr.N("attack")
	}
	return plain(seq)
}

// SeqTitle is SeqLabel at the start of a sentence ("Idle").
func SeqTitle(seq string) i18n.Msg {
	switch seq {
	case "idle":
		return tr.N("Idle")
	case "move":
		return tr.N("Walk")
	case "atk":
		return tr.N("Attack")
	}
	return plain(upperFirst(seq))
}

// upperFirst: "idle" → "Idle".
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// combatSlots returns the slots of a unit's battle animation: the sprite sheet, the frame layout,
// one sequence per animation (in the template's order); false: some are missing.
func combatSlots(slots []Slot) (sheet, cgg Slot, seqs []Slot, ok bool) {
	var hasSheet, hasCgg bool
	for _, sl := range slots {
		switch {
		case sl.Name == "anime":
			sheet, hasSheet = sl, true
		case sl.Name == "cgg":
			cgg, hasCgg = sl, true
		case strings.HasPrefix(sl.Name, "cgs-"):
			seqs = append(seqs, sl)
		}
	}
	return sheet, cgg, seqs, hasSheet && hasCgg && len(seqs) > 0
}

// frameUploads returns the frame-by-frame import (batch UN4) attached to form f of a unit (d: the
// content, nil for a new one): the sprite sheet, the frame layout and the sequences made from the
// frames, or the settings of the already imported animations; checked like an upload. An
// *InputError reports the rejections; nothing is written here.
func (s *Service) frameUploads(env *Env, k Kind, f Form, d *Draft, sent Sent) ([]*upload, error) {
	fi := sent.Frames
	if fi == nil || k.Info().ID != unitKindID {
		return nil, nil
	}
	slots := k.Slots(env, f)
	if fi.HasFiles() {
		return s.importFrames(env, f, d, slots, fi, sent.Files)
	}
	return s.tuneFrames(env, k, d, slots, fi)
}

// importFrames returns the battle animation files made from the frames of fi.
func (s *Service) importFrames(env *Env, f Form, d *Draft, slots []Slot, fi *FramesImport, others []SentFile) ([]*upload, error) {
	refuse := func(field string, msg i18n.Msg) error { return &InputError{[]FieldError{{field, msg}}} }
	sheetSl, cggSl, seqSls, ok := combatSlots(slots)
	if !ok {
		return nil, refuse(FramesField, tr.N("Frame-by-frame import: this unit has no animation slots (its id is not valid, or its template is not animated by CGG and CGS)."))
	}
	combat := append([]Slot{sheetSl, cggSl}, seqSls...)
	if d != nil {
		for _, sl := range combat {
			if file, has := d.File(sl.Name); has && file.Published() {
				return nil, refuse(FramesField, tr.M("Frame-by-frame import rejected: \"%s\" is published, and a published file never changes (the phone has kept it). The import remakes the sprite sheet, the frame layout and all the animations: for another animation, create another unit.",
					sl.Label))
			}
		}
	}
	id := f.Get("id")
	for _, sf := range others {
		name := sf.Slot
		if name == "" {
			name = MatchSlot(slots, id, sf.Name)
		}
		for _, sl := range combat {
			if sl.Name == name {
				return nil, refuse(FramesField, tr.M("\"%s\" goes to \"%s\", which the frame-by-frame import already makes: send one or the other.", sf.Name, sl.Label))
			}
		}
	}
	scale := 1
	if v := strings.TrimSpace(fi.Scale); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > unitframes.MaxScale {
			return nil, refuse(FramesScaleField, tr.M("Magnification: from 1 to %d times.", unitframes.MaxScale))
		}
		scale = n
	}
	var errs []FieldError
	// The files of each animation, read.
	srcs := map[string]*unitframes.Source{}
	for _, sl := range seqSls {
		seq := strings.TrimPrefix(sl.Name, "cgs-")
		in := fi.Seqs[seq]
		if len(in.Files) == 0 {
			continue
		}
		if big := slices.IndexFunc(in.Files, func(f unitframes.File) bool { return len(f.Data) > MaxFileBytes }); big >= 0 {
			errs = append(errs, FieldError{FramesFilesPrefix + seq, tr.M("%s: \"%s\" is more than %d MiB.", SeqTitle(seq), in.Files[big].Name, MaxFileBytes>>20)})
			continue
		}
		src, err := unitframes.Decode(in.Files)
		if err != nil {
			errs = append(errs, FieldError{FramesFilesPrefix + seq, tr.M("%s: %v.", SeqTitle(seq), err)})
			continue
		}
		srcs[seq] = src
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	// The animation of each sequence: its frames, otherwise a tag of an Aseprite export
	// uploaded for another one; only the walk can be missing (it reuses idle).
	type chosen struct {
		seq, format string
		clip        *unitframes.Clip
	}
	var clips []chosen
	for _, sl := range seqSls {
		seq := strings.TrimPrefix(sl.Name, "cgs-")
		in := fi.Seqs[seq]
		tag := strings.TrimSpace(in.Tag)
		label := SeqTitle(seq)
		var c *unitframes.Clip
		format := ""
		if src := srcs[seq]; src != nil {
			format = src.Format
			if src.Clip != nil {
				c = src.Clip
				if tag != "" {
					errs = append(errs, FieldError{FramesTagPrefix + seq, tr.M("%s: a tag only serves an Aseprite export.", label)})
					continue
				}
			} else {
				ex := src.Export
				var t unitframes.Tag
				var found bool
				switch {
				case tag != "":
					t, found = ex.Tag(tag)
				case len(ex.Tags) == 0:
					found = true // all the frames
				default:
					t, found = ex.TagFor(seq)
				}
				if !found {
					msg := tr.M("%s: the export has no tag \"%s\".", label, cmp.Or(tag, seq))
					if len(ex.Tags) > 0 {
						msg = tr.M("%s: the export has no tag \"%s\"; it has %s. Write the one of the %s.", label, cmp.Or(tag, seq), ex.TagNames(), SeqLabel(seq))
					}
					errs = append(errs, FieldError{FramesTagPrefix + seq, msg})
					continue
				}
				c = ex.Clip(t)
			}
		} else {
			// An Aseprite export uploaded for another animation, which has its tag.
			var seen *unitframes.Export
			for _, other := range seqSls {
				src := srcs[strings.TrimPrefix(other.Name, "cgs-")]
				if src == nil || src.Export == nil {
					continue
				}
				seen = src.Export
				var t unitframes.Tag
				var found bool
				if tag != "" {
					t, found = src.Export.Tag(tag)
				} else {
					t, found = src.Export.TagFor(seq)
				}
				if found {
					c, format = src.Export.Clip(t), unitframes.FormatAseprite
					break
				}
			}
			if c == nil && tag != "" {
				msg := tr.M("%s: no Aseprite export has a tag \"%s\".", label, tag)
				if seen != nil && len(seen.Tags) > 0 {
					msg = tr.M("%s: the export has no tag \"%s\"; it has %s.", label, tag, seen.TagNames())
				}
				errs = append(errs, FieldError{FramesTagPrefix + seq, msg})
				continue
			}
		}
		if c == nil && seq == "move" {
			for _, ch := range clips {
				if ch.seq == "idle" {
					c, format = ch.clip, ch.format // the walk reuses idle
				}
			}
		}
		if c == nil {
			errs = append(errs, FieldError{FramesFilesPrefix + seq, tr.M("%s: no frame. The import remakes the sprite sheet and the frame layout, so each animation comes from it (only the walk can be missing: it reuses idle). An Aseprite export sent once serves all the animations whose tag it has.",
				label)})
			continue
		}
		c = &unitframes.Clip{W: c.W, H: c.H, Frames: slices.Clone(c.Frames)}
		ticks, err := unitframes.ParseTicks(in.Ticks)
		if err == nil {
			err = c.Retime(ticks)
		}
		if err != nil {
			errs = append(errs, FieldError{FramesTicksPrefix + seq, tr.M("%s, durations: %v.", label, err)})
			continue
		}
		if c, err = c.Scaled(scale); err != nil {
			errs = append(errs, FieldError{FramesScaleField, tr.M("%s: %v.", label, err)})
			continue
		}
		clips = append(clips, chosen{seq, format, c})
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	// The anchor: the bottom of the character in the first frame of the first animation (idle);
	// an animation with another canvas takes its own.
	var ref *unitframes.Clip
	var refAnchor image.Point
	var seqs []unitframes.Seq
	for _, ch := range clips {
		a, ok := ch.clip.Anchor()
		if !ok {
			errs = append(errs, FieldError{FramesFilesPrefix + ch.seq, tr.M("%s: nothing visible (all the frames are transparent).", SeqTitle(ch.seq))})
			continue
		}
		if ref == nil {
			ref, refAnchor = ch.clip, a
		} else if ch.clip.W == ref.W && ch.clip.H == ref.H {
			a = refAnchor
		}
		seqs = append(seqs, unitframes.Seq{Name: ch.seq, Clip: ch.clip, Anchor: a})
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	res, err := unitframes.Build(seqs)
	if err != nil {
		var se *unitframes.SeqError
		if errors.As(err, &se) {
			return nil, refuse(FramesFilesPrefix+se.Seq, tr.M("%s: %v.", SeqTitle(se.Seq), se.Err))
		}
		return nil, refuse(FramesField, tr.M("Frame-by-frame import: %v.", err))
	}
	formats := map[string]string{}
	for _, ch := range clips {
		formats[ch.seq] = ch.format
	}
	var out []*upload
	add := func(sl Slot, data []byte, source string) error {
		rel, ok := cleanRel(sl.Path)
		if !ok {
			return refuse(FramesField, tr.M("The target path %s is not a content path.", sl.Path))
		}
		w, h, err := checkSlotData(sl, data)
		if err != nil {
			return refuse(FramesField, tr.M("%s made by the import: %v", sl.Label, err))
		}
		sha := shaHex(data)
		if why, err := s.pathProblem(rel, sha); err != nil {
			return err
		} else if !why.IsZero() {
			return refuse(FramesField, tr.M("%s: %s", sl.Label, why))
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
	if err := add(sheetSl, res.Sheet, SourceImported); err != nil {
		return nil, err
	}
	if err := add(cggSl, res.CGG, SourceImported); err != nil {
		return nil, err
	}
	for _, sl := range seqSls {
		seq := strings.TrimPrefix(sl.Name, "cgs-")
		if err := add(sl, res.CGS[seq], SourceImported+":"+formats[seq]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// tuneFrames writes the settings of content d's imported animations (the anchor, the durations)
// into their sequences; those that do not change, or are published, stay as they are.
func (s *Service) tuneFrames(env *Env, k Kind, d *Draft, slots []Slot, fi *FramesImport) ([]*upload, error) {
	if d == nil || len(fi.Tune) == 0 {
		return nil, nil
	}
	_, _, seqSls, ok := combatSlots(slots)
	if !ok {
		return nil, nil
	}
	data := s.slotData(env, k, d, false)
	cgg, okC := data("cgg")
	if !okC {
		return nil, nil
	}
	frames, err := unitanim.ParseCGG(cgg)
	if err != nil {
		return nil, nil // validation reports it
	}
	var errs []FieldError
	var out []*upload
	for _, sl := range seqSls {
		seq := strings.TrimPrefix(sl.Name, "cgs-")
		tune, asked := fi.Tune[seq]
		file, has := d.File(sl.Name)
		if !asked || !has || !file.Imported() || file.Published() {
			continue
		}
		cur, ok := data(sl.Name)
		if !ok {
			continue
		}
		label := SeqTitle(seq)
		next := cur
		field := FramesTunePrefix + seq
		if l, err := unitanim.Measure(frames, cur); err == nil && (strings.TrimSpace(tune.X) != "" || strings.TrimSpace(tune.Y) != "") {
			x, errX := strconv.Atoi(strings.TrimSpace(tune.X))
			y, errY := strconv.Atoi(strings.TrimSpace(tune.Y))
			switch {
			case errX != nil || errY != nil:
				errs = append(errs, FieldError{field + "_x", tr.M("%s, anchor: x and y, two integer numbers of pixels.", label)})
				continue
			case abs(x) > unitframes.MaxCanvas || abs(y) > unitframes.MaxCanvas:
				errs = append(errs, FieldError{field + "_x", tr.M("%s, anchor: %d per side at most around the image.", label, unitframes.MaxCanvas)})
				continue
			}
			if p := image.Pt(x, y); p != l.Origin {
				if next, err = unitframes.Shift(next, l.Origin.X-p.X, l.Origin.Y-p.Y); err != nil {
					errs = append(errs, FieldError{field + "_x", tr.M("%s: %v.", label, err)})
					continue
				}
			}
		}
		if v := strings.TrimSpace(tune.Ticks); v != "" {
			ticks, err := unitframes.ParseTicks(v)
			if err == nil {
				var now []int
				if now, err = unitframes.Ticks(next); err == nil && !slices.Equal(ticks, now) && !(len(ticks) == 1 && allEqual(now, ticks[0])) {
					next, err = unitframes.Retime(next, ticks)
				}
			}
			if err != nil {
				errs = append(errs, FieldError{field + "_durations", tr.M("%s, durations: %v.", label, err)})
				continue
			}
		}
		if bytes.Equal(next, cur) {
			continue
		}
		rel, ok := cleanRel(sl.Path)
		if !ok {
			continue
		}
		sha := shaHex(next)
		if why, err := s.pathProblem(rel, sha); err != nil {
			return nil, err
		} else if !why.IsZero() {
			errs = append(errs, FieldError{field + "_x", tr.M("%s: %s", label, why)})
			continue
		}
		prev := file
		out = append(out, &upload{data: next, sha: sha, rel: rel, slot: sl.Name, source: file.Source, name: path.Base(rel), sl: sl, prev: &prev})
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	return out, nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func allEqual(v []int, x int) bool {
	for _, n := range v {
		if n != x {
			return false
		}
	}
	return true
}

// ---- what the page shows ----

// FramesState is a unit's frame-by-frame import, for its page (batch UN4).
type FramesState struct {
	Seqs []FramesSeq
	// Hits: the moments of the attack hits (6Aou5M9r of the template unit, kept), in
	// sixtieths from the start of the animation; ModelAttack: the duration of the template's attack
	// (0: unknown).
	Hits        []int
	ModelAttack int
	// Burst: the hits of the chosen Brave Burst (skill_mst), BurstName its name.
	Burst     []int
	BurstName string
	// Imported: at least one animation comes from the import; Locked: a file of the battle
	// animation is published (no more import).
	Imported, Locked bool
	// The imported sprite sheet: its dimensions; Images: the rows of the frame layout.
	SheetW, SheetH, Images int
}

// FramesSeq is an animation of the unit.
type FramesSeq struct {
	Name  string
	Label i18n.Msg
	// Format: the format of its imported frames ("": not imported); Published: its sequence is
	// published (no more tuning).
	Format    string
	Published bool
	// Ticks: the durations of its steps; Total: their sum.
	Ticks []int
	Total int
	// Layout: the composed frame (the anchor is at Origin in it); Composed: it composes.
	Layout   unitanim.Layout
	Composed bool
}

// hitFrames returns the moments of a hits column ("26:50:2:2,44:30:2:2": moment, damage share,
// …), sorted.
func hitFrames(v string) []int {
	var out []int
	for _, part := range strings.Split(v, ",") {
		first, _, _ := strings.Cut(strings.TrimSpace(part), ":")
		if n, err := strconv.Atoi(strings.TrimSpace(first)); err == nil && n >= 0 {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// UnitFrames returns the frame-by-frame import of unit d (nil: new, from form f); false: it is
// not a unit, or it has no animation slots.
func (s *Service) UnitFrames(ctx context.Context, d *Draft, f Form) (FramesState, bool) {
	kind := unitKindID
	if d != nil {
		kind, f = d.Kind, d.Form
	}
	k, ok := s.Kind(kind)
	if !ok || kind != unitKindID || !s.Enabled() {
		return FramesState{}, false
	}
	env := s.env(ctx)
	_, _, seqSls, ok := combatSlots(k.Slots(env, f))
	if !ok {
		return FramesState{}, false
	}
	var st FramesState
	model := f.Get("template")
	if row, _ := unitModel(env, model); row != nil {
		st.Hits = hitFrames(row.Text("6Aou5M9r"))
		if _, names, why := modelAnimations(env, model); why.IsZero() && names["atk"] != "" {
			if p, found := s.gamePath("unit/cgs/" + names["atk"]); found {
				if b, err := storage.ReadFile(p); err == nil {
					if steps, err := unitanim.ParseCGS(b); err == nil {
						for _, x := range steps {
							st.ModelAttack += max(x.Ticks, 0)
						}
					}
				}
			}
		}
	}
	if bb := f.Get("bb"); bb != "" {
		if t, err := env.unitTable(skillTable); err == nil {
			if r, ok := t.row(bb); ok {
				st.Burst, st.BurstName = hitFrames(r.Text("6Aou5M9r")), r.Text(colSkillName)
			}
		}
	}
	var frames []unitanim.Frame
	var data func(string) ([]byte, bool)
	if d != nil {
		data = s.slotData(env, k, d, false)
		if cgg, ok := data("cgg"); ok {
			frames, _ = unitanim.ParseCGG(cgg)
		}
		for _, name := range []string{"anime", "cgg"} {
			if file, has := d.File(name); has && file.Imported() {
				st.Imported = true
				if name == "anime" {
					st.SheetW, st.SheetH = file.Width, file.Height
				}
			}
			if file, has := d.File(name); has && file.Published() {
				st.Locked = true
			}
		}
		st.Images = len(frames)
	}
	for _, sl := range seqSls {
		seq := strings.TrimPrefix(sl.Name, "cgs-")
		fs := FramesSeq{Name: seq, Label: SeqLabel(seq)}
		if d != nil {
			if file, has := d.File(sl.Name); has {
				fs.Format, fs.Published = file.ImportFormat(), file.Published()
				if file.Published() {
					st.Locked = true
				}
				if file.Imported() {
					st.Imported = true
				}
			}
			if cgs, ok := data(sl.Name); ok && frames != nil {
				fs.Ticks, _ = unitframes.Ticks(cgs)
				for _, t := range fs.Ticks {
					fs.Total += max(t, 0)
				}
				if l, err := unitanim.Measure(frames, cgs); err == nil {
					fs.Layout, fs.Composed = l, true
				}
			}
		}
		st.Seqs = append(st.Seqs, fs)
	}
	return st, true
}
