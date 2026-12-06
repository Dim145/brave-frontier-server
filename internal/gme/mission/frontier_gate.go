package mission

// Port of gme/common/FrontierGate.hpp: the state of a Frontier Gate run and its end,
// shared by the battles (MissionStart / MissionEnd) and the abandonment
// (FrontierGateEnd).
//
// A run is a series of battles; the client keeps its floors and its score from one
// battle to the next only if the server gives them back (eIQ79KO2 is the only one to set
// the progress, the current score and the support). Each Frontier Gate MissionEnd is
// therefore stored on the run's row, sent back, and given back to the next battle in its
// MissionStart.
//
// Rewards are paid AS SOON AS the run reaches them (each battle checks): an abandoned
// run keeps what it has passed. Each row of F_FROGATE_REWARD_MST pays once per player
// (cond_type 1 by floors, 2 by score).

import (
	"context"
	"math"
	"slices"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// FrontierRun is struct FrontierRun, the run as the server holds it
// (user_frontier_gate_run).
type FrontierRun struct {
	GateID    int32
	SupportID int32
	Score     int64    // current score of the run (PYbfxpTp)
	Progress  int32    // floors passed (pG2n1A28)
	Note      string   // bonus counts (7cev0fzQ)
	OdInfo    string   // overdrive (H7f9NAXu)
	Paid      []string // rewards already paid on this run

	// What PayFrontierRewards credited, so that the response refreshes these client
	// caches. Not persisted.
	TokensChanged  bool // event tokens (l234vdKs)
	TicketsChanged bool // V2 summon tickets (a3d5d12i)
}

// LoadFrontierRun is loadFrontierRun(database, identity): the player's open run; false
// without a run (std::nullopt).
func LoadFrontierRun(ctx context.Context, database db.Database, identity gme.UserIdentity) (FrontierRun, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT frogate_id, sel_support_id, run_score, run_progress, run_note, run_od_info,"+
			" run_rewards FROM user_frontier_gate_run WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return FrontierRun{}, false, err
	}
	if rows.Empty() {
		return FrontierRun{}, false, nil
	}

	row := rows.At(0)
	run := FrontierRun{
		GateID:    row.Int32("frogate_id"),
		SupportID: row.Int32("sel_support_id"),
		Score:     row.Int64("run_score"),
		Progress:  row.Int32("run_progress"),
		Note:      row.String("run_note"),
		OdInfo:    row.String("run_od_info"),
	}
	for _, id := range getlineSplit(row.String("run_rewards"), ',') {
		if id != "" {
			run.Paid = append(run.Paid, id)
		}
	}
	return run, true, nil
}

// FrontierGateMission reports whether missionID is a mission of the dungeon of gate gateID
// (F_FROGATE_MST dungeon_id), the only kind of battle that advances its run.
//
// Intended deviation (review 127, 3-1): the C++ copied the eIQ79KO2 block of any MissionEnd
// into the open run, even that of a mission outside the gate (a 0-energy mission, for
// example).
func FrontierGateMission(gateID int32, missionID uint32) bool {
	c := theCache()
	for _, gate := range c.FrontierGateMst() {
		if int32(gate.ID) != gateID {
			continue
		}
		missions, ok := c.MissionsByDungeon().Get(int32(gate.DungeonID))
		return ok && slices.Contains(missions, int32(missionID))
	}
	return false
}

// MissionBattleCount returns battle_count (69vnphig) of the mission in mission_mst, the
// number of waves of its battle; 0 without a row.
func MissionBattleCount(missionID uint32) int32 {
	for _, mission := range theCache().MissionMst() {
		if uint32(mission.ID) == missionID {
			return int32(mission.BattleCount)
		}
	}
	return 0
}

// ApplyFrontierReport updates the run with the floors and the score that a MissionEnd
// announces (eIQ79KO2), bounded to what a battle of waves waves can do. Returns true when
// an announced value was bounded.
//
// Intended deviation (review 127, 3-1): the C++ copies the announced score and floors as
// is, and PayFrontierRewards immediately pays each threshold reached. A forged MissionEnd
// (999 floors) therefore paid the whole gate at once. The client computes the floors like
// this: those from before (given back by MissionStart), plus the order of the wave
// reached, minus 1 on a defeat (FrontierBattleInfo, net/frontier_gate.kdl). A wave is a
// floor. A battle of N waves therefore advances the run by at most N floors (N on a defeat
// too, to be safe), and never moves it back. The announced score is the one from before
// plus that of the battle: it never goes down either. It has no upper bound: no capture
// measures the score of a battle, and that of the practice gates comes from damage (up to
// 30,000,000 points in a 3-wave mission, gate 10).
func ApplyFrontierReport(run *FrontierRun, score int64, progress, waves int32) bool {
	bounded := false
	if most := int64(run.Progress) + int64(max(waves, 1)); int64(progress) > most {
		progress, bounded = int32(min(most, math.MaxInt32)), true
	}
	if progress < run.Progress {
		progress, bounded = run.Progress, true
	}
	if score < run.Score {
		score, bounded = run.Score, true
	}
	run.Progress, run.Score = progress, score
	return bounded
}

