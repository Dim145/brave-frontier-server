package workshop

// AI image generation into a draft (batches IG3 and IG6, docs/web/imagegen.md § "From a
// workshop draft"). The image generation module (internal/webadmin/imagegen) asks the workshop:
//   - which slots of a draft a generated image may fill (GenerationDraft): a unit's artwork
//     ("ills-full", IG3), its alternate artwork when it is on ("alt-full", AA4, IG6), the
//     alternate artwork of a game unit (kind altart, AA5, IG6);
//   - which references to propose for a slot (GenerationReferences): the unit's own artworks and
//     those of its evolution line, read from the game files or the draft;
//   - to put a chosen candidate into the slot (UseGenerated): the image fitted to the slot's
//     canvas (transparent margins trimmed, scaled down only, centred, feet on the bottom edge),
//     then deposited like an upload (Deposit: same checks, source "imagegen:<sha256>"), which
//     redoes what an upload of that slot redoes (UN2 square, strip, portrait and thumbnail; the
//     AA4 alternate square, portrait, thumbnail and five frames by the batch 109 rule).
// A unit's pose sheets (IG7, unit_poses.go) are targets too, under paths of their own
// ("poses/idle"…): a chosen candidate is kept as the sheet, and the battle animation is made.
// The workshop itself never calls a provider: the module and its jobs are internal/imagegen.

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/storage"
	"bfserver/internal/unitsprite"
)

// SourceAI is the source of a file made from an AI candidate: "imagegen:<sha256 of the
// candidate>".
const SourceAI = "imagegen"

// AICandidate returns the SHA-256 of the AI candidate the file was made from ("": none).
func (f File) AICandidate() string {
	sha, ok := strings.CutPrefix(f.Source, SourceAI+":")
	if !ok {
		return ""
	}
	return sha
}

// The canvas of a used image when the slot has no reference image: the size of the game's
// artworks (about 1,300 × 1,100, the pilot's bound).
const (
	defaultArtW = 1300
	defaultArtH = 1100
)

// GenTarget is a slot of a draft that a generated image may fill.
type GenTarget struct {
	Slot Slot
	// Alt: the alternate artwork (IG6); false: the unit's artwork (IG3).
	Alt bool
	// Frozen: the slot's file is published: it is never replaced.
	Frozen bool
	// W, H: the canvas a used image is fitted to (the reference image's size: the template's
	// artwork for a unit, the unit's artwork for an alternate artwork; 1,300 × 1,100 without
	// one). RefPath: that reference ("draft:<slot>" for the draft's own file, a content path,
	// "" for the default).
	W, H    int
	RefPath string
	// Sheet: a pose sheet of the battle animation ("idle", "attack", "effects", batch IG7; "" for an
	// artwork): W, H is the size asked for; Attack: the kind of attack of the draft's settings; Large:
	// their build, mounted or massive; Tall: the height of the unit in its sprite sheet.
	Sheet, Attack string
	Large         bool
	Tall          int
}

// GenDraft is a draft as the image generation shows it: its header and its slots.
type GenDraft struct {
	ID        int64
	Kind      string
	KindLabel i18n.Msg
	// Unit: the unit id (the content id); Name: its name; Element: its element (label);
	// Template: the template unit (kind unit) or the game unit (kind altart).
	Unit, Name, Template string
	Element              i18n.Msg
	Published            bool
	Targets              []GenTarget
	// AltPath: the path of the unit's alternate artwork; AltOff: a unit draft whose alternate
	// artwork is off (that slot is not offered until it is on).
	AltPath string
	AltOff  bool
}

// Target returns the target of slot path p.
func (g GenDraft) Target(p string) (GenTarget, bool) {
	for _, t := range g.Targets {
		if t.Slot.Path == p {
			return t, true
		}
	}
	return GenTarget{}, false
}

// GenReference is a reference image proposed for a slot.
type GenReference struct {
	// Key names it in the form: "draft:<slot>" (a file of the draft) or "game:<content path>".
	Key string
	// Source is recorded with the job: "draft:<id>:<slot>", "unit:<id>", "unit:<id>:2".
	Source string
	// Label says what it is; Path is the content path ("" for a draft's pending file).
	Label i18n.Msg
	Path  string
	// Preview is the admin path of its image (/workshop/<id>/file/<slot> or /content/<path>).
	Preview string
	// Whole: made for the generation at the right size: sent as it is, not reduced.
	Whole bool
}

