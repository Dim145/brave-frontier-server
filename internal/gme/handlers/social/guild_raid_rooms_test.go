package social

import (
	"context"
	"strconv"
	"testing"

	"bfserver/internal/gme/guildraid"
)

// TestGuildRaidRooms checks the room hall during the preparation: opening reserved for
// officers, entry, boss and outpost guardians, kick, leaving; outside the preparation,
// nothing changes.
func TestGuildRaidRooms(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	a := insertPlayer(t, d, "SA", 10, "51")
	b := insertPlayer(t, d, "SB", 10, "52")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'SA';")
	success(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"Salles","qp37xTDh":"","dDKCN293":"1"}]`))
	exec(t, d, "INSERT INTO user_guild_members (guild_id, member_id, joined_day, member_type) VALUES (1, 'SB', '', 4);")

	patched := "Pixel_android16" + guildraid.ClientSignal
	body := func(p player, groups string) string {
		s := `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
			`","iN7buP0j":"` + patched + `"}]`
		if groups != "" {
			s += "," + groups
		}
		return s + "}"
	}
	c := researchContent()
	c.Guardians.Groups = append(c.Guardians.Groups, guildraid.GuardianGroup{ID: 80301, MaxLevel: 1})
	c.Guardians.Stats = append(c.Guardians.Stats, guildraid.Stat{Group: 80301, Level: 1, HP: 1000})
	c.Guardians.Parts = append(c.Guardians.Parts, guildraid.Part{ID: 8930101, Group: 80301, Main: true, SkillSlots: "1:L"})
	c.Research.StartingGuardians = []int32{80101, 80201}
	c.Raid.Difficulties = []guildraid.Difficulty{{ID: 1, SquadCost: 1, OutpostHP: "1", OutpostAtk: "1", OutpostDef: "1",
		OutpostRec: "1", BossHP: "2", BossAtk: "1", BossDef: "1", BossRec: "1"}}
	guildraid.SetContent(c)
	guildraid.SetEnabled(true)
	t.Cleanup(func() { guildraid.SetEnabled(false); guildraid.SetContent(nil) })

	// Outside a season: the GuildRaidInfo rejection.
	refused(t, GuildRaidRoomList, body(a, ""), GuildRaidClosedMessage, false, true)
	season := guildraid.Season{ID: 1, MapID: 801, ResultEnd: now + 400000, End: now + 500000,
		Rounds: []guildraid.RoundTimes{{Round: 1, Match: 1, PrepStart: now - 3600, PrepEnd: now + 3600,
			BattleStart: now + 4000, BattleEnd: now + 8000, ConsolidationEnd: now + 9000}}}
	if err := guildraid.SaveSeason(ctx, d, season); err != nil {
		t.Fatal(err)
	}

	got := decode(t, success(t, GuildRaidRoomList, body(a, "")))
	if l := list(got, guildraid.GroupRoomList); len(l) != 0 {
		t.Errorf("salles = %v", l)
	}
	if m := list(got, guildraid.GroupDefineMst); len(m) != 1 || m[0]["xvbaVDkL"] != "20" || m[0]["YH1FrDVa"] != "3" {
		t.Errorf("limits = %v", m)
	}

	// A member cannot open a room; the guild master can.
	create := `"b9Dq1xzi":[{"978aBi2C":1}]`
	refused(t, GuildRaidRoomCreate, body(b, create), "Only Officers, the Vice Guild Master and the Guild Master can open a Room.", true, false)
	got = decode(t, success(t, GuildRaidRoomCreate, body(a, create)))
	rooms := list(got, guildraid.GroupRoomList)
	if len(rooms) != 1 || rooms[0]["h7eY3sAK"] != "SA" || rooms[0]["ceak3Pxn"] != "1" {
		t.Fatalf("open room = %v", rooms)
	}
	room, _ := rooms[0]["8VYd6xSX"].(string)
	if u := list(got, guildraid.GroupUserInfo); u[0]["8VYd6xSX"] != room {
		t.Errorf("room of the player = %v", u)
	}
	// Two guardians: only one room possible.
	refused(t, GuildRaidRoomCreate, body(a, create), "You do not have enough Guardians to open another Room.", true, false)

	// B enters; the master places a boss guardian.
	got = decode(t, success(t, GuildRaidJoinRoom, body(b, `"lUCysPRp":[{"8VYd6xSX":`+room+`,"phRQ6Koc":1}]`)))
	if m := list(got, guildraid.GroupRoomMembers); len(m) != 2 || m[1]["h7eY3sAK"] != "SB" || m[1]["b9D7bi3y"] != "2" {
		t.Errorf("members = %v", m)
	}
	refused(t, GuildRaidGuardSetup, body(b, `"71ocHdQe":[{"vn83gRn8":1,"fOwC6mI9":0,"8VYd6xSX":`+room+`,"938AbXie":"BOSS","6c3vHQJY":""}]`),
		"Only the Room Master can set the Guardians.", true, false)
	// GAME-2: the skills sent (here malformed) are ignored; the part keeps its default skills.
	got = decode(t, success(t, GuildRaidGuardSetup, body(a, `"71ocHdQe":[{"vn83gRn8":1,"fOwC6mI9":0,"8VYd6xSX":`+room+`,"938AbXie":"BOSS","6c3vHQJY":"x"}]`)))
	if g := list(got, guildraid.GroupRoomGuardGroup); len(g) != 1 || g[0]["938AbXie"] != "BOSS" || g[0]["3Da8bm3b"] != "80101" {
		t.Errorf("room guardians = %v", g)
	}
	if p := list(got, guildraid.GroupRoomGuardPart); len(p) != 1 || p[0]["3WMz78t6"] != "2000" || p[0]["6c3vHQJY"] == "x" {
		t.Errorf("parts (boss HP × 2, default skills) = %v", p)
	}

	// Squads: a unit of the player in squad 0 (the client counts from 0); a unit of someone
	// else is rejected; the active squad changes.
	unit := exec(t, d, "SELECT user_unit_id FROM user_units WHERE user_id = 'SA' LIMIT 1;").Front().Int64("user_unit_id")
	uid := strconv.FormatInt(unit, 10)
	got = decode(t, success(t, GuildDeckEdit, body(a, `"IxiGlf2f":[{"zsiAn9P1":0,"edy7fq3L":"`+uid+`","gr48vsdJ":1,"XuJL4pc5":0},{"zsiAn9P1":0,"edy7fq3L":"0","gr48vsdJ":0,"XuJL4pc5":1}]`)))
	if sq := list(got, guildraid.GroupSquads); len(sq) != 1 || sq[0]["edy7fq3L"] != uid {
		t.Errorf("squads = %v", sq)
	}
	// A unit of the player, full HP, without a friend id (otherwise the client leaves it out
	// of the battle).
	if u := list(got, guildraid.GroupSquadUnits); len(u) != 1 || u[0]["a3qJ6QhX"] == "0" || u[0]["98WfKiyA"] != "0" {
		t.Errorf("squad units = %v", u)
	}
	other := exec(t, d, "SELECT user_unit_id FROM user_units WHERE user_id = 'SB' LIMIT 1;").Front().Int64("user_unit_id")
	refused(t, GuildDeckEdit, body(a, `"IxiGlf2f":[{"zsiAn9P1":0,"edy7fq3L":"`+strconv.FormatInt(other, 10)+`","gr48vsdJ":1,"XuJL4pc5":0}]`),
		"Unknown unit.", true, false)
	got = decode(t, success(t, GuildDeckActivate, body(a, `"b839kdi1":[{"zsiAn9P1":2}]`)))
	if m := list(got, guildraid.GroupRoomMembers); m[0]["zsiAn9P1"] != "2" {
		t.Errorf("active squad = %v", m)
	}

	// The master kicks B; then leaves: the empty room is closed.
	got = decode(t, success(t, GuildRaidRoomKick, body(a, `"Pl1OCm4c":[{"sx9S4gZF":"SB"}]`)))
	if m := list(got, guildraid.GroupRoomMembers); len(m) != 1 {
		t.Errorf("members after the kick = %v", m)
	}
	got = decode(t, success(t, GuildRaidJoinRoom, body(a, `"lUCysPRp":[{"8VYd6xSX":`+room+`,"phRQ6Koc":0}]`)))
	if l := list(got, guildraid.GroupRoomList); len(l) != 0 {
		t.Errorf("rooms after leaving = %v", l)
	}

	// Preparation over: nothing changes any more.
	freezeClock(t, now+3700)
	refused(t, GuildRaidRoomCreate, body(a, create), "Rooms can only be changed during the Preparation phase.", true, false)
}

