package workshop

// The flow of a content page (batch UN1, docs/web/workshop.md § "The flow"): the steps of the
// kind (for a unit: identity, images and animations, skills), then the preview and "Publish";
// the step rail and the state of each step; the requested files, their bulk upload and the
// other ways to make them.

import (
	"errors"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	core "bfserver/internal/workshop"
)

// Step states (class is-<state> of the rail; never color alone: the text says the state).
const (
	stepDone   = "done"
	stepTodo   = "todo"
	stepErr    = "error"
	stepInfo   = "info"
	stepLocked = "locked"
)

// stepView is a step of the form (identity, files, skills…).
type stepView struct {
	core.Step
	Num       int
	State     string
	StateText string
	Fields    []fieldView   // the main form (Step.Main)
	Sections  []sectionView // its sections
	Files     *filesView    // Step.Files
	// Expert are the fields that rarely change (the number, the model of a draft), folded.
	Expert     []fieldView
	ExpertOpen bool
	// Model is "Start from another template" (new content, main form step).
	Model *modelView
	// Crop is the crop of a unit (batch UN2), in the step of its files; AltCrop, that of its
	// alternate artwork (lots AA4 and AA5).
	Crop, AltCrop *cropView
}

// railItem is a step in the rail at the top of the page.
type railItem struct {
	ID, Title, State, StateText string
	Num                         int
	Current                     bool
	// Link means the step is in the page (an anchor); false: not yet (preview of new content).
	Link bool
}

// filesView holds the requested files, in the step that carries them.
type filesView struct {
	Groups []slotGroup
	// Total, Ready: the requested files, and those that do not block publication.
	Total, Ready int
	// Bulk: the bulk drop zone; Accept: the types it takes; Examples: recognized names;
	// Ident: the content id (files are renamed to it); BulkError: its rejection.
	Bulk      bool
	Accept    string
	Examples  []string
	Ident     string
	BulkError string
	// CopyModel: the files that "Copy from the template" would copy (draft page);
	// OfferCopy: the checkbox of the new form; CopyChecked, CopyError: its state.
	CopyModel   int
	OfferCopy   bool
	CopyChecked bool
	CopyError   string
	// Gen: the AI image generation of the draft (batches IG3 and IG6); nil: none.
	Gen *genView
	// Ways: the ways to make a unit's images (files, sprite, frame by frame, repaint);
	// Problems: what the validation says about the files together; Warned: the files accepted
	// with a warning (batch UN3: a sprite sheet over 2,048 pixels on a side).
	Ways     bool
	Problems []string
	Warned   int
}

type slotGroup struct {
	Title string
	Rows  []slotRow
}

// slotRow is a requested file.
type slotRow struct {
	core.SlotState
	Index int
	// Pattern, Target: the name it recognizes (expression) and the name it will take.
	Pattern, Target string
	// Upload: its file field (file_<slot>) is offered; Accept: its types;
	// UploadError: its rejection. ViaField: the upload field that provides it (the icon).
	Upload      bool
	Accept      string
	UploadError string
	ViaField    string
	// Copy means "Copy a file from the game" is offered (draft page).
	Copy bool
	// Preview: the preview of the uploaded file; ModelPreview: that of the template's file.
	Preview, ModelPreview string
	// Generate: the AI generation form for this slot (batches IG3 and IG6); "": not offered.
	Generate string
	// AISource: the AI candidate the file was made from ("": not generated).
	AISource string
	// Alt: a file of the alternate artwork (lots AA4 and AA5); AltCrop: its crop editor is on
	// the page (a generated portrait or thumbnail then links to it).
	Alt, AltCrop bool
}

// acceptOf returns the file types of a slot.
func acceptOf(typ string) string {
	switch typ {
	case core.SlotPNG:
		return "image/png"
	case core.SlotJPG:
		return "image/jpeg"
	}
	return ".csv,text/csv,text/plain"
}