// elementLabel returns the label of element e ("1" to "6"), from the unit form's choices.
func elementLabel(e string) i18n.Msg {
	for _, f := range (unitKind{}).Info().Fields {
		if f.Name != "element" {
			continue
		}
		for _, o := range f.Options {
			if o.Value == e {
				return o.Label
			}
		}
	}
	if e == "" {
		return i18n.Msg{}
	}
	return tr.M("element %s", e)
}

// artPath returns the content path of unit id's artwork ("_2": its alternate one).
func artPath(id, suffix string) string { return "unit/img/unit_ills_full_" + id + suffix + ".png" }

// GenerationDraft returns draft id as the image generation sees it (ErrNotFound: no such draft).
// A kind other than unit and altart has no target.
func (s *Service) GenerationDraft(ctx context.Context, id int64) (GenDraft, error) {
	d, err := s.Get(ctx, id)
	if err != nil {
		return GenDraft{}, err
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return GenDraft{}, tr.Errorf("unknown kind: %s", d.Kind)
	}
	env := s.env(ctx)
	f := d.Form
	g := GenDraft{ID: d.ID, Kind: k.Info().ID, KindLabel: k.Info().Label, Unit: f.Get("id"), Name: f.Get("name"),
		Template: f.Get("template"), Published: d.IsPublished()}
	if g.Unit != "" {
		g.AltPath = artPath(g.Unit, "_2")
	}
	frozen := func(sl Slot) bool {
		file, has := d.File(sl.Name)
		return has && file.Published()
	}
	switch g.Kind {
	case "unit":
		g.Element = elementLabel(f.Get("element"))
		g.AltOff = !altIsOn(f)
		for _, sl := range k.Slots(env, f) {
			switch sl.Name {
			case "ills-full":
				t := GenTarget{Slot: sl, Frozen: frozen(sl)}
				t.W, t.H, t.RefPath = s.canvasOf(env, sl.Model, d, "")
				g.Targets = append(g.Targets, t)
			case "alt-full":
				t := GenTarget{Slot: sl, Alt: true, Frozen: frozen(sl)}
				t.W, t.H, t.RefPath = s.canvasOf(env, artPath(g.Template, ""), d, "ills-full")
				g.Targets = append(g.Targets, t)
			}
		}
		g.Targets = append(g.Targets, s.posesTargets(env, k, d)...)
	case altArtKindID:
		if row := (altArtKind{}).gameRow(env, g.Unit); row != nil {
			g.Element = elementLabel(row.Text(colUnitElement))
		}
		for _, sl := range k.Slots(env, f) {
			if sl.Name == "alt-full" {
				t := GenTarget{Slot: sl, Alt: true, Frozen: frozen(sl)}
				t.W, t.H, t.RefPath = s.canvasOf(env, artPath(g.Unit, ""), d, "")
				g.Targets = append(g.Targets, t)
			}
		}
	}
	return g, nil
}

// canvasOf returns the canvas of a used image: the size of the draft's own file of slot own
// (when given and present), else of the game image rel, else 1,300 × 1,100.
func (s *Service) canvasOf(env *Env, rel string, d *Draft, own string) (int, int, string) {
	if own != "" {
		if file, ok := d.File(own); ok && file.Width > 0 && file.Height > 0 {
			return file.Width, file.Height, "draft:" + own
		}
	}
	if rel != "" {
		if w, h, ok := env.PNGSize(rel); ok && w > 0 && h > 0 {
			return w, h, rel
		}
	}
	return defaultArtW, defaultArtH, ""
}

