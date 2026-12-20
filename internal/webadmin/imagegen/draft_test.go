package imagegen

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	ig "bfserver/internal/imagegen"
	"bfserver/internal/workshop"
)

func opaquePNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{230, 230, 230, 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// fakeDrafts is the workshop: one draft, its targets and references.
type fakeDrafts struct {
	mu   sync.Mutex
	d    workshop.GenDraft
	refs []workshop.GenReference
	data map[string][]byte
	gone bool
	used []fakeUse
}

type fakeUse struct {
	id         int64
	slot, sha  string
	keep       bool
	candidate  []byte
	actorLogin string
}

var errNoSlot = &i18n.Error{Msg: i18n.Msg{ID: "No such slot in this draft."}}

func (f *fakeDrafts) GenerationDraft(_ context.Context, id int64) (workshop.GenDraft, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone || id != f.d.ID {
		return workshop.GenDraft{}, workshop.ErrNotFound
	}
	return f.d, nil
}

func (f *fakeDrafts) GenerationTarget(ctx context.Context, id int64, slot string) (workshop.GenDraft, workshop.GenTarget, error) {
	g, err := f.GenerationDraft(ctx, id)
	if err != nil {
		return g, workshop.GenTarget{}, err
	}
	t, ok := g.Target(slot)
	if !ok || t.Frozen {
		return g, t, errNoSlot
	}
	return g, t, nil
}

func (f *fakeDrafts) GenerationReferences(ctx context.Context, id int64, slot string) ([]workshop.GenReference, error) {
	if _, _, err := f.GenerationTarget(ctx, id, slot); err != nil {
		return nil, err
	}
	return f.refs, nil
}

func (f *fakeDrafts) GenerationReferenceData(_ context.Context, _ int64, key string) ([]byte, error) {
	if d, ok := f.data[key]; ok {
		return d, nil
	}
	return nil, workshop.ErrNotFound
}

func (f *fakeDrafts) UseGenerated(ctx context.Context, actor workshop.Actor, id int64, slot string, candidate []byte, sha string,
	keep bool) (workshop.UseResult, error) {
	_, t, err := f.GenerationTarget(ctx, id, slot)
	if err != nil {
		return workshop.UseResult{}, err
	}
	if clear, _ := ig.HasTransparency(candidate); !keep && !clear {
		return workshop.UseResult{}, workshop.ErrOpaque
	}
	f.mu.Lock()
	f.used = append(f.used, fakeUse{id: id, slot: slot, sha: sha, keep: keep, candidate: candidate, actorLogin: actor.Login})
	f.mu.Unlock()
	return workshop.UseResult{SHA: strings.Repeat("c", 64), Fit: workshop.Fit{W: t.W, H: t.H, ImageW: 40, ImageH: 32, Scale: 1, Opaque: keep}}, nil
}

// unitDraft is draft 7, unit 910031 (template 10031), artwork and alternate artwork open.
func unitDraft() *fakeDrafts {
	art, alt := "unit/img/unit_ills_full_910031.png", "unit/img/unit_ills_full_910031_2.png"
	return &fakeDrafts{
		d: workshop.GenDraft{ID: 7, Kind: "unit", KindLabel: i18n.Msg{ID: "Unit"}, Unit: "910031", Name: "Atelier Sennie",
			Template: "10031", Element: i18n.Msg{ID: "Fire"}, AltPath: alt, Targets: []workshop.GenTarget{
				{Slot: workshop.Slot{Name: "ills-full", Label: i18n.Msg{ID: "Artwork"}, Path: art}, W: 1300, H: 1100, RefPath: "unit/img/unit_ills_full_10031.png"},
				{Slot: workshop.Slot{Name: "alt-full", Label: i18n.Msg{ID: "Alternate artwork"}, Path: alt}, Alt: true, W: 640, H: 960, RefPath: "draft:ills-full"},
			}},
		refs: []workshop.GenReference{
			{Key: "draft:ills-full", Source: "draft:7:ills-full", Label: i18n.Msg{ID: "Artwork of the draft"}, Preview: "/workshop/7/file/ills-full"},
			{Key: "game:unit/img/unit_ills_full_10031.png", Source: "unit:10031", Label: i18n.Msg{ID: "Template artwork"},
				Path: "unit/img/unit_ills_full_10031.png", Preview: "/content/unit/img/unit_ills_full_10031.png"},
		},
		data: map[string][]byte{"draft:ills-full": pngOf(64, 64), "game:unit/img/unit_ills_full_10031.png": pngOf(48, 40)},
	}
}

func (e *env) waitJob(id int64) ig.Job {
	e.t.Helper()
	var j ig.Job
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		j, _ = e.svc.Store().Job(ctx, id)
		if j.Finished() || time.Now().After(deadline) {
			break
		}
	}
	if j.State != ig.StateDone {
		e.t.Fatalf("job %d: %s %v", id, j.State, j.Error)
	}
	return j
}

