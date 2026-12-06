package workshop

// The frame-by-frame import of a unit (batch UN4, docs/web/workshop.md § "UN4"): in the "Images
// and animations" step, the "Frame by frame" way: for each animation, its frames (a GIF, an
// APNG, PNGs, an Aseprite export), its durations, its Aseprite tag; the scaling; the hit
// timings of the template. Once imported, each animation shows its preview on the ground, the
// anchor as a cross (a click sets it, or its x and y fields), and its durations. Everything
// goes with the draft's form ("Save"), in the same write.

import (
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"bfserver/internal/unitframes"
	core "bfserver/internal/workshop"
)

// framesView is the "Frame by frame" way of a unit.
type framesView struct {
	New bool
	// Seqs are the unit's animations (those of its template), in order.
	Seqs []framesSeqView
	// Scale is the chosen scaling ("1" to "4"); Scales: the choices.
	Scale  string
	Scales []string
	// Err, ScaleErr are the rejections of the whole import and of the scaling.
	Err, ScaleErr string
	// The hits of the attack (the template's, kept) and of the Brave Burst, in words.
	HitsText    string
	LastHit     int
	ModelAttack string
	BurstText   string
	BurstName   string
	// Imported: an animation comes from the import; Locked: a file of the battle animation is
	// published (no more import); the imported sprite sheet.
	Imported, Locked bool
	SheetW, SheetH   int
	Images           int
	// Open means the import is expanded (nothing imported yet, or a rejection to fix).
	Open bool
	// CanWrite means the fields are offered (write right, overlay active).
	CanWrite bool
}

// framesSeqView is one animation.
type framesSeqView struct {
	Name, Label, Title string
	// The import: the submitted values (after a rejection) and the rejections.
	Ticks, Tag                  string
	FilesErr, TicksErr, TagErr  string
	FilesID, TicksID, TagID     string
	FilesDesc, TicksDesc, TagDs string
	// Imported: its sequence comes from the import; Format: the format of its frames, in words;
	// GIF: the warning; Published: published (no more adjusting).
	Imported    bool
	Format      string
	GIF         bool
	Published   bool
	Composed    bool
	Steps       int
	Total       string
	TuneTicks   string
	TuneX       string
	TuneY       string
	TuneErrX    string
	TuneErrTick string
	// The preview: the composed animation (Src), its W × H frame, the anchor at (AX, AY), the
	// view (ViewBox), the cross (Mark), the ground (GroundX1, GroundX2), the length of a cross
	// arm (Arm).
	Src                string
	W, H, AX, AY       int
	ViewBox, Mark      string
	GroundX1, GroundX2 int
	Arm                int
	// Short: the imported attack ends before the last hit (in words).
	Short string
}

// Errs counts the rejected import fields.
func (f *framesView) Errs() int {
	if f == nil {
		return 0
	}
	n := 0
	for _, e := range []string{f.Err, f.ScaleErr} {
		if e != "" {
			n++
		}
	}
	for _, s := range f.Seqs {
		for _, e := range []string{s.FilesErr, s.TicksErr, s.TagErr, s.TuneErrX, s.TuneErrTick} {
			if e != "" {
				n++
			}
		}
	}
	return n
}

// formatLabel returns the image format of an imported animation, in words.
func formatLabel(v *contentView, f string) string {
	switch f {
	case unitframes.FormatGIF:
		return "GIF"
	case unitframes.FormatAPNG:
		return "APNG"
	case unitframes.FormatPNG:
		return v.tx(tr.N("PNG sequence"))
	case unitframes.FormatAseprite:
		return v.tx(tr.N("Aseprite export"))
	}
	return f
}

// ticksText returns a duration in sixtieths, in words ("28 sixtieths, 0.47 s").
func ticksText(v *contentView, t int) string {
	s := strconv.FormatFloat(float64(t)/unitframes.TicksPerSecond, 'f', 2, 64)
	return v.tx(tr.M("%d sixtieths, %s s", t, v.decimal(s)))
}

// listText formats 26, 44 and 62.
func listText(v *contentView, n []int) string {
	parts := make([]string, len(n))
	for i, x := range n {
		parts[i] = strconv.Itoa(x)
	}
	if len(parts) <= 1 {
		return strings.Join(parts, "")
	}
	return v.tx(tr.M("%s and %s", strings.Join(parts[:len(parts)-1], ", "), parts[len(parts)-1]))
}

