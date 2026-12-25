package overlay

import (
	"errors"
	"reflect"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
)

// The settings files written by the forms are read by the server's loaders, with the same
// values.
func TestTuningFiles(t *testing.T) {
	isForm := func(err error) bool {
		var form *ErrForm
		return errors.As(err, &form)
	}
	// tuning.json: server order, unknown key kept.
	f, err := ParseTuningFile([]byte(`{"capture_floor_pct": 45, "future": {"a": 1}, "fusion_sp_chance_pct": 12.5, "boss_drop_pct_r8": 3}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := f.Marshal()
	want := "{\n  \"fusion_sp_chance_pct\": 12.5,\n  \"capture_floor_pct\": 45,\n  \"boss_drop_pct_r8\": 3,\n  \"future\": {\"a\":1}\n}\n"
	if string(b) != want {
		t.Errorf("tuning.json:\n%s", b)
	}
	tune, why := forge.ValidateTuning(b)
	if why != "" || tune.FusionSpChancePct != 12.5 || tune.CaptureFloorPct != 45 || tune.BossDropPct[8] == nil || *tune.BossDropPct[8] != 3 || !tune.DupEvoEnabled {
		t.Errorf("the server reads %+v %q", tune, why)
	}
	if again, err := ParseTuningFile(b); err != nil || !reflect.DeepEqual(again.Values, f.Values) || len(again.Extra) != 1 {
		t.Errorf("reread: %+v %v", again, err)
	}
	for _, bad := range []string{`[1]`, `{"capture_floor_pct": "x"}`, `{} {}`, `nul`} {
		if _, err := ParseTuningFile([]byte(bad)); !isForm(err) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if len(TuningKeys) != 15 {
		t.Errorf("keys of tuning.json: %d", len(TuningKeys))
	}
	for _, k := range TuningKeys { // each key of the form is read by the server
		if _, why := forge.ValidateTuning([]byte(`{"` + k.Key + `": 101}`)); why == "" {
			t.Errorf("%s: the server does not read this key", k.Key)
		}
	}
	s := &Service{}
	if c, _ := s.TuningChange(&TuningFile{}, "abc"); !c.Delete || c.Path != PathTuning || c.BaseSHA != "abc" {
		t.Errorf("empty file: %+v", c)
	}

	// capture.json: sorted, the last rule of a pair takes precedence.
	on, off, rate, rate2 := true, false, uint32(25), uint32(0)
	cf := &CaptureFile{Rules: []CaptureRule{
		{Mission: 1002, Unit: 10013, Rate: &rate2}, {Unit: 10012, Rate: &rate}, {Mission: 1001, Unit: 10011, Enabled: &on, Rate: &rate},
		{Unit: 10011, Enabled: &on}, {Unit: 10011, Enabled: &off}, {Mission: 1001, Unit: 10010, Enabled: &off}}}
	b, _ = cf.Marshal()
	rules, why := forge.ValidateCapture(b)
	if why != "" || len(rules.Units) != 2 || len(rules.Missions) != 2 || len(rules.Missions[1001]) != 2 {
		t.Fatalf("capture.json: %q\n%s", why, b)
	}
	if r := rules.Find(0, 10011); r == nil || r.Enabled == nil || *r.Enabled || r.Rate != nil {
		t.Errorf("unit rule: %+v", r)
	}
	if r := rules.Find(1001, 10011); r == nil || r.Enabled == nil || !*r.Enabled || r.Rate == nil || *r.Rate != 25 {
		t.Errorf("mission rule: %+v", r)
	}
	if r := rules.Find(1002, 10013); r == nil || r.Rate == nil || *r.Rate != 0 {
		t.Errorf("zero rate: %+v", r)
	}
	again, err := ParseCaptureFile(b)
	if err != nil || len(again.Rules) != 5 || again.Rules[0].Unit != 10011 || again.Rules[0].Mission != 0 || again.Rules[4].Mission != 1002 {
		t.Errorf("reread: %+v %v", again, err)
	}
	b2, _ := again.Marshal()
	if string(b2) != string(b) {
		t.Errorf("unstable write:\n%s\n%s", b, b2)
	}
	for _, bad := range []string{`{"units": {"x": {"rate": 1}}}`, `{"units": {"1": {"rate": 101}}}`, `{"missions": {"0": {}}}`, `{"autre": 1}`} {
		if _, err := ParseCaptureFile([]byte(bad)); !isForm(err) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// X39: a first capture guaranteed, in a mission's rule only.
	text := `{"missions": {"970001": {"750014": {"rate": 0, "first_clear": true}, "750015": {"first_clear": true}}}}`
	if f, err := ParseCaptureFile([]byte(text)); err != nil || len(f.Rules) != 2 || !f.Rules[0].FirstClear || f.Rules[0].Rate == nil {
		t.Errorf("first capture: %+v %v", f, err)
	} else {
		b, _ := f.Marshal()
		want := "{\n  \"units\": {},\n  \"missions\": {\n    \"970001\": {\n      \"750014\": {\"rate\": 0, \"first_clear\": true},\n" +
			"      \"750015\": {\"first_clear\": true}\n    }\n  }\n}\n"
		if rules, why := forge.ValidateCapture(b); string(b) != want || why != "" || !rules.FirstClear(970001, 750014) {
			t.Errorf("first capture written: %q\n%s", why, b)
		}
	}
	if _, err := ParseCaptureFile([]byte(`{"units": {"750014": {"first_clear": true}}}`)); !isForm(err) {
		t.Errorf("first capture without a mission: %v", err)
	}
	if c, _ := s.CaptureChange(&CaptureFile{}, ""); !c.Delete {
		t.Errorf("empty capture: %+v", c)
	}
	if b, _ := (&CaptureFile{}).Marshal(); string(b) != "{\n  \"units\": {},\n  \"missions\": {}\n}\n" {
		t.Errorf("empty capture: %s", b)
	}

	// starter.json: the default pack, read as such by the server.
	known := func(int32) bool { return true }
	b, _ = DefaultStarter().Marshal()
	pack := forge.ValidateStarter(b, known, known)
	if pack.Pack == nil || !reflect.DeepEqual(*pack.Pack, forge.DefaultStarterPack()) {
		t.Errorf("starter.json: %+v\n%s", pack, b)
	}
	sf := &StarterFile{Gems: 1, Units: []StarterUnit{{ID: 10011}, {ID: 10011}}}
	b, _ = sf.Marshal()
	if pack = forge.ValidateStarter(b, known, known); pack.Pack == nil || len(pack.Pack.Units) != 2 || len(pack.Pack.Items) != 0 {
		t.Errorf("starter.json with units: %+v\n%s", pack, b)
	}
	if back, err := ParseStarterFile(b); err != nil || back.Gems != 1 || len(back.Units) != 2 {
		t.Errorf("reread: %+v %v", back, err)
	}
	if _, err := ParseStarterFile([]byte(`{"format":1,"bonus":2}`)); !isForm(err) {
		t.Errorf("unknown key: %v", err)
	}

	// boss_drops.json: the default policy, taken by the loader.
	b, _ = DefaultBossDrops().Marshal()
	if string(b) != "{\n  \"chance_by_line_rarity\": [0, 20, 20, 20, 20, 15, 8, 4, 2],\n  \"drop_merit_percent\": 25\n}\n" {
		t.Errorf("boss_drops.json:\n%s", b)
	}
	if why := archive.ValidateBossDropsOverlay(forge.ArchiveHooks(), b); why != "" {
		t.Errorf("the server refuses boss_drops.json: %s", why)
	}
	bf, err := ParseBossDropsFile([]byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 50, "note": "a \"b\" <c>"}`))
	if err != nil || bf.ChanceByLineRarity[8] != 8 || bf.DropMeritPercent != 50 {
		t.Fatalf("read: %+v %v", bf, err)
	}
	b, _ = bf.Marshal()
	if why := archive.ValidateBossDropsOverlay(forge.ArchiveHooks(), b); why != "" {
		t.Errorf("the server refuses the written file: %s\n%s", why, b)
	}
	if back, err := ParseBossDropsFile(b); err != nil || back.Note != bf.Note {
		t.Errorf("note: %+v %v", back, err)
	}
	for _, bad := range []string{`{"chance_by_line_rarity": [1,2], "drop_merit_percent": 1}`, `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 1, "x": 1}`} {
		if _, err := ParseBossDropsFile([]byte(bad)); !isForm(err) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