// StoreFrontierRun is storeFrontierRun(database, identity, run): stores what a Frontier
// Gate MissionEnd announced about the run.
func StoreFrontierRun(ctx context.Context, database db.Database, identity gme.UserIdentity, run *FrontierRun) error {
	_, err := database.Exec(ctx,
		"UPDATE user_frontier_gate_run SET run_score = $1, run_progress = $2, run_note = $3,"+
			" run_od_info = $4 WHERE user_id = $5;",
		run.Score, run.Progress, run.Note, run.OdInfo, identity.UserID)
	return err
}

// FrontierBestScore is frontierBestScore(database, identity, gateId): the player's best
// score on a gate (0 before the end of the first run).
func FrontierBestScore(ctx context.Context, database db.Database, identity gme.UserIdentity, gateID int32) (int64, error) {
	rows, err := database.Exec(ctx,
		"SELECT score FROM user_frontier_gates WHERE user_id = $1 AND frogate_id = $2;",
		identity.UserID, gateID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}
	return rows.At(0).Int64("score"), nil
}

// FrontierBattleInfoOf is frontierBattleInfo(run, bestScore): the eIQ79KO2 block of a
// run: where the next battle starts from. The support is sent only if it was chosen (the
// client makes an id of it with StrToInt: a 0 would name support "0").
func FrontierBattleInfoOf(run *FrontierRun, bestScore int64) packets.FrontierBattleInfo {
	info := packets.FrontierBattleInfo{
		HighScore: packets.I64Str(bestScore),
		Note:      run.Note,
		Progress:  packets.I32Str(run.Progress),
		OdInfo:    run.OdInfo,
		NowScore:  packets.I64Str(run.Score),
	}
	if run.SupportID != 0 {
		info.SupportID = packets.Ptr(itoa(run.SupportID))
	}
	return info
}

// FrontierGrade is frontierGrade(score): the result grade of a run, "1" (D) to "7"
// (SSS), on the Frontier Hunter scale (F_CHLNG_MISSION_GRADE_MST_Ver1); for display
// only.
func FrontierGrade(score int64) string {
	kGradeFloor := [7]int64{0, 50_000, 150_000, 250_000, 400_000, 550_000, 700_000}
	grade := 1
	for i := 0; i < 7; i++ {
		if score >= kGradeFloor[i] {
			grade = i + 1
		}
	}
	return itoa(grade)
}

// FrontierResult is struct FrontierResult, what a finished run gives back to the result
// scene.
type FrontierResult struct {
	End     packets.FrontierEndInfo
	Rewards []packets.FrontierResRewardInfo
	// The currency lists that the payment touched.
	TokensChanged  bool
	TicketsChanged bool
}

// frontierGateRewards is detail::frontierGateRewards(gateId): the floor (cond_type 1) and
// score (2) rewards of the gate, smallest threshold first. cond_type 8001 (FG+) is left
// out, as in the client's list.
func frontierGateRewards(gateID int32) []*packets.FrontierGateRewardMst {
	var rewards []*packets.FrontierGateRewardMst
	all := theCache().FrontierGateRewardMst()
	for i := range all {
		reward := &all[i]
		if int32(reward.FrogateID) == gateID && (reward.CondType == 1 || reward.CondType == 2) {
			rewards = append(rewards, reward)
		}
	}
	util.Sort(rewards, func(a, b *packets.FrontierGateRewardMst) bool {
		if a.CondType != b.CondType {
			return a.CondType < b.CondType
		}
		if a.CondParam != b.CondParam {
			return a.CondParam < b.CondParam
		}
		return a.RewardID < b.RewardID
	})
	return rewards
}

