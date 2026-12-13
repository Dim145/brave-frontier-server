package overlay

// The original raids (extension X8, server/raids.json): the kind in the registry, the dry-run
// verdict, the import by shape; then real startups on the oracle's data, without a file (the
// battles of the code), with the converted data set (the battles and drops of the capture) and
// with a rejected file (the battles of the code, and the report that says why).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

const raidsTestFile = `{"format": 1, "drops": [{"boss_id": 10000, "parts": [{"monster_id": 210001,
	"guaranteed": [{"item_id": 10717, "count": 1}], "random": [{"item_id": 10600, "rate": 5000, "count": 1}]}]}]}`

func TestRaidsKind(t *testing.T) {
	if spec, ok := Lookup(PathRaids); !ok || spec.Kind.ID != KindRaids || spec.Kind.Apply != ApplyHot || !spec.Writable ||
		spec.Domain != DomainChallens || !slices.Contains(FixedPaths(), PathRaids) {
		t.Fatalf("registry: %+v %v", spec, ok)
	}
	f := newFixture(t, nil)
	prev := cache.Instance()
	cache.SetInstance(nil)
	t.Cleanup(func() { cache.SetInstance(prev) })
	// Without a cache in service, only the shape is validated.
	ch := Change{Path: PathRaids, Content: []byte(raidsTestFile)}
	rep, err := f.s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Refused() ||
		!strings.Contains(inEN(rep.Files[0].After.Summary), "drops of 1 boss") {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	bad := Change{Path: PathRaids, Content: []byte(`{"format": 1, "drops": [], "nope": 1}`)}
	if rep, _ := f.s.Validate(ctx, []Change{bad}); !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, `unknown field "nope"`) {
		t.Fatalf("file refused: %+v", rep.Files[0].After)
	}
	if _, ok := f.read(PathRaids); ok {
		t.Fatal("a refusal wrote")
	}
	// Written: reloaded within 2 s (extension X23), never pending a restart.
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	if st, err := f.s.State(ctx, PathRaids); err != nil || st.State != StateReload || st.Pending || !st.Present || st.Verdict.Refused() {
		t.Fatalf("state: %+v %v", st, err)
	}
	// A single imported file is filed by its shape.
	var v any
	_ = json.Unmarshal([]byte(raidsTestFile), &v)
	if p, ok := deducePath(v); !ok || p != PathRaids {
		t.Fatalf("import by shape: %q %v", p, ok)
	}
}

// raidsBatch returns the data set converted by scripts/raids_origin.py (outside git); skips
// without it.
func raidsBatch(t *testing.T) (raids, ai string) {
	t.Helper()
	batch := cachetest.Layer("raids-origine-2026-11-12/server")
	a, errA := os.ReadFile(filepath.Join(batch, "raids.json"))
	b, errB := os.ReadFile(filepath.Join(batch, "archive", "ai.json"))
	if errA != nil || errB != nil {
		t.Skip("batch of the original raids missing (scripts/raids_origin.py)")
	}
	return string(a), string(b)
}

