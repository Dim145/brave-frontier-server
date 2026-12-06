package inventory

// Port of gme/common/SummonerJournal.hpp/.cpp: the Summoner's Journal (tile 0 of the rewards
// menu). The hand-written Journal (archive_root/summoner_journal.json) is loaded at startup;
// progress comes from counters (user_journal_tasks) for actions that leave no trace, and
// from the account's STATE for the rest (deriveProgress), merged by max().

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// gJournal is g_journal, the Journal loaded once at startup.
var gJournal packets.SummonerJournalArchive

// LoadSummonerJournalArchive, loadSummonerJournalArchive(archiveRoot), loads
// archive_root/summoner_journal.json (glz::read_file_json, unknown key = error). An error is
// logged and leaves the Journal as it was.
func LoadSummonerJournalArchive(archiveRoot string) {
	if archiveRoot == "" {
		logWarn("SummonerJournal: archive_root is empty, journal not loaded")
		return
	}

	journal, err := util.LoadJSON[packets.SummonerJournalArchive](util.JoinRoot(archiveRoot, "summoner_journal.json"))
	if err != nil {
		logError("SummonerJournal: failed to load summoner_journal.json: " + err.Error())
		return
	}
	gJournal = journal

	var total, untracked, unpayable, substituted uint32
	for _, task := range gJournal.Tasks {
		total += uint32(task.Points)
		if !task.Tracked {
			untracked++
		}
		if task.PresentType == 0 {
			unpayable++
		}
		if task.Substituted {
			substituted++
		}
	}

	logInfo("SummonerJournal: loaded " + itoa(len(gJournal.Tasks)) + " mission(s) worth " +
		utoa(total) + " point(s) and " + itoa(len(gJournal.Milestones)) + " milestone(s)")

	if untracked > 0 {
		logWarn("SummonerJournal: " + utoa(untracked) + " of " + itoa(len(gJournal.Tasks)) +
			" mission(s) have no progress source yet — they display but cannot complete")
	}
	if substituted > 0 {
		logWarn("SummonerJournal: " + utoa(substituted) +
			" mission reward(s) are STAND-INS — the entity the wiki names does not" +
			" exist here; reward_note records what each should have been")
	}
	if unpayable > 0 {
		logWarn("SummonerJournal: " + utoa(unpayable) +
			" mission reward(s) are present_type 0 — the entity does not exist here," +
			" so a claim would be left unclaimed rather than paid")
	}

	if n := len(gJournal.Milestones); n > 0 && total < uint32(gJournal.Milestones[n-1].Points) {
		logError("SummonerJournal: the missions are worth " + utoa(total) +
			" point(s) but the top milestone needs " + utoa(uint32(gJournal.Milestones[n-1].Points)) +
			" — it can never be reached")
	}
}

// The archive keys of the missions that need a COUNTER (kJournalTask*).
const (
	KJournalTaskBraveSlots    = "brave_medal_slots"
	KJournalTaskUnitFusion    = "unit_fusion"
	KJournalTaskSellUnits     = "sell_units"
	KJournalTaskEvolution     = "evolution"
	KJournalTaskZelHarvest    = "zel_harvest"
	KJournalTaskKarmaHarvest  = "karma_harvest"
	KJournalTaskMetalKeys     = "metal_key_collection"
	KJournalTaskJewelKeys     = "jewel_key_collection"
	KJournalRewardReceiptType = int32(3) // kJournalRewardReceiptType: receipt_type of the rewards
)

// findTaskByKey returns the mission with key key (std::find_if), nil if none.
func findTaskByKey(key string) *packets.SummonerJournalTask {
	i := slices.IndexFunc(gJournal.Tasks, func(t packets.SummonerJournalTask) bool { return t.Key == key })
	if i < 0 {
		return nil
	}
	return &gJournal.Tasks[i]
}

