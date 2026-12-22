package challenges

// Raids: content (batch AT8a): server/raids.json through forms, over HTTP, on hand-written
// tables. The verdict is the server reader's (forge.ValidateRaids through the overlay), on
// these tables; only the dry run of the battles is replaced (no archive is loaded here): it
// rejects AI 999 and unit 777. The real dry run, and the battle served after a restart, are
// in TestRaidFormLikeBoot.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

const (
	questPage = raidsContentPath + "/2000"
	groupNew  = questPage + "/route/new"
	bossPage  = questPage + "/boss/10"
	dropsPage = questPage + "/drops/10"
)

// raidsFormEnv sets up bosses 10 (Edelma: body 9001, part 9002) of mission 2000 and 11
// (Golem: 9101) of mission 2001; item_mst has 20000, 20001 and 21000; the client does not
// know item 21000 (E41) nor unit 750257 (E24).
func raidsFormEnv(t *testing.T, overlayOn bool) *env {
	t.Helper()
	e := newEnvWith(t, overlayOn)
	setCacheField(t, e.cache, "raidBossMst", []packets.RaidBossMst{{ID: 10, Name: "Edelma", BattleMonsterGroupID: 777}, {ID: 11, Name: "Golem"}})
	setCacheField(t, e.cache, "raidMissionBossMst", []packets.RaidMissionBossMst{
		{MissionBossID: 1, MissionID: 2000, BossID: 10}, {MissionBossID: 2, MissionID: 2001, BossID: 11}})
	setCacheField(t, e.cache, "raidBossPartsMst", []packets.RaidBossPartsMst{
		{BossID: 10, MonsterID: 9002, BodyFlg: 0, ZOrder: 2}, {BossID: 10, MonsterID: 9001, BodyFlg: 1, ZOrder: 1},
		{BossID: 11, MonsterID: 9101, BodyFlg: 1, ZOrder: 1}})
	t.Cleanup(forge.SetRaidsForTest(nil))
	t.Cleanup(forge.SetClientItemsForTest("20000", "20001", "30000"))
	prevUnit := clientLacksUnit
	clientLacksUnit = func(u uint32) bool { return u == 750257 }
	t.Cleanup(func() { clientLacksUnit = prevUnit })
	items := map[int32]bool{20000: true, 20001: true, 21000: true}
	problem := func(monsters []forge.RaidMonster) string {
		for _, m := range monsters {
			switch {
			case m.AiID == 999:
				return "dry run: ais (an ai_id is not in ai.json)"
			case m.UnitID == 777:
				return "dry run: monsters (a unit_id is not in unit.json)"
			}
		}
		return ""
	}
	t.Cleanup(overlay.SetRaidsSourceForTest(func() forge.RaidsSource {
		src := gmeraid.OriginSource()
		src.Item = func(id int32) bool { return items[id] }
		src.RouteProblem = func(_ int32, g forge.RaidGroup) string { return problem(g.Monsters) }
		src.BossProblem = func(_, _ int32, parts map[uint32]forge.RaidMonster) string {
			var all []forge.RaidMonster
			for _, p := range parts {
				all = append(all, p)
			}
			return problem(all)
		}
		return src
	}))
	return e
}

// enemy returns the fields of a valid route enemy, with prefix p, modified by set.
func enemy(f url.Values, p string, set map[string]string) url.Values {
	fields := map[string]string{"id": "33901", "name": "Leshy", "unit": "30052", "position": "180:302", "hp": "10500", "atk": "1100",
		"def": "300", "ai": "20", "act-min": "2", "act-max": "2", "skills": ""}
	for k, v := range set {
		fields[k] = v
	}
	for k, v := range fields {
		f.Set(p+"-"+k, v)
	}
	return f
}

// part returns the fields of a valid boss part (id fixed by the tables).
func part(f url.Values, p, id string, set map[string]string) url.Values {
	fields := map[string]string{"id": id, "name": "Edelma", "element": "6", "hp": "2000000", "atk": "2500", "def": "700", "ai": "80000",
		"act-min": "3", "act-max": "5", "skills": "2000:1"}
	for k, v := range set {
		fields[k] = v
	}
	for k, v := range fields {
		f.Set(p+"-"+k, v)
	}
	return f
}

