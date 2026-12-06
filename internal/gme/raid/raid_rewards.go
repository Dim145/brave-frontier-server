package raid

// Port of gme/common/RaidRewards.hpp and RaidRewards.cpp: the payment at the end of a raid
// mission and the raid class progression.
//
// Credited at MissionEnd only: abandoning loses everything. A won run pays the zel and karma
// of RaidMissionMst in the header, and its Brave Medals (b5yeVr61) and the bag (harvested
// items) into the Presents box; the first victory records raid_clear; finishing a class-up
// mission (RaidMissionMst UJTR1h5r = 1) at its own class raises the class by one and pays
// the rewards of the RaidRcMst row.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

const (
	kMaxZelKarma int64 = 99_999_999
	kMaxRc       int32 = 7
	// Present types (shared vocabulary, Present.cpp): zel, item, karma, medal.
	kPresentZel   int32 = 3
	kPresentItem  int32 = 4
	kPresentKarma int32 = 11
	kPresentMedal int32 = 12
	// RaidMissionRewardInfo reward types, as the result scenes sort them: 1 feeds the
	// zel/karma tally of page 1262 (and, at type 12, the medals scene); the materials
	// page lists 2, 5 and 6; the class-up shows 3.
	kRewardBase     int32 = 1
	kRewardMaterial int32 = 2
	kRewardRcUp     int32 = 3
)

// RaidPayout is struct RaidPayout.
type RaidPayout struct {
	FirstClear bool                            // firstClear
	RcUp       bool                            // rcUp
	RcBefore   int32                           // rcBefore
	Rewards    []packets.RaidMissionRewardInfo // rewards
}

// splitKeep is split(text, separator) of RaidRewards.cpp: the pieces from std::getline,
// empty ones kept.
func splitKeep(text string, separator byte) []string { return getlineSplit(text, separator) }

// rewardRow : rewardRow(presentType, targetId, count, rewardType).
func rewardRow(presentType int32, targetID string, count, rewardType int32) packets.RaidMissionRewardInfo {
	var row packets.RaidMissionRewardInfo
	row.PresentType = packets.I32Str(presentType)
	row.TargetID = targetID
	row.TargetCnt = packets.I32Str(count)
	row.RewardType = packets.I32Str(rewardType)
	return row
}

// payBag is payBag(database, identity, run, payout), the bag goes to the Presents box: the
// raid bag only exists during the run.
func payBag(ctx context.Context, database db.Database, identity gme.UserIdentity, run RaidRun, payout *RaidPayout) error {
	bag, err := database.Exec(ctx,
		"SELECT item_id, num FROM raid_mission_bag WHERE room_mission_id = $1 AND user_id = $2 AND num > 0"+
			" ORDER BY frame_id;",
		run.ID, identity.UserID)
	if err != nil {
		return err
	}
	for _, slot := range bag.Rows() {
		itemID := slot.String("item_id")
		num := slot.Int32("num")
		if err := gme.AddUserPresent(ctx, database, identity, kPresentItem, itemID, num, 0,
			"Raid Battle: found in the field", 0); err != nil {
			return err
		}
		payout.Rewards = append(payout.Rewards, rewardRow(kPresentItem, itemID, num, kRewardMaterial))
	}
	return nil
}

// itemExists : itemExists(itemId).
func itemExists(itemID int32) bool {
	for _, item := range theCache().ItemMst() {
		if int32(item.ID) == itemID {
			return true
		}
	}
	return false
}

// payDrops is payDrops(database, identity, run, payout), the battle loot set aside by
// BattleEnd ("itemId:count,...") to the Presents box. The client announces it: only real
// items count and each count is capped.
func payDrops(ctx context.Context, database db.Database, identity gme.UserIdentity, run RaidRun, payout *RaidPayout) error {
	const kMaxDropRows = 20
	const kMaxDropCount int32 = 99
	rows, err := database.Exec(ctx,
		"SELECT drops FROM raid_mission_user WHERE room_mission_id = $1 AND user_id = $2;", run.ID, identity.UserID)
	if err != nil {
		return err
	}
	if rows.Empty() {
		return nil
	}
	totals := &util.SortedMap[int32, int32]{}
	for _, entry := range splitKeep(rows.At(0).String("drops"), ',') {
		fields := splitKeep(entry, ':')
		if len(fields) != 2 || totals.Len() >= kMaxDropRows {
			continue
		}
		itemID := atoi(fields[0])
		count := min(max(atoi(fields[1]), 0), kMaxDropCount)
		if count > 0 && itemExists(itemID) {
			cur, _ := totals.Get(itemID)
			totals.Set(itemID, min(kMaxDropCount, cur+count))
		}
	}
	for itemID, count := range totals.All() {
		if err := gme.AddUserPresent(ctx, database, identity, kPresentItem, itoa(itemID), count, 0,
			"Raid Battle: battle drop", 0); err != nil {
			return err
		}
		payout.Rewards = append(payout.Rewards, rewardRow(kPresentItem, itoa(itemID), count, kRewardMaterial))
	}
	return nil
}

