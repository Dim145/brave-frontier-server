package missions

// Wave editor for hand-built fights (batch AT7a), on a real startup (cache, unit and
// mission archives, forge) of the oracle data: the verdict shown is the hand-built fight
// loader's, and the fight written by the form is hot-reloaded then served to MissionStart.
// Without the data, the tests are skipped.

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

var (
	edInputRe  = regexp.MustCompile(`<input\b[^>]*>`)
	edAttrRe   = regexp.MustCompile(`\s([a-z-]+)(?:="([^"]*)")?`)
	edSelectRe = regexp.MustCompile(`(?s)<select\b([^>]*)>(.*?)</select>`)
	edOptionRe = regexp.MustCompile(`<option\b([^>]*)>`)
)

func edAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, a := range edAttrRe.FindAllStringSubmatch(tag, -1) {
		out[a[1]] = html.UnescapeString(a[2])
	}
	return out
}

// formValues returns what a browser would send from the page's form id (fields, checked
// boxes, selected options), without a button.
func formValues(t *testing.T, body, id string) url.Values {
	t.Helper()
	at := strings.Index(body, `id="`+id+`"`)
	if at < 0 {
		t.Fatalf("no form %s\n%s", id, main(body))
	}
	start := strings.LastIndex(body[:at], "<form")
	end := strings.Index(body[start:], "</form>")
	form := body[start : start+end]
	out := url.Values{}
	for _, tag := range edInputRe.FindAllString(form, -1) {
		a := edAttrs(tag)
		if a["name"] == "" || a["type"] == "file" {
			continue
		}
		if _, checked := a["checked"]; a["type"] == "checkbox" && !checked {
			continue
		}
		out.Add(a["name"], a["value"])
	}
	for _, sel := range edSelectRe.FindAllStringSubmatch(form, -1) {
		name := edAttrs(sel[1])["name"]
		value, first := "", true
		for _, o := range edOptionRe.FindAllStringSubmatch(sel[2], -1) {
			oa := edAttrs(o[1])
			if _, selected := oa["selected"]; selected || first {
				value = oa["value"]
			}
			if _, selected := oa["selected"]; selected {
				break
			}
			first = false
		}
		out.Set(name, value)
	}
	return out
}

// submit sends the form as is (CSRF token included), with the button op.
func (b *browser) submit(v url.Values, op string) resp {
	b.e.t.Helper()
	v = cloneValues(v)
	v.Set("op", op)
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+editorPath, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// editorMission returns a mission whose archive fight passes the loader as is, with at
// least waves waves and a first enemy drawn by a unit.
func editorMission(t *testing.T, c *cache.ServerCache, waves int, skip ...int32) (packets.MissionRecord, int32) {
	t.Helper()
	a := archive.MissionArchiverInstance()
	seen := 0
	for _, m := range c.MissionMst() {
		id := int32(m.ID)
		if id <= 10 || slices.Contains(skip, id) {
			continue
		}
		rec, ok := a.ArchivedMission(uint32(id))
		if !ok || len(rec.Stages) < waves || rec.Stages[0].BattleMonsters[0].Visuals != nil || rec.ScriptMonsters != nil {
			continue
		}
		if a.ValidateMissionOverlay(strconv.Itoa(int(id))+".json", packets.Marshal(&rec)) == "" {
			return rec, id
		}
		if seen++; seen > 600 {
			break
		}
	}
	t.Skip("no mission of the archive fits")
	return packets.MissionRecord{}, 0
}

func readRecord(t *testing.T, e *bootEnv, id int32) packets.MissionRecord {
	t.Helper()
	data, ok := e.file(overlay.MissionPath(uint32(id)))
	if !ok {
		t.Fatal("battle not written")
	}
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith([]byte(data), &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true,
		ValidateTrailingWhitespace: true}); err != nil {
		t.Fatalf("written battle unreadable: %v", err)
	}
	return rec
}

func noFight(t *testing.T, e *bootEnv, id int32, why string) {
	t.Helper()
	if _, ok := e.file(overlay.MissionPath(uint32(id))); ok {
		t.Fatalf("%s: a battle was written", why)
	}
}

