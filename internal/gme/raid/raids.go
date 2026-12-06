package raid

// Port of gme/common/Raids.hpp and Raids.cpp: the entry screens of classic Raids and the
// quick-start solo room.
//
// SQLite is the only state. Nothing runs in the background: orb recharge (aube) and the
// closing of abandoned rooms are derived from the dates on every read, so a restart loses
// nothing.
//
// THE $N ARE BOUND IN ORDER OF APPEARANCE (drogon/SQLite): each query below numbers its
// $N from left to right.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// KAubeMax is kAubeMax, DefineMst raid_max_p, the cap of raid orbs.
const KAubeMax int32 = 3

// KAubeRecoverSec is kAubeRecoverSec, DefineMst recover_time_raid, seconds per orb.
const KAubeRecoverSec int32 = 3600

// KRoomIdleSec is kRoomIdleSec: a room nobody has polled for that long is closed on the
// next contact.
const KRoomIdleSec int32 = 600

// KClosedRoomGraceSec is kClosedRoomGraceSec, the seconds during which a quick room
// closed by MissionEnd still answers RaidRoomInfo from its members.
const KClosedRoomGraceSec int32 = 20

// KRoomLobby, KRoomClosed: raid_room.status, lobby and closed room (rows kept).
const (
	KRoomLobby  int32 = 0
	KRoomClosed int32 = 3
)

// KRaidDeckType is kRaidDeckType, the raid squad type (UserPartyDeckList::
// deckCopyRaid sets 3).
const KRaidDeckType int32 = 3

// RaidUser is struct RaidUser, a raid_user row, with orbs already recomputed at "now".
type RaidUser struct {
	UserID       string // user_id
	Rc           int32  // rc
	Agreement    int32  // agreement
	LoginWorldID string // login_world_id
	LoginRoomID  string // login_room_id
	Aube         int32  // aube
	RestTimer    int32  // rest_timer
	ActiveDeck   int32  // active_deck
}

// NewRaidUser returns the C++ RaidUser{} (rc = 1, aube = kAubeMax).
func NewRaidUser() RaidUser { return RaidUser{Rc: 1, Aube: KAubeMax} }

// RaidProfile is struct RaidProfile, what a room row shows of a player.
type RaidProfile struct {
	Name         string // name
	Level        int32  // level
	LeaderUnitID string // leader_unit_id
	LeaderUnitLv int32  // leader_unit_lv
	GuildID      int32  // guild_id
}

// NewRaidProfile returns the C++ RaidProfile{} (level = 1, leader_unit_lv = 1).
func NewRaidProfile() RaidProfile { return RaidProfile{Level: 1, LeaderUnitLv: 1} }

// deriveAube recomputes the orbs from the stored value and its date: each full
// kAubeRecoverSec since aube_ts is worth one orb, up to the cap.
func deriveAube(user *RaidUser, stored int32, storedAt, now int64) {
	if stored >= KAubeMax || storedAt <= 0 {
		user.Aube = min(stored, KAubeMax)
		user.RestTimer = 0
		return
	}
	elapsed := max(int64(0), now-storedAt)
	gained := int32(elapsed / int64(KAubeRecoverSec))
	user.Aube = min(KAubeMax, stored+gained)
	if user.Aube >= KAubeMax {
		user.RestTimer = 0
	} else {
		user.RestTimer = int32(int64(KAubeRecoverSec) - elapsed%int64(KAubeRecoverSec))
	}
}

// toWire is toWire(user), the 1ry6BKoe node.
func toWire(user RaidUser) packets.RaidUserInfo {
	var out packets.RaidUserInfo
	out.Rc = packets.I32Str(user.Rc)
	out.Agreement = packets.I32Str(user.Agreement)
	out.LoginWorldID = user.LoginWorldID
	out.LoginRoomID = user.LoginRoomID
	out.OpenFlg = 1
	out.ActiveDeck = packets.I32Int(user.ActiveDeck)
	out.Aube = packets.I32Str(user.Aube)
	out.AubeMax = packets.I32Str(KAubeMax)
	out.RestTimer = packets.I32Int(user.RestTimer)
	return out
}

