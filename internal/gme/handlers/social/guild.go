package social

// Port of gme/handlers/Guild.cpp: founding a guild and inviting, the ranking, and the
// empty response of the other guild requests.
//
//	GuildInfo (138ba8d4), GuildCreate (g298Da10), GuildRecomendedMember (ja5Enusw),
//	GuildMemberUpdate (ad81b8at), GuildJoin (bfa2D1bp), GuildRanking (2b9D01b4),
//	GuildRankingDetail (7ekSBz2y), GuildUnimplemented (37 requests).

import (
	"context"

	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("GuildInfo", GuildInfo)
	handlers.Register("GuildCreate", GuildCreate)
	handlers.Register("GuildRecomendedMember", GuildRecomendedMember)
	handlers.Register("GuildMemberUpdate", GuildMemberUpdate)
	handlers.Register("GuildJoin", GuildJoin)
	handlers.Register("GuildRanking", GuildRanking)
	handlers.Register("GuildRankingDetail", GuildRankingDetail)
	// Intended deviation E26: GuildUnimplemented is registered request by request so that
	// GuildRaidInfo (Ie01B83k) rejects instead of answering an empty body; the 36 other
	// requests keep the empty body of the C++ server.
	// handlers.RegisterByID: GuildUnimplemented
	// Guild raids (X18): the map chat log, absent from the C++ server, served when the mode is on.
	handlers.RegisterExtension("SGChatLogInfoList", SGChatLogInfoList, guildraid.Enabled)
	// … and the walk on the map (GuilldBattleMoveRequest, sic), absent as well.
	handlers.RegisterExtension("GuilldBattleMove", GuildRaidMove, guildraid.Enabled)
	// … and a guardian's HP after a Pusher disconnection (GRGuardianDetailRequest).
	handlers.RegisterExtension("GRGuardianDetail", GuildRaidGuardianDetail, guildraid.Enabled)
	for _, e := range handlers.Entries() {
		switch {
		case e.Name != "GuildUnimplemented":
		case e.ID == guildRaidInfoID:
			// Guild raids (BF_GUILD_RAID, guild_raid.go): disabled, GuildRaidInfoClosed.
			handlers.Register(e.ID, GuildRaidInfo)
		case guildResearchHandlers[e.ID] != nil:
			// Research center (guild_research.go): disabled, GuildUnimplemented.
			handlers.Register(e.ID, guildResearchHandlers[e.ID])
		case guildRaidRoomHandlers[e.ID] != nil:
			// Raid rooms (guild_raid_rooms.go): disabled, GuildUnimplemented.
			handlers.Register(e.ID, guildRaidRoomHandlers[e.ID])
		case guildRaidResultHandlers[e.ID] != nil:
			// Raid results (guild_raid_results.go): disabled, GuildUnimplemented.
			handlers.Register(e.ID, guildRaidResultHandlers[e.ID])
		default:
			handlers.Register(e.ID, GuildUnimplemented)
		}
	}
}

// guildRaidInfoID is GuildRaidInfoRequest, the "Guild Events" request.
const guildRaidInfoID = "Ie01B83k"

// GuildRaidClosedMessage is the client text CHALLENG_CHECK_TIME, which the French column
// in service (X13, X14) translates ("Aucun évènement actuellement.").
const GuildRaidClosedMessage = "No events currently being held."

// GuildRaidInfoClosed is intended deviation E26. The C++ server answers GuildRaidInfo
// with an empty body; the client then enters GuildRaidTopScene, whose initConnect starts
// Pusher with the application key of the login block (32k0ahkD), empty on this server:
// java.lang.IllegalArgumentException "API Key cannot be null or empty", SIGABRT. Guild
// raids are not served: the rejection shows the message and returns to the game without
// opening the scene.
func GuildRaidInfoClosed(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("Guild: GuildRaidInfo refused, guild raids are not served (extension E26)")
	return handlers.RefuseToHome(GuildRaidClosedMessage), nil
}