// TestRaidsLikeBoot checks on the oracle's data, through real startups.
func TestRaidsLikeBoot(t *testing.T) {
	raids, ai := raidsBatch(t)
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.LoadRaidsAtBoot(forge.RaidsSource{})
		cache.SetInstance(prev)
	})
	// The data set, reloaded without the server's reader: what the battles must return.
	type batchMonster struct {
		ID, Hp, Atk, Def, Element uint32
		AiID                      uint32 `json:"ai_id"`
		UnitID                    uint32 `json:"unit_id"`
		ActMin                    uint32 `json:"act_min"`
		ActMax                    uint32 `json:"act_max"`
		Skills                    []struct {
			SkillID uint32 `json:"skill_id"`
		} `json:"skills"`
	}
	type batchQuest struct {
		MissionID int32 `json:"mission_id"`
		Route     []struct {
			Name     string         `json:"name"`
			Monsters []batchMonster `json:"monsters"`
		} `json:"route"`
		Bosses []struct {
			BossID int32          `json:"boss_id"`
			Parts  []batchMonster `json:"parts"`
		} `json:"bosses"`
	}
	var file struct {
		Quests []batchQuest `json:"quests"`
		Drops  []struct {
			BossID int32 `json:"boss_id"`
		} `json:"drops"`
	}
	if err := json.Unmarshal([]byte(raids), &file); err != nil || len(file.Quests) == 0 {
		t.Fatalf("unreadable batch: %v", err)
	}
	// The test quest: the first one that has a boss and route groups.
	qi := slices.IndexFunc(file.Quests, func(q batchQuest) bool { return len(q.Bosses) > 0 && len(q.Route) > 0 })
	if qi < 0 {
		t.Skip("no quest of the batch has a boss and a route")
	}
	quest := file.Quests[qi]
	mission, boss := quest.MissionID, quest.Bosses[0]
	mst := gmeraid.FindMission
	monstersOf := func(resp *packets.RaidBattleContentResp) map[uint32]packets.MonsterMst {
		out := map[uint32]packets.MonsterMst{}
		for _, row := range resp.Monsters {
			out[uint32(row.MonsterID)] = row
		}
		return out
	}

	// 1. Without a file: no report, the battles of the code (design numbers, AI 1).
	bootOracle(t, dir, f)
	row := mst(strconv.Itoa(int(mission)))
	if row == nil {
		t.Fatalf("raid mission %d missing from the tables", mission)
	}
	rc, mapID := int32(row.RcID), int32(row.MapID)
	if forge.GetRaidsStatus() != (forge.RaidsStatus{}) || forge.RaidsApplied() != nil {
		t.Fatalf("without a file: report %+v", forge.GetRaidsStatus())
	}
	codeParts := gmeraid.InitialBossParts(boss.BossID, rc)
	if len(codeParts) != len(boss.Parts) {
		t.Fatalf("parts of boss %d: %d in the tables, %d in the batch", boss.BossID, len(codeParts), len(boss.Parts))
	}
	for _, p := range codeParts {
		if p.MaxHp != 40000*int64(rc) && p.MaxHp != 40000*int64(rc)/3 {
			t.Fatalf("without a file: HP %d of part %d", p.MaxHp, p.MonsterID)
		}
	}
	code := gmeraid.BossBattle(mission, boss.BossID, rc, codeParts)
	if code == nil {
		t.Fatal("without a file: no boss battle")
	}
	for _, m := range code.Monsters {
		if uint32(m.Atk) != 300+150*uint32(rc) || uint32(m.AiID) != 1 {
			t.Fatalf("without a file: part %d ATK %d AI %d", m.MonsterID, m.Atk, m.AiID)
		}
	}
	codeRoute := gmeraid.RouteBattle(mission, mapID, 2, rc, 0)

	// 2. The data set: its AIs, then the file. The startup takes it whole.
	write(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), ai)
	write(t, filepath.Join(dir, "balance", PathRaids), raids)
	bootOracle(t, dir, f)
	st := forge.GetRaidsStatus()
	bosses, groups := 0, 0
	for _, q := range file.Quests {
		bosses += len(q.Bosses)
		groups += len(q.Route)
	}
	if !st.Present || !st.Applied || st.Error != "" || st.Quests != len(file.Quests) || st.Bosses != bosses ||
		st.RouteGroups != groups || st.DropBosses != len(file.Drops) {
		t.Fatalf("batch report: %+v (want %d quests, %d groups, %d bosses, drops of %d bosses)", st, len(file.Quests), groups, bosses, len(file.Drops))
	}
	t.Logf("batch taken: %d quests, %d route groups, %d bosses, drops of %d bosses", st.Quests, st.RouteGroups, st.Bosses, st.DropBosses)
	// The admin's dry-run verdict is the startup's.
	if v := raidsVerdict([]byte(raids)); v.Refused() {
		t.Fatalf("dry-run verdict of the batch: %+v", v)
	}
	// Each boss of the data set: the parts of a new run and the start of the battle carry the
	// numbers of the file.
	for _, q := range file.Quests {
		qrow := mst(strconv.Itoa(int(q.MissionID)))
		if qrow == nil {
			t.Fatalf("mission %d missing", q.MissionID)
		}
		for _, b := range q.Bosses {
			parts := gmeraid.InitialBossParts(b.BossID, int32(qrow.RcID))
			resp := gmeraid.BossBattle(q.MissionID, b.BossID, int32(qrow.RcID), parts)
			if resp == nil || len(resp.Monsters) != len(b.Parts) || resp.BossParts == nil || len(*resp.BossParts) != len(b.Parts) {
				t.Fatalf("boss %d: battle %+v", b.BossID, resp)
			}
			served := monstersOf(resp)
			ais := map[uint32]bool{}
			for _, a := range resp.Ais {
				ais[uint32(a.AiID)] = true
			}
			for _, p := range b.Parts {
				m, ok := served[p.ID]
				skills := 0
				if m.MonsterSkillID != "" {
					skills = strings.Count(m.MonsterSkillID, "@") + 1
				}
				if !ok || uint32(m.Hp) != p.Hp || uint32(m.Atk) != p.Atk || uint32(m.Def) != p.Def || uint32(m.AiID) != p.AiID ||
					uint32(m.Element) != p.Element || uint32(m.MinActCount) != p.ActMin || uint32(m.MaxActCount) != p.ActMax ||
					skills != len(p.Skills) || !ais[p.AiID] || m.ImgA == "" {
					t.Errorf("boss %d part %d: served %+v, batch %+v", b.BossID, p.ID, m, p)
				}
			}
			for _, hp := range *resp.BossParts {
				id, _ := strconv.Atoi(hp.MonsterID)
				if m := served[uint32(id)]; int64(hp.NowHp) != int64(m.Hp) {
					t.Errorf("boss %d part %s: HP kept %d, monster %d", b.BossID, hp.MonsterID, hp.NowHp, m.Hp)
				}
			}
		}
		// Each route group is picked by the battle number and starts with its numbers.
		for gi, g := range q.Route {
			resp := gmeraid.RouteBattle(q.MissionID, int32(qrow.MapID), 2, int32(qrow.RcID), uint32(gi))
			if resp == nil || len(resp.Monsters) != len(g.Monsters) || resp.BossParts != nil {
				t.Fatalf("mission %d group %d: battle %+v", q.MissionID, gi, resp)
			}
			served := monstersOf(resp)
			for _, e := range g.Monsters {
				m, ok := served[e.ID]
				if !ok || uint32(m.Hp) != e.Hp || uint32(m.Atk) != e.Atk || uint32(m.Def) != e.Def || uint32(m.AiID) != e.AiID ||
					uint32(m.UnitID) != e.UnitID || uint32(m.MaxZelDrop) != 0 {
					t.Errorf("mission %d group %q enemy %d: served %+v, batch %+v", q.MissionID, g.Name, e.ID, m, e)
				}
			}
		}
	}
	// A mission the data set does not describe keeps its route battle from the code.
	if other := gmeraid.RouteBattle(2000, 1, 2, 1, 0); other == nil {
		t.Log("mission 2000: no route battle from the code in this data")
	}

	// 3. A rejected file (an unknown AI): nothing is taken, the report says why, and the
	// battles are those of the code again.
	broken := strings.Replace(raids, `"ai_id": `+strconv.FormatUint(uint64(boss.Parts[0].AiID), 10), `"ai_id": 4242424242`, 1)
	if broken == raids {
		t.Fatal("AI of the first boss not found in the batch")
	}
	write(t, filepath.Join(dir, "balance", PathRaids), broken)
	bootOracle(t, dir, f)
	st = forge.GetRaidsStatus()
	if !st.Present || st.Applied || forge.RaidsApplied() != nil ||
		!(strings.Contains(st.Error, "would not start: dry run: ais") || strings.Contains(st.Error, "is above 2147483647")) {
		t.Fatalf("report of the refused file: %+v", st)
	}
	if v := raidsVerdict([]byte(broken)); !v.Refused() || v.Error != st.Error {
		t.Fatalf("dry-run verdict of the refused file: %+v, startup %q", v, st.Error)
	}
	again := gmeraid.BossBattle(mission, boss.BossID, rc, gmeraid.InitialBossParts(boss.BossID, rc))
	if again == nil || len(again.Monsters) != len(code.Monsters) || uint32(again.Monsters[0].Atk) != 300+150*uint32(rc) {
		t.Fatalf("refused file: the boss battle is not the code's: %+v", again)
	}
	if after := gmeraid.RouteBattle(mission, mapID, 2, rc, 0); (after == nil) != (codeRoute == nil) ||
		(after != nil && len(after.Monsters) != len(codeRoute.Monsters)) {
		t.Fatalf("refused file: the route battle is not the code's")
	}

	// 4. The file removed: the next startup no longer has a report.
	if err := os.Remove(filepath.Join(dir, "balance", PathRaids)); err != nil {
		t.Fatal(err)
	}
	bootOracle(t, dir, f)
	if forge.GetRaidsStatus() != (forge.RaidsStatus{}) || forge.RaidsApplied() != nil {
		t.Fatalf("file removed: report %+v", forge.GetRaidsStatus())
	}
}

