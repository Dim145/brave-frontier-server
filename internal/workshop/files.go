package workshop

// Uploaded files (batch AT1): a file uploaded for a slot of a content (Slot) is checked (PNG
// decoded, dimensions compared with the template; CGG and CGS read by the rules of
// internal/unitanim), then kept in <balance_root>/workshop/uploads/<sha256> (through
// internal/storage), which the game does not serve. The target path is rejected if it is already
// a game file (in a content root, or a name the content index knows), or if it was published by
// the workshop with other bytes: a phone keeps a received file forever. A file identical to the
// published file is accepted (nothing is rewritten).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/jpeg"
	"image/png"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitanim"
)

// Bounds of an uploaded file.
const (
	// MaxFileBytes is the size of an uploaded file (a unit sprite sheet is under 2 MiB).
	MaxFileBytes = 8 << 20
	// maxSide is the side of an image, in pixels.
	maxSide = 4096
)

// pngMagic is the signature of a PNG; jpegMagic is the start of a JPEG (SOI, then a marker).
var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte("\xff\xd8\xff")
)

// FileError is a rejected file (the reason, for the admin).
type FileError struct{ Msg i18n.Msg }

func (e *FileError) Error() string { return e.Msg.String() }

// Unwrap returns the reason, for the reader's language (i18n.Localize).
func (e *FileError) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

func fileErr(m i18n.Msg) error { return &FileError{m} }

// checkData checks the content of a file for a slot of type typ; returns the dimensions of an
// image.
func checkData(typ string, data []byte) (w, h int, err error) {
	if len(data) == 0 {
		return 0, 0, fileErr(tr.N("The file is empty."))
	}
	if len(data) > MaxFileBytes {
		return 0, 0, fileErr(tr.M("The file is %d bytes; %d MiB at most.", len(data), MaxFileBytes>>20))
	}
	switch typ {
	case SlotPNG:
		if !bytes.HasPrefix(data, pngMagic) {
			return 0, 0, fileErr(tr.N("This is not a PNG image (no signature)."))
		}
		c, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 0, 0, fileErr(tr.M("The PNG image cannot be read: %v.", err))
		}
		if c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide {
			return 0, 0, fileErr(tr.M("The image is %d × %d pixels; %d per side at most.", c.Width, c.Height, maxSide))
		}
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return 0, 0, fileErr(tr.M("The PNG image cannot be decoded: %v.", err))
		}
		return c.Width, c.Height, nil
	case SlotJPG:
		// Batch AT7b: the battle background of a dungeon (the game's dungeon_battle_*.jpg).
		if !bytes.HasPrefix(data, jpegMagic) {
			return 0, 0, fileErr(tr.N("This is not a JPEG image (no signature)."))
		}
		c, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return 0, 0, fileErr(tr.M("The JPEG image cannot be read: %v.", err))
		}
		if c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide {
			return 0, 0, fileErr(tr.M("The image is %d × %d pixels; %d per side at most.", c.Width, c.Height, maxSide))
		}
		if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
			return 0, 0, fileErr(tr.M("The JPEG image cannot be decoded: %v.", err))
		}
		return c.Width, c.Height, nil
	case SlotCGG:
		if _, err := unitanim.ParseCGG(data); err != nil {
			return 0, 0, fileErr(tr.M("The CGG animation cannot be read: %v.", err))
		}
		return 0, 0, nil
	case SlotCGS:
		if _, err := unitanim.ParseCGS(data); err != nil {
			return 0, 0, fileErr(tr.M("The CGS sequence cannot be read: %v.", err))
		}
		return 0, 0, nil
	}
	return 0, 0, fileErr(tr.M("Unknown file type: %s.", typ))
}

