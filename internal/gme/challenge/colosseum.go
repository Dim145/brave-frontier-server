package challenge

// Port of gme/common/Colosseum.hpp and Colosseum.cpp (namespace gme::colosseum): the Colosseum
// state shared by its handlers (gme/handlers/Colosseum.cpp) and the response of the arena hub
// (ArenaInfo, ChallengeArenaResetInfo).

import (
	"context"
	"fmt"
	"math"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// ColosseumClassCount is kClassCount: the classes go from 1 to 4 (ColosseumClassMst).
const ColosseumClassCount int32 = 4

// ColosseumDailyTickets is kDailyTickets, each player's tickets at the start of a game day
// (topped up, not added).
const ColosseumDailyTickets int32 = 10

// ColosseumMaxTickets is kMaxTickets, DefineMst max_colosseum_ticket.
const ColosseumMaxTickets int32 = 99

// Colosseum holds the functions of the namespace gme::colosseum.
var Colosseum colosseumNS

type colosseumNS struct{}

// colosseumCounter is counter(field), read as 64 bits and saturated to 0..INT_MAX; NULL is 0.
func colosseumCounter(field db.Field) int32 {
	if field.IsNull() {
		return 0
	}
	return int32(min(max(field.Int64(), 0), math.MaxInt32))
}

// gameClockNow is gameClockNow(), the time of the game clock: a season turns over at the
// server's midnight, on the first of the month.
//
// Intended deviation E44: the time of the server's time zone; the C++ server uses UTC−8
// (GameDay.hpp), the same time with TZ=Etc/GMT+8.
func gameClockNow() time.Time { return gme.GameTime(gme.UnixNow()) }

// seasonRewardGems returns the season gems for the final position.
func seasonRewardGems(position int32) int32 {
	switch {
	case position == 1:
		return 50
	case position <= 3:
		return 30
	case position <= 10:
		return 20
	}
	return 10
}

// SeasonGems returns the gems a finished season pays for a final position (the admin says it).
func (colosseumNS) SeasonGems(position int32) int32 { return seasonRewardGems(position) }

// finalPosition is 1 + the players above points in a FINISHED season: those already closed
// (user_colosseum_season) and those who have not come back since, in the pool of userId
// (Sandbox).
func finalPosition(ctx context.Context, database db.Database, userID, seasonID string, classID, points int32) (int32, error) {
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return 0, err
	}
	pool := gme.Sandbox.PoolSQL("user_id", sandboxed)
	archived, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_colosseum_season"+
			" WHERE season_id = $1 AND class_id = $2 AND points > $3"+pool+";",
		seasonID, classID, points)
	if err != nil {
		return 0, err
	}
	pending, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_colosseum_class"+
			" WHERE season_id = $1 AND class_id = $2 AND season_battle_cnt > 0 AND points > $3"+pool+";",
		seasonID, classID, points)
	if err != nil {
		return 0, err
	}
	return 1 + colosseumCounter(archived.At(0).Field("n")) + colosseumCounter(pending.At(0).Field("n")), nil
}

type stageDef struct {
	id          int32
	name        string
	description string
}

var kStages = [...]stageDef{
	{1, "Bronze Vault", "Spend CBP on the rewards below, then move on to the next vault."},
	{2, "Silver Vault", "Bigger rewards for seasoned gladiators."},
	{3, "Gold Vault", "The Colosseum's finest prizes."},
	{4, "Champion's Market", "Rewards here never run out."},
}

// ColosseumReward is colosseum::Reward, a row of the CBP exchange. Repeatable rows (the last
// stage) never run out.
type ColosseumReward struct {
	ID          int32
	StageID     int32
	PresentType int32
	TargetID    string
	Count       int32
	NeedCbp     int32
	Name        string
	Repeatable  bool
}

