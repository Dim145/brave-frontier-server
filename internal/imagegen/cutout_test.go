package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

// TestFalBria: the background removal sends one image as image_url (no prompt, no image
// count: the prompt is billed apart) and reads the single "image" of the answer.
func TestFalBria(t *testing.T) {
	out := testPNG(t, 40, 32, true)
	fake := newFakeFal(t, func(w http.ResponseWriter, _ *http.Request, _ *fakeFal) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"image": map[string]any{
			"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(out), "content_type": "image/png", "width": 40, "height": 32}})
	})
	fam := family(t, "bria-rmbg")
	if fam.Op != OpCutout || fam.Endpoint != "fal-ai/bria/background/remove" || fam.Price != 18_000 || !fam.PriceListed {
		t.Fatalf("family: %+v", fam)
	}
	ref := testPNG(t, 1600, 1280, false)
	images, err := fake.fal.Generate(context.Background(), testKey, Request{Family: fam.ID, Endpoint: fam.Endpoint,
		References: [][]byte{ref}, Images: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || !bytes.Equal(images[0].Data, out) {
		t.Fatalf("%d images", len(images))
	}
	r := fake.requests()[0]
	if r.Method != http.MethodPost || r.Path != "/fal-ai/bria/background/remove" || r.Header.Get("Authorization") != "Key "+testKey ||
		r.Header.Get("X-Fal-Store-Io") != "0" {
		t.Errorf("request: %s %s %v", r.Method, r.Path, r.Header)
	}
	if len(r.Body) != 2 || r.Body["sync_mode"] != true {
		t.Errorf("body keys: %v", keys(r.Body))
	}
	u, _ := r.Body["image_url"].(string)
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(u, "data:image/png;base64,"))
	if err != nil || !bytes.Equal(data, ref) {
		t.Error("the image is not sent as is")
	}
	// Two images, or none: refused before any call.
	for _, refs := range [][][]byte{nil, {ref, ref}} {
		if _, err := fake.fal.Generate(context.Background(), testKey, Request{Family: fam.ID, Endpoint: fam.Endpoint, References: refs, Images: 1}); err == nil {
			t.Errorf("%d images accepted", len(refs))
		}
	}
	if n := len(fake.requests()); n != 1 {
		t.Errorf("%d calls", n)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSubmitCutout: a job bound to a draft keeps it with its given references; a removal of
// one of its opaque candidates is a job of its own (the cutout model, one image, the candidate
// as its only reference at full size, the same draft and slot, counted against the cap); its
// result is recorded as transparent and is not removed again; refusals.
func TestSubmitCutout(t *testing.T) {
	ctx := context.Background()
	e := newSvc(t, Config{})
	opaque := testPNG(t, 1600, 1280, false)
	e.prov.images = [][]byte{opaque}
	e.save(testKey, "0.20", nil)
	e.start()
	slot := "unit/img/unit_ills_full_910031.png"
	in := Input{Model: "nano-banana-pro", Prompt: "Theme: snow.", Images: 1, Params: Params{Aspect: "5:4", Resolution: "2K"},
		DraftID: 7, Slot: slot, Given: []Given{{Source: "draft:7:ills-full", Data: testPNG(t, 64, 64, true)}}}
	j, err := e.svc.Submit(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	j = e.wait(j.ID)
	if j.State != StateDone || j.DraftID != 7 || j.Slot != slot || j.Op != OpGenerate || len(j.Refs) != 1 || j.Refs[0].Source != "draft:7:ills-full" {
		t.Fatalf("job: %+v", j)
	}
	sha := j.Results[0]
	if rec, err := e.svc.CandidateRecord(sha); err != nil || rec.Transparent || rec.DraftID != 7 || rec.Slot != slot || rec.Op != OpGenerate {
		t.Errorf("record: %+v %v", rec, err)
	}
	if n, err := e.svc.Store().DraftJobs(ctx, 7); err != nil || n != 1 {
		t.Errorf("draft jobs: %d %v", n, err)
	}
	if cost, ok, err := e.svc.CutoutCost(ctx); err != nil || !ok || cost != 18_000 {
		t.Errorf("cutout cost: %d %v %v", cost, ok, err)
	}
	// Too many proposed references.
	many := in
	many.Given = make([]Given, MaxGiven+1)
	for i := range many.Given {
		many.Given[i] = Given{Source: "unit:1", Data: testPNG(t, 8, 8, false)}
	}
	if _, err := e.svc.Submit(ctx, actor, many); err == nil || !strings.Contains(err.Error(), "proposed references") {
		t.Error("too many proposed references accepted")
	}

	// The removal.
	cut := testPNG(t, 1600, 1280, true)
	e.prov.mu.Lock()
	e.prov.images = [][]byte{cut}
	e.prov.mu.Unlock()
	c, err := e.svc.SubmitCutout(ctx, actor, j, sha)
	if err != nil {
		t.Fatal(err)
	}
	if c.Op != OpCutout || c.SourceSHA != sha || c.DraftID != 7 || c.Slot != slot || c.Model != DefaultCutoutModel || c.Images != 1 ||
		c.CostMicros != 18_000 || c.Endpoint != "fal-ai/bria/background/remove" || len(c.Refs) != 1 || c.Refs[0].Source != "candidate:"+sha {
		t.Errorf("cutout job: %+v", c)
	}
	c = e.wait(c.ID)
	if c.State != StateDone || len(c.Results) != 1 {
		t.Fatalf("cutout: %s %v", c.State, c.Error)
	}
	reqs := e.prov.requests()
	last := reqs[len(reqs)-1]
	if last.Family != "bria-rmbg" || last.Prompt != "" || len(last.References) != 1 || last.Images != 1 {
		t.Errorf("cutout request: %+v", last)
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(last.References[0])); err != nil || cfg.Width != 1600 || cfg.Height != 1280 {
		t.Errorf("the source was reduced: %+v %v", cfg, err)
	}
	rec, err := e.svc.CandidateRecord(c.Results[0])
	if err != nil || !rec.Transparent || rec.Op != OpCutout || rec.Source != sha || rec.DraftID != 7 {
		t.Errorf("cutout record: %+v %v", rec, err)
	}
	// Refusals.
	if _, err := e.svc.SubmitCutout(ctx, actor, c, c.Results[0]); !errors.Is(err, ErrAlreadyTransparent) {
		t.Errorf("transparent: %v", err)
	}
	if _, err := e.svc.SubmitCutout(ctx, actor, c, sha); !errors.Is(err, ErrCandidateGone) {
		t.Errorf("another job's image: %v", err)
	}
	// The cap: 0.15 + 0.018 spent; 0.20 leaves room for one removal, not two.
	if _, err := e.svc.SubmitCutout(ctx, actor, j, sha); err != nil {
		t.Errorf("second removal: %v", err)
	}
	if _, err := e.svc.SubmitCutout(ctx, actor, j, sha); err == nil || !strings.Contains(err.Error(), "over the cap") {
		t.Errorf("over the cap: %v", err)
	}
	// No background removal model.
	e.save(testKey, "20", func(u *Update) { u.CutoutModel = "" })
	if _, err := e.svc.SubmitCutout(ctx, actor, j, sha); !errors.Is(err, ErrNoCutout) {
		t.Errorf("no model: %v", err)
	}
	if _, ok, _ := e.svc.CutoutCost(ctx); ok {
		t.Error("a cutout cost without a model")
	}
	// Images deleted.
	e.save(testKey, "20", func(u *Update) { u.CutoutModel = DefaultCutoutModel })
	e.wait(j.ID)
	if _, _, err := e.svc.DeleteCandidates(ctx, j.ID, 1); err != nil {
		t.Fatal(err)
	}
	j, _ = e.svc.Store().Job(ctx, j.ID)
	if _, err := e.svc.SubmitCutout(ctx, actor, j, sha); !errors.Is(err, ErrCandidateGone) {
		t.Errorf("deleted: %v", err)
	}
}
