package workshop

// Bulk upload of the files of a content (batch UN1, docs/web/workshop.md § "Bulk upload"): from
// the creation form, and on a draft's page, the files attached to the form go to their slots in
// the same write as the draft.
//
//   - A file is stored in the slot the page gives it (its role, chosen file by file), otherwise
//     in the one its name designates: the slot's target name, with the content id replaced by
//     any number (unit_anime_10011.png goes to the sprite sheet of a unit 910011, under
//     unit_anime_910011.png).
//   - Each one passes the checks of an upload (types, sizes, game path, file published with
//     other bytes); a unit artwork recomputes its frames (FileFormer). The files together (the
//     sprite sheet, the frame layout and the animations, which compose) are validated as a dry
//     run, as after an upload.
//   - All or nothing: a rejection saves neither the draft nor any file.
//   - On request, the requested files still missing are copied from the template, in the same
//     write ("Copy from the template", batch AT5).

import (
	"context"
	"path"
	"regexp"
	"strings"

	"bfserver/internal/storage"
)

// Fields of the attached-files page.
const (
	// BulkField is the field of the files uploaded together, recognised by their name or chosen
	// role.
	BulkField = "files"
	// SlotFieldPrefix is the file field of a slot ("file_anime").
	SlotFieldPrefix = "file_"
	// CopyModelField is the "copy the missing files from the template" checkbox.
	CopyModelField = "copy_template"
)

// SentFile is a file attached to the form of a content, for a slot: the one chosen in the page
// (Slot), otherwise the one its name designates (Name, the file name on the admin's side).
type SentFile struct {
	Name, Slot string
	Data       []byte
	// Field is the page field that carried it (BulkField, or SlotFieldPrefix and the slot): its
	// rejections point to it; "": BulkField.
	Field string
}

// Sent holds the files attached to the form of a content.
type Sent struct {
	// Fields: by upload field (the icon of an item or a ticket, batch 135; the banner and the
	// background of a dungeon, batch AT7b).
	Fields map[string][]byte
	// Files: for slots (batch UN1).
	Files []SentFile
	// CopyModel: copy from the template the requested files still missing (neither sent, nor
	// uploaded, nor published, nor in the game).
	CopyModel bool
	// Frames: the frame-by-frame import of a unit's battle animation, or its settings (batch UN4,
	// unite_images.go); nil: none.
	Frames *FramesImport
	// Sprite is a unit's sprite, or "Generate" (batch UN5, unite_sprite.go); nil: none.
	Sprite *SpriteSent
	// Repaint is the model's sheet, repainted (batch UN6, unite_repeint.go); nil: none.
	Repaint *RepaintSent
	// Poses is a unit's pose sheets, or "Generate" (batch IG7, unit_poses.go); nil: none.
	Poses *PosesSent
}

// SlotPattern returns the expression of the file names that slot sl recognises: its target name,
// with the content id replaced by any number. The same syntax in Go and in JavaScript (the page
// reuses it to show the role of each file before upload), without flags: it is used ignoring case.
// "": none.
func SlotPattern(sl Slot, id string) string {
	base := path.Base(sl.Path)
	if sl.Path == "" || base == "." || base == "/" {
		return ""
	}
	q := regexp.QuoteMeta(base)
	if id != "" {
		q = strings.ReplaceAll(q, regexp.QuoteMeta(id), `\d+`)
	}
	return "^" + q + "$"
}

// MatchSlot returns the slot of slots that name designates (id: the content id); "": none, or
// several.
func MatchSlot(slots []Slot, id, name string) string {
	found := ""
	for _, sl := range slots {
		p := SlotPattern(sl, id)
		if p == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + p)
		if err != nil || !re.MatchString(name) {
			continue
		}
		if found != "" {
			return ""
		}
		found = sl.Name
	}
	return found
}

// FormSlots returns the files that form f of a new content of kind kind would request, and their
// state (game file at their path, or to be provided): the page of a new content shows them, to
// upload them with the form (batch UN1).
func (s *Service) FormSlots(ctx context.Context, kind string, f Form) ([]SlotState, error) {
	k, ok := s.Kind(kind)
	if !ok {
		return nil, ErrNotFound
	}
	if !s.Enabled() {
		return nil, nil
	}
	return s.slotStates(s.env(ctx), k, &Draft{Kind: kind, Ident: f.Get("id"), Form: f}, f)
}