// fieldError checks that the page carries the field's error, with this text.
func fieldError(t *testing.T, name string, r resp, field, want string) {
	t.Helper()
	re := regexp.MustCompile(`(?s)<p class="field-error" id="` + regexp.QuoteMeta(field) + `-err">.*?</p>`)
	got := re.FindString(r.body)
	if got == "" || !strings.Contains(html.UnescapeString(got), want) {
		t.Errorf("%s: error of %s %q, want %q\n%s", name, field, got, want, main(r.body))
	}
	if !strings.Contains(r.body, `href="#`+field+`"`) {
		t.Errorf("%s: the summary does not lead to %s", name, field)
	}
}

// TestFightEditorRoundTrip checks that each archive fight the loader accepts reads back
// through the form and is rewritten identically (fight, waves, enemies, special visuals,
// skills, resistances, action rates, capture, chests, script monsters), without form
// error.
func TestFightEditorRoundTrip(t *testing.T) {
	e := newBootEnv(t, nil)
	c := cache.Instance()
	a := archive.MissionArchiverInstance()
	mod := &module{cfg: Config{Catalog: func() *catalog.Snapshot { return e.cat }}, s: e.svc, log: quiet, now: time.Now}
	_, ais := aiNames()
	checked, visuals, script, empty, rates := 0, 0, 0, 0, 0
	widest, widestID := 0, int32(0)
	for _, row := range c.MissionMst() {
		id := int32(row.ID)
		rec, ok := a.ArchivedMission(uint32(id))
		if !ok || id <= 10 {
			continue
		}
		if f := formOfRecord(&rec); true {
			f.normalize()
			if n := f.fieldCount(); n > widest {
				widest, widestID = n, id
			}
		}
		special := false
		for _, st := range rec.Stages {
			for _, b := range st.BattleMonsters {
				special = special || b.Visuals != nil || b.ActRate != nil || (b.Skills != nil && len(*b.Skills) == 0)
			}
		}
		if checked >= 300 && !special && rec.ScriptMonsters == nil {
			continue
		}
		if a.ValidateMissionOverlay(strconv.Itoa(int(id))+".json", packets.Marshal(&rec)) != "" {
			continue
		}
		f := formOfRecord(&rec)
		f.normalize()
		got, errs, refs := mod.buildRecord(&f, id, int32(row.EnergyUse), ais)
		if len(errs) > 0 {
			t.Fatalf("mission %d: form errors on a battle the loader takes: %+v", id, errs)
		}
		if string(packets.Marshal(&got)) != string(packets.Marshal(&rec)) {
			t.Fatalf("mission %d: the form does not rewrite the battle identically\nbefore %.600s\nafter %.600s", id,
				packets.Marshal(&rec), packets.Marshal(&got))
		}
		served(&got, refs, forge.GetTuning().CaptureFloorPct)
		checked++
		for _, st := range rec.Stages {
			for _, b := range st.BattleMonsters {
				if b.Visuals != nil {
					visuals++
				}
				if b.Skills != nil && len(*b.Skills) == 0 {
					empty++
				}
				if b.ActRate != nil {
					rates++
				}
			}
		}
		if rec.ScriptMonsters != nil {
			script++
		}
	}
	t.Logf("%d battles read and rewritten identically (%d enemies with special visuals, %d with empty skills, %d with an action rate, %d battles with script monsters)",
		checked, visuals, empty, rates, script)
	if checked < 50 {
		t.Fatalf("only %d battles tried", checked)
	}
	// The largest archive fight fits in one form submission.
	t.Logf("widest battle: mission %d, %d fields (at most %d)", widestID, widest, editorFieldBudget)
	if widest > editorFieldBudget {
		t.Errorf("mission %d: %d fields, beyond %d", widestID, widest, editorFieldBudget)
	}
}