// AddJournalProgress, addJournalProgress(database, identity, taskKey, amount), adds to a
// mission's progress, creating its row the first time. Capped at the target; ignored
// (warning) when the archive does not have this mission: the game action in progress must
// not fail for a renamed key.
func AddJournalProgress(ctx context.Context, database db.Database, identity gme.UserIdentity, taskKey string, amount int32) error {
	task := findTaskByKey(taskKey)
	if task == nil {
		logWarn("SummonerJournal: no mission keyed '" + taskKey + "' — progress dropped")
		return nil
	}

	if _, err := database.Exec(ctx,
		"INSERT INTO user_journal_tasks (user_id, task_key, progress)"+
			" VALUES ($1, $2, MIN($3, $4))"+
			" ON CONFLICT(user_id, task_key) DO UPDATE SET"+
			" progress = MIN(progress + $3, $4);",
		identity.UserID, taskKey, amount, int32(uint32(task.Target))); err != nil {
		return err
	}

	logInfo("SummonerJournal: " + identity.UserID + " +" + itoa(amount) +
		" on '" + taskKey + "' (target " + utoa(uint32(task.Target)) + ")")
	return nil
}

// deriveProgress is deriveProgress(database, identity), the progress READABLE FROM THE
// account's STATE (squad, favorites, town levels, syntheses, quests…), which makes these
// missions retroactive.
func deriveProgress(ctx context.Context, database db.Database, identity gme.UserIdentity) (map[string]int32, error) {
	out := map[string]int32{}

	scalar := func(sql string) (int32, error) {
		rows, err := database.Exec(ctx, sql, identity.UserID)
		if err != nil {
			return 0, err
		}
		if rows.Empty() || rows.At(0).At(0).IsNull() {
			return 0, nil
		}
		return rows.At(0).At(0).Int32(), nil
	}
	set := func(key, sql string) error {
		v, err := scalar(sql)
		out[key] = v
		return err
	}

	// Squad 0 of type 1 is the active squad.
	if err := set("squad_up",
		"SELECT COUNT(*) FROM user_decks WHERE user_id = $1 AND deck_type = 1 AND deck_num = 0;"); err != nil {
		return nil, err
	}
	if err := set("add_favorite",
		"SELECT COUNT(*) FROM user_units WHERE user_id = $1 AND favorite_flg = 1;"); err != nil {
		return nil, err
	}
	if err := set("equip_sphere",
		"SELECT COUNT(*) FROM user_equip_items WHERE user_id = $1;"); err != nil {
		return nil, err
	}

	// The two quest missions read the same total and differ only by their target.
	cleared, err := scalar("SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions WHERE user_id = $1;")
	if err != nil {
		return nil, err
	}
	out["clear_main_quests_i"] = cleared
	out["clear_main_quests_ii"] = cleared

	if err := set("synthesis_i",
		"SELECT COALESCE(SUM(craft_count), 0) FROM user_recipe_crafts"+
			" WHERE user_id = $1 AND recipe_id = 1009;"); err != nil {
		return nil, err
	}

	// Town tiles and buildings report their LEVEL as progress.
	type keyed struct {
		key string
		id  int32
	}
	for _, loc := range []keyed{
		{"upgrade_mountain", 1}, {"upgrade_river", 2},
		{"upgrade_farm", 3}, {"upgrade_forest", 4},
	} {
		rows, err := database.Exec(ctx,
			"SELECT lv FROM user_town_locations WHERE user_id = $1 AND location_id = $2;",
			identity.UserID, loc.id)
		if err != nil {
			return nil, err
		}
		out[loc.key] = 0
		if !rows.Empty() {
			out[loc.key] = rows.At(0).Int32("lv")
		}
	}

	for _, fac := range []keyed{
		{"upgrade_facility_i", 2},   // synthesis house, target 8
		{"upgrade_facility_ii", 1},  // sphere house, target 6
		{"upgrade_facility_iii", 1}, // sphere house again, target 12
	} {
		rows, err := database.Exec(ctx,
			"SELECT lv FROM user_town_facilities WHERE user_id = $1 AND facility_id = $2;",
			identity.UserID, fac.id)
		if err != nil {
			return nil, err
		}
		out[fac.key] = 0
		if !rows.Empty() {
			out[fac.key] = rows.At(0).Int32("lv")
		}
	}

	if err := set("friendship", "SELECT COUNT(*) FROM user_friends WHERE user_id = $1;"); err != nil {
		return nil, err
	}
	// "Receive 3 Honor gifts from friends": received separates a claimed gift.
	if err := set("friend_gifts",
		"SELECT COUNT(*) FROM user_gifts WHERE user_id = $1 AND received <> 0;"); err != nil {
		return nil, err
	}
	// The LIFETIME total of Merit Points: spending does not make it go back.
	if err := set("randall_missions",
		"SELECT COALESCE(achieve_point_total, 0) FROM user_info WHERE id = $1;"); err != nil {
		return nil, err
	}

	// Spheres and potions crafted, by recipe.
	for _, rec := range []keyed{
		{"forge_sphere_i", 2005},   // Famous Blade (item 30000)
		{"forge_sphere_ii", 2006},  // Holy Blade (item 30001)
		{"forge_sphere_iii", 2028}, // Muramasa (item 31000)
		{"synthesis_ii", 1036},     // Revive (item 22400)
	} {
		rows, err := database.Exec(ctx,
			"SELECT COALESCE(SUM(craft_count), 0) AS n FROM user_recipe_crafts"+
				" WHERE user_id = $1 AND recipe_id = $2;",
			identity.UserID, rec.id)
		if err != nil {
			return nil, err
		}
		out[rec.key] = 0
		if !rows.Empty() {
			out[rec.key] = rows.At(0).Int32("n")
		}
	}

	// Parades and Trials, by the missions that make them up.
	for _, missionSet := range [][2]string{
		{"metal_parade", "'100600','100602','100603','100604','100605','100606','100607'"},
		{"super_metal_parade", "'100601','100608','100609','100610','100611','100612','100613'"},
		{"mega_metal_parade", "'100614'"},
		{"jewel_parade", "'100650'"},
		{"super_jewel_parade", "'100651'"},
		{"mega_jewel_parade", "'100652'"},
		{"garden_of_imps", "'102920'"},
		{"summoners_research_lab", "'8380000'"},
	} {
		if err := set(missionSet[0], "SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions"+
			" WHERE user_id = $1 AND mission_id IN ("+missionSet[1]+");"); err != nil {
			return nil, err
		}
	}

	// Vortex quests: the rotating slice that the cache gathers.
	if vortex := theCache().VortexMissions(); !vortex.Empty() {
		ids := ""
		for id := range vortex.All() {
			if ids == "" {
				ids += "'"
			} else {
				ids += ",'"
			}
			ids += itoa(id) + "'"
		}
		n, err := scalar("SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions" +
			" WHERE user_id = $1 AND mission_id IN (" + ids + ");")
		if err != nil {
			return nil, err
		}
		out["daily_vortex_mission"] = n
		out["vortex_special_events"] = n
	}

	return out, nil
}

