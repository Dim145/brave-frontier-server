package raid

// Port of gme/common/RaidRooms.hpp and RaidRooms.cpp: the rooms of classic Raids, their
// members, the lobby and the ROOM response.
//
// THE SERVER'S LOGIN IDS ARE AUTHORITATIVE. Every raid scene answers a refuseToRetry by
// coming back through RaidUserInfo (scene 1201), which resumes raid_user.login_room_id when
// the room is alive and falls back to the worlds list otherwise. Whoever removes a player from
// a room therefore clears their ids at once.
//
// Nothing runs in the background here either: absent members, master promotion and return to
// the lobby after a run are applied lazily by PruneRoom on every read.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KRoomInField is kRoomInField, the raid_room.status of a room whose quest is in progress.
const KRoomInField int32 = 2

// KLobbyAbsentSec is kLobbyAbsentSec, a lobby member with no raid request naming the room
// for this long is removed from it.
const KLobbyAbsentSec int32 = 180

// KUncollectedHoldSec is kUncollectedHoldSec, how long a member holding an uncollected
// result (mission_status 2..4) keeps their place without showing signs of life.
const KUncollectedHoldSec int32 = 1800

// KMidwayJoinWindowSec is kMidwayJoinWindowSec, the window for joining a quest in progress
// (infoMsgSet compares RoomMissionJoinableRestTime to 300).
const KMidwayJoinWindowSec int32 = 300

// KRoomListMax is kRoomListMax, rows per RaidRoomList response.
const KRoomListMax int32 = 30

// KDefaultRoomCapacity is kDefaultRoomCapacity, the members of a room with no quest chosen.
const KDefaultRoomCapacity int32 = 4

// roomPartyRow is a 9PS8BLiC row (RaidRoomPartyInfoResponse::readParam). All values as
// strings, as the client's JsonNode::addParam writes them.
type roomPartyRow struct {
	userID, userUnitID, unitID, imgType, deckNo, memberType, dispOrder, unitLv,
	baseHp, addHp, extHp, sphere1, sphere2, unitTypeID, friendUserID string
}

// appendJSON is glz::meta<RoomPartyRow>, the keys in table order.
func (r *roomPartyRow) appendJSON(b []byte) []byte {
	pairs := [...][2]string{
		{"h7eY3sAK", r.userID}, {"edy7fq3L", r.userUnitID}, {"pn16CNah", r.unitID},
		{"2pAyFjmZ", r.imgType}, {"zsiAn9P1", r.deckNo}, {"gr48vsdJ", r.memberType},
		{"XuJL4pc5", r.dispOrder}, {"4A6LzBxr", r.unitLv}, {"e7DK0FQT", r.baseHp},
		{"cuIWp89g", r.addHp}, {"TokWs1B3", r.extHp}, {"Ge8Yo32T", r.sphere1},
		{"mZA7fH2v", r.sphere2}, {"nBTx56W9", r.unitTypeID}, {"98WfKiyA", r.friendUserID},
	}
	b = append(b, '{')
	for i, kv := range pairs {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '"')
		b = append(b, kv[0]...)
		b = append(b, '"', ':')
		b = append(b, glazeString(kv[1])...)
	}
	return append(b, '}')
}

// parseGeneric is glz::read_json(parsed, json) into a glz::generic; false on error. The
// core's reader (gme.RaidRequest) reads an object root: the value is wrapped in two objects
// then taken back out (two more nesting levels than the C++ server: a value of 255 levels,
// rejected here, would pass in C++).
func parseGeneric(json string) (*gme.Generic, bool) {
	wrapped := gme.NewRaidRequest(`{"v":{"v":` + json + `}}`)
	node := wrapped.Node("v")
	if node == nil || !node.Contains("v") {
		return nil, false
	}
	return node.Get("v"), true
}

// helperText is helperText(node, key), a helper field as text, whether quoted or not.
func helperText(node *gme.Generic, key string) string {
	return gme.RaidRequestTextOf(node, key)
}