// kRewards: gift types 3 zel, 8 gems, 11 karma, 6 unit, 5 material, 7 sphere.
// Units: 10312 Burst Frog, 60133 Metal King, 60134 Metal God, 60224 Metal Mimic.
// Spheres: 35800 Medulla Gem, 47800 Sacred Crystal.
var kRewards = [...]ColosseumReward{
	{101, 1, 3, "", 100000, 200, "100,000 Zel", false},
	{102, 1, 11, "", 5000, 200, "5,000 Karma", false},
	{103, 1, 6, "60133", 1, 300, "Metal King", false},
	{104, 1, 6, "10312", 2, 400, "2 Burst Frogs", false},
	{105, 1, 8, "", 5, 600, "5 Gems", false},
	{106, 1, 6, "60134", 1, 800, "Metal God", false},

	{201, 2, 3, "", 300000, 600, "300,000 Zel", false},
	{202, 2, 11, "", 15000, 700, "15,000 Karma", false},
	{203, 2, 6, "10312", 5, 1200, "5 Burst Frogs", false},
	{204, 2, 6, "60134", 2, 1500, "2 Metal Gods", false},
	{205, 2, 7, "35800", 1, 1500, "Medulla Gem", false},
	{206, 2, 8, "", 10, 2000, "10 Gems", false},

	{301, 3, 3, "", 1000000, 2000, "1,000,000 Zel", false},
	{302, 3, 11, "", 50000, 2500, "50,000 Karma", false},
	{303, 3, 6, "60224", 1, 3000, "Metal Mimic", false},
	{304, 3, 7, "47800", 1, 3000, "Sacred Crystal", false},
	{305, 3, 6, "60134", 5, 4000, "5 Metal Gods", false},
	{306, 3, 8, "", 25, 5000, "25 Gems", false},

	{401, 4, 3, "", 200000, 300, "200,000 Zel", true},
	{402, 4, 11, "", 10000, 400, "10,000 Karma", true},
	{403, 4, 6, "10312", 1, 300, "Burst Frog", true},
	{404, 4, 6, "60134", 1, 600, "Metal God", true},
	{405, 4, 8, "", 1, 400, "1 Gem", true},
}

// kRewardCategory is the category of every reward; without a 1x6T2Trz row, the Reward button of
// the Top screen opens the exchange list directly.
const kRewardCategory int32 = 1

var kClassNames = [ColosseumClassCount]string{"Hero Class", "Conqueror Class", "Gladiator Class", "Warrior Class"}

// takenRewards returns the one-time rewards the player has exchanged.
func takenRewards(ctx context.Context, database db.Database, userID string) (map[int32]bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT reward_id FROM user_colosseum_reward WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	taken := map[int32]bool{}
	for _, row := range rows.Rows() {
		taken[row.Int32("reward_id")] = true
	}
	return taken, nil
}

// CurrentSeason is currentSeason(), the current season: the calendar month of the game clock,
// "YYYYMM".
func (colosseumNS) CurrentSeason() string {
	tm := gameClockNow()
	return fmt.Sprintf("%04d%02d", tm.Year(), int(tm.Month()))
}

var kMonths = [...]string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

// SeasonTitle is seasonTitle(seasonId), "October 2026" for "202610".
func (colosseumNS) SeasonTitle(seasonID string) string {
	if len(seasonID) != 6 {
		return seasonID
	}
	month := Atoi(seasonID[4:])
	if month < 1 || month > 12 {
		return seasonID
	}
	return kMonths[month-1] + " " + seasonID[:4]
}

// MaxUnitCost is maxUnitCost(classId), ColosseumClassMst.max_cost of the class (999 without a
// row).
func (colosseumNS) MaxUnitCost(classID int32) int32 {
	for _, row := range theCache().ColosseumClassMst() {
		if int32(row.ID) == classID {
			return int32(row.MaxCost)
		}
	}
	return 999
}

// ClassName is className(classId), the displayed name of the class.
func (colosseumNS) ClassName(classID int32) string {
	if classID >= 1 && classID <= ColosseumClassCount {
		return kClassNames[classID-1]
	}
	return "Colosseum"
}

// LivePosition is livePosition(database, userId, classId, points, seasonBattles),
// 1 + the players above points in the class this season; 0 without a battle.
func (colosseumNS) LivePosition(ctx context.Context, database db.Database, userID string, classID, points, seasonBattles int32) (int32, error) {
	if seasonBattles <= 0 {
		return 0, nil
	}
	// Within the pool of userId (Sandbox).
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return 0, err
	}
	rows, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_colosseum_class"+
			" WHERE class_id = $1 AND season_id = $2 AND season_battle_cnt > 0 AND points > $3"+
			gme.Sandbox.PoolSQL("user_id", sandboxed)+";",
		classID, Colosseum.CurrentSeason(), points)
	if err != nil {
		return 0, err
	}
	return 1 + colosseumCounter(rows.At(0).Field("n")), nil
}

