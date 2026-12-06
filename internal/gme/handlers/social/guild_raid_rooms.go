package social

// Go extension: guild raid rooms (batch R5; docs/guild-raids.md § 8,
// internal/gme/guildraid). Mode disabled, client without the Pusher fix, player without a
// guild or outside a season: the empty body of the C++ server (GuildUnimplemented), as today.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
	"bfserver/internal/push"
)

// The room requests.
var guildRaidRoomHandlers = map[string]handlers.Func{
	"Q8Eib8Xv": GuildRaidRoomList,           // GuildRaidRoomListRequest (the room hall)
	"U83BiqDw": GuildRaidRoomCreate,         // GuildRaidRoomCreateRequest (b9Dq1xzi: 978aBi2C difficulty)
	"83kBdiqD": GuildRaidRoomInfo,           // GuildRaidRoomInfoRequest (b9Dq1xzi: 8VYd6xSX room)
	"L3D9eK19": GuildRaidJoinRoom,           // GuildRaidJoinRoomRequest and GuildRaidRoomUpdatedRequest
	"M2dD4b0A": GuildRaidRoomKick,           // GuildRaidRoomMemberKickRequest (Pl1OCm4c: sx9S4gZF player)
	"Xdi3ebD9": GuildRaidGuardSetup,         // GuildRaidGuardSetupRequest (71ocHdQe: one node per guardian)
	"adk28bij": GuildDeckEdit,               // GuildDeckEditRequest (IxiGlf2f: one squad slot per node)
	"bk30i39b": GuildDeckActivate,           // GuildDeckActivateRequest (b839kdi1: zsiAn9P1 squad)
	"7di8aie9": GuildRaidRoomBattleStart,    // GuildRaidRoomBattleStartRequest (entry onto the map)
	"38b67ie1": GuildCamp,                   // GuildCampRequest (b86bad8i: me7eDiXs starting camp)
	"Z3d9b0ew": GuildRaidMemberDeploy,       // GuildRaidMemberDeployRequest (b839kdi1: tpuBKuJ7 departure)
	"bka03Bi1": GuildRaidOutpostRelocate,    // GuildRaidBattleOutpostRelocateRequest (yb8a1k6j : BOSS, OUTPOST)
	"d735ub8o": GuildRaidMissionBattleStart, // GuildRaidMissionBattleStartRequest (d8ba61xy : SP29fLtH, me7eDiXs)
	"v87b3Diq": GuildRaidBattleProgress,     // GuildRaidBattleProgressRequest (IxiGlf2f: the team)
	"v83Diq7b": GuildRaidMissionBattleEnd,   // GuildRaidMissionBattleEndRequest (i8b6S17j, QP4cwt7n, d8ba61xy)
	"cXi7b58e": GuildShopUse,                // GuildShopUseRequest (32ibWjFG: 60IsqxDt 100 rest, 102 revive; zsiAn9P1)
}

// raidCtx is what every room request knows first.
type raidCtx struct {
	c        *guildraid.Content
	identity gme.UserIdentity
	guild    gsocial.GuildRow
	rank     int32
	round    guildraid.Round
	key      guildraid.MatchKey
	mapID    int32 // the season's map
	ghost    bool  // season where each room faces the phantom (batch R9)
}

// withRaid checks mode, client, guild, season, then runs run in a transaction (kept if keep).
func withRaid(ctx context.Context, session *handlers.Session, name, body string,
	run func(tx *db.Tx, rc raidCtx, req researchReq) (res handlers.HandleResult, keep bool, err error)) (handlers.HandleResult, error) {
	c := guildraid.CurrentContent()
	req := readResearchReqGroup(name, body, "")
	if !guildraid.Active(req.login) || c == nil {
		return GuildUnimplemented(ctx, session, body)
	}
	identity, err := userIdentity(ctx, req.login)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	fail := func(r handlers.HandleResult, err error) (handlers.HandleResult, error) {
		_ = tx.Rollback()
		return r, err
	}
	guild, ok, err := gsocial.LoadGuild(ctx, tx, identity)
	if err != nil || !ok {
		if err == nil {
			logInfo("Guild: " + name + " for " + identity.UserID + " without a guild")
		}
		return fail(handlers.HandleResult{}, err)
	}
	round, season, _, open, err := guildraid.CurrentRound(ctx, tx, gme.UnixNow())
	if err != nil {
		return fail(handlers.HandleResult{}, err)
	}
	if !open {
		return fail(handlers.RefuseToHome(GuildRaidClosedMessage), nil)
	}
	rank, err := guildRank(ctx, tx, guild, identity.UserID)
	if err != nil {
		return fail(handlers.HandleResult{}, err)
	}
	if err := guildraid.EnsureGuild(ctx, tx, c, guild.GuildID); err != nil {
		return fail(handlers.HandleResult{}, err)
	}
	rc := raidCtx{c: c, identity: identity, guild: guild, rank: rank, round: round, key: guildraid.KeyOf(round), mapID: season.MapID,
		ghost: season.GhostOnly}
	if err := guildraid.RegenActionPoints(ctx, tx, guild.GuildID, rc.key, gme.UnixNow()); err != nil {
		return fail(handlers.HandleResult{}, err)
	}
	if err := guildraid.ApplyRevives(ctx, tx, guild.GuildID, rc.key, gme.UnixNow()); err != nil {
		return fail(handlers.HandleResult{}, err)
	}
	res, keep, err := run(tx, rc, req)
	if err != nil || !keep {
		_ = tx.Rollback()
	}
	return res, err
}