// helperInt : helperInt(node, key).
func helperInt(node *gme.Generic, key string) int32 {
	text := helperText(node, key)
	if text == "" {
		return 0
	}
	return atoi(text)
}

// applyHelper is applyHelper(row, helperJson), the friend columns of a room row taken from
// the helper stored by quick start (FriendInfo group ZX7gzQ6s kept as is, read back
// leniently: numbers quoted or not).
func applyHelper(row *packets.RaidRoomInfo, helperJSON string) {
	if helperJSON == "" {
		return
	}
	parsed, ok := parseGeneric(helperJSON)
	if !ok {
		return
	}
	node := parsed
	if parsed.IsArray() {
		list := parsed.Elems()
		if len(list) == 0 {
			return
		}
		node = list[0]
	}
	row.FriendUserID = helperText(node, "h7eY3sAK")
	row.FriendUserName = helperText(node, "B5JQyV8j")
	row.FriendUserLv = packets.I32Str(helperInt(node, "2Fh3J7ng"))
	row.FriendLeaderUnitID = helperText(node, "pn16CNah")
	row.FriendLeaderUnitLv = packets.I32Str(helperInt(node, "4A6LzBxr"))
	row.FriendUnitImgType = packets.I32Str(helperInt(node, "2pAyFjmZ"))
}

// handOver is handOver(database, roomId), the master has left: the room passes to the
// earliest-arrived member not kicked, or closes when no one is left.
func handOver(ctx context.Context, database db.Database, roomID string) error {
	next, err := database.Exec(ctx,
		"SELECT user_id FROM raid_room_member WHERE room_id = $1 AND kicked = 0 ORDER BY joined_at, user_id LIMIT 1;",
		roomID)
	if err != nil {
		return err
	}
	if next.Empty() {
		return CloseRoom(ctx, database, roomID)
	}
	masterID := next.At(0).String("user_id")
	if _, err := database.Exec(ctx,
		"UPDATE raid_room SET master_user_id = $1, updated_at = $2 WHERE room_id = $3;",
		masterID, NowSeconds(), roomID); err != nil {
		return err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_member SET ready = 0 WHERE room_id = $1 AND user_id = $2;", roomID, masterID); err != nil {
		return err
	}
	logInfo("Raid: room " + roomID + " handed to " + masterID)
	return nil
}

// dropAbsent is dropAbsent(database, roomId), removes lobby members silent for
// kLobbyAbsentSec. Members in a run belong to the run, and kick rows stay as a block.
func dropAbsent(ctx context.Context, database db.Database, roomID string) error {
	// A member holding an uncollected result (mission_status 2..4) is kept much longer,
	// to come back to the result scene and collect it.
	absent, err := database.Exec(ctx,
		"SELECT user_id FROM raid_room_member WHERE room_id = $1 AND kicked = 0"+
			" AND ((mission_status = 0 AND last_seen < $2) OR (mission_status >= $3 AND last_seen < $4));",
		roomID, NowSeconds()-int64(KLobbyAbsentSec), KRunWon, NowSeconds()-int64(KUncollectedHoldSec))
	if err != nil {
		return err
	}
	for _, row := range absent.Rows() {
		userID := row.String("user_id")
		if _, err := database.Exec(ctx,
			"DELETE FROM raid_room_member WHERE room_id = $1 AND user_id = $2;", roomID, userID); err != nil {
			return err
		}
		if err := ForgetRoom(ctx, database, userID, roomID); err != nil {
			return err
		}
		logInfo("Raid: " + userID + " dropped from room " + roomID + " (absent)")
	}
	return nil
}

// midwayRest is midwayRest(status, midwayJoinable, startedAt), the seconds left to join the
// quest in progress, 0 when it cannot be joined.
func midwayRest(status, midwayJoinable int32, startedAt int64) int32 {
	if status != KRoomInField || midwayJoinable != 1 {
		return 0
	}
	return int32(min(max(startedAt+int64(KMidwayJoinWindowSec)-NowSeconds(), 0), int64(KMidwayJoinWindowSec)))
}