// milestoneKey is milestoneKey(milestoneId), the storage key of a milestone in
// user_journal_tasks.
func milestoneKey(milestoneID string) string { return "milestone:" + milestoneID }

// optionalTargetID is target_id == 0 ? "" : std::to_string(target_id).
func optionalTargetID(targetID packets.U32Int) string {
	if targetID == 0 {
		return ""
	}
	return utoa(uint32(targetID))
}

// ClaimJournalMilestones, claimJournalMilestones(database, identity), claims every
// milestone the points have reached (request 3a83iY3r names no milestone). Returns the ids
// paid by THIS call, which the caller passes to BuildSummonerJournal.
func ClaimJournalMilestones(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]string, error) {
	var paidIDs []string
	journal, err := BuildSummonerJournal(ctx, database, identity, nil)
	if err != nil {
		return nil, err
	}
	points := int32(journal.UserInfo.Points)

	for _, milestone := range gJournal.Milestones {
		if points < int32(uint32(milestone.Points)) {
			continue
		}

		key := milestoneKey(milestone.MilestoneID)
		read, err := db.DatabaseInterface.Read(ctx, database, "user_journal_tasks",
			db.Data("claimed"),
			db.Lookup("user_id", identity.UserID),
			db.Lookup("task_key", key))
		if err != nil {
			return nil, err
		}
		rows := read.Data
		if !rows.Empty() && rows.At(0).Int32("claimed") != 0 {
			continue
		}

		// Marked first, paid next; this query is what claims (#166).
		marked, err := database.Exec(ctx,
			"INSERT INTO user_journal_tasks (user_id, task_key, progress, claimed)"+
				" VALUES ($1, $2, $3, 1)"+
				" ON CONFLICT(user_id, task_key) DO UPDATE SET claimed = 1"+
				" WHERE user_journal_tasks.claimed = 0;",
			identity.UserID, key, int32(uint32(milestone.Points)))
		if err != nil {
			return nil, err
		}
		if marked.AffectedRows() == 0 {
			continue
		}

		if err := gme.AddUserPresent(ctx, database, identity,
			int32(uint32(milestone.PresentType)),
			optionalTargetID(milestone.TargetID),
			int32(uint32(milestone.TargetCnt)),
			KJournalRewardReceiptType,
			"Journal Milestone "+utoa(uint32(milestone.Points)), 0); err != nil {
			return nil, err
		}

		logInfo("SummonerJournal: " + identity.UserID + " claimed milestone " +
			utoa(uint32(milestone.Points)) + " (" + milestone.RewardNote + ")")
		paidIDs = append(paidIDs, milestone.MilestoneID)
	}

	return paidIDs, nil
}

