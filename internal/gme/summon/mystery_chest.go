package summon

// Port of gme/common/MysteryChest.hpp and MysteryChest.cpp: the mystery chests (Rewards >
// task_mysterychest). The client draws exactly what MysteryBoxResponse carries: the
// definitions of archive_root/mystery_chest.json ARE the chests. Each definition is given
// once, on the first visit to the screen.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// gChests is g_chests, the definitions loaded at startup.
var gChests []packets.MysteryChestDef

// nowSeconds is nowSeconds(), the Unix seconds of system_clock.
func nowSeconds() int64 { return gme.UnixNow() }

// chestByKey is chestByKey(key), the definition of an archive key, or nil.
func chestByKey(key string) *packets.MysteryChestDef {
	for i := range gChests {
		if gChests[i].Key == key {
			return &gChests[i]
		}
	}
	return nil
}

// formatDate is formatDate(ts), strftime("%Y/%m/%d %H:%M").
//
// Intended deviation E44: the time in the server's time zone; the C++ server writes UTC time
// (gmtime_r).
func formatDate(ts int64) string {
	return gme.GameTime(ts).Format("2006/01/02 15:04")
}

// toWire is toWire(def, boxId, rewardTs, expiryTs), the d0ajLeRi row of a stored chest.
func toWire(def *packets.MysteryChestDef, boxID string, rewardTs, expiryTs int64) packets.MysteryBoxInfo {
	return packets.MysteryBoxInfo{
		BoxID:         boxID,
		RewardDate:    packets.I32Str(int32(rewardTs)),
		ExpiryDate:    packets.I32Str(int32(expiryTs)),
		RewardDateStr: formatDate(rewardTs),
		ExpiryDateStr: formatDate(expiryTs),
		Rank:          def.Rank,
		Skin:          def.Skin,
		BoxType:       def.BoxType,
		Text:          def.Text,
		Name:          def.Name,
	}
}

// LoadMysteryChestArchive is loadMysteryChestArchive(archiveRoot); it loads the definitions
// archive_root/mystery_chest.json, once at startup.
func LoadMysteryChestArchive(archiveRoot string) {
	if archiveRoot == "" {
		logger().Warn("MysteryChest: archive_root is empty, chest definitions not loaded")
		return
	}

	chests, err := util.LoadJSONSlice[packets.MysteryChestDef](util.JoinRoot(archiveRoot, "mystery_chest.json"))
	if err != nil {
		logger().Error("MysteryChest: failed to load mystery_chest.json: " + err.Error())
		return
	}
	gChests = chests

	logger().Info("MysteryChest: loaded " + itoa(len(gChests)) +
		" chest definitions from " + archiveRoot + "/mystery_chest.json")
}