// TestGuildRaidMap checks the entry onto the map, the camp, the departure, then in battle
// the outposts, the boss and the phantom opponent; the chat log; GuildRaidInfo carries the
// player's room and the map tables.
func TestGuildRaidMap(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	a := insertPlayer(t, d, "MA", 10, "61")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'MA';")
	success(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"Carte","qp37xTDh":"","dDKCN293":"1"}]`))
	patched := "Pixel_android16" + guildraid.ClientSignal
	body := func(groups string) string {
		s := `{"IKqx1Cn9":[{"h7eY3sAK":"MA","iN7buP2h":"` + a.gumiID + `","iN7buP1i":"` + a.token + `","iN7buP0j":"` + patched + `"}]`
		if groups != "" {
			s += "," + groups
		}
		return s + "}"
	}
	c := researchContent()
	c.Raid.Difficulties = []guildraid.Difficulty{{ID: 1, SquadCost: 70, OutpostHP: "1", OutpostAtk: "1", OutpostDef: "1",
		OutpostRec: "1", BossHP: "1", BossAtk: "1", BossDef: "1", BossRec: "1"}}
	c.Raid.Quests = []guildraid.Quest{
		{ID: 1002, Metric: guildraid.QuestOutposts, Target: 1, Title: "Outpost Raider", Rewards: []guildraid.QuestReward{{Type: guildraid.QuestRewardBCP, Amount: 300}}},
		{ID: 1003, Metric: guildraid.QuestBoss, Target: 1, Title: "Guardian Slayer", Rewards: []guildraid.QuestReward{{Type: guildraid.QuestRewardGems, Amount: 10}}},
		{ID: 2001, Team: true, Metric: guildraid.QuestOutposts, Target: 5, Title: "Hold the Line"},
	}
	c.Raid.OutpostBuffs = []guildraid.OutpostBuff{
		{ID: 20105, Kind: "GUARDIAN", PosProcess: "1", PosParam: "-30,0,0,0,0", NegProcess: "1", NegParam: "20,0,0,0,0",
			DefaultProcess: "1", DefaultParam: "0,0,0,0,0", Icons: "0@0@0"},
		{ID: 20107, Kind: "PLAYER", PosProcess: "1", PosParam: "25,0,0,0,0", NegProcess: "1", NegParam: "-50,0,0,0,0",
			DefaultProcess: "1", DefaultParam: "0,0,0,0,0", Icons: "0@0@0"},
	}
	c.Raid.RoundRewards = []guildraid.RoundReward{{MaxRank: 1, Zel: 1000, Gems: 3}}
	c.Raid.Actions = []guildraid.Action{{ID: 11, Difficulty: 1, Name: guildraid.ActionMove, Cost: 1},
		{ID: 12, Difficulty: 1, Name: guildraid.ActionFastMove, Cost: 3}, {ID: 14, Difficulty: 1, Name: guildraid.ActionBattle, Cost: 3}}
	m := guildraid.Map{ID: 801, Name: "Carte", Images: "t.jpg:0:0", WholeStart: "0:0", WholeEnd: "2560:2880",
		DisplayStart: "0:0", DisplayEnd: "2560:2880"}
	m.Points = append(m.Points, guildraid.Point{ID: 1, Type: "CAMP"}, guildraid.Point{ID: 2, Type: "CAMP"})
	for id := int32(3); id <= 10; id++ {
		m.Points = append(m.Points, guildraid.Point{ID: id, Type: "NORMAL"})
	}
	m.Routes = []guildraid.Route{{ID: 1, From: 1, To: 3, TwoWay: true}, {ID: 2, From: 1, To: 4},
		{ID: 3, From: 4, To: 5, TwoWay: true, Teleport: true}}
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

	refused(t, GuildRaidRoomBattleStart, body(""), "You are not in a Room.", true, false)
	success(t, GuildRaidRoomCreate, body(`"b9Dq1xzi":[{"978aBi2C":1}]`))
	got := decode(t, success(t, GuildRaidRoomBattleStart, body("")))
	if p := list(got, guildraid.GroupMapPointMst); len(p) != 10 {
		t.Errorf("points = %v", p)
	}
	if mm := list(got, guildraid.GroupMapMst); len(mm) != 1 || mm[0]["sdE1oku7"] != "2560:2880" {
		t.Errorf("map = %v", mm)
	}
	if mem := list(got, guildraid.GroupRoomMembers); mem[0]["tpuBKuJ7"] != "1" {
		t.Errorf("default camp = %v", mem)
	}
	got = decode(t, success(t, GuildCamp, body(`"b86bad8i":[{"ndkgi13b":1,"me7eDiXs":2}]`)))
	if mem := list(got, guildraid.GroupRoomMembers); mem[0]["tpuBKuJ7"] != "2" || mem[0]["FOkXX7Hq"] != "2" {
		t.Errorf("chosen camp = %v", mem)
	}
	success(t, GuildCamp, body(`"b86bad8i":[{"ndkgi13b":-1,"me7eDiXs":5}]`)) // refresh: ordinary point, nothing changes
	room := list(got, guildraid.GroupRoomList)[0]["8VYd6xSX"].(string)
	success(t, GuildRaidGuardSetup, body(`"71ocHdQe":[{"vn83gRn8":1,"fOwC6mI9":0,"8VYd6xSX":`+room+`,"938AbXie":"BOSS","6c3vHQJY":""}]`))
	success(t, GuildRaidMemberDeploy, body(`"b839kdi1":[{"tpuBKuJ7":0}]`))

	info := decode(t, success(t, GuildRaidInfo, raidBody(a, patched)))
	if u := list(info, guildraid.GroupUserInfo); u[0]["8VYd6xSX"] == "0" {
		t.Errorf("player's room in GuildRaidInfo = %v", u)
	}
	if r := list(info, guildraid.GroupRoomList); len(r) != 1 {
		t.Errorf("rooms in GuildRaidInfo = %v", r)
	}
	if a := list(info, guildraid.GroupActionMst); len(a) != 3 || a[0]["s35idar9"] != "MOVE" || a[2]["gvT2ds0Q"] != "3" {
		t.Errorf("actions in GuildRaidInfo = %v", a)
	}

	// In battle: five outposts and a boss on the ordinary points, phantom opposing boss.
	freezeClock(t, now+5000)
	got = decode(t, success(t, GuildRaidOutpostRelocate, body(`"yb8a1k6j":[{"1ZF3zLrC":"BOSS"}]`)))
	kinds := map[string]int{}
	for _, p := range list(got, guildraid.GroupBattleMap) {
		kinds[p["1ZF3zLrC"].(string)]++
	}
	if kinds["OUTPOST"] != 5 || kinds["BOSS"] != 1 {
		t.Errorf("map state = %v", kinds)
	}
	// The phantom boss is the only battle guardian (neutral outposts have none: the client
	// does not look for one on a row of room 0).
	bossRow := func(got map[string]any) map[string]any {
		t.Helper()
		var b map[string]any
		for _, g := range list(got, guildraid.GroupBattleGuardian) {
			if g["938AbXie"] == "BOSS" {
				if b != nil {
					t.Errorf("two bosses: %v", list(got, guildraid.GroupBattleGuardian))
				}
				b = g
			}
		}
		if b == nil {
			t.Fatalf("no boss: %v", list(got, guildraid.GroupBattleGuardian))
		}
		return b
	}
	if g := bossRow(got); g["udak39bq"] == "0" {
		t.Errorf("rival boss = %v", g)
	}
	if g := list(got, guildraid.GroupBattleGuardian); len(g) != 1 {
		t.Errorf("battle guardians = %v", g)
	}
	// After a Pusher disconnection: the guardian's HP (GRGuardianDetail, extension), no cost.
	apBefore := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points")
	detail := decode(t, success(t, GuildRaidGuardianDetail, body(`"9b7aDa71":[{"8b6adw7h":1000000001}]`)))
	if p := list(detail, guildraid.GroupBattleGuardianPart); len(p) == 0 || len(list(detail, guildraid.GroupBattleGuardian)) != 1 {
		t.Errorf("guardian detail = %v", detail)
	}
	if ap := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points"); ap != apBefore {
		t.Errorf("the guardian detail cost AP: %d → %d", apBefore, ap)
	}
	// Bonuses: the first two outposts (A, B) carry the bonuses of the data; a room
	// "localizes" its outposts and the boss (j8iZk1wb: room ids).
	var buffs []string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "OUTPOST" {
			buffs = append(buffs, p["Jq2sQQJd"].(string))
			if p["j8iZk1wb"] != room {
				t.Errorf("outpost not located for room %s: %v", room, p)
			}
		}
		if p["1ZF3zLrC"] == "NORMAL" && p["j8iZk1wb"] != "" {
			t.Errorf("ordinary point located: %v", p)
		}
	}
	if len(buffs) != 5 || buffs[0] == buffs[1] || (buffs[0] != "20105" && buffs[0] != "20107") ||
		(buffs[1] != "20105" && buffs[1] != "20107") || buffs[2] != "0" {
		t.Errorf("outpost buffs = %v", buffs)
	}
	if b := list(decode(t, success(t, GuildRaidRoomBattleStart, body(""))), guildraid.GroupOutpostBuffMst); len(b) != 2 ||
		b[0]["173Gmu8D"] != "0@0@0" || b[1]["1ZF3zLrC"] != "PLAYER" {
		t.Errorf("bonus table = %v", b)
	}

	// The walk, from camp 1 (deploying without a camp brings back there): a route leads to
	// point 4 (MOVE, 1 AP), none to point 6; the route 1 → 4 cannot be taken backwards; the
	// teleport 4 ↔ 5 costs FAST MOVE (3 AP).
	move := func(to string) string { return `"hei2Bawq":[{"me7eDiXs":` + to + `}]` }
	refused(t, GuildRaidMove, body(move("6")), "You can't move there.", true, false)
	got = decode(t, success(t, GuildRaidMove, body(move("4"))))
	if mem := list(got, guildraid.GroupRoomMembers); mem[0]["FOkXX7Hq"] != "4" || mem[0]["12bDa98b"] != "69" {
		t.Errorf("after the move = %v", mem)
	}
	refused(t, GuildRaidMove, body(move("1")), "You can't move there.", true, false)
	success(t, GuildRaidMove, body(move("5")))
	if ap := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points"); ap != 66 {
		t.Errorf("AP after the teleport = %d", ap)
	}

	// A battle against the phantom boss: 3 AP (BATTLE action of the data), then the victory is
	// worth 500 BCP and empties its HP.
	var boss, bossPoint string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "BOSS" {
			boss, bossPoint = p["8b6adw7h"].(string), p["me7eDiXs"].(string)
		}
	}
	if boss == "0" || boss == "" {
		t.Fatalf("no rival guardian on the boss point")
	}
	start := `"d8ba61xy":[{"SP29fLtH":"` + boss + `","me7eDiXs":` + bossPoint + `}]`
	got = decode(t, success(t, GuildRaidMissionBattleStart, body(start)))
	if n := list(got, "Kz7qfSs5"); len(n) != 1 {
		t.Errorf("battle number = %v", n)
	}
	if ap := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points"); ap != 63 {
		t.Errorf("AP after the battle = %d", ap)
	}
	// During the battle, the progress does not send back the boss HP (the client would apply
	// them).
	if got := decode(t, success(t, GuildRaidBattleProgress, body(""))); len(got) != 0 {
		t.Errorf("progression = %v", got)
	}
	end := `"i8b6S17j":[{"M4NAYyc6":"1"}],"d8ba61xy":[{"SP29fLtH":"` + boss + `","me7eDiXs":` + bossPoint + `,"3ka7z8a1":1}]`
	got = decode(t, success(t, GuildRaidMissionBattleEnd, body(end)))
	// GAME-1: a battle ends once; an end with no battle started is refused.
	refused(t, GuildRaidMissionBattleEnd, body(end), "This battle was not started.", false, true)
	// 501 BCP: base 400, victory bonus 100, damage bonus 1 (the screen adds up the three).
	if sc, ok := got["g71qWtnQ"].(map[string]any); !ok || sc["TPR79fyI"] != "400" || sc["kyCa5qvm"] != "100" ||
		sc["i5SNyDli"] != "1" || sc["3hPeI1RV"] != "BOSS" {
		t.Errorf("score = %v", got["g71qWtnQ"])
	}
	for _, p := range list(got, guildraid.GroupBattleGuardianPart) {
		if p["8b6adw7h"] == boss && p["e7DK0FQT"] != "0" {
			t.Errorf("boss HP after the victory = %v", p)
		}
	}
	// Downed, the boss keeps its point and its respawn time (20 minutes); without it, the
	// client would keep asking for a relief in a loop.
	if g := bossRow(got); g["da8bA15j"] != "1200" || g["me7eDiXs"] != bossPoint {
		t.Errorf("boss defeated = %v", g)
	}

	if r := list(got, guildraid.GroupRoundInfo); len(r) != 1 || r[0]["gE2NN2xi"] != "501" {
		t.Errorf("room score in the clock = %v", r)
	}

	// Capture of a neutral outpost: 200 BCP, the outpost goes to the room.
	var outpost string
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] == "0" {
			outpost = p["me7eDiXs"].(string)
		}
	}
	capture := `"d8ba61xy":[{"SP29fLtH":"","me7eDiXs":` + outpost + `}]`
	// GAME-1: an end at another point than the battle started is refused (and closes it).
	success(t, GuildRaidMissionBattleStart, body(start))
	refused(t, GuildRaidMissionBattleEnd, body(`"i8b6S17j":[{"M4NAYyc6":"1"}],`+capture), "This battle was not started.", false, true)
	success(t, GuildRaidMissionBattleStart, body(capture))
	got = decode(t, success(t, GuildRaidMissionBattleEnd, body(`"i8b6S17j":[{"M4NAYyc6":"1"}],`+capture)))
	if sc, _ := got["g71qWtnQ"].(map[string]any); sc["TPR79fyI"] != "100" || sc["kyCa5qvm"] != "100" || sc["3hPeI1RV"] != "OUTPOST" {
		t.Errorf("capture score = %v", got["g71qWtnQ"])
	}
	for _, p := range list(got, guildraid.GroupBattleMap) {
		if p["me7eDiXs"] == outpost && p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] == "0" {
			t.Errorf("outpost %s still neutral", outpost)
		}
	}

	// Twenty minutes after the victory, the boss respawns (life 1) with all its HP, for an
	// hour.
	freezeClock(t, now+5000+1200)
	got = decode(t, success(t, GuildRaidOutpostRelocate, body(`"yb8a1k6j":[{"1ZF3zLrC":"BOSS"}]`)))
	if g := bossRow(got); g["da8bA15j"] != "0" || g["udak39bq"] != "3600" {
		t.Errorf("boss respawned = %v", g)
	}
	for _, p := range list(got, guildraid.GroupBattleGuardianPart) {
		if p["8b6adw7h"] == boss && (p["e7DK0FQT"] != p["3WMz78t6"] || p["da8bA15j"] != "1") {
			t.Errorf("parts of the respawned boss = %v", p)
		}
	}

	// Squads on the map: the HP sent at end of turn are kept for the room; all at 0, the
	// squad falls for 30 minutes (jziKq19b, remaining time); rest (1 AP) raises it at 10%;
	// the immediate revive costs 5 AP and restores full HP; when due, full HP.
	unit := exec(t, d, "SELECT user_unit_id, base_hp + ext_hp AS hp FROM user_units WHERE user_id = 'MA' LIMIT 1;").Front()
	uid, full := strconv.FormatInt(unit.Int64("user_unit_id"), 10), unit.Int64("hp")
	success(t, GuildDeckEdit, body(`"IxiGlf2f":[{"zsiAn9P1":0,"edy7fq3L":"`+uid+`","gr48vsdJ":1,"XuJL4pc5":0}]`))
	progress := func(hp string) {
		t.Helper()
		success(t, GuildRaidBattleProgress, body(`"IxiGlf2f":[{"edy7fq3L":"`+uid+`","a3qJ6QhX":"`+hp+`","zsiAn9P1":0,"98WfKiyA":"0"}]`))
	}
	state := func() (map[string]any, map[string]any) {
		t.Helper()
		got := decode(t, success(t, GuildRaidRoomBattleStart, body("")))
		return list(got, guildraid.GroupRoomMembers)[0], list(got, guildraid.GroupSquadUnits)[0]
	}
	progress("5")
	if _, u := state(); u["a3qJ6QhX"] != "5" {
		t.Errorf("HP kept = %v", u)
	}
	ap := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points")
	progress("0")
	if m, _ := state(); m["jziKq19b"] != "1800,0,0" {
		t.Errorf("fallen squad: revive = %v", m["jziKq19b"])
	}
	got = decode(t, success(t, GuildShopUse, body(`"32ibWjFG":[{"60IsqxDt":100,"zsiAn9P1":0}]`)))
	if m, u := list(got, guildraid.GroupRoomMembers)[0], list(got, guildraid.GroupSquadUnits)[0]; m["jziKq19b"] != "0,0,0" ||
		u["a3qJ6QhX"] != strconv.FormatInt(full/10, 10) || m["12bDa98b"] != strconv.Itoa(int(ap-1)) {
		t.Errorf("rest: member %v, unit %v", m, u)
	}
	refused(t, GuildShopUse, body(`"32ibWjFG":[{"60IsqxDt":102}]`), "This squad is not defeated.", true, false)
	progress("0")
	// GAME-1: no battle without its AP (3 here).
	exec(t, d, "UPDATE guild_raid_room_members SET action_points = 2 WHERE user_id = 'MA';")
	refused(t, GuildRaidMissionBattleStart, body(capture), "Out of AP (You need 3AP to battle)", true, false)
	exec(t, d, "UPDATE guild_raid_room_members SET action_points = 6 WHERE user_id = 'MA';")
	exec(t, d, "UPDATE user_info SET gems = 7 WHERE id = 'MA';")
	success(t, GuildShopUse, body(`"32ibWjFG":[{"60IsqxDt":102}]`))
	if _, u := state(); u["a3qJ6QhX"] != strconv.FormatInt(full, 10) {
		t.Errorf("immediate revive: unit %v", u)
	}
	if ap := exec(t, d, "SELECT action_points FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int32("action_points"); ap != 1 {
		t.Errorf("AP after the immediate revive = %d (5 AP)", ap)
	}
	if g := exec(t, d, "SELECT gems FROM user_info WHERE id = 'MA';").Front().Int64("gems"); g != 7 {
		t.Errorf("gems after the revive = %d (unchanged)", g)
	}
	progress("0")
	refused(t, GuildShopUse, body(`"32ibWjFG":[{"60IsqxDt":102}]`), "Out of AP (You need 5AP to revive)", true, false)
	freezeClock(t, now+5000+1200+1800)
	if m, u := state(); m["jziKq19b"] != "0,0,0" || u["a3qJ6QhX"] != strconv.FormatInt(full, 10) {
		t.Errorf("revive at the deadline: member %v, unit %v", m["jziKq19b"], u)
	}

	// "Rankings & Results": the room of the match (701 BCP: boss 501, outpost 200), its round
	// (rank 1, in progress); summaries of the round and of the battle: the player, 701 BCP.
	got = decode(t, success(t, GuildRaidRankingResult, body("")))
	if b := list(got, "YcDPfGlN"); len(b) != 1 || b[0]["gE2NN2xi"] != "701" || b[0]["phRQ6Koc"] != "1" || b[0]["Z630LOdW"] != "1" {
		t.Errorf("results = %v", b)
	}
	if r := list(got, "mUS1176P"); len(r) != 1 || r[0]["P_RANK"] != "1" || r[0]["81tacsfJ"] != "1" || r[0]["Qwt2adc5"] != "1" {
		t.Errorf("round ranks = %v", r)
	}
	got = decode(t, success(t, GuildRaidRoundSummary, body(`"TMLTZ4tk":[{"dk39bDa1":1,"sD73jd20":1,"81tacsfJ":1}]`)))
	if m := list(got, "TMLTZ4tk"); len(m) != 1 || m[0]["h7eY3sAK"] != "MA" || m[0]["gE2NN2xi"] != "701" || m[0]["P_RANK"] != "1" {
		t.Errorf("round summary = %v", m)
	}
	got = decode(t, success(t, GuildRaidBattleSummary, body(`"b56mrqM9":[{"dk39bDa1":1,"sD73jd20":1,"8VYd6xSX":`+room+`}]`)))
	if m := list(got, "b56mrqM9"); len(m) != 1 || m[0]["gE2NN2xi"] != "701" {
		t.Errorf("battle summary = %v", m)
	}
	if p, ok := got["1fFtoLva"].(map[string]any); !ok || p["ceak3Pxn"] != "1" {
		t.Errorf("participants = %v", got["1fFtoLva"])
	}
	// The raid ranking: the guild by season BCP (last row: its own).
	got = decode(t, success(t, GuildRanking, body(`"g7hx43Pq":[{"C6W4Vpow":"2"}]`)))
	if rk := list(got, "g7hx43Pq"); len(rk) == 0 || rk[len(rk)-1]["sc83dkh3"] != "701" || rk[len(rk)-1]["P_RANK"] != "1" {
		t.Errorf("raid ranking = %v", rk)
	}

	// Objectives: boss defeated and outpost captured (player) reached, the team in progress
	// (1/5); a claimed objective gives its gems, "claim all" takes the rest (300 BCP for the
	// room).
	quest := func(got map[string]any, key, id string) map[string]any {
		t.Helper()
		for _, q := range list(got, key) {
			if q["Kd87d5gW"] == id {
				return q
			}
		}
		t.Fatalf("objective %s missing from %s: %v", id, key, got[key])
		return nil
	}
	got = decode(t, success(t, GuildRaidQuestObjective, body("")))
	if q := quest(got, guildraid.GroupUserQuests, "1003"); q["Qwt2adc5"] != "2" || q["gg69JHMH"] != "1" {
		t.Errorf("boss objective = %v", q)
	}
	if q := quest(got, guildraid.GroupTeamQuests, "2001"); q["Qwt2adc5"] != "1" || q["gg69JHMH"] != "1" {
		t.Errorf("squad objective = %v", q)
	}
	if b, _ := got[guildraid.GroupQuestBCP].(map[string]any); b["u283ba6D"] != "2" || b["gE2NN2xi"] != "701" {
		t.Errorf("objectives BCP = %v", got[guildraid.GroupQuestBCP])
	}
	if m := list(got, guildraid.GroupQuestMst); len(m) != 3 {
		t.Errorf("objectives table = %v", m)
	}
	exec(t, d, "UPDATE user_info SET gems = 0 WHERE id = 'MA';")
	got = decode(t, success(t, GuildQuestClaim, body(`"vx432dSQ":[{"Kd87d5gW":"1003","1ZF3zLrC":"1"}]`)))
	if q := quest(got, guildraid.GroupUserQuests, "1003"); q["Qwt2adc5"] != "4" {
		t.Errorf("claimed objective = %v", q)
	}
	if g := exec(t, d, "SELECT gems FROM user_info WHERE id = 'MA';").Front().Int64("gems"); g != 10 {
		t.Errorf("objective gems = %d", g)
	}
	success(t, GuildQuestClaim, body(`"vx432dSQ":[{"1ZF3zLrC":"3"}]`))
	refused(t, GuildQuestClaim, body(`"vx432dSQ":[{"1ZF3zLrC":"3"}]`), "There is nothing to claim.", true, false)
	if s, err := guildraid.RoomScore(context.Background(), d, exec(t, d, "SELECT room_id FROM guild_raid_room_members WHERE user_id = 'MA';").Front().Int64("room_id")); err != nil || s != 1001 {
		t.Errorf("room score with the objective's BCP = %d, %v", s, err)
	}

	// End of the round: the reward of the guild ranked 1st arrives in the Presents box only
	// once, with the "!" badge (3Bzw3aeq).
	freezeClock(t, now+41001)
	info = decode(t, success(t, GuildRaidInfo, raidBody(a, patched)))
	if u := list(info, guildraid.GroupUserInfo); u[0]["3Bzw3aeq"] != "1" {
		t.Errorf("reward badge = %v", u)
	}
	success(t, GuildRaidInfo, raidBody(a, patched))
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'MA' AND present_type IN (3, 8);").Front().Int64("n"); n != 2 {
		t.Errorf("end-of-round gifts = %d (zel and gems, once)", n)
	}

	res, err := call(t, SGChatLogInfoList, body(""))
	if err != nil || res.SuccessJSON != `{"em4noAR5":[]}` {
		t.Errorf("chat log = %+v %v", res, err)
	}
}
