package workshop

// The crop of a unit (batch UN2, docs/web/workshop.md § "UN2"): in the "Images and animations"
// step, the unit's artwork with the square of the portrait and thumbnail and the strip of the
// squad crop, adjusted by dragging, by keyboard or by the numeric fields; the previews of the
// portrait, of the thumbnail (its element frame) and of the strip; "generated" or "uploaded"
// for the portrait and the thumbnail. Without script, the fields and previews work on their own.
// The alternate artwork (lots AA4 and AA5) has the same editor for its own square, without strip.

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	core "bfserver/internal/workshop"
)

// Numeric crop fields (the page); the form keeps "square" (x,y,side) and "frame_squad"
// (x,y,width,height).
var (
	squareInputs    = []string{"square_x", "square_y", "square_side"}
	bandInputs      = []string{"strip_x", "strip_y", "strip_h"}
	altSquareInputs = []string{"alt_square_x", "alt_square_y", "alt_square_side"}
)

// cropView is the crop editor of a unit.
type cropView struct {
	// Pending means the unit has no artwork yet (new content, or artwork to provide): the
	// editor is announced, not shown.
	Pending bool
	New     bool
	// Illus is the artwork URL; W, H: its dimensions; Pad: the margin around it in the drawing
	// (a crop can overflow).
	Illus   string
	W, H    int
	Pad     int
	ViewBox string
	// The values: the square and the strip (numeric fields: SquareX…; unreadable, empty).
	Square, Band           core.Crop
	SquareOK, BandOK       bool
	SquareX, SquareY, Side string
	BandX, BandY, BandH    string
	BandW                  int
	Dim                    string // the path that darkens outside the square
	Proposal               core.Proposal
	Proposed               bool
	Portrait, Thumbnail    string
	PortraitSrc, ThumbSrc  string
	PreviewBase            string
	// PortraitImg, ThumbImg: the names of the previews (data-crop-img; the script adds the square).
	PortraitImg, ThumbImg string
	// Alt: the editor of the alternate artwork (lots AA4 and AA5): its square only.
	Alt           bool
	Element       string
	Frame, Frozen bool
	// Locked means the unit is published: so are its portrait and thumbnail, and their choice
	// no longer changes.
	Locked                    bool
	SquareErr, BandErr        string
	PortraitErr, ThumbnailErr string
	Ratio                     string
	// RatioExact is the strip's ratio, for the script.
	RatioExact string
}

// Errs counts the rejected crop fields.
func (c *cropView) Errs() int {
	n := 0
	for _, e := range []string{c.SquareErr, c.BandErr, c.PortraitErr, c.ThumbnailErr} {
		if e != "" {
			n++
		}
	}
	return n
}

// cropInputs puts the numeric crop fields, formatted, in the submitted form (f): "square" and
// "frame_squad" (its width at the game's ratio), "alt_square" (the alternate artwork's editor,
// which then replaces its text field). Absent (the editor was not shown): nothing changes; the
// kind then keeps the draft's values.
func cropInputs(r *http.Request, f core.Form) {
	vals := func(names []string) ([]string, bool) {
		var out []string
		present := false
		for _, n := range names {
			if _, ok := r.PostForm[n]; ok {
				present = true
			}
			out = append(out, strings.TrimSpace(r.PostFormValue(n)))
		}
		return out, present
	}
	if v, ok := vals(squareInputs); ok {
		f["square"] = strings.Join(v, ",")
	}
	if v, ok := vals(altSquareInputs); ok {
		f["alt_square"] = strings.Join(v, ",")
	}
	if v, ok := vals(bandInputs); ok {
		x, ex := strconv.Atoi(v[0])
		y, ey := strconv.Atoi(v[1])
		h, eh := strconv.Atoi(v[2])
		if ex == nil && ey == nil && eh == nil && h > 0 {
			f["frame_squad"] = core.BandOfHeight(x, y, h).BandText()
		} else {
			f["frame_squad"] = strings.Join([]string{v[0], v[1], "?", v[2]}, ",") // rejected by the kind's check
		}
	}
}