// TestFightEditorMimicFollowsWave checks that a fixed Mimic chest follows its wave when it
// moves up, moves down or when another wave is duplicated or removed; it goes with its
// wave when that wave is removed. Without data.
func TestFightEditorMimicFollowsWave(t *testing.T) {
	enemy := packets.BattleMonster{ID: 1, Name: "A", UnitID: 10011, Position: "1:1", Hp: 10, AiID: 1, ActMin: 1, ActMax: 1,
		TreasureDrops: []packets.TreasureDrop{}}
	chests := []packets.MissionMimicChest{{Stage: 2, MonsterOrder: 0, Chance: 50, Monster: enemy}}
	rec := packets.MissionRecord{ID: 99, Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{enemy}},
		{BattleMonsters: []packets.BattleMonster{enemy}}, {BattleMonsters: []packets.BattleMonster{enemy}}}, MimicChests: &chests}
	f := formOfRecord(&rec)
	f.normalize()
	stage := func() int {
		if len(*f.Kept.MimicChests) == 0 {
			return 0
		}
		return int((*f.Kept.MimicChests)[0].Stage)
	}
	for _, c := range []struct {
		op   string
		want int
	}{{"up:2", 1}, {"down:1", 2}, {"duplicate:1", 3}, {"remove:1", 2}, {"down:2", 3}, {"add", 3}, {"remove:3", 0}} {
		if _, done := f.waveOp(c.op); !done {
			t.Fatalf("%s: unknown action", c.op)
		}
		notes := f.normalize()
		if got := stage(); got != c.want {
			t.Fatalf("%s: chest on wave %d, want %d", c.op, got, c.want)
		}
		if c.want == 0 && (len(notes) != 1 || !strings.Contains(notes[0], "went with its wave")) {
			t.Fatalf("%s: %v", c.op, notes)
		}
	}
	if _, done := f.waveOp("inconnu:1"); done {
		t.Fatal("an unknown action was taken")
	}
}

