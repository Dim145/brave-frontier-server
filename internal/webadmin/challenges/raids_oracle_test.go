package challenges

// Raids: content (batch AT8a) on the oracle's data, through real startups: a quest's route
// written from the code's values then a group modified, a boss and its drops written through
// the forms, validated by the real reader (dry run of the battles on the archives); at the
// next startup, the route battle, the boss battle and the drop are the ones the forms wrote.
// Skips without the game data.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// raidOracleLayout puts the oracle's data in a new directory, with an empty overlay.
func raidOracleLayout(t *testing.T) (string, *config.File) {
	t.Helper()
	src := cachetest.OracleLayout(t) // skips without data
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
	cfg := filepath.Join(dir, "config.phase0.json")
	if err := os.WriteFile(cfg, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "balance"), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := config.LoadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return dir, f
}

// bootRaids does what the server startup does before the raids are served, in the order of
// cmd/bfserver: the cache, the archives, the forge summaries, server/raids.json.
func bootRaids(t *testing.T, dir string, f *config.File) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	cache.SetInstance(c)
	opts := archive.Options{BaseDir: dir, Forge: forge.ArchiveHooks(), Log: quiet}
	archive.UnitArchiverInstance().Setup(f.Server(), opts)
	archive.UnitArchiverInstance().ApplyBalanceStats(c.BalanceTunedUnits())
	mctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	archive.MissionArchiverInstance().Setup(mctx, f.Server(), c, opts)
	forge.FinishMstLoads()
	forge.LoadRaidsAtBoot(gmeraid.OriginSource())
	return c
}