// GenerationTarget returns draft id and its target of slot path p, or a *FileError that says
// why the slot cannot receive a generated image (ErrNotFound: no such draft).
func (s *Service) GenerationTarget(ctx context.Context, id int64, p string) (GenDraft, GenTarget, error) {
	g, err := s.GenerationDraft(ctx, id)
	if err != nil {
		return g, GenTarget{}, err
	}
	t, ok := g.Target(p)
	switch {
	case !ok && g.Kind == "unit" && g.AltOff && p == g.AltPath:
		return g, t, fileErr(tr.N("The alternate artwork of this unit is off: turn it on in the draft (section \"Alternate artwork\") first."))
	case !ok && len(g.Targets) == 0:
		return g, t, fileErr(tr.N("This draft has no image that AI generation can fill (only units and alternate artworks have)."))
	case !ok:
		return g, t, fileErr(tr.M("This draft has no slot content/%s for a generated image.", p))
	case t.Frozen && t.Sheet != "":
		return g, t, fileErr(tr.N("The battle animation of this unit is published: it never changes. For another animation, create another unit."))
	case t.Frozen:
		return g, t, fileErr(tr.M("The file of \"%s\" is published: it is never replaced.", t.Slot.Label))
	}
	return g, t, nil
}

// line returns the evolution line of unit id in the tables of the next startup (unit_evo_mst),
// from the first form to the last, id included (alone without evolution).
func line(env *Env, id string) []string {
	if id == "" {
		return nil
	}
	out := []string{id}
	evo, err := env.unitTable(unitEvoTable)
	if err != nil {
		return out
	}
	next, prev := map[string]string{}, map[string]string{}
	for _, r := range evo.rows {
		from, to := r.Text(colUnitID), r.Text(colEvoTarget)
		if from == "" || to == "" || from == to {
			continue
		}
		if _, seen := next[from]; !seen {
			next[from] = to
		}
		if _, seen := prev[to]; !seen {
			prev[to] = from
		}
	}
	seen := map[string]bool{id: true}
	for cur := id; ; {
		p, ok := prev[cur]
		if !ok || seen[p] {
			break
		}
		seen[p] = true
		out = append([]string{p}, out...)
		cur = p
	}
	for cur := id; ; {
		n, ok := next[cur]
		if !ok || seen[n] {
			break
		}
		seen[n] = true
		out = append(out, n)
		cur = n
	}
	return out
}

// contentFile returns the bytes of content/<rel>: a game file, or a file the workshop published.
func (s *Service) contentFile(rel string) ([]byte, bool) {
	if p, ok := s.gamePath(rel); ok {
		if b, err := storage.ReadFile(p); err == nil {
			return b, true
		}
	}
	if b, ok, err := s.published(rel); err == nil && ok {
		return b, true
	}
	return nil, false
}

// GenerationReferences returns the references proposed for slot path p of draft id, at most
// eight, in this order (a pose sheet, IG7: posesReferences):
//   - the unit's artwork (IG3): the draft's current file in that slot, the template's artwork,
//     then the other forms of the template's evolution line, from the last;
//   - an alternate artwork (IG6): the unit's own artwork (AA4: the draft's artwork, else the
//     template's; AA5: the game unit's), the other forms of its line from the last, then the
//     alternate artworks ("_2") of the line that exist.
func (s *Service) GenerationReferences(ctx context.Context, id int64, p string) ([]GenReference, error) {
	g, t, err := s.GenerationTarget(ctx, id, p)
	if err != nil {
		return nil, err
	}
	d, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	env := s.env(ctx)
	var out []GenReference
	seen := map[string]bool{}
	draftFile := func(slot string, label i18n.Msg) bool {
		if _, ok := d.File(slot); !ok || seen["draft:"+slot] {
			return false
		}
		seen["draft:"+slot] = true
		out = append(out, GenReference{Key: "draft:" + slot, Source: "draft:" + strconv.FormatInt(id, 10) + ":" + slot, Label: label,
			Preview: "/workshop/" + strconv.FormatInt(id, 10) + "/file/" + slot})
		return true
	}
	game := func(unit, suffix string, label i18n.Msg) bool {
		if unit == "" {
			return false
		}
		rel := artPath(unit, suffix)
		if seen[rel] {
			return false
		}
		if _, ok := s.contentFile(rel); !ok {
			return false
		}
		seen[rel] = true
		src := "unit:" + unit
		if suffix != "" {
			src += ":2"
		}
		out = append(out, GenReference{Key: "game:" + rel, Source: src, Label: label, Path: rel, Preview: "/content/" + rel})
		return true
	}
	lineOf := func(unit string) []string {
		l := line(env, unit)
		// From the last form: the most detailed artworks first.
		for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
			l[i], l[j] = l[j], l[i]
		}
		return l
	}
	switch {
	case t.Sheet != "": // IG7: a pose sheet
		if t.Sheet == unitsprite.SheetAttack && d.Form.Get(PosesSheetPrefix+unitsprite.SheetIdle) == "" {
			return nil, fileErr(tr.N("The attack sheet is drawn from the approved sprite of the idle sheet: put an idle sheet into the draft first."))
		}
		if t.Sheet != unitsprite.SheetAttack && !draftFile("ills-full", tr.N("This unit's artwork (the draft's)")) {
			game(g.Template, "", tr.M("Artwork of the template unit %s", g.Template))
		}
		out = append(out, s.posesReferences(env, d, t.Sheet)...)
	case !t.Alt: // IG3: a unit's artwork
		draftFile(t.Slot.Name, tr.N("This draft's current artwork"))
		game(g.Template, "", tr.M("Artwork of the template unit %s", g.Template))
		for _, u := range lineOf(g.Template) {
			game(u, "", tr.M("Artwork of unit %s (the template's evolution line)", u))
		}
	case g.Kind == "unit": // IG6, AA4: a workshop unit's alternate artwork
		if !draftFile("ills-full", tr.N("This unit's artwork (the draft's)")) {
			game(g.Template, "", tr.M("Artwork of the template unit %s", g.Template))
		}
		l := lineOf(g.Template)
		for _, u := range l {
			game(u, "", tr.M("Artwork of unit %s (the template's evolution line)", u))
		}
		for _, u := range l {
			game(u, "_2", tr.M("Alternate artwork of unit %s", u))
		}
	default: // IG6, AA5: a game unit's alternate artwork
		game(g.Unit, "", tr.M("Artwork of unit %s", g.Unit))
		l := lineOf(g.Unit)
		for _, u := range l {
			game(u, "", tr.M("Artwork of unit %s (its evolution line)", u))
		}
		for _, u := range l {
			game(u, "_2", tr.M("Alternate artwork of unit %s", u))
		}
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out, nil
}

