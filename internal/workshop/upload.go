package workshop

// The icon sent with the form (batch 135, docs/web/workshop.md § "Icon sent with the form"): for
// a field that allows it (Field.Upload: the icon of an item, of a ticket), a PNG attached to the
// creation or edit form. It goes through the checks of an upload (PNG decoded, size and sides
// bounded; dimensions compared to those of the template, warning only); its name is derived
// from the id and its content (<Upload><id>_<first 8 characters of the SHA-256>.png): a
// published file is never replaced, and a name the phone has kept is never reused for other
// bytes. The field takes this name and the file enters the icon's slot, in the same
// transaction as the draft: a rejection saves nothing.

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// UploadSuffix is the suffix of the file field of an upload field ("icon" → "icon_file").
const UploadSuffix = "_file"

// UploadField returns the first field of kind k that accepts a file sent with the form (the
// icon of an item or of a ticket; the banner of a dungeon).
func UploadField(k Kind) (Field, bool) {
	if fs := UploadFields(k); len(fs) > 0 {
		return fs[0], true
	}
	return Field{}, false
}

// UploadFields returns the fields of kind k that accept a file sent with the form, in form
// order (batch AT7b: the banner and the background of a dungeon).
func UploadFields(k Kind) []Field {
	var out []Field
	for _, fd := range k.Info().Fields {
		if fd.Upload != "" && fd.Images != "" {
			out = append(out, fd)
		}
	}
	return out
}

// UploadName returns the name of the file data sent for field fd of a content with id id.
func UploadName(fd Field, id string, data []byte) string {
	return fd.Upload + id + "_" + shaHex(data)[:8] + fd.FileExt()
}

// uploadRefusal returns the rejection of a file sent for field fd, for the reason why.
func uploadRefusal(fd Field, why any) i18n.Msg {
	if fd.Name == "icon" {
		return tr.M("Icon sent rejected: %s", why)
	}
	return tr.M("File sent for \"%s\" rejected: %s", fd.Label, why)
}

// upload is a file sent with the form, checked, on its way to its slot.
type upload struct {
	field Field
	data  []byte
	sha   string
	rel   string // relative to content/
	w, h  int
	// slot: its slot (stage); prev: the file the slot already has (nil: none).
	slot string
	prev *File
	// Batch UN1, a file attached for a slot (envoi.go): source ("upload", or
	// "copy:<game path>"), the name of the file on the administrator's side, the slot.
	source, name string
	sl           Slot
}

// src returns the recorded source of the file ("upload" by default).
func (up *upload) src() string {
	if up.source == "" {
		return "upload"
	}
	return up.source
}

// prepareUploads checks the sent files (by field name; nil: none) and puts their name in the
// fields of f. A rejection is an error of the file field; an id that is not a number leaves
// the field as it is (the id error is enough).
func prepareUploads(k Kind, f Form, files map[string][]byte) ([]*upload, []FieldError) {
	var ups []*upload
	var errs []FieldError
	names := slices.Sorted(maps.Keys(files))
	fields := UploadFields(k)
	for _, name := range names {
		data := files[name]
		if data == nil {
			continue
		}
		i := slices.IndexFunc(fields, func(fd Field) bool { return fd.Name == name })
		if i < 0 {
			errs = append(errs, FieldError{"", tr.N("This kind of content receives no file with its form: upload it in \"Files\".")})
			continue
		}
		fd := fields[i]
		typ := fd.FileType
		if typ == "" {
			typ = SlotPNG
		}
		w, h, err := checkData(typ, data)
		if err != nil {
			errs = append(errs, FieldError{fd.Name + UploadSuffix, uploadRefusal(fd, err)})
			continue
		}
		id := f.Get("id")
		if n, err := strconv.ParseInt(id, 10, 64); err != nil || n < 0 || strconv.FormatInt(n, 10) != id {
			continue
		}
		fileName := UploadName(fd, id, data)
		f[fd.Name] = fileName
		ups = append(ups, &upload{field: fd, data: data, sha: shaHex(data), rel: fd.Images + "/" + fileName, w: w, h: h})
	}
	return ups, errs
}

// stage finds the slot of the upload among those of form f, checked like an upload (game
// path, file published with other bytes, required dimensions); the file then enters the
// pending store (once per hash). Sets up.slot and up.prev; an *InputError means a rejection.
func (s *Service) stage(env *Env, k Kind, f Form, d *Draft, up *upload) error {
	refuse := func(msg i18n.Msg) error {
		return &InputError{[]FieldError{{up.field.Name + UploadSuffix, uploadRefusal(up.field, msg)}}}
	}
	var slot *Slot
	for _, sl := range k.Slots(env, f) {
		if sl.Path == up.rel {
			slot = &sl
			break
		}
	}
	if slot == nil {
		return refuse(tr.M("no slot targets content/%s.", up.rel))
	}
	if slot.W > 0 && (up.w != slot.W || up.h != slot.H) {
		return refuse(tr.M("the image is %d × %d pixels; it must be exactly %d × %d (those of the game).", up.w, up.h, slot.W, slot.H))
	}
	if why, err := s.pathProblem(up.rel, up.sha); err != nil {
		return err
	} else if !why.IsZero() {
		return refuse(why)
	}
	if d != nil {
		if prev, ok := d.File(slot.Name); ok {
			if prev.Published() && prev.SHA != up.sha {
				return refuse(tr.M("the file of \"%s\" is published: it is never replaced.", slot.Label))
			}
			up.prev = &prev
		}
	}
	if err := s.writeUpload(up.rel, up.sha, up.data); err != nil {
		return err
	}
	up.slot = slot.Name
	return nil
}

// writeUpload writes the pending file with hash sha (nothing if it is already there).
func (s *Service) writeUpload(rel, sha string, data []byte) error {
	dp := s.uploadPath(sha)
	if _, err := storage.Stat(s.storedUpload(sha)); err == nil {
		return nil // already there (in either directory)
	}
	if err := storage.MkdirAll(filepath.Dir(dp), 0o755); err != nil {
		return err
	}
	if err := storage.WriteFileAtomic(dp, data, 0o644); err != nil {
		return tr.Errorf("upload of %s: %v", rel, err)
	}
	return nil
}

// fileRow records, in tx, the file sha (already in the pending store) for slot slot of
// content draftID (prev: the file it already has, nil otherwise), and its audit. The same
// file: nothing changes.
func fileRow(ctx context.Context, tx *db.Tx, actor Actor, draftID int64, target string, prev *File, slot, rel, sha string,
	size, w, h int, source string, now int64) error {
	if prev != nil {
		if prev.SHA == sha {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_workshop_files SET path = $1, sha256 = $2, size = $3, width = $4, height = $5,"+
			" source = $6, created_at = $7, created_by = $8 WHERE id = $9 AND published_at = 0;",
			rel, sha, size, w, h, source, now, actor.ID, prev.ID); err != nil {
			return err
		}
	} else if _, err := tx.Exec(ctx, "INSERT INTO admin_workshop_files(draft_id, slot, path, sha256, size, width, height, source,"+
		" created_at, created_by) VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);",
		draftID, slot, rel, sha, size, w, h, source, now, actor.ID); err != nil {
		return err
	}
	after := map[string]any{"slot": slot, "sha256": sha, "size": size, "source": source}
	if w > 0 {
		after["dimensions"] = strconv.Itoa(w) + "x" + strconv.Itoa(h)
	}
	_, err := audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.file.upload", TargetKind: "file",
		TargetID: "content/" + rel, Summary: i18n.Encode(tr.M("file uploaded for %s", target)), After: after}))
	return err
}