// Sync is sync(database, identity): a player's Colosseum rows updated: created on the first
// visit, tickets topped up to ColosseumDailyTickets once per game day, and every class left on
// a finished season closed (position archived, season reward in the Presents box, summary the
// Top screen shows once). Every Colosseum entry point calls it first.
func (colosseumNS) Sync(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	userID := identity.UserID
	season := Colosseum.CurrentSeason()
	if _, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_colosseum (user_id) VALUES ($1);", userID); err != nil {
		return err
	}
	for classID := int32(1); classID <= ColosseumClassCount; classID++ {
		if _, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO user_colosseum_class (user_id, class_id, season_id) VALUES ($1, $2, $3);",
			userID, classID, season); err != nil {
			return err
		}
	}

	// The day's free tickets: topped up to kDailyTickets, never accumulated.
	today := gme.GameDayAt(gme.UnixNow())
	claimedDay, err := database.Exec(ctx,
		"UPDATE user_colosseum SET ticket_day = $1 WHERE user_id = $2 AND ticket_day < $1;",
		today, userID)
	if err != nil {
		return err
	}
	if claimedDay.AffectedRows() > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET colosseum_tickets = MAX(colosseum_tickets, $1) WHERE id = $2;",
			ColosseumDailyTickets, userID); err != nil {
			return err
		}
	}

	// The classes left on a finished season. The UPDATE acts as a reservation: of two
	// concurrent requests, only one moves the row and pays.
	stale, err := database.Exec(ctx,
		"SELECT class_id, season_id, points, season_battle_cnt FROM user_colosseum_class"+
			" WHERE user_id = $1 AND season_id != $2;",
		userID, season)
	if err != nil {
		return err
	}
	notice := ""
	for _, row := range stale.Rows() {
		classID := row.Int32("class_id")
		oldSeason := row.String("season_id")
		points := colosseumCounter(row.Field("points"))
		battles := colosseumCounter(row.Field("season_battle_cnt"))
		claimed, err := database.Exec(ctx,
			"UPDATE user_colosseum_class SET season_id = $1, points = 0, season_battle_cnt = 0"+
				" WHERE user_id = $2 AND class_id = $3 AND season_id = $4;",
			season, userID, classID, oldSeason)
		if err != nil {
			return err
		}
		if claimed.AffectedRows() == 0 || battles == 0 || oldSeason == "" {
			continue
		}

		position, err := finalPosition(ctx, database, userID, oldSeason, classID, points)
		if err != nil {
			return err
		}
		if _, err := database.Exec(ctx,
			"INSERT OR REPLACE INTO user_colosseum_season (user_id, season_id, class_id, points, position, battle_cnt)"+
				" VALUES ($1, $2, $3, $4, $5, $6);",
			userID, oldSeason, classID, points, position, battles); err != nil {
			return err
		}
		gems := seasonRewardGems(position)
		if err := gme.AddUserPresent(ctx, database, identity, 8, "", gems, 0,
			"Colosseum "+Colosseum.SeasonTitle(oldSeason)+" season, "+Colosseum.ClassName(classID)+": #"+itoa(position), 0); err != nil {
			return err
		}
		if notice == "" {
			notice += "The " + Colosseum.SeasonTitle(oldSeason) + " Colosseum season has ended.<br>"
		}
		notice += Colosseum.ClassName(classID) + ": #" + itoa(position) + " (" + itoa(points) + " CBP), " +
			itoa(gems) + " Gems<br>"
		logInfo("Colosseum: " + userID + " closed season " + oldSeason + " class " + itoa(classID) +
			" at #" + itoa(position) + " with " + itoa(points) + " CBP")
	}
	if notice != "" {
		notice += "Your rewards are in your Gift Box."
		if _, err := database.Exec(ctx,
			"UPDATE user_colosseum SET notice = $1 WHERE user_id = $2;", notice, userID); err != nil {
			return err
		}
	}
	return nil
}