// medalExists : medalExists(medalId).
func medalExists(medalID int32) bool {
	for _, medal := range theCache().MedalMst() {
		if int32(medal.MedalID) == medalID {
			return true
		}
	}
	return false
}

// payMedals is payMedals(database, identity, mission, payout), RaidMissionMst b5yeVr61
// (unk3, "medalId:count"): the Brave Medals of a won run, paid to the Presents box.
// CoinScene (1266) looks up the medal without a null check: an unknown id is skipped.
func payMedals(ctx context.Context, database db.Database, identity gme.UserIdentity, mission *packets.RaidMissionMst, payout *RaidPayout) error {
	if len(mission.Unk3) < 2 || mission.Unk3[1] <= 0 {
		return nil
	}
	if !medalExists(mission.Unk3[0]) {
		logWarn("Raid: mission " + itoa(int32(mission.ID)) + " pays unknown medal " + itoa(mission.Unk3[0]) + ", skipped")
		return nil
	}
	medalID := itoa(mission.Unk3[0])
	if err := gme.AddUserPresent(ctx, database, identity, kPresentMedal, medalID, mission.Unk3[1], 0,
		"Raid Battle: Brave Medals", 0); err != nil {
		return err
	}
	payout.Rewards = append(payout.Rewards, rewardRow(kPresentMedal, medalID, mission.Unk3[1], kRewardBase))
	return nil
}

// payRcUp is payRcUp(database, identity, newRc, payout), RaidRcMst JQ23rIvk
// ("presentType:targetId:count:?:?,..."); only the first three fields are understood.
func payRcUp(ctx context.Context, database db.Database, identity gme.UserIdentity, newRc int32, payout *RaidPayout) error {
	for _, rc := range theCache().RaidRcMst() {
		if int32(rc.RcID) != newRc {
			continue
		}
		for _, entry := range rc.RewardInfo {
			fields := splitKeep(entry, ':')
			if len(fields) < 3 {
				continue
			}
			kind := atoi(fields[0])
			count := max(1, atoi(fields[2]))
			if err := gme.AddUserPresent(ctx, database, identity, kind, fields[1], count, 0,
				"Raid Battle: Raid Class "+itoa(newRc)+" reward", 0); err != nil {
				return err
			}
			payout.Rewards = append(payout.Rewards, rewardRow(kind, fields[1], count, kRewardRcUp))
		}
	}
	return nil
}

// PayRun is payRun(database, identity, run), pays a member's share of a finished run. In the
// caller's transaction; nothing here reads outside database.
func PayRun(ctx context.Context, database db.Database, identity gme.UserIdentity, run RaidRun) (RaidPayout, error) {
	payout := RaidPayout{RcBefore: 1}
	user, err := LoadRaidUser(ctx, database, identity.UserID)
	if err != nil {
		return payout, err
	}
	payout.RcBefore = user.Rc
	mission := RunMission(run)
	if run.Result != KRunWon || mission == nil {
		return payout, nil
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)), karma = MAX(karma, MIN(karma + $3, $4)) WHERE id = $5;",
		int32(mission.EarnZel), kMaxZelKarma, int32(mission.Karma), kMaxZelKarma, identity.UserID); err != nil {
		return payout, err
	}
	payout.Rewards = append(payout.Rewards, rewardRow(kPresentZel, "", int32(mission.EarnZel), kRewardBase))
	payout.Rewards = append(payout.Rewards, rewardRow(kPresentKarma, "", int32(mission.Karma), kRewardBase))
	if err := payMedals(ctx, database, identity, mission, &payout); err != nil {
		return payout, err
	}
	if err := payBag(ctx, database, identity, run, &payout); err != nil {
		return payout, err
	}
	if err := payDrops(ctx, database, identity, run, &payout); err != nil {
		return payout, err
	}
	// Go extension (X8, docs/intended-deviations.md): the origin loot of destroyed boss parts
	// (server/raids.json). Without a file: nothing, like the C++ server.
	if err := payOriginDrops(ctx, database, identity, run, &payout); err != nil {
		return payout, err
	}

	first, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO raid_clear(user_id, mission_id, cleared_at) VALUES ($1, $2, $3);",
		identity.UserID, run.MissionID, NowSeconds())
	if err != nil {
		return payout, err
	}
	payout.FirstClear = first.AffectedRows() > 0

	// A class-up mission only counts at the player's class: finishing an RC 1 class-up
	// mission again at RC 3 must not skip a class.
	if mission.Unk2 == 1 && int32(mission.RcID) == user.Rc && user.Rc < kMaxRc {
		payout.RcUp = true
		if _, err := database.Exec(ctx,
			"UPDATE raid_user SET rc = $1 WHERE user_id = $2;", user.Rc+1, identity.UserID); err != nil {
			return payout, err
		}
		if err := payRcUp(ctx, database, identity, user.Rc+1, &payout); err != nil {
			return payout, err
		}
		logInfo("Raid: " + identity.UserID + " raised Raid Class " + itoa(user.Rc) + " -> " + itoa(user.Rc+1))
	}
	return payout, nil
}