func u32s(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

// monsterValues turns a raids.json monster into form fields, prefix p.
func monsterValues(f url.Values, p string, m forge.RaidMonster, part bool) {
	set := func(k, v string) { f.Set(p+"-"+k, v) }
	set("id", u32s(m.ID))
	set("name", m.Name)
	if part {
		set("element", u32s(m.Element))
	} else {
		set("unit", u32s(m.UnitID))
		set("position", m.Position)
	}
	set("hp", u32s(m.Hp))
	set("atk", u32s(m.Atk))
	set("def", u32s(m.Def))
	set("ai", u32s(m.AiID))
	set("act-min", u32s(m.ActMin))
	set("act-max", u32s(m.ActMax))
	var skills []string
	for _, s := range m.Skills {
		text := u32s(uint32(s.SkillID))
		if s.ShowName {
			text += ":1"
		}
		skills = append(skills, text)
	}
	set("skills", strings.Join(skills, ","))
	if r := m.Resists; r != nil {
		for i, v := range []packets.U32Int{r.Poison, r.Weak, r.Sick, r.Injury, r.Curse, r.Paralysis} {
			set("res-"+raidResists[i].Key, u32s(uint32(v)))
		}
	}
}

func TestRaidFormLikeBoot(t *testing.T) {
	dir, f := raidOracleLayout(t)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.LoadRaidsAtBoot(forge.RaidsSource{})
		cache.SetInstance(prev)
	})
	t.Cleanup(forge.SetRaidsForTest(nil))
	c := bootRaids(t, dir, f)
	if forge.RaidsApplied() != nil || forge.GetRaidsStatus().Present {
		t.Fatalf("without a file: %+v", forge.GetRaidsStatus())
	}
	// The test quest: the first one with a multi-part boss and route waves from the code.
	var mission packets.RaidMissionMst
	var boss gmeraid.OriginBossInfo
	var code []forge.RaidGroup
	for _, m := range c.RaidMissionMst() {
		bosses := gmeraid.MissionBosses(int32(m.ID))
		if len(bosses) == 0 || len(bosses[0].Parts) == 0 {
			continue
		}
		if groups := gmeraid.CodeRouteGroups(int32(m.ID)); len(groups) > 0 {
			mission, boss, code = m, bosses[0], groups
			break
		}
	}
	if len(code) == 0 {
		t.Skip("no raid quest has a boss and route waves in this data")
	}
	mid, rc, mapID := int32(mission.ID), int32(mission.RcID), int32(mission.MapID)
	t.Logf("quest %d \"%s\", class %d: boss %d (%d parts), %d group(s) of the code", mid, mission.Name, rc, boss.ID, len(boss.Parts), len(code))
	parts := gmeraid.CodeBossParts(mid, boss.ID)
	if len(parts) != len(boss.Parts) {
		t.Fatalf("code values of the boss: %+v", parts)
	}
	// Without a file, the boss battle is the code's: the same numbers as the form.
	served := gmeraid.BossBattle(mid, boss.ID, rc, gmeraid.InitialBossParts(boss.ID, rc))
	if served == nil {
		t.Fatal("without a file: no boss battle")
	}
	for _, m := range served.Monsters {
		if uint32(m.MonsterID) == parts[0].ID && uint32(m.Atk) != parts[0].Atk {
			t.Fatalf("battle of the code: ATK %d, code values %+v", m.Atk, parts[0])
		}
	}

	e := newEnvOn(t, c, filepath.Join(dir, "balance"), filepath.Join(dir, "mst"), filepath.Join(dir, "archive"))
	b := e.owner()
	quest := raidsContentPath + "/" + strconv.Itoa(int(mid))
	bossPath := quest + "/boss/" + strconv.Itoa(int(boss.ID))
	dropsPath := quest + "/drops/" + strconv.Itoa(int(boss.ID))
	post := func(path string, form url.Values) resp {
		t.Helper()
		r := b.post(path, path, form)
		if r.code != http.StatusSeeOther {
			t.Fatalf("%s: %d\n%s", path, r.code, r.body)
		}
		return r
	}
	checkPage(t, "boss without a file", b.get(bossPath), 200, `id="p1-atk" name="p1-atk" value="`+u32s(parts[0].Atk)+`"`,
		`id="p1-ai" name="p1-ai" value="1"`, "AI in service: ")

	// 1. The route from the code's values, validated by the real reader, then group 1 modified.
	r := b.post(quest, quest, url.Values{"what": {"route"}, "source": {"code"}, "op": {"check"}})
	checkPage(t, "code route, dry run", r, 200, "The server would take this change",
		strconv.Itoa(len(code))+" route group")
	post(quest, url.Values{"what": {"route"}, "source": {"code"}, "op": {"save"}})
	group := url.Values{"op": {"save"}, "name": {code[0].Name}}
	for i, m := range code[0].Monsters {
		if i == 0 {
			m.Hp = 12345
		}
		monsterValues(group, "e"+strconv.Itoa(i+1), m, false)
	}
	post(quest+"/route/1", group)
	// An AI the archive does not have: the real dry run rejects it, without writing.
	before := e.read(overlay.PathRaids)
	group.Set("e1-ai", "2147483000")
	group.Del("base")
	r = b.post(quest+"/route/1", quest+"/route/1", group)
	checkPage(t, "unknown AI", r, http.StatusUnprocessableEntity, "would not start: dry run: ais", `href="#e1-ai"`,
		"This AI is not in service")
	if e.read(overlay.PathRaids) != before {
		t.Fatal("a rejection by the reader wrote")
	}

	// 2. The boss at the code's values, the ATK of its first part changed.
	form := url.Values{"op": {"save"}}
	for i, p := range parts {
		if i == 0 {
			p.Atk = 4321
		}
		monsterValues(form, "p"+strconv.Itoa(i+1), p, true)
	}
	post(bossPath, form)

	// 3. A guaranteed drop for its first part.
	item := int32(c.ItemMst()[0].ID)
	post(dropsPath, url.Values{"op": {"save"}, "p1-lines-g": {"2"}, "p1-g1-item": {strconv.Itoa(int(item))}, "p1-g1-qty": {"2"}})
	checkPage(t, "pending", b.get(quest), 200, "Pending restart")

	// 4. The next startup takes the file: the written route, boss and drop.
	bootRaids(t, dir, f)
	// The restarted server also reloads the overlay (fingerprints taken at startup).
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: e.db, Log: quiet, Now: e.clock.now})
	st := forge.GetRaidsStatus()
	if !st.Present || !st.Applied || st.Quests != 1 || st.RouteGroups != len(code) || st.Bosses != 1 || st.DropBosses != 1 {
		t.Fatalf("startup report: %+v", st)
	}
	route := gmeraid.RouteBattle(mid, mapID, 2, rc, 0)
	if route == nil {
		t.Fatal("no route battle")
	}
	found := false
	for _, m := range route.Monsters {
		if uint32(m.MonsterID) == code[0].Monsters[0].ID {
			found = uint32(m.Hp) == 12345
		}
	}
	if !found {
		t.Fatalf("route battle: the changed group 1 is not served: %+v", route.Monsters)
	}
	fight := gmeraid.BossBattle(mid, boss.ID, rc, gmeraid.InitialBossParts(boss.ID, rc))
	if fight == nil {
		t.Fatal("no boss battle")
	}
	atk := map[uint32]uint32{}
	for _, m := range fight.Monsters {
		atk[uint32(m.MonsterID)] = uint32(m.Atk)
	}
	if atk[parts[0].ID] != 4321 || (len(parts) > 1 && atk[parts[1].ID] != parts[1].Atk) {
		t.Fatalf("boss battle: ATK served %v", atk)
	}
	drops := forge.RaidsApplied().Drops[boss.ID][parts[0].ID]
	paid := gmeraid.RollPartDrops(drops, func() uint32 { return 1 })
	if len(paid) != 1 || paid[0] != (forge.RaidDropLine{ItemID: item, Count: 2}) {
		t.Fatalf("drop of part %d: %+v", parts[0].ID, paid)
	}
	checkPage(t, "after the startup", b.get(quest), 200, "Served since the last startup: the file's figures; the file's drops",
		strconv.Itoa(len(code))+" group(s) of the file")
	absent(t, "after the startup", b.get(quest), "Pending restart")
}