// TestFightEditor tests the editor end to end on a real startup: start page, form filled
// from the archive, each group of fields changed, write, hot reload, fight served to
// MissionStart, reopening on the fight in place, identical content.
func TestFightEditor(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	c := cache.Instance()
	rec, id := editorMission(t, c, 2)
	sid := strconv.Itoa(int(id))
	page := editorPath + "?mission=" + sid

	checkPage(t, "start", b.get(editorPath), 200, "Choose the mission", "Open the editor", `data-pick="missions"`)
	checkPage(t, "unknown mission", b.get(editorPath+"?mission=424242"), 422, "424242 is not in mission_mst")
	checkPage(t, "reserved mission", b.get(editorPath+"?mission=10"), 422, "cannot be replaced")
	checkPage(t, "list of battles", b.get("/missions/battles"), 200, "Wave editor")
	checkPage(t, "record", b.get("/missions/"+sid), 200, page)

	first := rec.Stages[0].BattleMonsters[0]
	r := b.get(page)
	checkPage(t, "editor", r, 200, "Start: the archive's battle (template).", "Wave 1", "Wave 2",
		`name="v1-e1-hp" value="`+u32s(first.Hp)+`"`, `data-pick="units"`, `list="ai-list"`, "Free slot", "Kept as is",
		"Validate as a dry run", "Write")
	form := formValues(t, r.body, "editor")
	if form.Get("waves") != strconv.Itoa(len(rec.Stages)) || form.Get("mission") != sid {
		t.Fatalf("form: %v waves, mission %v", form.Get("waves"), form.Get("mission"))
	}

	// The form carries at most the counted fields (net/url rejects more than 10,000).
	est := formOfRecord(&rec)
	est.normalize()
	sent := 1 // op
	for _, vs := range form {
		sent += len(vs)
	}
	if sent > est.fieldCount() {
		t.Errorf("%d fields sent, %d counted", sent, est.fieldCount())
	}
	checkPage(t, "impossible start", b.get(page+"&start=place"), 200, "This mission has no handmade battle in place.",
		"Start: the archive's battle (template).", `id="start-from-err"`)
	checkPage(t, "empty battle", b.get(page+"&start=empty"), 200, "Start: an empty battle.", "Waves (1)", "Free slot")

	// Nothing changed: the loader takes the fight as is, and writes it identically.
	checkPage(t, "dry-run validation", b.submit(form, "check"), 200, "The server would take this change", "File created")
	noFight(t, e, id, "dry-run validation")
	if r := b.submit(form, "save"); r.code != http.StatusSeeOther || r.loc != page+"&done=battle" {
		t.Fatalf("write of the template: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	if got := readRecord(t, e, id); string(packets.Marshal(&got)) != string(packets.Marshal(&rec)) {
		t.Fatalf("the template is not written identically\n%.400s\n%.400s", packets.Marshal(&got), packets.Marshal(&rec))
	}
	r = b.get(page)
	checkPage(t, "reopened", r, 200, "Start: the handmade battle in place.")
	form = formValues(t, r.body, "editor")

	// Each group of fields.
	ai := archive.MissionArchiverInstance().AiNames()
	newAI := ai[len(ai)-1].ID
	skill := c.SkillMst()[0].ID
	item := ""
	for _, it := range c.ItemMst() {
		if it.ID > 0 {
			item = strconv.Itoa(int(it.ID))
			break
		}
	}
	for k, v := range map[string]string{
		"name": "Battle AT7a", "zel": "1234", "karma": "56", "exp": "789",
		"v1-boss": "1", "v1-first": "30",
		"v1-e1-name": "Enemy AT7a", "v1-e1-position": "150:260", "v1-e1-hp": "123456", "v1-e1-atk": "4321", "v1-e1-def": "765",
		"v1-e1-ai": u32s(newAI), "v1-e1-act-min": "1", "v1-e1-act-max": "3", "v1-e1-act-rate": "50", "v1-e1-wait": "7",
		"v1-e1-skills":     strconv.Itoa(int(skill)) + ":1",
		"v1-e1-res-poison": "10", "v1-e1-res-weak": "20", "v1-e1-res-sick": "30", "v1-e1-res-injury": "40", "v1-e1-res-curse": "50", "v1-e1-res-paralysis": "60",
		"v1-e1-passives": "1@5", "v1-e1-passives-params": "50,0@1,30",
		"v1-e1-capture-unit": u32s(first.UnitID), "v1-e1-capture-level": "3", "v1-e1-capture-rate": "25", "v1-e1-capture-authored": "1",
		"v1-e1-zel-max": "99", "v1-e1-zel-count": "2", "v1-e1-karma-max": "88", "v1-e1-karma-count": "3", "v1-e1-chest-rate": "45",
	} {
		form.Set(k, v)
	}
	// A new chest row in place of the empty row: the item, from 1 to 3.
	drop := "v1-e1-c" + strconv.Itoa(len(first.TreasureDrops)+1)
	form.Set(drop+"-type", "4")
	form.Set(drop+"-item", item)
	form.Set(drop+"-quantity", "1-3")
	form.Set(drop+"-weight", "200")
	r = b.submit(form, "check")
	checkPage(t, "changed fields", r, 200, "The server would take this change", "Served to MissionStart", "unit "+u32s(first.UnitID)+", level 3, 25%",
		"changed", "123456")
	if got := readRecord(t, e, id); got.Name != rec.Name {
		t.Fatalf("the dry-run validation wrote: %q", got.Name)
	}

	r = b.submit(form, "save")
	if r.code != http.StatusSeeOther || r.loc != page+"&done=battle" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, main(r.body))
	}
	got := readRecord(t, e, id)
	m := got.Stages[0].BattleMonsters[0]
	switch {
	case got.Name != "Battle AT7a" || got.Zel != 1234 || got.Karma != 56 || got.Exp != 789 || got.EnergyCost != rec.EnergyCost:
		t.Errorf("battle: %q %d %d %d %d", got.Name, got.Zel, got.Karma, got.Exp, got.EnergyCost)
	case !got.Stages[0].IsBoss || got.Stages[0].FirstAttackRate != 30 || len(got.Stages) != len(rec.Stages):
		t.Errorf("wave: %+v", got.Stages[0].IsBoss)
	case m.Name != "Enemy AT7a" || m.Position != "150:260" || m.Hp != 123456 || m.Atk != 4321 || m.Def != 765 || uint32(m.AiID) != newAI:
		t.Errorf("enemy: %+v", m)
	case m.ActMin != 1 || m.ActMax != 3 || m.ActRate == nil || *m.ActRate != 50 || m.Wait != 7:
		t.Errorf("actions: %d %d %v %d", m.ActMin, m.ActMax, m.ActRate, m.Wait)
	case m.Skills == nil || len(*m.Skills) != 1 || int32((*m.Skills)[0].SkillID) != int32(skill) || !(*m.Skills)[0].ShowName:
		t.Errorf("skills: %+v", m.Skills)
	case m.AilmentResists == nil || m.AilmentResists.Poison != 10 || m.AilmentResists.Paralysis != 60:
		t.Errorf("resistances: %+v", m.AilmentResists)
	case m.PassiveProcs == nil || *m.PassiveProcs != "1@5" || m.PassiveParams == nil || *m.PassiveParams != "50,0@1,30":
		t.Errorf("passives: %v %v", m.PassiveProcs, m.PassiveParams)
	case m.UnitDropID != first.UnitID || m.UnitDropLevel != 3 || m.UnitDropChance != 25 || m.AuthoredCapture == nil || !*m.AuthoredCapture:
		t.Errorf("capture: %d %d %d %v", m.UnitDropID, m.UnitDropLevel, m.UnitDropChance, m.AuthoredCapture)
	case m.ZelMaxDrop != 99 || m.ZelDropCount != 2 || m.KarmaMaxDrop != 88 || m.KarmaDropCount != 3 || m.TreasureChestChance != 45:
		t.Errorf("loot: %+v", m)
	}
	last := m.TreasureDrops[len(m.TreasureDrops)-1]
	if len(m.TreasureDrops) != len(first.TreasureDrops)+1 || last.TargetType != 4 || last.TargetID != item || last.Amount != 1 ||
		last.AmountMax == nil || *last.AmountMax != 3 || last.Weight != 200 {
		t.Errorf("chest row: %+v", last)
	}
	if vs, err := e.svc.Versions(ctx, overlay.MissionPath(uint32(id)), 10); err != nil || len(vs) != 2 {
		t.Errorf("versions: %v %d", err, len(vs))
	}

	// The game reloads the folder: the form's fight is served to MissionStart. The mission
	// is already served since the first write (the template, identical): we wait for the
	// reload of the second, that is its name, not just the fact of being served (under load,
	// the old fight stayed served for a few moments: flaky test).
	arch := archive.MissionArchiverInstance()
	deadline := time.Now().Add(15 * time.Second)
	var start packets.MissionRecord
	for {
		var ok bool
		start, ok = arch.Lookup(uint32(id))
		if arch.OverlayServes(uint32(id)) && ok && start.Name == "Battle AT7a" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the battle written by the editor is not served after 15 s: served %v, %v %q",
				arch.OverlayServes(uint32(id)), ok, start.Name)
		}
		time.Sleep(100 * time.Millisecond)
	}
	arch.RollVariants(&start)
	arch.ApplyCaptureFloor(&start, forge.GetTuning().CaptureFloorPct)
	var monsters []packets.MonsterMst
	var ais []packets.AIMst
	var groups []packets.BattleGroupMst
	var num packets.MissionNumInfo
	if !arch.PopulatePacketMonsterMst(&start, &monsters) || !arch.PopulatePacketAIMst(&start, &ais) ||
		!arch.PopulatePacketBattleGroupMst(&start, &groups) || !arch.PopulatePacketMissionNumInfo(&start, &num) {
		t.Fatal("MissionStart does not build its blocks")
	}
	found := false
	for _, row := range monsters {
		if uint32(row.MonsterID) == uint32(m.ID) && row.Hp == 123456 && row.Atk == 4321 && row.Def == 765 && uint32(row.AiID) == newAI {
			found = true
		}
	}
	hasAI := false
	for _, row := range ais {
		hasAI = hasAI || uint32(row.AiID) == newAI
	}
	if !found || !hasAI || len(groups) != len(rec.Stages) {
		t.Errorf("MissionStart: enemy %v, AI %v, %d wave(s)", found, hasAI, len(groups))
	}

	// Reopened: the fight in place, its fingerprint; sent back as is, nothing changes.
	r = b.get(page + "&done=battle")
	checkPage(t, "reopening", r, 200, "Start: the handmade battle in place.", "replaces the handmade battle in place",
		`value="Enemy AT7a"`, "Battle written to the overlay")
	form = formValues(t, r.body, "editor")
	if want, _ := e.file(overlay.MissionPath(uint32(id))); form.Get("base") != overlay.SHA([]byte(want)) {
		t.Fatal("the form does not carry the digest of the battle in place")
	}
	if r := b.submit(form, "save"); r.code != http.StatusSeeOther || r.loc != page+"&done=unchanged" {
		t.Fatalf("identical content: %d %s\n%s", r.code, r.loc, main(r.body))
	}

	// Starting from another mission: its waves, the name and energy of the targeted mission.
	other, otherID := editorMission(t, c, 1, id)
	r = b.get(page + "&start=mission&from=" + strconv.Itoa(int(otherID)))
	ms, _ := e.cat.Mission(id)
	checkPage(t, "other mission", r, 200, "Start: the")
	form = formValues(t, r.body, "editor")
	if form.Get("energy") != strconv.Itoa(int(ms.Energy)) || form.Get("waves") != strconv.Itoa(len(other.Stages)) {
		t.Errorf("other mission: energy %s, %s wave(s)", form.Get("energy"), form.Get("waves"))
	}
	if form.Get("name") != ms.Name {
		t.Errorf("other mission: name %q instead of %q", form.Get("name"), ms.Name)
	}
	checkPage(t, "unknown other mission", b.get(page+"&start=mission&from=424242"), 200, "424242 has no battle", "start-from-err")
}