// GenerationReferenceData returns the bytes of reference key of draft id ("draft:<slot>":
// its file; "game:<path>": a unit artwork of the content). The caller only passes a key that
// GenerationReferences proposed.
func (s *Service) GenerationReferenceData(ctx context.Context, id int64, key string) ([]byte, error) {
	if slot, ok := strings.CutPrefix(key, "draft:"); ok {
		b, _, err := s.FileData(ctx, id, slot)
		return b, err
	}
	if name, ok := strings.CutPrefix(key, "poses:"); ok {
		d, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		return s.posesReference(s.env(ctx), d.Form, name)
	}
	rel, ok := strings.CutPrefix(key, "game:")
	if !ok || !strings.HasPrefix(rel, "unit/img/unit_ills_full_") || !strings.HasSuffix(rel, ".png") || strings.Contains(rel, "..") {
		return nil, ErrNotFound
	}
	b, found := s.contentFile(rel)
	if !found {
		return nil, ErrNotFound
	}
	return b, nil
}

// Fit is what FitArtwork did to an image.
type Fit struct {
	// W, H: the canvas; ImageW, ImageH: the image on it, after trimming and scaling.
	W, H, ImageW, ImageH int
	// Trimmed: transparent margins were cut; Scale: the factor applied (1: none, never above);
	// Opaque: the image had no transparent background (kept, on request).
	Trimmed bool
	Scale   float64
	Opaque  bool
}

// Bounds of a fitted image.
const (
	// maxFitPixels bounds an image decoded for the fit (a 4K answer is about 17 megapixels).
	maxFitPixels = 64 << 20
	// trimAlpha: a pixel at or above it counts as visible when trimming (the pilot's 8).
	trimAlpha = 8
	// clearAlpha, clearShare: an image "has a transparent background" when at least clearShare
	// of its pixels are under clearAlpha (internal/imagegen uses the same rule).
	clearAlpha = 16
	clearShare = 0.01
)

// ErrOpaque: the image has no transparent background.
var ErrOpaque = fileErr(tr.N("This image has no transparent background: the game's artworks are transparent PNG. Remove its background first, or tick \"Use it with its background\"."))

