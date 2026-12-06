package overlay

// Same verdict as the startup: an overlay written by hand on the oracle data (MST tables,
// archives of the gates and AIs, boss captures, gate rotation that depends on a gate added by
// two other files), loaded by the real startup (cache, archivers, rotation, forge report),
// then validated as a dry run by the service: both say the same, file by file. Without the
// data, the test is skipped.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/forge"
	"bfserver/internal/gme/summon"
)

// oracleLayout builds the oracle layout (mst, archive, system, game_content) with its own
// ./balance overlay; it returns the directory and the config.json read.
func oracleLayout(t *testing.T, overlay map[string]string) (string, *config.File) {
	t.Helper()
	src := cachetest.OracleLayout(t) // skipped without data
	dir := t.TempDir()
	for _, name := range []string{"mst", "archive", "system", "game_content"} {
		target, err := os.Readlink(filepath.Join(src.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(src.Dir, "config.phase0.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.phase0.json")
	write(t, cfgPath, string(data))
	for p, text := range overlay {
		write(t, filepath.Join(dir, "balance", p), text)
	}
	f, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return dir, f
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestVerdictLikeBoot(t *testing.T) {
	src := cachetest.OracleLayout(t)
	mstDir := filepath.Join(src.Dir, "mst")
	archiveDir := filepath.Join(src.Dir, "archive")

	// gacha_mst: one more gate 39999 (copy of 1000).
	var gachaMst map[string][]map[string]any
	readJSON(t, filepath.Join(mstDir, "gacha_mst.json"), &gachaMst)
	var row map[string]any
	for _, rows := range gachaMst {
		for _, r := range rows {
			if r["7Ffmi96v"] == "1000" {
				row = r
			}
		}
	}
	if row == nil {
		t.Skip("gacha_mst without gate 1000")
	}
	row["7Ffmi96v"] = "39999"
	row["4N27mkt1"] = "Overlay Banner"
	// mission_mst: a row that passes the column check but not the typed read (an integer
	// in text that is not one).
	var missionMst map[string][]map[string]any
	readJSON(t, filepath.Join(mstDir, "mission_mst.json"), &missionMst)
	var mission map[string]any
	for _, rows := range missionMst {
		mission = rows[len(rows)-1]
	}
	mission["XuJL4pc5"] = "abc"
	// gacha.json: 39999 (copy of 2000), 1000 tweaked, two rejected.
	var gacha []map[string]any
	readJSON(t, filepath.Join(archiveDir, "gacha.json"), &gacha)
	var rec2000, rec1000 map[string]any
	for _, r := range gacha {
		switch r["id"] {
		case float64(2000):
			rec2000 = r
		case float64(1000):
			rec1000 = r
		}
	}
	if rec2000 == nil || rec1000 == nil {
		t.Skip("gacha.json without 1000 or 2000")
	}
	added := map[string]any{}
	for k, v := range rec2000 {
		added[k] = v
	}
	added["id"] = 39999
	rec1000["priority"] = 77
	noMst := map[string]any{}
	for k, v := range rec2000 {
		noMst[k] = v
	}
	noMst["id"] = 40001
	badUnit := map[string]any{}
	for k, v := range rec2000 {
		badUnit[k] = v
	}
	badUnit["id"] = 1000
	badUnit["pool"] = []any{map[string]any{"unit_id": 1, "weight": 1, "name": "x"}}
	// ai.json: the first AI tweaked, one AI rejected.
	var ais []map[string]any
	readJSON(t, filepath.Join(archiveDir, "ai.json"), &ais)
	ai := ais[0]
	ai["name"] = "Overlay AI"
	// server/unit_mst.json: one row replaced (the first, renamed), one row with an id
	// missing from the table (skipped).
	var unitMst map[string][]map[string]any
	readJSON(t, filepath.Join(mstDir, "unit_mst.json"), &unitMst)
	var units []any
	var wrapper string
	for k, rows := range unitMst {
		wrapper = k
		first := rows[0]
		first["utP1c0CD"] = "Overlay Summoner"
		unknown := map[string]any{}
		for kk, vv := range first {
			unknown[kk] = vv
		}
		unknown["pn16CNah"] = "98765432"
		units = []any{first, unknown}
	}
	// The rotation: the image pool plus 39999, which exists only through the overlay.
	rotation, err := os.ReadFile(filepath.Join(archiveDir, "summon_rotation.json"))
	if err != nil {
		t.Skip(err)
	}
	withNew := strings.Replace(string(rotation), `"pool": [`, `"pool": [ { "gate": 39999, "art": "" },`, 1)

	overlay := map[string]string{
		"server/mst/gacha_mst.json": mustJSON(map[string]any{"format": 1, "table": "gacha_mst.json", "rows": []any{row}}),
		"server/mst/mission_mst.json": mustJSON(map[string]any{"format": 1, "table": "mission_mst.json",
			"rows": []any{mission}}),
		"server/mst/area_mst.json":         `{"format":1,"table":"area_mst.json","rows":[{"VjCY7rX4":"1","zz":1}]}`,
		"server/mst/not_a_table_mst.json":  `{"format":1,"table":"not_a_table_mst.json","rows":[]}`,
		"server/mst/version_info_mst.json": `{"format":1,"table":"version_info_mst.json","rows":[]}`,
		"server/archive/gacha.json": mustJSON(map[string]any{"format": 1, "file": "gacha.json",
			"records": []any{added, rec1000, noMst, badUnit}}),
		"server/archive/ai.json": mustJSON(map[string]any{"format": 1, "file": "ai.json",
			"records": []any{ai, map[string]any{"id": 0, "name": "", "actions": []any{}}}}),
		"server/archive/boss_drops.json":      `{"chance_by_line_rarity": [0, 30, 30, 30, 30, 15, 8, 4, 2], "drop_merit_percent": 50}`,
		"server/archive/summon_rotation.json": withNew,
		"server/archive/stray.json":           `{}`,
		"server/unit_mst.json":                mustJSON(map[string]any{wrapper: units}),
	}
	dir, f := oracleLayout(t, overlay)

	// The real startup, in the order of cmd/bfserver.
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
	})
	c := cache.New()
	if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	opts := archive.Options{BaseDir: dir, Forge: forge.ArchiveHooks(), Log: quiet}
	archive.UnitArchiverInstance().Setup(f.Server(), opts)
	archive.UnitArchiverInstance().ApplyBalanceStats(c.BalanceTunedUnits())
	mctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	archive.MissionArchiverInstance().Setup(mctx, f.Server(), c, opts)
	archive.GachaArchiverInstance().Setup(f.Server(), c, opts)
	summon.LoadSummonRotation(filepath.Join(dir, "archive"))
	t.Cleanup(func() { summon.LoadSummonRotation(filepath.Join(dir, "archive")) })
	forge.FinishMstLoads()
	forge.ReportUnusedMstOverlays()
	forge.ReportUnusedArchiveOverlays()

	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"),
		ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet})
	// server/unit_mst.json (cache.loadUnits): no forge report; the rows taken are those
	// the cache replaced, the row with an unknown id is skipped.
	if got := s.VerdictNow("server/unit_mst.json"); got.Status != VerdictPartial || len(got.Rejected) != 1 ||
		got.Rejected[0].ID != "98765432" || len(c.BalanceTunedUnits()) != 1 ||
		c.BalanceTunedUnits()[0].UnitName != "Overlay Summoner" {
		t.Errorf("unit_mst.json: dry run %+v, replaced at startup %d", got, len(c.BalanceTunedUnits()))
	}
	for p := range overlay {
		spec, _ := Lookup(p)
		if spec.Kind.ID == KindUnitMst {
			continue
		}
		got := s.VerdictNow(p)
		var applied bool
		var why string
		var rejected []string
		switch {
		case spec.Kind.ID == KindMst:
			st, ok := forge.GetMstStatus(spec.Table)
			if !ok {
				t.Errorf("%s: no report", p)
				continue
			}
			applied, why = st.Applied, st.Error
		default:
			st, ok := forge.GetArchiveStatus(spec.Archive)
			if !ok {
				t.Errorf("%s: no report", p)
				continue
			}
			applied, why = st.Applied, st.Error
			for _, r := range st.Rejected {
				rejected = append(rejected, r.ID+": "+r.Reason)
			}
		}
		if spec.Unread != "" {
			if got.Status != VerdictUnread || applied || got.Error != why {
				t.Errorf("%s: not read %q, dry run %+v", p, why, got)
			}
			continue
		}
		if applied == got.Refused() || got.Error != why {
			t.Errorf("%s: startup %v %q, dry run %+v", p, applied, why, got)
		}
		var gotRejected []string
		for _, r := range got.Rejected {
			gotRejected = append(gotRejected, r.ID+": "+r.Reason)
		}
		if strings.Join(rejected, "\n") != strings.Join(gotRejected, "\n") {
			t.Errorf("%s: dropped at startup\n %q\n dry run\n %q", p, rejected, gotRejected)
		}
	}
	// The expected cases, so that the test does not pass vacuously.
	for p, want := range map[string]string{
		"server/mst/gacha_mst.json":           VerdictOK,
		"server/mst/mission_mst.json":         VerdictRefused,
		"server/mst/area_mst.json":            VerdictRefused,
		"server/archive/gacha.json":           VerdictPartial,
		"server/archive/ai.json":              VerdictPartial,
		"server/archive/summon_rotation.json": VerdictOK,
		"server/archive/stray.json":           VerdictUnread,
	} {
		if got := s.VerdictNow(p); got.Status != want {
			t.Errorf("%s: %s, want %s (%s)", p, got.Status, want, got.Error)
		}
	}
	// Without gacha.json, the rotation that names 39999 would be rejected at the next
	// startup: the deletion is blocked, and the preview says so.
	rep, err := s.Validate(ctx, []Change{{Path: "server/archive/gacha.json", Delete: true, AnyBase: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Blocked || len(rep.Files) != 2 || rep.Files[1].Spec.Path != "server/archive/summon_rotation.json" ||
		!rep.Files[1].Blocking || !strings.Contains(rep.Files[1].After.Error, "39999") {
		t.Errorf("dependency: %+v", rep.Files)
	}
	// The changed rotation: its effects on the coming weeks.
	rep, err = s.Validate(ctx, []Change{{Path: "server/archive/summon_rotation.json", Content: rotation, AnyBase: true}})
	if err != nil || rep.Blocked || len(inENs(rep.Files[0].Effects)) < 2 || !strings.HasPrefix(inENs(rep.Files[0].Effects)[1], "Week of Monday") {
		t.Errorf("effects: %+v %v", rep.Files, err)
	}
}