// memberRow is memberRow(database, member, roomId, missionId, runId), a uwH62EZy row.
func memberRow(ctx context.Context, database db.Database, member db.Row, roomID, missionID string, runID int32) (packets.RaidRoomUserInfo, error) {
	var out packets.RaidRoomUserInfo
	memberID := member.String("user_id")
	profile, err := LoadProfile(ctx, database, memberID)
	if err != nil {
		return out, err
	}
	raider, err := LoadRaidUser(ctx, database, memberID)
	if err != nil {
		return out, err
	}
	out.RoomID = roomID
	out.UserID = memberID
	out.UserName = profile.Name
	out.LeaderUnitID = profile.LeaderUnitID
	out.Rc = packets.I32Str(raider.Rc)
	out.UserLv = packets.I32Str(profile.Level)
	out.Aube = packets.I32Str(raider.Aube)
	out.Ready = packets.I32Str(member.Int32("ready"))
	out.MissionStatus = packets.I32Str(member.Int32("mission_status"))
	// questStartInfoCheck requires a non-empty CurrentRoomMissionID during the run; each
	// following request sends it back in ja39HMLq. A member holding the result of an
	// older run gets THAT ONE, which their MissionEnd collects.
	if out.MissionStatus != 0 {
		out.CurrentRoomMissionID = packets.I32Str(runID)
	}
	if int32(out.MissionStatus) >= KRunWon {
		own, err := database.Exec(ctx,
			"SELECT u.room_mission_id FROM raid_mission_user u JOIN raid_room_mission m"+
				" ON m.room_mission_id = u.room_mission_id WHERE m.room_id = $1 AND u.user_id = $2 AND u.ended = 0"+
				" AND m.result != $3 ORDER BY u.room_mission_id DESC LIMIT 1;",
			roomID, memberID, KRunRunning)
		if err != nil {
			return out, err
		}
		if !own.Empty() {
			out.CurrentRoomMissionID = packets.I32Str(int32(own.At(0).Int64("room_mission_id")))
		}
	}
	out.KickedFlg = packets.I32Str(member.Int32("kicked"))
	out.ActiveStatus = 1
	out.MissionID = missionID
	out.GuildID = packets.I32Str(profile.GuildID)
	return out, nil
}

// ForgetRoom is forgetRoom(database, userId, roomId), clears the player's login ids if they
// still name roomId (a more recent room keeps them).
func ForgetRoom(ctx context.Context, database db.Database, userID, roomID string) error {
	_, err := database.Exec(ctx,
		"UPDATE raid_user SET login_world_id = '', login_room_id = '' WHERE user_id = $1 AND login_room_id = $2;",
		userID, roomID)
	return err
}

// TouchLoginRoom is touchLoginRoom(database, userId), rule 1 of 3.3 for requests that do not
// name a room (RoonItemEdit, queued UpDateCash): refreshes the caller's presence in their
// login room.
func TouchLoginRoom(ctx context.Context, database db.Database, userID string) error {
	_, err := database.Exec(ctx,
		"UPDATE raid_room_member SET last_seen = $1 WHERE user_id = $2"+
			" AND room_id = (SELECT login_room_id FROM raid_user WHERE user_id = $3);",
		NowSeconds(), userID, userID)
	return err
}

// RoomCapacity is roomCapacity(missionId), the member cap: the mission's KR6JacN8.
func RoomCapacity(missionID string) int32 {
	if mission := FindMission(missionID); mission != nil && mission.Unk1 > 0 {
		return int32(mission.Unk1)
	}
	return KDefaultRoomCapacity
}