// clearedMissions is clearedMissions(database, userId), the finished raid missions.
func clearedMissions(ctx context.Context, database db.Database, userID string) ([]packets.RaidClearMissionInfo, error) {
	rows, err := database.Exec(ctx, "SELECT mission_id FROM raid_clear WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	var out []packets.RaidClearMissionInfo
	for _, row := range rows.Rows() {
		out = append(out, packets.RaidClearMissionInfo{UserID: userID, MissionID: row.String("mission_id")})
	}
	return out, nil
}

// LoadRaidUser is loadRaidUser(database, userId), the player's raid row (created on first
// contact). A login room that is no longer alive is forgotten here, so that RaidInitScene
// never resumes a dead room.
func LoadRaidUser(ctx context.Context, database db.Database, userID string) (RaidUser, error) {
	if _, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO raid_user(user_id, aube, aube_ts) VALUES ($1, $2, 0);",
		userID, KAubeMax); err != nil {
		return RaidUser{}, err
	}
	rows, err := database.Exec(ctx,
		"SELECT r.rc, r.agreement, r.login_world_id, r.login_room_id, r.aube, r.aube_ts,"+
			" COALESCE(u.active_deck, 0) AS active_deck"+
			" FROM raid_user r LEFT JOIN user_info u ON u.id = r.user_id WHERE r.user_id = $1;",
		userID)
	if err != nil {
		return RaidUser{}, err
	}

	user := NewRaidUser()
	user.UserID = userID
	row := rows.At(0)
	user.Rc = row.Int32("rc")
	user.Agreement = row.Int32("agreement")
	user.LoginWorldID = row.String("login_world_id")
	user.LoginRoomID = row.String("login_room_id")
	user.ActiveDeck = row.Int32("active_deck")
	deriveAube(&user, row.Int32("aube"), row.Int64("aube_ts"), nowSec())

	// Forgets a room that died while the player was away (idle, disbanded by its host):
	// naming it would make RaidInitScene resume a dead room.
	if user.LoginRoomID != "" {
		live, err := RoomIsLive(ctx, database, user.LoginRoomID)
		if err != nil {
			return RaidUser{}, err
		}
		if !live {
			logInfo("Raid: room " + user.LoginRoomID + " of " + userID + " is no longer live; closing it")
			if err := CloseRoom(ctx, database, user.LoginRoomID); err != nil {
				return RaidUser{}, err
			}
			user.LoginWorldID = ""
			user.LoginRoomID = ""
		}
	}
	return user, nil
}

// SpendAube is spendAube(database, userId): it spends one raid orb to set off on a
// quest: the derived count drops by one and the recharge clock keeps its lead (a full
// bar starts it now). False, without writing anything, with no orb; compare-and-swap on
// the stored row, so that two departures do not spend the same orb.
func SpendAube(ctx context.Context, database db.Database, userID string) (bool, error) {
	if _, err := LoadRaidUser(ctx, database, userID); err != nil { // the row exists first
		return false, err
	}
	rows, err := database.Exec(ctx, "SELECT aube, aube_ts FROM raid_user WHERE user_id = $1;", userID)
	if err != nil {
		return false, err
	}
	stored := rows.At(0).Int32("aube")
	storedAt := rows.At(0).Int64("aube_ts")
	user := NewRaidUser()
	now := nowSec()
	deriveAube(&user, stored, storedAt, now)
	if user.Aube <= 0 {
		return false, nil
	}
	// Keeps the partial hour already earned: the clock moves forward by the whole orbs
	// regained so far. A full bar starts it now.
	regenerated := now
	if !(user.Aube >= KAubeMax || storedAt <= 0) {
		regenerated = storedAt + int64(user.Aube-stored)*int64(KAubeRecoverSec)
	}
	spent, err := database.Exec(ctx,
		"UPDATE raid_user SET aube = $1, aube_ts = $2 WHERE user_id = $3 AND aube = $4 AND aube_ts = $5;",
		user.Aube-1, regenerated, userID, stored, storedAt)
	if err != nil {
		return false, err
	}
	return spent.AffectedRows() > 0, nil
}

