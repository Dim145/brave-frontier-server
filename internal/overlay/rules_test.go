package overlay

import (
	"errors"
	"strings"
	"testing"
)

// TestRulesFile checks that rules.json reloaded and rewritten by the forms keeps its rules,
// the forge's default values and the rejection of unknown keys.
func TestRulesFile(t *testing.T) {
	text := `{"format":1,
 "squads":[{"id":"mono","dungeons":[10],"elements":[1,2],"max_cost":30,"banned_units":[5],"message":"Fire & <Water>"},
           {"id":"solo","missions":[1],"helper":"none","one_element":true}],
 "unlocks":[{"id":"key","gates":[3000],"needs":[1,2]},{"id":"one","missions":[3],"needs":[1],"needs_mode":"any"}],
 "schedules":[{"id":"xmas","areas":[100],"open":"2026-12-24 08:00:00","close":null,"weekly":[{"from":"sat 00:00","to":"sun 23:59"}],"message":"Closed."}]}`
	f, err := ParseRulesFile([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if f.Squads[0].Helper != "any" || f.Squads[1].Helper != "none" || f.Unlocks[0].NeedsMode != "all" || f.Unlocks[1].NeedsMode != "any" {
		t.Fatalf("default values: %+v %+v", f.Squads, f.Unlocks)
	}
	if *f.Squads[0].MaxCost != 30 || f.Squads[0].MaxUnits != nil || f.Schedules[0].Close != nil || *f.Schedules[0].Open != "2026-12-24 08:00:00" {
		t.Fatalf("optional fields: %+v %+v", f.Squads[0], f.Schedules[0])
	}
	b, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), "}\n") || !strings.Contains(string(b), "Fire & <Water>") || strings.Contains(string(b), "null") {
		t.Fatalf("formatting: %s", b)
	}
	g, err := ParseRulesFile(b)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := g.Marshal()
	if string(b) != string(b2) {
		t.Fatalf("unstable reread:\n%s\n%s", b, b2)
	}
	for _, bad := range []string{`{"format":1,"schedule":[]}`, `{"format":1,"squads":[{"id":"a","cost":3}]}`,
		`{"format":1,"unlocks":[{"id":"a","need":[1]}]}`, `{"format":1,"schedules":[{"id":"a","weekly":[{"de":"x"}]}]}`, `{"format":1} x`, `[`} {
		var form *ErrForm
		if _, err := ParseRulesFile([]byte(bad)); !errors.As(err, &form) || form.Path != PathRules {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if RuleLabel("xmas", "schedules", 0) != "xmas" || RuleLabel("", "schedules", 1) != "schedules #2" || RuleLabel("a b", "squads", 0) != "squads #1" {
		t.Error("RuleLabel")
	}
	if !(&RulesFile{}).Empty() || f.Empty() {
		t.Error("Empty")
	}

	lines := inENs(rulesEffects(0, []byte(text), []byte(strings.Replace(strings.Replace(text, `"id":"one","missions":[3]`, `"id":"one","missions":[4]`, 1), `{"id":"solo","missions":[1],"helper":"none","one_element":true}`, `{"id":"fresh","missions":[1]}`, 1))))
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"Condition \"one\" changed", "Squad rule \"fresh\" added", "Squad rule \"solo\" removed"} {
		if !strings.Contains(joined, want) {
			t.Errorf("effects: %q missing from\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "xmas") || strings.Contains(joined, "mono") {
		t.Errorf("effects: unchanged rule mentioned\n%s", joined)
	}
}