// joinIds is detail::joinIds(ids): the ids joined by commas in numeric order (length,
// then text).
func joinIds(ids []string) string {
	sorted := append([]string(nil), ids...)
	util.Sort(sorted, func(a, b string) bool {
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	return strings.Join(sorted, ",")
}

// frontierRewardEntry is detail::frontierRewardEntry(reward): a QXFCkE67 row for a
// reward paid to the run.
func frontierRewardEntry(reward *packets.FrontierGateRewardMst) packets.FrontierResRewardInfo {
	entry := packets.FrontierResRewardInfo{
		TarType:     reward.PresentType,
		TarID:       reward.TargetID,
		TarCnt:      packets.I32Str(max(int32(reward.TargetCnt), 1)),
		TarParam:    reward.TargetParam,
		RewardType:  reward.CondType,
		RewardParam: itoa(int32(reward.CondParam)),
	}
	// Currency is credited on the spot; the rest waits in the Presents box.
	switch reward.PresentType {
	case 3, 8, 11, 8000, 8001, 8004:
		entry.PresentFlg = 0
	default:
		entry.PresentFlg = 1
	}
	return entry
}

// PayFrontierRewards is payFrontierRewards(database, identity, run): pays every reward
// that the run has now reached and that has not been paid yet. Zel, karma, gems, tokens
// (8004) and tickets (8000, 8001) are credited right away; the rest goes to the Presents
// box. Returns the number of rewards paid by this call.
func PayFrontierRewards(ctx context.Context, database db.Database, identity gme.UserIdentity, run *FrontierRun) (int, error) {
	const (
		kMaxZelKarma int64 = 99_999_999
		kMaxGems     int64 = 9_999
	)

	var got util.SortedSet[string]
	gateRows, err := database.Exec(ctx,
		"SELECT rewards_got FROM user_frontier_gates WHERE user_id = $1 AND frogate_id = $2;",
		identity.UserID, run.GateID)
	if err != nil {
		return 0, err
	}
	if !gateRows.Empty() {
		for _, id := range getlineSplit(gateRows.At(0).String("rewards_got"), ',') {
			if id != "" {
				got.Insert(id)
			}
		}
	}

	gateName := "Frontier Gate"
	for _, gate := range theCache().FrontierGateMst() {
		if int32(gate.ID) == run.GateID && gate.Name != "" {
			gateName = gate.Name
			break
		}
	}

	paid := 0
	var zel, karma, gems int64
	for _, reward := range frontierGateRewards(run.GateID) {
		rewardID := itoa(int32(reward.RewardID))
		if got.Contains(rewardID) {
			continue
		}
		var reached bool
		if reward.CondType == 1 {
			reached = run.Progress >= int32(reward.CondParam)
		} else {
			reached = run.Score >= int64(reward.CondParam)
		}
		if !reached {
			continue
		}

		count := max(int32(reward.TargetCnt), 1)
		switch reward.PresentType {
		case 3:
			zel += int64(count)
		case 11:
			karma += int64(count)
		case 8:
			gems += int64(count)
		case 8000:
			// The simple ticket counter, capped like the daily wheel.
			if _, err := database.Exec(ctx,
				"UPDATE user_info SET summon_tickets = MIN(summon_tickets + $1, 99) WHERE id = $2;",
				count, identity.UserID); err != nil {
				return 0, err
			}
		case 8001:
			if err := summon.GrantSummonTicketV2(ctx, database, identity, reward.TargetID, count); err != nil {
				return 0, err
			}
			run.TicketsChanged = true
		case 8004:
			// The gate's currency (token 8: Rift Token). An id without a name would end up as
			// an empty tile: it goes to the box, where the same guard rejects it.
			if events.IsKnownEventToken(reward.TargetID) {
				if err := events.GrantEventToken(ctx, database, identity, reward.TargetID, count); err != nil {
					return 0, err
				}
				run.TokensChanged = true
				break
			}
			if err := gme.AddUserPresent(ctx, database, identity, int32(reward.PresentType), reward.TargetID,
				count, 0, gateName+" reward", 0); err != nil {
				return 0, err
			}
		default:
			// A unit's parameter names the skill of an Elgif, '1:0:1012700' (#38).
			// Intended deviation (E40): only the Elgif. The C++ read the last field of any
			// unit: "1:1" or "1:01" (units 750003, 50612…) gave test skill 1.
			extra := int32(0)
			if reward.PresentType == 6 {
				extra = gme.ElgifRewardSkill(reward.TargetID, reward.TargetParam)
			}
			if err := gme.AddUserPresent(ctx, database, identity, int32(reward.PresentType), reward.TargetID,
				count, 0, gateName+" reward", extra); err != nil {
				return 0, err
			}
		}
		got.Insert(rewardID)
		run.Paid = append(run.Paid, rewardID)
		paid++

		kind := "score "
		if reward.CondType == 1 {
			kind = "floor "
		}
		logInfo("FrontierGate: gate " + itoa(run.GateID) + " reward " + rewardID + " reached (" +
			kind + itoa(int32(reward.CondParam)) + ") — present type " + itoa(int32(reward.PresentType)) +
			" " + reward.TargetID + " x" + itoa(count))
	}

	if paid == 0 {
		return 0, nil
	}

	if zel > 0 || karma > 0 || gems > 0 {
		// $N in order of first appearance. Intended deviation (review 127, 3-7): gems
		// capped like the other gains (E14); the C++ wrote gems = gems + n.
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)), karma = MAX(karma, MIN(karma + $3, $4)),"+
				" gems = MAX(gems, MIN(gems + $5, $6)) WHERE id = $7;",
			zel, kMaxZelKarma, karma, kMaxZelKarma, gems, kMaxGems, identity.UserID); err != nil {
			return 0, err
		}
	}

	// The gate's row records what has been paid. A new row is in state 1
	// ("available"); the best score is written at the END of the run.
	if _, err := database.Exec(ctx,
		"INSERT INTO user_frontier_gates (user_id, frogate_id, state, score, rewards_got)"+
			" VALUES ($1, $2, 1, 0, $3)"+
			" ON CONFLICT(user_id, frogate_id) DO UPDATE SET state = MAX(state, 1), rewards_got = $3;",
		identity.UserID, run.GateID, joinIds(got.Values())); err != nil {
		return 0, err
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_frontier_gate_run SET run_rewards = $1 WHERE user_id = $2;",
		joinIds(run.Paid), identity.UserID); err != nil {
		return 0, err
	}
	return paid, nil
}

