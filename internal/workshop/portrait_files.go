package workshop

// Batch UN2: the battle portrait and the thumbnail of a unit taken from its artwork, stored in
// their slots like uploaded files (source "generated"): the validation, the publication, the MCP
// tools and the pages see them like the others. They are redone on every write that changes the
// artwork, the square, the element or the "generated" choice (creation, save, upload, "Copy from
// the template"); a published file is never redone.
//
// The element frame of the thumbnail is taken from the game's thumbnails, on demand, once per
// element (cmd_cadres of illus.py): no game file in git or in the image.

import (
	"context"
	"image"
	"math"
	"path"
	"slices"
	"sort"
	"strconv"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/storage"
)

// Sources of a unit portrait or thumbnail ("portrait" and "thumbnail" fields).
const (
	SourceGenerated = "generated" // taken from the artwork by the square (default)
	SourceSent      = "sent"      // uploaded or copied by the admin; "": likewise (before UN2)
)

// Bounds of the extraction of an element frame.
const (
	// frameSamples is the number of game thumbnails read per element; frameMinSamples: below it, no
	// frame (the common background of too few images is not the frame).
	frameSamples    = 120
	frameMinSamples = 8
	// frameSpread is the color standard deviation below which a pixel belongs to the frame;
	// frameAlpha: its minimum median opacity.
	frameSpread = 18
	frameAlpha  = 200
)

// thumbFrame is the thumbnail frame of an element: the ring (opaque where it is), and the outside
// (the rounded corners, the margin), transparent in the game's thumbnails.
type thumbFrame struct {
	ring    *image.NRGBA
	outside []bool
}

// frameCache holds the element frames taken from the game's thumbnails (nil: none, for lack of
// thumbnails).
type frameCache struct {
	mu     sync.Mutex
	frames map[string]*thumbFrame
	// proposals holds the rule's proposal per artwork hash (the pages show it on every display);
	// only a few.
	proposals map[string]Proposal
	order     []string
}

// elementFrame returns the thumbnail frame of element element ("1" to "6"), taken on the first
// request from up to 120 game thumbnails of this element (frameOfThumbs), then kept. Nil: none
// (fewer than eight game thumbnails).
func (s *Service) elementFrame(env *Env, element string) *thumbFrame {
	return s.elementFrameOf(env, element, "")
}

// elementFrameOf is elementFrame for the thumbnails whose name ends with suffix before ".png":
// "" (unit_ills_thum_<id>.png), or "_100" (the second thumbnail of some units, its frame lighter;
// lot AA5: the alternate artwork of such a unit has one too).
func (s *Service) elementFrameOf(env *Env, element, suffix string) *thumbFrame {
	if !validElement(element) {
		return nil
	}
	c := &s.frames
	c.mu.Lock()
	defer c.mu.Unlock()
	if fr, ok := c.frames[element+suffix]; ok {
		return fr
	}
	if c.frames == nil {
		c.frames = map[string]*thumbFrame{}
	}
	fr := s.extractFrame(env, element, suffix)
	c.frames[element+suffix] = fr
	if fr == nil {
		s.log.Info("atelier: no element frame (too few game thumbnails)", "element", element, "suffix", suffix)
	} else {
		s.log.Info("atelier: element frame taken from the game thumbnails", "element", element, "suffix", suffix)
	}
	return fr
}

// extractFrame returns the frame of element element (see elementFrameOf). The ordinary frame is
// taken from the units below 100000 (the oldest, all framed alike); the "_100" one from every unit
// that has such a thumbnail.
func (s *Service) extractFrame(env *Env, element, suffix string) *thumbFrame {
	t, err := env.unitTable(unitTable)
	if err != nil || element == "" {
		return nil
	}
	var ids []int
	for _, r := range t.rows {
		if r.Text(colUnitElement) != element {
			continue
		}
		if n, err := strconv.Atoi(r.Text(colUnitID)); err == nil && n > 0 && (n < 100000 || suffix != "") {
			ids = append(ids, n)
		}
	}
	sort.Ints(ids)
	var stack []*image.NRGBA
	for _, id := range ids {
		if len(stack) >= frameSamples {
			break
		}
		p, ok := s.gamePath("unit/img/unit_ills_thum_" + strconv.Itoa(id) + suffix + ".png")
		if !ok {
			continue
		}
		b, err := storage.ReadFile(p)
		if err != nil {
			continue
		}
		img, err := decodeNRGBA(b)
		if err != nil || img.Rect.Dx() != ThumbSide || img.Rect.Dy() != ThumbSide {
			continue
		}
		stack = append(stack, img)
	}
	return frameOfThumbs(stack)
}