// TestFightEditorWaves checks adding, duplicating, moving up, moving down and removing
// waves without writing anything; an empty wave is rejected next to it; the written order
// is the form's.
func TestFightEditorWaves(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	rec, id := editorMission(t, cache.Instance(), 2)
	page := editorPath + "?mission=" + strconv.Itoa(int(id))
	form := formValues(t, b.get(page).body, "editor")
	n := len(rec.Stages)
	firstOf := func(r resp, w int) string {
		return formValues(t, r.body, "editor").Get("v" + strconv.Itoa(w) + "-e1-name")
	}
	name1, name2 := rec.Stages[0].BattleMonsters[0].Name, rec.Stages[1].BattleMonsters[0].Name
	// The enemy names tell the waves apart.
	form.Set("v1-e1-name", name1+" (1)")
	form.Set("v2-e1-name", name2+" (2)")

	r := b.submit(form, "up:2")
	checkPage(t, "move up", r, 200, "Wave 2 moved up: it is now wave 1.")
	if firstOf(r, 1) != name2+" (2)" || firstOf(r, 2) != name1+" (1)" {
		t.Fatalf("move up: %q %q", firstOf(r, 1), firstOf(r, 2))
	}
	r = b.submit(formValues(t, r.body, "editor"), "down:1")
	checkPage(t, "move down", r, 200, "Wave 1 moved down")
	if firstOf(r, 1) != name1+" (1)" || firstOf(r, 2) != name2+" (2)" {
		t.Fatalf("move down: %q %q", firstOf(r, 1), firstOf(r, 2))
	}
	r = b.submit(formValues(t, r.body, "editor"), "duplicate:1")
	checkPage(t, "duplicate", r, 200, "Wave 1 duplicated: the copy is wave 2.", "Waves ("+strconv.Itoa(n+1)+")")
	if firstOf(r, 2) != name1+" (1)" || firstOf(r, 3) != name2+" (2)" {
		t.Fatalf("duplicate: %q %q", firstOf(r, 2), firstOf(r, 3))
	}
	r = b.submit(formValues(t, r.body, "editor"), "remove:1")
	checkPage(t, "remove", r, 200, "Wave 1 removed", "Waves ("+strconv.Itoa(n)+")")
	r = b.submit(formValues(t, r.body, "editor"), "add")
	checkPage(t, "add", r, 200, "Wave "+strconv.Itoa(n+1)+" added", "Waves ("+strconv.Itoa(n+1)+")")
	noFight(t, e, id, "actions on the waves")

	// The added wave is empty: rejected next to it, nothing written.
	added := formValues(t, r.body, "editor")
	r = b.submit(added, "save")
	checkPage(t, "empty wave", r, 422, "Nothing was written")
	fieldError(t, "empty wave", r, "v"+strconv.Itoa(n+1), "has no enemy")
	noFight(t, e, id, "empty wave")

	// Removed, then the first moves up: the written order is the form's.
	r = b.submit(added, "remove:"+strconv.Itoa(n+1))
	r = b.submit(formValues(t, r.body, "editor"), "up:2")
	if r = b.submit(formValues(t, r.body, "editor"), "save"); r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, main(r.body))
	}
	// After the original wave 1 is removed, its copy is wave 1; "up:2" puts it after
	// the original wave 2.
	got := readRecord(t, e, id)
	if len(got.Stages) != n || got.Stages[0].BattleMonsters[0].Name != name2+" (2)" || got.Stages[1].BattleMonsters[0].Name != name1+" (1)" {
		t.Fatalf("written order: %d wave(s), %q then %q", len(got.Stages), got.Stages[0].BattleMonsters[0].Name, got.Stages[1].BattleMonsters[0].Name)
	}
	// Add up to 30, then more.
	form = formValues(t, b.get(page).body, "editor")
	for i := len(got.Stages); i < editorMaxWaves; i++ {
		r = b.submit(form, "add")
		form = formValues(t, r.body, "editor")
	}
	if form.Get("waves") != "30" {
		t.Fatalf("%s waves after the additions", form.Get("waves"))
	}
	checkPage(t, "30 waves", b.submit(form, "add"), 200, "30 waves at most")
}

