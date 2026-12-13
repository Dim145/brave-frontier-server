package challenge

// Port of gme/handlers/Arena.cpp: the classic Arena as asynchronous PvP. The opponent is
// another player's saved arena deck (or an npc_mst bot when nobody is in range), the client
// simulates the whole battle, and the server only provides the opposing side and settles the
// reported result.
//
// Rejections go through RefuseToHome and never throw: an error closes the session, which the
// client reads as a crash. ArenaRetire is on the STARTUP path and must succeed whatever it is
// sent.

import (
	"context"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("ArenaInfo", ArenaInfo)
	handlers.Register("ArenaStart", ArenaStart)
	handlers.Register("ArenaMatching", ArenaMatching)
	handlers.Register("ArenaBattleStart", ArenaBattleStart)
	handlers.Register("ArenaBattleRestart", ArenaBattleRestart)
	handlers.Register("ArenaBattleEnd", ArenaBattleEnd)
	handlers.Register("ArenaRetire", ArenaRetire)
	handlers.Register("ArenaFriendList", ArenaFriendList)
}

// Per-battle caps on the statistics reported by the client: an arena squad has at most six
// units; a battle drops crystals by the dozen; damage and sparks are only kept as MAX.
const (
	kMaxDefeatUnits int64 = 6
	kMaxCrystals    int64 = 9999
	kMaxTurnStat    int64 = 1_000_000_000
)

// parseCount is parseCount(raw, ceiling): a count bounded to 0..ceiling (0 if unreadable).
func parseCount(raw *string, ceiling int64) int32 {
	v, ok := parseInt(raw)
	return int32(min(max(valueOr(v, ok, 0), 0), ceiling))
}

// standingBody is standingBody(database, identity): ArenaStandingResp.
func standingBody(ctx context.Context, database db.Database, identity gme.UserIdentity) (string, error) {
	var resp packets.ArenaStandingResp
	info, err := gmechallenge.Arena.LoadArenaInfo(ctx, database, identity)
	if err != nil {
		return "", err
	}
	resp.ArenaInfo = info
	return string(packets.Marshal(&resp)), nil
}

// userLevel is userLevel(database, userId): the player's level (1 with no row).
func userLevel(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx, "SELECT level FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 1, nil
	}
	return rows.At(0).Int32("level"), nil
}

// candidateIds is candidateIds(database, userId, me): the players with a deck whose points
// are within max(1000, 25 %) of ours, at random (SQLite's RANDOM()); the previous offer last,
// so that "search again" shows someone new.
func candidateIds(ctx context.Context, database db.Database, userID string, me gmechallenge.ArenaStanding) ([]string, error) {
	band := max(1000, me.Points/4)
	// The player's pool only (Sandbox).
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, userID)
	if err != nil {
		return nil, err
	}
	rows, err := database.Exec(ctx,
		"SELECT i.id AS id FROM user_info i LEFT JOIN user_arena a ON a.user_id = i.id"+
			" WHERE i.id != $1"+
			" AND EXISTS (SELECT 1 FROM user_decks d WHERE d.user_id = i.id AND d.deck_type = 1 AND d.user_unit_id > 0)"+
			" AND ABS(COALESCE(a.points, 0) - $2) <= $3"+
			gme.Sandbox.PoolSQL("i.id", sandboxed)+
			" ORDER BY (i.id = $4), RANDOM() LIMIT 8;",
		userID, me.Points, band, me.OfferUserID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, row := range rows.Rows() {
		ids = append(ids, row.String("id"))
	}
	return ids, nil
}

