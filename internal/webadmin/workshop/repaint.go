package workshop

// Repainting the model's sheet (batch UN6, docs/web/workshop.md § "UN6"): in the "Images and
// animations" step, the "Repaint the template" way: download the model's sheet, its numbered guide
// and the layer of its rectangles (GET /workshop/guide/{guide|layer|sheet}_<model>.png), repaint
// in a drawing program, send the sheet back (field "repaint"); it is checked and goes in with the
// draft's form, in the same write. Page texts are English msgids, French in i18n_fr.json.

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"bfserver/internal/unitguide"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// repaintView is a unit's "Repaint the template" way.
type repaintView struct {
	New, CanWrite, Active, Locked bool
	// Model is the model unit; Why says why it cannot be repainted.
	Model, Why string
	// Its sheet, its rectangles (Body: of the character; Effects: effects).
	W, H, Rects, Body, Effects int
	// The addresses of the guide, the layer and the sheet; GuideW, GuideH: the guide's size.
	GuideSrc, LayerSrc, SheetSrc string
	GuideW, GuideH               int
	// Err is the repaint's refusal.
	Err string
}

// Errs counts the refused fields of the way.
func (v *repaintView) Errs() int {
	if v == nil || v.Err == "" {
		return 0
	}
	return 1
}

// guideFileRe matches a file of a model's guide ("guide_10011.png"). "calque" and "planche" are
// the names of layer and sheet before 2026-12-06 (a saved link), accepted for one release
// (legacyGuideFiles).
var guideFileRe = regexp.MustCompile(`^(guide|layer|sheet|calque|planche)_([0-9]{1,10})\.png$`)

// legacyGuideFiles maps the former names of the guide files to the current ones (one release).
var legacyGuideFiles = map[string]string{"calque": core.GuideLayer, "planche": core.GuideSheet}

// guideHref returns the address of file what of model's guide.
func guideHref(what, model string) string { return "/workshop/guide/" + what + "_" + model + ".png" }

// repaintOf returns the "Repaint the template" way of unit d (nil: a new one, with form form); nil:
// not a unit, or it has no animation slots.
func (m *module) repaintOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *repaintView {
	if v.Info.ID != "unit" || !v.Enabled {
		return nil
	}
	st, ok := m.svc().UnitRepaint(r.Context(), d, form)
	if !ok {
		return nil
	}
	rv := &repaintView{New: d == nil, CanWrite: v.CanWrite, Active: st.Active, Locked: st.Locked, Model: st.Model, Why: v.tx(st.Why),
		W: st.W, H: st.H, Rects: st.Rects, Effects: st.Effects, Body: st.Rects - st.Effects, Err: v.ErrFor(core.RepaintField)}
	if st.Why.IsZero() {
		rv.GuideSrc, rv.LayerSrc, rv.SheetSrc = guideHref(core.GuideImage, st.Model), guideHref(core.GuideLayer, st.Model), guideHref(core.GuideSheet, st.Model)
		k := unitguide.Scale(st.W, st.H)
		rv.GuideW, rv.GuideH = st.W*k, st.H*k
	}
	return rv
}

// repaintSent returns the repainted sheet attached to the form (repainted); nil: none.
func repaintSent(r *http.Request) (*core.RepaintSent, error) {
	if r.MultipartForm == nil {
		return nil, nil
	}
	for _, h := range r.MultipartForm.File[core.RepaintField] {
		if h.Filename == "" && h.Size == 0 {
			continue
		}
		file, err := h.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
		file.Close()
		if err != nil {
			return nil, err
		}
		return &core.RepaintSent{Name: h.Filename, Data: data}, nil
	}
	return nil, nil
}

// repaintDone returns the page code after a save that took a repainted sheet, with what its check
// saw ("repaint&out=16&overflow=3,7&shape=9"); "": none.
func repaintDone(rp *core.RepaintSent) string {
	if rp == nil || rp.Report == nil {
		return ""
	}
	q := url.Values{}
	if rp.Report.Outside > 0 {
		q.Set("out", strconv.Itoa(rp.Report.Outside))
		q.Set("overflow", numbers(rp.Report.Overflow, ","))
	}
	if len(rp.Report.Changed) > 0 {
		q.Set("shape", numbers(rp.Report.Changed, ","))
	}
	if len(q) == 0 {
		return "repaint"
	}
	return "repaint&" + q.Encode()
}

func numbers(v []int, sep string) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, sep)
}

var numbersRe = regexp.MustCompile(`^[0-9]{1,6}(,[0-9]{1,6}){0,99}$`)

// repaintNotice returns what a repaint's check saw (after ?done=repaint or created-repaint), to follow
// the page's message, in the language of the request; "" otherwise.
func repaintNotice(r *http.Request, c *webadmin.Ctx) string {
	q := r.URL.Query()
	if f := q.Get("done"); f != "repaint" && f != "created-repaint" {
		return ""
	}
	list := func(name string) []int {
		v := q.Get(name)
		if !numbersRe.MatchString(v) {
			return nil
		}
		var out []int
		for _, p := range strings.Split(v, ",") {
			n, _ := strconv.Atoi(p)
			out = append(out, n)
		}
		return out
	}
	v := &contentView{text: c.Text, lang: c.Lang}
	s := ""
	if n, err := strconv.Atoi(q.Get("out")); err == nil && n > 0 && n < 1<<24 {
		switch over := list("overflow"); {
		case len(over) == 1:
			s += " " + c.T("%d pixel(s) painted outside the rectangles (rectangle %d overflows) were put back as in the template's sprite sheet: the game never shows them, and near an edge they would have bled into the part.", n, over[0])
		case len(over) > 1:
			s += " " + c.T("%d pixel(s) painted outside the rectangles (rectangles %s overflow) were put back as in the template's sprite sheet: the game never shows them, and near an edge they would have bled into the part.", n, listText(v, over))
		default:
			s += " " + c.T("%d pixel(s) painted outside the rectangles were put back as in the template's sprite sheet: the game never shows them, and near an edge they would have bled into the part.", n)
		}
	}
	if changed := list("shape"); len(changed) == 1 {
		s += " " + c.T("The silhouette of rectangle %d changed a lot: check in the preview that the part was not moved.", changed[0])
	} else if len(changed) > 1 {
		s += " " + c.T("The silhouette of rectangles %s changed a lot: check in the preview that no part was moved.", listText(v, changed))
	}
	return s
}

// guide serves a file of a model's guide (the numbered guide, the layer, the sheet) as a PNG.
func (m *module) guide(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	g := guideFileRe.FindStringSubmatch(r.PathValue("file"))
	if g == nil {
		http.NotFound(w, r)
		return
	}
	what := g[1]
	if n, ok := legacyGuideFiles[what]; ok {
		what = n
	}
	data, err := m.svc().UnitGuide(r.Context(), g[2], what)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("Content-Disposition", "inline; filename=\""+g[0]+"\"")
	_, _ = w.Write(data)
}
