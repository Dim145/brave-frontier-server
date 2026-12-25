package imagegen

// Jobs bound to a workshop draft (batches IG3 and IG6, docs/web/imagegen.md § "From a workshop
// draft"): the form opened from a draft's slot (its header, the references the workshop
// proposes, a prompt skeleton, defaults fitted to the slot), the background removal of a
// candidate, and "Use in the draft", which hands the candidate to the workshop (fitted to the
// slot's canvas, deposited like an upload).

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	ig "bfserver/internal/imagegen"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

// Drafts is the workshop seen from this module (*workshop.Service, plugged in by cmd/bfserver).
type Drafts interface {
	GenerationDraft(ctx context.Context, id int64) (workshop.GenDraft, error)
	GenerationTarget(ctx context.Context, id int64, slot string) (workshop.GenDraft, workshop.GenTarget, error)
	GenerationReferences(ctx context.Context, id int64, slot string) ([]workshop.GenReference, error)
	GenerationReferenceData(ctx context.Context, id int64, key string) ([]byte, error)
	UseGenerated(ctx context.Context, actor workshop.Actor, id int64, slot string, candidate []byte, sha string,
		keepBackground bool) (workshop.UseResult, error)
}

// GenerateURL returns the generation form for the slot of target path slot of draft id (the
// link of the draft page).
func GenerateURL(id int64, slot string) string {
	return path + "/generate?draft=" + strconv.FormatInt(id, 10) + "&slot=" + url.QueryEscape(slot)
}

// DraftJobsURL returns the list of the jobs of draft id.
func DraftJobsURL(id int64) string { return path + "?draft=" + strconv.FormatInt(id, 10) }

// draftHref returns the files of draft id on its page.
func draftHref(id int64) string { return "/workshop/" + strconv.FormatInt(id, 10) + "#files" }

// drafts returns the workshop (nil: none).
func (m *module) drafts() Drafts {
	if m.cfg.Drafts == nil {
		return nil
	}
	return m.cfg.Drafts()
}

// isAlt reports whether a slot path is an alternate artwork ("…_2.png").
func isAlt(slot string) bool { return strings.HasSuffix(slot, "_2.png") }

// targetID names the file of a slot path in the audit: a content path, or a pose sheet's own.
func targetID(slot string) string {
	if sheetOf(slot) != "" {
		return slot
	}
	return "content/" + slot
}

// draftView is the header of the form of a draft-bound job.
type draftView struct {
	ID                int64
	Href              string
	Kind, Name, Unit  string
	Element, Template string
	Slot, SlotLabel   string
	Alt               bool
	// Sheet: a pose sheet ("idle"…, batch IG7; "": an artwork); Attack: its kind of attack; Large:
	// a mounted or massive unit; Tall: the unit's height in the game; element: the English name of its element.
	Sheet, Attack        string
	Large                bool
	Tall                 int
	element              string
	W, H                 int
	Refs                 []refOption
	JobsHref             string
	MaxGiven             int
	ReferenceDescription string
}

// refOption is a proposed reference: a checkbox with its thumbnail.
type refOption struct {
	Key, Label, Preview string
	Checked             bool
}

// targetRefusal returns the message of a draft or slot that cannot be the target of a job ("":
// it can).
func (m *module) targetRefusal(c *webadmin.Ctx, err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, workshop.ErrNotFound):
		return c.T("This workshop draft no longer exists (deleted?).")
	case isRefusal(err):
		return c.Localize(err)
	}
	return ""
}

// draftOf returns the header of draft id and slot, its proposed references (chosen: the keys
// sent; nil: all checked), or a refusal; err: a server failure.
func (m *module) draftOf(ctx context.Context, c *webadmin.Ctx, id int64, slot string, chosen []string) (*draftView, string, error) {
	d := m.drafts()
	if d == nil {
		return nil, c.T("The workshop is not available (BF_BALANCE_ROOT empty): a job cannot be bound to a draft."), nil
	}
	g, t, err := d.GenerationTarget(ctx, id, slot)
	if msg := m.targetRefusal(c, err); msg != "" {
		return nil, msg, nil
	}
	if err != nil {
		return nil, "", err
	}
	refs, err := d.GenerationReferences(ctx, id, slot)
	if msg := m.targetRefusal(c, err); msg != "" {
		return nil, msg, nil
	}
	if err != nil {
		return nil, "", err
	}
	v := &draftView{ID: g.ID, Href: draftHref(g.ID), Kind: c.Text(g.KindLabel), Name: g.Name, Unit: g.Unit,
		Element: c.Text(g.Element), Template: g.Template, Slot: slot, SlotLabel: c.Text(t.Slot.Label), Alt: t.Alt, W: t.W, H: t.H,
		JobsHref: DraftJobsURL(g.ID), MaxGiven: ig.MaxGiven, Sheet: t.Sheet, Attack: t.Attack, Large: t.Large, Tall: t.Tall, element: g.Element.ID}
	picked := map[string]bool{}
	for _, k := range chosen {
		picked[k] = true
	}
	for _, r := range refs {
		v.Refs = append(v.Refs, refOption{Key: r.Key, Label: c.Text(r.Label), Preview: r.Preview, Checked: chosen == nil || picked[r.Key]})
	}
	return v, "", nil
}