// RoomIsLive is roomIsLive(database, roomId), open, and in a run or polled recently.
func RoomIsLive(ctx context.Context, database db.Database, roomID string) (bool, error) {
	if roomID == "" {
		return false, nil
	}
	// A battle sends nothing between turns and a finished run must stay resumable until
	// its MissionEnd: a room in a run is alive whatever its members' last_seen.
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_room r WHERE r.room_id = $1 AND r.status != $2"+
			" AND (r.mission_start_flg = 1 OR EXISTS (SELECT 1 FROM raid_room_member m"+
			" WHERE m.room_id = r.room_id AND m.last_seen >= $3));",
		roomID, KRoomClosed, NowSeconds()-int64(KRoomIdleSec))
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// RoomInGrace is roomInGrace(database, roomId, userId), a quick room that MissionEnd closed
// less than kClosedRoomGraceSec ago, which still answers this member.
func RoomInGrace(ctx context.Context, database db.Database, roomID, userID string) (bool, error) {
	// RaidFieldQuestResultConScene sends RaidRoomInfo right after MissionEnd and only
	// then moves on to the result scenes.
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_room r JOIN raid_room_member m ON m.room_id = r.room_id"+
			" WHERE r.room_id = $1 AND r.status = $2 AND r.closed_at >= $3 AND m.user_id = $4;",
		roomID, KRoomClosed, NowSeconds()-int64(KClosedRoomGraceSec), userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// CloseRoom is closeRoom(database, roomId), closes a room: its run lost, the members out,
// every login id that named it cleared.
func CloseRoom(ctx context.Context, database db.Database, roomID string) error {
	if _, err := database.Exec(ctx,
		"UPDATE raid_room SET status = $1, mission_start_flg = 0, updated_at = $2, closed_at = $3"+
			" WHERE room_id = $4;",
		KRoomClosed, NowSeconds(), NowSeconds(), roomID); err != nil {
		return err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_mission SET result = $1, ended_at = $2 WHERE room_id = $3 AND result = $4;",
		KRunLost, NowSeconds(), roomID, KRunRunning); err != nil {
		return err
	}
	if _, err := database.Exec(ctx, "DELETE FROM raid_room_member WHERE room_id = $1;", roomID); err != nil {
		return err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_user SET login_world_id = '', login_room_id = '' WHERE login_room_id = $1;", roomID); err != nil {
		return err
	}
	if err := ForgetRoomChat(ctx, database, roomID); err != nil {
		return err
	}
	logInfo("Raid: room " + roomID + " closed")
	return nil
}

// IsActiveMember is isActiveMember(database, roomId, userId), a member not kicked.
func IsActiveMember(ctx context.Context, database db.Database, roomID, userID string) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_room_member WHERE room_id = $1 AND user_id = $2 AND kicked = 0;", roomID, userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// PruneRoom is pruneRoom(database, roomId), the lazy rules (3.3): remove lobby members absent
// for kLobbyAbsentSec, promote a new master or close the room when the master has left, and
// send back to the lobby a room whose finished run every present member has collected. Quick
// rooms are left as they are (their only member is on scenes that do not poll).
func PruneRoom(ctx context.Context, database db.Database, roomID string) error {
	rooms, err := database.Exec(ctx,
		"SELECT master_user_id, quick_start, status, current_room_mission_id FROM raid_room"+
			" WHERE room_id = $1 AND status != $2;",
		roomID, KRoomClosed)
	if err != nil {
		return err
	}
	if rooms.Empty() || rooms.At(0).Int32("quick_start") == 1 {
		return nil
	}

	if err := dropAbsent(ctx, database, roomID); err != nil {
		return err
	}
	active, err := IsActiveMember(ctx, database, roomID, rooms.At(0).String("master_user_id"))
	if err != nil {
		return err
	}
	if !active {
		if err := handOver(ctx, database, roomID); err != nil {
			return err
		}
	}
	if rooms.At(0).Int32("status") == KRoomInField {
		return SettleRoomAfterRun(ctx, database, roomID, rooms.At(0).Int64("current_room_mission_id"))
	}
	return nil
}

// LeaveRoom is leaveRoom(database, userId, roomId), takes the player out of roomId. A kicked
// member keeps their row (no return); a master who leaves passes the room to the
// earliest-arrived member; the last one out closes it.
func LeaveRoom(ctx context.Context, database db.Database, userID, roomID string) error {
	if err := ForgetRoom(ctx, database, userID, roomID); err != nil {
		return err
	}
	room, err := database.Exec(ctx,
		"SELECT master_user_id, quick_start FROM raid_room WHERE room_id = $1 AND status != $2;",
		roomID, KRoomClosed)
	if err != nil {
		return err
	}
	if room.Empty() {
		return nil
	}
	// Leaving ends the player's share in the room's run: a stale ended = 0 row would
	// keep the run open after the last player left.
	if _, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET ended = 1, battle_serial = 0 WHERE room_mission_id ="+
			" (SELECT current_room_mission_id FROM raid_room WHERE room_id = $1) AND user_id = $2 AND ended = 0;",
		roomID, userID); err != nil {
		return err
	}
	// A kicked member's row stays as a block (4.10); only their login ids go (above).
	gone, err := database.Exec(ctx,
		"DELETE FROM raid_room_member WHERE room_id = $1 AND user_id = $2 AND kicked = 0;", roomID, userID)
	if err != nil {
		return err
	}
	if gone.AffectedRows() == 0 {
		return nil // not (or no longer) in it: someone else's room stays as it is
	}

	// A solo room has no one to hand over to.
	if room.At(0).Int32("quick_start") == 1 {
		return CloseRoom(ctx, database, roomID)
	}
	run, err := RoomRun(ctx, database, roomID)
	if err != nil {
		return err
	}
	if run != nil && run.Result == KRunRunning {
		left, err := database.Exec(ctx,
			"SELECT COUNT(*) AS n FROM raid_mission_user WHERE room_mission_id = $1 AND ended = 0;", run.ID)
		if err != nil {
			return err
		}
		if left.At(0).Int32("n") == 0 {
			if err := FinishRun(ctx, database, *run, KRunLost); err != nil {
				return err
			}
		}
	}
	if room.At(0).String("master_user_id") == userID {
		return handOver(ctx, database, roomID)
	}
	return nil
}