// LoadClasses is loadClasses(database, userId), HgYvs3am: the four classes, in order.
func (colosseumNS) LoadClasses(ctx context.Context, database db.Database, userID string) ([]packets.ColosseumClassInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT * FROM user_colosseum_class WHERE user_id = $1 ORDER BY class_id;", userID)
	if err != nil {
		return nil, err
	}
	open, err := database.Exec(ctx,
		"SELECT class_id, battle_id FROM colosseum_battle WHERE attacker_id = $1 AND status = 0;", userID)
	if err != nil {
		return nil, err
	}

	var classes []packets.ColosseumClassInfo
	for classID := int32(1); classID <= ColosseumClassCount; classID++ {
		var info packets.ColosseumClassInfo
		info.ClassID = packets.I32Str(classID)
		info.AtkParty = "[]"
		info.DefParty = "[]"
		info.Units = "[]"
		info.AtkFormationID = 101
		info.AtkSupportID = 600
		info.DefFormationID = 201
		info.DefSupportID = 400
		for _, r := range rows.Rows() {
			if r.Int32("class_id") != classID {
				continue
			}
			info.AtkParty = r.String("atk_party")
			info.DefParty = r.String("def_party")
			info.AtkFormationID = packets.I32Str(r.Int32("atk_formation"))
			info.AtkSupportID = packets.I32Str(r.Int32("atk_support"))
			info.DefFormationID = packets.I32Str(r.Int32("def_formation"))
			info.DefSupportID = packets.I32Str(r.Int32("def_support"))
			info.BattleCnt = packets.I32Str(colosseumCounter(r.Field("battle_cnt")))
			info.WinCnt = packets.I32Str(colosseumCounter(r.Field("win_cnt")))
			info.AtkSeriesWinCnt = packets.I32Str(colosseumCounter(r.Field("atk_series_win")))
			info.BattleCntAccept = packets.I32Str(colosseumCounter(r.Field("battle_cnt_accept")))
			info.WinCntAccept = packets.I32Str(colosseumCounter(r.Field("win_cnt_accept")))
			info.TotalCbp = packets.I32Str(colosseumCounter(r.Field("points")))
			info.AllWinCnt = packets.I32Str(colosseumCounter(r.Field("all_win_cnt")))
			info.AllSeriesWinCnt = packets.I32Str(colosseumCounter(r.Field("all_series_win")))
			position, err := Colosseum.LivePosition(ctx, database, userID, classID, int32(info.TotalCbp),
				colosseumCounter(r.Field("season_battle_cnt")))
			if err != nil {
				return nil, err
			}
			info.Position = packets.I32Str(position)
		}
		for _, b := range open.Rows() {
			if b.Int32("class_id") == classID {
				info.BattleNum = b.String("battle_id")
			}
		}
		classes = append(classes, info)
	}
	return classes, nil
}

// LoadUserInfo is loadUserInfo(database, userId, takeNotice = false), FfBebG0R: exactly one
// row. takeNotice hands over the pending season summary and clears it (hub response);
// otherwise it stays queued.
func (colosseumNS) LoadUserInfo(ctx context.Context, database db.Database, userID string, takeNotice bool) ([]packets.ColosseumUserInfo, error) {
	var info packets.ColosseumUserInfo
	info.UserID = userID
	info.DurationID = Colosseum.CurrentSeason()
	stage, err := Colosseum.CurrentStage(ctx, database, userID)
	if err != nil {
		return nil, err
	}
	info.StageID = itoa(stage)
	info.CategoryID = itoa(kRewardCategory)

	me, err := database.Exec(ctx,
		"SELECT cbp, total_cbp, notice FROM user_colosseum WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	if !me.Empty() {
		info.Cbp = packets.I32Str(colosseumCounter(me.At(0).Field("cbp")))
		info.TotalCbp = packets.I32Str(colosseumCounter(me.At(0).Field("total_cbp")))
		if takeNotice {
			info.RewardInfo = me.At(0).String("notice")
		}
	}
	if takeNotice && info.RewardInfo != "" {
		if _, err := database.Exec(ctx,
			"UPDATE user_colosseum SET notice = '' WHERE user_id = $1;", userID); err != nil {
			return nil, err
		}
	}

	sums, err := database.Exec(ctx,
		"SELECT SUM(battle_cnt) AS b, SUM(win_cnt) AS w, SUM(battle_cnt_accept) AS ba, SUM(win_cnt_accept) AS wa"+
			" FROM user_colosseum_class WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	if !sums.Empty() {
		info.BattleCnt = packets.I32Str(colosseumCounter(sums.At(0).Field("b")))
		info.WinCnt = packets.I32Str(colosseumCounter(sums.At(0).Field("w")))
		info.BattleCntAccept = packets.I32Str(colosseumCounter(sums.At(0).Field("ba")))
		info.WinCntAccept = packets.I32Str(colosseumCounter(sums.At(0).Field("wa")))
	}
	return []packets.ColosseumUserInfo{info}, nil
}

