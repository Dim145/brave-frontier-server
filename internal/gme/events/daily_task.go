package events

// Port of gme/common/DailyTask.hpp and DailyTask.cpp: the daily tasks and Brave Points (the
// "Brave Points & Rewards" screen). The client reports no progress: the handlers that see
// the event (MissionEnd, UnitMix, UnitEvo, ItemMix, ArenaBattleEnd) call AdvanceDailyTask,
// and the count goes back to the client through DailyTaskMst.times_completed on the next
// read.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KDailyTaskCodes is kDailyTaskCodes, THE SIX TASK CODES THE CLIENT CAN TRACK:
//
//	AV  Arena / Frontier Hunter wins          QE  quest clears
//	VV  Vortex clears                         CM  crafts (synthesis)
//	UU  EVOLUTIONS                            PU  fusions
var KDailyTaskCodes = [...]string{"AV", "QE", "VV", "CM", "UU", "PU"}

// DailyTaskCountable is dailyTaskCountable(code): does the SERVER see the event that this
// code counts? (AV is fed by ArenaBattleEnd.)
func DailyTaskCountable(code string) bool { return code != "" }

// KDailyTasksPerDay is kDailyTasksPerDay: three slots on screen.
const KDailyTasksPerDay = 3

// kDailyTaskSpecialIDFloor bounds the Grand Gaia areas only; the space of the special modes
// (Vortex, Frontier Gate, Grand Quest) is above it.
const kDailyTaskSpecialIDFloor int32 = 100000

// DailyTaskToday is dailyTaskToday(): THE TASK DAY ROLLS OVER AT 08:00 UTC (clock
// DayClock::DailyTasks and its recorded offset).
func DailyTaskToday() int64 { return gme.CurrentDay(gme.DayClockDailyTasks) }

// DailyTaskProgress is struct DailyTaskProgress: a task as the player holds it.
type DailyTaskProgress struct {
	Key            string
	TimesCompleted int32
	Rewarded       bool
}

// areaName returns the name of an area, "Area <id>" when it has none.
func areaName(areaID int32) string {
	areas := theCache().AreaMst()
	for i := range areas {
		if int32(areas[i].AreaID) == areaID {
			if areas[i].Name != "" {
				return areas[i].Name
			}
			break
		}
	}
	return "Area " + itoa(areaID)
}

// taskRow returns the MST row of a task code, nil when the table does not offer it.
func taskRow(code string) *packets.DailyTaskMst {
	tasks := theCache().InitializeResp().DailyTasks
	for i := range tasks {
		if tasks[i].Key == code {
			return &tasks[i]
		}
	}
	return nil
}

// xorshiftNext is the next lambda of the daily draws (64-bit xorshift).
func xorshiftNext(seed *uint64) uint64 {
	*seed ^= *seed << 13
	*seed ^= *seed >> 7
	*seed ^= *seed << 17
	return *seed
}

// DailyTaskRotation is dailyTaskRotation(day): the three codes of the day: a shuffle
// seeded on the day, the same all day long without being stored. Only the codes that the
// table describes can be offered.
func DailyTaskRotation(day int64) []string {
	pool := []string{}
	for _, code := range KDailyTaskCodes {
		if DailyTaskCountable(code) && taskRow(code) != nil {
			pool = append(pool, code)
		}
	}
	if len(pool) <= KDailyTasksPerDay {
		return pool
	}

	seed := uint64(day)*6364136223846793005 + 1442695040888963407
	for i := len(pool); i > 1; i-- {
		j := xorshiftNext(&seed) % uint64(i)
		pool[i-1], pool[j] = pool[j], pool[i-1]
	}
	return pool[:KDailyTasksPerDay]
}

// DailyTaskQuestAreas is dailyTaskQuestAreas(database, identity, day): the two areas of
// the day's Quest Explorer task, taken among those where the player has ALREADY cleared a
// mission (the starting area for a save that has cleared nothing). Seeded on the day,
// specific to the player.
func DailyTaskQuestAreas(ctx context.Context, database db.Database, identity gme.UserIdentity, day int64) ([]int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT mission_id FROM user_campaign_missions"+
			" WHERE user_id = $1 AND state = 2;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	cleared := map[int32]int32{}
	for _, row := range rows.Rows() {
		missionID, ok := stoi(row.String("mission_id"))
		if !ok {
			continue
		}
		if areaID := MissionAreaID(missionID); areaID > 0 {
			cleared[areaID]++
		}
	}

	pool := make([]int32, 0, len(cleared))
	for areaID := range cleared {
		pool = append(pool, areaID)
	}
	slices.Sort(pool) // std::map: in id order

	// A save with nothing cleared is in the middle of the tutorial: the starting area.
	if len(pool) == 0 {
		for _, area := range theCache().AreaMst() {
			if area.AreaID > 0 && int32(area.AreaID) < kDailyTaskSpecialIDFloor && area.LandID > 0 {
				pool = append(pool, int32(area.AreaID))
				break
			}
		}
	}
	if len(pool) <= 2 {
		return pool, nil
	}

	slices.Sort(pool)
	seed := uint64(day)*2862933555777941757 + 3037000493
	for i := len(pool); i > 1; i-- {
		j := xorshiftNext(&seed) % uint64(i)
		pool[i-1], pool[j] = pool[j], pool[i-1]
	}
	pool = pool[:2]
	slices.Sort(pool)
	return pool, nil
}