// guildRank returns the player's rank in their guild (1 master … 4 member).
func guildRank(ctx context.Context, d db.Database, guild gsocial.GuildRow, userID string) (int32, error) {
	r, err := d.Exec(ctx, "SELECT member_type FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;", guild.GuildID, userID)
	if err != nil || r.Len() == 0 {
		return gsocial.KGuildRankMember, err
	}
	return gsocial.ShownRank(guild, userID, r.Front().Int32("member_type")), nil
}

// readResearchReqGroup is readResearchReq on a block other than ac38ao1b.
func readResearchReqGroup(name, body, group string) researchReq {
	if group == "" {
		return readResearchReq(name, body)
	}
	return readGroup(name, body, group)
}

// roomsReply returns the rooms of the match, their members, their guardians, the player's
// state and the guild's guardians.
func roomsReply(ctx context.Context, d db.Database, rc raidCtx) (string, error) {
	groups, err := roomsGroups(ctx, d, rc)
	if err != nil {
		return "", err
	}
	return encodeJSON(groups)
}

// roomsGroups returns the blocks of roomsReply.
func roomsGroups(ctx context.Context, d db.Database, rc raidCtx) (map[string]any, error) {
	rooms, err := guildraid.LoadRooms(ctx, d, rc.guild.GuildID, rc.key)
	if err != nil {
		return nil, err
	}
	st, err := guildraid.LoadResearch(ctx, d, rc.c, rc.guild.GuildID, gsocial.GuildLevelFor(rc.guild.Experience),
		rc.identity.UserID, gme.UnixNow())
	if err != nil {
		return nil, err
	}
	cards := map[string]guildraid.MemberCard{}
	for _, r := range rooms {
		for _, m := range r.Members {
			card, err := memberCard(ctx, d, m.UserID)
			if err != nil {
				return nil, err
			}
			cards[m.UserID] = card
		}
	}
	user := guildraid.UserInfo{Channel: guildraid.ChannelFor(rc.guild.GuildID), Event: guildraid.EventName}
	round := rc.round
	rival := guildraid.Rival{}
	if mine := guildraid.RoomOf(rooms, rc.identity.UserID); mine != nil {
		user.RoomID = int32(mine.ID)
		if round.TeamScore, err = guildraid.RoomScore(ctx, d, mine.ID); err != nil {
			return nil, err
		}
		if rival, err = guildraid.FindRival(ctx, d, rc.c, rc.guild.GuildID, rc.key, mine, rc.ghost); err != nil {
			return nil, err
		}
		if !rival.Ghost() {
			if round.RivalScore, err = guildraid.RoomScore(ctx, d, rival.Room.ID); err != nil {
				return nil, err
			}
		}
	}
	roomGroups := guildraid.RoomGroups(rc.c, rc.key, rooms, cards, st.Guardians, gme.UnixNow())
	// The guardians of the opposing room: the client builds from them the monsters of the
	// boss and of the outpost defenders (batch R9).
	if rg, rp := guildraid.RivalRoomGuardianRows(rc.c, rc.key, rival); len(rg) > 0 {
		g, _ := roomGroups[guildraid.GroupRoomGuardGroup].([]map[string]string)
		p, _ := roomGroups[guildraid.GroupRoomGuardPart].([]map[string]string)
		roomGroups[guildraid.GroupRoomGuardGroup], roomGroups[guildraid.GroupRoomGuardPart] = append(g, rg...), append(p, rp...)
	}
	groups := guildraid.Merge(roomGroups,
		guildraid.InfoGroups(round, nil, user))
	groups[guildraid.GroupGuardianGroupInfo], groups[guildraid.GroupGuardianPartInfo] = guildraid.GuardianGroups(rc.c, st.Guardians)
	slots, err := guildraid.LoadSquads(ctx, d, rc.identity.UserID)
	if err != nil {
		return nil, err
	}
	var roomID int64
	if mine := guildraid.RoomOf(rooms, rc.identity.UserID); mine != nil {
		roomID = mine.ID
	}
	squads, err := guildraid.SquadGroups(ctx, d, rc.identity.UserID, roomID, slots)
	if err != nil {
		return nil, err
	}
	return guildraid.Merge(groups, squads), nil
}