// SeedRaidDecks is seedRaidDecks(database, userId): it gives the player raid squads
// (type 3) copied from their quest squads (type 1) when they have none: the client's copy
// routine (deckCopyRaid) is never called in this version.
// Called by UserInfo, which delivers the squads to the client.
func SeedRaidDecks(ctx context.Context, database db.Database, userID string) error {
	seeded, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_decks(user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
			" SELECT user_id, user_unit_id, $1, deck_num, member_type, disp_order FROM user_decks"+
			" WHERE user_id = $2 AND deck_type = 1"+
			" AND NOT EXISTS (SELECT 1 FROM user_decks WHERE user_id = $3 AND deck_type = $4);",
		KRaidDeckType, userID, userID, KRaidDeckType)
	if err != nil {
		return err
	}
	if seeded.AffectedRows() > 0 {
		logInfo("Raid: seeded " + itoa(seeded.AffectedRows()) + " raid squad row(s) for " + userID)
	}
	return nil
}

// AcceptAgreement is acceptAgreement(database, userId), raid terms accepted.
func AcceptAgreement(ctx context.Context, database db.Database, userID string) error {
	_, err := database.Exec(ctx, "UPDATE raid_user SET agreement = 1 WHERE user_id = $1;", userID)
	return err
}

// PermittedMissions is permittedMissions(rc), every RaidMissionMst of class <= rc.
func PermittedMissions(rc int32) []packets.RaidPermitMissionInfo {
	var out []packets.RaidPermitMissionInfo
	for _, mission := range theCache().RaidMissionMst() {
		if int32(mission.RcID) > rc {
			continue
		}
		out = append(out, packets.RaidPermitMissionInfo{
			MissionID: itoa(int32(mission.ID)),
			TimeLimit: mission.TimeLimit,
		})
	}
	return out
}

// FindMission is findMission(missionId), the RaidMissionMst row (a copy), nil if none.
func FindMission(missionID string) *packets.RaidMissionMst {
	for _, mission := range theCache().RaidMissionMst() {
		if itoa(int32(mission.ID)) == missionID {
			found := mission
			return &found
		}
	}
	return nil
}

// UserInfoResp is userInfoResp(database, userId), the whole RaidUserInfo response:
// state, permits and finished missions.
func UserInfoResp(ctx context.Context, database db.Database, userID string) (packets.RaidUserInfoResp, error) {
	var resp packets.RaidUserInfoResp
	user, err := LoadRaidUser(ctx, database, userID)
	if err != nil {
		return resp, err
	}
	resp.User = toWire(user)
	resp.Permit = PermittedMissions(user.Rc)
	if resp.Clear, err = clearedMissions(ctx, database, userID); err != nil {
		return resp, err
	}
	return resp, nil
}

// WorldInfoResp is worldInfoResp(database, userId), one row per RaidWorldMst, the crowd
// counted over live rooms.
func WorldInfoResp(ctx context.Context, database db.Database, userID string) (packets.RaidWorldInfoResp, error) {
	var resp packets.RaidWorldInfoResp
	user, err := LoadRaidUser(ctx, database, userID)
	if err != nil {
		return resp, err
	}
	for _, world := range theCache().RaidWorldMst() {
		worldID := itoa(int32(world.ID))
		count, err := database.Exec(ctx,
			"SELECT COUNT(*) AS n FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
				" WHERE r.world_id = $1 AND r.status != $2 AND m.last_seen >= $3;",
			worldID, KRoomClosed, nowSec()-int64(KRoomIdleSec))
		if err != nil {
			return resp, err
		}
		members := count.At(0).Int32("n")

		var row packets.RaidWorldInfo
		row.WorldID = worldID
		// Display only: a few dozen players already make a crowd on a community server.
		row.CrowdedPercent = packets.I32Str(min(100, members*5))
		row.OpenFlg = 1
		resp.Worlds = append(resp.Worlds, row)
	}
	resp.Permit = PermittedMissions(user.Rc)
	if resp.Clear, err = clearedMissions(ctx, database, userID); err != nil {
		return resp, err
	}
	return resp, nil
}