// MissionAreaID is missionAreaId(missionId): the area of a mission (mission -> dungeon ->
// area), 0 outside the quest map (Vortex, Frontier Gate, Grand Quest).
func MissionAreaID(missionID int32) int32 {
	c := theCache()
	dungeon, ok := c.MissionQuestDungeon().Get(missionID)
	if !ok {
		return 0
	}
	for _, d := range c.DungeonMst() {
		if int32(d.DungeonID) == dungeon {
			return int32(d.AreaID)
		}
	}
	return 0
}

// LoadDailyTasks is loadDailyTasks(database, identity, day): the player's progress on the
// tasks of a day, in rotation order; a row from an earlier day reads as zero.
func LoadDailyTasks(ctx context.Context, database db.Database, identity gme.UserIdentity, day int64) ([]DailyTaskProgress, error) {
	rotation := DailyTaskRotation(day)

	out := make([]DailyTaskProgress, 0, len(rotation))
	for _, code := range rotation {
		rows, err := database.Exec(ctx,
			"SELECT times_completed, utc_day, rewarded FROM user_daily_tasks"+
				" WHERE user_id = $1 AND task_key = $2;",
			identity.UserID, code)
		if err != nil {
			return nil, err
		}

		progress := DailyTaskProgress{Key: code}
		// A stale row reads as zero without being rewritten here: this is a READ,
		// AdvanceDailyTask does the day rollover on write.
		if !rows.Empty() && rows.At(0).Int64("utc_day") == day {
			progress.TimesCompleted = rows.At(0).Int32("times_completed")
			progress.Rewarded = rows.At(0).Int32("rewarded") != 0
		}
		out = append(out, progress)
	}
	return out, nil
}