// memberCard returns a member's name, friend id and leader (the card of the social list).
func memberCard(ctx context.Context, d db.Database, userID string) (guildraid.MemberCard, error) {
	var out guildraid.MemberCard
	r, err := d.Exec(ctx, "SELECT username, COALESCE(friend_id, '') AS fid FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return out, err
	}
	if r.Len() > 0 {
		out.Name, out.FriendID = r.Front().String("username"), r.Front().String("fid")
	}
	card, ok, err := gme.LoadPlayerCard(ctx, d, userID)
	if err != nil || !ok {
		return out, err
	}
	s := func(v int32) string { return strconv.Itoa(int(v)) }
	out.Unit = map[string]string{"pn16CNah": s(card.UnitID), "4A6LzBxr": s(card.UnitLv),
		"e7DK0FQT": s(card.BaseHp), "67CApcti": s(card.BaseAtk), "q08xLEsy": s(card.BaseDef), "PWXu25cg": s(card.BaseRec),
		"cuIWp89g": "0", "TokWs1B3": s(card.ExtHp), "RT4CtH5d": "0", "t4m1RH6Y": s(card.ExtAtk), "GcMD0hy6": "0",
		"e6mY8Z0k": s(card.ExtDef), "C1HZr3pb": "0", "X6jf8DUw": s(card.ExtRec), "Ge8Yo32T": "0", "mZA7fH2v": "0",
		"nj9Lw7mV": s(card.BbID), "3NbeC8AB": s(card.BbLvl), "iEFZ6H19": "0", "RQ5GnFE2": "0", "cP83zNsv": "0",
		"LjY4DfRg": "0", "Fnxab5CN": ""}
	return out, nil
}

// roomAction runs a request that changes the rooms then returns their state; why
// non-empty: rejection.
func roomAction(ctx context.Context, session *handlers.Session, name, body, group string,
	act func(tx *db.Tx, rc raidCtx, req researchReq) (why string, err error)) (handlers.HandleResult, error) {
	return withRaid(ctx, session, name, body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readResearchReqGroup(name, body, group)
		if act != nil {
			why, err := act(tx, rc, req)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			if why != "" {
				logInfo("Guild: " + name + " refused for " + rc.identity.UserID + ": " + why)
				return handlers.RefuseToRetry(why), false, nil
			}
		}
		out, err := roomsReply(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: " + name + " served to " + rc.identity.UserID + " (guild " + itoa(rc.guild.GuildID) + ")")
		return handlers.Success(out), true, nil
	})
}

// prepOnly: rooms and guardians only change during the preparation.
func prepOnly(rc raidCtx) string {
	if rc.round.Phase != guildraid.PhasePrep {
		return "Rooms can only be changed during the Preparation phase."
	}
	return ""
}

// GuildRaidRoomList is GuildRaidRoomListRequest (Q8Eib8Xv), the room hall.
func GuildRaidRoomList(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidRoomList", body, "", nil)
}

// GuildRaidRoomInfo is GuildRaidRoomInfoRequest (83kBdiqD), one room (all the rooms of the
// match are sent: the client looks for its own by id).
func GuildRaidRoomInfo(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidRoomInfo", body, "b9Dq1xzi", nil)
}

// GuildRaidRoomCreate is GuildRaidRoomCreateRequest (U83BiqDw), open a room of difficulty
// 978aBi2C.
func GuildRaidRoomCreate(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidRoomCreate", body, "b9Dq1xzi", func(tx *db.Tx, rc raidCtx, req researchReq) (string, error) {
		if why := prepOnly(rc); why != "" {
			return why, nil
		}
		st, err := guildraid.LoadResearch(ctx, tx, rc.c, rc.guild.GuildID, 1, rc.identity.UserID, gme.UnixNow())
		if err != nil {
			return "", err
		}
		_, why, err := guildraid.CreateRoom(ctx, tx, rc.c, rc.guild.GuildID, rc.key, rc.identity.UserID, rc.rank,
			req.int32("978aBi2C"), len(st.Guardians))
		return why, err
	})
}

// GuildRaidJoinRoom is GuildRaidJoinRoomRequest (L3D9eK19; lUCysPRp: room 8VYd6xSX,
// phRQ6Koc 1 enter, 0 leave). Without a block, GuildRaidRoomUpdatedRequest (same id): the
// state of the rooms.
func GuildRaidJoinRoom(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidJoinRoom", body, "lUCysPRp", func(tx *db.Tx, rc raidCtx, req researchReq) (string, error) {
		if _, ok := req.fields["8VYd6xSX"]; !ok {
			return "", nil // GuildRaidRoomUpdated
		}
		if why := prepOnly(rc); why != "" {
			return why, nil
		}
		return guildraid.JoinOrLeave(ctx, tx, rc.c, rc.guild.GuildID, rc.key, rc.identity.UserID,
			int64(req.int32("8VYd6xSX")), req.int32("phRQ6Koc") != 0)
	})
}

// GuildRaidRoomKick is GuildRaidRoomMemberKickRequest (M2dD4b0A; Pl1OCm4c: sx9S4gZF player).
func GuildRaidRoomKick(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidRoomKick", body, "Pl1OCm4c", func(tx *db.Tx, rc raidCtx, req researchReq) (string, error) {
		if why := prepOnly(rc); why != "" {
			return why, nil
		}
		return guildraid.Kick(ctx, tx, rc.guild.GuildID, rc.key, rc.identity.UserID, rc.rank, req.fields["sx9S4gZF"])
	})
}

