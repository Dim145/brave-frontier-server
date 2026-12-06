package social

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/gme/guildraid"
)

// researchContent returns small data: a guild skill with three levels, two donations of
// each per window, two guardian groups of which one is given at the start.
func researchContent() *guildraid.Content {
	c := &guildraid.Content{Format: 1}
	for _, k := range []string{guildraid.KindGuildSkill, guildraid.KindActiveSkill, guildraid.KindGuardianSummon} {
		c.Research.Windows = append(c.Research.Windows, guildraid.Window{Kind: k, StartHour: 0, Hours: 4,
			ZelLimit: 30000, KarmaLimit: 10000, GemCost: 3, ZelPerCont: 15000, KarmaPerCont: 5000, GemPerCont: 1})
	}
	c.Research.Rates = guildraid.Rates{ZelPerCP: 3000, KarmaPerCP: 1000, CPPerToken: 1, GemPerCP: 75,
		GuardianSummonZel: 15000, GuardianSummonKar: 5000, BaseGuardianLimit: 2}
	c.Research.MemberSkills = []guildraid.MemberSkill{
		{ID: 1, Level: 1, GuildLevel: 1, Zel: 15000, Karma: 5000, ProcessID: 1, ProcessParam: "10"},
		{ID: 1, Level: 2, GuildLevel: 1, Zel: 30000, Karma: 10000, ProcessID: 1, ProcessParam: "20"},
	}
	c.Research.StartingGuardians = []int32{80101}
	for _, g := range []int32{80101, 80201} {
		c.Guardians.Groups = append(c.Guardians.Groups, guildraid.GuardianGroup{ID: g, FusionType: 1, MaxLevel: 1})
		c.Guardians.Stats = append(c.Guardians.Stats, guildraid.Stat{Group: g, Level: 1, HP: 1000, Atk: 10, Def: 5, Rec: 3})
		c.Guardians.Parts = append(c.Guardians.Parts, guildraid.Part{ID: 8900000 + g%1000*100 + 1, Group: g, Main: true,
			ImgAnime: "guardian_8910101", SkillSlots: "1:L,2:M,3:H", ResistGroup: 1, PassiveSkills: "5001", Position: "160:300"})
	}
	c.Guardians.PartLevels = []guildraid.PartLevel{{ID: 101, ResistGroup: 1, Level: 1, BadStateResists: "0:0:0:0:0:0",
		DebuffResist: "0", DamageResist: "0"}}
	c.Guardians.Passives = []guildraid.Passive{{ID: 5001, Group: 5001, Level: 1, ProcessID: "1", ProcessParam: "10,0,0,0,0"}}
	return c
}

func contribBody(p player, group string) string {
	return p.body(`"ac38ao1b":[{` + group + `}]`)
}