// given reads the chosen references of a draft-bound form: only keys the workshop proposes.
func (m *module) given(ctx context.Context, id int64, slot string, keys []string) ([]ig.Given, error) {
	d := m.drafts()
	if d == nil || len(keys) == 0 {
		return nil, nil
	}
	refs, err := d.GenerationReferences(ctx, id, slot)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var out []ig.Given
	for _, r := range refs {
		if !want[r.Key] {
			continue
		}
		data, err := d.GenerationReferenceData(ctx, id, r.Key)
		if err != nil {
			return nil, err
		}
		out = append(out, ig.Given{Source: r.Source, Data: data, Whole: r.Whole})
	}
	return out, nil
}

// promptSkeleton returns the text prefilled for a draft's slot (English, the pilot's lessons:
// identity from the references, never re-described; only what they do not show; full body;
// the game's style; no text; a background easy to cut out, or transparent).
func promptSkeleton(dv *draftView, transparent bool) string {
	if dv.Sheet != "" {
		return sheetPrompt(dv, transparent)
	}
	n := len(dv.Refs)
	images := "the reference images"
	switch {
	case n == 1:
		images = "image 1"
	case n == 2:
		images = "images 1 and 2"
	case n > 2:
		images = "images 1 to " + strconv.Itoa(n)
	}
	name := strings.TrimSpace(dv.Name)
	if name == "" {
		name = "the character"
	}
	var b strings.Builder
	if dv.Alt {
		b.WriteString("Create a new alternate artwork for " + name + ", the character shown in " + images + ".")
	} else {
		b.WriteString("Create the full artwork of " + name + ", the character shown in " + images + ".")
	}
	b.WriteString(" Keep their identity exactly as drawn in the references: same face, eyes, hair and body. Do not describe or change them.\n")
	b.WriteString("Theme: THEME (replace this: describe only what the references do not show, such as the outfit, the props, the pose and the effects).\n")
	b.WriteString("Pose: full body, the whole character and their effects inside the frame.\n")
	b.WriteString("Art style: exactly the same as the references: mobile RPG unit splash art, detailed anime illustration, crisp clean lineart, cel shading with soft gradients, vivid saturated colours, glowing magical effects.\n")
	b.WriteString("No text, no logo, no watermark, no frame, no scenery.\n")
	if transparent {
		b.WriteString("The character and effects isolated on a transparent background.")
	} else {
		b.WriteString("The character and effects isolated on a plain solid light grey background (#E6E6E6), to be cut out.")
	}
	return b.String()
}

// nearestAspect returns the aspect ratio of the list closest to w:h ("5:4" for 1,300 × 1,100).
func nearestAspect(list []string, w, h int) string {
	best, bestD := "", math.Inf(1)
	for _, a := range list {
		x, y, ok := strings.Cut(a, ":")
		aw, err1 := strconv.ParseFloat(x, 64)
		ah, err2 := strconv.ParseFloat(y, 64)
		if !ok || err1 != nil || err2 != nil || aw <= 0 || ah <= 0 || w <= 0 || h <= 0 {
			continue
		}
		if d := math.Abs(math.Log(aw/ah) - math.Log(float64(w)/float64(h))); d < bestD {
			best, bestD = a, d
		}
	}
	return best
}

// nearestSize returns the size of the list whose ratio is closest to w:h, the larger on a tie.
func nearestSize(list []ig.Size, w, h int) ig.Size {
	var best ig.Size
	bestD := math.Inf(1)
	for _, s := range list {
		if w <= 0 || h <= 0 {
			break
		}
		d := math.Abs(math.Log(float64(s.W)/float64(s.H)) - math.Log(float64(w)/float64(h)))
		if d < bestD-1e-9 || (math.Abs(d-bestD) < 1e-9 && s.W*s.H > best.W*best.H) {
			best, bestD = s, d
		}
	}
	return best
}

// ---- Background removal --------------------------------------------------------------------