// pickOpponent returns the first candidate with a usable deck, otherwise a randomly drawn bot.
func pickOpponent(ctx context.Context, database db.Database, userID string, me gmechallenge.ArenaStanding, myLevel int32) (*gmechallenge.ArenaSnapshot, error) {
	// Go extension X27: with server/arena_bots.json enabled, a generated bot, now and then
	// (bot_share_pct) even when a player fits, and in place of the npc_mst bots.
	bots, generated := forge.GetArenaBots()
	if generated && bots.SharePct > 0 && util.RandomUInt(1, 100) <= uint32(bots.SharePct) {
		if snap, err := generatedBot(ctx, database, userID, bots, myLevel, me.Points); snap != nil || err != nil {
			return snap, err
		}
	}
	ids, err := candidateIds(ctx, database, userID, me)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		snap, err := gmechallenge.Arena.PlayerSnapshot(ctx, database, id)
		if err != nil {
			return nil, err
		}
		if snap != nil {
			return snap, nil
		}
	}
	if generated {
		if snap, err := generatedBot(ctx, database, userID, bots, myLevel, me.Points); snap != nil || err != nil {
			return snap, err
		}
	}
	return gmechallenge.Arena.BotSnapshot(gmechallenge.Arena.RandomBotID(), myLevel, me.Points), nil
}

// generatedBot draws a generated bot (extension X27) for the player userID, whose leader
// decides the element of a "counter" squad; nil: the pool has fewer than five units.
func generatedBot(ctx context.Context, database db.Database, userID string, bots forge.ArenaBots,
	myLevel, myPoints int32) (*gmechallenge.ArenaSnapshot, error) {
	leader := ""
	if bots.Elements == forge.ArenaBotElementsCounter {
		mine, err := gmechallenge.Arena.PlayerSnapshot(ctx, database, userID)
		if err != nil {
			return nil, err
		}
		if mine != nil {
			leader = mine.LeaderUnitID
		}
	}
	id := gmechallenge.Arena.GeneratedBotID(bots, leader)
	if id == "" {
		return nil, nil
	}
	return gmechallenge.Arena.BotSnapshot(id, myLevel, myPoints), nil
}

// snapshotFor returns the side of an opponent already offered (bot or player).
func snapshotFor(ctx context.Context, database db.Database, enemyID string, myLevel, myPoints int32) (*gmechallenge.ArenaSnapshot, error) {
	if gmechallenge.Arena.IsBotID(enemyID) {
		return gmechallenge.Arena.BotSnapshot(enemyID, myLevel, myPoints), nil
	}
	return gmechallenge.Arena.PlayerSnapshot(ctx, database, enemyID)
}

// spendOrb is spendOrb(database, userId): spends one arena orb atomically; starts the refill
// clock when the spending goes below the cap.
func spendOrb(ctx context.Context, database db.Database, userID string) (bool, error) {
	if err := gmechallenge.Arena.SyncOrbs(ctx, database, userID); err != nil {
		return false, err
	}
	spent, err := database.Exec(ctx,
		"UPDATE user_info SET fight_point = fight_point - 1 WHERE id = $1 AND fight_point >= 1;",
		userID)
	if err != nil {
		return false, err
	}
	if spent.AffectedRows() == 0 {
		return false, nil
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_arena SET orb_ts = $1 WHERE user_id = $2 AND orb_ts = 0;",
		gmechallenge.Arena.NowSeconds(), userID); err != nil {
		return false, err
	}
	return true, nil
}

// enemyInfoRow is enemyInfoRow(battle): the ArenaBattleEnemyInfo of an arena_battle row.
func enemyInfoRow(battle db.Row) packets.ArenaBattleEnemyInfo {
	var row packets.ArenaBattleEnemyInfo
	row.UserID = battle.String("defender_id")
	row.BattleID = packets.I32Str(battle.Int32("battle_id"))
	row.Team = battle.String("enemy_team")
	row.Party = battle.String("enemy_party")
	row.Units = battle.String("enemy_units")
	row.FriendMessage = battle.String("enemy_message")
	row.Rule = 0
	return row
}

// battleStats is BattleStats: what the client reports about a battle.
type battleStats struct {
	win           bool
	bCrystal      int32
	hCrystal      int32
	maxTurnDamage int32
	maxTurnSpark  int32
	defeatUnits   int32
	// challenge is what the daily challenges count; empty for a forfeit.
	challenge events.ChallengeProgress
}