// ClaimJournalTask, claimJournalTask(database, identity, taskId), claims a finished mission:
// marks it claimed then puts its reward in the Presents box. Rejects an unfinished or
// already claimed mission. True if THIS call put a reward on hold.
func ClaimJournalTask(ctx context.Context, database db.Database, identity gme.UserIdentity, taskID string) (bool, error) {
	i := slices.IndexFunc(gJournal.Tasks, func(t packets.SummonerJournalTask) bool { return t.TaskID == taskID })
	if i < 0 {
		logWarn("SummonerJournal: claim for unknown task_id '" + taskID + "'")
		return false, nil
	}
	task := &gJournal.Tasks[i]

	read, err := db.DatabaseInterface.Read(ctx, database, "user_journal_tasks",
		db.Data("progress"),
		db.Data("claimed"),
		db.Lookup("user_id", identity.UserID),
		db.Lookup("task_key", task.Key))
	if err != nil {
		return false, err
	}
	rows := read.Data

	claimed := int32(0)
	if !rows.Empty() {
		claimed = rows.At(0).Int32("claimed")
	}

	// DERIVED progress counts too: display and claiming go through the same merge.
	derived, err := deriveProgress(ctx, database, identity)
	if err != nil {
		return false, err
	}
	stored := int32(0)
	if !rows.Empty() {
		stored = rows.At(0).Int32("progress")
	}
	progress := max(stored, derived[task.Key])

	if progress < int32(uint32(task.Target)) || claimed != 0 {
		logWarn("SummonerJournal: refusing claim of '" + task.Key + "' — progress " +
			itoa(progress) + "/" + utoa(uint32(task.Target)) + ", claimed " + itoa(claimed))
		return false, nil
	}

	// Marked BEFORE payment, by an INSERT-or-update (a derived mission has no row) which IS
	// the claim (#166).
	marked, err := database.Exec(ctx,
		"INSERT INTO user_journal_tasks (user_id, task_key, progress, claimed)"+
			" VALUES ($1, $2, $3, 1)"+
			" ON CONFLICT(user_id, task_key) DO UPDATE SET claimed = 1"+
			" WHERE user_journal_tasks.claimed = 0;",
		identity.UserID, task.Key, progress)
	if err != nil {
		return false, err
	}
	if marked.AffectedRows() == 0 {
		logWarn("SummonerJournal: refusing claim of '" + task.Key +
			"' — already claimed by a request in flight")
		return false, nil
	}

	// Directly into the Presents box.
	if err := gme.AddUserPresent(ctx, database, identity,
		int32(uint32(task.PresentType)),
		optionalTargetID(task.TargetID),
		int32(uint32(task.TargetCnt)),
		KJournalRewardReceiptType,
		task.Name, 0); err != nil {
		return false, err
	}

	msg := "SummonerJournal: " + identity.UserID + " claimed '" + task.Key +
		"' (+" + utoa(uint32(task.Points)) + " pts), queued " + task.RewardNote
	if task.Substituted {
		msg += " [STAND-IN]"
	}
	logInfo(msg)
	return true, nil
}