// TestFightEditorRefusals checks the field rejections and the loader's, next to the
// targeted field, without writing; E24 (captured unit unknown to the client) and E41 (loot
// item unknown to the client); conflict; viewer.
func TestFightEditorRefusals(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	c := cache.Instance()
	rec, id := editorMission(t, c, 1)
	page := editorPath + "?mission=" + strconv.Itoa(int(id))
	base := formValues(t, b.get(page).body, "editor")
	unit := u32s(rec.Stages[0].BattleMonsters[0].UnitID)
	try := func(name string, set map[string]string, field, want string) resp {
		t.Helper()
		form := cloneValues(base)
		for k, v := range set {
			form.Set(k, v)
		}
		r := b.submit(form, "save")
		checkPage(t, name, r, 422, "Nothing was written")
		fieldError(t, name, r, field, want)
		noFight(t, e, id, name)
		return r
	}
	// The fields.
	try("PV", map[string]string{"v1-e1-hp": "0"}, "v1-e1-hp", "The HP are a whole number from 1")
	try("energy", map[string]string{"energy": "999"}, "energy", "The energy is that of mission_mst")
	try("position", map[string]string{"v1-e1-position": "top"}, "v1-e1-position", `"x:y"`)
	try("actions", map[string]string{"v1-e1-act-min": "3", "v1-e1-act-max": "1"}, "v1-e1-act-min", "does not exceed the maximum")
	try("AI", map[string]string{"v1-e1-ai": "4000000000"}, "v1-e1-ai", "AI")
	try("unit", map[string]string{"v1-e1-unit": "999999999"}, "v1-e1-unit", "is not in the unit archive")
	try("skills", map[string]string{"v1-e1-skills": "abc"}, "v1-e1-skills", "ids of skill_mst")
	try("resistances", map[string]string{"v1-e1-res-poison": "10", "v1-e1-res-weak": "", "v1-e1-res-sick": "", "v1-e1-res-injury": "",
		"v1-e1-res-curse": "", "v1-e1-res-paralysis": ""}, "v1-e1-res-poison", "all filled in or all empty")
	try("capture without a unit", map[string]string{"v1-e1-capture-unit": "", "v1-e1-capture-rate": "20"}, "v1-e1-capture-unit", "without a captured unit")
	try("first attack", map[string]string{"v1-first": "101"}, "v1-first", "from 0 to 100")
	try("chest", map[string]string{"v1-e1-c1-type": "4", "v1-e1-c1-item": "", "v1-e1-c1-quantity": "0", "v1-e1-c1-weight": "5000"},
		"v1-e1-c1-quantity", "The amount is a whole number")
	// The loader's rejections, in English, on their field.
	r := try("passives", map[string]string{"v1-e1-passives": "1@5", "v1-e1-passives-params": "50"}, "v1-e1-passives", "2 passive ids but 1 param groups")
	if !strings.Contains(r.body, `The server would reject this battle: <span lang="en">`) {
		t.Error("the loader's rejection is not marked as English")
	}
	try("item outside item_mst", map[string]string{"v1-e1-c1-type": "4", "v1-e1-c1-item": "987654321", "v1-e1-c1-quantity": "1", "v1-e1-c1-weight": "10"},
		"v1-e1-c1-item", `treasure item "987654321" is not in item_mst`)
	try("skill outside skill_mst", map[string]string{"v1-e1-skills": "4000000000"}, "v1-e1-skills", "dry run: battle_skills")

	// E24: the captured unit the client does not know; the enemy's unit too.
	prev := editorLacksUnit
	editorLacksUnit = func(u uint32) bool { return u32s(u) == unit }
	try("E24 capture", map[string]string{"v1-e1-capture-unit": unit, "v1-e1-capture-level": "1", "v1-e1-capture-rate": "10"},
		"v1-e1-capture-unit", "unknown to the client: giving it would crash its game (fix E24)")
	try("E24 enemy", map[string]string{}, "v1-e1-unit", "fix E24")
	editorLacksUnit = prev
	// E41: the loot item the client does not know.
	restore := forge.SetClientItemsForTest("20000")
	try("E41", map[string]string{"v1-e1-c1-type": "4", "v1-e1-c1-item": "30000", "v1-e1-c1-quantity": "1", "v1-e1-c1-weight": "10"},
		"v1-e1-c1-item", "Item 30000 unknown to the client")
	restore()

	// Conflict: the file has changed since the editor was opened.
	other := rec
	other.Name = "Written alongside"
	other.EnergyCost = packets.U32Int(mustMission(t, e, id).Energy)
	if _, _, err := e.svc.Write(ctx, overlay.Actor{Login: "test"}, overlay.OriginAdmin, "test", []overlay.Change{{
		Path: overlay.MissionPath(uint32(id)), Content: packets.Marshal(&other)}}); err != nil {
		t.Fatal(err)
	}
	form := cloneValues(base)
	form.Set("name", "Written by the editor")
	checkPage(t, "conflict", b.submit(form, "save"), 409, "Conflict")
	if got := readRecord(t, e, id); got.Name != "Written alongside" {
		t.Fatalf("the conflict wrote: %q", got.Name)
	}

	// A fight too large for one form submission sends the user to the JSON.
	wide := rec
	wide.Name = "Too wide"
	enemy := rec.Stages[0].BattleMonsters[0]
	enemy.TreasureDrops = nil
	for i := 0; i < 10; i++ {
		enemy.TreasureDrops = append(enemy.TreasureDrops, packets.TreasureDrop{TargetType: 1, Weight: 1, Amount: 1})
	}
	wide.Stages = nil
	for w := 0; w < editorMaxWaves; w++ {
		wide.Stages = append(wide.Stages, packets.MissionStage{BattleMonsters: []packets.BattleMonster{enemy, enemy, enemy, enemy, enemy, enemy}})
	}
	if err := os.WriteFile(filepath.Join(e.root, filepath.FromSlash(overlay.MissionPath(uint32(id)))), packets.Marshal(&wide), 0o644); err != nil {
		t.Fatal(err)
	}
	r = b.get(page)
	checkPage(t, "too wide", r, 200, "This battle would need", "JSON upload")
	if strings.Contains(r.body, `id="editor"`) {
		t.Error("the form is shown for a battle too wide")
	}

	// A viewer reads, does not write.
	viewer := e.viewer()
	r = viewer.get(page)
	checkPage(t, "viewer", r, 200, "Read-only")
	checkPage(t, "a rule, for a viewer", viewer.get("/missions/rules/window"), 200, "Read-only", `<fieldset class="gt-plain" disabled>`)
	if strings.Contains(r.body, `value="save"`) || strings.Contains(r.body, `value="up:`) {
		t.Error("the viewer sees the write buttons")
	}
	if r := viewer.submit(base, "save"); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}
}