// cropOf returns the crop editor of unit d (nil: it is not one); form: the values to show
// (those sent, after a rejection).
func (m *module) cropOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *cropView {
	if v.Info.ID != "unit" {
		return nil
	}
	c := &cropView{New: d == nil, Locked: d != nil && d.IsPublished(), Portrait: form.Get("portrait"), Thumbnail: form.Get("thumbnail"), Element: form.Get("element"),
		SquareErr: v.ErrFor("square"), BandErr: v.ErrFor("frame_squad"), PortraitErr: v.ErrFor("portrait"), ThumbnailErr: v.ErrFor("thumbnail"),
		Ratio: v.decimal(strconv.FormatFloat(core.BandRatio, 'f', 3, 64)), RatioExact: strconv.FormatFloat(core.BandRatio, 'f', -1, 64)}
	if c.Portrait == "" {
		c.Portrait = core.SourceSent
	}
	if c.Thumbnail == "" {
		c.Thumbnail = core.SourceSent
	}
	if d == nil || !v.Enabled {
		c.Pending = true
		return c
	}
	cp, ok := m.svc().UnitCrop(r.Context(), d)
	if !ok || cp.W <= 0 || cp.H <= 0 {
		c.Pending = true
		return c
	}
	c.fill(d, cp, "ills-full", form.Get("square"), core.PreviewPortrait, core.PreviewThumb)
	c.Band, c.BandOK = core.ParseBand(form.Get("frame_squad"))
	if c.BandOK {
		c.BandX, c.BandY, c.BandH, c.BandW = strconv.Itoa(c.Band.X), strconv.Itoa(c.Band.Y), strconv.Itoa(c.Band.H), c.Band.W
	} else {
		parts := strings.Split(form.Get("frame_squad"), ",")
		for len(parts) < 4 {
			parts = append(parts, "")
		}
		c.BandX, c.BandY, c.BandH = parts[0], parts[1], parts[3]
	}
	return c
}

// altCropOf returns the crop editor of the alternate artwork of d (lots AA4 and AA5): its square
// only (the strip is the ordinary artwork's); nil without an alternate artwork, before its file,
// or for a new content: its text field then stays in the form.
func (m *module) altCropOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *cropView {
	if d == nil || !v.Enabled || form.Get("alt_art") != "1" {
		return nil
	}
	cp, ok := m.svc().AltCrop(r.Context(), d)
	if !ok || cp.W <= 0 || cp.H <= 0 {
		return nil
	}
	c := &cropView{Alt: true, Portrait: form.Get("alt_portrait"), Thumbnail: form.Get("alt_thumbnail"), Element: form.Get("element"),
		SquareErr: v.ErrFor("alt_square")}
	c.fill(d, cp, "alt-full", form.Get("alt_square"), core.PreviewAltPortrait, core.PreviewAltThumb)
	return c
}

// fill sets the artwork, the square and its previews of editor c from framing cp of d: full, the
// artwork's slot; square, the form's value; portrait, thumb: the names of the previews.
func (c *cropView) fill(d *core.Draft, cp core.CropPreview, full, square, portrait, thumb string) {
	id := strconv.FormatInt(d.ID, 10)
	c.Illus = "/workshop/" + id + "/file/" + full
	c.PreviewBase = "/workshop/" + id + "/preview/"
	c.PortraitImg, c.ThumbImg = portrait, thumb
	c.W, c.H, c.Proposal, c.Proposed, c.Frame, c.Frozen = cp.W, cp.H, cp.Proposal, cp.Proposed, cp.Frame, cp.Frozen
	c.Pad = max(cp.W, cp.H) / 5
	c.ViewBox = fmt.Sprintf("%d %d %d %d", -c.Pad, -c.Pad, cp.W+2*c.Pad, cp.H+2*c.Pad)
	c.Square, c.SquareOK = core.ParseSquare(square)
	if !c.SquareOK && square == "" && cp.Proposed {
		c.Square, c.SquareOK = cp.Proposal.Square, true // the rule, as long as nothing is kept
	}
	if !c.SquareOK {
		parts := strings.Split(square, ",")
		for len(parts) < 3 {
			parts = append(parts, "")
		}
		c.SquareX, c.SquareY, c.Side = parts[0], parts[1], parts[2]
		return
	}
	c.SquareX, c.SquareY, c.Side = strconv.Itoa(c.Square.X), strconv.Itoa(c.Square.Y), strconv.Itoa(c.Square.W)
	// The square first, then the element (the order of the links before the rename).
	q := "square=" + url.QueryEscape(c.Square.SquareText())
	c.PortraitSrc = c.PreviewBase + portrait + "?" + q
	if c.Element != "" {
		q += "&element=" + url.QueryEscape(c.Element)
	}
	c.ThumbSrc = c.PreviewBase + thumb + "?" + q
	p := c.Pad
	c.Dim = fmt.Sprintf("M%d %dH%dV%dH%dZM%d %dh%dv%dh%dZ", -p, -p, cp.W+p, cp.H+p, -p, c.Square.X, c.Square.Y, c.Square.W, c.Square.W, -c.Square.W)
}