// grantRankRewards grants the rank rewards of each rank in (before, after], paid only the
// first time (beyond max_rank_id): gems go to the wallet, items to the Presents box.
func grantRankRewards(ctx context.Context, database db.Database, identity gme.UserIdentity,
	before gmechallenge.ArenaStanding, afterRank int32) ([]packets.ArenaBattleReward, error) {
	var rewards []packets.ArenaBattleReward
	ranks := theCache().InitializeResp().ArenaRanks
	for rankID := before.RankID + 1; rankID <= afterRank; rankID++ {
		var rank *packets.ArenaRankMst
		for i := range ranks {
			if int32(ranks[i].ID) == rankID {
				rank = &ranks[i]
				break
			}
		}
		var reward packets.ArenaBattleReward
		if rankID > before.MaxRankID {
			reward.FirstFlag = 1
		}
		if rank != nil && reward.FirstFlag == 1 && len(rank.RewardParam) >= 2 {
			target := rank.RewardParam[0]
			count := rank.RewardParam[1]
			if rank.RewardType == "1" {
				reward.Dia = packets.I32Str(count)
				// Intended deviation (review 127, 3-7): capped like the other gains (E14); the
				// C++ wrote gems = gems + n.
				if _, err := database.Exec(ctx,
					"UPDATE user_info SET gems = MAX(gems, MIN(gems + $1, $2)) WHERE id = $3;",
					count, int64(9_999), identity.UserID); err != nil {
					return nil, err
				}
			} else if rank.RewardType == "2" && target > 0 {
				reward.Items = itoa(target) + ":" + itoa(count)
				if err := gme.AddUserPresent(ctx, database, identity, 4, itoa(target), count, 0,
					"Arena rank-up reward: "+rank.Name, 0); err != nil {
					return nil, err
				}
			}
		}
		rewards = append(rewards, reward)
	}
	return rewards, nil
}

// updateAttacker updates the attacker's arena row after the battle.
func updateAttacker(ctx context.Context, database db.Database, userID string, before gmechallenge.ArenaStanding,
	points, rank int32, stats *battleStats) error {
	var series int32
	if stats.win {
		series = before.AtkSeriesWin + 1
	}
	var winInc int32
	if stats.win {
		winInc = 1
	}
	_, err := database.Exec(ctx,
		"UPDATE user_arena SET points = $1, rank_id = $2, max_rank_id = MAX(max_rank_id, $2),"+
			" battle_cnt = battle_cnt + 1, win_cnt = win_cnt + $3,"+
			" atk_series_win = $4, max_atk_series_win = MAX(max_atk_series_win, $4),"+
			// The totals saturate at INT_MAX: they go out as int32 fields.
			" defeat_unit_cnt = MIN(defeat_unit_cnt + $5, 2147483647), max_turn_damage = MAX(max_turn_damage, $6),"+
			" max_turn_spark = MAX(max_turn_spark, $7), sum_b_crystal = MIN(sum_b_crystal + $8, 2147483647),"+
			" sum_h_crystal = MIN(sum_h_crystal + $9, 2147483647), updated_at = $10 WHERE user_id = $11;",
		points, rank, winInc, series, stats.defeatUnits, stats.maxTurnDamage,
		stats.maxTurnSpark, stats.bCrystal, stats.hCrystal, gmechallenge.Arena.NowSeconds(), userID)
	return err
}

// updateDefender: defenders never lose points; they only count defenses and a streak when
// the attacker fails.
func updateDefender(ctx context.Context, database db.Database, defenderID string, attackerWon bool) error {
	if err := gmechallenge.Arena.EnsureStanding(ctx, database, defenderID); err != nil {
		return err
	}
	var held int32 = 1
	if attackerWon {
		held = 0
	}
	_, err := database.Exec(ctx,
		"UPDATE user_arena SET battle_cnt_accept = battle_cnt_accept + 1,"+
			" win_cnt_accept = win_cnt_accept + $1,"+
			" def_series_win = CASE WHEN $1 = 1 THEN def_series_win + 1 ELSE 0 END,"+
			" max_def_series_win = MAX(max_def_series_win, CASE WHEN $1 = 1 THEN def_series_win + 1 ELSE 0 END)"+
			" WHERE user_id = $2;",
		held, defenderID)
	return err
}