func (m *module) cutout(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.jobID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	src, err := m.s.Store().Job(ctx, id)
	if errors.Is(err, ig.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	sha := r.PostFormValue("sha")
	j, err := m.s.SubmitCutout(ctx, ig.Actor{ID: c.Account.ID, Login: c.Account.Login}, src, sha)
	switch {
	case err != nil && isRefusal(err):
		m.renderJob(w, r, c, http.StatusUnprocessableEntity, src, c.Localize(err))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(ctx, c.Account, c.IP, audit.Entry{Action: "workshop.imagegen.cutout",
		TargetKind: "imagegen_job", TargetID: strconv.FormatInt(j.ID, 10),
		Summary: i18n.Encode(tr.M("background removal job %d of an image of job %d with %s, estimated %s", j.ID, src.ID, j.Model,
			ig.USD(j.CostMicros))),
		After: map[string]any{"job": j.ID, "source_job": src.ID, "source": sha, "model": j.Model, "provider": j.Provider,
			"endpoint": j.Endpoint, "estimated_cost_micro_usd": j.CostMicros, "draft": j.DraftID, "slot": j.Slot}})
	http.Redirect(w, r, path+"/jobs/"+strconv.FormatInt(j.ID, 10), http.StatusSeeOther)
}

// ---- Use in the draft ----------------------------------------------------------------------

func (m *module) use(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.jobID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	j, err := m.s.Store().Job(ctx, id)
	if errors.Is(err, ig.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	refuse := func(msg string) { m.renderJob(w, r, c, http.StatusUnprocessableEntity, j, msg) }
	sha := r.PostFormValue("sha")
	if j.DraftID == 0 {
		refuse(c.T("This job is not bound to a workshop draft: start from the draft's page (\"Generate with AI\" next to its artwork)."))
		return
	}
	if !j.HasResult(sha) {
		refuse(c.Localize(ig.ErrCandidateGone))
		return
	}
	d := m.drafts()
	if d == nil {
		refuse(c.T("The workshop is not available (BF_BALANCE_ROOT empty)."))
		return
	}
	data, err := m.s.Candidate(sha, ig.FileImage)
	if errors.Is(err, ig.ErrNotFound) {
		refuse(c.Localize(ig.ErrCandidateGone))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	res, err := d.UseGenerated(ctx, workshop.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}, j.DraftID, j.Slot, data, sha,
		r.PostFormValue("keep_background") == "1")
	if msg := m.targetRefusal(c, err); msg != "" {
		refuse(msg)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(ctx, c.Account, c.IP, audit.Entry{Action: "workshop.imagegen.use",
		TargetKind: "file", TargetID: targetID(j.Slot),
		Summary: i18n.Encode(tr.M("image of generation job %d put into workshop draft %d", j.ID, j.DraftID)),
		After: map[string]any{"job": j.ID, "candidate": sha, "draft": j.DraftID, "slot": j.Slot, "sha256": res.SHA,
			"canvas": strconv.Itoa(res.Fit.W) + "x" + strconv.Itoa(res.Fit.H),
			"image":  strconv.Itoa(res.Fit.ImageW) + "x" + strconv.Itoa(res.Fit.ImageH), "with_background": res.Fit.Opaque}})
	to := "?done=imagegen#files"
	switch {
	case res.Animated:
		to = "?done=poses#from-poses"
	case res.Sheet != "":
		to = "?done=poses-sheet#from-poses"
	}
	http.Redirect(w, r, "/workshop/"+strconv.FormatInt(j.DraftID, 10)+to, http.StatusSeeOther)
}

// renderJob renders the page of job j (status, problem: a refusal of an action on it).
func (m *module) renderJob(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, j ig.Job, problem string) {
	st, err := m.s.Store().Settings(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	title := c.T("Job %d", j.ID)
	p := m.mux.NewPage(r, c, title, web.Crumb{Label: c.T("Image generation"), Href: path}, web.Crumb{Label: title})
	p.Path = path
	switch j.State {
	case ig.StateDone:
		webadmin.Guide(p, c.T("Look at them at full size: hands, eyes, weapon. Then put the best one in the draft, or try again."), web.MoodHappy)
	case ig.StateError:
		webadmin.Guide(p, c.T("It did not work. The reason is just below."), web.MoodWorried)
	default:
		webadmin.Guide(p, c.T("The drawing is under way. You can leave this page: the images will be here."), web.MoodNeutral)
	}
	p.Problem = problem
	if msg, ok := done[r.URL.Query().Get("done")]; ok && problem == "" {
		p.Notice = c.Text(msg)
	}
	p.Data = jobPage{J: m.jobView(c, st, j, true), JS: m.jsURL}
	m.mux.Render(w, r, status, "imagegen/job", p)
}

// canUse reports whether the account may put a candidate into a draft (the workshop's upload
// right).
func canUse(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermContentWrite) }