// TestDraftForm (batches IG3 and IG6): the form opened from a draft's slot: its header, the
// proposed references checked, the prompt skeleton, the ratio of the slot, 2K; the job keeps
// the draft, the slot and the chosen references (only those proposed); the list of the draft's
// jobs; refusals of a draft or slot that cannot be bound.
func TestDraftForm(t *testing.T) {
	e := newEnv(t, true)
	e.drafts = unitDraft()
	b := e.owner()
	e.saveKey(b, falKey, "20")
	art := "unit/img/unit_ills_full_910031.png"
	page := b.get(GenerateURL(7, art))
	if page.code != http.StatusOK {
		t.Fatalf("form: %d\n%s", page.code, page.body)
	}
	for _, want := range []string{"Artwork for a workshop draft", `href="/workshop/7#files"`, "Atelier Sennie", "910031", "Fire", "10031",
		"content/" + art, "1300 × 1100", `name="ref" value="draft:ills-full" checked`,
		`name="ref" value="game:unit/img/unit_ills_full_10031.png" checked`, `src="/workshop/7/file/ills-full"`,
		`name="draft" value="7"`, `name="slot" value="` + art + `"`, "the character shown in images 1 and 2",
		"Theme: THEME", "No text, no logo, no watermark", `<option value="5:4" selected>`, `<option value="2K" selected>`} {
		if !strings.Contains(page.body, want) {
			t.Errorf("form: %q missing", want)
		}
	}
	checkPage(t, "draft form", page.body)
	if strings.Contains(page.body, "re-describe") || strings.Contains(page.body, "red eyes") {
		t.Error("skeleton describes the identity")
	}
	// The alternate artwork slot: its own title, its own canvas ratio (640 × 960: 2:3).
	alt := b.get(GenerateURL(7, "unit/img/unit_ills_full_910031_2.png"))
	if !strings.Contains(alt.body, "Alternate artwork for a workshop draft") || !strings.Contains(alt.body, "new alternate artwork for Atelier Sennie") ||
		!strings.Contains(alt.body, `<option value="2:3" selected>`) {
		t.Errorf("alternate form:\n%s", alt.body)
	}
	// Send: one reference kept, an unknown key ignored.
	r := b.upload(GenerateURL(7, art), "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"Theme: summer festival."},
		"images": {"1"}, "aspect": {"5:4"}, "resolution": {"2K"}, "draft": {"7"}, "slot": {art},
		"ref": {"game:unit/img/unit_ills_full_10031.png", "game:../../etc/passwd"}})
	if r.code != http.StatusSeeOther || r.loc != "/imagegen/jobs/1" {
		t.Fatalf("generate: %d %q\n%s", r.code, r.loc, r.body)
	}
	j := e.waitJob(1)
	if j.DraftID != 7 || j.Slot != art || j.Op != ig.OpGenerate || len(j.Refs) != 1 || j.Refs[0].Source != "unit:10031" {
		t.Errorf("job: %+v", j)
	}
	if a := e.audits("workshop.imagegen.generate"); len(a) != 1 || !strings.Contains(a[0], `"draft":7`) || !strings.Contains(a[0], `"slot":"`+art+`"`) {
		t.Errorf("audit: %v", a)
	}
	// The draft's jobs; the job page links back.
	if r := b.get(DraftJobsURL(7)); !strings.Contains(r.body, "Jobs of workshop draft #7") || !strings.Contains(r.body, "/imagegen/jobs/1") ||
		!strings.Contains(r.body, `href="/workshop/7#files"`) {
		t.Errorf("draft jobs:\n%s", r.body)
	}
	if r := b.get(DraftJobsURL(8)); strings.Contains(r.body, "/imagegen/jobs/1\"") {
		t.Error("another draft lists the job")
	}
	jp := b.get("/imagegen/jobs/1")
	if !strings.Contains(jp.body, "Workshop draft") || !strings.Contains(jp.body, `href="/workshop/7#files"`) || !strings.Contains(jp.body, "Use as artwork") {
		t.Errorf("job page:\n%s", jp.body)
	}
	checkPage(t, "draft job", jp.body)
	// Refusals.
	for _, c := range []struct{ url, want string }{
		{GenerateURL(7, "unit/img/unit_anime_910031.png"), "No such slot in this draft."},
		{GenerateURL(9, art), "This workshop draft no longer exists"},
	} {
		if r := b.get(c.url); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, c.want) {
			t.Errorf("%s: %d", c.url, r.code)
		}
	}
	r = b.upload(GenerateURL(7, art), "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"x"}, "images": {"1"},
		"draft": {"7"}, "slot": {"unit/img/unit_ills_full_10031.png"}})
	if r.code != http.StatusUnprocessableEntity {
		t.Errorf("job on a slot of another unit: %d", r.code)
	}
	// No workshop: refused.
	e.drafts = nil
	if r := b.get(GenerateURL(7, art)); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The workshop is not available") {
		t.Errorf("without the workshop: %d", r.code)
	}
}