// RoomRow is roomRow(database, roomId, viewerId), an 8iBuZa3n row of roomId as viewerId sees
// it: the password for the master only, member_num counting the members not kicked,
// EnterableFlg and the window of the quest in progress computed. False when the room's row
// does not exist.
func RoomRow(ctx context.Context, database db.Database, roomID, viewerID string) (packets.RaidRoomInfo, bool, error) {
	var row packets.RaidRoomInfo
	rows, err := database.Exec(ctx,
		"SELECT r.world_id, r.master_user_id, r.mission_id, r.quick_start, r.playstyle_id, r.comment, r.password,"+
			" r.min_rc, r.min_lv, r.kick_flg, r.midway_joinable, r.quick_matching, r.helper_json, r.status,"+
			" r.mission_start_flg, r.mission_started_at,"+
			" (SELECT COUNT(*) FROM raid_room_member m WHERE m.room_id = r.room_id AND m.kicked = 0) AS members"+
			" FROM raid_room r WHERE r.room_id = $1;",
		roomID)
	if err != nil {
		return row, false, err
	}
	if rows.Empty() {
		return row, false, nil
	}
	room := rows.At(0)
	masterID := room.String("master_user_id")
	master, err := LoadProfile(ctx, database, masterID)
	if err != nil {
		return row, false, err
	}

	row.RoomID = roomID
	row.WorldID = room.String("world_id")
	row.MasterUserID = masterID
	row.MasterUserName = master.Name
	row.MasterUserLv = packets.I32Str(master.Level)
	row.MasterLeaderUnitID = master.LeaderUnitID
	row.MasterLeaderUnitLv = packets.I32Str(master.LeaderUnitLv)
	row.PlaystyleID = room.String("playstyle_id")
	row.MissionID = room.String("mission_id")
	row.MemberNum = packets.I32Str(room.Int32("members"))
	row.QuickStartFlg = packets.I32Str(room.Int32("quick_start"))
	row.QuickMatchingFlg = packets.I32Str(room.Int32("quick_matching"))
	row.MidwayJoinableFlg = packets.I32Str(room.Int32("midway_joinable"))
	row.KickFlg = packets.I32Str(room.Int32("kick_flg"))
	row.MinRc = packets.I32Str(room.Int32("min_rc"))
	row.MinLv = itoa(room.Int32("min_lv"))
	row.Comment = room.String("comment")
	// The client only reads the password in setSelRoomData, the master's edit form: no
	// one else receives it.
	password := room.String("password")
	if viewerID == masterID {
		row.Password = password
	}
	if password != "" {
		row.PasswordFlg = 1
	}
	row.DissolveTime = packets.I32Str(KRoomIdleSec)

	status := room.Int32("status")
	inField := status == KRoomInField || room.Int32("mission_start_flg") == 1
	if inField {
		row.MissionStartFlg = 1
	}
	row.MissionJoinableRestTime = packets.I32Str(midwayRest(status, int32(row.MidwayJoinableFlg),
		room.Int64("mission_started_at")))
	full := int32(row.MemberNum) >= RoomCapacity(row.MissionID)
	open := status != KRoomClosed && row.QuickStartFlg == 0 && !full
	if open && (!inField || row.MissionJoinableRestTime > 0) {
		row.EnterableFlg = 1
	}
	applyHelper(&row, room.String("helper_json"))
	return row, true, nil
}