// frameOfThumbs returns the common frame of the thumbnails stack (102 × 102): the median color of
// the pixels whose standard deviation is low and median opacity high (cmd_cadres of illus.py);
// and the outside: the pixels transparent in most thumbnails (low median opacity) that touch the
// edge of the image (the rounded corners, the margin around the ring). Nil: fewer than
// frameMinSamples thumbnails, or no common pixel.
func frameOfThumbs(stack []*image.NRGBA) *thumbFrame {
	if len(stack) < frameMinSamples {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, ThumbSide, ThumbSide))
	transparent := make([]bool, ThumbSide*ThumbSide)
	vals := make([]int, len(stack))
	frame := 0
	for i := 0; i < ThumbSide*ThumbSide*4; i += 4 {
		var med [4]uint8
		spread := 0.0
		for ch := 0; ch < 4; ch++ {
			sum := 0.0
			for j, img := range stack {
				vals[j] = int(img.Pix[i+ch])
				sum += float64(vals[j])
			}
			sort.Ints(vals)
			med[ch] = uint8(vals[len(vals)/2])
			if ch < 3 {
				mean := sum / float64(len(vals))
				v := 0.0
				for _, x := range vals {
					v += (float64(x) - mean) * (float64(x) - mean)
				}
				spread += math.Sqrt(v/float64(len(vals))) / 3
			}
		}
		switch {
		case spread < frameSpread && med[3] > frameAlpha:
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = med[0], med[1], med[2], 255
			frame++
		case med[3] < 128:
			transparent[i/4] = true
		}
	}
	if frame == 0 {
		return nil
	}
	// The outside: the transparent pixels connected to the edge (the inside of the ring is not).
	outside := make([]bool, len(transparent))
	var stack2 []int
	for i := 0; i < ThumbSide; i++ {
		for _, p := range []int{i, (ThumbSide-1)*ThumbSide + i, i * ThumbSide, i*ThumbSide + ThumbSide - 1} {
			if transparent[p] && !outside[p] {
				outside[p] = true
				stack2 = append(stack2, p)
			}
		}
	}
	for len(stack2) > 0 {
		p := stack2[len(stack2)-1]
		stack2 = stack2[:len(stack2)-1]
		x, y := p%ThumbSide, p/ThumbSide
		for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
			nx, ny := x+d[0], y+d[1]
			if nx < 0 || ny < 0 || nx >= ThumbSide || ny >= ThumbSide {
				continue
			}
			if q := ny*ThumbSide + nx; transparent[q] && !outside[q] {
				outside[q] = true
				stack2 = append(stack2, q)
			}
		}
	}
	return &thumbFrame{ring: out, outside: outside}
}

// generated returns the files that kind k derives from form f (FileGenerator), checked like an
// upload, on their way to their slots; only those that change (a published file is never
// redone). ups: the files uploaded in the same write (they take precedence over those of content
// d, nil for a new one); a slot that receives an uploaded file is not generated.
// f may be completed (the square proposed by the rule).
func (s *Service) generated(env *Env, k Kind, f Form, d *Draft, ups []*upload) ([]*upload, error) {
	g, ok := k.(FileGenerator)
	if !ok {
		return nil, nil
	}
	sent := map[string]*upload{}
	for _, up := range ups {
		if up.slot != "" {
			sent[up.slot] = up
		}
	}
	view := &Draft{Kind: k.Info().ID, Form: f}
	if d != nil {
		dd := *d
		dd.Form = f
		view = &dd
	}
	base := s.slotData(env, k, view, false)
	data := func(name string) ([]byte, bool) {
		if up := sent[name]; up != nil {
			return up.data, true
		}
		return base(name)
	}
	files := g.GenerateFiles(env, f, data)
	if len(files) == 0 {
		return nil, nil
	}
	var out []*upload
	for _, sl := range k.Slots(env, f) {
		b, ok := files[sl.Name]
		if !ok || !sl.Generated || sent[sl.Name] != nil {
			continue
		}
		rel, ok := cleanRel(sl.Path)
		if !ok {
			continue
		}
		sha := shaHex(b)
		var prev *File
		if d != nil {
			if p, has := d.File(sl.Name); has {
				if p.SHA == sha || p.Published() {
					continue // the same file, or published: it is not redone
				}
				prev = &p
			}
		}
		w, h, err := checkSlotData(sl, b)
		if err != nil {
			return nil, fileErr(tr.M("%s generated: %v", sl.Label, err))
		}
		if why, err := s.pathProblem(rel, sha); err != nil {
			return nil, err
		} else if !why.IsZero() {
			continue // a published or game file at this path: the validation will say so
		}
		out = append(out, &upload{data: b, sha: sha, rel: rel, w: w, h: h, slot: sl.Name, source: SourceGenerated, name: path.Base(rel), sl: sl, prev: prev})
	}
	return out, nil
}

