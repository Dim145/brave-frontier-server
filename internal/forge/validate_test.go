package forge

// The dry-run validation (validate.go) and the real load agree, file by file, on valid
// and invalid hand-written files.

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestValidateRulesLikeReload checks rules.json written then reread by the rules engine.
func TestValidateRulesLikeReload(t *testing.T) {
	cases := []string{
		`{"format":1}`,
		`{"format":1,"schedules":[{"id":"halloween","missions":[11001],"open":"2026-10-27 08:00:00","close":"2026-11-03 08:00:00"}]}`,
		`{"format":1,"schedules":[{"id":"bad","missions":[99],"open":"2026-10-27 08:00:00"}],` +
			`"unlocks":[{"id":"u","missions":[11002],"needs":[11001]},{"id":"u","missions":[12001],"needs":[11001]}],` +
			`"squads":[{"id":"s","dungeons":[1100],"max_units":9}]}`,
		`{"format":2}`,
		`{"format":1,"squads":[{"id":"x","oops":1}]}`,
		`nope`,
		`{"format":1} trailing`,
		`{"format":1,"schedules":[{"id":"gate","gates":[3000,2000],"weekly":[{"from":"mon 08:00","to":"fri 20:00"}]}]}`,
		`{"format":1,"schedules":[{"id":"x","areas":[100]}]}`,
		`{"format":1,"schedules":[{"id":"x","missions":[11001],"message":"` + strings.Repeat("é", 301) + `"}]}`,
	}
	for i, text := range cases {
		dir := t.TempDir()
		resetForge(t, dir)
		writeFile(t, filepath.Join(dir, "server", "rules.json"), text)
		LoadRulesAtBoot()
		real := RulesStatusNow()
		got := ValidateRules([]byte(text))
		if (got.Snapshot == nil) != (real.Error != "") || got.Error != real.Error {
			t.Errorf("case %d: dry run %q, loaded %q", i, got.Error, real.Error)
			continue
		}
		if got.Snapshot == nil {
			continue
		}
		if int(real.Squads) != len(got.Snapshot.Squads) || int(real.Unlocks) != len(got.Snapshot.Unlocks) ||
			int(real.Schedules) != len(got.Snapshot.Schedules) || real.Sha256 != Sha256Hex([]byte(text)) {
			t.Errorf("case %d: counts %+v, dry run %d/%d/%d", i, real, len(got.Snapshot.Squads),
				len(got.Snapshot.Unlocks), len(got.Snapshot.Schedules))
		}
		if !reflect.DeepEqual(real.Errors, got.RuleErrors) && (len(real.Errors) != 0 || len(got.RuleErrors) != 0) {
			t.Errorf("case %d: discarded rules %+v, dry run %+v", i, real.Errors, got.RuleErrors)
		}
	}
	// Too big: rejected before any read, in both cases.
	dir := t.TempDir()
	resetForge(t, dir)
	big := `{"format":1,"squads":[]` + strings.Repeat(" ", kMaxRulesBytes) + `}`
	writeFile(t, filepath.Join(dir, "server", "rules.json"), big)
	LoadRulesAtBoot()
	if real, got := RulesStatusNow(), ValidateRules([]byte(big)); got.Error != real.Error || got.Snapshot != nil {
		t.Errorf("too large: dry run %q, loaded %q", got.Error, real.Error)
	}
}

// TestValidateTuningAndCaptureLikeReload checks that tuning.json and capture.json are
// reread when they change; a rejection keeps the last good values (here the defaults).
func TestValidateTuningAndCaptureLikeReload(t *testing.T) {
	tunings := []string{
		`{}`,
		`{"fusion_sp_chance_pct": 35, "dup_evo_enabled": 0, "capture_floor_pct": 25, "boss_drop_pct_r5": 10, "unknown": 1}`,
		`{"fusion_sp_chance_pct": 101}`,
		`{"capture_floor_pct": 12.5}`,
		`{"dup_evo_enabled": 2}`,
		`[1]`,
		`{"a": 1} x`,
	}
	for i, text := range tunings {
		dir := t.TempDir()
		resetForge(t, dir)
		writeFile(t, filepath.Join(dir, "server", "tuning.json"), text)
		real := GetTuning()
		got, why := ValidateTuning([]byte(text))
		if why != "" {
			if !reflect.DeepEqual(real, DefaultTuning()) {
				t.Errorf("tuning %d: rejected as a dry run (%s), taken at load %+v", i, why, real)
			}
			continue
		}
		if !reflect.DeepEqual(real, got) {
			t.Errorf("tuning %d: loaded %+v, dry run %+v", i, real, got)
		}
	}
	captures := []string{
		`{}`,
		`{"units": {"10011": {"enabled": false}, "20011": {"rate": 25}}, "missions": {"11001": {"10011": {"rate": 5}}}}`,
		`{"units": {"0": {"rate": 1}}}`,
		`{"units": {"10011": {}}}`,
		`{"missions": {"x": {}}}`,
		`{"units": {"10011": {"rate": 120}}}`,
		`{"missions": {"11001": {"10011": {"first_clear": true, "rate": 0}}}}`,
		`{"units": {"10011": {"first_clear": true, "rate": 5}}}`,
	}
	for i, text := range captures {
		dir := t.TempDir()
		resetForge(t, dir)
		writeFile(t, filepath.Join(dir, "server", "capture.json"), text)
		real := GetCaptureRules()
		got, why := ValidateCapture([]byte(text))
		if why != "" {
			if len(real.Units) != 0 || len(real.Missions) != 0 {
				t.Errorf("capture %d: rejected as a dry run (%s), taken at load", i, why)
			}
			continue
		}
		if !reflect.DeepEqual(*real, got) && (len(real.Units)+len(real.Missions)+len(got.Units)+len(got.Missions) > 0) {
			t.Errorf("capture %d: loaded %+v, dry run %+v", i, *real, got)
		}
	}
}