// settleInTransaction is the body of settleBattle; database is its transaction.
func settleInTransaction(ctx context.Context, database db.Database, identity gme.UserIdentity, battle db.Row,
	stats *battleStats, finalStatus int32) (string, error) {
	battleID := battle.Int64("battle_id")
	// Claim the battle first: of two concurrent settlements, only one sees status 0.
	claimed, err := database.Exec(ctx,
		"UPDATE arena_battle SET status = $1, settled_at = $2 WHERE battle_id = $3 AND status = 0;",
		finalStatus, gmechallenge.Arena.NowSeconds(), battleID)
	if err != nil {
		return "", err
	}
	if claimed.AffectedRows() == 0 {
		return "", nil
	}

	if err := gmechallenge.Arena.EnsureStanding(ctx, database, identity.UserID); err != nil {
		return "", err
	}
	before, err := gmechallenge.Arena.LoadStanding(ctx, database, identity.UserID)
	if err != nil {
		return "", err
	}
	var gained int32
	if stats.win {
		gained = gmechallenge.Arena.PointsForWin(before.Points, battle.Int32("enemy_points"))
	}
	points := before.Points + gained
	rank := max(before.RankID, gmechallenge.Arena.RankForPoints(points))
	var karma int32
	if stats.win {
		karma = gmechallenge.Arena.KarmaForWin(rank)
	}

	rewards, err := grantRankRewards(ctx, database, identity, before, rank)
	if err != nil {
		return "", err
	}
	if err := updateAttacker(ctx, database, identity.UserID, before, points, rank, stats); err != nil {
		return "", err
	}
	if karma > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET karma = karma + $1 WHERE id = $2;", karma, identity.UserID); err != nil {
			return "", err
		}
	}
	if battle.Int32("is_bot") == 0 {
		if err := updateDefender(ctx, database, battle.String("defender_id"), stats.win); err != nil {
			return "", err
		}
	}
	if stats.win {
		if err := events.AdvanceDailyTask(ctx, database, identity, "AV", 1, nil); err != nil {
			return "", err
		}
	}
	// After the claim: a resent BattleEnd counts nothing.
	if err := events.AdvanceDailyChallenges(ctx, database, identity, &stats.challenge); err != nil {
		return "", err
	}

	var result packets.ArenaBattleResult
	result.BattleID = itoa(battleID)
	result.Result = "0"
	if stats.win {
		result.Result = "1"
	}
	result.BeforeRankID = itoa(before.RankID)
	result.AfterRankID = itoa(rank)
	result.BeforePoint = packets.I32Str(before.Points)
	result.AfterPoint = packets.I32Str(points)
	result.Karma = packets.I32Str(karma)
	// The friend invitation (scene 409) is not wired up yet.
	result.FriendReqState = 0
	result.BonusPoint = 0
	result.BonusType = battle.String("bonus_type")
	result.BonusParam = battle.String("bonus_param")
	result.BattleCnt = packets.I32Str(before.BattleCnt + 1)

	var resp packets.ArenaBattleEndResp
	resp.Result = []packets.ArenaBattleResult{result}
	resp.Rewards = rewards
	if resp.ArenaInfo, err = gmechallenge.Arena.LoadArenaInfo(ctx, database, identity); err != nil {
		return "", err
	}
	if resp.ArenaArchive, err = gmechallenge.Arena.LoadArenaArchive(ctx, database, identity); err != nil {
		return "", err
	}
	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return "", err
	}
	body := string(packets.Marshal(&resp))

	if _, err := database.Exec(ctx,
		"UPDATE arena_battle SET result_json = $1 WHERE battle_id = $2;", body, battleID); err != nil {
		return "", err
	}

	// THE BADGES, on the live response only: the copy kept for resends has none (a resend
	// gets fresh ones, gme::withCurrentBadge). A forfeit (3) answers nobody: it skips them.
	if finalStatus != 3 {
		badge, err := events.AchievementBadge(ctx, database, identity)
		if err != nil {
			return "", err
		}
		resp.Badge = badge
		if resp.Badge != nil {
			body = string(packets.Marshal(&resp))
		}
	}
	verdict := " LOSS "
	if stats.win {
		verdict = " WIN "
	}
	logInfo("Arena: battle " + itoa(battleID) + " settled for " + identity.UserID +
		verdict + itoa(before.Points) + " -> " + itoa(points) +
		" pts, rank " + itoa(before.RankID) + " -> " + itoa(rank))
	return body, nil
}