// TestRaredropsBatch checks the data set of the Reddit page "raredrops"
// (scripts/raids_raredrops.py, docs/public-sources.md), on the oracle's data, through a
// real startup. It is taken whole; the drops of the bosses of the original raids data set have
// not changed; those of the bosses it adds are served as they are, and a roll of 1 yields each
// of their rolled drops, a roll of 10,000 none (all the added rates are below 10,000).
func TestRaredropsBatch(t *testing.T) {
	origin, ai := raidsBatch(t)
	raw, err := os.ReadFile(cachetest.Layer("raids-raredrops-2026-11-22/server/raids.json"))
	if err != nil {
		t.Skip("raredrops batch missing (scripts/raids_raredrops.py)")
	}
	batch := string(raw)
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.LoadRaidsAtBoot(forge.RaidsSource{})
		cache.SetInstance(prev)
	})
	write(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), ai)
	write(t, filepath.Join(dir, "balance", PathRaids), batch)
	bootOracle(t, dir, f)

	before := forge.ParseRaids([]byte(origin), forge.RaidsSource{})
	file := forge.ParseRaids([]byte(batch), forge.RaidsSource{})
	if before.Raids == nil || file.Raids == nil {
		t.Fatalf("unreadable batches: %q, %q", before.Error, file.Error)
	}
	st, applied := forge.GetRaidsStatus(), forge.RaidsApplied()
	if !st.Present || !st.Applied || st.Error != "" || applied == nil || st.DropBosses != len(file.Raids.Drops) {
		t.Fatalf("batch report: %+v (drops of %d bosses expected)", st, len(file.Raids.Drops))
	}
	if v := raidsVerdict(raw); v.Refused() {
		t.Fatalf("dry-run verdict of the batch: %+v", v)
	}
	if !reflect.DeepEqual(applied.Routes, before.Raids.Routes) || !reflect.DeepEqual(applied.Bosses, before.Raids.Bosses) {
		t.Fatal("the batch's quests are no longer those of the original raids")
	}
	added, lines := 0, 0
	for boss, parts := range applied.Drops {
		if old, ok := before.Raids.Drops[boss]; ok {
			if !reflect.DeepEqual(parts, old) {
				t.Errorf("boss %d: drops changed", boss)
			}
			continue
		}
		added++
		for part, drops := range parts {
			if !reflect.DeepEqual(drops, file.Raids.Drops[boss][part]) || len(drops.Random) == 0 {
				t.Errorf("boss %d part %d: served %+v", boss, part, drops)
			}
			all := gmeraid.RollPartDrops(drops, func() uint32 { return 1 })
			none := gmeraid.RollPartDrops(drops, func() uint32 { return forge.KRaidDropRateBase })
			if len(all) != len(drops.Guaranteed)+len(drops.Random) || len(none) != len(drops.Guaranteed) {
				t.Errorf("boss %d part %d: roll of 1 %+v, of 10,000 %+v", boss, part, all, none)
			}
			lines += len(drops.Random)
		}
	}
	if len(before.Raids.Drops)+added != len(applied.Drops) || added == 0 {
		t.Fatalf("%d bosses added to %d, %d served", added, len(before.Raids.Drops), len(applied.Drops))
	}
	t.Logf("raredrops batch taken: drops of %d bosses, %d of them added (%d drops rolled)", len(applied.Drops), added, lines)
}