// GuildRaidGuardSetup is GuildRaidGuardSetupRequest (Xdi3ebD9; 71ocHdQe: guardian vn83gRn8,
// slot fOwC6mI9, room 8VYd6xSX, type 938AbXie BOSS or MINI, skills 6c3vHQJY).
func GuildRaidGuardSetup(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildRaidGuardSetup", body, "", func(tx *db.Tx, rc raidCtx, _ researchReq) (string, error) {
		if why := prepOnly(rc); why != "" {
			return why, nil
		}
		st, err := guildraid.LoadResearch(ctx, tx, rc.c, rc.guild.GuildID, 1, rc.identity.UserID, gme.UnixNow())
		if err != nil {
			return "", err
		}
		owned := map[int64]bool{}
		for _, g := range st.Guardians {
			owned[g.ID] = true
		}
		for _, n := range readNodes(body, "71ocHdQe") {
			gid, _ := strconv.ParseInt(n["vn83gRn8"], 10, 64)
			room, _ := strconv.ParseInt(n["8VYd6xSX"], 10, 64)
			// The skills (6c3vHQJY) are not the player's choice (GuildRaidRoomPartSkillSet is not
			// served): the sent string is ignored and each part keeps its default skills, which
			// the rival guild's clients read too (a malformed string crashes them).
			why, err := guildraid.SetGuardian(ctx, tx, rc.guild.GuildID, rc.key, rc.identity.UserID, room, gid,
				n["938AbXie"], "", owned)
			if err != nil || why != "" {
				return why, err
			}
		}
		return "", nil
	})
}

// GuildDeckEdit is GuildDeckEditRequest (adk28bij), the player's three squads (IxiGlf2f:
// squad zsiAn9P1, unit edy7fq3L, rank gr48vsdJ, order XuJL4pc5).
func GuildDeckEdit(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildDeckEdit", body, "", func(tx *db.Tx, rc raidCtx, _ researchReq) (string, error) {
		var slots []guildraid.SquadSlot
		for _, n := range readNodes(body, guildraid.GroupSquadUnits) {
			deck, _ := strconv.Atoi(n["zsiAn9P1"])
			unit, _ := strconv.ParseInt(n["edy7fq3L"], 10, 64)
			mt, _ := strconv.Atoi(n["gr48vsdJ"])
			order, _ := strconv.Atoi(n["XuJL4pc5"])
			if unit == 0 {
				continue // empty slot
			}
			slots = append(slots, guildraid.SquadSlot{Deck: int32(deck), UserUnitID: unit, MemberType: int32(mt), DispOrder: int32(order)})
		}
		why, err := guildraid.SaveSquads(ctx, tx, rc.identity.UserID, slots)
		if why != "" {
			handlers.Logger().Debug("GuildDeckEdit: refused squads " + fmt.Sprint(slots) + " from " + handlers.Redacted(body))
		}
		return why, err
	})
}

// GuildDeckActivate is GuildDeckActivateRequest (bk30i39b), the active squad (b839kdi1:
// zsiAn9P1).
func GuildDeckActivate(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildDeckActivate", body, "b839kdi1", func(tx *db.Tx, rc raidCtx, req researchReq) (string, error) {
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return "", err
		}
		return guildraid.ActivateSquad(ctx, tx, rooms, rc.identity.UserID, req.int32("zsiAn9P1"))
	})
}

// GuildRaidRoomBattleStart is GuildRaidRoomBattleStartRequest (7di8aie9), the entry onto the
// map ("Deploy", "Raid Map"): the rooms, the map tables, its state (7boad17y: each point,
// with no guardian or buff as long as the battle has not started) and the log (empty).
func GuildRaidRoomBattleStart(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidRoomBattleStart", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		groups, err := roomsGroups(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		mine := guildraid.RoomOf(rooms, rc.identity.UserID)
		if mine == nil {
			return handlers.RefuseToRetry("You are not in a Room."), false, nil
		}
		groups = guildraid.Merge(guildraid.MstGroups(rc.c), groups, battleState(ctx, tx, rc, mine))
		out, err := encodeJSON(groups)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: GuildRaidRoomBattleStart served to " + rc.identity.UserID + " (room " + strconv.FormatInt(mine.ID, 10) + ")")
		return handlers.Success(out), true, nil
	})
}

// GuildCamp is GuildCampRequest (38b67ie1), the player's starting camp (b86bad8i: me7eDiXs).
func GuildCamp(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return roomAction(ctx, session, "GuildCamp", body, "b86bad8i", func(tx *db.Tx, rc raidCtx, req researchReq) (string, error) {
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return "", err
		}
		// The client also sends it to reload the state (revive timer, ndkgi13b −1 or 1,
		// me7eDiXs = current point): outside a camp, nothing changes and nothing is rejected.
		point := req.int32("me7eDiXs")
		if !guildraid.IsCamp(rc.c, rc.mapID, point) {
			return "", nil
		}
		return guildraid.SetCamp(ctx, tx, rc.c, rc.mapID, rooms, rc.identity.UserID, point)
	})
}

