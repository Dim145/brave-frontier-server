package social

// Go extension: guild raids (docs/guild-raids.md, internal/gme/guildraid).

import (
	"context"
	stdjson "encoding/json"

	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
)

// GuildRaidInfo is GuildRaidInfoRequest (Ie01B83k), the "Guild Events" button. Mode disabled
// (BF_GUILD_RAID) or client without the Pusher fix (guildraid.ClientSignal): the E26
// rejection, the raid scene does not open. Otherwise, for a guild member and during a
// scheduled season (batch R4): the clock of the current round, the started seasons, the
// player's state and their guild's Pusher channel, the season table and the difficulties.
// Outside a season: the same rejection ("No events currently being held.").
func GuildRaidInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildInfoReq
	_ = handlers.ReadRequest("GuildRaidInfo", json, &req)
	if !guildraid.Active(req.LoginInfo) {
		return GuildRaidInfoClosed(ctx, session, json)
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	database := handlers.TheDb()
	own, ok, err := gsocial.LoadGuild(ctx, database, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		logInfo("Guild: GuildRaidInfo refused for " + identity.UserID + " (no guild)")
		return handlers.RefuseToHome(GuildRaidClosedMessage), nil
	}
	now := gme.UnixNow()
	round, season, started, ok, err := guildraid.CurrentRound(ctx, database, now)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !ok {
		logInfo("Guild: GuildRaidInfo refused for " + identity.UserID + " (no guild raid season now)")
		return handlers.RefuseToHome(GuildRaidClosedMessage), nil
	}
	user := guildraid.UserInfo{Channel: guildraid.ChannelFor(own.GuildID), Event: guildraid.EventName}
	rooms, err := guildraid.LoadRooms(ctx, database, own.GuildID, guildraid.KeyOf(round))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if mine := guildraid.RoomOf(rooms, identity.UserID); mine != nil {
		user.RoomID = int32(mine.ID) // the player's room: "Raid Map" opens
	}
	groups := guildraid.Merge(guildraid.SeasonGroups(guildraid.CurrentContent(), []guildraid.Season{season}),
		guildraid.InfoGroups(round, started, user))
	if c := guildraid.CurrentContent(); c != nil {
		// The tables (guardians, map) and the rooms of the match with their members and the
		// player's squads: the room screens and the map read them without another request
		// (GuildRaidRoomScene::refreshGuardianList crashes without the group table;
		// "Raid Map" builds GuildRaidFieldScene on the room list, otherwise null pointer).
		if err := guildraid.EnsureGuild(ctx, database, c, own.GuildID); err != nil {
			return handlers.HandleResult{}, err
		}
		rank, err := guildRank(ctx, database, own, identity.UserID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		rc := raidCtx{c: c, identity: identity, guild: own, rank: rank, round: round, key: guildraid.KeyOf(round), mapID: season.MapID,
			ghost: season.GhostOnly}
		// Rewards of finished rounds (Presents box: zel 3, gems 8, karma 11).
		if seasons, err := guildraid.LoadSeasons(ctx, database); err == nil {
			due, err := guildraid.DueRoundRewards(ctx, database, c, own.GuildID, identity.UserID, seasons, now)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			for _, r := range due {
				if err := guildraid.MarkRoundReward(ctx, database, r, identity.UserID, now); err != nil {
					return handlers.HandleResult{}, err
				}
				text := "Guild Raid Season " + itoa(r.Season) + " Round " + itoa(r.Round) + " reward (rank " + itoa(r.Rank) + ")"
				for _, g := range []struct {
					kind int32
					n    int64
				}{{3, r.Reward.Zel}, {8, r.Reward.Gems}, {11, r.Reward.Karma}} {
					if g.n > 0 {
						if err := gme.AddUserPresent(ctx, database, identity, g.kind, "", int32(g.n), 0, text, 0); err != nil {
							return handlers.HandleResult{}, err
						}
					}
				}
				logInfo("Guild: round reward for " + identity.UserID + " (season " + itoa(r.Season) + " round " + itoa(r.Round) + ", rank " + itoa(r.Rank) + ")")
			}
			if user.Reward, err = guildraid.HasRoundReward(ctx, database, round.SeasonID, identity.UserID); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		rg, err := roomsGroups(ctx, database, rc)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		groups = guildraid.Merge(guildraid.MstGroups(c), groups, rg) // rg: the clock with the room's score
		if u, ok := groups[guildraid.GroupUserInfo].([]map[string]string); ok && len(u) > 0 && user.Reward {
			u[0]["3Bzw3aeq"] = "1" // "!" badge of "Rankings & Results"
		}
		if mine := guildraid.RoomOf(rooms, identity.UserID); mine != nil {
			groups = guildraid.Merge(groups, battleState(ctx, database, rc, mine))
		}
	}
	out, err := encodeJSON(groups)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("Guild: GuildRaidInfo served to " + identity.UserID + " (guild " + itoa(own.GuildID) + ", season " +
		itoa(round.SeasonID) + " round " + itoa(round.RoundID) + ", " + round.Phase + ")")
	return handlers.Success(out), nil
}

func encodeJSON(v any) (string, error) {
	b, err := stdjson.Marshal(v)
	return string(b), err
}