// LoadDurations is loadDurations(database, userId), Q5jXpri7: the current season and every past
// season in which the player fought.
func (colosseumNS) LoadDurations(ctx context.Context, database db.Database, userID string) ([]packets.ColosseumDurationInfo, error) {
	season := Colosseum.CurrentSeason()
	durations := []packets.ColosseumDurationInfo{{DurationID: season, Title: Colosseum.SeasonTitle(season) + " Season"}}
	past, err := database.Exec(ctx,
		"SELECT DISTINCT season_id FROM user_colosseum_season WHERE user_id = $1 ORDER BY season_id DESC LIMIT 12;",
		userID)
	if err != nil {
		return nil, err
	}
	for _, row := range past.Rows() {
		id := row.String("season_id")
		durations = append(durations, packets.ColosseumDurationInfo{DurationID: id, Title: Colosseum.SeasonTitle(id) + " Season"})
	}
	return durations, nil
}

// LoadPastRankings is loadPastRankings(database, userId), dSC5DzuN: the player's archived
// season positions.
func (colosseumNS) LoadPastRankings(ctx context.Context, database db.Database, userID string) ([]packets.ColosseumPastRanking, error) {
	rows, err := database.Exec(ctx,
		"SELECT season_id, class_id, position, points FROM user_colosseum_season"+
			" WHERE user_id = $1 ORDER BY season_id DESC, class_id LIMIT 48;", userID)
	if err != nil {
		return nil, err
	}
	past := []packets.ColosseumPastRanking{}
	for _, row := range rows.Rows() {
		past = append(past, packets.ColosseumPastRanking{
			DurationID: row.String("season_id"),
			ClassID:    packets.I32Str(row.Int32("class_id")),
			Position:   packets.I32Str(colosseumCounter(row.Field("position"))),
			Cbp:        packets.I32Str(colosseumCounter(row.Field("points"))),
		})
	}
	return past, nil
}