// TestDraftCutoutAndUse: "Remove background" on an opaque candidate (a job of its own: one
// image, the cutout model, the candidate as its only reference, same draft and slot, counted
// against the cap), "already transparent" on its result; "Use as artwork" hands the candidate
// to the workshop (an opaque one refused unless kept with its background), audited, back to
// the draft; an unbound job offers no use; rights.
func TestDraftCutoutAndUse(t *testing.T) {
	e := newEnv(t, true)
	e.drafts = unitDraft()
	e.prov.opaque = true
	b := e.owner()
	e.saveKey(b, falKey, "20")
	art := "unit/img/unit_ills_full_910031.png"
	r := b.upload(GenerateURL(7, art), "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"Theme: snow."},
		"images": {"1"}, "draft": {"7"}, "slot": {art}, "ref": {"draft:ills-full"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("generate: %d\n%s", r.code, r.body)
	}
	j := e.waitJob(1)
	sha := j.Results[0]
	page := b.get("/imagegen/jobs/1")
	if !strings.Contains(page.body, `action="/imagegen/jobs/1/cutout"`) || !strings.Contains(page.body, "Remove background ($0.018)") ||
		!strings.Contains(page.body, `name="keep_background"`) || strings.Contains(page.body, "already transparent") {
		t.Errorf("job page:\n%s", page.body)
	}
	// Use the opaque candidate: refused, then kept with its background.
	r = b.post("/imagegen/jobs/1", "/imagegen/jobs/1/use", url.Values{"sha": {sha}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "no transparent background") {
		t.Errorf("opaque use: %d", r.code)
	}
	r = b.post("/imagegen/jobs/1", "/imagegen/jobs/1/use", url.Values{"sha": {sha}, "keep_background": {"1"}})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/7?done=imagegen#files" {
		t.Fatalf("use: %d %q\n%s", r.code, r.loc, r.body)
	}
	if u := e.drafts.used; len(u) != 1 || u[0].id != 7 || u[0].slot != art || u[0].sha != sha || !u[0].keep || u[0].actorLogin != "admin" ||
		!bytes.Equal(u[0].candidate, opaquePNG(40, 32)) {
		t.Errorf("used: %+v", u)
	}
	if a := e.audits("workshop.imagegen.use"); len(a) != 1 || !strings.Contains(a[0], `"candidate":"`+sha+`"`) || !strings.Contains(a[0], `"draft":7`) ||
		!strings.Contains(a[0], `"sha256":"`+strings.Repeat("c", 64)+`"`) || !strings.Contains(a[0], `"slot":"`+art+`"`) {
		t.Errorf("use audit: %v", a)
	}
	// Remove background: a second job.
	r = b.post("/imagegen/jobs/1", "/imagegen/jobs/1/cutout", url.Values{"sha": {sha}})
	if r.code != http.StatusSeeOther || r.loc != "/imagegen/jobs/2" {
		t.Fatalf("cutout: %d %q\n%s", r.code, r.loc, r.body)
	}
	c := e.waitJob(2)
	if c.Op != ig.OpCutout || c.SourceSHA != sha || c.DraftID != 7 || c.Slot != art || c.Model != "cutout" || c.Images != 1 ||
		c.CostMicros != 18_000 || len(c.Refs) != 1 || c.Refs[0].Source != "candidate:"+sha {
		t.Errorf("cutout job: %+v", c)
	}
	e.prov.mu.Lock()
	last := e.prov.reqs[len(e.prov.reqs)-1]
	e.prov.mu.Unlock()
	if last.Family != "bria-rmbg" || last.Endpoint != "fal-ai/bria/background/remove" || len(last.References) != 1 {
		t.Errorf("cutout request: %s %s %d", last.Family, last.Endpoint, len(last.References))
	}
	if a := e.audits("workshop.imagegen.cutout"); len(a) != 1 || !strings.Contains(a[0], `"source":"`+sha+`"`) || !strings.Contains(a[0], `"source_job":1`) {
		t.Errorf("cutout audit: %v", a)
	}
	cp := b.get("/imagegen/jobs/2")
	if !strings.Contains(cp.body, "background removal") || !strings.Contains(cp.body, "/imagegen/files/"+sha+".png") ||
		!strings.Contains(cp.body, `href="/imagegen/jobs/1"`) || !strings.Contains(cp.body, "already transparent") ||
		strings.Contains(cp.body, `action="/imagegen/jobs/2/cutout"`) || strings.Contains(cp.body, `name="keep_background"`) {
		t.Errorf("cutout job page:\n%s", cp.body)
	}
	checkPage(t, "cutout job", cp.body)
	// The transparent result: no second removal; used as is.
	if r := b.post("/imagegen/jobs/2", "/imagegen/jobs/2/cutout", url.Values{"sha": {c.Results[0]}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "already has a transparent background") {
		t.Errorf("cutout of a transparent image: %d", r.code)
	}
	if r := b.post("/imagegen/jobs/2", "/imagegen/jobs/2/use", url.Values{"sha": {c.Results[0]}}); r.code != http.StatusSeeOther {
		t.Errorf("use of the cutout: %d\n%s", r.code, r.body)
	}
	// Refusals: a candidate of another job, a draft gone.
	if r := b.post("/imagegen/jobs/2", "/imagegen/jobs/2/use", url.Values{"sha": {sha}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("use of another job's candidate: %d", r.code)
	}
	if r := b.post("/imagegen/jobs/2", "/imagegen/jobs/2/cutout", url.Values{"sha": {sha}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("cutout of another job's candidate: %d", r.code)
	}
	e.drafts.mu.Lock()
	e.drafts.gone = true
	e.drafts.mu.Unlock()
	if r := b.post("/imagegen/jobs/2", "/imagegen/jobs/2/use", url.Values{"sha": {c.Results[0]}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "no longer exists") {
		t.Errorf("use into a deleted draft: %d", r.code)
	}
	e.drafts.gone = false
	// Rights: a viewer neither removes nor uses.
	v := e.as("viewer", adminauth.RoleViewer)
	if r := v.get("/imagegen/jobs/1"); strings.Contains(r.body, "/imagegen/jobs/1/use") || strings.Contains(r.body, "/imagegen/jobs/1/cutout") {
		t.Error("viewer: actions offered")
	}
	for _, p := range []string{"/imagegen/jobs/1/use", "/imagegen/jobs/1/cutout"} {
		if r := v.post("/imagegen/jobs/1", p, url.Values{"sha": {sha}}); r.code != http.StatusForbidden {
			t.Errorf("viewer %s: %d", p, r.code)
		}
	}
	// The cap: a removal refused once it would exceed it.
	e.saveKey(b, falKey, "0.17") // spent: 0.15 + 0.018; one more removal would make 0.186
	if r := b.post("/imagegen/jobs/1", "/imagegen/jobs/1/cutout", url.Values{"sha": {sha}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "cap") {
		t.Errorf("cutout over the cap: %d", r.code)
	}
	// An unbound job: no use, the page says how to bind.
	e.saveKey(b, falKey, "20")
	r = b.upload("/imagegen/generate", "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"a knight"}, "images": {"1"}},
		file{"ref.png", pngOf(16, 16)})
	if r.code != http.StatusSeeOther {
		t.Fatalf("unbound: %d", r.code)
	}
	id := r.loc[strings.LastIndex(r.loc, "/")+1:]
	n, _ := strconv.ParseInt(id, 10, 64)
	u := e.waitJob(n)
	if p := b.get("/imagegen/jobs/" + id); strings.Contains(p.body, "Use as artwork") || !strings.Contains(p.body, "start from the draft") {
		t.Errorf("unbound job page:\n%s", p.body)
	}
	if r := b.post("/imagegen/jobs/"+id, "/imagegen/jobs/"+id+"/use", url.Values{"sha": {u.Results[0]}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "not bound to a workshop draft") {
		t.Errorf("use of an unbound job: %d", r.code)
	}
	// Background removal off in the settings: not offered.
	st := e.settings()
	in := ig.UpdateFrom(st)
	in.CutoutModel = ""
	if _, err := e.svc.Store().Save(ctx, 1, -1, in); err != nil {
		t.Fatal(err)
	}
	if p := b.get("/imagegen/jobs/1"); strings.Contains(p.body, "/cutout") {
		t.Error("cutout offered while off")
	}
	if r := b.post("/imagegen/jobs/1", "/imagegen/jobs/1/cutout", url.Values{"sha": {sha}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("cutout while off: %d", r.code)
	}
}

// TestDraftFrench: the draft-bound pages in French.
func TestDraftFrench(t *testing.T) {
	e := newEnv(t, false, "fr")
	e.drafts = unitDraft()
	b := e.owner()
	r := b.get(GenerateURL(7, "unit/img/unit_ills_full_910031.png"))
	if r.code != http.StatusOK || !strings.Contains(r.body, "Illustration pour un brouillon de l'atelier") ||
		!strings.Contains(r.body, "Proposées par l'atelier") {
		t.Errorf("French form: %d\n%s", r.code, r.body)
	}
}
