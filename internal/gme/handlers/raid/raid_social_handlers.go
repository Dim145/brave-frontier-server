package raid

// Port of gme/handlers/RaidSocialHandlers.cpp: the social side of a room (round 2): stamp
// lobby, blacklist, the player's raid archives and choice of the helper.
//
// SOME MUST NEVER REJECT. RaidChatScene answers -4000 by sending the player back through
// 1201, and FriendRemove also comes from the generic squad editor, which knows nothing about
// raids. Lobby, lobby log, helper removal and player info therefore answer a success whatever
// happens; a non-member simply receives no rows.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("RaidSendChat", RaidSendChat)
	handlers.Register("RaidGetChatLog", RaidGetChatLog)
	handlers.Register("RaidUpdateBlackList", RaidUpdateBlackList)
	handlers.Register("RaidGetPlayerInfo", RaidGetPlayerInfo)
	handlers.Register("RaidFrlendSelect", RaidFrlendSelect)
	handlers.Register("RaidFriendRemove", RaidFriendRemove)
}

// inLobby is inLobby(roomId, userId), the caller's live membership, for the choice of the
// helper (lobby only).
func inLobby(ctx context.Context, roomID, userID string) (bool, error) {
	rows, err := theDb().Exec(ctx,
		"SELECT 1 FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
			" WHERE m.room_id = $1 AND m.user_id = $2 AND m.kicked = 0 AND m.mission_status = 0 AND r.status != $3;",
		roomID, userID, gmeraid.KRoomClosed)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// friendHelper is friendHelper(identity, friendId), a friend's helper as the server builds it
// (NPC list first, then real friends); "" when it is not a friend.
func friendHelper(ctx context.Context, identity gme.UserIdentity, friendID string) (string, error) {
	peak, err := gme.GetPlayerPeak(ctx, theDb(), identity)
	if err != nil {
		return "", err
	}
	roster, err := gme.LoadFriendRoster(ctx, theDb(), identity, false)
	if err != nil {
		return "", err
	}
	for _, entry := range gme.SocialList(roster, peak) {
		if entry.UserID == friendID {
			return gmeraid.WriteSlice([]packets.FriendInfo{entry}), nil
		}
	}

	relations, err := gme.LoadRelations(ctx, theDb(), identity.UserID)
	if err != nil {
		return "", err
	}
	for i := range relations {
		rel := &relations[i]
		if rel.OtherID != friendID || rel.State != gme.KRelFriend {
			continue
		}
		// No helper from the other side of the Sandbox line.
		same, err := gme.Sandbox.SamePool(ctx, theDb(), identity.UserID, friendID)
		if err != nil || !same {
			return "", err
		}
		card, ok, err := gme.LoadPlayerCard(ctx, theDb(), friendID)
		if err != nil || !ok {
			return "", err
		}
		row := gme.FriendInfoFromCard(card, gme.KRelFriend, rel)
		return gmeraid.WriteSlice([]packets.FriendInfo{row}), nil
	}
	return "", nil
}

// ownUnitHelper is ownUnitHelper(identity, req), one of the caller's OWN units, offered by
// RaidUnitSelectionScene for quests with an imposed element. Only a unit they own and do not
// field in the active raid squad; the card is rebuilt from user_units: nothing of the
// client's FriendInfo is trusted.
func ownUnitHelper(ctx context.Context, identity gme.UserIdentity, req *gme.RaidRequest) (string, error) {
	userUnitID := req.Text("ZX7gzQ6s", "edy7fq3L")
	// Not a unit of the fielded raid squad (type 3, the squad number that the active squad of
	// UserInfo names).
	inSquad, err := theDb().Exec(ctx,
		"SELECT 1 FROM user_decks d JOIN user_info i ON i.id = d.user_id WHERE d.user_id = $1"+
			" AND d.user_unit_id = $2 AND d.deck_type = $3 AND d.deck_num = i.active_deck;",
		identity.UserID, userUnitID, gmeraid.KRaidDeckType)
	if err != nil {
		return "", err
	}
	if userUnitID == "" || !inSquad.Empty() {
		return "", nil
	}
	card, ok, err := gme.LoadUnitCard(ctx, theDb(), identity.UserID, userUnitID)
	if err != nil || !ok {
		return "", err
	}
	// friend type 0: the caller's unit is nobody's friend.
	return gmeraid.WriteSlice([]packets.FriendInfo{gme.FriendInfoFromCard(card, 0, nil)}), nil
}

// RaidSendChat is HANDLEF(RaidSendChat) (dYIy6Eu8), a stamp. The response MUST carry the
// delta with the sender's new row: RaidChatScene::checkSendSuccess resends as long as it does
// not see it.
func RaidSendChat(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	chat := gmeraid.ReadChatRequest(call.req)
	var resp packets.RaidChatResp
	member, err := gmeraid.IsChatMember(ctx, theDb(), chat.RoomID, call.identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if member {
		if _, err := gmeraid.PostStamp(ctx, theDb(), chat.RoomID, call.identity.UserID, chat.ChatType, chat.Content); err != nil {
			return handlers.HandleResult{}, err
		}
		rows, err := gmeraid.ChatDelta(ctx, theDb(), chat.RoomID, chat.AfterLogID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if len(rows) > 0 {
			resp.Chat = &rows
		}
	}
	return reply(&resp, ""), nil
}

// RaidGetChatLog is HANDLEF(RaidGetChatLog) (k5pMN68B), the lobby poll on the field (>= 5 s).
// The client appends the rows without deduplicating: only the rows after its cursor go out.
func RaidGetChatLog(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	chat := gmeraid.ReadChatRequest(call.req)
	var resp packets.RaidChatResp
	member, err := gmeraid.IsChatMember(ctx, theDb(), chat.RoomID, call.identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if member {
		rows, err := gmeraid.ChatDelta(ctx, theDb(), chat.RoomID, chat.AfterLogID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if len(rows) > 0 {
			resp.Chat = &rows
		}
	}
	return reply(&resp, ""), nil
}

// RaidUpdateBlackList is HANDLEF(RaidUpdateBlackList) (4igfcyIm), op 1 add (member card), op
// 3 remove (blacklist detail). Answers with the caller's whole list.
func RaidUpdateBlackList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	edit := gmeraid.ReadBlackListEdit(call.req)
	result, err := gmeraid.UpdateBlackList(ctx, theDb(), call.identity, edit.TargetUserID, edit.Op)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	switch result {
	case gmeraid.BlackListFull:
		return handlers.RefuseToRetry("Your Black List is full.",
			"RaidUpdateBlackList: list of "+call.identity.UserID+" is full"), nil
	case gmeraid.BlackListInvalid:
		return handlers.RefuseToRetry("That player could not be found.",
			"RaidUpdateBlackList: invalid target '"+edit.TargetUserID+"'"), nil
	}
	var resp packets.RaidBlackListResp
	if resp.List, err = gmeraid.BlackListRows(ctx, theDb(), call.identity); err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidGetPlayerInfo is HANDLEF(RaidGetPlayerInfo) (81zkMjfN), the player's raid archives
// (RaidPlayerInfoResultScene 1209). Read-only; never rejects.
func RaidGetPlayerInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var resp packets.RaidPlayerInfoResp
	if resp.Info, err = gmeraid.ArchiveInfo(ctx, theDb(), call.identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidFrlendSelect is HANDLEF(RaidFrlendSelect) (u59zdKCw, sic), choose the helper for the
// room's quest: a friend's unit, or one of the caller's units outside the squad. The server
// builds (or checks) the FriendInfo and stores it on the member's row.
func RaidFrlendSelect(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	lobby, err := inLobby(ctx, call.roomID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !lobby {
		return handlers.RefuseToRetry("This Room is no longer available.",
			"RaidFrlendSelect: "+userID+" is not in the lobby of room '"+call.roomID+"'"), nil
	}
	picked := call.req.Text("ZX7gzQ6s", "h7eY3sAK")
	var helper string
	if picked == userID {
		helper, err = ownUnitHelper(ctx, call.identity, call.req)
	} else {
		helper, err = friendHelper(ctx, call.identity, picked)
	}
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if helper == "" {
		return handlers.RefuseToRetry("That helper is not available.",
			"RaidFrlendSelect: "+userID+" picked unknown helper '"+picked+"'"), nil
	}

	if _, err := theDb().Exec(ctx,
		"UPDATE raid_room_member SET helper_json = $1 WHERE room_id = $2 AND user_id = $3;",
		helper, call.roomID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidFrlendSelect: " + userID + " picked helper " + picked + " in room " + call.roomID)
	resp, err := gmeraid.RoomResp(ctx, theDb(), userID, call.roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, `{"ZX7gzQ6s":`+helper+"}"), nil
}

// RaidFriendRemove is HANDLEF(RaidFriendRemove) (u59zdKCi), remove the helper. Always
// succeeds: the squad editor also sends it, outside any raid scene.
func RaidFriendRemove(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.roomID == "" {
		return handlers.Success("{}"), nil
	}
	member, err := gmeraid.IsActiveMember(ctx, theDb(), call.roomID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !member {
		return handlers.Success("{}"), nil
	}
	if _, err := theDb().Exec(ctx,
		"UPDATE raid_room_member SET helper_json = '' WHERE room_id = $1 AND user_id = $2;", call.roomID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	room, err := gmeraid.RoomResp(ctx, theDb(), userID, call.roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(room.Rooms) == 0 {
		return handlers.Success("{}"), nil
	}
	return reply(&room, ""), nil
}
