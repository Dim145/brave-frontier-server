package raid

// Port of gme/handlers/Raid.cpp: classic Raid, slice 1, from the Raid button of the home
// screen to a solo room.
//
// The client goes through RaidInitConnect (RaidUserInfo) -> RaidInitScene (terms through
// RaidAgreement) -> RaidWorldScene (RaidWorloInfo) -> quest lists (no request, filtered by
// the permits) -> choice of the helper (RaidRoomFriendGet) -> RaidQuickCheckScene
// (RoonItemEdit/UpDateCash queued, then RaidQuickStart) -> RaidFieldReady, whose
// RaidMissionStart opens the run (raid_field_handlers.go).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("RaidUserInfo", RaidUserInfo)
	handlers.Register("RaidAgreement", RaidAgreement)
	handlers.Register("RaidWorloInfo", RaidWorloInfo)
	handlers.Register("RaidRoomFriendGet", RaidRoomFriendGet)
	handlers.Register("RaidQuickStart", RaidQuickStart)
	handlers.Register("RaidRoonItemEdit", RaidRoonItemEdit)
	handlers.Register("RaidUpDateCash", RaidUpDateCash)
	handlers.Register("RaidExit", RaidExit)
	handlers.Register("RaidRoomDissolve", RaidRoomDissolve)
	handlers.Register("RaidRoomInfo", RaidRoomInfo)
}

// noHelper is noHelper(raw), true when the raw helper group names nobody (absent, or an empty
// list).
func noHelper(raw string) bool {
	return raw == "" || raw == "[]" || raw == "[{}]"
}

// requestedRoom is requestedRoom(req, userId), the room a request names, otherwise the one
// where the player is logged in.
func requestedRoom(ctx context.Context, req *packets.RaidRoomReq, userID string) (string, error) {
	if len(req.Room) > 0 && req.Room[0].RoomID != "" {
		return req.Room[0].RoomID, nil
	}
	user, err := gmeraid.LoadRaidUser(ctx, theDb(), userID)
	if err != nil {
		return "", err
	}
	return user.LoginRoomID, nil
}

// blackListGroup is blackListGroup(identity), the blacklist of the responses that carry it:
// the world screen opens the blacklist scene (1225) without a request of its own. Omitted
// while it is empty.
func blackListGroup(ctx context.Context, identity gme.UserIdentity) (*[]packets.FriendInfo, error) {
	rows, err := gmeraid.BlackListRows(ctx, theDb(), identity)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows, nil
}

// itemGroup is itemGroup(userId, kind), a stored list of raid items, omitted while it is
// empty.
func itemGroup(ctx context.Context, userID string, kind int32) (*[]packets.UserEquipItemInfo, error) {
	slots, err := gmeraid.LoadSet(ctx, theDb(), userID, kind)
	if err != nil {
		return nil, err
	}
	rows := gmeraid.SetRows(slots)
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows, nil
}

// RaidUserInfo is HANDLEF(RaidUserInfo) (jJZ01VQo), the first request after the Raid button.
func RaidUserInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidBareReq
	readRaidRequest("RaidUserInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	resp, err := gmeraid.UserInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.BlackList, err = blackListGroup(ctx, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	// The room screens show the stored set after a restart.
	if resp.ItemSet, err = itemGroup(ctx, identity.UserID, gmeraid.KItemSetKind); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.ItemReserve, err = itemGroup(ctx, identity.UserID, gmeraid.KItemReserveKind); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidUserInfo: " + identity.UserID + " rc " + itoa(int32(resp.User.Rc)) + " agreement " +
		itoa(int32(resp.User.Agreement)) + " room '" + resp.User.LoginRoomID + "', " + itoa(len(resp.Permit)) +
		" permitted mission(s)")
	return reply(&resp, ""), nil
}