// FinishFrontierRun is finishFrontierRun(database, identity, run): ends the run: pays
// what it reached on the way out, stores the best score, pays the Merit Points (1 per 100
// points, at most 1,000 per run, balance capped at 999,999) and closes the run. run is
// passed by value, as in C++.
func FinishFrontierRun(ctx context.Context, database db.Database, identity gme.UserIdentity, run FrontierRun) (FrontierResult, error) {
	const (
		kScorePerMeritPoint int64 = 100
		kMaxMeritPerRun     int64 = 1_000
		kMaxAchievePoint    int64 = 999_999 // DefineMst 1JFcDr05
	)

	run.Paid = append([]string(nil), run.Paid...)
	if _, err := PayFrontierRewards(ctx, database, identity, &run); err != nil {
		return FrontierResult{}, err
	}

	merit := min(max(run.Score/kScorePerMeritPoint, 0), kMaxMeritPerRun)
	if merit > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET achieve_point = MIN(achieve_point + $1, $2),"+
				" achieve_point_total = achieve_point_total + $1 WHERE id = $3;",
			merit, kMaxAchievePoint, identity.UserID); err != nil {
			return FrontierResult{}, err
		}
	}

	if _, err := database.Exec(ctx,
		"INSERT INTO user_frontier_gates (user_id, frogate_id, state, score) VALUES ($1, $2, 1, $3)"+
			" ON CONFLICT(user_id, frogate_id) DO UPDATE SET state = MAX(state, 1), score = MAX(score, $3);",
		identity.UserID, run.GateID, run.Score); err != nil {
		return FrontierResult{}, err
	}

	if _, err := database.Exec(ctx,
		"DELETE FROM user_frontier_gate_run WHERE user_id = $1;", identity.UserID); err != nil {
		return FrontierResult{}, err
	}

	// The result screen lists everything the run paid, by threshold.
	result := FrontierResult{TokensChanged: run.TokensChanged, TicketsChanged: run.TicketsChanged}
	var paid util.SortedSet[string]
	for _, id := range run.Paid {
		paid.Insert(id)
	}
	var zel, karma int64
	for _, reward := range frontierGateRewards(run.GateID) {
		if !paid.Contains(itoa(int32(reward.RewardID))) {
			continue
		}
		if reward.PresentType == 3 {
			zel += int64(max(int32(reward.TargetCnt), 1))
		} else if reward.PresentType == 11 {
			karma += int64(max(int32(reward.TargetCnt), 1))
		}
		result.Rewards = append(result.Rewards, frontierRewardEntry(reward))
	}

	result.End.GradeID = FrontierGrade(run.Score)
	result.End.Zel = packets.I32Str(int32(zel))
	result.End.Karma = packets.I32Str(int32(karma))
	result.End.Score = packets.I32Str(int32(min(run.Score, int64(2147483647))))
	result.End.AchievePoint = packets.I32Str(int32(min(merit, kMaxAchievePoint)))
	result.End.BonusRate = 1.0
	result.End.PrestigePoints = 0

	logInfo("FrontierGate: run on gate " + itoa(run.GateID) + " ended at " + itoa(run.Progress) +
		" floor(s), " + itoa(run.Score) + " points, grade " + result.End.GradeID + ", " +
		itoa(merit) + " merit point(s), " + itoa(len(result.Rewards)) + " reward(s) this run")

	return result, nil
}
