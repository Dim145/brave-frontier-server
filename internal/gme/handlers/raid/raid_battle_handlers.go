package raid

// Port of gme/handlers/RaidBattleHandlers.cpp: the battles and the end of the mission
// (round 2): BattleStart / UpdateProgress (each turn) / BattleEnd / BattleRestart, and the
// payout of MissionEnd.
//
// The boss HP move ONLY through the client's type 1 events, each applied at most once: a turn
// sent again after a retry or a restart never counts twice. HP and gauges of the squad carry
// over from one battle to the next because the server keeps what the battle reports and
// returns it in wc2DiMY1.

import (
	"context"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/mission"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("RaidMissionBattleStart", RaidMissionBattleStart)
	handlers.Register("RaidMissionBattleRestart", RaidMissionBattleRestart)
	handlers.Register("RaidUpdateProgress", RaidUpdateProgress)
	handlers.Register("RaidMissionBattleEnd", RaidMissionBattleEnd)
	handlers.Register("RaidMissionEnd", RaidMissionEnd)
}

// battlePlan is struct BattlePlan.
type battlePlan struct {
	bossEncID string // boss id of the mission, empty for a road battle
	point     int32
}

// buildContent is buildContent(run, mission, plan, serial), the content of a battle at the
// current HP of the run's boss.
func buildContent(ctx context.Context, run gmeraid.RaidRun, mst *packets.RaidMissionMst, plan battlePlan, serial uint32) (*packets.RaidBattleContentResp, error) {
	if plan.bossEncID == "" {
		return gmeraid.RouteBattle(int32(mst.ID), int32(mst.MapID), plan.point, int32(mst.RcID), serial), nil
	}
	bosses, err := gmeraid.LoadBosses(ctx, theDb(), run.ID)
	if err != nil {
		return nil, err
	}
	for i := range bosses {
		if bosses[i].MissionBossID == plan.bossEncID {
			return gmeraid.BossBattle(int32(mst.ID), bosses[i].BossID, int32(mst.RcID), bosses[i].Parts), nil
		}
	}
	return nil, nil
}

