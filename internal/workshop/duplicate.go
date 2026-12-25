package workshop

// Duplicate: a new draft that starts from another content of the workshop, published or not. It
// takes its values and its files, under the next free id; the files that the server makes itself
// (the portrait and the thumbnail of a unit) are made again. It goes through CreateWith, hence
// through every check of a creation.

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strconv"

	"bfserver/internal/storage"
)

// copyMark follows the name of a duplicate. The name is a text of the game, which is in English.
const copyMark = " (copy)"

var errOneAltArt = tr.Errorf("a unit of the game has one alternate artwork: change this one instead of duplicating it")

// CanDuplicate reports whether the contents of a kind can be duplicated: the alternate artwork
// of a unit of the game takes the unit's own id, which exists once.
func CanDuplicate(kind string) bool { return kind != altArtKindID }

// Duplicate creates a draft from the content id. ErrNotFound: no such content; an *InputError:
// a check refuses the copy (its template left the game, for example) and nothing is written.
func (s *Service) Duplicate(ctx context.Context, actor Actor, id int64) (*Draft, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, ErrNotFound
	}
	if !CanDuplicate(d.Kind) {
		return nil, errOneAltArt
	}
	env := s.env(ctx)
	f := Form{}
	for name, v := range d.Form {
		f[name] = v
	}
	for _, name := range slices.Concat(altHidden, spriteFields, posesFields) {
		// A withdrawal bears on the original; the animation a sprite or pose sheets made is copied
		// as files.
		delete(f, name)
	}
	if _, ok := f["name"]; ok {
		f["name"] = copyName(k, d.Form.Get("name"))
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	newID, err := s.suggestID(env, k, f, drafts)
	if err != nil {
		return nil, err
	}
	f["id"] = strconv.FormatInt(newID, 10)
	sent := Sent{Fields: map[string][]byte{}}
	for _, file := range d.Files {
		if file.Source == SourceGenerated {
			continue
		}
		data, err := s.fileBytes(file)
		if err != nil {
			return nil, err
		}
		if fd, ok := uploadFieldOf(k, d.Form, file); ok {
			sent.Fields[fd.Name] = data
		} else {
			sent.Files = append(sent.Files, SentFile{Name: path.Base(file.Path), Slot: file.Slot, Data: data})
		}
	}
	out, err := s.CreateWith(ctx, actor, d.Kind, f, sent)
	if err != nil {
		return nil, err
	}
	// An artwork that arrives sets its own frames: those of the original come back.
	if _, ok := k.(FileFormer); ok && len(sent.Files) > 0 {
		nf := Form{}
		for name, v := range out.Form {
			nf[name] = v
		}
		changed := false
		for name, v := range f {
			if nf[name] != v {
				nf[name], changed = v, true
			}
		}
		if changed {
			return s.Save(ctx, actor, out.ID, out.Revision, nf)
		}
	}
	return out, nil
}

// copyName marks a name as a copy, within the length of its field.
func copyName(k Kind, name string) string {
	limit := 64
	for _, fd := range k.Info().Fields {
		if fd.Name == "name" && fd.Max > 0 {
			limit = fd.Max
		}
	}
	r := []rune(name)
	if n := limit - len(copyMark); n > 0 && len(r) > n {
		r = r[:n]
	}
	return string(r) + copyMark
}

// uploadFieldOf returns the field of the form that names file: its name follows the id.
func uploadFieldOf(k Kind, f Form, file File) (Field, bool) {
	for _, fd := range UploadFields(k) {
		if v := f.Get(fd.Name); v != "" && fd.Images+"/"+v == file.Path {
			return fd, true
		}
	}
	return Field{}, false
}

// fileBytes returns the bytes of a file of a content, waiting or published.
func (s *Service) fileBytes(file File) ([]byte, error) {
	b, err := storage.ReadFile(s.storedUpload(file.SHA))
	if !errors.Is(err, fs.ErrNotExist) {
		return b, err
	}
	b, ok, err := s.published(file.Path)
	if err == nil && !ok {
		err = fileErr(tr.M("The file %s of this content is no longer on the server: upload it again first.", file.Path))
	}
	return b, err
}