// TestValidateStarterLikeReload checks starter.json and its status report.
func TestValidateStarterLikeReload(t *testing.T) {
	cases := []string{
		`{"format":1,"gems":50,"zel":1000,"karma":0,"items":[{"id":20000,"count":5}],"units":[10011]}`,
		`{"format":1,"gems":0,"zel":0,"karma":0,"items":[],"units":[]}`,
		`{"format":1,"gems":10000,"zel":0,"karma":0,"items":[],"units":[]}`,
		`{"format":1,"gems":1,"zel":0,"karma":0,"items":[{"id":999,"count":1}],"units":[]}`,
		`{"format":1,"gems":1,"zel":0,"karma":0,"items":[],"units":[30011]}`,
		`{"format":2,"gems":1,"zel":0,"karma":0,"items":[],"units":[]}`,
		`{"format":1,"gems":1}`,
		`{"format":1,"gems":1,"zel":0,"karma":0,"items":[],"units":[],"extra":1}`,
		`{"format":1,"gems":1,"zel":0,"karma":0,"items":[],"units":[]` + strings.Repeat(" ", kMaxStarterBytes) + `}`,
	}
	for i, text := range cases {
		dir := t.TempDir()
		resetForge(t, dir)
		writeFile(t, filepath.Join(dir, "server", "starter.json"), text)
		real := StarterStatusNow()
		got := ValidateStarter([]byte(text), nil, nil)
		if real.Applied != (got.Pack != nil) || real.Error != got.Error {
			t.Errorf("case %d: loaded %v %q, dry run %v %q", i, real.Applied, real.Error, got.Pack != nil, got.Error)
		}
	}
}

