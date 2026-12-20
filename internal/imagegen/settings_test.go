package imagegen

import (
	"context"
	"errors"
	"testing"
)

// TestSettingsDefaults: a fresh database has the default models, the default cap and no key.
func TestSettingsDefaults(t *testing.T) {
	s := NewStore(testDB(t), nil)
	st, err := s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.FalKey != "" || st.MonthlyCapMicros != DefaultCap || !st.ModelsDefault || len(st.Models) != 4 ||
		st.DefaultModel != "nano-banana-pro" || st.CutoutModel != DefaultCutoutModel || st.Revision != 0 {
		t.Fatalf("defaults: %+v", st)
	}
	m, ok := st.Default()
	if !ok || m.Endpoint != "fal-ai/nano-banana-pro/edit" || m.PriceMicros != 150_000 || m.Provider != "fal" {
		t.Errorf("default model: %+v", m)
	}
	if g, _ := st.Model("gpt-image"); g.Endpoint != "openai/gpt-image-2.6/flare/edit" {
		t.Errorf("gpt-image: %+v", g)
	}
	if k, _ := st.Model("flux-klein"); k.Endpoint != "blackforestlabs/flux-3/klein/edit-image" {
		t.Errorf("flux-klein: %+v", k)
	}
	// The background removal model: its own setting, never among the generation models.
	c, ok := st.Cutout()
	if !ok || c.Endpoint != "fal-ai/bria/background/remove" || c.PriceMicros != 18_000 || !c.IsCutout() {
		t.Errorf("cutout model: %+v %v", c, ok)
	}
	for _, m := range st.Enabled() {
		if m.IsCutout() {
			t.Errorf("a background removal model among the generation models: %+v", m)
		}
	}
	if n := len(st.Cutouts()); n != 1 {
		t.Errorf("%d background removal models", n)
	}
}