// guildReply returns the GuildInfoResp response of a player in a guild: their block, the
// members (the Hall needs them), the stock and the offers of the guild exchange.
func guildReply(ctx context.Context, identity gme.UserIdentity, guild gsocial.GuildRow) (packets.GuildInfoResp, error) {
	var resp packets.GuildInfoResp
	database := handlers.TheDb()
	info, err := gsocial.GuildInfoFor(ctx, database, guild, identity.UserID, false)
	if err != nil {
		return resp, err
	}
	resp.Guild = append(resp.Guild, info)
	if resp.Members, err = gsocial.GuildRoster(ctx, database, identity); err != nil {
		return resp, err
	}
	mst := theCache().GuildPointExchangeMst()
	resp.ExchangeMst = &mst
	stock, err := gevents.LoadGuildExchangeStock(ctx, database, identity)
	if err != nil {
		return resp, err
	}
	resp.ExchangeStock = &stock
	return resp, nil
}

// GuildInfo is HANDLEF(GuildInfo) (138ba8d4), "which guild am I in?". Without a guild:
// the FOUNDING COST, a guild row at zero (id 0 is the client's "no guild") and the
// recommended guilds.
func GuildInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInfoReq
	_ = handlers.ReadRequest("GuildInfo", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	guild, ok, err := gsocial.LoadGuild(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		var cost packets.GuildInfoResp
		cost.CreationInfo = append(cost.CreationInfo, packets.GuildCreationInfo{
			CurrencyType:   packets.I32Str(gsocial.KGuildCreateCurrency),
			RequiredAmount: packets.I32Str(int32(gsocial.KGuildCreateCost)),
		})
		// GUILD ID 0 IS THE CLIENT'S "NO GUILD": a row at zero restores it.
		cost.Guild = append(cost.Guild, packets.GuildInfo{})

		// The recommended guilds travel on this response (csI7dh30).
		rows, err := gsocial.SearchGuilds(ctx, database, identity.UserID, "")
		if err != nil {
			return handlers.HandleResult{}, err
		}
		recommended, err := gsocial.GuildInfoList(ctx, database, rows)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		offered := len(recommended)
		if len(recommended) > 0 {
			cost.Recommended = &recommended
		}

		logInfo("GuildInfo: " + identity.UserID + " is not in a guild; sent the founding fee and " +
			itoa(offered) + " recommended guild(s)")
		return handlers.SuccessPacket(&cost), nil
	}

	resp, err := guildReply(ctx, identity, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("GuildInfo: " + identity.UserID + " is in \"" + guild.Name + "\" (" +
		itoa(guild.MembersCount) + " member(s))")
	return handlers.SuccessPacket(&resp), nil
}

// GuildCreate is HANDLEF(GuildCreate) (g298Da10), found a guild. The cost is charged
// BEFORE the write, by the request that checks it; refunded if the founding fails.
func GuildCreate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildCreateReq
	_ = handlers.ReadRequest("GuildCreate", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// req.guild is the node itself ([T]::size(1)).
	node := &req.Guild

	name := gsocial.CleanGuildText(node.Name, gsocial.KGuildNameMaxBytes)
	description := gsocial.CleanGuildText(node.Description, gsocial.KGuildDescriptionMaxBytes)
	if name == "" {
		// Before any charge: the message and the home screen, not a closed session.
		return handlers.RefuseToHome("A guild needs a name.",
			"GuildCreate: "+identity.UserID+" sent an empty guild name"), nil
	}

	// guild_art_id arrives IN QUOTES whereas GuildInfo reads it back as an integer.
	artID := gsocial.KDefaultGuildArtID
	if v, err := util.Stoi(node.GuildArtID); err == nil {
		artID = gsocial.CleanGuildArtID(v)
	} else {
		logWarn("GuildCreate: unparseable guild_art_id " + node.GuildArtID + "; defaulting to " + itoa(artID))
	}

	database := handlers.TheDb()
	// Intended deviation (E18): the fee and the founding form one transaction; a rejected
	// or failed founding rolls it back, fee included. The C++ server charged outside the
	// transaction and only refunded the rejection (already in a guild): on a database error
	// during the founding, the 50,000 zel were lost.
	var guild gsocial.GuildRow
	ok, poor := false, false
	err = func() error {
		tx, err := gme.NewTransaction(ctx, database)
		if err != nil {
			return err
		}
		defer tx.Release()
		charged, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = zel - $1 WHERE id = $2 AND zel >= $1;",
			gsocial.KGuildCreateCost, identity.UserID)
		if err != nil {
			return err
		}
		if charged.AffectedRows() == 0 {
			poor = true
			return tx.Rollback()
		}
		// CreateGuild joins the transaction; a rejection rolls all of it back (fee included).
		if guild, ok, err = gsocial.CreateGuild(ctx, tx, identity, name, description, artID); err != nil {
			_ = tx.Rollback()
			return err
		}
		if !ok {
			return tx.Rollback()
		}
		return tx.Commit()
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if poor {
		logInfo("GuildCreate: " + identity.UserID + " cannot afford the " +
			itoa(gsocial.KGuildCreateCost) + " zel fee")
		return handlers.Error("Insufficient funds", "Not enough Zel to found a guild"), nil
	}
	if !ok {
		// The fee was rolled back with the founding.
		logWarn("GuildCreate: " + identity.UserID + " could not create a guild; fee not charged")

		// Reachable: a request accepted while they were looking at the recommended guilds. We
		// give them the guild they are in rather than closing the session.
		current, in, err := gsocial.LoadGuild(ctx, database, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if !in {
			return handlers.RefuseToHome("The guild could not be founded. Please try again.",
				"GuildCreate: createGuild failed for "+identity.UserID), nil
		}
		already, err := guildReply(ctx, identity, current)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		return handlers.SuccessPacket(&already), nil
	}

	resp, err := guildReply(ctx, identity, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// GuildRecomendedMember is HANDLEF(GuildRecomendedMember) (ja5Enusw), who the player can
// invite. FULL REPLACEMENT of both lists (cards and profiles).
func GuildRecomendedMember(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInfoReq
	_ = handlers.ReadRequest("GuildRecomendedMember", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	resp, err := gsocial.InvitableFriends(ctx, handlers.TheDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("GuildRecomendedMember: " + itoa(len(resp.Members)) + " invitable friend(s) for " + identity.UserID)
	return handlers.SuccessPacket(&resp), nil
}

// GuildMemberUpdate is HANDLEF(GuildMemberUpdate) (ad81b8at), rank changes, kicks and
// departures. THE RESPONSE MUST NOT CARRY THE MEMBERS: the client updates its own copy,
// and a replaced list makes it crash.
func GuildMemberUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildMemberUpdateReq
	_ = handlers.ReadRequest("GuildMemberUpdate", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	for _, node := range req.Members {
		if node.UserID == "" {
			continue
		}
		memberType, err := util.Stoi(node.Value)
		if err != nil {
			logWarn("GuildMemberUpdate: unparseable member type \"" + node.Value + "\" for " + node.UserID)
			continue
		}
		if _, err := gsocial.UpdateGuildMember(ctx, handlers.TheDb(), identity, node.UserID, memberType); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	// Rejections answer the same way: any handler error closes the session.
	return handlers.Success("{}"), nil
}

// kGuildJoinApply, kGuildJoinInvite are GuildJoinNode.request_type.
const (
	kGuildJoinApply  int32 = 1
	kGuildJoinInvite int32 = 2
)

// GuildJoin is HANDLEF(GuildJoin) (bfa2D1bp), apply (type 1) and invite (type 2). A
// REAL player receives an invitation in their message box; an NPC friend accepts right
// away (only those of the Guild Master). Rejections answer like successes. The response
// is the player's refreshed guild if they have one.
func GuildJoin(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildJoinReq
	_ = handlers.ReadRequest("GuildJoin", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	database := handlers.TheDb()
	for _, node := range req.Nodes {
		guildID := int32(node.GuildID)
		requestType := int32(node.RequestType)
		if requestType == kGuildJoinApply {
			outcome, err := gsocial.ApplyToGuild(ctx, database, identity.UserID, guildID)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			logInfo("GuildJoin: " + identity.UserID + " applied to guild " + itoa(guildID) +
				" -- outcome " + itoa(int(outcome)))
			continue
		}
		if requestType != kGuildJoinInvite {
			logWarn("GuildJoin: " + identity.UserID + " sent request type " + itoa(requestType) +
				" for guild " + itoa(guildID) + "; ignored")
			continue
		}

		real, err := gme.IsRealPlayer(ctx, database, node.UserID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if real {
			outcome, err := gsocial.InviteToGuild(ctx, database, identity.UserID, guildID, node.UserID)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			logInfo("GuildJoin: " + identity.UserID + " invited " + node.UserID +
				" to guild " + itoa(guildID) + " -- outcome " + itoa(int(outcome)))
			continue
		}

		guild, ok, err := gsocial.LoadGuild(ctx, database, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if !ok || guild.GuildID != guildID || guild.OwnerUserID != identity.UserID {
			logWarn("GuildJoin: " + identity.UserID + " may not add computer-run friend " +
				node.UserID + " to guild " + itoa(guildID) + " (only its Guild Master can)")
			continue
		}
		joined, err := gsocial.InviteFriends(ctx, database, identity, []string{node.UserID})
		if err != nil {
			return handlers.HandleResult{}, err
		}
		what := " -- did not join"
		if joined > 0 {
			what = " -- joined"
		}
		logInfo("GuildJoin: " + identity.UserID + " invited " + node.UserID + what)
	}

	refreshed, ok, err := gsocial.LoadGuild(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		return handlers.Success("{}"), nil
	}
	resp, err := guildReply(ctx, identity, refreshed)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// kRankingRows is kRankingRows, the guilds the list shows above the player's row
// (chosen value).
const kRankingRows = 50

// GuildRanking is HANDLEF(GuildRanking) (2b9D01b4). THE LAST ROW IS "YOUR GUILD": the
// ranking, then the player's guild with its real place (or "-" without a guild). THE
// SEASON LIST IS REQUIRED (one row is enough).
func GuildRanking(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildRankingReq
	_ = handlers.ReadRequest("GuildRanking", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The requested tab and season, sent back as is.
	askedType := int32(0)
	askedSeason := gsocial.KGuildRaidSeason
	if len(req.Ranking) > 0 {
		askedType = int32(req.Ranking[0].RankingType)
		if req.Ranking[0].SeasonID > 0 {
			askedSeason = int32(req.Ranking[0].SeasonID)
		}
	}

	database := handlers.TheDb()
	board, err := gsocial.GuildLeaderboard(ctx, database)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	toRow := func(g gsocial.GuildRow, place int32) packets.GuildRankingInfo {
		var row packets.GuildRankingInfo
		row.Ranking = packets.I32Str(place)
		row.RankingType = packets.I32Str(askedType)
		row.GuildID = packets.I32Str(g.GuildID)
		row.Name = g.Name
		row.Description = g.Description
		row.GuildArtID = packets.I32Str(g.GuildArtID)
		row.GuildLevel = packets.I32Str(gsocial.GuildLevelFor(g.Experience))
		row.PrestigePoints = packets.I32Str(g.PrestigePoint)
		row.SeasonID = packets.I32Str(askedSeason)
		return row
	}

	var resp packets.GuildRankingResp
	for i := 0; i < len(board) && i < kRankingRows; i++ {
		resp.Ranking = append(resp.Ranking, toRow(board[i], int32(i+1)))
	}

	own, ok, err := gsocial.LoadGuild(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if ok {
		place := int32(0)
		for i := range board {
			if board[i].GuildID == own.GuildID {
				place = int32(i + 1)
			}
		}
		resp.Ranking = append(resp.Ranking, toRow(own, place))
	} else if len(resp.Ranking) > 0 {
		// Without a guild: the last row says so instead of claiming the last guild.
		var none packets.GuildRankingInfo
		none.Ranking = 0
		none.RankingType = packets.I32Str(askedType)
		none.GuildID = 0
		none.Name = "-"
		none.GuildArtID = packets.I32Str(gsocial.KDefaultGuildArtID)
		none.SeasonID = packets.I32Str(askedSeason)
		resp.Ranking = append(resp.Ranking, none)
	}

	// Index 0 is the MOST RECENT season.
	for season := gsocial.KGuildRaidSeason; season >= 1; season-- {
		resp.Seasons = append(resp.Seasons, packets.GuildRaidSeasonDataInfo{SeasonID: packets.I32Str(season)})
	}
	resp.Round = append(resp.Round, gsocial.GuildRaidRound())
	if guildraid.Active(req.LoginInfo) {
		// Guild raids (X18, batch R8): during a season, neither the fake clock of the C++ server
		// (season 1, phase "4", which would overwrite GuildRaidInfo's on return to the raid
		// scene) nor its seasons: those of the schedule.
		if round, _, started, open, err := guildraid.CurrentRound(ctx, handlers.TheDb(), gme.UnixNow()); err == nil && open {
			resp.Round = nil
			resp.Seasons = nil
			for _, id := range started {
				resp.Seasons = append(resp.Seasons, packets.GuildRaidSeasonDataInfo{SeasonID: packets.I32Str(id)})
			}
			if askedType == 2 {
				// The raids tab: guilds by season BCP ("Brave Conquest Pts"), ties in the order
				// of the guild ranking; the last row stays the player's guild.
				season := round.SeasonID
				if len(req.Ranking) > 0 && req.Ranking[0].SeasonID > 0 {
					season = int32(req.Ranking[0].SeasonID)
				}
				askedSeason = season
				totals, err := guildraid.SeasonGuildBCP(ctx, handlers.TheDb(), season)
				if err != nil {
					return handlers.HandleResult{}, err
				}
				byBCP := append([]gsocial.GuildRow(nil), board...)
				for i := 1; i < len(byBCP); i++ { // stable insertion sort (guildraid: few guilds)
					for j := i; j > 0 && totals[byBCP[j].GuildID] > totals[byBCP[j-1].GuildID]; j-- {
						byBCP[j], byBCP[j-1] = byBCP[j-1], byBCP[j]
					}
				}
				raidRow := func(g gsocial.GuildRow, place int32) packets.GuildRankingInfo {
					r := toRow(g, place)
					r.PrestigePoints = packets.I32Str(int32(min(totals[g.GuildID], 1<<31-1)))
					r.SeasonID = packets.I32Str(season)
					return r
				}
				resp.Ranking = nil
				for i := 0; i < len(byBCP) && i < kRankingRows; i++ {
					resp.Ranking = append(resp.Ranking, raidRow(byBCP[i], int32(i+1)))
				}
				if ok {
					place := int32(0)
					for i := range byBCP {
						if byBCP[i].GuildID == own.GuildID {
							place = int32(i + 1)
						}
					}
					resp.Ranking = append(resp.Ranking, raidRow(own, place))
				}
			}
		}
	}

	which := " (no guild)"
	if ok {
		which = " (own guild " + itoa(own.GuildID) + " last)"
	}
	logInfo("GuildRanking: " + itoa(len(board)) + " guild(s) ranked for " + identity.UserID +
		which + ", type " + itoa(askedType) + ", season " + itoa(askedSeason))
	return handlers.SuccessPacket(&resp), nil
}

// GuildRankingDetail is HANDLEF(GuildRankingDetail) (7ekSBz2y), the per-member detail of a
// TAPPED row of the ranking (the guild and season of the row, not the player's).
// Contribution is not tracked: each member is worth 0. s35idar9 ALSO carries the member's
// name; R6YwbeCB is always sent, even empty.
func GuildRankingDetail(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildRankingDetailReq
	_ = handlers.ReadRequest("GuildRankingDetail", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.GuildRankingDetailResp
	asked := int32(0)
	if len(req.Detail) > 0 {
		asked = int32(req.Detail[0].GuildID)
	}
	database := handlers.TheDb()
	var guild gsocial.GuildRow
	var ok bool
	if asked > 0 {
		guild, ok, err = gsocial.LoadGuildByID(ctx, database, asked)
	} else {
		guild, ok, err = gsocial.LoadGuild(ctx, database, identity)
	}
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		logInfo("GuildRankingDetail: guild " + itoa(asked) + " not found for " + identity.UserID +
			"; sending an empty board")
		return handlers.SuccessPacket(&resp), nil
	}

	roster, err := gsocial.GuildRosterOf(ctx, database, guild)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	place := int32(0)
	for _, member := range roster {
		place++
		var row packets.GuildRankingDetailInfo
		row.Ranking = packets.I32Str(place)
		row.RankingType = 0
		row.GuildID = packets.I32Str(guild.GuildID)
		row.GuildName = member.HandleName // s35idar9 -> setName
		row.GuildLevel = packets.I32Str(gsocial.GuildLevelFor(guild.Experience))
		row.MemberName = member.HandleName
		row.UserID = member.UserID
		row.BcpPoints = 0
		row.UnitID = member.UnitID
		row.UnitLvl = member.UnitLv
		row.UnitImgType = member.UnitImgType
		resp.Detail = append(resp.Detail, row)
	}

	logInfo("GuildRankingDetail: " + itoa(len(resp.Detail)) + " member(s) of guild " +
		itoa(guild.GuildID) + " for " + identity.UserID)
	return handlers.SuccessPacket(&resp), nil
}

// GuildUnimplemented is HANDLEF(GuildUnimplemented), the rest of the guild requests: an
// empty body so that the session survives (an unregistered request or an error would close
// the client). NOT a finished feature: the id is logged.
func GuildUnimplemented(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("Guild: unimplemented guild request, answering empty: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.
	return handlers.Success("{}"), nil
}
