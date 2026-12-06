package events

// Port of gme/common/SoundRoom.hpp: the Music House, the town's jukebox (108 tracks
// bought with Zel). The purchase happens in the client, which reports it only through
// the "," list LzKDI2i7 of a TownUpdate; the server records it and debits the Zel (the
// client's debit is local). d98mjNDc is a FULL REPLACEMENT.

import (
	"context"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// LoadOwnedSounds is loadOwnedSounds(database, identity), every track the player owns,
// as d98mjNDc rows, in id order.
func LoadOwnedSounds(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserSoundInfo, error) {
	owned := []packets.UserSoundInfo{}
	rows, err := database.Exec(ctx,
		"SELECT sound_id FROM user_sounds WHERE user_id = $1 ORDER BY sound_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		var info packets.UserSoundInfo
		info.UserID = packets.Ptr(identity.UserID)
		info.SoundID = packets.I32Str(row.Int32("sound_id"))
		owned = append(owned, info)
	}
	return owned, nil
}

// soundGateMissions returns the judge of need_mission_id (HSRhkf70) for this player:
// true for 0 (no mission required), for a cleared mission, and always for a Sandbox
// account.
func soundGateMissions(ctx context.Context, database db.Database, identity gme.UserIdentity) (func(int32) bool, error) {
	sandboxed, err := gme.Sandbox.IsOn(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	if sandboxed {
		return func(int32) bool { return true }, nil
	}
	rows, err := database.Exec(ctx,
		"SELECT mission_id FROM user_campaign_missions WHERE user_id = $1 AND state >= 2;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	cleared := make(map[string]bool, rows.Len())
	for _, row := range rows.Rows() {
		cleared[row.String("mission_id")] = true
	}
	return func(missionID int32) bool { return missionID == 0 || cleared[itoa(missionID)] }, nil
}

// RecordBoughtSounds is recordBoughtSounds(database, identity, soundIds): records the
// tracks the client says it bought and debits their price. An already owned track is
// skipped (the client resends its list until success), an id missing from SoundMst
// rejected; the Zel pays for what the player can afford, cheapest first. The caller
// holds the transaction. Returns the number of tracks granted.
func RecordBoughtSounds(ctx context.Context, database db.Database, identity gme.UserIdentity, soundIDs []int32) (int32, error) {
	if len(soundIDs) == 0 {
		return 0, nil
	}

	var granted int32
	ownedRows, err := database.Exec(ctx,
		"SELECT sound_id FROM user_sounds WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return 0, err
	}
	owned := make(map[int32]bool, ownedRows.Len())
	for _, row := range ownedRows.Rows() {
		owned[row.Int32("sound_id")] = true
	}

	catalogue := theCache().InitializeResp().Sound

	// Intended deviation (review 127, 3-8): a track whose required mission
	// (need_mission_id) is not cleared is rejected like an unknown id. The client offers it
	// only after that mission; the C++ sold it to a forged TownUpdate, and it counted
	// towards the Music House achievements (band 14000, Merit Points). A Sandbox account
	// keeps the whole catalogue.
	cleared, err := soundGateMissions(ctx, database, identity)
	if err != nil {
		return 0, err
	}

	// The price of each requested id, without those already owned or unknown.
	//
	// Review 127 (3-5): the LzKDI2i7 list has no bound (1 MiB: 370,000 ids), and each
	// rejected id, duplicates included, wrote its WARN line (45 MB of log per TownUpdate,
	// replayable endlessly; the C++ does the same). A rejection changes nothing else: the
	// rejections are counted and fit on one line. Each id is checked in constant time
	// (catalogue indexed once, owned tracks in a set). The result is the same as before
	// for any list.
	byID := make(map[int32]int, len(catalogue))
	for i := range catalogue {
		if _, dup := byID[int32(catalogue[i].ID)]; !dup {
			byID[int32(catalogue[i].ID)] = i // the first one, like the scan
		}
	}
	type priced struct{ price, id int32 }
	var toBuy []priced
	refused, firstRefused := 0, int32(0)
	for _, id := range soundIDs {
		if owned[id] {
			continue
		}
		i, known := byID[id]
		if !known || catalogue[i].Amount < 0 || !cleared(int32(catalogue[i].NeedMissionID)) {
			if refused == 0 {
				firstRefused = id
			}
			refused++
			continue
		}
		toBuy = append(toBuy, priced{int32(catalogue[i].Amount), id})
		owned[id] = true // a duplicate within one batch stays a single purchase
	}
	if refused > 0 {
		logWarn("recordBoughtSounds: " + identity.UserID + " claimed " + strconv.Itoa(refused) +
			" sound(s), first " + itoa(firstRefused) + ", which are not in SoundMst or not offered yet; refused")
	}
	if len(toBuy) == 0 {
		return 0, nil
	}
	util.Sort(toBuy, func(a, b priced) bool { return a.price < b.price || (a.price == b.price && a.id < b.id) })

	balanceRows, err := database.Exec(ctx, "SELECT zel FROM user_info WHERE id = $1;", identity.UserID)
	if err != nil {
		return 0, err
	}
	var zel int64
	if !balanceRows.Empty() {
		zel = balanceRows.At(0).Int64("zel")
	}

	for _, buy := range toBuy {
		if zel < int64(buy.price) {
			logWarn("recordBoughtSounds: " + identity.UserID + " reported buying sound " + itoa(buy.id) +
				" for " + itoa(buy.price) + " Zel but holds " + strconv.FormatInt(zel, 10) + "; not granted")
			continue
		}
		zel -= int64(buy.price)
		if _, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO user_sounds (user_id, sound_id) VALUES ($1, $2);",
			identity.UserID, buy.id); err != nil {
			return 0, err
		}
		granted++
	}

	if granted > 0 {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET zel = $1 WHERE id = $2;", zel, identity.UserID); err != nil {
			return 0, err
		}
		logInfo("recordBoughtSounds: " + identity.UserID + " bought " + itoa(granted) +
			" Music House track(s); " + strconv.FormatInt(zel, 10) + " Zel left")
	}

	return granted, nil
}