// slotUploads returns the files sent for the slots of form f (d: the content, nil for a new one),
// checked like an upload; then, with copyModel, the template files of the slots still missing.
// takenPaths: the paths that upload fields already receive. Rejections: an *InputError (nothing
// is written); the uploads are sorted in slot order.
func (s *Service) slotUploads(env *Env, k Kind, f Form, d *Draft, sent []SentFile, copyModel bool, takenPaths map[string]bool) ([]*upload, error) {
	if len(sent) == 0 && !copyModel {
		return nil, nil
	}
	slots := k.Slots(env, f)
	id := f.Get("id")
	var errs []FieldError
	if len(slots) == 0 {
		if len(sent) > 0 {
			errs = append(errs, FieldError{BulkField, tr.N("The attached files have no slot: this content requests none, or its id is not valid (the file names follow the id).")})
			return nil, &InputError{errs}
		}
		return nil, nil
	}
	bySlot := map[string]Slot{}
	for _, sl := range slots {
		bySlot[sl.Name] = sl
	}
	assigned := map[string]*upload{}
	firstName := map[string]string{}
	for _, sf := range sent {
		field := sf.Field
		if field == "" {
			field = BulkField
		}
		who := sf.Name
		name := sf.Slot
		if name == "" {
			name = MatchSlot(slots, id, sf.Name)
			if name == "" {
				errs = append(errs, FieldError{field, tr.M("\"%s\": name not recognised. Choose its role in the list of files, or rename it like an expected file (%s).",
					who, expectedNames(slots))})
				continue
			}
		}
		sl, ok := bySlot[name]
		if !ok {
			errs = append(errs, FieldError{field, tr.M("\"%s\": this content has no slot \"%s\".", who, name)})
			continue
		}
		if prev := firstName[sl.Name]; prev != "" {
			errs = append(errs, FieldError{field, tr.M("Two files for \"%s\": \"%s\" and \"%s\". Keep one of them.", sl.Label, prev, sf.Name)})
			continue
		}
		firstName[sl.Name] = sf.Name
		rel, ok := cleanRel(sl.Path)
		if !ok {
			errs = append(errs, FieldError{field, tr.M("\"%s\": the target path %s is not a content path.", who, sl.Path)})
			continue
		}
		if takenPaths[rel] {
			errs = append(errs, FieldError{field, tr.M("\"%s\": \"%s\" already receives the file sent by its field.", who, sl.Label)})
			continue
		}
		w, h, err := checkSlotData(sl, sf.Data)
		if err != nil {
			errs = append(errs, FieldError{field, tr.M("\"%s\" (%s): %v", who, sl.Label, err)})
			continue
		}
		sha := shaHex(sf.Data)
		up := &upload{data: sf.Data, sha: sha, rel: rel, w: w, h: h, slot: sl.Name, source: "upload", name: sf.Name, sl: sl}
		if why, err := s.pathProblem(rel, sha); err != nil {
			return nil, err
		} else if !why.IsZero() {
			errs = append(errs, FieldError{field, tr.M("\"%s\" (%s): %s", who, sl.Label, why)})
			continue
		}
		if d != nil {
			if prev, ok := d.File(sl.Name); ok {
				if prev.Published() && prev.SHA != sha {
					errs = append(errs, FieldError{field, tr.M("\"%s\": the file of \"%s\" is published; it is never replaced.", who, sl.Label)})
					continue
				}
				up.prev = &prev
			}
		}
		assigned[sl.Name] = up
	}
	if copyModel && len(errs) == 0 {
		for _, sl := range slots {
			if assigned[sl.Name] != nil || sl.Model == "" || sl.Generated {
				continue // batch UN2: a generated file is derived from the artwork, not from the template
			}
			if d != nil {
				if _, has := d.File(sl.Name); has {
					continue
				}
			}
			rel, ok := cleanRel(sl.Path)
			if !ok || takenPaths[rel] {
				continue
			}
			if _, published, err := s.published(rel); err != nil {
				return nil, err
			} else if published || s.gameFile(rel) {
				continue
			}
			p, found := s.gamePath(sl.Model)
			if !found {
				continue
			}
			data, err := storage.ReadFile(p)
			if err != nil {
				return nil, err
			}
			w, h, err := checkSlotData(sl, data)
			if err != nil {
				errs = append(errs, FieldError{CopyModelField, tr.M("Copy from the template, %s: %v", sl.Label, err)})
				continue
			}
			sha := shaHex(data)
			if why, err := s.pathProblem(rel, sha); err != nil {
				return nil, err
			} else if !why.IsZero() {
				errs = append(errs, FieldError{CopyModelField, tr.M("Copy from the template, %s: %s", sl.Label, why)})
				continue
			}
			assigned[sl.Name] = &upload{data: data, sha: sha, rel: rel, w: w, h: h, slot: sl.Name, source: "copy:" + sl.Model, name: path.Base(sl.Model), sl: sl}
		}
	}
	if len(errs) > 0 {
		return nil, &InputError{errs}
	}
	var out []*upload
	for _, sl := range slots {
		if up := assigned[sl.Name]; up != nil {
			out = append(out, up)
		}
	}
	return out, nil
}

// expectedNames returns the names the slots recognise, for a rejection.
func expectedNames(slots []Slot) string {
	var names []string
	for _, sl := range slots {
		names = append(names, path.Base(sl.Path))
	}
	return strings.Join(names, ", ")
}

// formFromUploads sets in f the form that files ups make (the frames of a unit artwork,
// FileFormer); true if it changed.
func formFromUploads(env *Env, k Kind, f Form, ups []*upload) bool {
	ff, ok := k.(FileFormer)
	if !ok {
		return false
	}
	changed := false
	for _, up := range ups {
		if up.prev != nil && up.prev.SHA == up.sha {
			continue // the same file: nothing changes
		}
		if nf := ff.FormForFile(env, f, up.sl, up.data); nf != nil {
			for name, v := range nf {
				if f[name] != v {
					f[name], changed = v, true
				}
			}
		}
	}
	return changed
}

// mergeInput merges the field rejections (a) and the file rejections (b); another error takes
// precedence.
func mergeInput(a, b error) error {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	ia, okA := a.(*InputError)
	ib, okB := b.(*InputError)
	switch {
	case !okA:
		return a
	case !okB:
		return b
	}
	return &InputError{append(append([]FieldError{}, ia.Errors...), ib.Errors...)}
}