// ProvisionMysteryChests is provisionMysteryChests(database, identity); it gives the player
// every archive chest of which they have no row (opened or not), dated now.
func ProvisionMysteryChests(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	if len(gChests) == 0 {
		return nil
	}

	existing, err := db.DatabaseInterface.Read(ctx, database, "user_mystery_boxes",
		db.Data("chest_key"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, row := range existing.Data.Rows() {
		known[row.String("chest_key")] = true
	}

	now := nowSeconds()
	for i := range gChests {
		def := &gChests[i]
		// Given once and only once: ANY row, opened or not, counts.
		if known[def.Key] {
			continue
		}
		if _, err := db.DatabaseInterface.Insert(ctx, database, "user_mystery_boxes",
			db.Data("user_id", identity.UserID),
			db.Data("box_id", def.Key),
			db.Data("chest_key", def.Key),
			db.Data("reward_ts", itoa(now)),
			db.Data("expiry_ts", itoa(now+int64(uint32(def.LifetimeDays))*86400)),
			db.Data("claimed", "0")); err != nil {
			return err
		}
		logger().Info("MysteryChest: granted '" + def.Key + "' to " + identity.UserID)
	}
	return nil
}

// ListMysteryChests is listMysteryChests(database, identity), the chests the player can open
// (neither opened nor expired), ready for d0ajLeRi.
func ListMysteryChests(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.MysteryBoxInfo, error) {
	var out []packets.MysteryBoxInfo

	read, err := db.DatabaseInterface.Read(ctx, database, "user_mystery_boxes",
		db.Data("box_id"),
		db.Data("chest_key"),
		db.Data("reward_ts"),
		db.Data("expiry_ts"),
		db.Data("claimed"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return nil, err
	}

	now := nowSeconds()
	for _, row := range read.Data.Rows() {
		if row.Int32("claimed") != 0 {
			continue
		}

		expiry := row.Int64("expiry_ts")
		if expiry <= now {
			// The client would draw it as a countdown at zero.
			continue
		}

		key := row.String("chest_key")
		def := chestByKey(key)
		if def == nil {
			logger().Warn("MysteryChest: stored chest '" + key + "' has no archive definition — skipped")
			continue
		}

		out = append(out, toWire(def, row.String("box_id"), row.Int64("reward_ts"), expiry))
	}
	return out, nil
}

// ClaimMysteryChest is claimMysteryChest(database, identity, boxId, rewards, granted); it
// opens a chest: marks it opened (the CLAIM is the UPDATE guarded by claimed = 0, ticket
// #166), then pays its contents through the common present_type vocabulary. rewards receives
// what was paid (CoAp2aph). True if an openable chest was opened.
func ClaimMysteryChest(ctx context.Context, database db.Database, identity gme.UserIdentity, boxID string,
	rewards *[]packets.MysteryBoxRewardInfo, granted *gme.GrantedRewards) (bool, error) {
	read, err := db.DatabaseInterface.Read(ctx, database, "user_mystery_boxes",
		db.Data("chest_key"),
		db.Data("expiry_ts"),
		db.Data("claimed"),
		db.Lookup("user_id", identity.UserID),
		db.Lookup("box_id", boxID))
	if err != nil {
		return false, err
	}
	rows := read.Data

	if rows.Empty() {
		logger().Warn("MysteryChest: " + identity.UserID + " claimed unknown chest '" + boxID + "'")
		return false, nil
	}

	row := rows.Front()
	if row.Int32("claimed") != 0 {
		logger().Warn("MysteryChest: chest '" + boxID + "' was already opened")
		return false, nil
	}
	if row.Int64("expiry_ts") <= nowSeconds() {
		logger().Warn("MysteryChest: chest '" + boxID + "' has expired")
		return false, nil
	}

	key := row.String("chest_key")
	def := chestByKey(key)
	if def == nil {
		logger().Warn("MysteryChest: chest '" + key + "' has no archive definition")
		return false, nil
	}

	// Opened FIRST, and ONLY IF IT STILL IS: claimed = 0 in the WHERE makes this query the
	// claim.
	opened, err := db.DatabaseInterface.Update(ctx, database, "user_mystery_boxes",
		db.Data("claimed", "1"),
		db.Lookup("user_id", identity.UserID),
		db.Lookup("box_id", boxID),
		db.Lookup("claimed", int32(0)))
	if err != nil {
		return false, err
	}
	if opened.Affected == 0 {
		logger().Warn("MysteryChest: chest '" + boxID + "' was opened by another copy of this claim — nothing paid")
		return false, nil
	}

	var zel, gems int64
	for _, reward := range def.Rewards {
		switch uint32(reward.PresentType) {
		case 3:
			zel += int64(reward.TargetCnt)
		case 8:
			gems += int64(reward.TargetCnt)
		case 6:
			unitMst := theCache().UnitMst()
			found := -1
			for i := range unitMst {
				if uint32(int32(unitMst[i].ID)) == uint32(reward.TargetID) {
					found = i
					break
				}
			}
			if found < 0 {
				logger().Warn("MysteryChest: reward unit " + utoa(uint32(reward.TargetID)) + " not in unit_mst — skipped")
				break
			}
			for i := uint32(0); i < uint32(reward.TargetCnt); i++ {
				userUnitID, err := gme.AddUserUnitMst(ctx, database, identity, &unitMst[found])
				if err != nil {
					return false, err
				}
				granted.UserUnitIDs = append(granted.UserUnitIDs, userUnitID)
			}
		case 4, 5, 7:
			if _, err := gme.AddUserItem(ctx, database, identity, uint32(reward.TargetID), uint32(reward.TargetCnt)); err != nil {
				return false, err
			}
			granted.Items = true
		default:
			logger().Warn("MysteryChest: present_type " + utoa(uint32(reward.PresentType)) + " not supported — skipped")
		}

		*rewards = append(*rewards, packets.MysteryBoxRewardInfo{
			ItemID:      packets.I32Str(int32(reward.TargetID)),
			PresentType: packets.I32Str(int32(reward.PresentType)),
			TargetID:    packets.I32Str(int32(reward.TargetID)),
			TargetCnt:   packets.I32Str(int32(reward.TargetCnt)),
			Description: reward.Description,
		})
	}

	if zel > 0 || gems > 0 {
		// Bounded to the display widths (handbook §10).
		//
		// Intended deviation (E14): a gem balance already above 9 999 is never
		// lowered, like zel here and like gifts. The C++ server wrote
		// "gems = MIN(gems + $3, $4)" even when only zel was won: a player with
		// 12 000 gems fell back to 9 999.
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET"+
				" zel  = MAX(zel, MIN(zel + $1, $2)),"+
				" gems = MAX(gems, MIN(gems + $3, $4))"+
				" WHERE id = $5;",
			zel, int64(99_999_999), gems, int64(9_999),
			identity.UserID); err != nil {
			return false, err
		}
	}

	logger().Info("MysteryChest: " + identity.UserID + " opened '" + boxID +
		"' (" + def.Name + ") for " + itoa(len(*rewards)) + " reward(s)")
	return true, nil
}
