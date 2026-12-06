package raid

// Port of gme/handlers/RaidHandlerSupport.hpp (namespace gme::raid::handlers): the shared
// plumbing of the raid field and battle handlers, plus helpers specific to the Go package
// (log, identity, reading of RaidHelperPeek, try/catch).
//
// REJECTIONS ON THE FIELD ARE RETRIES. The noticeOK of each raid scene calls
// RaidSceneBase::connectErrorInit, which re-enters the raid through scene 1201: RaidUserInfo,
// then RaidInitScene resumes the connection room (or falls back to the world list once the
// server has emptied it). Each rejection is therefore a refuseToRetry that leaves the server
// consistent with what the next RaidUserInfo will say.

import (
	"context"
	"errors"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

// logInfo, logWarn, logError are LOG_INFO, LOG_WARN, LOG_ERROR.
func logInfo(msg string)  { handlers.Logger().Info(msg) }
func logWarn(msg string)  { handlers.Logger().Warn(msg) }
func logError(msg string) { handlers.Logger().Error(msg) }

// itoa is std::to_string of a signed integer.
func itoa[T ~int32 | ~int64 | ~int](v T) string { return strconv.FormatInt(int64(v), 10) }

// theDb is theDb().
func theDb() *db.DB { return handlers.TheDb() }

// userIdentity is (co_await gme::getUserIdentity(theDb(), login)).nonEmpty().
func userIdentity(ctx context.Context, login packets.LoginInfoReq) (gme.UserIdentity, error) {
	res, err := gme.GetUserIdentity(ctx, theDb(), login, false, false)
	if err != nil {
		return gme.UserIdentity{}, err
	}
	return res.NonEmpty()
}

// readRaidRequest is readRaidRequest<T>(name, json) of Raid.cpp:
// glz::read<{.error_on_unknown_keys = false}>, an error only logged.
func readRaidRequest(name, json string, req packets.Packet) {
	_ = handlers.ReadRequest(name, json, req)
}

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException& ex)" block: a
// *db.Error returned or raised is caught and returned in caught; any other error is returned
// in err, any other panic continues.
func tryDb(fn func() error) (caught *db.Error, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*db.Error)
			if !ok {
				panic(r)
			}
			caught, err = e, nil
		}
	}()
	if err = fn(); err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			return dbErr, nil
		}
	}
	return nil, err
}

// fieldCall is struct FieldCall, the caller, the lenient body and the run it names.
type fieldCall struct {
	identity gme.UserIdentity
	req      *gme.RaidRequest
	run      *gmeraid.RaidRun
}

// openFieldCall is openFieldCall(json).
func openFieldCall(ctx context.Context, json string) (fieldCall, error) {
	var bare packets.RaidBareReq
	if err := packets.Unmarshal([]byte(json), &bare); err != nil {
		logWarn("Raid field: login parse error: " + err.Error())
	}
	identity, err := userIdentity(ctx, bare.LoginInfo)
	if err != nil {
		return fieldCall{}, err
	}
	call := fieldCall{identity: identity, req: gme.NewRaidRequest(json)}
	if call.run, err = gmeraid.RequestRun(ctx, theDb(), call.req, identity.UserID); err != nil {
		return fieldCall{}, err
	}
	if call.run != nil {
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_room_member SET last_seen = $1 WHERE room_id = $2 AND user_id = $3;",
			gmeraid.NowSeconds(), call.run.RoomID, identity.UserID); err != nil {
			return fieldCall{}, err
		}
	}
	return call, nil
}

// roomCall is struct RoomCall, a lobby-side request: the caller, the lenient body and the
// room it names (or the connection room).
type roomCall struct {
	identity gme.UserIdentity
	req      *gme.RaidRequest
	roomID   string
}

// openRoomCall is openRoomCall(json).
func openRoomCall(ctx context.Context, json string) (roomCall, error) {
	var bare packets.RaidBareReq
	if err := packets.Unmarshal([]byte(json), &bare); err != nil {
		logWarn("Raid room: login parse error: " + err.Error())
	}
	identity, err := userIdentity(ctx, bare.LoginInfo)
	if err != nil {
		return roomCall{}, err
	}
	call := roomCall{identity: identity, req: gme.NewRaidRequest(json)}
	call.roomID = call.req.Text("8iBuZa3n", "8VYd6xSX")
	if call.roomID == "" {
		user, err := gmeraid.LoadRaidUser(ctx, theDb(), identity.UserID)
		if err != nil {
			return roomCall{}, err
		}
		call.roomID = user.LoginRoomID
	}
	// MULTIPLAYER 3.3 rule 1: every raid request that names a room refreshes the caller's
	// presence.
	if call.roomID != "" {
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_room_member SET last_seen = $1 WHERE room_id = $2 AND user_id = $3;",
			gmeraid.NowSeconds(), call.roomID, identity.UserID); err != nil {
			return roomCall{}, err
		}
	}
	return call, nil
}