// SGChatLogInfoList is SGChatLogInfoListRequest (jVRl14IS), the map chat log, which the C++
// server does not know (extension, open when the mode is on). Batch R6: empty.
func SGChatLogInfoList(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return handlers.Success(`{"` + guildraid.GroupChatLog + `":[]}`), nil
}

// GuildRaidMemberDeploy is GuildRaidMemberDeployRequest (Z3d9b0ew), "Deploy" of the squads
// screen: the player leaves from their camp (b839kdi1: tpuBKuJ7; 0: the first camp), then
// the map as GuildRaidRoomBattleStart.
func GuildRaidMemberDeploy(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidMemberDeploy", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildRaidMemberDeploy", body, "b839kdi1")
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		why, err := guildraid.SetCamp(ctx, tx, rc.c, rc.mapID, rooms, rc.identity.UserID, req.int32("tpuBKuJ7"))
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		if why != "" {
			return handlers.RefuseToRetry(why), false, nil
		}
		groups, err := roomsGroups(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		mine := guildraid.RoomOf(rooms, rc.identity.UserID)
		groups = guildraid.Merge(guildraid.MstGroups(rc.c), groups, battleState(ctx, tx, rc, mine))
		out, err := encodeJSON(groups)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: GuildRaidMemberDeploy served to " + rc.identity.UserID)
		return handlers.Success(out), true, nil
	})
}

// GuildRaidOutpostRelocate is GuildRaidBattleOutpostRelocateRequest (bka03Bi1), requested by
// the map in battle (yb8a1k6j: 1ZF3zLrC BOSS or OUTPOST): the map state and the clock.
func GuildRaidOutpostRelocate(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidOutpostRelocate", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		mine := guildraid.RoomOf(rooms, rc.identity.UserID)
		if mine == nil {
			return handlers.RefuseToRetry("You are not in a Room."), false, nil
		}
		user := guildraid.UserInfo{RoomID: int32(mine.ID), Channel: guildraid.ChannelFor(rc.guild.GuildID), Event: guildraid.EventName}
		out, err := encodeJSON(guildraid.Merge(battleState(ctx, tx, rc, mine),
			guildraid.InfoGroups(rc.round, nil, user)))
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		return handlers.Success(out), true, nil
	})
}

// battleState returns the map state of the room (outposts, phantom boss and its HP).
func battleState(ctx context.Context, d db.Database, rc raidCtx, room *guildraid.Room) map[string]any {
	st, err := guildraid.LoadResearch(ctx, d, rc.c, rc.guild.GuildID, 1, rc.identity.UserID, gme.UnixNow())
	if err != nil || room == nil {
		return map[string]any{}
	}
	slot := guildraid.BattleSlot(rc.round)
	life, _ := guildraid.LoadBossLife(ctx, d, room.ID, rc.round)
	rival, _ := guildraid.FindRival(ctx, d, rc.c, rc.guild.GuildID, rc.key, room, rc.ghost)
	ours, _ := guildraid.OutpostCaptures(ctx, d, room.ID, slot)
	var theirs map[int32]int64
	if !rival.Ghost() {
		theirs, _ = guildraid.OutpostCaptures(ctx, d, rival.Room.ID, slot)
	}
	return guildraid.BattleMapGroups(rc.c, rc.mapID, room, rc.round, st.Guardians, life, ours, rival, theirs)
}

// inBattle returns the player's room, during the battle; why non-empty: the rejection.
func inBattle(ctx context.Context, tx db.Database, rc raidCtx) (*guildraid.Room, string, error) {
	if rc.round.Phase != guildraid.PhaseBattle {
		return nil, "The battle is not on.", nil
	}
	rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
	if err != nil {
		return nil, "", err
	}
	mine := guildraid.RoomOf(rooms, rc.identity.UserID)
	if mine == nil {
		return nil, "You are not in a Room.", nil
	}
	return mine, "", nil
}

