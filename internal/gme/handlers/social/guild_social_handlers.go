package social

// Port of gme/handlers/GuildSocialHandlers.cpp: guilds between real players: search, a
// friend's guild, the requests screen, accept and decline, settings and board. Every
// rejection replies like a success (an error would close the session); the reason is in
// the log.
//
//	GuildSearch (R38ba9M3), GuildMemberGuildInfo (38bSeq81), GuildJoinedList (3890ab5j),
//	GuildUpdate (92bDoqBi), GuildBoardInfo (J93ki3Bw), GuildBoardPost (X89bDai1),
//	GuildInviteManage (1D8bba8D), InboxMessageManage (rYSfaC4P).

import (
	"context"
	"fmt"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("GuildSearch", GuildSearch)
	handlers.Register("GuildMemberGuildInfo", GuildMemberGuildInfo)
	handlers.Register("GuildJoinedList", GuildJoinedList)
	handlers.Register("GuildUpdate", GuildUpdate)
	handlers.Register("GuildBoardInfo", GuildBoardInfo)
	handlers.Register("GuildBoardPost", GuildBoardPost)
	handlers.Register("GuildInviteManage", GuildInviteManage)
	handlers.Register("InboxMessageManage", InboxMessageManage)
}

// displayTime is displayTime(at), a date shown by the board and the requests screen
// ("%m/%d %H:%M CET"); the client draws it as is.
//
// Intended deviation E44: the time and time zone abbreviation of the server; the C++
// writes the UTC time (gmtime_r) and "UTC".
func displayTime(at int64) string {
	t := gme.GameTime(at)
	abbr, _ := gme.ZoneAbbrev(at)
	return fmt.Sprintf("%02d/%02d %02d:%02d %s", int(t.Month()), t.Day(), t.Hour(), t.Minute(), abbr)
}