// AdvanceDailyTask is advanceDailyTask(database, identity, code, amount = 1, day =
// nullopt): counts one event for the task with this code. Does nothing when the code is not
// offered that day (can be called unconditionally). Pays the task's Brave Points only once,
// on the switch to "finished", then the all-tasks bonus of the day on the last one. day:
// the task day already checked by the caller (MissionEnd for the Quest Explorer areas);
// nil = today.
func AdvanceDailyTask(ctx context.Context, database db.Database, identity gme.UserIdentity, code string, amount int32, day *int64) error {
	if amount <= 0 || identity.UserID == "" {
		return nil
	}

	today := DailyTaskToday()
	if day != nil {
		today = *day
	}
	rotation := DailyTaskRotation(today)
	if !slices.Contains(rotation, code) {
		return nil // not offered today: nothing to advance
	}

	row := taskRow(code)
	if row == nil {
		return nil
	}

	// Review 127 (3-10): the all-tasks bonus is guarded by a READ (the count of paid tasks),
	// not by a claim. Outside a transaction, two calls that each finished a last task paid it
	// twice. A transaction passed as database is joined (the five callers hold one);
	// otherwise, the advance, the payment and the count form one.
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return err
	}
	defer tx.Release()
	database = tx

	// The day rollover happens in the counting query; a row is NEVER moved back to an
	// earlier day.
	if _, err := database.Exec(ctx,
		"INSERT INTO user_daily_tasks (user_id, task_key, times_completed, utc_day, rewarded)"+
			" VALUES ($1, $2, $3, $4, 0)"+
			" ON CONFLICT(user_id, task_key) DO UPDATE SET"+
			"   times_completed = CASE WHEN user_daily_tasks.utc_day = excluded.utc_day"+
			"                          THEN user_daily_tasks.times_completed + excluded.times_completed"+
			"                          ELSE excluded.times_completed END,"+
			"   rewarded        = CASE WHEN user_daily_tasks.utc_day = excluded.utc_day"+
			"                          THEN user_daily_tasks.rewarded ELSE 0 END,"+
			"   utc_day         = excluded.utc_day"+
			" WHERE excluded.utc_day >= user_daily_tasks.utc_day;",
		identity.UserID, code, amount, today); err != nil {
		return err
	}

	// Brave Points on the switch to "finished", only once: the UPDATE is its own guard.
	paid, err := database.Exec(ctx,
		"UPDATE user_daily_tasks SET rewarded = 1"+
			" WHERE user_id = $1 AND task_key = $2 AND utc_day = $3"+
			"   AND rewarded = 0 AND times_completed >= $4"+
			" RETURNING times_completed;",
		identity.UserID, code, today, int32(row.TaskCount))
	if err != nil {
		return err
	}
	if paid.Empty() {
		return nil
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_info SET total_brave_points = total_brave_points + $1,"+
			" avail_brave_points = avail_brave_points + $1 WHERE id = $2;",
		int32(row.TaskBravePts), identity.UserID); err != nil {
		return err
	}

	logInfo("DailyTask: " + identity.UserID + " completed " + code +
		" (" + row.Title + ") for " + itoa(int32(row.TaskBravePts)) + " BP")

	// THE ALL-TASKS BONUS (daily_task_bonus_mst): counted on rewarded, it falls on the LAST
	// completion and only there.
	rotation2 := DailyTaskRotation(today)
	done, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_daily_tasks"+
			" WHERE user_id = $1 AND utc_day = $2 AND rewarded = 1;",
		identity.UserID, today)
	if err != nil {
		return err
	}
	if !done.Empty() && done.At(0).Uint64("n") == uint64(len(rotation2)) && len(rotation2) > 0 {
		bonus := int32(theCache().InitializeResp().DailyTaskBonuses.BonusBravePoints)
		if bonus > 0 {
			if _, err := database.Exec(ctx,
				"UPDATE user_info SET total_brave_points = total_brave_points + $1,"+
					" avail_brave_points = avail_brave_points + $1 WHERE id = $2;",
				bonus, identity.UserID); err != nil {
				return err
			}
			logInfo("DailyTask: " + identity.UserID + " cleared every task today — bonus " + itoa(bonus) + " BP")
		}
	}
	return nil
}

// FillDailyTaskTables is fillDailyTaskTables(database, identity, tasks, prizes): the two
// catalogue tables with the player's state laid over them: the day's rotation (progress,
// Quest Explorer areas, BP balances repeated on every row) and the whole prize catalogue
// with their claims. The screen empties these lists before each request: every response
// that touches the Brave Points screen sends both.
func FillDailyTaskTables(ctx context.Context, database db.Database, identity gme.UserIdentity, tasks *[]packets.DailyTaskMst, prizes *[]packets.DailyTaskPrizeMst) error {
	init := theCache().InitializeResp()

	var available, lifetime int32
	rows, err := database.Exec(ctx,
		"SELECT total_brave_points, avail_brave_points FROM user_info WHERE id = $1;",
		identity.UserID)
	if err != nil {
		return err
	}
	if !rows.Empty() {
		lifetime = rows.At(0).Int32("total_brave_points")
		available = rows.At(0).Int32("avail_brave_points")
	}

	// A single day for the whole table: a read straddling 08:00 UTC cannot show the tasks
	// of one day with the areas of the other.
	today := DailyTaskToday()

	// tasks.clear(): a fresh slice (the caller's may be the cache's).
	*tasks = []packets.DailyTaskMst{}
	progress, err := LoadDailyTasks(ctx, database, identity, today)
	if err != nil {
		return err
	}
	for _, p := range progress {
		row := taskRow(p.Key)
		if row == nil {
			continue
		}
		out := *row
		out.TimesCompleted = packets.I32Int(p.TimesCompleted)

		// Quest Explorer names its two areas, in task_area_ids and in the sentence.
		if out.Key == "QE" {
			areas, err := DailyTaskQuestAreas(ctx, database, identity, today)
			if err != nil {
				return err
			}
			var ids, names strings.Builder
			for _, areaID := range areas {
				if ids.Len() > 0 {
					ids.WriteByte(',')
					names.WriteString(" & ")
				}
				ids.WriteString(itoa(areaID))
				names.WriteString(areaName(areaID))
			}
			out.AreaID = ids.String()
			if names.Len() > 0 {
				out.Desc = "Complete " + strconv.Itoa(int(out.TaskCount)) + " Missions in " + names.String()
			}
		}
		// Repeated on every row: that is where the screen reads "BP Total" and "Current".
		out.BravePoints = packets.I32Str(available)
		out.BravePointsTotal = packets.I32Str(lifetime)
		*tasks = append(*tasks, out)
	}

	claimed := map[int32]int32{}
	claims, err := database.Exec(ctx,
		"SELECT prize_id, claim_count FROM user_daily_task_claims WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return err
	}
	for _, row := range claims.Rows() {
		claimed[row.Int32("prize_id")] = row.Int32("claim_count")
	}

	*prizes = slices.Clone(init.DailyTaskPrizes)
	for i := range *prizes {
		prize := &(*prizes)[i]
		prize.CurrentClaimCount = packets.I32Int(claimed[int32(prize.ID)])
	}
	return nil
}