// foldSections sorts each section's collapsed fields into their groups, and decides what
// opens (an error, a chosen value, the mode these fields serve).
func foldSections(v *contentView, form core.Form) {
	for i := range v.Sections {
		sec := &v.Sections[i]
		var keep []fieldView
		for _, f := range sec.Fields {
			if f.Error != "" || judgedError(v, f.Name) {
				sec.Open = true
			}
			if f.Type == core.FieldPick && strings.TrimSpace(f.Value) != "" {
				sec.Open = true
			}
			if f.Fold.IsZero() {
				keep = append(keep, f)
				continue
			}
			n := len(sec.Folds)
			if n == 0 || sec.Folds[n-1].Title != v.tx(f.Fold) {
				sec.Folds = append(sec.Folds, foldView{Title: v.tx(f.Fold), When: f.FoldOpen})
				n++
			}
			fold := &sec.Folds[n-1]
			fold.Fields = append(fold.Fields, f)
			if f.Error != "" || judgedError(v, f.Name) {
				fold.Open, sec.Open = true, true
			}
			if name, val, ok := strings.Cut(f.FoldOpen, "="); ok && form.Get(name) == val {
				fold.Open = true
			}
		}
		sec.Fields = keep
		if name, val, ok := strings.Cut(sec.OpenWhen, "="); !sec.Collapsed || (ok && form.Get(name) == val) {
			sec.Open = true
		}
	}
}

// buildSteps builds the form steps, their fields, sections and files; files: the requested
// files and their state (validation, or new form).
func (m *module) buildSteps(v *contentView, info core.KindInfo, form core.Form, files []core.SlotState, fileProblems []string) {
	foldSections(v, form)
	steps := core.StepsOf(info)
	claimed := map[string]bool{}
	for _, st := range steps {
		for _, sec := range st.Sections {
			claimed[sec] = true
		}
	}
	hasFiles := len(files) > 0
	num := 0
	for _, st := range steps {
		if st.Files && !hasFiles && !st.Main && len(st.Sections) == 0 {
			continue // no requested file: the step has nothing to show
		}
		num++
		sv := stepView{Step: st, Num: num}
		if st.Main {
			sv.Fields = v.Fields
			sv.Model = v.Model
		}
		for _, sec := range v.Sections {
			own := false
			for _, id := range st.Sections {
				own = own || id == sec.ID
			}
			if own || (st.AllSections && !claimed[sec.ID]) {
				sv.Sections = append(sv.Sections, sec)
			}
		}
		if st.AllSections { // the kind's order
		} else if len(st.Sections) > 1 {
			ordered := make([]sectionView, 0, len(sv.Sections))
			for _, id := range st.Sections {
				for _, sec := range sv.Sections {
					if sec.ID == id {
						ordered = append(ordered, sec)
					}
				}
			}
			sv.Sections = ordered
		}
		if st.Files && hasFiles {
			sv.Files = m.filesOf(v, info, form, files, fileProblems)
		}
		if st.Files {
			sv.Crop, sv.AltCrop = v.Crop, v.AltCrop
		}
		sv.State, sv.StateText = stepState(v, sv)
		if st.Main {
			sv.foldExpert(info)
		}
		v.Steps = append(v.Steps, sv)
	}
	// The preview and "Publish".
	v.PreviewNum, v.PublishNum = num+1, num+2
	for _, sv := range v.Steps {
		v.Rail = append(v.Rail, railItem{ID: sv.ID, Title: v.tx(sv.Title), State: sv.State, StateText: sv.StateText, Num: sv.Num, Link: true})
	}
	preview := railItem{ID: "preview", Title: v.tx(tr.N("Preview")), Num: v.PreviewNum, State: stepLocked, StateText: v.tx(tr.N("after the creation"))}
	publish := railItem{ID: "publish", Title: v.tx(tr.N("Publish")), Num: v.PublishNum, State: stepLocked, StateText: v.tx(tr.N("after the creation"))}
	if v.Draft != nil {
		preview.Link, publish.Link = true, true
		preview.State, preview.StateText = stepInfo, v.tx(tr.N("to look at"))
		if j := v.Judgment; j != nil {
			switch j.Status {
			case core.VerdictReady:
				preview.State, preview.StateText = stepDone, v.tx(tr.N("ready to publish"))
				if v.Draft.IsPublished() && !v.Draft.Pending() {
					preview.StateText = v.tx(tr.N("nothing pending"))
				}
			case core.VerdictIncomplete:
				preview.State, preview.StateText = stepTodo, v.tx(tr.N("incomplete"))
			case core.VerdictRefused:
				preview.State, preview.StateText = stepErr, v.tx(tr.N("rejected"))
			}
		}
		switch {
		case v.Draft.IsPublished() && !v.Draft.Pending():
			publish.State, publish.StateText = stepDone, v.tx(tr.N("published"))
		case v.Judgment != nil && v.Judgment.Status == core.VerdictReady:
			publish.State, publish.StateText = stepTodo, v.tx(tr.N("waiting for \"Publish\""))
		default:
			publish.State, publish.StateText = stepLocked, v.tx(tr.N("not ready yet"))
		}
	}
	v.Rail = append(v.Rail, preview, publish)
	for i := range v.Rail {
		if v.Rail[i].State != stepDone && v.Rail[i].State != stepLocked {
			v.Rail[i].Current = true
			break
		}
	}
}