// midwayRefusal is midwayRefusal(database, roomId, userId): can userId go into the room's
// running quest now (ReadyUp 2, then their own MissionStart)? "" = yes: the master took them
// along ready (mission_status already 1), or the room takes arrivals during the quest and the
// window (kMidwayJoinWindowSec) is still open.
func midwayRefusal(ctx context.Context, database db.Database, roomID, userID string) (string, error) {
	rows, err := database.Exec(ctx,
		"SELECT r.status, r.midway_joinable, r.mission_started_at, r.mission_id, m.mission_status"+
			" FROM raid_room r JOIN raid_room_member m ON m.room_id = r.room_id"+
			" WHERE r.room_id = $1 AND m.user_id = $2 AND m.kicked = 0;",
		roomID, userID)
	if err != nil {
		return "", err
	}
	if rows.Empty() || rows.At(0).Int32("status") != gmeraid.KRoomInField {
		return "room " + roomID + " is not on a quest", nil
	}
	run, err := gmeraid.RoomRun(ctx, database, roomID)
	if err != nil {
		return "", err
	}
	if run == nil || run.Result != gmeraid.KRunRunning {
		return "the quest of room " + roomID + " is over", nil
	}
	// A member who left this run cannot get ready for it again: their MissionStart would be
	// rejected ("You have left this raid") forever.
	left, err := database.Exec(ctx,
		"SELECT 1 FROM raid_mission_user WHERE room_mission_id = $1 AND user_id = $2 AND ended = 1;",
		run.ID, userID)
	if err != nil {
		return "", err
	}
	if !left.Empty() {
		return userID + " already left run " + itoa(run.ID), nil
	}
	row := rows.At(0)
	if row.Int32("mission_status") == gmeraid.KRunRunning {
		return "", nil
	}
	mission := gmeraid.FindMission(row.String("mission_id"))
	user, err := gmeraid.LoadRaidUser(ctx, database, userID)
	if err != nil {
		return "", err
	}
	if row.Int32("midway_joinable") != 1 ||
		gmeraid.NowSeconds() >= row.Int64("mission_started_at")+int64(gmeraid.KMidwayJoinWindowSec) ||
		mission == nil || int32(mission.RcID) > user.Rc {
		return userID + " may not join room " + roomID + "'s quest midway", nil
	}
	return "", nil
}

// reply is reply(name, resp, extra = {}), the written packet, with extra grafted on
// (mergeJson). glz::write_json cannot fail on these packets: no "Serialization error".
func reply(resp packets.Packet, extra string) handlers.HandleResult {
	buffer := string(packets.Marshal(resp))
	if extra == "" {
		return handlers.Success(buffer)
	}
	return handlers.Success(gmeraid.MergeJSON(buffer, extra))
}

// raidUnitsGroup is raidUnitsGroup(identity, runId), RaidUserUnitInfo (CEVQ4p7A) of the own
// units of runId's squad, as a JSON object to graft ("" with nothing to send). WITHOUT IT,
// EVERY RAID BATTLE CRASHES: during the quest, the client looks up each own wc2DiMY1 row in
// RaidUserUnitInfoList and passes it unchecked to PlayerUnit::initialize.
func raidUnitsGroup(ctx context.Context, identity gme.UserIdentity, runID int64) (string, error) {
	rows, err := theDb().Exec(ctx,
		"SELECT user_unit_id FROM raid_mission_party WHERE room_mission_id = $1 AND user_id = $2 AND friend_id = ''"+
			" ORDER BY disp_order;",
		runID, identity.UserID)
	if err != nil {
		return "", err
	}
	var ids []uint32
	for _, row := range rows.Rows() {
		if id := strtoul(row.String("user_unit_id")); id > 0 {
			ids = append(ids, uint32(id))
		}
	}
	units, err := gme.ReadUserUnits(ctx, theDb(), identity, ids)
	if err != nil {
		return "", err
	}
	if len(units) == 0 {
		return "", nil
	}
	return `{"CEVQ4p7A":` + gmeraid.WriteSlice(units) + "}", nil
}

// noRun is noRun(name, userId).
func noRun(name, userID string) handlers.HandleResult {
	return handlers.RefuseToRetry("This raid has already ended.", name+": no live run for "+userID)
}