// TestSettingsSave: the key is write-only (empty keeps, the box clears), the revision guards
// against a stale form, the changed columns are listed.
func TestSettingsSave(t *testing.T) {
	ctx := context.Background()
	s := NewStore(testDB(t), nil)
	st, _ := s.Settings(ctx)
	in := UpdateFrom(st)
	if in.MonthlyCap != "20.00" || in.Models[0].Price != "0.15" || in.FalKey != "" {
		t.Fatalf("form of the defaults: %+v", in)
	}
	in.FalKey = "  " + testKey + " "
	res, err := s.Save(ctx, 3, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.After.FalKey != testKey || res.After.Revision != 1 || res.After.UpdatedBy != 3 || res.After.ModelsDefault {
		t.Errorf("after: %+v", res.After)
	}
	if want := []string{"fal_key", "models"}; !equal(res.Changed, want) {
		t.Errorf("changed %v, want %v", res.Changed, want)
	}
	if res.After.Value("fal_key") != true || res.Before.Value("fal_key") != false {
		t.Error("the audit value of the key is not a boolean")
	}
	// Stale form.
	if _, err := s.Save(ctx, 3, 0, in); !errors.Is(err, ErrConflict) {
		t.Errorf("stale: %v", err)
	}
	// Empty key keeps it; a new cap, a model renamed, priced, disabled; a model added.
	st, _ = s.Settings(ctx)
	in = UpdateFrom(st)
	in.MonthlyCap = "35,5"
	in.Models[1].Label, in.Models[1].Price, in.Models[1].Enabled = "GPT", "$0.3", false
	in.Models = append(in.Models, ModelInput{New: true, ID: "nano-4k", Label: "Nano 4K", Family: "nano-banana-pro",
		Endpoint: "fal-ai/nano-banana-pro/edit", Price: "0.30", Enabled: true})
	in.DefaultModel = "nano-4k"
	res, err = s.Save(ctx, 3, 1, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.After.FalKey != testKey || res.After.MonthlyCapMicros != 35_500_000 || res.After.DefaultModel != "nano-4k" {
		t.Errorf("second save: %+v", res.After)
	}
	if g, _ := res.After.Model("gpt-image"); g.Label != "GPT" || g.PriceMicros != 300_000 || g.Enabled {
		t.Errorf("gpt-image: %+v", g)
	}
	if want := []string{"models", "default_model", "monthly_cap_micros"}; !equal(res.Changed, want) {
		t.Errorf("changed %v, want %v", res.Changed, want)
	}
	// Removing a model, clearing the key.
	st, _ = s.Settings(ctx)
	in = UpdateFrom(st)
	in.Models[2].Remove, in.ClearFalKey = true, true
	if res, err = s.Save(ctx, 3, 2, in); err != nil {
		t.Fatal(err)
	}
	if res.After.FalKey != "" || len(res.After.Models) != 4 {
		t.Errorf("third save: %+v", res.After)
	}
	if _, ok := res.After.Model("flux-klein"); ok {
		t.Error("flux-klein not removed")
	}
	// A new key wins over the box.
	st, _ = s.Settings(ctx)
	in = UpdateFrom(st)
	in.FalKey, in.ClearFalKey = "another-key-42", true
	if res, err = s.Save(ctx, 3, -1, in); err != nil || res.After.FalKey != "another-key-42" {
		t.Errorf("key and box: %v %+v", err, res.After)
	}
}

// TestSettingsValidation: each rejected field is named.
func TestSettingsValidation(t *testing.T) {
	ctx := context.Background()
	s := NewStore(testDB(t), nil)
	base, _ := s.Settings(ctx)
	cases := []struct {
		name  string
		edit  func(*Update)
		field string
	}{
		{"key with space", func(u *Update) { u.FalKey = "abc def ghi" }, "fal_key"},
		{"short key", func(u *Update) { u.FalKey = "abc" }, "fal_key"},
		{"bad id", func(u *Update) {
			u.Models = append(u.Models, ModelInput{New: true, ID: "Bad Id", Label: "x", Family: "flux-klein", Endpoint: "a/b", Price: "1"})
		}, "model_id_4"},
		{"duplicate id", func(u *Update) {
			u.Models = append(u.Models, ModelInput{New: true, ID: "gpt-image", Label: "x", Family: "flux-klein", Endpoint: "a/b", Price: "1"})
		}, "model_id_4"},
		{"label", func(u *Update) { u.Models[0].Label = "" }, "model_label_0"},
		{"family", func(u *Update) { u.Models[0].Family = "dall-e" }, "model_family_0"},
		{"endpoint", func(u *Update) { u.Models[0].Endpoint = "https://fal.run/x" }, "model_endpoint_0"},
		{"price", func(u *Update) { u.Models[0].Price = "-1" }, "model_price_0"},
		{"price too high", func(u *Update) { u.Models[0].Price = "101" }, "model_price_0"},
		{"no model", func(u *Update) {
			for i := range u.Models {
				u.Models[i].Remove = true
			}
		}, "models"},
		{"default disabled", func(u *Update) { u.Models[0].Enabled = false }, "default_model"},
		{"default unknown", func(u *Update) { u.DefaultModel = "nope" }, "default_model"},
		{"default is a cutout", func(u *Update) { u.DefaultModel = DefaultCutoutModel }, "default_model"},
		{"cutout is a generation model", func(u *Update) { u.CutoutModel = "gpt-image" }, "cutout_model"},
		{"cutout disabled", func(u *Update) { u.Models[3].Enabled = false }, "cutout_model"},
		{"cap", func(u *Update) { u.MonthlyCap = "lots" }, "monthly_cap"},
		{"cap too high", func(u *Update) { u.MonthlyCap = "10000.01" }, "monthly_cap"},
	}
	for _, c := range cases {
		in := UpdateFrom(base)
		c.edit(&in)
		_, err := s.Save(ctx, 1, -1, in)
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Field(c.field).ID == "" {
			t.Errorf("%s: %v, want a %s error", c.name, err, c.field)
		}
	}
	if st, _ := s.Settings(ctx); st.Revision != 0 || st.FalKey != "" {
		t.Errorf("a rejected form was written: %+v", st)
	}
	// The blank new row is ignored; a cap of 0 is allowed.
	in := UpdateFrom(base)
	in.Models = append(in.Models, ModelInput{New: true, Family: "flux-klein", Enabled: true})
	in.MonthlyCap = "0"
	res, err := s.Save(ctx, 1, -1, in)
	if err != nil || len(res.After.Models) != 4 || res.After.MonthlyCapMicros != 0 {
		t.Errorf("blank row: %v %+v", err, res.After)
	}
	// No background removal model: allowed (the action is not offered).
	in = UpdateFrom(res.After)
	in.CutoutModel = ""
	res, err = s.Save(ctx, 1, -1, in)
	if err != nil || res.After.CutoutModel != "" || !equal(res.Changed, []string{"cutout_model"}) {
		t.Errorf("no cutout: %v %+v", err, res)
	}
	if _, ok := res.After.Cutout(); ok {
		t.Error("a cutout model with none chosen")
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
