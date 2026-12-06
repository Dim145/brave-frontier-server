package workshop

// The crop of a unit (batch UN2, docs/web/workshop.md § "UN2"): in the "Images and animations"
// step, the unit's artwork with the square of the portrait and thumbnail and the strip of the
// squad crop, adjusted by dragging, by keyboard or by the numeric fields; the previews of the
// portrait, of the thumbnail (its element frame) and of the strip; "generated" or "uploaded"
// for the portrait and the thumbnail. Without script, the fields and previews work on their own.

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
	squareInputs = []string{"square_x", "square_y", "square_side"}
	bandInputs   = []string{"strip_x", "strip_y", "strip_h"}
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
	Element                string
	Frame, Frozen          bool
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
// "frame_squad" (its width at the game's ratio). Absent (the editor was not shown): nothing
// changes; the kind then keeps the draft's values.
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
	id := strconv.FormatInt(d.ID, 10)
	c.Illus = "/workshop/" + id + "/file/ills-full"
	c.PreviewBase = "/workshop/" + id + "/preview/"
	c.W, c.H, c.Proposal, c.Proposed, c.Frame, c.Frozen = cp.W, cp.H, cp.Proposal, cp.Proposed, cp.Frame, cp.Frozen
	c.Pad = max(cp.W, cp.H) / 5
	c.ViewBox = fmt.Sprintf("%d %d %d %d", -c.Pad, -c.Pad, cp.W+2*c.Pad, cp.H+2*c.Pad)
	c.Square, c.SquareOK = core.ParseSquare(form.Get("square"))
	if !c.SquareOK && form.Get("square") == "" && cp.Proposed {
		c.Square, c.SquareOK = cp.Proposal.Square, true // the rule, as long as nothing is kept
	}
	c.Band, c.BandOK = core.ParseBand(form.Get("frame_squad"))
	if c.SquareOK {
		c.SquareX, c.SquareY, c.Side = strconv.Itoa(c.Square.X), strconv.Itoa(c.Square.Y), strconv.Itoa(c.Square.W)
		// The square first, then the element (the order of the links before the rename).
		q := "square=" + url.QueryEscape(c.Square.SquareText())
		c.PortraitSrc = c.PreviewBase + core.PreviewPortrait + "?" + q
		if c.Element != "" {
			q += "&element=" + url.QueryEscape(c.Element)
		}
		c.ThumbSrc = c.PreviewBase + core.PreviewThumb + "?" + q
		p := c.Pad
		c.Dim = fmt.Sprintf("M%d %dH%dV%dH%dZM%d %dh%dv%dh%dZ", -p, -p, cp.W+p, cp.H+p, -p, c.Square.X, c.Square.Y, c.Square.W, c.Square.W, -c.Square.W)
	} else {
		parts := strings.Split(form.Get("square"), ",")
		for len(parts) < 3 {
			parts = append(parts, "")
		}
		c.SquareX, c.SquareY, c.Side = parts[0], parts[1], parts[2]
	}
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