// checkSlotData is checkData for slot sl, then its required dimensions (Slot.W, H: the banner and
// the background of a dungeon, batch AT7b). An image that has a safe side (Slot.SafeSide: the
// sprite sheet of a unit, batch UN3) says why it is rejected beyond maxSide; in between, it
// passes, and the validation warns (slotStates).
func checkSlotData(sl Slot, data []byte) (w, h int, err error) {
	if sl.SafeSide > 0 && sl.Type == SlotPNG && bytes.HasPrefix(data, pngMagic) {
		if c, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
			if refuse, _ := sideProblem(sl, c.Width, c.Height); !refuse.IsZero() {
				return 0, 0, &FileError{refuse}
			}
		}
	}
	if w, h, err = checkData(sl.Type, data); err != nil {
		return 0, 0, err
	}
	if sl.W > 0 && (w != sl.W || h != sl.H) {
		return 0, 0, fileErr(tr.M("The image is %d × %d pixels; it must be exactly %d × %d (those of the game).", w, h, sl.W, sl.H))
	}
	return w, h, nil
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// gamePath returns the file content/<rel> in a game root (the first that has it).
func (s *Service) gamePath(rel string) (string, bool) {
	for _, root := range s.cfg.GameRoots {
		p := filepath.Join(root, "content", filepath.FromSlash(rel))
		if st, err := storage.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

func (s *Service) gameFile(rel string) bool {
	_, ok := s.gamePath(rel)
	return ok
}

// published returns the workshop's published file content/<rel> (false: absent).
func (s *Service) published(rel string) ([]byte, bool, error) {
	b, err := storage.ReadFile(s.storedPublished(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// pathProblem says why path rel cannot receive these bytes (zero Msg: it can).
// A game file (exact path, or the same name elsewhere in the content: the server finds it by
// its name); a file published by the workshop with other bytes.
func (s *Service) pathProblem(rel, sha string) (i18n.Msg, error) {
	b, present, err := s.published(rel)
	if err != nil {
		return i18n.Msg{}, err
	}
	if present {
		if shaHex(b) != sha {
			return tr.M("content/%s is already published by the workshop with other bytes: a published file is never replaced (the phone has kept it).", rel), nil
		}
		return i18n.Msg{}, nil
	}
	if s.gameFile(rel) {
		return tr.M("content/%s is a game file: the workshop does not replace it.", rel), nil
	}
	if s.cfg.GameHasName != nil && s.cfg.GameHasName(path.Base(rel)) && !s.workshopHasName(path.Base(rel)) {
		return tr.M("A game file is already called %s: the server finds it by its name, the phone may have kept it.", path.Base(rel)), nil
	}
	return i18n.Msg{}, nil
}

// workshopHasName reports whether a file published by the workshop has this name. (The content
// index built at startup also covers the workshop root.)
func (s *Service) workshopHasName(name string) bool {
	found := false
	for _, r := range contentRootsOf(s.Root()) {
		dir := filepath.Join(r, "content")
		if _, err := storage.Stat(dir); err != nil {
			continue
		}
		_ = storage.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || found {
				return filepath.SkipAll
			}
			if !d.IsDir() && d.Name() == name {
				found = true
				return filepath.SkipAll
			}
			return nil
		})
		if found {
			return true
		}
	}
	return false
}

// Deposit uploads data for slot slot of content id (source: "upload", or
// "copy:<game path>"). Returns the kept file; a *FileError reports a rejection.
func (s *Service) Deposit(ctx context.Context, actor Actor, id int64, slot string, data []byte, source string) (*File, error) {
	slot = canonSlot(slot)
	if !s.Enabled() {
		return nil, tr.Errorf("the overlay is disabled (BF_BALANCE_ROOT empty)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, tr.Errorf("unknown kind: %s", d.Kind)
	}
	env := s.env(ctx)
	var sl *Slot
	for _, x := range k.Slots(env, d.Form) {
		if x.Name == slot {
			sl = &x
			break
		}
	}
	if sl == nil {
		return nil, fileErr(tr.M("This content has no slot \"%s\".", slot))
	}
	rel, ok := cleanRel(sl.Path)
	if !ok {
		return nil, fileErr(tr.M("The target path %q is not a content path.", sl.Path))
	}
	w, h, err := checkSlotData(*sl, data)
	if err != nil {
		return nil, err
	}
	sha := shaHex(data)
	if why, err := s.pathProblem(rel, sha); err != nil {
		return nil, err
	} else if !why.IsZero() {
		return nil, &FileError{why}
	}
	if prev, ok := d.File(slot); ok && prev.Published() && prev.SHA != sha {
		return nil, fileErr(tr.M("The file of \"%s\" is published: it is never replaced.", sl.Label))
	}
	// The pending file, once per hash.
	if err := s.writeUpload(rel, sha, data); err != nil {
		return nil, err
	}
	now := s.now().Unix()
	prev, had := d.File(slot)
	var prevp *File
	if had {
		prevp = &prev
	}
	// Batch AT5: a file that changes the form (the frames of a unit artwork).
	var nf Form
	if ff, ok := k.(FileFormer); ok && !(had && prev.SHA == sha) {
		nf = ff.FormForFile(env, d.Form, *sl, data)
	}
	// Batch UN2: the files derived from the others follow (the portrait and the thumbnail of a
	// unit, derived from its artwork), in the same write.
	gens, nf, err := s.generatedWith(env, k, d, nf, []*upload{{slot: slot, data: data}})
	if err != nil {
		return nil, err
	}
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		if err := fileRow(ctx, tx, actor, id, d.Kind+":"+d.Ident, prevp, slot, rel, sha, len(data), w, h, source, now); err != nil {
			return err
		}
		if err := genRows(ctx, tx, actor, d, gens, now); err != nil {
			return err
		}
		return s.formFromFiles(ctx, tx, actor, d, k, nf, now)
	})
	if err != nil {
		s.dropGenerated(ctx, gens, false)
		return nil, err
	}
	s.dropGenerated(ctx, gens, true)
	if had && prev.SHA != sha {
		s.dropUpload(ctx, prev.SHA)
	}
	if d, err = s.Get(ctx, id); err != nil {
		return nil, err
	}
	s.rejudge(ctx, d)
	f, _ := d.File(slot)
	return &f, nil
}

// CopyGameFile uploads for slot slot of content id a copy of the game file content/<rel>
// (variant of an existing content: the template's icon for a new token).
func (s *Service) CopyGameFile(ctx context.Context, actor Actor, id int64, slot, rel string) (*File, error) {
	clean, ok := cleanRel(rel)
	if !ok {
		return nil, fileErr(tr.M("%q is not a content path.", rel))
	}
	p, found := s.gamePath(clean)
	if !found {
		return nil, fileErr(tr.M("content/%s is not a game file.", clean))
	}
	data, err := storage.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return s.Deposit(ctx, actor, id, slot, data, "copy:"+clean)
}

// FileData returns the bytes of the file of slot slot of content id (preview): pending, or
// published.
func (s *Service) FileData(ctx context.Context, id int64, slot string) ([]byte, File, error) {
	slot = canonSlot(slot)
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, File{}, err
	}
	f, ok := d.File(slot)
	if !ok {
		return nil, File{}, ErrNotFound
	}
	b, err := storage.ReadFile(s.storedUpload(f.SHA))
	if errors.Is(err, fs.ErrNotExist) && f.Published() {
		b, _, err = s.published(f.Path)
	}
	if err != nil {
		return nil, File{}, err
	}
	return b, f, nil
}

// Image is a workshop image file under a content directory (image picker of the admin, batch
// 135).
type Image struct {
	Name      string // the file name
	DraftID   int64  // the content that uploaded it
	Slot      string // its slot (preview: /atelier/<DraftID>/fichier/<Slot>)
	Published bool
}

// Images returns the files the workshop published under content/<dir>/ (not those of its
// subdirectories), then the pending ones of content draft (0: none); each name once. Read from
// the database: a file published since startup, which the content index does not have yet, is
// included.
func (s *Service) Images(ctx context.Context, dir string, draft int64) ([]Image, error) {
	if s == nil || s.cfg.DB == nil {
		return nil, nil
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	dir = strings.Trim(dir, "/")
	var out []Image
	seen := map[string]bool{}
	for _, pass := range []bool{true, false} { // published, then pending
		for _, d := range drafts {
			for _, f := range d.Files {
				name := path.Base(f.Path)
				if path.Dir(f.Path) != dir || f.Published() != pass || seen[name] || (!pass && (draft <= 0 || d.ID != draft)) {
					continue
				}
				seen[name] = true
				out = append(out, Image{Name: name, DraftID: d.ID, Slot: f.Slot, Published: pass})
			}
		}
	}
	return out, nil
}