// GuildSearch is HANDLEF(GuildSearch) (R38ba9M3), the search of the recommended list:
// names ignoring case, and a guild id typed in digits.
func GuildSearch(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildSearchReq
	_ = handlers.ReadRequest("GuildSearch", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	text := ""
	if len(req.Search) > 0 {
		text = req.Search[0].Name
	}
	database := handlers.TheDb()
	rows, err := gsocial.SearchGuilds(ctx, database, identity.UserID, text)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var resp packets.GuildSearchResp
	if resp.Guilds, err = gsocial.GuildInfoList(ctx, database, rows); err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("GuildSearch: \"" + text + "\" from " + identity.UserID + ": " + itoa(len(resp.Guilds)) + " guild(s)")
	return handlers.SuccessPacket(&resp), nil
}

// GuildMemberGuildInfo is HANDLEF(GuildMemberGuildInfo) (38bSeq81), the View Guild button
// of a profile. Nothing to show: "{}", which keeps the previous target.
func GuildMemberGuildInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildMemberGuildInfoReq
	_ = handlers.ReadRequest("GuildMemberGuildInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	target := ""
	if len(req.Members) > 0 {
		target = req.Members[0].UserID
	}
	var guild gsocial.GuildRow
	ok := false
	if target != "" {
		if guild, ok, err = gsocial.GuildOfUser(ctx, database, target); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if ok {
		if ok, err = gme.IsRealPlayer(ctx, database, target); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if !ok {
		logInfo("GuildMemberGuildInfo: " + target + " is in no guild (asked by " + identity.UserID + ")")
		return handlers.Success("{}"), nil
	}

	info, err := gsocial.GuildInfoFor(ctx, database, guild, identity.UserID, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var resp packets.GuildMemberGuildInfoResp
	resp.Guild = append(resp.Guild, info)
	logInfo("GuildMemberGuildInfo: " + identity.UserID + " viewed guild " + itoa(guild.GuildID) + " of " + target)
	return handlers.SuccessPacket(&resp), nil
}

// GuildJoinedList is HANDLEF(GuildJoinedList) (3890ab5j), the guild's requests screen:
// each open request (type 1) and each pending invitation (type 2).
func GuildJoinedList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInfoReq
	_ = handlers.ReadRequest("GuildJoinedList", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	guild, ok, err := gsocial.GuildOfUser(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		logInfo("GuildJoinedList: " + identity.UserID + " is in no guild")
		return handlers.Success("{}"), nil
	}

	requests, err := gsocial.PendingApplications(ctx, database, guild.GuildID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	invites, err := database.Exec(ctx,
		"SELECT request_id, created_at, user_id FROM user_guild_requests"+
			" WHERE guild_id = $1 AND kind = $2 ORDER BY request_id;",
		guild.GuildID, gsocial.KGuildRequestInvite)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	for _, r := range invites.Rows() {
		requests = append(requests, gsocial.GuildRequestRow{
			RequestID: r.Int32("request_id"),
			GuildID:   guild.GuildID,
			UserID:    r.String("user_id"),
			Kind:      gsocial.KGuildRequestInvite,
			CreatedAt: r.Int64("created_at"),
		})
	}

	var resp packets.GuildJoinedListResp
	for _, request := range requests {
		card, ok, err := gme.LoadPlayerCard(ctx, database, request.UserID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if !ok {
			continue
		}
		var row packets.GuildJoinRequestInfo
		row.InviteID = packets.I32Str(request.RequestID)
		row.UserID = request.UserID
		row.RequestDate = displayTime(request.CreatedAt)
		// NOT this guild's id: a type 1 row has Accept/Refuse only if sD73jd20 is 0 (the
		// requester's guild, none), and Cancel otherwise.
		if request.Kind == gsocial.KGuildRequestApply {
			row.GuildID = 0
		} else {
			row.GuildID = packets.I32Str(guild.GuildID)
		}
		row.HandleName = card.HandleName
		row.TeamLv = packets.I32Str(card.Level)
		row.FriendID = card.FriendID
		row.UnitID = itoa(card.UnitID)
		row.UnitImgType = 1 // the base image, as on every guild card
		row.UnitLv = packets.I32Str(card.UnitLv)
		row.RequestType = packets.I32Str(request.Kind)
		row.BaseHp = packets.I32Str(card.BaseHp)
		row.BaseAtk = packets.I32Str(card.BaseAtk)
		row.BaseDef = packets.I32Str(card.BaseDef)
		row.BaseHeal = packets.I32Str(card.BaseRec)
		row.ExtHp = packets.I32Str(card.ExtHp)
		row.ExtAtk = packets.I32Str(card.ExtAtk)
		row.ExtDef = packets.I32Str(card.ExtDef)
		row.ExtHeal = packets.I32Str(card.ExtRec)
		row.SkillID = itoa(card.BbID)
		row.SkillLv = packets.I32Str(card.BbLvl)
		row.ExtraSkillID = itoa(card.SbbID)
		row.ExtraSkillLv = packets.I32Str(card.SbbLvl)
		row.EquipitemID = itoa(card.Sphere1)
		row.EquipitemId2 = itoa(card.Sphere2)
		resp.Requests = append(resp.Requests, row)
	}

	logInfo("GuildJoinedList: " + itoa(len(resp.Requests)) + " open request(s) for guild " +
		itoa(guild.GuildID) + " (" + identity.UserID + ")")
	return handlers.SuccessPacket(&resp), nil
}

// kGuildUpdateDisband is kGuildUpdateDisband, the "disband" action of GuildUpdate.
const kGuildUpdateDisband int32 = -1

// GuildUpdate is HANDLEF(GuildUpdate) (92bDoqBi), Save and Disband of the Hall: guild id,
// description, emblem and action (0 save, -1 disband). The client does not rename and
// reads nothing back.
func GuildUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildUpdateReq
	_ = handlers.ReadRequest("GuildUpdate", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	for _, node := range req.Guild {
		if int32(node.Action) == kGuildUpdateDisband {
			done, err := gsocial.DisbandGuild(ctx, handlers.TheDb(), identity.UserID)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			what := " refused"
			if done {
				what = " done"
			}
			logInfo("GuildUpdate: " + identity.UserID + " disband of guild " + itoa(int32(node.GuildID)) + what)
			continue
		}
		// The node's description and emblem are always present (std::optional built from
		// plain members); the name, never.
		description := node.Description
		artID := int32(node.GuildArtID)
		done, err := gsocial.UpdateGuildSettings(ctx, handlers.TheDb(), identity.UserID, nil, &description, &artID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		what := " refused"
		if done {
			what = " saved"
		}
		logInfo("GuildUpdate: " + identity.UserID + " edit of guild " + itoa(int32(node.GuildID)) + what)
	}
	return handlers.Success("{}"), nil
}

// boardReply is boardReply(guild), the board, most recent first (the scene draws row 0
// at the top). The thumbnail is the leader of a current member, otherwise "1".
func boardReply(ctx context.Context, guild gsocial.GuildRow) (packets.GuildBoardResp, error) {
	var resp packets.GuildBoardResp
	database := handlers.TheDb()
	roster, err := gsocial.GuildRosterOf(ctx, database, guild)
	if err != nil {
		return resp, err
	}
	posts, err := gsocial.GuildBoard(ctx, database, guild.GuildID)
	if err != nil {
		return resp, err
	}
	for i := len(posts) - 1; i >= 0; i-- {
		post := &posts[i]
		var row packets.GuildBoardInfo
		row.PostID = packets.I32Str(post.PostID)
		row.GuildID = packets.I32Str(guild.GuildID)
		row.UserID = post.UserID
		row.Message = post.Message
		row.Created = displayTime(post.CreatedAt)
		row.HandleName = post.HandleName
		row.UnitID = "1"
		for _, member := range roster {
			if member.UserID == post.UserID {
				row.FriendID = member.FriendID
				row.TeamLv = member.TeamLv
				if member.UnitID > 0 {
					row.UnitID = itoa(int32(member.UnitID))
				}
				break
			}
		}
		resp.Posts = append(resp.Posts, row)
	}
	return resp, nil
}

// GuildBoardInfo is HANDLEF(GuildBoardInfo) (J93ki3Bw), opening the board; opening it
// marks every message as seen (Hall badge).
func GuildBoardInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInfoReq
	_ = handlers.ReadRequest("GuildBoardInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	guild, ok, err := gsocial.GuildOfUser(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.Success("{}"), nil
	}

	resp, err := boardReply(ctx, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gsocial.MarkGuildBoardSeen(ctx, database, guild.GuildID, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("GuildBoardInfo: " + itoa(len(resp.Posts)) + " post(s) in guild " + itoa(guild.GuildID) +
		" for " + identity.UserID)
	return handlers.SuccessPacket(&resp), nil
}

// GuildBoardPost is HANDLEF(GuildBoardPost) (X89bDai1), posting. The response MUST carry
// the refreshed board: the scene does not ask again.
func GuildBoardPost(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildBoardPostReq
	_ = handlers.ReadRequest("GuildBoardPost", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	guild, ok, err := gsocial.GuildOfUser(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.Success("{}"), nil
	}

	// Chosen rule: a burst limit.
	if !gme.AllowRate("guild_board_post", identity.UserID, 10, 60) {
		logWarn("GuildBoardPost: " + identity.UserID + " is posting too fast; post dropped")
	} else if len(req.Posts) > 0 {
		if _, err := gsocial.PostToGuildBoard(ctx, database, identity.UserID, req.Posts[0].Message); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	resp, err := boardReply(ctx, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gsocial.MarkGuildBoardSeen(ctx, database, guild.GuildID, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// GuildInviteManage is HANDLEF(GuildInviteManage) (1D8bba8D), accepting or declining by
// invitation id ({7ad38bad id, ad8D1kqP 1 accept / 0 decline}). The guild's requests
// screen reads "{}"; the invitee who just joined receives the guild they joined.
func GuildInviteManage(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInviteManageReq
	_ = handlers.ReadRequest("GuildInviteManage", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	// Only the invitee can join through this request.
	_, had, err := gsocial.GuildOfUser(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	wasGuildless := !had
	for _, node := range req.Nodes {
		accept := node.Action == 1
		outcome, err := gsocial.ResolveGuildRequest(ctx, database, identity.UserID, int32(node.UserID), accept)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		what := " declined"
		if accept {
			what = " accepted"
		}
		logInfo("GuildInviteManage: " + identity.UserID + what + " request " + itoa(int32(node.UserID)) +
			" -- outcome " + itoa(int(outcome)))
	}

	if !wasGuildless {
		return handlers.Success("{}"), nil
	}
	guild, ok, err := gsocial.LoadGuild(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.Success("{}"), nil
	}

	// The invitee just joined: their client receives the guild they are in.
	resp, err := guildReply(ctx, identity, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// The vocabulary of the message box (MessageInboxInfo.message_action and
// InboxMessageManageNode.action).
const (
	kInboxFetch         int32 = 2  // InboxMessageManage: list everything
	kInboxDelete        int32 = 0  // InboxMessageManage: delete / decline
	kInboxCancelRequest int32 = 91 // InboxMessageManage: withdraw my request
	kMessageGuild       int32 = 1  // message_type: the only type drawn
	kMessageInvite      int32 = 90 // message_action: Accept / Decline
	kMessageOwnRequest  int32 = 91 // message_action: Cancel request / Delete
)

// guildMessage is guildMessage(request, action), the message of an open request; false
// when the guild no longer exists.
func guildMessage(ctx context.Context, request gsocial.GuildRequestRow, action int32) (packets.MessageInboxInfo, bool, error) {
	database := handlers.TheDb()
	guild, ok, err := gsocial.LoadGuildByID(ctx, database, request.GuildID)
	if err != nil || !ok {
		return packets.MessageInboxInfo{}, false, err
	}
	block, err := gsocial.GuildInfoFor(ctx, database, guild, "", false)
	if err != nil {
		return packets.MessageInboxInfo{}, false, err
	}

	var m packets.MessageInboxInfo
	// A single id space: the message id IS the request id, and the one that
	// GuildInviteManage sends back.
	m.MessageID = packets.I32Str(request.RequestID)
	m.GuildInviteID = packets.I32Str(request.RequestID)
	m.MessageDate = displayTime(request.CreatedAt)
	m.MessageType = packets.I32Str(kMessageGuild)
	m.MessageAction = packets.I32Str(action)
	// Neither the list nor the detail screen shows the guild name: the text carries it.
	if action == kMessageInvite {
		from, err := database.Exec(ctx,
			"SELECT username FROM user_info WHERE id = $1;", request.FromUserID)
		if err != nil {
			return packets.MessageInboxInfo{}, false, err
		}
		inviter := "A guild member"
		if !from.Empty() {
			inviter = from.At(0).String("username")
		}
		m.MessageTitle = "Guild invitation: " + guild.Name
		m.MessageContent = inviter + " invited you to join " + guild.Name + "."
	} else {
		m.MessageTitle = "Join request: " + guild.Name
		m.MessageContent = "You asked to join " + guild.Name + ". Waiting for an answer."
	}
	m.GuildID = block.ID
	m.GuildName = block.Name
	m.GuildDescription = block.Description
	m.GuildArtID = block.GuildArtID
	m.GuildLevel = block.Level
	m.GuildRank = block.Rank
	m.GuildPrestigePoint = block.PrestigePoint
	m.GuildMembersCount = block.MembersCount
	m.GuildMasterName = block.MasterName
	m.GuildCreateDate = block.CreateDate
	return m, true, nil
}

// InboxMessageManage is HANDLEF(InboxMessageManage) (rYSfaC4P), the message box. A READ
// ({message 0, action 2}) returns the whole list; deletions (0) and cancellations (91)
// arrive afterwards in a deferred request. The messages are the player's open requests:
// received invitations (90) and their own requests (91).
func InboxMessageManage(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.InboxMessageManageReq
	_ = handlers.ReadRequest("InboxMessageManage", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	// Only an explicit read (action 2) receives the list.
	fetch := false
	for _, node := range req.Nodes {
		action := int32(node.Action)
		messageID := int32(node.MessageID)
		if action == kInboxFetch {
			fetch = true
			continue
		}
		if (action == kInboxDelete || action == kInboxCancelRequest) && messageID > 0 {
			if _, err := gsocial.DropOwnRequest(ctx, database, identity.UserID, messageID); err != nil {
				return handlers.HandleResult{}, err
			}
			continue
		}
		logInfo("InboxMessageManage: " + identity.UserID + " sent action " + itoa(action) +
			" for message " + itoa(messageID) + "; nothing to do")
	}
	if !fetch {
		return handlers.Success("{}"), nil
	}

	var resp packets.MessageInboxResp
	invites, err := gsocial.PendingInvites(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	for _, invite := range invites {
		m, ok, err := guildMessage(ctx, invite, kMessageInvite)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if ok {
			resp.Messages = append(resp.Messages, m)
		}
	}
	applications, err := gsocial.PendingApplicationsBy(ctx, database, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	for _, application := range applications {
		m, ok, err := guildMessage(ctx, application, kMessageOwnRequest)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if ok {
			resp.Messages = append(resp.Messages, m)
		}
	}

	logInfo("InboxMessageManage: " + itoa(len(resp.Messages)) + " message(s) for " + identity.UserID)
	return handlers.SuccessPacket(&resp), nil
}