// TestFightEditorSpecialVisuals checks that an enemy with special visuals (unobtainable
// boss) keeps them from one submission to the next; switched back to an archive unit, it
// requires one.
func TestFightEditorSpecialVisuals(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	a := archive.MissionArchiverInstance()
	var id int32
	wave, slot := 0, 0
	for _, row := range cache.Instance().MissionMst() {
		mid := int32(row.ID)
		rec, ok := a.ArchivedMission(uint32(mid))
		if !ok || mid <= 10 || a.ValidateMissionOverlay(strconv.Itoa(int(mid))+".json", packets.Marshal(&rec)) != "" {
			continue
		}
		for s, st := range rec.Stages {
			for i, m := range st.BattleMonsters {
				if m.Visuals != nil && id == 0 {
					id, wave, slot = mid, s+1, i+1
				}
			}
		}
		if id != 0 {
			break
		}
	}
	if id == 0 {
		t.Skip("no battle of the archive has an enemy with special visuals")
	}
	p := "v" + strconv.Itoa(wave) + "-e" + strconv.Itoa(slot)
	r := b.get(editorPath + "?mission=" + strconv.Itoa(int(id)))
	checkPage(t, "visuals", r, 200, "Special visuals", `name="`+p+`-extra"`, "Visuals kept")
	form := formValues(t, r.body, "editor")
	if form.Get(p+"-look") != "visuals" || !strings.Contains(form.Get(p+"-extra"), "img_a") {
		t.Fatalf("visuals: %q %q", form.Get(p+"-look"), form.Get(p+"-extra"))
	}
	checkPage(t, "visuals kept", b.submit(form, "check"), 200, "The server would take this change")
	form.Set(p+"-look", "unit")
	r = b.submit(form, "check")
	checkPage(t, "unit required", r, 422, "Nothing was written")
	fieldError(t, "unit required", r, p+"-unit", "The unit is the id of a unit of the archive")
}