// settleBattle settles an open battle only once and returns the BattleEnd response, also
// kept on the battle row so that a resent BattleEnd receives the same one. One transaction
// from the claim to the kept response; everything done there goes through it (SQLite has only
// one connection, which the transaction holds).
func settleBattle(ctx context.Context, database db.Database, identity gme.UserIdentity, battle db.Row,
	stats *battleStats, finalStatus int32) (string, error) {
	return inTransaction(ctx, database, func(tx *db.Tx) (string, error) {
		return settleInTransaction(ctx, tx, identity, battle, stats, finalStatus)
	})
}

// findBattle returns the attacker's battle battleId, or their last open battle (battleID nil);
// false if none.
func findBattle(ctx context.Context, database db.Database, userID string, battleID *int64) (db.Row, bool, error) {
	var rows db.Result
	var err error
	if battleID != nil {
		rows, err = database.Exec(ctx,
			"SELECT * FROM arena_battle WHERE battle_id = $1 AND attacker_id = $2;", *battleID, userID)
	} else {
		rows, err = database.Exec(ctx,
			"SELECT * FROM arena_battle WHERE attacker_id = $1 AND status = 0"+
				" ORDER BY battle_id DESC LIMIT 1;", userID)
	}
	if err != nil {
		return db.Row{}, false, err
	}
	if rows.Empty() {
		return db.Row{}, false, nil
	}
	return rows.At(0), true, nil
}

// forfeitOpenBattles: a new battle forfeits any battle still open (the app died before
// BattleEnd and Retire never ran), like a forfeit.
func forfeitOpenBattles(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	for {
		open, ok, err := findBattle(ctx, database, identity.UserID, nil)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if _, err := settleBattle(ctx, database, identity, open, &battleStats{}, 3); err != nil {
			return err
		}
	}
}

// rankingRow returns a FriendUserArenaInfo row of the arena ranking.
func rankingRow(ctx context.Context, database db.Database, row db.Row, infoType, position int32) (packets.FriendUserArenaInfo, error) {
	var info packets.FriendUserArenaInfo
	info.UserID = row.String("id")
	info.HandleName = row.String("username")
	info.Lv = packets.I32Str(row.Int32("level"))
	info.ArenaRankID = packets.I32Str(row.Int32("rank_id"))
	info.RankingPoint = packets.I32Str(row.Int32("points"))
	info.BattleCnt = packets.I32Str(row.Int32("battle_cnt"))
	info.WinCnt = packets.I32Str(row.Int32("win_cnt"))
	info.BattleCntAccept = packets.I32Str(row.Int32("battle_cnt_accept"))
	info.WinCntAccept = packets.I32Str(row.Int32("win_cnt_accept"))
	info.InfoType = packets.I32Str(infoType)
	info.Position = packets.I32Str(position)

	snap, err := gmechallenge.Arena.PlayerSnapshot(ctx, database, info.UserID)
	if err != nil {
		return info, err
	}
	if snap != nil {
		info.UnitID = snap.LeaderUnitID
		info.UnitLv = packets.I32Str(snap.LeaderLv)
		info.UnitImgType = packets.I32Str(snap.LeaderImgType)
	}
	return info, nil
}

