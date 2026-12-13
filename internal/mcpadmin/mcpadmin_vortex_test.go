package mcpadmin

// Batch V5: the vortex_calendar tool (tools_vortex.go), on the oracle data (skipped without
// them): a season on an area and a weekly rotation of two dungeons.

import (
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
)

func TestVortexCalendarTool(t *testing.T) {
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	var picked []int32 // three dungeons of different areas
	areas := map[int32]bool{}
	for _, d := range l.Cache.DungeonMst() {
		if d.AreaID == 0 || areas[int32(d.AreaID)] || len(picked) == 3 {
			continue
		}
		areas[int32(d.AreaID)] = true
		picked = append(picked, int32(d.DungeonID))
	}
	if len(picked) < 3 {
		t.Skip("no three dungeons in the data")
	}
	var area int32
	for _, d := range l.Cache.DungeonMst() {
		if int32(d.DungeonID) == picked[0] {
			area = int32(d.AreaID)
		}
	}
	itoa32 := func(v int32) string { return strconv.Itoa(int(v)) }
	rules := forge.ValidateRules([]byte(`{"format": 1,
	  "schedules": [{"id": "winter", "areas": [` + itoa32(area) + `], "yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]}],
	  "rotations": [{"id": "duo", "every": "1w", "anchor": "2026-11-30 00:00", "slots": 1,
	    "pool": [{"label": "First pick", "dungeons": [` + itoa32(picked[1]) + `]}, {"label": "Second pick", "dungeons": [` + itoa32(picked[2]) + `]}]}]}`))
	if rules.Snapshot == nil || len(rules.RuleErrors) > 0 {
		t.Fatalf("rules rejected: %s %+v", rules.Error, rules.RuleErrors)
	}
	e := newEnv(t, func(c *Config) { c.Rules = func() *forge.RulesSnapshot { return rules.Snapshot } }, false)
	_, secret := e.key(allScopes()...)
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	out, msg := callTool(t, cs, "vortex_calendar", map[string]any{"from": "2027-11-29", "days": 70, "periods": 3})
	if msg != "" {
		t.Fatalf("vortex_calendar: %s", msg)
	}
	j := toJSON(out)
	for _, want := range []string{`"from":"2027-11-29 00:00"`, `"to":"2028-02-07 00:00"`, `"rules":["winter"]`, `"kinds":["yearly"]`,
		`"open":[{"from":"2027-12-01 00:00","to":"2028-01-07 00:00"}]`, `"rules":["duo"]`, `"kinds":["rotation"]`,
		`"every":"1w"`, `"pool":["First pick","Second pick"]`} {
		if !strings.Contains(j, want) {
			t.Errorf("vortex_calendar: %s missing in %s", want, j)
		}
	}
	if n := strings.Count(j, `"items":`); n != 3 {
		t.Errorf("%d rotation periods, want 3", n)
	}
	for _, bad := range []map[string]any{{"from": "soon"}, {"days": 400}, {"periods": 30}} {
		if _, msg := callTool(t, cs, "vortex_calendar", bad); msg == "" {
			t.Errorf("%v accepted", bad)
		}
	}
}