// FitArtwork returns a PNG of w × h with the image data on it: its fully transparent margins
// trimmed, scaled down (never up) to fit, centred horizontally, its bottom on the bottom edge
// (the feet on the canvas's floor). An image without a transparent background is refused
// (ErrOpaque) unless keepBackground; it is then fitted whole.
func FitArtwork(data []byte, w, h int, keepBackground bool) ([]byte, Fit, error) {
	if w <= 0 || h <= 0 || w > maxSide || h > maxSide {
		return nil, Fit{}, fileErr(tr.M("Invalid canvas %d × %d.", w, h))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, Fit{}, fileErr(tr.N("The image is not a readable PNG."))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > maxFitPixels {
		return nil, Fit{}, fileErr(tr.M("The image is too large (%d × %d pixels).", cfg.Width, cfg.Height))
	}
	img, err := decodeNRGBA(data)
	if err != nil {
		return nil, Fit{}, fileErr(tr.N("The image is not a readable PNG."))
	}
	iw, ih := img.Rect.Dx(), img.Rect.Dy()
	fit := Fit{W: w, H: h, Scale: 1}
	clear, box := 0, image.Rectangle{}
	for y := range ih {
		row := img.Pix[y*img.Stride : y*img.Stride+iw*4]
		for x := range iw {
			a := row[x*4+3]
			if a < clearAlpha {
				clear++
			}
			if a >= trimAlpha {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if float64(clear) < clearShare*float64(iw*ih) {
		if !keepBackground {
			return nil, Fit{}, ErrOpaque
		}
		fit.Opaque, box = true, img.Rect
	}
	if box.Empty() {
		return nil, Fit{}, fileErr(tr.N("The image is empty: every pixel is transparent."))
	}
	fit.Trimmed = box != img.Rect
	bw, bh := box.Dx(), box.Dy()
	nw, nh := bw, bh
	if bw > w || bh > h {
		fit.Scale = min(float64(w)/float64(bw), float64(h)/float64(bh))
		nw, nh = max(1, min(w, int(float64(bw)*fit.Scale+0.5))), max(1, min(h, int(float64(bh)*fit.Scale+0.5)))
	}
	fit.ImageW, fit.ImageH = nw, nh
	var part *image.NRGBA
	if nw == bw && nh == bh {
		part = img.SubImage(box).(*image.NRGBA)
	} else {
		part = resampleCrop(img, Crop{X: box.Min.X, Y: box.Min.Y, W: bw, H: bh}, nw, nh)
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	x0, y0 := (w-nw)/2, h-nh
	for y := range nh {
		src := part.PixOffset(part.Rect.Min.X, part.Rect.Min.Y+y)
		dst := out.PixOffset(x0, y0+y)
		copy(out.Pix[dst:dst+nw*4], part.Pix[src:src+nw*4])
	}
	return encodePNG(out), fit, nil
}

// UseResult is a candidate put into a draft.
type UseResult struct {
	File *File
	Fit  Fit
	// SHA is the SHA-256 of the fitted PNG (the slot's new file).
	SHA string
	// Sheet: the pose sheet it became (IG7; File is then nil, SHA the kept sheet's); Animated: the
	// battle animation was made with it.
	Sheet    string
	Animated bool
}

// UseGenerated puts candidate (a PNG, SHA-256 sha) into slot path p of draft id: checked as a
// target (GenerationTarget), fitted to its canvas (FitArtwork), then deposited like an upload
// with source "imagegen:<sha>" (Deposit: the same checks, the same files redone, the audit
// workshop.file.upload). Refusals are *FileError.
func (s *Service) UseGenerated(ctx context.Context, actor Actor, id int64, p string, candidate []byte, sha string,
	keepBackground bool) (UseResult, error) {
	_, t, err := s.GenerationTarget(ctx, id, p)
	if err != nil {
		return UseResult{}, err
	}
	if t.Sheet != "" {
		return s.usePoses(ctx, actor, id, t.Sheet, candidate)
	}
	fitted, fit, err := FitArtwork(candidate, t.W, t.H, keepBackground)
	if err != nil {
		return UseResult{}, err
	}
	file, err := s.Deposit(ctx, actor, id, t.Slot.Name, fitted, SourceAI+":"+sha)
	if err != nil {
		return UseResult{}, err
	}
	return UseResult{File: file, Fit: fit, SHA: shaHex(fitted)}, nil
}