const kRankingSelect = "SELECT i.id AS id, i.username AS username, i.level AS level," +
	" COALESCE(a.rank_id, 1) AS rank_id, COALESCE(a.points, 0) AS points," +
	" COALESCE(a.battle_cnt, 0) AS battle_cnt, COALESCE(a.win_cnt, 0) AS win_cnt," +
	" COALESCE(a.battle_cnt_accept, 0) AS battle_cnt_accept," +
	" COALESCE(a.win_cnt_accept, 0) AS win_cnt_accept" +
	" FROM user_info i LEFT JOIN user_arena a ON a.user_id = i.id"

// ArenaInfo implements HANDLEF(ArenaInfo), also the Colosseum hub (ColosseumTopScene resends
// ArenaInfo on every visit).
func ArenaInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaPlainReq
	_ = handlers.ReadRequest("ArenaInfo", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Arena.SyncOrbs(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	body, err := gmechallenge.Colosseum.HubBody(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}

// ArenaStart implements HANDLEF(ArenaStart).
func ArenaStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaPlainReq
	_ = handlers.ReadRequest("ArenaStart", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmechallenge.Arena.EnsureStanding(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	body, err := standingBody(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}

// ArenaMatching implements HANDLEF(ArenaMatching): an offered opponent.
func ArenaMatching(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaMatchingReq
	_ = handlers.ReadRequest("ArenaMatching", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if err := gmechallenge.Arena.EnsureStanding(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	me, err := gmechallenge.Arena.LoadStanding(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	level, err := userLevel(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	opponent, err := pickOpponent(ctx, database, identity.UserID, me, level)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if opponent == nil {
		return handlers.RefuseToHome("No opponent could be found right now. Please try again later."), nil
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_arena SET offer_user_id = $1 WHERE user_id = $2;", opponent.UserID, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	enemy := gmechallenge.NewArenaStanding()
	if !opponent.IsBot {
		if enemy, err = gmechallenge.Arena.LoadStanding(ctx, database, opponent.UserID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	var row packets.ArenaSuggestEnemy
	row.UserID = opponent.UserID
	row.HandleName = opponent.Name
	row.Lv = packets.I32Str(opponent.Level)
	row.ArenaRankID = packets.I32Str(opponent.RankID)
	row.UnitID = opponent.LeaderUnitID
	row.BattleCnt = packets.I32Str(enemy.BattleCnt)
	row.WinCnt = packets.I32Str(enemy.WinCnt)
	row.BattleCntAccept = packets.I32Str(enemy.BattleCntAccept)
	row.WinCntAccept = packets.I32Str(enemy.WinCntAccept)
	row.RankingPoint = packets.I32Str(opponent.Points)
	row.UnitImgType = packets.I32Str(opponent.LeaderImgType)

	bot := ""
	if opponent.IsBot {
		bot = " (bot)"
	}
	logInfo("ArenaMatching: " + identity.UserID + " offered " + opponent.UserID + bot)
	resp := packets.ArenaMatchingResp{Enemy: []packets.ArenaSuggestEnemy{row}}
	return handlers.SuccessPacket(&resp), nil
}

// ArenaBattleStart implements HANDLEF(ArenaBattleStart): the battle against the offered
// opponent: one orb spent, the opposing side frozen in arena_battle.
func ArenaBattleStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaBattleStartReq
	_ = handlers.ReadRequest("ArenaBattleStart", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	enemyID := ""
	if req.Enemy != nil && len(*req.Enemy) > 0 {
		enemyID = strOr((*req.Enemy)[0].EnemyUserID, "")
	}
	if err := gmechallenge.Arena.EnsureStanding(ctx, database, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	me, err := gmechallenge.Arena.LoadStanding(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if enemyID == "" || enemyID != me.OfferUserID {
		return handlers.RefuseToHome("That opponent is no longer available. Please search again."), nil
	}

	myLevel, err := userLevel(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	enemy, err := snapshotFor(ctx, database, enemyID, myLevel, me.Points)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if enemy == nil {
		return handlers.RefuseToHome("That opponent is no longer available. Please search again."), nil
	}

	if err := forfeitOpenBattles(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	spent, err := spendOrb(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !spent {
		return handlers.RefuseToHome("You have no Arena Orbs left."), nil
	}

	// Our side is only used if the client restarts the battle.
	mine, err := gmechallenge.Arena.PlayerSnapshot(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var deck packets.ArenaDeckEntry
	if req.Deck != nil && len(*req.Deck) > 0 {
		deck = (*req.Deck)[0]
	}
	myParty, myUnits := "[]", "[]"
	if mine != nil {
		myParty, myUnits = mine.Party, mine.Units
	}
	var isBot int32
	if enemy.IsBot {
		isBot = 1
	}
	inserted, err := database.Exec(ctx,
		"INSERT INTO arena_battle (attacker_id, defender_id, is_bot, enemy_points, enemy_team,"+
			" enemy_party, enemy_units, enemy_message, my_party, my_units, bonus_type, bonus_param, created_at)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);",
		identity.UserID, enemy.UserID, isBot, enemy.Points, enemy.Team,
		enemy.Party, enemy.Units, enemy.Message,
		myParty, myUnits,
		strOr(deck.BonusType, ""), strOr(deck.BonusParam, ""), gmechallenge.Arena.NowSeconds())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if _, err := database.Exec(ctx,
		"UPDATE user_arena SET offer_user_id = '' WHERE user_id = $1;", identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	battleID := inserted.InsertID()
	battle, ok, err := findBattle(ctx, database, identity.UserID, &battleID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.RefuseToHome("The battle could not be started. Please try again."), nil
	}

	var resp packets.ArenaBattleStartResp
	resp.EnemyInfo = []packets.ArenaBattleEnemyInfo{enemyInfoRow(battle)}
	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	// Both sides fight on AI: without these rows, nobody casts a BB.
	resp.Ais = archive.MissionArchiverInstance().UnitAiRows()
	logInfo("ArenaBattleStart: battle " + itoa(battleID) + " " + identity.UserID + " vs " + enemy.UserID)
	return handlers.SuccessPacket(&resp), nil
}

// ArenaBattleRestart implements HANDLEF(ArenaBattleRestart): the open battle restarted with
// both sides frozen.
func ArenaBattleRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaPlainReq
	_ = handlers.ReadRequest("ArenaBattleRestart", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	battle, ok, err := findBattle(ctx, database, identity.UserID, nil)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.RefuseToHome("This Arena battle has already ended."), nil
	}

	mine := packets.ArenaBattlePartyInfo{Party: battle.String("my_party"), Units: battle.String("my_units")}
	var resp packets.ArenaBattleStartResp
	resp.EnemyInfo = []packets.ArenaBattleEnemyInfo{enemyInfoRow(battle)}
	resp.PartyInfo = &[]packets.ArenaBattlePartyInfo{mine}
	if resp.TeamInfo, err = teamInfo(ctx, database, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	resp.Ais = archive.MissionArchiverInstance().UnitAiRows()
	return handlers.SuccessPacket(&resp), nil
}

// ArenaBattleEnd implements HANDLEF(ArenaBattleEnd): the reported result settled only once.
func ArenaBattleEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaBattleEndReq
	_ = handlers.ReadRequest("ArenaBattleEnd", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var entry packets.ArenaBattleEndEntry
	if req.Result != nil && len(*req.Result) > 0 {
		entry = (*req.Result)[0]
	}
	battleID, haveID := parseInt(entry.BattleID)
	var battle db.Row
	found := false
	if haveID {
		if battle, found, err = findBattle(ctx, database, identity.UserID, &battleID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if !found {
		return handlers.RefuseToHome("This Arena battle could not be found."), nil
	}

	// Already settled: the kept response, so that a resend pays nothing, with the current
	// badges (the kept copy has none).
	if battle.Int32("status") != 0 {
		stored := battle.String("result_json")
		if stored != "" {
			body, err := events.WithCurrentBadge(ctx, database, identity, stored)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			return handlers.Success(body), nil
		}
		return handlers.RefuseToHome("This Arena battle has already ended."), nil
	}

	stats := battleStats{}
	stats.win = strOr(entry.Result, "0") == "1"
	stats.bCrystal = parseCount(entry.BCrystalCnt, kMaxCrystals)
	stats.hCrystal = parseCount(entry.HCrystalCnt, kMaxCrystals)
	stats.maxTurnDamage = parseCount(entry.MaxTurnDamage, kMaxTurnStat)
	stats.maxTurnSpark = parseCount(entry.MaxTurnSpark, kMaxTurnStat)
	stats.defeatUnits = parseCount(entry.DefeatUnitCnt, kMaxDefeatUnits)
	stats.challenge = events.Challenge.ProgressFromArenaEnd(json, stats.win)

	finalStatus := int32(2)
	if stats.win {
		finalStatus = 1
	}
	body, err := settleBattle(ctx, database, identity, battle, &stats, finalStatus)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if body == "" {
		// Race lost against a concurrent settlement; that one kept the response.
		again, ok, err := findBattle(ctx, database, identity.UserID, &battleID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if ok {
			body = again.String("result_json")
		}
		if body != "" {
			if body, err = events.WithCurrentBadge(ctx, database, identity, body); err != nil {
				return handlers.HandleResult{}, err
			}
		}
	}
	if body == "" {
		return handlers.RefuseToHome("This Arena battle has already ended."), nil
	}
	return handlers.Success(body), nil
}

// ArenaRetire implements HANDLEF(ArenaRetire): a forfeit; on the startup path, the login
// must go on whatever happens.
func ArenaRetire(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaBattleEndReq
	_ = handlers.ReadRequest("ArenaRetire", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var body string
	err = catchStd(func() error {
		var entry packets.ArenaBattleEndEntry
		if req.Result != nil && len(*req.Result) > 0 {
			entry = (*req.Result)[0]
		}
		if battleID, ok := parseInt(entry.BattleID); ok {
			battle, found, err := findBattle(ctx, database, identity.UserID, &battleID)
			if err != nil {
				return err
			}
			if found && battle.Int32("status") == 0 {
				if _, err := settleBattle(ctx, database, identity, battle, &battleStats{}, 3); err != nil {
					return err
				}
			}
		}
		var err error
		body, err = standingBody(ctx, database, identity)
		return err
	})
	if err == nil {
		return handlers.Success(body), nil
	}
	logError("ArenaRetire: " + err.Error())
	return handlers.Success("{}"), nil
}

// ArenaFriendList implements HANDLEF(ArenaFriendList): the rankings: the overall top 50 as
// type 0 and the friends as type 1 (tab mapping NOT VERIFIED), within the player's pool
// (Sandbox).
func ArenaFriendList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.ArenaPlainReq
	_ = handlers.ReadRequest("ArenaFriendList", json, &req)
	database := handlers.TheDb()
	identity, err := userIdentity(ctx, database, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	sandboxed, err := gme.Sandbox.IsOn(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	pool := gme.Sandbox.PoolSQL("i.id", sandboxed)
	var resp packets.ArenaFriendListResp
	global, err := database.Exec(ctx,
		kRankingSelect+
			" WHERE i.id != $1 AND a.user_id IS NOT NULL"+pool+" ORDER BY points DESC, i.id LIMIT 50;",
		identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var position int32
	for _, row := range global.Rows() {
		position++
		info, err := rankingRow(ctx, database, row, 0, position)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.List = append(resp.List, info)
	}

	friends, err := database.Exec(ctx,
		kRankingSelect+
			" WHERE i.id IN (SELECT friend_id FROM user_friends WHERE user_id = $1)"+pool+
			" ORDER BY points DESC, i.id LIMIT 100;",
		identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	position = 0
	for _, row := range friends.Rows() {
		position++
		info, err := rankingRow(ctx, database, row, 1, position)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.List = append(resp.List, info)
	}
	return handlers.SuccessPacket(&resp), nil
}