// foldExpert moves the number and the model out of the essential fields, once they have a value.
// Neither is "required" for the browser there: it cannot show its message in a closed block, and
// the server checks them anyway.
func (sv *stepView) foldExpert(info core.KindInfo) {
	var kept []fieldView
	for _, f := range sv.Fields {
		if f.Value == "" || (f.Type != core.FieldID && f.Name != info.ModelField) {
			kept = append(kept, f)
			continue
		}
		f.Required = false
		sv.Expert = append(sv.Expert, f)
		sv.ExpertOpen = sv.ExpertOpen || f.Error != ""
	}
	sv.Fields = kept
}

// stepState returns the state of a form step, in words.
func stepState(v *contentView, sv stepView) (string, string) {
	errs := 0
	count := func(fields []fieldView) {
		for _, f := range fields {
			if f.Error != "" || f.UploadError != "" || judgedError(v, f.Name) {
				errs++
			}
		}
	}
	count(sv.Fields)
	for _, sec := range sv.Sections {
		count(sec.Fields)
		for _, fold := range sec.Folds {
			count(fold.Fields)
		}
	}
	if sv.Crop != nil {
		errs += sv.Crop.Errs() // batch UN2: the crop fields
	}
	if sv.AltCrop != nil {
		errs += sv.AltCrop.Errs() // lots AA4 and AA5: the alternate square
	}
	if sv.Files != nil {
		errs += v.Frames.Errs() // batch UN4: the frame-by-frame import
		errs += v.Sprite.Errs() // batch UN5: from a sprite
		errs += v.Poses.Errs()  // batch IG7: from pose sheets
		// Batch UN6: repainting the model.
		errs += v.Repaint.Errs()
	}
	fs := sv.Files
	if fs != nil {
		for _, g := range fs.Groups {
			for _, r := range g.Rows {
				if r.UploadError != "" {
					errs++
				}
			}
		}
		if fs.BulkError != "" || fs.CopyError != "" {
			errs++
		}
	}
	switch {
	case errs == 1:
		return stepErr, v.tx(tr.N("1 point to fix"))
	case errs > 1:
		return stepErr, v.tx(tr.M("%d points to fix", errs))
	case fs != nil && len(fs.Problems) > 0:
		return stepErr, v.tx(tr.N("do not fit together"))
	case fs != nil && fs.Ready < fs.Total:
		missing := fs.Total - fs.Ready
		if missing == 1 {
			return stepTodo, v.tx(tr.N("1 file to provide"))
		}
		return stepTodo, v.tx(tr.M("%d files to provide", missing))
	case fs != nil && v.Draft != nil && fs.Warned > 0:
		if fs.Warned > 1 {
			return stepTodo, v.tx(tr.M("%d of %d, %d warnings", fs.Ready, fs.Total, fs.Warned))
		}
		return stepTodo, v.tx(tr.M("%d of %d, 1 warning", fs.Ready, fs.Total))
	case fs != nil && v.Draft != nil:
		return stepDone, v.tx(tr.M("%d of %d", fs.Ready, fs.Total))
	case v.New:
		return stepTodo, v.tx(tr.N("to fill in"))
	}
	return stepDone, v.tx(tr.N("done"))
}