// CropPreview is what the framing page shows of a workshop unit: its artwork (its own only: the
// framing is done on it), its dimensions, the rule's proposal, and whether the frame of its
// element exists.
type CropPreview struct {
	W, H     int
	Proposal Proposal
	// Proposed: the rule has a proposal (at least one visible pixel).
	Proposed bool
	// Frame: the element frame of the thumbnail is known (taken from the game's thumbnails).
	Frame bool
	// Frozen: the generated portrait or thumbnail is published: the square no longer changes.
	Frozen bool
}

// cropSpec is what a framing works on: the ordinary artwork of a workshop unit (batch UN2), or
// an alternate artwork (lots AA4 and AA5): its slot, the form field of its square, and the slots
// taken from the square (once one is published, the square no longer changes).
type cropSpec struct {
	full, square string
	generated    []string
}

var (
	unitCropSpec = cropSpec{"ills-full", "square", []string{"ills-battle", "ills-thum"}}
	altCropSpec  = cropSpec{"alt-full", "alt_square", []string{"alt-battle", "alt-thum", "alt-thum100"}}
)

// cropSpecOf returns the framing of draft d (alt: its alternate artwork's); false: it has none
// (not a unit, no alternate artwork).
func cropSpecOf(d *Draft, alt bool) (cropSpec, bool) {
	if !alt {
		return unitCropSpec, d.Kind == unitKindID
	}
	return altCropSpec, (d.Kind == unitKindID || d.Kind == altArtKindID) && altIsOn(d.Form)
}

// cropElement returns the element whose frame goes on the thumbnails of draft d: element when
// valid, otherwise the form's; for an alternate artwork of a game unit (AA5), always the unit's.
func cropElement(env *Env, d *Draft, element string) string {
	if d.Kind == altArtKindID {
		if row := (altArtKind{}).gameRow(env, d.Form.Get("id")); row != nil {
			return row.Text(colUnitElement)
		}
		return ""
	}
	if !validElement(element) {
		element = d.Form.Get("element")
	}
	return element
}

// UnitCrop returns the framing of unit d (false: it is not one, or it does not have its artwork
// yet).
func (s *Service) UnitCrop(ctx context.Context, d *Draft) (CropPreview, bool) {
	return s.crop(ctx, d, false)
}

// AltCrop returns the framing of the alternate artwork of d, a workshop unit (AA4) or an
// alternate artwork of a game unit (AA5): false without an alternate artwork, or before its file.
func (s *Service) AltCrop(ctx context.Context, d *Draft) (CropPreview, bool) {
	return s.crop(ctx, d, true)
}

func (s *Service) crop(ctx context.Context, d *Draft, alt bool) (CropPreview, bool) {
	spec, ok := cropSpecOf(d, alt)
	if !ok {
		return CropPreview{}, false
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return CropPreview{}, false
	}
	if _, has := d.File(spec.full); !has {
		return CropPreview{}, false
	}
	env := s.env(ctx)
	full, ok := s.slotData(env, k, d, false)(spec.full)
	if !ok {
		return CropPreview{}, false
	}
	var cp CropPreview
	sha := shaHex(full)
	p, cached := s.cachedProposal(sha)
	if !cached {
		img, err := decodeNRGBA(full)
		if err != nil {
			return CropPreview{}, false
		}
		var found bool
		if p, found = proposeOn(img); !found {
			p = Proposal{W: img.Rect.Dx(), H: img.Rect.Dy()}
		}
		s.keepProposal(sha, p)
	}
	cp.W, cp.H, cp.Proposal, cp.Proposed = p.W, p.H, p, !p.Square.Empty()
	cp.Frame = s.elementFrame(env, cropElement(env, d, "")) != nil
	for _, slot := range spec.generated {
		if f, has := d.File(slot); has && f.Published() && f.Source == SourceGenerated {
			cp.Frozen = true
		}
	}
	return cp, true
}

func (s *Service) cachedProposal(sha string) (Proposal, bool) {
	c := &s.frames
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.proposals[sha]
	return p, ok
}

func (s *Service) keepProposal(sha string, p Proposal) {
	c := &s.frames
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.proposals == nil {
		c.proposals = map[string]Proposal{}
	}
	if _, ok := c.proposals[sha]; !ok {
		c.order = append(c.order, sha)
	}
	c.proposals[sha] = p
	for len(c.order) > 16 {
		delete(c.proposals, c.order[0])
		c.order = slices.Delete(c.order, 0, 1)
	}
}