// BuildSummonerJournal, buildSummonerJournal(database, identity, announceMilestones = {}),
// builds the whole Journal response: the three MSTs (missions, milestones, rewards) and the
// player's three lists. r3D28bqW is an ANNOUNCEMENT QUEUE: only the milestones paid by this
// request (announceMilestones) appear in it.
func BuildSummonerJournal(ctx context.Context, database db.Database, identity gme.UserIdentity, announceMilestones []string) (packets.SummonerJournalInfoResp, error) {
	var resp packets.SummonerJournalInfoResp

	type progressClaim struct{ progress, claimed int32 }
	stored := map[string]progressClaim{}
	read, err := db.DatabaseInterface.Read(ctx, database, "user_journal_tasks",
		db.Data("task_key"),
		db.Data("progress"),
		db.Data("claimed"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return resp, err
	}
	for _, row := range read.Data.Rows() {
		stored[row.String("task_key")] = progressClaim{row.Int32("progress"), row.Int32("claimed")}
	}

	derived, err := deriveProgress(ctx, database, identity)
	if err != nil {
		return resp, err
	}

	earned := int32(0)
	allTasksClaimed := true
	allMilestonesClaimed := true

	for _, task := range gJournal.Tasks {
		resp.Tasks = append(resp.Tasks, packets.SummonerJournalTaskMst{
			TaskID:       task.TaskID,
			Name:         task.Name,
			Instructions: task.Instructions,
			LockedLevel:  0,
			UnlockType:   0,
			UnlockValue:  0,
			// progress is the TARGET and value the reward in points (setSummonerJournalList).
			Progress:     packets.I32Int(int32(uint32(task.Target))),
			Value:        packets.I32Int(int32(uint32(task.Points))),
			TargetScreen: packets.I32Int(int32(uint32(task.TargetScreen))),
		})

		// present_id IS THE REWARDED ENTITY (createThumbnailBack), not a row id.
		resp.Rewards = append(resp.Rewards, packets.SummonerJournalRewardsMst{
			TaskID:      task.TaskID,
			PresentID:   optionalTargetID(task.TargetID),
			TargetParam: "",
			Message:     task.RewardNote,
			PresentType: packets.I32Int(int32(uint32(task.PresentType))),
			TargetCnt:   packets.I32Int(int32(uint32(task.TargetCnt))),
		})

		found, haveFound := stored[task.Key]
		progress := min(max(found.progress, derived[task.Key]), int32(uint32(task.Target)))
		claimed := int32(0)
		if haveFound {
			claimed = found.claimed
		}
		complete := progress >= int32(uint32(task.Target))

		if claimed != 0 {
			earned += int32(uint32(task.Points))
		} else {
			allTasksClaimed = false
		}

		// A CLAIMED mission leaves the list.
		if claimed != 0 {
			continue
		}

		// claim_status 0: a reward is waiting (Receive button); only a finished, unclaimed
		// mission offers it.
		claimStatus := int32(1)
		if complete && claimed == 0 {
			claimStatus = 0
		}
		resp.UserTasks = append(resp.UserTasks, packets.SummonerJournalUserTaskInfo{
			UserID:      identity.UserID,
			TaskID:      task.TaskID,
			Progress:    packets.I32Int(progress),
			ClaimStatus: packets.I32Int(claimStatus),
			IsAvailable: 1,
		})
	}

	for _, milestone := range gJournal.Milestones {
		resp.Milestones = append(resp.Milestones, packets.SummonerJournalMilestoneMst{
			MilestoneID: milestone.MilestoneID,
			PresentID:   optionalTargetID(milestone.TargetID),
			TargetID:    optionalTargetID(milestone.TargetID),
			TargetParam: "",
			Message:     milestone.RewardNote,
			Points:      packets.I32Int(int32(uint32(milestone.Points))),
			PresentType: packets.I32Int(int32(uint32(milestone.PresentType))),
			TargetCnt:   packets.I32Int(int32(uint32(milestone.TargetCnt))),
		})

		if ms, ok := stored[milestoneKey(milestone.MilestoneID)]; !ok || ms.claimed == 0 {
			allMilestonesClaimed = false
		}
	}

	for _, id := range announceMilestones {
		resp.UserMilestones = append(resp.UserMilestones, packets.SummonerJournalUserMilestoneInfo{
			UserID:      identity.UserID,
			MilestoneID: id,
			ClaimStatus: 1,
		})
	}

	resp.UserInfo.UserID = identity.UserID
	resp.UserInfo.Points = packets.I32Int(earned)
	// The flag removes the Journal (and the rewards tile) once everything is claimed.
	if allTasksClaimed && allMilestonesClaimed {
		resp.UserInfo.JournalFlag = 0
	} else {
		resp.UserInfo.JournalFlag = 1
	}

	team, err := gme.GetTeamInfo(ctx, database, identity)
	if err != nil {
		return resp, err
	}
	if resp.TeamInfo, err = team.NonEmpty(); err != nil {
		return resp, err
	}
	return resp, nil
}