// judgedError reports whether the dry-run validation rejects field name.
func judgedError(v *contentView, name string) bool {
	if v.Judgment == nil || len(v.Errors) > 0 {
		return false
	}
	for _, e := range v.Judgment.Errors {
		if e.Field == name {
			return true
		}
	}
	return false
}

// filesOf returns the requested files, sorted by group, and what the page offers for them.
func (m *module) filesOf(v *contentView, info core.KindInfo, form core.Form, files []core.SlotState, problems []string) *filesView {
	fv := &filesView{Ident: form.Get("id"), Ways: info.ID == "unit", Problems: problems, BulkError: v.ErrFor(core.BulkField),
		CopyError: v.ErrFor(core.CopyModelField), CopyModel: v.CopyModel, Gen: v.Gen}
	write := v.CanWrite && v.Enabled
	// The files provided by an upload field (an item's icon): through it, not through the list.
	via := map[string]string{}
	for _, f := range info.Fields {
		if f.Upload != "" && f.Images != "" {
			if name := form.Get(f.Name); name != "" {
				via[f.Images+"/"+name] = v.tx(f.Label)
			}
		}
	}
	accepts := map[string]bool{}
	var accept []string
	uploads := 0
	for i, st := range files {
		// Batch UN2: a missing generated file is not to be provided: it is drawn from the artwork.
		if !(st.Slot.Generated && st.File == nil && !st.Ready()) {
			fv.Total++
			if st.Ready() {
				fv.Ready++
			}
		}
		if st.Warn {
			fv.Warned++
			v.Warned = true
		}
		row := slotRow{SlotState: st, Index: i, Pattern: core.SlotPattern(st.Slot, fv.Ident), Target: path.Base(st.Slot.Path),
			Accept: acceptOf(st.Slot.Type), ViaField: via[st.Slot.Path], UploadError: v.ErrFor(core.SlotFieldPrefix + st.Slot.Name)}
		open := st.State != core.FilePublished && st.State != core.FileInGame
		row.Upload = write && open && row.ViaField == ""
		row.Copy = write && open && v.Draft != nil && st.Slot.Model != ""
		if v.Gen != nil && open {
			row.Generate = v.Gen.Slots[st.Slot.Name]
		}
		if st.File != nil {
			row.AISource = st.File.AICandidate()
		}
		row.Alt, row.AltCrop = strings.HasPrefix(st.Slot.Name, "alt-"), v.AltCrop != nil
		image := st.Slot.Type == core.SlotPNG || st.Slot.Type == core.SlotJPG
		if image && st.File != nil && v.Draft != nil {
			row.Preview = "/workshop/" + strconv.FormatInt(v.Draft.ID, 10) + "/file/" + st.Slot.Name
		} else if image && st.Slot.Model != "" && !st.Slot.Generated && st.File == nil && st.State != core.FileInGame && st.State != core.FilePublished {
			row.ModelPreview = "/content/" + st.Slot.Model
		}
		if row.Upload {
			uploads++
			if !accepts[row.Accept] {
				accepts[row.Accept] = true
				accept = append(accept, row.Accept)
			}
			if len(fv.Examples) < 3 && st.Slot.Model != "" {
				fv.Examples = append(fv.Examples, path.Base(st.Slot.Model))
			}
		}
		if n := len(fv.Groups); n == 0 || fv.Groups[n-1].Title != v.tx(st.Slot.Group) {
			fv.Groups = append(fv.Groups, slotGroup{Title: v.tx(st.Slot.Group)})
		}
		g := &fv.Groups[len(fv.Groups)-1]
		g.Rows = append(g.Rows, row)
	}
	fv.Bulk = uploads >= 2
	fv.Accept = strings.Join(accept, ",")
	if v.New && write {
		for _, st := range files {
			if st.Slot.Model != "" && !st.Slot.Generated && st.State == core.FileMissing {
				fv.OfferCopy = true
			}
		}
		fv.CopyChecked = v.CopyChecked
	}
	return fv
}