// GuildRaidMissionBattleStart is GuildRaidMissionBattleStartRequest (d735ub8o), a battle on
// the map (battle button of a point). The client builds the battle itself from the guardians
// in memory (GuildRaidBattleStartScene::nextScene): the response carries the updated state and
// the battle number (Kz7qfSs5). The battle costs the price of the BATTLE action of the room's
// difficulty (1 AP in the data, as on the wiki; the client deducts it too).
func GuildRaidMissionBattleStart(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidMissionBattleStart", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		mine, why, err := inBattle(ctx, tx, rc)
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		// A member at full AP starts counting their recovery again now.
		// (The $n are bound in the order they appear in the query.)
		cost := guildraid.CurrentContent().ActionCost(mine.Difficulty, guildraid.ActionBattle, 1)
		// No battle without the AP (the client checks it too): each battle end is then paid for.
		for _, m := range mine.Members {
			if m.UserID == rc.identity.UserID && m.ActionPoints < cost {
				return handlers.RefuseToRetry(fmt.Sprintf("Out of AP (You need %dAP to battle)", cost)), false, nil
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET ap_at = CASE WHEN action_points >= 70 THEN $1 ELSE ap_at END,"+
			" action_points = MAX(action_points - $2, 0) WHERE room_id = $3 AND user_id = $4;", gme.UnixNow(), cost, mine.ID, rc.identity.UserID); err != nil {
			return handlers.HandleResult{}, false, err
		}
		groups := battleState(ctx, tx, rc, mine)
		groups["Kz7qfSs5"] = []map[string]string{{"k9cxD7Ba": strconv.FormatInt(gme.UnixNow()%1_000_000_000, 10)}}
		req := readGroup("GuildRaidMissionBattleStart", body, "d8ba61xy")
		if neutralOutpost(groups, req.fields["me7eDiXs"]) {
			draw := uint64(mine.ID)*1_000_003 + uint64(guildraid.BattleSlot(rc.round))*101 + uint64(req.int32("me7eDiXs"))
			if err := outpostMissionTables(rc.c, mine.Difficulty, rc.round.SeasonID, draw, groups); err != nil {
				logWarn("Guild: GuildRaidMissionBattleStart: " + err.Error())
			}
		}
		out, err := encodeJSON(groups)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		guildraid.OpenBattleStarted(mine.ID, rc.identity.UserID,
			guildraid.OpenBattle{Point: req.int32("me7eDiXs"), Guardian: req.fields["SP29fLtH"]})
		logInfo("Guild: GuildRaidMissionBattleStart for " + rc.identity.UserID + " at point " + req.fields["me7eDiXs"] +
			" (guardian " + req.fields["SP29fLtH"] + ")")
		return handlers.Success(out), true, nil
	})
}

// GuildRaidGuardianDetail is GRGuardianDetailRequest (5710Dkla, absent from the C++ table:
// extension GRGuardianDetail), sent after a Pusher disconnection during a battle
// (GuildPusherCheckerScene::updateEvent) with 9b7aDa71: 8b6adw7h, the guardian fought. It
// expects its HP (yDa71iOw); the response carries the state of the room's battle guardians,
// with no cost and no write. Without it, the interrupted battle sent back to the home screen.
func GuildRaidGuardianDetail(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidGuardianDetail", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		mine, why, err := inBattle(ctx, tx, rc)
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		st := battleState(ctx, tx, rc, mine)
		out, err := encodeJSON(map[string]any{guildraid.GroupBattleGuardian: st[guildraid.GroupBattleGuardian],
			guildraid.GroupBattleGuardianPart: st[guildraid.GroupBattleGuardianPart]})
		return handlers.Success(out), false, err
	})
}

// neutralOutpost reports whether the point is a neutral outpost in the map state.
func neutralOutpost(groups map[string]any, point string) bool {
	rows, _ := groups[guildraid.GroupBattleMap].([]map[string]string)
	for _, p := range rows {
		if p["me7eDiXs"] == point && p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] == "0" {
			return true
		}
	}
	return false
}

// outpostMissionTables adds the battle tables of a mission of the neutral outposts of the
// difficulty (groups, monsters, CGS, skills, AI; like MissionStart) to the response: on a
// neutral outpost, the client fights with them. Their battle groups carry the season number
// as the mission: the client looks them up by UserState::getLastMissionID
// (MonsterParty::entry), which is the season in a guild battle (like the tables it builds
// itself for a guardian, GuildRaidBattleStartScene::nextScene); otherwise, null pointer.
func outpostMissionTables(c *guildraid.Content, difficulty, seasonID int32, draw uint64, groups map[string]any) error {
	id, ok := c.OutpostMissionFor(difficulty, draw)
	if !ok {
		return fmt.Errorf("no outpost mission for difficulty %d", difficulty)
	}
	archiver := archive.MissionArchiverInstance()
	record, ok := archiver.Lookup(id)
	if !ok {
		return fmt.Errorf("outpost mission %d is not in the archive", id)
	}
	var resp packets.MissionStartResp
	if !archiver.PopulatePacketAIMst(&record, &resp.Ais) ||
		!archiver.PopulatePacketMonsterMst(&record, &resp.Monsters) ||
		!archiver.PopulatePacketMonsterCgsMst(&record, &resp.MonsterCgs) ||
		!archiver.PopulatePacketSkillMst(&record, &resp.BattleSkills) ||
		!archiver.PopulatePacketBattleMonsterGroupMst(&record, &resp.BattleMonsterGroups) ||
		!archiver.PopulatePacketBattleGroupMst(&record, &resp.BattleGroups) {
		return fmt.Errorf("outpost mission %d: tables not built", id)
	}
	for i := range resp.BattleGroups {
		resp.BattleGroups[i].MissionID = packets.U32Str(seasonID)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(packets.Marshal(&resp), &all); err != nil {
		return err
	}
	for _, k := range []string{"pj41dy9g", "75t0sx9z", "U0v5IeJo", "8hoyIF9Q", "8aiBoHg5", "89ausgc4"} {
		if v, ok := all[k]; ok {
			groups[k] = v
		}
	}
	return nil
}

// GuildRaidMove is GuilldBattleMoveRequest (8b6DKiqz, the client's name; absent from the C++
// table, hence extension GuilldBattleMove), the walk to a neighbouring point (hei2Bawq:
// me7eDiXs). The client sends it from GuildRaidFieldScene::syncMove, then animates the walk
// (walkingSet) and deducts the AP; the response carries the updated state.
func GuildRaidMove(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidMove", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		mine, why, err := inBattle(ctx, tx, rc)
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		req := readGroup("GuildRaidMove", body, "hei2Bawq")
		to := req.int32("me7eDiXs")
		why, err = guildraid.MoveMember(ctx, tx, rc.c, rc.mapID, mine, rc.identity.UserID, to, gme.UnixNow())
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		if mine, _, err = inBattle(ctx, tx, rc); err != nil {
			return handlers.HandleResult{}, false, err
		}
		rg, err := roomsGroups(ctx, tx, rc) // the members and their points
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		out, err := encodeJSON(guildraid.Merge(battleState(ctx, tx, rc, mine), rg))
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: GuildRaidMove for " + rc.identity.UserID + " to point " + req.fields["me7eDiXs"])
		return handlers.Success(out), true, nil
	})
}