// FillHub is fillHub(database, identity, resp), the Colosseum groups of the hub response
// (everything except arena_info and team_info). A group already read stays set if a later one
// fails.
func (colosseumNS) FillHub(ctx context.Context, database db.Database, identity gme.UserIdentity, resp *packets.ColosseumHubResp) error {
	if err := Colosseum.Sync(ctx, database, identity); err != nil {
		return err
	}
	classes, err := Colosseum.LoadClasses(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	resp.Classes = classes
	userInfo, err := Colosseum.LoadUserInfo(ctx, database, identity.UserID, true)
	if err != nil {
		return err
	}
	resp.UserInfo = userInfo
	durations, err := Colosseum.LoadDurations(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	resp.Durations = durations
	past, err := Colosseum.LoadPastRankings(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	resp.PastRankings = past
	return nil
}

// HubBody is hubBody(database, identity), the whole hub response as JSON: the arena position,
// the HUD and every Colosseum group. ArenaInfo responds with it, and ChallengeArenaResetInfo
// adds it to its own. A Colosseum failure is logged and leaves the arena part intact.
func (colosseumNS) HubBody(ctx context.Context, database db.Database, identity gme.UserIdentity) (string, error) {
	var resp packets.ColosseumHubResp
	if err := catchStd(func() error { return Colosseum.FillHub(ctx, database, identity, &resp) }); err != nil {
		logError("Colosseum: hub rows failed for " + identity.UserID + ": " + err.Error())
	}
	arenaInfo, err := Arena.LoadArenaInfo(ctx, database, identity)
	if err != nil {
		return "", err
	}
	resp.ArenaInfo = arenaInfo
	// After fillHub, so that the HUD shows the day's free tickets.
	teamRes, err := gme.GetTeamInfo(ctx, database, identity)
	if err != nil {
		return "", err
	}
	team, err := teamRes.NonEmpty()
	if err != nil {
		return "", err
	}
	if team.FightRestTimer, err = orbRestTimer(ctx, database, identity.UserID); err != nil {
		return "", err
	}
	resp.TeamInfo = team
	return string(packets.Marshal(&resp)), nil
}

// orbRestTimer is arena::orbRestSeconds, in the type of the fight_rest_timer field.
func orbRestTimer(ctx context.Context, database db.Database, userID string) (packets.I32Str, error) {
	left, err := Arena.OrbRestSeconds(ctx, database, userID)
	return packets.I32Str(left), err
}

// FindReward is findReward(rewardId), the reward of this id, nil if none.
func (colosseumNS) FindReward(rewardID int32) *ColosseumReward {
	for i := range kRewards {
		if kRewards[i].ID == rewardID {
			return &kRewards[i]
		}
	}
	return nil
}

// StageRows is stageRows(fromStage), U6MWwoW4: the player's stage and the following ones, in
// order ("Go to Next Stage" targets the FIRST row of another id, ticket #140).
func (colosseumNS) StageRows(fromStage int32) []packets.ColosseumRewardStageMst {
	rows := []packets.ColosseumRewardStageMst{}
	for _, stage := range kStages {
		if stage.id >= fromStage {
			rows = append(rows, packets.ColosseumRewardStageMst{
				StageID: packets.I32Str(stage.id), StageName: stage.name, Description: stage.description,
			})
		}
	}
	return rows
}

// CurrentStage is currentStage(database, userId), the chest the player is at: the one "Go to
// Next Stage" took them to, or the first one they have not emptied if it is further.
func (colosseumNS) CurrentStage(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT reward_stage FROM user_colosseum WHERE user_id = $1;", userID)
	if err != nil {
		return 0, err
	}
	movedTo := kStages[0].id
	if !rows.Empty() {
		movedTo = rows.At(0).Int32("reward_stage")
	}

	taken, err := takenRewards(ctx, database, userID)
	if err != nil {
		return 0, err
	}
	firstOpen := kStages[len(kStages)-1].id
	for _, stage := range kStages {
		open := false
		for _, reward := range kRewards {
			if reward.StageID == stage.id && !reward.Repeatable && !taken[reward.ID] {
				open = true
				break
			}
		}
		if open {
			firstOpen = stage.id
			break
		}
	}
	return min(max(max(movedTo, firstOpen), kStages[0].id), kStages[len(kStages)-1].id), nil
}

// NextStage is nextStage(stageId), the next stage, 0 after the last.
func (colosseumNS) NextStage(stageID int32) int32 {
	for i := 0; i+1 < len(kStages); i++ {
		if kStages[i].id == stageID {
			return kStages[i+1].id
		}
	}
	return 0
}

// MoveToStage is moveToStage(database, userId, stageId), never backwards.
func (colosseumNS) MoveToStage(ctx context.Context, database db.Database, userID string, stageID int32) error {
	_, err := database.Exec(ctx,
		"UPDATE user_colosseum SET reward_stage = $1 WHERE user_id = $2 AND reward_stage < $1;",
		stageID, userID)
	return err
}

// RewardRows is rewardRows(database, userId, stageId), xNCYRb5G: the rewards of a stage and
// their state for the player.
func (colosseumNS) RewardRows(ctx context.Context, database db.Database, userID string, stageID int32) ([]packets.ColosseumRewardInfo, error) {
	exchanged, err := takenRewards(ctx, database, userID)
	if err != nil {
		return nil, err
	}
	rewards := []packets.ColosseumRewardInfo{}
	for _, reward := range kRewards {
		if reward.StageID != stageID {
			continue
		}
		taken := !reward.Repeatable && exchanged[reward.ID]
		targetID := reward.TargetID
		if targetID == "" {
			targetID = "0"
		}
		status := int32(1)
		if taken {
			status = 2
		}
		rewards = append(rewards, packets.ColosseumRewardInfo{
			CategoryID:    packets.I32Str(kRewardCategory),
			RewardID:      packets.I32Str(reward.ID),
			PresentType:   packets.I32Str(reward.PresentType),
			TargetID:      targetID,
			TargetParam:   "",
			TargetCnt:     packets.I32Str(reward.Count),
			ReceiveStatus: packets.I32Str(status),
			NeedCbp:       packets.I32Str(reward.NeedCbp),
		})
	}
	return rewards, nil
}
