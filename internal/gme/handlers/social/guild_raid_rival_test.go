package social

import (
	"strconv"
	"testing"

	"bfserver/internal/gme/guildraid"
)

// TestGuildRaidRival checks that two guilds of the same match face each other (batch R9): the
// opposing boss is the one of the other room, an outpost taken by one is defended against the
// other by its outpost guardian, then taken back; the header and the results carry the
// opponent. A GhostOnly season brings the phantom back.
func TestGuildRaidRival(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	patched := "Pixel_android16" + guildraid.ClientSignal
	type side struct {
		id   string
		p    player
		body func(string) string
		room string
	}
	newSide := func(id, guild, fid string) *side {
		p := insertPlayer(t, d, id, 10, fid)
		exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = '"+id+"';")
		success(t, GuildCreate, p.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"`+guild+`","qp37xTDh":"","dDKCN293":"1"}]`))
		return &side{id: id, p: p, body: func(groups string) string {
			s := `{"IKqx1Cn9":[{"h7eY3sAK":"` + id + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `","iN7buP0j":"` + patched + `"}]`
			if groups != "" {
				s += "," + groups
			}
			return s + "}"
		}}
	}
	a, b := newSide("RA", "Alpha", "61"), newSide("RB", "Beta", "62")

	c := researchContent()
	c.Raid.Difficulties = []guildraid.Difficulty{{ID: 1, SquadCost: 70, OutpostHP: "1", OutpostAtk: "1", OutpostDef: "1",
		OutpostRec: "1", BossHP: "1", BossAtk: "1", BossDef: "1", BossRec: "1"}}
	m := guildraid.Map{ID: 801, Name: "Carte", Images: "t.jpg:0:0", WholeStart: "0:0", WholeEnd: "2560:2880",
		DisplayStart: "0:0", DisplayEnd: "2560:2880"}
	m.Points = append(m.Points, guildraid.Point{ID: 1, Type: "CAMP"})
	for id := int32(3); id <= 12; id++ {
		m.Points = append(m.Points, guildraid.Point{ID: id, Type: "NORMAL"})
	}
	c.Raid.Maps = []guildraid.Map{m}
	c.Research.StartingGuardians = []int32{80101, 80201}
	guildraid.SetContent(c)
	guildraid.SetEnabled(true)
	t.Cleanup(func() { guildraid.SetEnabled(false); guildraid.SetContent(nil) })
	season := guildraid.Season{ID: 1, MapID: 801, ResultEnd: now + 400000, End: now + 500000,
		Rounds: []guildraid.RoundTimes{{Round: 1, Match: 1, PrepStart: now - 3600, PrepEnd: now + 3600,
			BattleStart: now + 4000, BattleEnd: now + 40000, ConsolidationEnd: now + 41000}}}
	if err := guildraid.SaveSeason(ctx, d, season); err != nil {
		t.Fatal(err)
	}

	// Preparation: one room per guild, Alpha with a boss, Beta with a boss and an outpost
	// guardian.
	for _, s := range []*side{a, b} {
		got := decode(t, success(t, GuildRaidRoomCreate, s.body(`"b9Dq1xzi":[{"978aBi2C":1}]`)))
		s.room = list(got, guildraid.GroupRoomList)[0]["8VYd6xSX"].(string)
	}
	guardians := func(s *side) []string {
		rows := exec(t, d, "SELECT g.id FROM guild_guardians g JOIN user_guild_members m ON m.guild_id = g.guild_id"+
			" WHERE m.member_id = '"+s.id+"' ORDER BY g.id;")
		var out []string
		for _, r := range rows.Rows() {
			out = append(out, strconv.FormatInt(r.Int64("id"), 10))
		}
		return out
	}
	setup := func(s *side, guardian, kind string) {
		success(t, GuildRaidGuardSetup, s.body(`"71ocHdQe":[{"vn83gRn8":`+guardian+`,"fOwC6mI9":0,"8VYd6xSX":`+s.room+`,"938AbXie":"`+kind+`","6c3vHQJY":""}]`))
	}
	ga, gb := guardians(a), guardians(b)
	setup(a, ga[0], "BOSS")
	setup(b, gb[0], "BOSS")
	setup(b, gb[1], "MINI")

	// Battle: Alpha's opposing boss is the one of Beta's room; its guardians are sent.
	freezeClock(t, now+5000)
	rivalBoss := strconv.FormatInt(1_000_000_000+mustInt(t, b.room), 10)
	got := decode(t, success(t, GuildRaidRoomBattleStart, a.body("")))
	var bossPoint string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "BOSS" {
			bossPoint = p["me7eDiXs"].(string)
			if p["8VYd6xSX"] != b.room || p["8b6adw7h"] != rivalBoss {
				t.Errorf("rival boss on Alpha's map = %v", p)
			}
		}
	}
	if bossPoint == "" {
		t.Fatal("no rival boss")
	}
	rivalParts := 0
	for _, p := range list(got, guildraid.GroupRoomGuardPart) {
		if p["fOwC6mI9"] != nil && p["BoXxssPt"] != nil {
			rivalParts++
		}
	}
	if rivalParts < 3 {
		t.Errorf("guardian parts (both rooms) = %d", rivalParts)
	}

	// Beta takes a neutral outpost; on Alpha's side, it belongs to Beta, defended, recharging.
	var outpost string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] == "0" {
			outpost = p["me7eDiXs"].(string)
		}
	}
	success(t, GuildRaidMissionBattleStart, b.body(`"d8ba61xy":[{"SP29fLtH":"","me7eDiXs":`+outpost+`}]`))
	success(t, GuildRaidMissionBattleEnd, b.body(`"i8b6S17j":[{"M4NAYyc6":"1"}],"d8ba61xy":[{"SP29fLtH":"","me7eDiXs":`+outpost+`}]`))
	got = decode(t, success(t, GuildRaidOutpostRelocate, a.body(`"yb8a1k6j":[{"1ZF3zLrC":"OUTPOST"}]`)))
	var defender string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["me7eDiXs"] == outpost {
			defender = p["8b6adw7h"].(string)
			if p["8VYd6xSX"] != b.room || defender == "0" || p["3a8dk19i"] != "900" {
				t.Errorf("Beta's outpost at Alpha = %v", p)
			}
		}
	}
	found := false
	for _, g := range list(got, guildraid.GroupBattleGuardian) {
		if g["8b6adw7h"] == defender && g["938AbXie"] == "MINI" && g["8VYd6xSX"] == b.room {
			found = true
		}
	}
	if !found {
		t.Errorf("defender %s missing: %v", defender, list(got, guildraid.GroupBattleGuardian))
	}
	if r := list(decode(t, success(t, GuildRaidInfo, raidBody(a.p, patched))), guildraid.GroupRoundInfo); len(r) != 1 || r[0]["qXCIfZIk"] != "200" {
		t.Errorf("rival score in Alpha's clock = %v", r)
	}

	// Alpha takes the outpost back against its defender (after the recharge).
	freezeClock(t, now+5000+901)
	success(t, GuildRaidMissionBattleStart, a.body(`"d8ba61xy":[{"SP29fLtH":"`+defender+`","me7eDiXs":`+outpost+`}]`))
	got = decode(t, success(t, GuildRaidMissionBattleEnd, a.body(`"i8b6S17j":[{"M4NAYyc6":"1"}],"d8ba61xy":[{"SP29fLtH":"`+defender+`","me7eDiXs":`+outpost+`}]`)))
	if sc, _ := got["g71qWtnQ"].(map[string]any); sc["3hPeI1RV"] != "OUTPOST" {
		t.Errorf("reprise = %v", got["g71qWtnQ"])
	}
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["me7eDiXs"] == outpost && p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] != a.room {
			t.Errorf("outpost retaken = %v", p)
		}
	}

	// Alpha's results: the opponent is Beta (200 BCP against 200: no victory).
	got = decode(t, success(t, GuildRaidRankingResult, a.body("")))
	if r := list(got, "YcDPfGlN"); len(r) != 1 || r[0]["BsBkDpYK"] != "Beta" || r[0]["qXCIfZIk"] != "200" || r[0]["HCZs5dMf"] != b.room {
		t.Errorf("Alpha's results = %v", r)
	}

	// GhostOnly season: the phantom comes back (the opposing boss mirrors Alpha's).
	season.GhostOnly = true
	if err := guildraid.SaveSeason(ctx, d, season); err != nil {
		t.Fatal(err)
	}
	ghostBoss := strconv.FormatInt(1_000_000_000+mustInt(t, a.room), 10)
	got = decode(t, success(t, GuildRaidRoomBattleStart, a.body("")))
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "BOSS" && p["8b6adw7h"] != ghostBoss {
			t.Errorf("boss of a GhostOnly season = %v", p)
		}
	}

	// Admin (batch R10): the setting can be changed; a played season cannot be deleted, a
	// scheduled season with no room can.
	if ok, err := guildraid.SetSeasonGhostOnly(ctx, d, 1, false); err != nil || !ok {
		t.Errorf("rival setting: %v, %v", ok, err)
	}
	if err := guildraid.DeleteSeason(ctx, d, 1); err != guildraid.ErrSeasonPlayed {
		t.Errorf("deleting a played season: %v", err)
	}
	plan := guildraid.DefaultSeasonPlan()
	plan.ID, plan.Start = 2, now+600000
	next, err := guildraid.GenerateSeason(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := guildraid.SaveSeason(ctx, d, next); err != nil {
		t.Fatal(err)
	}
	if err := guildraid.DeleteSeason(ctx, d, 2); err != nil {
		t.Errorf("deleting a scheduled season: %v", err)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM guild_raid_rounds WHERE season_id = 2;").Front().Int64("n"); n != 0 {
		t.Errorf("remaining matches: %d", n)
	}
}

func mustInt(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