// sentOf returns the files attached to the form: those of the upload fields (filesOf), those
// of the bulk drop zone (files; role chosen in the page: role_<n>, and role_<n>_name, the
// name of the file it designates), those of the slots (file_<slot>), and the "copy
// from the template" checkbox.
func sentOf(r *http.Request, k core.Kind) (core.Sent, error) {
	fields, err := filesOf(r, k)
	if err != nil {
		return core.Sent{}, err
	}
	sent := core.Sent{Fields: fields, CopyModel: r.PostFormValue(core.CopyModelField) != ""}
	if k.Info().ID == "unit" { // batch UN4: the frame-by-frame import, or its settings
		if sent.Frames, err = framesSent(r); err != nil {
			return core.Sent{}, err
		}
		if sent.Sprite, err = spriteSent(r); err != nil { // lot UN5
			return core.Sent{}, err
		}
		if sent.Repaint, err = repaintSent(r); err != nil { // batch UN6
			return core.Sent{}, err
		}
		if sent.Poses, err = posesSent(r); err != nil { // batch IG7
			return core.Sent{}, err
		}
	}
	if r.MultipartForm == nil {
		return sent, nil
	}
	read := func(h *multipart.FileHeader) ([]byte, error) {
		file, err := h.Open()
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, core.MaxFileBytes+1))
	}
	for i, h := range r.MultipartForm.File[core.BulkField] {
		if h.Filename == "" && h.Size == 0 {
			continue // no file chosen
		}
		data, err := read(h)
		if err != nil {
			return core.Sent{}, err
		}
		n := strconv.Itoa(i)
		role := strings.TrimSpace(r.PostFormValue("role_" + n))
		if role == "-" {
			continue // "Do not send"
		}
		if name := r.PostFormValue("role_" + n + "_name"); role != "" && name != "" && name != h.Filename {
			return core.Sent{}, errRoles
		}
		sent.Files = append(sent.Files, core.SentFile{Name: h.Filename, Slot: role, Data: data, Field: core.BulkField})
	}
	for _, field := range slices.Sorted(maps.Keys(r.MultipartForm.File)) {
		slot, ok := strings.CutPrefix(field, core.SlotFieldPrefix)
		if !ok || slot == "" {
			continue
		}
		for _, h := range r.MultipartForm.File[field] {
			if h.Filename == "" && h.Size == 0 {
				continue
			}
			data, err := read(h)
			if err != nil {
				return core.Sent{}, err
			}
			sent.Files = append(sent.Files, core.SentFile{Name: h.Filename, Slot: slot, Data: data, Field: field})
		}
	}
	return sent, nil
}

// errRoles: the chosen roles no longer match the uploaded files (the list has changed).
var errRoles = errors.New("roles of the files")

// sentAny reports whether files are attached.
func sentAny(s core.Sent) bool {
	return len(s.Fields) > 0 || len(s.Files) > 0 || s.CopyModel || (s.Sprite != nil && len(s.Sprite.Data) > 0) || s.Repaint != nil ||
		(s.Poses != nil && len(s.Poses.Sheets) > 0)
}

// sentCount counts the files attached for slots.
func sentCount(s core.Sent) int { return len(s.Files) }