// framesOf returns the "Frame by frame" way of unit d (nil: new, with form form); nil: it is
// not a unit, or it has no animation slots.
func (m *module) framesOf(r *http.Request, v *contentView, d *core.Draft, form core.Form) *framesView {
	if v.Info.ID != "unit" || !v.Enabled {
		return nil
	}
	st, ok := m.svc().UnitFrames(r.Context(), d, form)
	if !ok {
		return nil
	}
	posted := r.Method == http.MethodPost
	fv := &framesView{New: d == nil, Imported: st.Imported, Locked: st.Locked, SheetW: st.SheetW, SheetH: st.SheetH, Images: st.Images,
		Err: v.ErrFor(core.FramesField), ScaleErr: v.ErrFor(core.FramesScaleField), Scale: "1", Scales: []string{"1", "2", "3", "4"},
		CanWrite: v.CanWrite, BurstName: st.BurstName}
	if posted && r.PostFormValue(core.FramesScaleField) != "" {
		fv.Scale = r.PostFormValue(core.FramesScaleField)
	}
	if len(st.Hits) > 0 {
		fv.HitsText, fv.LastHit = listText(v, st.Hits), st.Hits[len(st.Hits)-1]
	}
	if st.ModelAttack > 0 {
		fv.ModelAttack = ticksText(v, st.ModelAttack)
	}
	if len(st.Burst) > 0 {
		fv.BurstText = v.tx(tr.M("%d hit(s), from %d to %d", len(st.Burst), st.Burst[0], st.Burst[len(st.Burst)-1]))
	}
	base := ""
	if d != nil {
		base = "/workshop/" + strconv.FormatInt(d.ID, 10) + "/preview/"
	}
	for _, s := range st.Seqs {
		sv := framesSeqView{Name: s.Name, Label: v.tx(s.Label), Title: v.tx(core.SeqTitle(s.Name)),
			FilesErr: v.ErrFor(core.FramesFilesPrefix + s.Name), TicksErr: v.ErrFor(core.FramesTicksPrefix + s.Name), TagErr: v.ErrFor(core.FramesTagPrefix + s.Name),
			TuneErrX: v.ErrFor(core.FramesTunePrefix + s.Name + "_x"), TuneErrTick: v.ErrFor(core.FramesTunePrefix + s.Name + "_durations"),
			Imported: s.Format != "", Format: formatLabel(v, s.Format), GIF: s.Format == unitframes.FormatGIF, Published: s.Published, Composed: s.Composed,
			Steps: len(s.Ticks)}
		if s.Format == unitframes.FormatPNG && len(s.Ticks) == 1 {
			sv.Format = v.tx(tr.N("still PNG"))
		}
		sv.FilesID, sv.TicksID, sv.TagID = "f-"+core.FramesFilesPrefix+s.Name, "f-"+core.FramesTicksPrefix+s.Name, "f-"+core.FramesTagPrefix+s.Name
		sv.FilesDesc, sv.TicksDesc, sv.TagDs = describedBy("images-help", sv.FilesID, sv.FilesErr), describedBy("durations-help", sv.TicksID, sv.TicksErr),
			describedBy("label-help", sv.TagID, sv.TagErr)
		if posted {
			sv.Ticks, sv.Tag = r.PostFormValue(core.FramesTicksPrefix+s.Name), r.PostFormValue(core.FramesTagPrefix+s.Name)
		}
		if sv.FilesErr != "" || sv.TicksErr != "" || sv.TagErr != "" {
			fv.Open = true
		}
		if sv.Imported && s.Composed {
			total := 0
			for _, t := range s.Ticks {
				total += t
			}
			sv.Total = ticksText(v, total)
			sv.TuneTicks = unitframes.TicksText(s.Ticks)
			l := s.Layout
			sv.W, sv.H, sv.AX, sv.AY = l.W, l.H, l.Origin.X, l.Origin.Y
			sv.TuneX, sv.TuneY = strconv.Itoa(sv.AX), strconv.Itoa(sv.AY)
			if posted && (sv.TuneErrX != "" || sv.TuneErrTick != "") {
				sv.TuneX = r.PostFormValue(core.FramesTunePrefix + s.Name + "_x")
				sv.TuneY = r.PostFormValue(core.FramesTunePrefix + s.Name + "_y")
				sv.TuneTicks = r.PostFormValue(core.FramesTunePrefix + s.Name + "_durations")
			}
			x0, y0 := min(0, sv.AX), min(0, sv.AY)
			x1, y1 := max(sv.W, sv.AX), max(sv.H, sv.AY)
			pad := max(6, max(x1-x0, y1-y0)/8)
			sv.ViewBox = fmt.Sprintf("%d %d %d %d", x0-pad, y0-pad, x1-x0+2*pad, y1-y0+2*pad)
			sv.GroundX1, sv.GroundX2 = x0-pad, x1+pad
			sv.Arm = max(3, max(x1-x0, y1-y0)/14)
			sv.Mark = fmt.Sprintf("M%d %dh%dM%d %dv%d", sv.AX-sv.Arm, sv.AY, 2*sv.Arm, sv.AX, sv.AY-sv.Arm, 2*sv.Arm)
			sv.Src = base + s.Name
			if s.Name == "atk" && fv.LastHit > 0 && total < fv.LastHit {
				sv.Short = v.tx(tr.M("The imported attack lasts %d sixtieths, and the template's last hit strikes at %d: the last damage will show after the end of the animation (the game does it for 123 of its 2,132 units). Lengthen it if the hit must show.", total, fv.LastHit))
			}
		}
		fv.Seqs = append(fv.Seqs, sv)
	}
	if fv.Err != "" || fv.ScaleErr != "" || !fv.Imported {
		fv.Open = true
	}
	return fv
}