// raidsOnDisk returns the written file, reloaded (nil if it does not exist).
func raidsOnDisk(t *testing.T, e *env) *struct {
	Quests []overlay.RaidsQuestDoc `json:"quests"`
	Drops  []overlay.RaidsDropsDoc `json:"drops"`
} {
	t.Helper()
	text := e.read(overlay.PathRaids)
	if text == "" {
		return nil
	}
	var out struct {
		Quests []overlay.RaidsQuestDoc `json:"quests"`
		Drops  []overlay.RaidsDropsDoc `json:"drops"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("server/raids.json unreadable: %v\n%s", err, text)
	}
	return &out
}

func TestRaidContentPages(t *testing.T) {
	e := raidsFormEnv(t, true)
	b := e.owner()
	r := b.get(raidsContentPath)
	checkPage(t, "list", r, 200, "Raids: content", "Fire Eater", "Class up", `href="/challenges/raids/content/2000"`,
		"Every raid quest runs with the battles of the server.", "Nothing: the battles of the server", "server/raids.json")
	// The raids page leads to the forms.
	checkPage(t, "raids", b.get("/challenges/raids"), 200, `href="/challenges/raids/content"`, `href="/challenges/raids/content/2000"`)

	// A quest without a file: the code's route, its bosses at the code's values (class 1).
	r = b.get(questPage)
	checkPage(t, "quest", r, 200, "Fire Eater", "The file does not describe the route", "Edelma", "code values", "no drop",
		"9001", "9002", "40,000", "13,333", `href="/challenges/raids/content/2000/boss/10"`, `href="/challenges/raids/content/2000/drops/10"`,
		`href="/challenges/raids/content/2000/route/new"`, `name="source"`)
	absent(t, "quest", r, "Remove the quest from the file", "Back to the code's waves")

	// A boss's form starts from the code's values: every field of each part.
	r = b.get(bossPage)
	checkPage(t, "boss", r, 200, "code values", `id="p1-hp" name="p1-hp" value="40000"`, `id="p2-hp" name="p2-hp" value="13333"`,
		`id="p1-atk" name="p1-atk" value="450"`, `id="p1-def" name="p1-def" value="80"`, `id="p1-ai" name="p1-ai" value="1"`,
		`name="p1-id" value="9001"`, `name="p2-id" value="9002"`, `id="p1-element"`, `<option value="1" selected>Fire</option>`,
		`id="p1-act-min" name="p1-act-min" value="1"`, `id="p1-act-max" name="p1-act-max" value="2"`, `id="p1-skills"`,
		`id="p1-res-poison"`, `id="p2-res-paralysis"`, `list="ai-list"`, `<datalist id="ai-list">`, "Body 9001", "Part 9002")
	absent(t, "boss", r, "Give the boss back to the code's values")
	// A new group: six slots, the unit through the batch 133 picker.
	r = b.get(groupNew)
	checkPage(t, "group", r, 200, "New group", `id="e1-id"`, `id="e6-id"`, `id="e1-unit" name="e1-unit" value="" inputmode="numeric" data-pick="units"`,
		`id="e1-position"`, "Enemy 6: free slot")
	absent(t, "group", r, "Remove the group", "Remove group")
	// The drops: items through the picker, rates out of 10,000.
	r = b.get(dropsPage)
	checkPage(t, "drops", r, 200, "Drops of Edelma", `id="p1-g1-item" name="p1-g1-item" value="" inputmode="numeric" data-pick="items"`,
		`id="p2-r2-rate"`, `name="p1-lines-g" value="2"`, "Body 9001", "Part 9002")

	// Not found: a mission that is not a raid, a boss of another quest, a group that does not
	// exist.
	for _, p := range []string{raidsContentPath + "/9999", raidsContentPath + "/abc", questPage + "/boss/11", questPage + "/drops/77",
		questPage + "/route/1", questPage + "/route/0"} {
		if r := b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}

	// The viewer reads, without a form, and cannot submit anything.
	v := e.viewer()
	r = v.get(questPage)
	checkPage(t, "viewer", r, 200, "Edelma", "See the figures", "See the drops")
	absent(t, "viewer", r, `name="source"`, "Add a group", "Write a first group")
	r = v.get(bossPage)
	checkPage(t, "viewer, boss", r, 200, "Read-only")
	absent(t, "viewer, boss", r, `value="save"`)
	if r := v.post(bossPage, bossPage, part(part(url.Values{"op": {"save"}}, "p1", "9001", nil), "p2", "9002", nil)); r.code != http.StatusForbidden {
		t.Fatalf("write by the viewer: %d", r.code)
	}
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("the viewer wrote")
	}
}

func TestRaidGroupForm(t *testing.T) {
	e := raidsFormEnv(t, true)
	b := e.owner()
	post := func(path string, f url.Values) resp { return b.post(path, path, f) }

	// Each rejected field next to it, nothing written.
	bad := url.Values{"op": {"save"}, "name": {strings.Repeat("永", 22)}}
	enemy(bad, "e1", map[string]string{"id": "0", "name": "", "unit": "0", "position": "180", "hp": "0", "atk": "x", "def": "-1",
		"ai": "0", "act-min": "3", "act-max": "2", "skills": "abc", "res-poison": "10"})
	enemy(bad, "e2", map[string]string{"act-max": "0", "res-poison": "101", "res-weak": "1", "res-sick": "1", "res-injury": "1",
		"res-curse": "1", "res-paralysis": "1", "skills": "1:2"})
	enemy(bad, "e3", map[string]string{"id": "4294967296", "hp": "2147483648", "act-min": ""})
	r := post(groupNew, bad)
	checkPage(t, "rejected fields", r, http.StatusUnprocessableEntity, "Nothing was written",
		`href="#name"`, "64 bytes at most", `href="#e1-id"`, `href="#e1-name"`, `href="#e1-unit"`, `href="#e1-position"`, `href="#e1-hp"`,
		`href="#e1-atk"`, `href="#e1-def"`, `href="#e1-ai"`, `href="#e1-act-min"`, `href="#e1-skills"`, `href="#e1-res-poison"`,
		`href="#e2-act-max"`, `href="#e2-res-poison"`, `href="#e2-skills"`, `href="#e3-id"`, `href="#e3-hp"`, `href="#e3-act-min"`,
		`id="e1-hp" name="e1-hp" value="0"`, `aria-describedby="e1-hp-err" aria-invalid="true"`, `id="e1-hp-err"`,
		"The position is written", "The resistances are six percentages")
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("a rejection wrote")
	}
	// Two enemies with the same id; no enemy.
	dup := enemy(enemy(url.Values{"op": {"save"}, "name": {"g"}}, "e1", nil), "e2", nil)
	checkPage(t, "duplicate ids", post(groupNew, dup), http.StatusUnprocessableEntity, `href="#e2-id"`, "is already that of enemy 1")
	checkPage(t, "no enemy", post(groupNew, url.Values{"op": {"save"}, "name": {"empty"}}), http.StatusUnprocessableEntity,
		"fill in at least the first")
	// E24: a unit the client does not know.
	checkPage(t, "E24", post(groupNew, enemy(url.Values{"op": {"save"}}, "e1", map[string]string{"unit": "750257"})),
		http.StatusUnprocessableEntity, `href="#e1-unit"`, "Unit 750257 is unknown to the client", "E24")
	// The reader's rejection (the battle's dry run), in English, on the AI field.
	r = post(groupNew, enemy(url.Values{"op": {"save"}}, "e1", map[string]string{"ai": "999"}))
	checkPage(t, "rejection by the reader", r, http.StatusUnprocessableEntity, `href="#e1-ai"`, `<span lang="en">Quest 2000, route group 1 would not start: dry run: ais`,
		"The server would reject this change", "blocks the write")
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("a rejection by the reader wrote")
	}

	// Validate as a dry run: the preview, nothing written.
	ok := enemy(url.Values{"op": {"check"}, "name": {"永雨の沼共通4"}}, "e1", map[string]string{"skills": "2000:1, 6690",
		"res-poison": "100", "res-weak": "20", "res-sick": "100", "res-injury": "50", "res-curse": "100", "res-paralysis": "0"})
	enemy(ok, "e3", map[string]string{"id": "30608", "name": "Polevik", "unit": "30051", "position": "120:248", "ai": "21"})
	r = post(groupNew, ok)
	checkPage(t, "dry run", r, http.StatusOK, "The server would take this change", "File created", "1 raid quest (1 route group")
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("the dry-run validation wrote")
	}
	// Write: quest 2000 has its group (empty slot 2 is skipped), reloaded within 2 s (extension
	// X23), version and audit.
	ok.Set("op", "save")
	if r = post(groupNew, ok); r.code != http.StatusSeeOther || r.loc != questPage+"?done=raids#title-route" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	disk := raidsOnDisk(t, e)
	if disk == nil || len(disk.Quests) != 1 || disk.Quests[0].MissionID != 2000 || disk.Quests[0].Name != "Fire Eater" ||
		len(disk.Quests[0].Route) != 1 || disk.Quests[0].Route[0].Name != "永雨の沼共通4" || len(disk.Quests[0].Route[0].Monsters) != 2 {
		t.Fatalf("file written: %+v", disk)
	}
	m := disk.Quests[0].Route[0].Monsters[0]
	if m.ID != 33901 || m.UnitID != 30052 || m.Position != "180:302" || m.Hp != 10500 || m.Atk != 1100 || m.Def != 300 || m.AiID != 20 ||
		m.ActMin != 2 || m.ActMax != 2 || len(m.Skills) != 2 || !m.Skills[0].ShowName || m.Skills[1].SkillID != 6690 || m.Skills[1].ShowName ||
		m.Resists == nil || m.Resists.Weak != 20 || m.Resists.Paralysis != 0 || m.Element != 0 {
		t.Fatalf("enemy written: %+v", m)
	}
	if !strings.Contains(e.read(overlay.PathRaids), "\n \"format\": 1,\n \"quests\": [\n") {
		t.Fatalf("formatting:\n%s", e.read(overlay.PathRaids))
	}
	if a := e.lastAudit("overlay.write"); !strings.Contains(i18n.Decode("en", a.Summary), "quest 2000, route group 1 added") {
		t.Fatalf("audit: %+v", a)
	}
	r = b.get(questPage + "?done=raids")
	checkPage(t, "after the write", r, 200, "Saved in server/raids.json", "reload imminent", "永雨の沼共通4",
		"Leshy", "Polevik", "Back to the code's waves", "Remove the quest from the file", `href="/challenges/raids/content/2000/route/1"`,
		"?template=file:2000:1")
	absent(t, "after the write", r, "Pending restart")

	// Group 1 reloaded in its form, modified.
	r = b.get(questPage + "/route/1")
	checkPage(t, "group 1", r, 200, `id="e1-hp" name="e1-hp" value="10500"`, `id="e1-skills" name="e1-skills" value="2000:1, 6690"`,
		`id="e2-id" name="e2-id" value="30608"`, "Remove group 1")
	edit := enemy(url.Values{"op": {"save"}, "name": {"永雨の沼共通4"}}, "e1", map[string]string{"hp": "12 345"})
	if r = post(questPage+"/route/1", edit); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	if disk = raidsOnDisk(t, e); len(disk.Quests[0].Route[0].Monsters) != 1 || disk.Quests[0].Route[0].Monsters[0].Hp != 12345 {
		t.Fatalf("changed group: %+v", disk.Quests[0].Route)
	}
	// The same content a second time: nothing to write.
	edit.Del("base")
	if r = post(questPage+"/route/1", edit); r.code != http.StatusSeeOther || !strings.Contains(r.loc, "done=unchanged") {
		t.Fatalf("identical content: %d %s", r.code, r.loc)
	}
	// A group copied from the first one, added at the end.
	r = b.get(groupNew + "?template=file:2000:1")
	checkPage(t, "copy", r, 200, `id="e1-hp" name="e1-hp" value="12345"`, "Filled from group")
	if r = post(groupNew, enemy(url.Values{"op": {"save"}, "name": {"copy"}}, "e1", map[string]string{"hp": "99"})); r.code != http.StatusSeeOther {
		t.Fatalf("addition: %d\n%s", r.code, r.body)
	}
	if disk = raidsOnDisk(t, e); len(disk.Quests[0].Route) != 2 || disk.Quests[0].Route[1].Name != "copy" {
		t.Fatalf("two groups: %+v", disk.Quests[0].Route)
	}
	// Conflict: prepared on another fingerprint, nothing is written.
	before := e.read(overlay.PathRaids)
	conflict := enemy(url.Values{"op": {"save"}, "name": {"x"}, "base": {"0000"}}, "e1", map[string]string{"hp": "1"})
	checkPage(t, "conflict", post(questPage+"/route/1", conflict), http.StatusConflict, "Conflict")
	if e.read(overlay.PathRaids) != before {
		t.Fatal("a conflict wrote")
	}
	// Remove group 1: group 2 becomes 1.
	if r = post(questPage+"/route/1", url.Values{"op": {"remove"}}); r.code != http.StatusSeeOther {
		t.Fatalf("removal: %d\n%s", r.code, r.body)
	}
	if disk = raidsOnDisk(t, e); len(disk.Quests[0].Route) != 1 || disk.Quests[0].Route[0].Name != "copy" {
		t.Fatalf("after the removal: %+v", disk.Quests[0].Route)
	}
	// Remove the last group: the quest has nothing left, it leaves the file, which is deleted
	// (the reader rejects an empty file).
	if r = post(questPage+"/route/1", url.Values{"op": {"remove"}}); r.code != http.StatusSeeOther {
		t.Fatalf("last removal: %d\n%s", r.code, r.body)
	}
	if _, err := os.Stat(filepath.Join(e.root, overlay.PathRaids)); !os.IsNotExist(err) {
		t.Fatalf("empty file kept: %v\n%s", err, e.read(overlay.PathRaids))
	}
	if a := e.lastAudit("overlay.delete"); a.TargetID != overlay.PathRaids {
		t.Fatalf("audit of the deletion: %+v", a)
	}
}

func TestRaidBossForm(t *testing.T) {
	e := raidsFormEnv(t, true)
	b := e.owner()
	post := func(path string, f url.Values) resp { return b.post(path, path, f) }
	valid := func(op string) url.Values {
		f := part(url.Values{"op": {op}}, "p1", "9001", map[string]string{"res-poison": "100", "res-weak": "20", "res-sick": "100",
			"res-injury": "100", "res-curse": "100", "res-paralysis": "100"})
		return part(f, "p2", "9002", map[string]string{"name": "Edelma - Arms", "element": "3", "hp": "1700000", "atk": "2600",
			"def": "50", "ai": "20", "act-min": "8", "act-max": "8", "skills": ""})
	}
	// A part's fields rejected; a part that is no longer the tables' one.
	bad := valid("save")
	bad.Set("p1-element", "7")
	bad.Set("p2-name", "")
	bad.Set("p2-id", "9003")
	checkPage(t, "rejected parts", post(bossPage, bad), http.StatusUnprocessableEntity, `href="#p1-element"`, `href="#p2-name"`,
		"The boss&#39;s parts have changed", `aria-describedby="p1-element-err" aria-invalid="true"`)
	// The reader's rejection for a part (unknown AI).
	r := post(bossPage, func() url.Values { f := valid("save"); f.Set("p2-ai", "999"); return f }())
	checkPage(t, "rejection by the reader", r, http.StatusUnprocessableEntity, "Quest 2000, boss 10 would not start: dry run: ais", `href="#p1-ai"`)
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("a rejection wrote")
	}
	// Written: boss 10 of quest 2000, its two parts, without a route.
	if r = post(bossPage, valid("save")); r.code != http.StatusSeeOther || r.loc != questPage+"?done=raids#title-boss" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	disk := raidsOnDisk(t, e)
	if disk == nil || len(disk.Quests) != 1 || len(disk.Quests[0].Route) != 0 || len(disk.Quests[0].Bosses) != 1 {
		t.Fatalf("file: %+v", disk)
	}
	boss := disk.Quests[0].Bosses[0]
	if boss.BossID != 10 || len(boss.Parts) != 2 || boss.Parts[0].ID != 9001 || boss.Parts[0].Element != 6 || boss.Parts[0].Hp != 2000000 ||
		boss.Parts[0].AiID != 80000 || boss.Parts[0].ActMax != 5 || boss.Parts[0].Resists == nil || boss.Parts[0].Resists.Weak != 20 ||
		boss.Parts[0].UnitID != 0 || boss.Parts[0].Position != "" || len(boss.Parts[0].Skills) != 1 ||
		boss.Parts[1].ID != 9002 || boss.Parts[1].Name != "Edelma - Arms" || boss.Parts[1].Element != 3 || boss.Parts[1].Resists != nil {
		t.Fatalf("boss written: %+v", boss)
	}
	r = b.get(bossPage)
	checkPage(t, "boss of the file", r, 200, "the file&#39;s figures", `id="p1-hp" name="p1-hp" value="2000000"`,
		`<option value="3" selected>Earth</option>`, "Give the boss back to the code's values")
	absent(t, "boss of the file", r, "the form is filled with the code&#39;s values")
	checkPage(t, "quest", b.get(questPage), 200, "the file&#39;s figures", "2,000,000", "Edelma - Arms", "The file does not describe the route")
	// Given back to the code: the quest has nothing left, the file is deleted.
	if r = post(bossPage, url.Values{"op": {"code"}}); r.code != http.StatusSeeOther {
		t.Fatalf("given back to the code: %d\n%s", r.code, r.body)
	}
	if e.read(overlay.PathRaids) != "" {
		t.Fatalf("file kept:\n%s", e.read(overlay.PathRaids))
	}
	checkPage(t, "boss without a file", post(bossPage, url.Values{"op": {"code"}}), http.StatusUnprocessableEntity, "already serves the code&#39;s values")
}

func TestRaidDropsForm(t *testing.T) {
	e := raidsFormEnv(t, true)
	b := e.owner()
	post := func(path string, f url.Values) resp { return b.post(path, path, f) }
	lines := func(op string, set map[string]string) url.Values {
		f := url.Values{"op": {op}, "p1-lines-g": {"2"}, "p1-lines-r": {"2"}, "p2-lines-g": {"2"}, "p2-lines-r": {"2"},
			"p1-g1-item": {"20001"}, "p1-g1-qty": {"2"}, "p1-r1-item": {"20000"}, "p1-r1-qty": {"1"}, "p1-r1-rate": {"2500"},
			"p2-r2-item": {"20000"}, "p2-r2-qty": {"1"}, "p2-r2-rate": {"10 000"}}
		for k, v := range set {
			f.Set(k, v)
		}
		return f
	}
	// Removing drops the file does not have: the message under the first item field (it was
	// keyed "p1-g1-objet", a field the page does not have).
	checkPage(t, "remove without drops", post(dropsPage, url.Values{"op": {"remove"}}), http.StatusUnprocessableEntity,
		`href="#p1-g1-item"`, `id="p1-g1-item-err"`, "its parts already pay nothing")
	// Each field rejected; E41: an item the client does not know.
	r := post(dropsPage, lines("save", map[string]string{"p1-g1-qty": "100", "p1-r1-rate": "0", "p2-r2-rate": "10001",
		"p1-g2-item": "21000", "p1-g2-qty": "1", "p2-g1-item": "x", "p2-g1-qty": "1"}))
	checkPage(t, "rejected lines", r, http.StatusUnprocessableEntity, `href="#p1-g1-qty"`, `href="#p1-r1-rate"`, `href="#p2-r2-rate"`,
		`href="#p2-g1-item"`, `href="#p1-g2-item"`, "Item 21000 unknown to the client", "The quantity is a whole number from 1 to 99",
		`id="p2-r2-rate" name="p2-r2-rate" value="10001"`)
	// The reader's rejection: an item missing from item_mst (known to the client), on its field.
	r = post(dropsPage, lines("save", map[string]string{"p2-r2-item": "30000"}))
	checkPage(t, "rejection by the reader", r, http.StatusUnprocessableEntity, `<span lang="en">Drops of boss 10, part 9002: item 30000 is not in item_mst.</span>`,
		`href="#p2-r1-item"`)
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("a rejection wrote")
	}
	// More lines: nothing written, extra empty slots, the lines packed together.
	r = post(dropsPage, lines("lines", nil))
	checkPage(t, "more lines", r, http.StatusOK, `id="p1-g5-item"`, `id="p2-r1-item" name="p2-r1-item" value="20000"`, `name="p2-lines-r" value="5"`)
	// Written: one part with two lines, the other with one; the rate entered as "10 000".
	if r = post(dropsPage, lines("save", nil)); r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, r.body)
	}
	disk := raidsOnDisk(t, e)
	if disk == nil || len(disk.Quests) != 0 || len(disk.Drops) != 1 || disk.Drops[0].BossID != 10 || len(disk.Drops[0].Parts) != 2 {
		t.Fatalf("drops written: %+v", disk)
	}
	p1, p2 := disk.Drops[0].Parts[0], disk.Drops[0].Parts[1]
	if p1.MonsterID != 9001 || len(p1.Guaranteed) != 1 || p1.Guaranteed[0] != (overlay.RaidsDropDoc{ItemID: 20001, Count: 2}) ||
		len(p1.Random) != 1 || p1.Random[0] != (overlay.RaidsDropDoc{ItemID: 20000, Rate: 2500, Count: 1}) ||
		p2.MonsterID != 9002 || len(p2.Guaranteed) != 0 || len(p2.Random) != 1 || p2.Random[0].Rate != 10000 {
		t.Fatalf("parts: %+v %+v", p1, p2)
	}
	if strings.Contains(e.read(overlay.PathRaids), `"rate": 0`) || strings.Contains(e.read(overlay.PathRaids), `"guaranteed": null`) {
		t.Fatalf("format:\n%s", e.read(overlay.PathRaids))
	}
	r = b.get(dropsPage)
	checkPage(t, "drops of the file", r, 200, `id="p1-g1-item" name="p1-g1-item" value="20001"`, `id="p1-r1-rate" name="p1-r1-rate" value="2500"`,
		"Remove all the drops")
	checkPage(t, "quest", b.get(questPage), 200, "3 drop(s)")
	// All lines emptied: the drops leave the file; then nothing left to remove.
	if r = post(dropsPage, url.Values{"op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("lines emptied: %d\n%s", r.code, r.body)
	}
	if e.read(overlay.PathRaids) != "" {
		t.Fatalf("file kept:\n%s", e.read(overlay.PathRaids))
	}
	checkPage(t, "nothing", post(dropsPage, url.Values{"op": {"save"}}), http.StatusUnprocessableEntity, "fill in at least one drop")
	checkPage(t, "nothing to remove", post(dropsPage, url.Values{"op": {"remove"}}), http.StatusUnprocessableEntity, "already pay nothing")
}

// TestRaidFormMerge checks that a save replaces only its own entry; the other quests and the
// other bosses' drops stay as they are, byte for byte.
func TestRaidFormMerge(t *testing.T) {
	e := raidsFormEnv(t, true)
	b := e.owner()
	post := func(path string, f url.Values) resp { return b.post(path, path, f) }
	other := "  {\n   \"mission_id\": 2001,\n   \"name\": \"Class up\",\n   \"route\": [\n    {\n     \"name\": \"other\",\n     \"monsters\": [\n      {\n" +
		"       \"id\": 5,\n       \"name\": \"Goblin\",\n       \"unit_id\": 30001,\n       \"position\": \"1:2\",\n       \"hp\": 9,\n       \"atk\": 1,\n" +
		"       \"def\": 1,\n       \"ai_id\": 20,\n       \"act_min\": 1,\n       \"act_max\": 1\n      }\n     ]\n    }\n   ]\n  }"
	drops := "  {\n   \"boss_id\": 11,\n   \"parts\": [\n    {\n     \"monster_id\": 9101,\n     \"guaranteed\": [\n      {\n       \"item_id\": 20001,\n" +
		"       \"count\": 1\n      }\n     ]\n    }\n   ]\n  }"
	file := "{\n \"format\": 1,\n \"quests\": [\n" + other + "\n ],\n \"drops\": [\n" + drops + "\n ]\n}\n"
	path := filepath.Join(e.root, overlay.PathRaids)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "list", b.get(raidsContentPath), 200, "You changed ", "the enemies on the way: 1 group(s)", "the drops of 1 boss(es) out of 1", "The game does not serve all of it yet.")

	// Quest 2000 started from another quest of the file.
	r := post(questPage, url.Values{"what": {"route"}, "source": {"2001"}, "op": {"check"}})
	checkPage(t, "dry-run copy", r, http.StatusOK, "The server would take this change", "2 raid quests")
	if e.read(overlay.PathRaids) != file {
		t.Fatal("the dry-run validation wrote")
	}
	checkPage(t, "unknown source", post(questPage, url.Values{"what": {"route"}, "source": {"5004"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, `href="#source"`, "Choose where the route comes from")
	// The code's values: without an archive, no wave can be read here (TestRaidFormLikeBoot).
	checkPage(t, "code without an archive", post(questPage, url.Values{"what": {"route"}, "source": {"code"}, "op": {"save"}}),
		http.StatusUnprocessableEntity, "Choose where the route comes from")
	if r = post(questPage, url.Values{"what": {"route"}, "source": {"2001"}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("copy: %d\n%s", r.code, r.body)
	}
	// The drops of boss 10, then boss 10: the entry of 2001 and the drops of 11 keep their
	// bytes.
	f := url.Values{"op": {"save"}, "p1-lines-g": {"2"}, "p1-g1-item": {"20000"}, "p1-g1-qty": {"1"}}
	if r = post(dropsPage, f); r.code != http.StatusSeeOther {
		t.Fatalf("drops: %d\n%s", r.code, r.body)
	}
	text := e.read(overlay.PathRaids)
	if !strings.Contains(text, other+",\n") || !strings.Contains(text, drops+",\n") {
		t.Fatalf("the other entries changed:\n%s", text)
	}
	disk := raidsOnDisk(t, e)
	if len(disk.Quests) != 2 || disk.Quests[0].MissionID != 2001 || disk.Quests[1].MissionID != 2000 || len(disk.Quests[1].Route) != 1 ||
		disk.Quests[1].Route[0].Monsters[0].Name != "Goblin" || len(disk.Drops) != 2 || disk.Drops[1].BossID != 10 {
		t.Fatalf("merged file: %+v", disk)
	}
	// Quest 2000 given back to the code: it leaves the file, the rest does not move.
	if r = post(questPage, url.Values{"what": {"route-code"}}); r.code != http.StatusSeeOther {
		t.Fatalf("route given back to the code: %d\n%s", r.code, r.body)
	}
	disk = raidsOnDisk(t, e)
	if len(disk.Quests) != 1 || disk.Quests[0].MissionID != 2001 || len(disk.Drops) != 2 {
		t.Fatalf("after the route given back to the code: %+v", disk)
	}
	checkPage(t, "no more route", post(questPage, url.Values{"what": {"route-code"}}), http.StatusUnprocessableEntity, "already serves the code&#39;s waves")
	checkPage(t, "no more quest", post(questPage, url.Values{"what": {"remove"}}), http.StatusUnprocessableEntity, "already serves the code&#39;s values")
	// Quest 2001 removed entirely.
	if r = post(raidsContentPath+"/2001", url.Values{"what": {"remove"}}); r.code != http.StatusSeeOther {
		t.Fatalf("removal of the quest: %d\n%s", r.code, r.body)
	}
	if disk = raidsOnDisk(t, e); len(disk.Quests) != 0 || len(disk.Drops) != 2 || !strings.Contains(e.read(overlay.PathRaids), drops) {
		t.Fatalf("after the removal: %+v", disk)
	}

	// A file the forms cannot read: expert mode, nothing written.
	broken := `{"format": 1, "quests": [{"mission_id": 2000, "nope": 1}]}`
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "unreadable quest", b.get(questPage), http.StatusConflict, "expert mode", `href="/overlay/edit/server/raids.json"`)
	checkPage(t, "list", b.get(raidsContentPath), 200, "Fire Eater")
	if err := os.WriteFile(path, []byte(`{"format": 1, "nope": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "unreadable file", b.get(raidsContentPath), 200, "cannot be edited with these forms", "Open expert mode")
	r = post(bossPage, url.Values{"op": {"save"}})
	checkPage(t, "write rejected", r, http.StatusConflict, "expert mode")
	if e.read(overlay.PathRaids) != `{"format": 1, "nope": []}` {
		t.Fatal("an unreadable file was rewritten")
	}
}

// TestRaidFormsOverlayOff checks that with the overlay disabled, the pages can be read and
// nothing is written.
func TestRaidFormsOverlayOff(t *testing.T) {
	e := raidsFormEnv(t, false)
	b := e.owner()
	r := b.get(questPage)
	checkPage(t, "quest", r, 200, "The overlay is disabled", "Edelma")
	absent(t, "quest", r, `name="source"`)
	checkPage(t, "boss", b.get(bossPage), 200, "Read-only", "the overlay is disabled")
	r = b.post(bossPage, bossPage, part(part(url.Values{"op": {"save"}}, "p1", "9001", nil), "p2", "9002", nil))
	checkPage(t, "write", r, http.StatusConflict, "Overlay disabled")
}

// TestRaidFormsWorkshopQuest (batch AT8b) checks that a raid quest owned by the workshop (its
// draft) is not written here: the page, its groups, its bosses and its drops point to the
// workshop, without writing anything; the other quests stay open.
func TestRaidFormsWorkshopQuest(t *testing.T) {
	e := raidsFormEnv(t, true)
	res := e.exec("INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by) VALUES ('raid_quest', '2000', '{}', 0, 1, 0, 1);")
	draft := strconv.FormatInt(res.InsertID(), 10)
	b := e.owner()
	for _, p := range []string{questPage, groupNew, bossPage, dropsPage} {
		r := b.get(p)
		checkPage(t, p, r, http.StatusConflict, "Workshop quest", "is workshop content", `href="/workshop/`+draft+`"`)
	}
	if r := b.post(bossPage, bossPage, part(part(url.Values{"op": {"save"}}, "p1", "9001", nil), "p2", "9002", nil)); r.code != http.StatusConflict {
		t.Fatalf("write: %d", r.code)
	}
	if e.read(overlay.PathRaids) != "" {
		t.Fatal("raids.json written for a workshop quest")
	}
	if r := b.get(raidsContentPath + "/2001"); r.code != http.StatusOK {
		t.Fatalf("other quest: %d", r.code)
	}
}