// battleReply is battleReply(name, identity, run, content, plan, serial, startInfoEcho),
// field state + battle content + battle state, in one response.
func battleReply(ctx context.Context, identity gme.UserIdentity, run gmeraid.RaidRun, content *packets.RaidBattleContentResp, plan battlePlan, serial uint32, startInfoEcho string) (handlers.HandleResult, error) {
	userID := identity.UserID
	member, err := gmeraid.LoadMember(ctx, theDb(), run.ID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	field, err := gmeraid.FieldResp(ctx, theDb(), userID, run, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	next := int64(0)
	if member != nil {
		next = member.LastEventID
	}
	field.BattleStatus = &[]packets.RaidBattleStatus{{
		Serial:      itoa(int64(serial)),
		NextEventID: itoa(next + 1),
	}}
	content.MissionNum.SerialID = packets.U32Str(serial)
	content.BattleInfo = packets.RaidMissionBattleInfo{
		RoomMissionID: itoa(run.ID),
		PointNum:      packets.I32Str(plan.point),
		BossID:        plan.bossEncID,
	}
	content.BattleSkills = gmeraid.BattleSkillRows(content.Monsters)

	extra := string(packets.Marshal(content))
	// 9Q1Lq5FS goes back as the client built it ({user id, mission}).
	if startInfoEcho != "" {
		extra = gmeraid.MergeJSON(extra, `{"9Q1Lq5FS":`+startInfoEcho+"}")
	}
	// The battle builds the squad from RaidUserUnitInfoList (raidUnitsGroup).
	units, err := raidUnitsGroup(ctx, identity, run.ID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	extra = gmeraid.MergeJSON(extra, units)
	return reply(&field, extra), nil
}

// isRunCampPoint is isCampPoint(run, point) of RaidBattleHandlers.cpp (renamed: the package
// also holds the camp handlers), RaidMapPointMst AZFM14In = 1 on the run's map (the first
// row of the point decides).
func isRunCampPoint(run gmeraid.RaidRun, point int32) bool {
	mst := gmeraid.RunMission(run)
	if mst == nil {
		return false
	}
	for _, row := range theCache().RaidPointMst() {
		if row.MapID == mst.MapID && int32(row.PointID) == point {
			return row.PointType == 1
		}
	}
	return false
}

// battleRefusal is battleRefusal(run, member, plan): can the member start this battle now?
// "" = yes, otherwise why not.
func battleRefusal(ctx context.Context, run gmeraid.RaidRun, member *gmeraid.RunMember, plan battlePlan) (string, error) {
	if member.NowPoint != plan.point {
		return "not at point " + itoa(plan.point) + " (at " + itoa(member.NowPoint) + ")", nil
	}
	// The battle button is drawn only on field points (a camp shows Rest): a road battle at a
	// camp is a stale or forged request.
	if plan.bossEncID == "" {
		if isRunCampPoint(run, plan.point) {
			return "point " + itoa(plan.point) + " is a camp", nil
		}
		return "", nil
	}
	bosses, err := gmeraid.LoadBosses(ctx, theDb(), run.ID)
	if err != nil {
		return "", err
	}
	for i := range bosses {
		boss := &bosses[i]
		if boss.MissionBossID != plan.bossEncID {
			continue
		}
		if boss.BodyHp() <= 0 {
			return "boss already down", nil
		}
		if boss.Point != plan.point {
			return "boss is at point " + itoa(boss.Point), nil
		}
		return "", nil
	}
	return "unknown boss " + plan.bossEncID, nil
}

// bumpEncounter is bumpEncounter(csv, bossId), "missionBossId:count,..." (5soj5vGI) with one
// more battle against bossId.
func bumpEncounter(csv, bossID string) string {
	out := ""
	found := false
	start := 0
	for start < len(csv) {
		end := len(csv)
		if i := strings.IndexByte(csv[start:], ','); i >= 0 {
			end = start + i
		}
		entry := csv[start:end]
		colon := strings.IndexByte(entry, ':')
		start = end + 1
		if colon < 0 {
			continue
		}
		count := atoll(entry[colon+1:])
		if entry[:colon] == bossID {
			count++
			found = true
		}
		if out != "" {
			out += ","
		}
		out += entry[:colon] + ":" + itoa(count)
	}
	if !found {
		if out != "" {
			out += ","
		}
		out += bossID + ":1"
	}
	return out
}

// kMaxBankedDropsChars: the text of the drops set aside per member stops growing beyond it
// (payDrops only pays 20 rows anyway).
const kMaxBankedDropsChars int64 = 1024

// sanitizeDrops is sanitizeDrops(raw), keeps only the well-formed "itemId:count" pairs of a
// drop list from the client, at most 20.
func sanitizeDrops(raw string) string {
	digits := func(text string) bool {
		if text == "" || len(text) > 9 {
			return false
		}
		for i := 0; i < len(text); i++ {
			if text[i] < '0' || text[i] > '9' {
				return false
			}
		}
		return true
	}
	out := ""
	rows := 0
	start := 0
	for start <= len(raw) && rows < 20 {
		end := len(raw)
		if i := strings.IndexByte(raw[start:], ','); i >= 0 {
			end = start + i
		}
		entry := raw[start:end]
		if colon := strings.IndexByte(entry, ':'); colon >= 0 && digits(entry[:colon]) && digits(entry[colon+1:]) {
			if out != "" {
				out += ","
			}
			out += entry
			rows++
		}
		start = end + 1
	}
	return out
}

// partyWiped is partyWiped(rows), true when every own unit reported by the battle is at 0 HP.
func partyWiped(rows []gmeraid.PartyRow) bool {
	anyOwn := false
	for _, row := range rows {
		if row.FriendID != "" {
			continue
		}
		anyOwn = true
		if row.Hp > 0 {
			return false
		}
	}
	return anyOwn
}

// reportOwnsParty is reportOwnsParty(call, member): does this report speak for the squad now?
// A battle report (yL3Yrf1M sent) only while its serial is the member's open battle; the
// field form carries none.
func reportOwnsParty(call *fieldCall, member *gmeraid.RunMember) bool {
	serial := call.req.Text("yL3Yrf1M", "1kisc6IF")
	if call.req.Node("yL3Yrf1M") == nil {
		return true
	}
	return member != nil && member.BattleSerial != 0 && serial == itoa(member.BattleSerial)
}

// applyBattleReport is applyBattleReport(call, member), shared by UpdateProgress and
// BattleEnd: the events (always acknowledged), and the squad when the report holds it.
func applyBattleReport(ctx context.Context, call *fieldCall) ([]packets.RaidEventAck, error) {
	userID := call.identity.UserID
	tx, err := gme.NewTransaction(ctx, theDb())
	if err != nil {
		return nil, err
	}
	defer tx.Release()
	acks, err := gmeraid.ApplyEvents(ctx, tx, *call.run, userID, gmeraid.ReadEvents(call.req))
	if err != nil {
		return nil, err
	}
	// Reloaded through the transaction: a resent BattleEnd that crosses the original must not
	// keep its (wiped) squad after the original closed the battle.
	current, err := gmeraid.LoadMember(ctx, tx, call.run.ID, userID)
	if err != nil {
		return nil, err
	}
	if reportOwnsParty(call, current) {
		if err := gmeraid.SaveParty(ctx, tx, *call.run, userID, gmeraid.ReadPartyRows(call.req)); err != nil {
			return nil, err
		}
	}
	if !gme.CommitTransaction(tx) {
		// Unacknowledged events stay queued on the client side and come back on the next turn.
		logError("Raid battle: report of " + userID + " for run " + itoa(call.run.ID) + " did not commit")
		return nil, nil
	}
	return acks, nil
}

// missionEndResp is missionEndResp(tx, call, payout), the response of MissionEnd, read
// through the payout transaction.
func missionEndResp(ctx context.Context, tx db.Database, call *fieldCall, payout gmeraid.RaidPayout) (packets.RaidMissionEndResp, error) {
	userID := call.identity.UserID
	var resp packets.RaidMissionEndResp
	if payout.FirstClear {
		resp.Result.FirstClearFlg = 1
	}
	resp.Result.FriendCnt = 0
	if call.run.Result == gmeraid.KRunWon {
		bosses, err := gmeraid.LoadBosses(ctx, tx, call.run.ID)
		if err != nil {
			return resp, err
		}
		for i := range bosses {
			for _, row := range theCache().RaidBossMst() {
				if int32(row.ID) == bosses[i].BossID && bosses[i].BodyHp() <= 0 {
					resp.Result.BossFinished = row.Name
				}
			}
		}
	}
	// A run that paid nothing still sends a blank row (type 0, which no scene lists): the
	// client keeps the last list it received.
	rewards := payout.Rewards
	if len(rewards) == 0 {
		rewards = make([]packets.RaidMissionRewardInfo, 1)
	}
	resp.Rewards = &rewards
	if payout.RcUp {
		resp.RcUp.RcUpFlg = 1
	}
	resp.RcUp.RcBefore = packets.I32Str(payout.RcBefore)
	resp.RoomMission.MissionID = call.run.MissionID
	resp.RoomMission.Result = packets.I32Str(call.run.Result)
	room, err := gmeraid.RoomResp(ctx, tx, userID, call.run.RoomID)
	if err != nil {
		return resp, err
	}
	resp.Rooms = room.Rooms
	resp.Members = room.Members
	raidUser, err := gmeraid.UserInfoResp(ctx, tx, userID)
	if err != nil {
		return resp, err
	}
	resp.User = raidUser.User
	resp.Permit = raidUser.Permit
	resp.Clear = raidUser.Clear
	team, err := gme.GetTeamInfo(ctx, tx, call.identity)
	if err != nil {
		return resp, err
	}
	if resp.TeamInfo, err = team.NonEmpty(); err != nil {
		return resp, err
	}
	return resp, nil
}

// olderRunToCollect is olderRunToCollect(call), the finished and uncollected run of the
// caller's room that MissionEnd names (ja39HMLq) when it is no longer the current run; nil
// when it is not theirs.
func olderRunToCollect(ctx context.Context, call *fieldCall) (*gmeraid.RaidRun, error) {
	named := gme.RaidRequestNumberOf(call.req.Node("g97TWISb"), "ja39HMLq", 0)
	if named <= 0 {
		return nil, nil
	}
	run, err := gmeraid.LoadRun(ctx, theDb(), named)
	if err != nil || run == nil || run.Result == gmeraid.KRunRunning {
		return nil, err
	}
	member, err := gmeraid.IsRoomMember(ctx, theDb(), run.RoomID, call.identity.UserID)
	if err != nil || !member {
		return nil, err
	}
	collector, err := gmeraid.LoadMember(ctx, theDb(), run.ID, call.identity.UserID)
	if err != nil || collector == nil || collector.Ended {
		return nil, err
	}
	logInfo("RaidMissionEnd: " + call.identity.UserID + " collects earlier run " + itoa(run.ID) +
		" of room " + run.RoomID)
	return run, nil
}

// recordBattleStats is recordBattleStats(userId, req), the records of a closed battle
// (zS9s5bEI): vanity figures reported by the client, bounded.
func recordBattleStats(ctx context.Context, userID string, req *gme.RaidRequest) error {
	const kStatCap int64 = 1_000_000_000_000
	value := func(key string) int64 {
		return min(max(gme.RaidRequestNumberOf(req.Node("zS9s5bEI"), key, 0), 0), kStatCap)
	}
	steps := []struct {
		write func(context.Context, db.Database, string, string, int64) error
		stat  string
		key   string
	}{
		{gmeraid.BumpStat, gmeraid.StatCrystalB, "hoG2ieT5"},
		{gmeraid.BumpStat, gmeraid.StatCrystalH, "6PLsn8xo"},
		{gmeraid.RaiseStat, gmeraid.StatCrystalBMax, "hoG2ieT5"},
		{gmeraid.RaiseStat, gmeraid.StatCrystalHMax, "6PLsn8xo"},
		{gmeraid.RaiseStat, gmeraid.StatBattleTurnMaxDamage, "5NRJQ1LU"},
		{gmeraid.RaiseStat, gmeraid.StatBattleTurnMaxSpark, "XP06YWdT"},
		{gmeraid.BumpStat, gmeraid.StatSparkCnt, "U8uZLA34"},
		{gmeraid.BumpStat, gmeraid.StatSkillCnt, "rZQJF5G9"},
		{gmeraid.BumpStat, gmeraid.StatBattleDamage, "kqI45VU1"},
		{gmeraid.BumpStat, gmeraid.StatEscapeCnt, "E5S7XgR6"},
		{gmeraid.BumpStat, gmeraid.StatOverkillCnt, "Wnc6A31E"},
	}
	for _, step := range steps {
		if err := step.write(ctx, theDb(), userID, step.stat, value(step.key)); err != nil {
			return err
		}
	}
	return nil
}

// recordRunStats is recordRunStats(tx, userId, run), the member's records for a collected
// run: wins per class, solo or co-op, play time, the fastest.
func recordRunStats(ctx context.Context, tx db.Database, userID string, run gmeraid.RaidRun) error {
	if run.Result != gmeraid.KRunWon {
		return nil
	}
	times, err := tx.Exec(ctx,
		"SELECT started_at, ended_at, (SELECT COUNT(*) FROM raid_mission_user u WHERE u.room_mission_id = $1)"+
			" AS members FROM raid_room_mission WHERE room_mission_id = $2;",
		run.ID, run.ID)
	if err != nil {
		return err
	}
	if times.Empty() {
		return nil
	}
	playtime := max(0, times.At(0).Int64("ended_at")-times.At(0).Int64("started_at"))
	if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatWin, 1); err != nil {
		return err
	}
	kind := gmeraid.StatSingleWin
	if times.At(0).Int32("members") > 1 {
		kind = gmeraid.StatCooperationWin
	}
	if err := gmeraid.BumpStat(ctx, tx, userID, kind, 1); err != nil {
		return err
	}
	if mst := gmeraid.RunMission(run); mst != nil {
		if rcWin, ok := gmeraid.StatRcWin(int32(mst.RcID)); ok {
			if err := gmeraid.BumpStat(ctx, tx, userID, rcWin, 1); err != nil {
				return err
			}
		}
	}
	if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatPlaytime, playtime); err != nil {
		return err
	}
	if playtime > 0 {
		return gmeraid.LowerStat(ctx, tx, userID, gmeraid.StatFastestPlaytime, playtime)
	}
	return nil
}

// RaidMissionBattleStart is HANDLEF(RaidMissionBattleStart) (8UiQj0uF), the battle button
// (road battle at the current point) or a boss encounter (SP29fLtH names the boss standing
// there).
func RaidMissionBattleStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil {
		return noRun("RaidMissionBattleStart", userID), nil
	}
	run := *call.run
	mst := gmeraid.RunMission(run)
	// Already finished: the client skips the battle and goes to BattleEnd.
	if run.Result != gmeraid.KRunRunning {
		return fieldReply(ctx, userID, run, false)
	}

	plan := battlePlan{call.req.Text("2cBk5WH8", "SP29fLtH"), atoi(call.req.Text("2cBk5WH8", "qbJcuC60"))}
	// A boss met on arrival starts its battle before any poll has reported the move: the point
	// named here can be one step ahead.
	member, err := gmeraid.CatchUpMove(ctx, theDb(), run, userID, plan.point)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if member == nil || member.Ended || mst == nil {
		return noRun("RaidMissionBattleStart", userID), nil
	}
	why, err := battleRefusal(ctx, run, member, plan)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if why != "" {
		return handlers.RefuseToRetry("That battle is no longer available.",
			"RaidMissionBattleStart: "+userID+": "+why), nil
	}

	serial, err := mission.IssueMissionSerial(ctx, theDb(), call.identity, uint32(int32(mst.ID)))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	content, err := buildContent(ctx, run, mst, plan, serial)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if content == nil {
		return handlers.RefuseToRetry("This battle could not be prepared.",
			"RaidMissionBattleStart: no battle content for run "+itoa(run.ID)), nil
	}

	boss := int32(0)
	if plan.bossEncID != "" {
		boss = 1
	}
	if _, err := theDb().Exec(ctx,
		"UPDATE raid_mission_user SET battle_serial = $1, battle_boss = $2, battle_boss_id = $3, battle_point = $4"+
			" WHERE room_mission_id = $5 AND user_id = $6;",
		int64(serial), boss, plan.bossEncID, plan.point, run.ID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	if plan.bossEncID != "" {
		seen, err := theDb().Exec(ctx,
			"SELECT boss_encounters FROM raid_mission_user WHERE room_mission_id = $1 AND user_id = $2;",
			run.ID, userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		previous := ""
		if !seen.Empty() {
			previous = seen.At(0).String("boss_encounters")
		}
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_mission_user SET boss_encounters = $1 WHERE room_mission_id = $2 AND user_id = $3;",
			bumpEncounter(previous, plan.bossEncID), run.ID, userID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	against := " (route)"
	if plan.bossEncID != "" {
		against = " against boss " + plan.bossEncID
	}
	logInfo("RaidMissionBattleStart: " + userID + " opened battle " + itoa(int64(serial)) + " at point " +
		itoa(plan.point) + against)
	return battleReply(ctx, call.identity, run, content, plan, serial, call.req.Raw("9Q1Lq5FS"))
}

// RaidMissionBattleRestart is HANDLEF(RaidMissionBattleRestart) (La24KGAp),
// RaidBattleRestartScene after a forced stop in the middle of a battle; the battle itself
// resumes from the client's suspend files.
func RaidMissionBattleRestart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil {
		return noRun("RaidMissionBattleRestart", userID), nil
	}
	run := *call.run
	member, err := gmeraid.LoadMember(ctx, theDb(), run.ID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	mst := gmeraid.RunMission(run)
	serial := call.req.Text("yL3Yrf1M", "1kisc6IF")
	if member == nil || mst == nil || member.BattleSerial == 0 || serial != itoa(member.BattleSerial) {
		return handlers.RefuseToRetry("That battle has already ended.",
			"RaidMissionBattleRestart: serial '"+serial+"' is not the open battle of "+userID), nil
	}
	if run.Result != gmeraid.KRunRunning {
		return fieldReply(ctx, userID, run, false)
	}

	plan := battlePlan{member.BattleBossID, member.BattlePoint}
	open := uint32(member.BattleSerial)
	content, err := buildContent(ctx, run, mst, plan, open)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if content == nil {
		return handlers.RefuseToRetry("This battle could not be prepared.",
			"RaidMissionBattleRestart: no battle content for run "+itoa(run.ID)), nil
	}
	logInfo("RaidMissionBattleRestart: " + userID + " resumed battle " + itoa(int64(open)))
	return battleReply(ctx, call.identity, run, content, plan, open, "")
}

// RaidUpdateProgress is HANDLEF(RaidUpdateProgress) (7geDL5Vb), each battle turn, and after
// the effect of a field item. Acknowledges the events so that the client stops resending
// them; Result 2 in the response makes every enemy fall at the end of the turn.
func RaidUpdateProgress(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if call.run == nil {
		return noRun("RaidUpdateProgress", call.identity.UserID), nil
	}
	if _, err := gmeraid.LoadMember(ctx, theDb(), call.run.ID, call.identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	acks, err := applyBattleReport(ctx, &call)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	field, err := gmeraid.FieldResp(ctx, theDb(), call.identity.UserID, *call.run, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(acks) > 0 {
		field.Acks = &acks
	}
	return reply(&field, ""), nil
}

// RaidMissionBattleEnd is HANDLEF(RaidMissionBattleEnd) (5Ko2BjPA), back to the field. A
// wiped squad costs a heart and the squad is restored. Victory or defeat is NOT read from
// zS9s5bEI.M4NAYyc6 but from the squad's HP.
func RaidMissionBattleEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil {
		return noRun("RaidMissionBattleEnd", userID), nil
	}
	run := *call.run
	member, err := gmeraid.LoadMember(ctx, theDb(), run.ID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	serial := call.req.Text("yL3Yrf1M", "1kisc6IF")
	acks, err := applyBattleReport(ctx, &call)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// A duplicate BattleEnd (resent request) finds no open battle: acknowledged above, it
	// changes nothing else.
	if member != nil && member.BattleSerial != 0 && serial == itoa(member.BattleSerial) {
		rows := gmeraid.ReadPartyRows(call.req)
		wiped := partyWiped(rows)
		// The drops are "itemId:count,...", set aside and paid only by MissionEnd.
		drops := sanitizeDrops(call.req.Text("zS9s5bEI", "4T0Q2Bh5"))
		lost := int32(0)
		if wiped {
			lost = 1
		}
		// The serial guard makes the closing happen only once, even when a resent BattleEnd
		// crosses the original.
		closed, err := theDb().Exec(ctx,
			"UPDATE raid_mission_user SET battle_serial = 0, battle_boss = 0, battle_boss_id = '',"+
				" player_rest = MAX(player_rest - $1, 0),"+
				" drops = CASE WHEN $2 = '' OR LENGTH(drops) > $3 THEN drops WHEN drops = '' THEN $4"+
				" ELSE drops || ',' || $5 END"+
				" WHERE room_mission_id = $6 AND user_id = $7 AND battle_serial = $8;",
			lost, drops, kMaxBankedDropsChars, drops, drops, run.ID, userID, member.BattleSerial)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if closed.AffectedRows() > 0 && member.BattleBoss {
			if _, err := theDb().Exec(ctx,
				"UPDATE raid_mission_user SET boss_escape = 1 WHERE room_mission_id = $1 AND user_id = $2;",
				run.ID, userID); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		if wiped && closed.AffectedRows() > 0 {
			if _, err := theDb().Exec(ctx,
				"UPDATE raid_mission_party SET now_hp = max_hp, bb_gauge = 0, sb_gauge = 0"+
					" WHERE room_mission_id = $1 AND user_id = $2;",
				run.ID, userID); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		if closed.AffectedRows() > 0 {
			// Once per battle: the room's count of defeated monsters and the member's
			// records.
			if _, err := gmeraid.RecordKills(ctx, theDb(), run, userID, call.req.Text("zS9s5bEI", "6RxkwBv7")); err != nil {
				return handlers.HandleResult{}, err
			}
			if err := recordBattleStats(ctx, userID, call.req); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		spent := ""
		if wiped {
			spent = ": party wiped, one heart spent"
		}
		logInfo("RaidMissionBattleEnd: " + userID + " closed battle " + serial + spent)
	}

	field, err := gmeraid.FieldResp(ctx, theDb(), userID, run, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(acks) > 0 {
		field.Acks = &acks
	}
	return reply(&field, ""), nil
}

// RaidMissionEnd is HANDLEF(RaidMissionEnd) (vgin9Mf1), the result scene collects the run
// once per member. Idempotent: a second MissionEnd returns the stored response and pays
// nothing. A quick room is removed here.
func RaidMissionEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil {
		// Already collected and quick room removed: answer with the stored response of the named
		// run.
		stored, err := theDb().Exec(ctx,
			"SELECT result_json FROM raid_mission_user WHERE room_mission_id = $1 AND user_id = $2 AND ended = 1;",
			call.req.Text("g97TWISb", "ja39HMLq"), userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if !stored.Empty() && stored.At(0).String("result_json") != "" {
			body, err := events.WithCurrentBadge(ctx, theDb(), call.identity, stored.At(0).String("result_json"))
			if err != nil {
				return handlers.HandleResult{}, err
			}
			return handlers.Success(body), nil
		}
		// A member who was away when the room moved on keeps the result of that run (memberRow
		// names it): collect it now.
		if call.run, err = olderRunToCollect(ctx, &call); err != nil {
			return handlers.HandleResult{}, err
		}
		if call.run == nil {
			return noRun("RaidMissionEnd", userID), nil
		}
	}
	run := *call.run
	member, err := gmeraid.LoadMember(ctx, theDb(), run.ID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if member == nil {
		return noRun("RaidMissionEnd", userID), nil
	}
	if member.Ended {
		// Collected (or abandoned) before: never pay twice.
		if member.ResultJSON != "" {
			body, err := events.WithCurrentBadge(ctx, theDb(), call.identity, member.ResultJSON)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			return handlers.Success(body), nil
		}
		return noRun("RaidMissionEnd", userID), nil
	}
	if run.Result == gmeraid.KRunRunning {
		return handlers.RefuseToRetry("This raid is still under way.",
			"RaidMissionEnd: run "+itoa(run.ID)+" has not finished"), nil
	}

	// One transaction for the payout AND the stored response: a resent MissionEnd must find
	// either nothing paid, or the response that says what was paid.
	tx, err := gme.NewTransaction(ctx, theDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	// Claim first: only the request that flips `ended` pays. A resend that crosses finds it
	// claimed and answers with the stored response.
	claim, err := tx.Exec(ctx,
		"UPDATE raid_mission_user SET ended = 1, battle_serial = 0 WHERE room_mission_id = $1 AND user_id = $2"+
			" AND ended = 0;",
		run.ID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if claim.AffectedRows() == 0 {
		// Read through the transaction: it holds the only connection until it is destroyed.
		again, err := gmeraid.LoadMember(ctx, tx, run.ID, userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		stored := ""
		if again != nil && again.ResultJSON != "" {
			if stored, err = events.WithCurrentBadge(ctx, tx, call.identity, again.ResultJSON); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		_ = tx.Rollback()
		if stored != "" {
			return handlers.Success(stored), nil
		}
		return noRun("RaidMissionEnd", userID), nil
	}
	payout, err := gmeraid.PayRun(ctx, tx, call.identity, run)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE raid_room_member SET mission_status = 0 WHERE room_id = $1 AND user_id = $2;",
		run.RoomID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	if err := recordRunStats(ctx, tx, userID, run); err != nil {
		return handlers.HandleResult{}, err
	}
	// "Clear N Raid Quests": a won run, once per member (the claim above).
	if run.Result == gmeraid.KRunWon {
		cleared := events.ChallengeProgress{RaidClears: 1}
		if err := events.AdvanceDailyChallenges(ctx, tx, call.identity, &cleared); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if run.Quick {
		err = gmeraid.RetireQuickRoom(ctx, tx, run.RoomID)
	} else {
		err = gmeraid.SettleRoomAfterRun(ctx, tx, run.RoomID, run.ID)
	}
	if err != nil {
		return handlers.HandleResult{}, err
	}

	resp, err := missionEndResp(ctx, tx, &call, payout)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	buffer := string(packets.Marshal(&resp))
	if _, err := tx.Exec(ctx,
		"UPDATE raid_mission_user SET result_json = $1 WHERE room_mission_id = $2 AND user_id = $3;",
		buffer, run.ID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	// THE BADGES, on the live response only: a "Clear N Raid Quests" challenge that this run
	// completed lights up Missions > Challenges at once. The stored copy leaves them out;
	// resends receive fresh ones (WithCurrentBadge).
	if resp.Badge, err = events.AchievementBadge(ctx, tx, call.identity); err != nil {
		return handlers.HandleResult{}, err
	}
	live := ""
	if resp.Badge != nil {
		live = string(packets.Marshal(&resp))
	}
	if !gme.CommitTransaction(tx) {
		return handlers.RefuseToRetry("The raid result could not be saved. Please try again.",
			"RaidMissionEnd: payout of run "+itoa(run.ID)+" did not commit"), nil
	}
	first, up := "", ""
	if payout.FirstClear {
		first = ", first clear"
	}
	if payout.RcUp {
		up = ", RC up"
	}
	logInfo("RaidMissionEnd: " + userID + " collected run " + itoa(run.ID) + " (result " + itoa(run.Result) + ", " +
		itoa(len(payout.Rewards)) + " reward row(s)" + first + up + ")")
	if live != "" {
		return handlers.Success(live), nil
	}
	return handlers.Success(buffer), nil
}