// GuildRaidBattleProgress is GuildRaidBattleProgressRequest (v87b3Diq), at each end of an
// enemy turn and at the end of the battle: the team (IxiGlf2f: edy7fq3L unit, a3qJ6QhX HP).
// Its HP are kept for the room (all at 0: the squad falls). The response is empty: it does
// not carry the boss HP (yDa71iOw), which the client would apply at once
// (GuildRaidBattleGuardianPartList::addObject, setHp); the boss would regain at each turn the
// damage the server only knows at the end of the battle (seen on the emulator: HP bar
// always at 100%).
func GuildRaidBattleProgress(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidBattleProgress", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		mine, why, err := inBattle(ctx, tx, rc)
		if err != nil || why != "" {
			return handlers.Success("{}"), false, err
		}
		var units []guildraid.UnitHP
		for _, n := range readNodes(body, guildraid.GroupSquadUnits) {
			id, e1 := strconv.ParseInt(n["edy7fq3L"], 10, 64)
			hp, e2 := strconv.ParseInt(n["a3qJ6QhX"], 10, 64)
			if e1 == nil && e2 == nil && (n["98WfKiyA"] == "" || n["98WfKiyA"] == "0") {
				units = append(units, guildraid.UnitHP{UserUnitID: id, HP: hp})
			}
		}
		if err := guildraid.SaveSquadHP(ctx, tx, mine, rc.identity.UserID, units, gme.UnixNow()); err != nil {
			return handlers.HandleResult{}, false, err
		}
		return handlers.Success("{}"), true, nil
	})
}

// GuildShopUse is GuildShopUseRequest (cXi7b58e), at the camp or in the squads screen:
// 32ibWjFG { 60IsqxDt: 100 rest, 102 immediate revive; zsiAn9P1: the squad, absent
// from the camp (the active squad) }. The client computes nothing: the response carries the
// new state (members and their timers, squads and their HP, gems).
func GuildShopUse(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildShopUse", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildShopUse", body, "32ibWjFG")
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		mine := guildraid.RoomOf(rooms, rc.identity.UserID)
		if mine == nil {
			return handlers.RefuseToRetry("You are not in a Room."), false, nil
		}
		deck := int32(-1)
		if req.fields["zsiAn9P1"] != "" {
			deck = req.int32("zsiAn9P1")
		}
		why, err := guildraid.ShopUse(ctx, tx, rc.c, mine, rc.identity.UserID, req.int32("60IsqxDt"), deck, gme.UnixNow())
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		groups, err := roomsGroups(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		team, err := gme.GetTeamInfo(ctx, tx, rc.identity)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		if t, err := team.NonEmpty(); err == nil {
			groups[guildraid.GroupTeamInfo] = t
		}
		out, err := encodeJSON(groups)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: GuildShopUse " + req.fields["60IsqxDt"] + " for " + rc.identity.UserID)
		return handlers.Success(out), true, nil
	})
}