// RaidAgreement is HANDLEF(RaidAgreement) (Cu94xU8j), the button that accepts the terms.
func RaidAgreement(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidBareReq
	readRaidRequest("RaidAgreement", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if _, err := gmeraid.LoadRaidUser(ctx, theDb(), identity.UserID); err != nil { // the row exists first
		return handlers.HandleResult{}, err
	}
	if err := gmeraid.AcceptAgreement(ctx, theDb(), identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidAgreement: " + identity.UserID + " accepted the raid terms")
	resp, err := gmeraid.UserInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidWorloInfo is HANDLEF(RaidWorloInfo) (H7GRp01L, the client's spelling), the list of
// worlds.
func RaidWorloInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidBareReq
	readRaidRequest("RaidWorloInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := gmeraid.WorldInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.BlackList, err = blackListGroup(ctx, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidRoomFriendGet is HANDLEF(RaidRoomFriendGet) (Xe2UB3A8), the choice of the helper: the
// same Social list as FriendGet, under the raid key (FriendInfo, not ReinforcementInfo: no
// strangers here).
func RaidRoomFriendGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidRoomReq
	readRaidRequest("RaidRoomFriendGet", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.RaidRoomFriendGetResp
	caught, err := tryDb(func() error {
		peak, err := gme.GetPlayerPeak(ctx, theDb(), identity)
		if err != nil {
			return err
		}
		roster, err := gme.LoadFriendRoster(ctx, theDb(), identity, false)
		if err != nil {
			return err
		}
		resp.Friends = gme.SocialList(roster, peak)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		// An empty list is a valid response (RAID_NO_FRIEND + the button without a helper).
		logWarn("RaidRoomFriendGet: roster query failed: " + caught.Msg)
	}
	logInfo("RaidRoomFriendGet: " + itoa(len(resp.Friends)) + " helper(s) for " + identity.UserID)
	return reply(&resp, ""), nil
}

// RaidQuickStart is HANDLEF(RaidQuickStart) (CWeTY8BQ), a solo room with a single member.
// The orb is not spent here but at MissionStart.
func RaidQuickStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidRoomReq
	readRaidRequest("RaidQuickStart", json, &req)
	// RaidHelperPeek: the helper (ZX7gzQ6s) kept as raw JSON, sent back as the client built it.
	peek := peekRawMember(json, "ZX7gzQ6s")
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	missionID := ""
	if len(req.Room) > 0 {
		missionID = req.Room[0].MissionID
	}
	mission := gmeraid.FindMission(missionID)
	if mission == nil {
		return handlers.RefuseToHome("That raid quest does not exist.",
			"RaidQuickStart: unknown mission '"+missionID+"'"), nil
	}

	user, err := gmeraid.LoadRaidUser(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if int32(mission.RcID) > user.Rc {
		return handlers.RefuseToHome("Your Raid Class is too low for that quest.",
			"RaidQuickStart: mission "+missionID+" needs rc "+itoa(int32(mission.RcID))), nil
	}

	helper := ""
	if !noHelper(peek) {
		helper = peek
	}
	roomID, err := gmeraid.CreateSoloRoom(ctx, theDb(), identity.UserID, missionID, helper)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	room, err := gmeraid.RoomResp(ctx, theDb(), identity.UserID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.RaidQuickStartResp
	resp.Rooms = room.Rooms
	resp.Members = room.Members
	info, err := gmeraid.UserInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.User = info.User

	out := reply(&resp, "")
	// The helper sent back as is: it lands in RaidInfo::setSelFriendInfo. Omitted entirely
	// without a helper.
	if !out.IsError() && helper != "" && out.SuccessJSON != "" && out.SuccessJSON[len(out.SuccessJSON)-1] == '}' {
		out.SuccessJSON = out.SuccessJSON[:len(out.SuccessJSON)-1] + `,"ZX7gzQ6s":` + helper + "}"
	}
	without := " without"
	if helper != "" {
		without = " with"
	}
	logInfo("RaidQuickStart: " + identity.UserID + " opened solo room " + roomID + " for mission " + missionID +
		without + " a helper")
	return out, nil
}

// RaidRoonItemEdit is HANDLEF(RaidRoonItemEdit) (bv9xt3m6, sic), queued by the room scenes.
// If it fails the queue stops and QuickStart never goes out: it always answers. It carries
// the whole raid set (Fihk73ZR) and reserve (GvV1w4yM) filled from item storage: the
// difference per item moves out of / into user_items, all or nothing.
func RaidRoonItemEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidBareReq
	readRaidRequest("RaidRoonItemEdit", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	body := gme.NewRaidRequest(json)
	if err := gmeraid.TouchLoginRoom(ctx, theDb(), identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}

	stored, err := func() (bool, error) {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return false, err
		}
		defer tx.Release()
		stored, err := gmeraid.StoreRoomItems(ctx, tx, identity,
			gmeraid.ReadSetRows(body, "Fihk73ZR"), gmeraid.ReadSetRows(body, "GvV1w4yM"))
		if err != nil {
			return false, err
		}
		if !stored {
			_ = tx.Rollback()
		} else if !gme.CommitTransaction(tx) {
			logError("RaidRoonItemEdit: item move of " + identity.UserID + " did not commit")
		}
		return stored, nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if stored {
		return handlers.Success("{}"), nil
	}
	// Rejected (item storage does not cover it): answer with what the server holds, so that the
	// room screens show the real lists.
	out := "{"
	for _, list := range []struct {
		key  string
		kind int32
	}{{"Fihk73ZR", gmeraid.KItemSetKind}, {"GvV1w4yM", gmeraid.KItemReserveKind}} {
		rows, err := itemGroup(ctx, identity.UserID, list.kind)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if rows == nil {
			continue
		}
		if len(out) > 1 {
			out += `,"`
		} else {
			out += `"`
		}
		out += list.key + `":` + gmeraid.WriteSlice(*rows)
	}
	return handlers.Success(out + "}"), nil
}

// RaidUpDateCash is HANDLEF(RaidUpDateCash) (XTban70i), queued like RoonItemEdit. Its
// 79PaHFBh.X6WBc9kJ is the constant 1, not a squad number: nothing to store.
func RaidUpDateCash(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidBareReq
	readRaidRequest("RaidUpDateCash", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmeraid.TouchLoginRoom(ctx, theDb(), identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidUpDateCash: acknowledged for " + identity.UserID)
	return handlers.Success("{}"), nil
}

// RaidExit is HANDLEF(RaidExit) (jqi71nWu), leaving the room.
func RaidExit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidRoomReq
	readRaidRequest("RaidExit", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	roomID, err := requestedRoom(ctx, &req, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if roomID != "" {
		// One transaction: leaving can promote a master or close the room.
		err := func() error {
			tx, err := gme.NewTransaction(ctx, theDb())
			if err != nil {
				return err
			}
			defer tx.Release()
			if err := gmeraid.LeaveRoom(ctx, tx, identity.UserID, roomID); err != nil {
				return err
			}
			if !gme.CommitTransaction(tx) {
				logError("RaidExit: leaving room " + roomID + " did not commit for " + identity.UserID)
			}
			return nil
		}()
		if err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo("RaidExit: " + identity.UserID + " left room '" + roomID + "'")
	resp, err := gmeraid.UserInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidRoomDissolve is HANDLEF(RaidRoomDissolve) (H8N1R0TE), the master closes the room;
// also what RaidInitScene sends after repeated errors.
func RaidRoomDissolve(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidRoomReq
	readRaidRequest("RaidRoomDissolve", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	roomID, err := requestedRoom(ctx, &req, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if roomID != "" {
		// Rule 3 of 3.3: the master closes the room for everyone; anyone else only leaves.
		err := func() error {
			tx, err := gme.NewTransaction(ctx, theDb())
			if err != nil {
				return err
			}
			defer tx.Release()
			master, err := tx.Exec(ctx,
				"SELECT 1 FROM raid_room WHERE room_id = $1 AND master_user_id = $2 AND status != $3;",
				roomID, identity.UserID, gmeraid.KRoomClosed)
			if err != nil {
				return err
			}
			if master.Empty() {
				err = gmeraid.LeaveRoom(ctx, tx, identity.UserID, roomID)
			} else {
				err = gmeraid.CloseRoom(ctx, tx, roomID)
			}
			if err != nil {
				return err
			}
			if !gme.CommitTransaction(tx) {
				logError("RaidRoomDissolve: room " + roomID + " change did not commit for " + identity.UserID)
			}
			return nil
		}()
		if err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo("RaidRoomDissolve: " + identity.UserID + " dissolved room '" + roomID + "'")
	resp, err := gmeraid.UserInfoResp(ctx, theDb(), identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidRoomInfo is HANDLEF(RaidRoomInfo) (0VxE6kTW), the 4 s heartbeat of the lobby and the
// resume path. A ROOM THAT IS GONE IS A REJECTION, NOT AN EMPTY LIST: an empty 8iBuZa3n never
// reaches readParam, the lobby would keep the room and poll forever. A kicked member still
// receives the room with its own row marked (D2ZKtGR9) until its RaidExit.
func RaidRoomInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.RaidRoomReq
	readRaidRequest("RaidRoomInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	body := gme.NewRaidRequest(json)

	roomID, err := requestedRoom(ctx, &req, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := gmeraid.RoomResp(ctx, theDb(), identity.UserID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(resp.Rooms) == 0 {
		if err := gmeraid.ForgetRoom(ctx, theDb(), identity.UserID, roomID); err != nil {
			return handlers.HandleResult{}, err
		}
		return handlers.RefuseToRetry("This Room is no longer available.",
			"RaidRoomInfo: room '"+roomID+"' is gone for "+identity.UserID), nil
	}
	cursor := gme.RaidRequestNumberOf(body.Node("pw38qdui"), "NLKce95n", 0)
	member, err := gmeraid.IsChatMember(ctx, theDb(), roomID, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if member {
		chat, err := gmeraid.ChatDelta(ctx, theDb(), roomID, cursor)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if len(chat) > 0 {
			resp.Chat = &chat
		}
	}
	// The member card draws each member's squad from 9PS8BLiC.
	out := reply(&resp, "")
	if !out.IsError() {
		party, err := gmeraid.RoomPartyGroup(ctx, theDb(), roomID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		out.SuccessJSON = gmeraid.MergeJSON(out.SuccessJSON, party)
	}
	return out, nil
}