// LoadProfile is loadProfile(database, userId), username, level, leader and guild for a
// room row.
func LoadProfile(ctx context.Context, database db.Database, userID string) (RaidProfile, error) {
	profile := NewRaidProfile()
	info, err := database.Exec(ctx, "SELECT username, level, active_deck FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return profile, err
	}
	if info.Empty() {
		return profile, nil
	}
	profile.Name = info.At(0).String("username")
	profile.Level = info.At(0).Int32("level")

	// The leader (member_type 0) of the active squad, as the room list shows it.
	leader, err := database.Exec(ctx,
		"SELECT u.unit_id, u.unit_lvl FROM user_decks d JOIN user_units u"+
			" ON u.user_unit_id = d.user_unit_id AND u.user_id = d.user_id"+
			" WHERE d.user_id = $1 AND d.deck_type = 1 AND d.deck_num = $2 AND d.member_type = 0 LIMIT 1;",
		userID, info.At(0).Int32("active_deck"))
	if err != nil {
		return profile, err
	}
	if !leader.Empty() {
		profile.LeaderUnitID = itoa(leader.At(0).Int64("unit_id"))
		profile.LeaderUnitLv = leader.At(0).Int32("unit_lvl")
	}

	guild, err := database.Exec(ctx, "SELECT guild_id FROM user_guild_members WHERE member_id = $1 LIMIT 1;", userID)
	if err != nil {
		return profile, err
	}
	if !guild.Empty() {
		profile.GuildID = guild.At(0).Int32("guild_id")
	}
	return profile, nil
}

// CreateSoloRoom is createSoloRoom(database, userId, missionId, helperJson), a
// single-member quick-start room that the player's login ids point to. The player first
// leaves the room they are still in. Returns the room id.
func CreateSoloRoom(ctx context.Context, database db.Database, userID, missionID, helperJSON string) (string, error) {
	user, err := LoadRaidUser(ctx, database, userID)
	if err != nil {
		return "", err
	}
	if user.LoginRoomID != "" {
		if err := LeaveRoom(ctx, database, userID, user.LoginRoomID); err != nil {
			return "", err
		}
	}

	now := nowSec()
	worldID := "1"
	if worlds := theCache().RaidWorldMst(); len(worlds) > 0 {
		worldID = itoa(int32(worlds[0].ID))
	}

	// RETURNING, not a separate last_insert_rowid(): other queries share the connection,
	// and their INSERTs can slip in between two waits.
	created, err := database.Exec(ctx,
		"INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status,"+
			" helper_json, created_at, updated_at) VALUES ($1, $2, $3, 1, $4, $5, $6, $7)"+
			" RETURNING room_id;",
		worldID, userID, missionID, KRoomLobby, helperJSON, now, now)
	if err != nil {
		return "", err
	}
	roomID := itoa(created.At(0).Int64("room_id"))

	// Solo is always ready: nobody to wait for.
	if _, err := database.Exec(ctx,
		"INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen)"+
			" VALUES ($1, $2, 1, $3, $4);",
		roomID, userID, now, now); err != nil {
		return "", err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_user SET login_world_id = $1, login_room_id = $2 WHERE user_id = $3;",
		worldID, roomID, userID); err != nil {
		return "", err
	}
	return roomID, nil
}