// RoomResp is roomResp(database, userId, roomId), ROOM: the room and its members (the master
// first, then arrival order) for a live room, refreshing the reader's last_seen. Kick rows
// only go to the kicked player. Empty lists when the room no longer exists for this reader.
func RoomResp(ctx context.Context, database db.Database, userID, roomID string) (packets.RaidRoomResp, error) {
	var resp packets.RaidRoomResp
	// This request is the reader's heartbeat: refresh it BEFORE the absence rule,
	// otherwise a player coming back from squad editing removes themselves.
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_member SET last_seen = $1 WHERE room_id = $2 AND user_id = $3;",
		NowSeconds(), roomID, userID); err != nil {
		return resp, err
	}
	if err := PruneRoom(ctx, database, roomID); err != nil {
		return resp, err
	}
	// Only members see a room (4.1 rule 1). Kick rows count: the kicked player still
	// receives the room with their own D2ZKtGR9 row (rule 2).
	member, err := IsRoomMember(ctx, database, roomID, userID)
	if err != nil || !member {
		return resp, err
	}
	live, err := RoomIsLive(ctx, database, roomID)
	if err != nil {
		return resp, err
	}
	if !live {
		grace, err := RoomInGrace(ctx, database, roomID, userID)
		if err != nil || !grace {
			return resp, err
		}
	}
	// Applies a pending timeout before reading the members, so that a player who resumes
	// sees MissionStatus 4 rather than a finished run.
	if _, err := RoomRun(ctx, database, roomID); err != nil {
		return resp, err
	}

	row, ok, err := RoomRow(ctx, database, roomID, userID)
	if err != nil || !ok {
		return resp, err
	}
	run, err := database.Exec(ctx, "SELECT current_room_mission_id FROM raid_room WHERE room_id = $1;", roomID)
	if err != nil {
		return resp, err
	}
	runID := int32(run.At(0).Int64("current_room_mission_id"))
	// The master first, then arrival order. A kick row only goes to the kicked player,
	// to whom D2ZKtGR9 shows the kick notice.
	members, err := database.Exec(ctx,
		"SELECT user_id, ready, kicked, mission_status FROM raid_room_member WHERE room_id = $1"+
			" AND (kicked = 0 OR user_id = $2) ORDER BY CASE WHEN user_id = $3 THEN 0 ELSE 1 END, joined_at;",
		roomID, userID, row.MasterUserID)
	if err != nil {
		return resp, err
	}
	for _, m := range members.Rows() {
		out, err := memberRow(ctx, database, m, roomID, row.MissionID, runID)
		if err != nil {
			return resp, err
		}
		resp.Members = append(resp.Members, out)
	}
	resp.Rooms = append(resp.Rooms, row)
	return resp, nil
}