// TestValidateMstOverlayLikeBoot checks the merge of an MST table and its status report,
// for taken and rejected overlays (the typed decoding is the cache's, outside forge).
func TestValidateMstOverlayLikeBoot(t *testing.T) {
	overlays := []string{
		`{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"Event+","r":4},` +
			`{"7Ffmi96v":"3100","n":"New","r":5.25}],"delete":["2500"]}`,
		`nope`,
		`{"format":1,"table":"gacha_mst.json","rows":[],"delete":["2000"]}`,
		`{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"E","r":1,"x":0}]}`,
		`{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"20170","n":"E","r":1}]}`,
		`{"format":1,"table":"gacha_mst.json","groups":[]}`,
		`{"format":1,"table":"gacha_mst.json","object":{"x":1}}`,
	}
	for i, overlay := range overlays {
		mstRoot := mstSetup(t, "gacha_mst.json", gachaBase, overlay)
		_, _ = MergedMstText(mstRoot, "gacha_mst.json")
		real, _ := GetMstStatus("gacha_mst.json")
		base, err := ReadMstBase(mstRoot, "gacha_mst.json")
		got, merged := ValidateMstOverlay("gacha_mst.json", base, err, []byte(overlay), nil)
		if real.Error == "" {
			real.Applied = true // MarkMstApplied, after the typed read
		}
		if !reflect.DeepEqual(real, got) {
			t.Errorf("case %d:\n loaded %+v\n dry run %+v", i, real, got)
		}
		if got.Applied && merged == "" {
			t.Errorf("case %d: merged text empty", i)
		}
	}
	// A table rejected outright, and an absent image table.
	mstRoot := mstSetup(t, "unit_mst.json", `{"W":[{"a":1}]}`, `{"format":1,"table":"unit_mst.json","rows":[]}`)
	_, _ = MergedMstText(mstRoot, "unit_mst.json")
	real, _ := GetMstStatus("unit_mst.json")
	base, err := ReadMstBase(mstRoot, "unit_mst.json")
	if got, _ := ValidateMstOverlay("unit_mst.json", base, err, []byte(`{"format":1,"table":"unit_mst.json","rows":[]}`), nil); !reflect.DeepEqual(real, got) {
		t.Errorf("unit_mst.json:\n loaded %+v\n dry run %+v", real, got)
	}
	mstRoot = mstSetup(t, "gacha_mst.json", gachaBase, `{"format":1,"table":"area_mst.json","rows":[]}`)
	writeFile(t, filepath.Join(filepath.Dir(mstRoot), "balance", "server", "mst", "area_mst.json"), `{"format":1,"table":"area_mst.json","rows":[]}`)
	_, _ = MergedMstText(mstRoot, "area_mst.json")
	real, _ = GetMstStatus("area_mst.json")
	base, err = ReadMstBase(mstRoot, "area_mst.json")
	if got, _ := ValidateMstOverlay("area_mst.json", base, err, []byte(`{"format":1,"table":"area_mst.json","rows":[]}`), nil); !reflect.DeepEqual(real, got) {
		t.Errorf("base missing:\n loaded %+v\n dry run %+v", real, got)
	}
	// A typed decoding that fails: the image's table instead.
	mstRoot = mstSetup(t, "gacha_mst.json", gachaBase, overlays[0])
	base, err = ReadMstBase(mstRoot, "gacha_mst.json")
	got, _ := ValidateMstOverlay("gacha_mst.json", base, err, []byte(overlays[0]), func([]byte) error {
		return &GlzError{Code: "parse_number_failure"}
	})
	if got.Applied || !strings.HasPrefix(got.Error, "After merging, the table no longer reads: ") || got.RowsAdded != 0 {
		t.Errorf("decoding rejected: %+v", got)
	}
	// Files that nobody reads.
	if UnusedMstOverlayError("x.json") != "The game server does not read x.json; nothing was applied." ||
		!strings.HasPrefix(UnusedMstOverlayError("unit_mst_homebrew.json"), "unit_mst_homebrew.json is not") ||
		UnusedArchiveOverlayError("y.json") != "The game server does not take an overlay of y.json; nothing was applied." {
		t.Error("sentences of unused files")
	}
}

// TestParseRecordsOverlayLikeRead checks the envelope of a per-record overlay.
func TestParseRecordsOverlayLikeRead(t *testing.T) {
	cases := []struct {
		file        string
		allowDelete bool
		text        string
	}{
		{"gacha.json", false, `{"format":1,"file":"gacha.json","records":[{"id":3000,"x":1},{"y":2},{"id":"a"}]}`},
		{"gacha.json", false, `{"format":1,"file":"gacha.json","records":[],"delete":[1]}`},
		{"event_exchange.json", true, `{"format":1,"file":"event_exchange.json","records":[],"delete":["a",2]}`},
		{"event_exchange.json", true, `{"format":1,"file":"event_exchange.json","records":[],"delete":[{}]}`},
		{"gacha.json", false, `{"format":1,"file":"ai.json","records":[]}`},
		{"gacha.json", false, `{"format":"1","file":"gacha.json","records":[]}`},
		{"gacha.json", false, `{"format":1,"file":"gacha.json"}`},
		{"gacha.json", false, `{"format":1,"file":"gacha.json","records":[],"zz":0}`},
		{"gacha.json", false, `[]`},
		{"gacha.json", false, `{`},
	}
	for i, tc := range cases {
		dir := t.TempDir()
		resetForge(t, dir)
		writeFile(t, filepath.Join(dir, "server", "archive", tc.file), tc.text)
		real, ok := ReadRecordsOverlay(tc.file, tc.allowDelete)
		got, why := ParseRecordsOverlay(tc.file, []byte(tc.text), tc.allowDelete)
		status, _ := GetArchiveStatus(tc.file)
		if ok != (why == "") || (!ok && status.Error != why) {
			t.Errorf("case %d: read %v %q, dry run %q", i, ok, status.Error, why)
			continue
		}
		if ok && !reflect.DeepEqual(real, got) {
			t.Errorf("case %d:\n read %+v\n dry run %+v", i, real, got)
		}
	}
	if fo, why := ParseFileOverlay([]byte(`{}`)); why != "" || fo.Sha256 != Sha256Hex([]byte(`{}`)) {
		t.Errorf("whole file: %+v %q", fo, why)
	}
}