// describedBy returns the descriptions of an import field: the shared help, and its rejection.
func describedBy(help, id, err string) string {
	if err != "" {
		return help + " " + id + "-err"
	}
	return help
}

// seqNameRe matches a unit sequence name ("idle", "atk").
var seqNameRe = regexp.MustCompile(`^[a-z]{1,16}$`)

// framesSent returns the frame-by-frame import attached to a unit's form (images_<seq>,
// durations_<seq>, label_<seq>, scale), and the settings of the imported animations
// (setting_<seq>_x, _y, _durations); nil: none of these.
func framesSent(r *http.Request) (*core.FramesImport, error) {
	fi := &core.FramesImport{Seqs: map[string]core.FramesInput{}, Tune: map[string]core.FramesTune{}, Scale: strings.TrimSpace(r.PostFormValue(core.FramesScaleField))}
	found := false
	input := func(seq string) core.FramesInput { return fi.Seqs[seq] }
	if r.MultipartForm != nil {
		for field, heads := range r.MultipartForm.File {
			seq, ok := strings.CutPrefix(field, core.FramesFilesPrefix)
			if !ok || !seqNameRe.MatchString(seq) {
				continue
			}
			in := input(seq)
			for _, h := range heads {
				if h.Filename == "" && h.Size == 0 {
					continue
				}
				data, err := readHeader(h)
				if err != nil {
					return nil, err
				}
				in.Files = append(in.Files, unitframes.File{Name: h.Filename, Data: data})
				found = true
			}
			fi.Seqs[seq] = in
		}
	}
	for field := range r.PostForm {
		switch {
		case strings.HasPrefix(field, core.FramesTicksPrefix):
			if seq := strings.TrimPrefix(field, core.FramesTicksPrefix); seqNameRe.MatchString(seq) {
				in := input(seq)
				in.Ticks = strings.TrimSpace(r.PostFormValue(field))
				fi.Seqs[seq] = in
			}
		case strings.HasPrefix(field, core.FramesTagPrefix):
			if seq := strings.TrimPrefix(field, core.FramesTagPrefix); seqNameRe.MatchString(seq) {
				in := input(seq)
				in.Tag = strings.TrimSpace(r.PostFormValue(field))
				fi.Seqs[seq] = in
			}
		case strings.HasPrefix(field, core.FramesTunePrefix):
			rest := strings.TrimPrefix(field, core.FramesTunePrefix)
			seq, what, ok := strings.Cut(rest, "_")
			if !ok || !seqNameRe.MatchString(seq) {
				continue
			}
			t := fi.Tune[seq]
			v := strings.TrimSpace(r.PostFormValue(field))
			switch what {
			case "x":
				t.X = v
			case "y":
				t.Y = v
			case "durations":
				t.Ticks = v
			default:
				continue
			}
			fi.Tune[seq] = t
			found = true
		}
	}
	if !found {
		return nil, nil
	}
	return fi, nil
}

// readHeader reads the attached file h (8 MiB at most: beyond that, the check rejects it).
func readHeader(h *multipart.FileHeader) ([]byte, error) {
	file, err := h.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
}

// framesDone returns the page code after a save that imports (imported, imported-gif) or
// adjusts (rule) the animation; "": neither.
func framesDone(fi *core.FramesImport, changed bool) string {
	switch {
	case fi.HasFiles() && fi.HasGIF():
		return "imported-gif"
	case fi.HasFiles():
		return "imported"
	case fi != nil && changed:
		return "rule"
	}
	return ""
}