// RoomPartyGroup is roomPartyGroup(database, roomId), the squad list of the member cards
// (9PS8BLiC, RaidRoomPartyInfo) as a JSON object to graft into a room response ("" when no
// one has a squad). One row per unit of each member not kicked: their run squad during the
// room's run, otherwise their active raid squad (type 3, user_info.active_deck).
func RoomPartyGroup(ctx context.Context, database db.Database, roomID string) (string, error) {
	// A member of the run shows the squad they actually fielded (raid_mission_party,
	// helper included); the others their active raid squad.
	rows, err := database.Exec(ctx,
		"SELECT m.user_id, d.deck_num, d.member_type, d.disp_order, u.user_unit_id, u.unit_id, u.unit_lvl,"+
			" u.base_hp, u.add_hp, u.ext_hp, u.eqip_item_id, u.eqip_item_id2, u.unit_type_id, '' AS friend_id,"+
			" m.joined_at FROM raid_room_member m JOIN user_info i ON i.id = m.user_id"+
			" JOIN user_decks d ON d.user_id = m.user_id AND d.deck_type = $1 AND d.deck_num = i.active_deck"+
			" JOIN user_units u ON u.user_id = d.user_id AND u.user_unit_id = d.user_unit_id"+
			" WHERE m.room_id = $2 AND m.kicked = 0 AND NOT EXISTS (SELECT 1 FROM raid_mission_party p"+
			" JOIN raid_room r ON r.room_id = m.room_id WHERE p.room_mission_id = r.current_room_mission_id"+
			" AND p.user_id = m.user_id)"+
			" UNION ALL"+
			" SELECT m.user_id, 0, p.member_type, p.disp_order, p.user_unit_id, p.unit_id, p.unit_lv,"+
			" p.max_hp, 0, 0, 0, 0, p.unit_type_id, p.friend_id, m.joined_at"+
			" FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
			" JOIN raid_mission_party p ON p.room_mission_id = r.current_room_mission_id AND p.user_id = m.user_id"+
			" WHERE m.room_id = $3 AND m.kicked = 0 ORDER BY 15, 1, 4;",
		KRaidDeckType, roomID, roomID)
	if err != nil {
		return "", err
	}
	if rows.Empty() {
		return "", nil
	}
	b := []byte(`{"9PS8BLiC":[`)
	for i, row := range rows.Rows() {
		if i > 0 {
			b = append(b, ',')
		}
		party := roomPartyRow{
			userID: row.String("user_id"), userUnitID: row.String("user_unit_id"), unitID: row.String("unit_id"),
			imgType: "0", deckNo: row.String("deck_num"), memberType: row.String("member_type"),
			dispOrder: row.String("disp_order"), unitLv: row.String("unit_lvl"), baseHp: row.String("base_hp"),
			addHp: row.String("add_hp"), extHp: row.String("ext_hp"), sphere1: row.String("eqip_item_id"),
			sphere2: row.String("eqip_item_id2"), unitTypeID: row.String("unit_type_id"),
			friendUserID: row.String("friend_id"),
		}
		b = party.appendJSON(b)
	}
	return string(append(b, ']', '}')), nil
}