// DailyTaskClaimResult is enum class DailyTaskClaimResult: why a claim was rejected, or
// Ok.
type DailyTaskClaimResult int

const (
	DailyTaskClaimOk DailyTaskClaimResult = iota
	DailyTaskClaimUnknownPrize
	DailyTaskClaimNotEnoughPoints
	DailyTaskClaimAlreadyClaimed
)

// ClaimDailyTaskPrize is claimDailyTaskPrize(database, identity, prizeId): claims a prize
// and sends it to the Presents box. A TIER (milestone_prize) waits for total_brave_points
// to reach its threshold and spends nothing; an ORDINARY prize spends brave_points_cost
// from avail_brave_points, up to max_claim_count times. database: the transaction (debit,
// count and present together).
func ClaimDailyTaskPrize(ctx context.Context, database db.Database, identity gme.UserIdentity, prizeID int32) (DailyTaskClaimResult, error) {
	catalogue := theCache().InitializeResp().DailyTaskPrizes
	i := slices.IndexFunc(catalogue, func(row packets.DailyTaskPrizeMst) bool { return int32(row.ID) == prizeID })
	if i < 0 {
		logWarn("DailyTaskClaimReward: " + identity.UserID + " asked for prize " + itoa(prizeID) +
			", which is not in the catalogue")
		return DailyTaskClaimUnknownPrize, nil
	}
	prize := &catalogue[i]

	held, err := database.Exec(ctx,
		"SELECT claim_count FROM user_daily_task_claims WHERE user_id = $1 AND prize_id = $2;",
		identity.UserID, prizeID)
	if err != nil {
		return 0, err
	}
	var already int64
	if !held.Empty() {
		already = held.At(0).Int64("claim_count")
	}
	if already >= int64(prize.MaxClaimCount) {
		return DailyTaskClaimAlreadyClaimed, nil
	}

	if prize.MilestonePrize {
		// On the LIFETIME total, without spending anything.
		rows, err := database.Exec(ctx,
			"SELECT total_brave_points FROM user_info"+
				" WHERE id = $1 AND total_brave_points >= $2;",
			identity.UserID, int32(prize.BravePointsCost))
		if err != nil {
			return 0, err
		}
		if rows.Empty() {
			return DailyTaskClaimNotEnoughPoints, nil
		}
	} else {
		spent, err := database.Exec(ctx,
			"UPDATE user_info SET avail_brave_points = avail_brave_points - $1"+
				" WHERE id = $2 AND avail_brave_points >= $1 RETURNING avail_brave_points;",
			int32(prize.BravePointsCost), identity.UserID)
		if err != nil {
			return 0, err
		}
		if spent.Empty() {
			return DailyTaskClaimNotEnoughPoints, nil
		}
	}

	if _, err := database.Exec(ctx,
		"INSERT INTO user_daily_task_claims (user_id, prize_id, claim_count) VALUES ($1, $2, 1)"+
			" ON CONFLICT(user_id, prize_id) DO UPDATE SET claim_count = claim_count + 1;",
		identity.UserID, prizeID); err != nil {
		return 0, err
	}

	// To the PRESENTS BOX: present_type is already its vocabulary.
	target := ""
	if prize.RewardID != 0 {
		target = itoa(int32(prize.RewardID))
	}
	title := prize.Title
	if title == "" {
		title = "Brave Points reward"
	}
	if err := gme.AddUserPresent(ctx, database, identity, int32(prize.PresentType), target,
		int32(prize.RewardCount), 0, title, 0); err != nil {
		return 0, err
	}

	how := "for "
	if prize.MilestonePrize {
		how = "at milestone "
	}
	logInfo("DailyTaskClaimReward: " + identity.UserID + " claimed prize " + itoa(prizeID) +
		" (" + prize.Title + ") " + how + itoa(int32(prize.BravePointsCost)) + " BP")
	return DailyTaskClaimOk, nil
}