// Framing previews (UnitCropImage, AltCropImage; the alternate ones are also the names of the
// page's preview route).
const (
	PreviewPortrait    = "portrait"
	PreviewThumb       = "thumbnail"
	PreviewAltPortrait = "alt-portrait"
	PreviewAltThumb    = "alt-thumbnail"
)

// UnitCropImage returns the portrait (what = PreviewPortrait) or the thumbnail (PreviewThumb)
// that the square square ("x,y,side"; empty: the form's, otherwise the rule's proposal) would
// take from the artwork of unit id, without saving anything; element: the element of the
// thumbnail frame (empty: the form's). ErrNotFound: no unit, no artwork of its own; a
// *FileError: an unreadable square.
func (s *Service) UnitCropImage(ctx context.Context, id int64, what, square, element string) ([]byte, error) {
	return s.cropImage(ctx, id, false, what, square, element)
}

// AltCropImage is UnitCropImage on the alternate artwork of a workshop unit (AA4) or of a game
// unit (AA5, whose thumbnail always takes the unit's element frame); what: PreviewPortrait or
// PreviewThumb.
func (s *Service) AltCropImage(ctx context.Context, id int64, what, square, element string) ([]byte, error) {
	return s.cropImage(ctx, id, true, what, square, element)
}

func (s *Service) cropImage(ctx context.Context, id int64, alt bool, what, square, element string) ([]byte, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	spec, ok := cropSpecOf(d, alt)
	if !ok || (what != PreviewPortrait && what != PreviewThumb) {
		return nil, ErrNotFound
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, ErrNotFound
	}
	if _, has := d.File(spec.full); !has {
		return nil, ErrNotFound
	}
	env := s.env(ctx)
	full, ok := s.slotData(env, k, d, false)(spec.full)
	if !ok {
		return nil, ErrNotFound
	}
	img, err := decodeNRGBA(full)
	if err != nil {
		return nil, &FileError{errMsg(err)}
	}
	if square == "" {
		square = d.Form.Get(spec.square)
	}
	sq, ok := ParseSquare(square)
	if !ok && square != "" {
		return nil, fileErr(tr.M("Unreadable square: \"x,y,side\", integers, a side from 1 to %d.", maxCropSide))
	}
	if !ok {
		p, found := proposeOn(img)
		if !found {
			return nil, ErrNotFound
		}
		sq = p.Square
	}
	if what == PreviewPortrait {
		return encodePNG(cropScaled(img, sq, PortraitSide)), nil
	}
	th := cropScaled(img, sq, ThumbSide)
	overFrame(th, s.elementFrame(env, cropElement(env, d, element)))
	return encodePNG(th), nil
}

// generatedWith is generated for content d, its form nf (nil: its own) and the files ups that
// are written with it (an upload, a copy from the template); the generated files are put in the
// upload store. Also returns the form to write: nf, or the form completed with the proposed
// square (nil: nothing changes).
func (s *Service) generatedWith(env *Env, k Kind, d *Draft, nf Form, ups []*upload) ([]*upload, Form, error) {
	f := d.Form
	if nf != nil {
		f = nf
	}
	f = f.Clone()
	gens, err := s.generated(env, k, f, d, ups)
	if err != nil {
		return nil, nil, err
	}
	for i, g := range gens {
		if err := s.writeUpload(g.rel, g.sha, g.data); err != nil {
			s.dropGenerated(env.ctx, gens[:i], false)
			return nil, nil, err
		}
	}
	if f.Equal(d.Form) {
		return gens, nil, nil
	}
	return gens, f, nil
}

// genRows writes, in tx, the generated files gens of content d, and their audit.
func genRows(ctx context.Context, tx *db.Tx, actor Actor, d *Draft, gens []*upload, now int64) error {
	for _, g := range gens {
		if err := fileRow(ctx, tx, actor, d.ID, d.Kind+":"+d.Ident, g.prev, g.slot, g.rel, g.sha, len(g.data), g.w, g.h, g.src(), now); err != nil {
			return err
		}
	}
	return nil
}

// dropGenerated: once the write is done (done), the pending files that the generated ones
// replace leave the upload store; after a failure, the generated ones themselves (if they serve
// nothing else).
func (s *Service) dropGenerated(ctx context.Context, gens []*upload, done bool) {
	for _, g := range gens {
		switch {
		case !done:
			s.dropUpload(ctx, g.sha)
		case g.prev != nil && !g.prev.Published() && g.prev.SHA != g.sha:
			s.dropUpload(ctx, g.prev.SHA)
		}
	}
}

// validElement reports whether e is a unit element, "1" (fire) to "6" (dark).
func validElement(e string) bool { return len(e) == 1 && e[0] >= '1' && e[0] <= '6' }