// RetireQuickRoom is retireQuickRoom(database, roomId), ends a quick room after its run is
// collected or abandoned: closed, login ids cleared, member rows kept so that the room
// answers them for kClosedRoomGraceSec.
func RetireQuickRoom(ctx context.Context, database db.Database, roomID string) error {
	if _, err := database.Exec(ctx,
		"UPDATE raid_room SET status = $1, mission_start_flg = 0, updated_at = $2, closed_at = $3"+
			" WHERE room_id = $4;",
		KRoomClosed, NowSeconds(), NowSeconds(), roomID); err != nil {
		return err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_member SET mission_status = 0 WHERE room_id = $1;", roomID); err != nil {
		return err
	}
	_, err := database.Exec(ctx,
		"UPDATE raid_user SET login_world_id = '', login_room_id = '' WHERE login_room_id = $1;", roomID)
	return err
}

// MemberMissionStatus is memberMissionStatus(database, roomId, userId), a member's
// raid_room_member.mission_status, -1 when they are not a member (not kicked).
func MemberMissionStatus(ctx context.Context, database db.Database, roomID, userID string) (int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT mission_status FROM raid_room_member WHERE room_id = $1 AND user_id = $2 AND kicked = 0;",
		roomID, userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return -1, nil
	}
	return rows.At(0).Int32("mission_status"), nil
}

// SendReadyMembers is sendReadyMembers(database, roomId, masterId), the master has left
// (5.2): every other ready member gets mission_status 1, which sends them to RaidFieldReady
// on their next poll. Returns the number of members sent.
func SendReadyMembers(ctx context.Context, database db.Database, roomID, masterID string) (int32, error) {
	// A member without an orb stays in the lobby: their own MissionStart would be rejected.
	sent, err := database.Exec(ctx,
		"UPDATE raid_room_member SET mission_status = $1 WHERE room_id = $2 AND user_id != $3"+
			" AND kicked = 0 AND ready = 1 AND mission_status = 0"+
			" AND NOT EXISTS (SELECT 1 FROM raid_user u WHERE u.user_id = raid_room_member.user_id"+
			" AND u.aube < 1 AND NOT (u.aube_ts > 0 AND u.aube_ts <= $4));",
		KRunRunning, roomID, masterID, NowSeconds()-int64(KAubeRecoverSec))
	if err != nil {
		return 0, err
	}
	return int32(sent.AffectedRows()), nil
}

// SettleRoomAfterRun is settleRoomAfterRun(database, roomId, runId), after a run in a shared
// room: back to the lobby when every present member of runId has collected it (MissionEnd)
// or has left. Nothing otherwise.
func SettleRoomAfterRun(ctx context.Context, database db.Database, roomID string, runID int64) error {
	run, err := RoomRun(ctx, database, roomID)
	if err != nil {
		return err
	}
	if run == nil || run.ID != runID || run.Result == KRunRunning {
		return nil
	}
	// A member who never comes back must not hold the room on a finished run forever:
	// only members seen recently are waited for.
	pending, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM raid_mission_user u JOIN raid_room_member m"+
			" ON m.room_id = $1 AND m.user_id = u.user_id"+
			" WHERE u.room_mission_id = $2 AND u.ended = 0 AND m.last_seen >= $3;",
		roomID, runID, NowSeconds()-int64(KLobbyAbsentSec))
	if err != nil {
		return err
	}
	if pending.At(0).Int32("n") > 0 {
		return nil
	}
	back, err := database.Exec(ctx,
		"UPDATE raid_room SET status = $1, mission_start_flg = 0, updated_at = $2 WHERE room_id = $3 AND status = $4;",
		KRoomLobby, NowSeconds(), roomID, KRoomInField)
	if err != nil {
		return err
	}
	if back.AffectedRows() == 0 {
		return nil
	}
	// Members holding this run's result keep it (2..4); all the others go back to the
	// lobby.
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_member SET ready = 0, mission_status = CASE WHEN EXISTS (SELECT 1 FROM raid_mission_user u"+
			" WHERE u.room_mission_id = $1 AND u.user_id = raid_room_member.user_id AND u.ended = 0)"+
			" THEN mission_status ELSE 0 END WHERE room_id = $2;",
		runID, roomID); err != nil {
		return err
	}
	logInfo("Raid: room " + roomID + " back in the lobby after run " + itoa(runID))
	return nil
}