// GuildRaidMissionBattleEnd is GuildRaidMissionBattleEndRequest (v83Diq7b), the end of a
// battle: i8b6S17j.M4NAYyc6 (0 defeat), d8ba61xy (SP29fLtH opposing guardian, me7eDiXs
// point). The battle is recorded with its BCP; the response carries the score (g71qWtnQ,
// single object) and the map state, which the score screen reloads without another request.
func GuildRaidMissionBattleEnd(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidMissionBattleEnd", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		mine, why, err := inBattle(ctx, tx, rc)
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		res := readGroup("GuildRaidMissionBattleEnd", body, "i8b6S17j")
		at := readGroup("GuildRaidMissionBattleEnd", body, "d8ba61xy")
		victory := res.fields["M4NAYyc6"] != "" && res.fields["M4NAYyc6"] != "0"
		point := at.int32("me7eDiXs")
		// Only the end of a battle started (and paid for) at that point counts, once. Otherwise
		// the player goes home: a retry of the same end would be refused again.
		open, ok := guildraid.TakeOpenBattle(mine.ID, rc.identity.UserID)
		if !ok || open.Point != point {
			return handlers.RefuseToHome("This battle was not started."), false, nil
		}
		slot := guildraid.BattleSlot(rc.round)
		kind, damage := "", int64(0)
		before := battleState(ctx, tx, rc, mine)
		if rows, ok := before[guildraid.GroupBattleMap].([]map[string]string); ok {
			for _, p := range rows {
				if p["me7eDiXs"] == strconv.Itoa(int(point)) && p["1ZF3zLrC"] == "OUTPOST" && p["8VYd6xSX"] != strconv.FormatInt(mine.ID, 10) {
					kind = "OUTPOST" // a neutral or opposing outpost: the victory takes it
				}
			}
		}
		life, err := guildraid.LoadBossLife(ctx, tx, mine.ID, rc.round)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		// The opposing boss (a downed boss does not count); the defender of an opposing outpost
		// has its own id and lets the battle count as a capture.
		rival, err := guildraid.FindRival(ctx, tx, rc.c, rc.guild.GuildID, rc.key, mine, rc.ghost)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		bossID := strconv.FormatInt(guildraid.BossBattleID(mine, rival), 10)
		if at.fields["SP29fLtH"] == bossID && open.Guardian == bossID && life.DeadUntil == 0 {
			kind = "BOSS"
			if victory {
				// The boss is defeated: everything it had left.
				st := battleState(ctx, tx, rc, mine)
				for _, p := range st[guildraid.GroupBattleGuardianPart].([]map[string]string) {
					if p["8b6adw7h"] != bossID {
						continue
					}
					n, _ := strconv.ParseInt(p["e7DK0FQT"], 10, 64)
					damage = max(damage, n)
				}
			}
		}
		score, err := guildraid.RecordBattle(ctx, tx, mine.ID, rc.identity.UserID, slot, point, kind, victory, damage, gme.UnixNow(),
			rc.c.BCPMultiplier(mine.Difficulty))
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		// Real-time announcements against a real guild (outpost captured, boss defeated).
		if victory && !rival.Ghost() && (kind == "OUTPOST" || kind == "BOSS") {
			var news []guildraid.Announcement
			if kind == "OUTPOST" {
				rows, _ := before[guildraid.GroupBattleMap].([]map[string]string)
				wasNeutral := true
				for _, p := range rows {
					if p["me7eDiXs"] == strconv.Itoa(int(point)) && p["1ZF3zLrC"] == "OUTPOST" {
						wasNeutral = p["8VYd6xSX"] == "0"
					}
				}
				letter := guildraid.OutpostLetter(rows, point)
				news = guildraid.CaptureAnnouncements(rc.guild.GuildID, rival.GuildID, wasNeutral, letter)
				// Go extension (push notifications): the members absent from the real-time channel.
				push.NotifyGuild(rc.guild.GuildID, guildraid.PresentMembers(rc.guild.GuildID), push.RaidCaptureNotification(true, letter, mine.ID))
				push.NotifyGuild(rival.GuildID, guildraid.PresentMembers(rival.GuildID), push.RaidCaptureNotification(false, letter, rival.Room.ID))
			} else {
				news = guildraid.BossAnnouncements(rc.guild.GuildID)
				push.NotifyGuild(rc.guild.GuildID, guildraid.PresentMembers(rc.guild.GuildID), push.RaidBossNotification(mine.ID))
			}
			ours, err1 := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
			theirs, err2 := guildraid.LoadRooms(ctx, tx, rival.GuildID, rc.key)
			if err1 == nil && err2 == nil && len(ours) == 1 && len(theirs) == 1 {
				mineScore, _ := guildraid.RoomScore(ctx, tx, mine.ID)
				rivalScore, _ := guildraid.RoomScore(ctx, tx, rival.Room.ID)
				news = append(news, guildraid.ScoreAnnouncements(rc.guild.GuildID, rival.GuildID, mine.ID, rival.Room.ID, mineScore, rivalScore)...)
			}
			guildraid.Publish(news)
		}
		groups := battleState(ctx, tx, rc, mine)
		// TPR79fyI: the base; the screen adds the bonuses (i5SNyDli boss damage, kyCa5qvm victory).
		groups["g71qWtnQ"] = map[string]string{"TPR79fyI": strconv.FormatInt(score.Base, 10), "3hPeI1RV": kind,
			"i5SNyDli": strconv.FormatInt(score.DamageBonus, 10), "dk19ak67": "0", "kyCa5qvm": strconv.FormatInt(score.VictoryBonus, 10),
			"8o3rdQec": "0", "Dak68ck1": "0", "yUCruth6": "0"}
		rg, err := roomsGroups(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		out, err := encodeJSON(guildraid.Merge(rg, groups))
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		logInfo("Guild: GuildRaidMissionBattleEnd for " + rc.identity.UserID + " (" + map[bool]string{true: "victory", false: "defeat"}[victory] +
			", " + strconv.FormatInt(score.BCP, 10) + " BCP)")
		return handlers.Success(out), true, nil
	})
}