// TestGuildResearch checks: mode disabled, the empty body of the C++ server; on, the tables
// and the state; the donations, their limit, the level-up, the summon and the reset of the
// donations.
func TestGuildResearch(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	useZone(t, time.UTC)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "GA", 10, "41")
	b := insertPlayer(t, d, "GB", 10, "42")
	exec(t, d, "UPDATE user_info SET zel = 1000000, karma = 1000000, gems = 10 WHERE id = 'GA';")
	success(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"Labo","qp37xTDh":"","dDKCN293":"1"}]`))
	exec(t, d, "UPDATE user_info SET zel = 1000000, karma = 1000000 WHERE id = 'GA';")
	t.Cleanup(func() { guildraid.SetEnabled(false); guildraid.SetContent(nil) })

	guildraid.SetEnabled(false)
	guildraid.SetContent(researchContent())
	if got := success(t, GuildResearchInfo, a.body("")); got != "{}" {
		t.Fatalf("disabled mode: %s", got)
	}
	guildraid.SetEnabled(true)
	refused(t, GuildResearchInfo, b.body(""), "You are no longer in a guild.", false, true)

	got := decode(t, success(t, GuildResearchInfo, a.body("")))
	if ms := list(got, guildraid.GroupMemberSkillMst); len(ms) != 2 || ms[1]["Najhr8m6"] != "30000" {
		t.Errorf("skill table = %v", ms)
	}
	if gs := list(got, guildraid.GroupGuardianGroupInfo); len(gs) != 1 || gs[0]["3Da8bm3b"] != "80101" {
		t.Errorf("starting guardians = %v", gs)
	}
	if ps := list(got, guildraid.GroupGuardianPartInfo); len(ps) != 1 || ps[0]["e7DK0FQT"] != "1000" || ps[0]["6c3vHQJY"] != "1:L,2:M,3:H" {
		t.Errorf("parts = %v", ps)
	}
	if rs := list(got, guildraid.GroupResourceMst); len(rs) != 6 || rs[0]["ZwstRU92"] != "unit_sam/guardian_8910101/guardian_8910101.sam" {
		t.Errorf("animation files = %v", rs)
	}
	if r := list(got, guildraid.GroupRestriction); len(r) != 3 || r[0]["idRYSXQR"] != "0" || r[0]["fE2d6ivS"] == "" {
		t.Errorf("windows = %v", r)
	}

	// A zel donation: 15,000 zel taken, 5 tokens, 5 points, counted in the window.
	zel := `"ibY38bDn":"1","1ZF3zLrC":1,"jHwRSRfL":0,"h6UL9A1B":"GUILD_SKILL"`
	got = decode(t, success(t, GuildUpgradeCont, contribBody(a, zel)))
	if s := list(got, guildraid.GroupMemberSkill); len(s) != 1 || s[0]["Najhr8m6"] != "15000" || s[0]["3NbeC8AB"] != "1" {
		t.Errorf("skill after a donation = %v", s)
	}
	if r := list(got, guildraid.GroupRestriction); r[0]["h6UL9A1B"] != "GUILD_SKILL" || r[0]["idRYSXQR"] != "15000" {
		t.Errorf("window after a donation = %v", r)
	}
	row := exec(t, d, "SELECT zel, guild_tokens FROM user_info WHERE id = 'GA';").Front()
	if row.Int64("zel") != 985000 || row.Int64("guild_tokens") != 5 {
		t.Errorf("zel %d, tokens %d", row.Int64("zel"), row.Int64("guild_tokens"))
	}
	if m := list(got, guildraid.GroupGuildMembers); len(m) != 1 || m[0]["9SVsdnwl"] != "5" || m[0]["23b6d2ia"] != "5" {
		t.Errorf("members = %v", m)
	}

	// The zel of level 1 is gathered: a second zel donation is rejected; karma moves up the
	// level.
	refused(t, GuildUpgradeCont, contribBody(a, zel), "This research needs no more of that resource.", true, false)
	karma := `"ibY38bDn":"1","1ZF3zLrC":2,"jHwRSRfL":0,"h6UL9A1B":"GUILD_SKILL"`
	got = decode(t, success(t, GuildUpgradeCont, contribBody(a, karma)))
	if s := list(got, guildraid.GroupMemberSkill); s[0]["3NbeC8AB"] != "2" || s[0]["Najhr8m6"] != "0" {
		t.Errorf("skill after the level = %v", s)
	}
	success(t, GuildUpgradeCont, contribBody(a, zel))
	refused(t, GuildUpgradeCont, contribBody(a, zel), "You have reached the contribution limit. It resets soon.", true, false)

	// Resetting the donations costs 3 gems.
	got = decode(t, success(t, GuildUpgrade, contribBody(a, `"h6UL9A1B":"GUILD_SKILL"`)))
	if r := list(got, guildraid.GroupRestriction); r[0]["idRYSXQR"] != "0" {
		t.Errorf("window after the reset = %v", r)
	}
	if g := exec(t, d, "SELECT gems FROM user_info WHERE id = 'GA';").Front().Int64("gems"); g != 7 {
		t.Errorf("gems = %d", g)
	}

	// The summon: 15,000 zel and 5,000 karma give the second guardian (Snowbinder); the guild
	// is then at the cap.
	sz := `"1ZF3zLrC":1,"jHwRSRfL":0,"h6UL9A1B":"GUARDIAN_SUMMON"`
	sk := `"1ZF3zLrC":2,"jHwRSRfL":0,"h6UL9A1B":"GUARDIAN_SUMMON"`
	success(t, GuildGuardianSummonContribute, contribBody(a, sz))
	got = decode(t, success(t, GuildGuardianSummonContribute, contribBody(a, sk)))
	if gs := list(got, guildraid.GroupGuardianGroupInfo); len(gs) != 2 || gs[1]["3Da8bm3b"] != "80201" {
		t.Errorf("guardians after the summon = %v", gs)
	}
	refused(t, GuildGuardianSummonContribute, contribBody(a, sz), "Your Guild already has the maximum number of Guardians.", true, false)
}

// TestGuildResearchWindow checks that the donation windows follow the server time.
func TestGuildResearchWindow(t *testing.T) {
	useZone(t, time.UTC)
	w := guildraid.Window{StartHour: 2, Hours: 4}
	at := time.Date(2026, 11, 21, 13, 30, 0, 0, time.UTC).Unix()
	s, e := guildraid.WindowBounds(at, w)
	if time.Unix(s, 0).UTC().Hour() != 10 || e-s != 4*3600 {
		t.Errorf("window at 13:30: %v – %v", time.Unix(s, 0).UTC(), time.Unix(e, 0).UTC())
	}
	at = time.Date(2026, 11, 21, 1, 0, 0, 0, time.UTC).Unix()
	if s, _ = guildraid.WindowBounds(at, w); time.Unix(s, 0).UTC() != time.Date(2026, 11, 20, 22, 0, 0, 0, time.UTC) {
		t.Errorf("window at 1:00: %v", time.Unix(s, 0).UTC())
	}
}

// TestGuildRaidContentFile checks that the file made by scripts/raids/content.py (data/,
// outside git) is accepted; wrong files are rejected.
func TestGuildRaidContentFile(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "data", "game", "couches", "raids-guilde-2026-11-21", "server", "guild_raid.json")
	if b, err := os.ReadFile(path); err == nil {
		c, err := guildraid.ParseContent(b)
		if err != nil {
			t.Fatalf("guild_raid.json rejected: %v", err)
		}
		if len(c.Research.MemberSkills) != 80 || len(c.Guardians.Groups) != 18 || len(c.Raid.Actions) != 12 ||
			len(c.Raid.OutpostMissions) != 12 || len(c.Raid.OutpostBuffs) != 18 || len(c.Raid.RoundRewards) != 4 {
			t.Errorf("%d skill levels, %d groups, %d actions", len(c.Research.MemberSkills),
				len(c.Guardians.Groups), len(c.Raid.Actions))
		}
	}
	for name, body := range map[string]string{
		"format":     `{"format":2}`,
		"key":        `{"format":1,"unknown":1}`,
		"windows":    `{"format":1}`,
		"truncated":  `{"format":1,"research":`,
		"wrong type": `{"format":1,"research":{"windows":"x"}}`,
		"null group": `{"format":"1"}`,
	} {
		if _, err := guildraid.ParseContent([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := researchContent()
	c.Research.StartingGuardians = []int32{99999}
	b, _ := json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("unknown starting guardian accepted")
	}
	c = researchContent()
	c.Guardians.Passives = nil
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("part passive without a row at the guardian's level accepted")
	}
	c = researchContent()
	c.Guardians.Passives[0].ProcessParam = ""
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("passive without parameters accepted")
	}
	c = researchContent()
	c.Guardians.Parts[0].Position = "0,0"
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("part position \"0,0\" accepted")
	}
	c = researchContent()
	c.Guardians.PartLevels[0].BadStateResists = "0"
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("incomplete status ailment resistances accepted")
	}
	c = researchContent()
	c.Guardians.PartLevels = nil
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("part without a level row accepted")
	}
	c = researchContent()
	c.Raid.Difficulties = []guildraid.Difficulty{{ID: 1, OutpostHP: "1", OutpostAtk: "1", OutpostDef: "1",
		OutpostRec: "1", BossHP: "1", BossAtk: "1", BossDef: "1", BossRec: "1"}}
	for name, a := range map[string]guildraid.Action{
		"unknown name":       {ID: 1, Difficulty: 1, Name: "WALK", Cost: 1},
		"missing difficulty": {ID: 1, Difficulty: 2, Name: guildraid.ActionMove, Cost: 1},
		"negative cost":      {ID: 1, Difficulty: 1, Name: guildraid.ActionMove, Cost: -1},
	} {
		c.Raid.Actions = []guildraid.Action{a}
		b, _ := json.Marshal(c)
		if _, err := guildraid.ParseContent(b); err == nil {
			t.Errorf("action (%s) accepted", name)
		}
	}
	c.Raid.Actions = []guildraid.Action{{ID: 1, Difficulty: 1, Name: guildraid.ActionMove, Cost: 1},
		{ID: 2, Difficulty: 1, Name: guildraid.ActionMove, Cost: 2}}
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("action given twice for one difficulty accepted")
	}
	c.Raid.Actions = c.Raid.Actions[:1]
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err != nil {
		t.Errorf("valid action rejected: %v", err)
	}
	for name, o := range map[string]guildraid.OutpostMission{
		"missing difficulty": {Difficulty: 2, Mission: 10},
		"without a mission":  {Difficulty: 1},
	} {
		c.Raid.OutpostMissions = []guildraid.OutpostMission{o}
		b, _ = json.Marshal(c)
		if _, err := guildraid.ParseContent(b); err == nil {
			t.Errorf("outpost mission (%s) accepted", name)
		}
	}
	for name, bf := range map[string]guildraid.OutpostBuff{
		"kind":  {ID: 1, Kind: "BOSS", PosProcess: "1", PosParam: "0", NegProcess: "1", NegParam: "0", DefaultProcess: "1", DefaultParam: "0", Icons: "0@0@0"},
		"icons": {ID: 1, Kind: "PLAYER", PosProcess: "1", PosParam: "0", NegProcess: "1", NegParam: "0", DefaultProcess: "1", DefaultParam: "0", Icons: "0@0"},
		"empty": {ID: 1, Kind: "PLAYER", PosProcess: "1", PosParam: "0", NegProcess: "1", NegParam: "0", DefaultProcess: "1", Icons: "0@0@0"},
	} {
		c.Raid.OutpostBuffs = []guildraid.OutpostBuff{bf}
		b, _ = json.Marshal(c)
		if _, err := guildraid.ParseContent(b); err == nil {
			t.Errorf("outpost buff (%s) accepted", name)
		}
	}
	c.Raid.OutpostBuffs = nil
	c.Raid.OutpostMissions = []guildraid.OutpostMission{{Difficulty: 1, Mission: 10}, {Difficulty: 1, Mission: 11}}
	b, _ = json.Marshal(c)
	if got, err := guildraid.ParseContent(b); err != nil {
		t.Errorf("valid outpost missions rejected: %v", err)
	} else if m0, _ := got.OutpostMissionFor(1, 0); m0 != 10 {
		t.Errorf("draw 0 = %d", m0)
	} else if m1, ok := got.OutpostMissionFor(1, 1); !ok || m1 != 11 {
		t.Errorf("draw 1 = %d, %v", m1, ok)
	}
	c.Raid.OutpostMissions = []guildraid.OutpostMission{{Difficulty: 1, Mission: 10}, {Difficulty: 1, Mission: 10}}
	b, _ = json.Marshal(c)
	if _, err := guildraid.ParseContent(b); err == nil {
		t.Error("duplicate outpost mission accepted")
	}
}
