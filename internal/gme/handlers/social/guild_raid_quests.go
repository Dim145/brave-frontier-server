package social

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
)

// Guild raid objectives (batch R8, "Objective" footer of the map): analysis of the
// client in the shared notes, raids-guilde-r8-spec.md § 2.

// questReply returns the objectives of the player and of their room in the match, with the tables.
func questReply(ctx context.Context, d db.Database, rc raidCtx) (map[string]any, error) {
	rooms, err := guildraid.LoadRooms(ctx, d, rc.guild.GuildID, rc.key)
	if err != nil {
		return nil, err
	}
	var roomID int64
	if mine := guildraid.RoomOf(rooms, rc.identity.UserID); mine != nil {
		roomID = mine.ID
	}
	user, team, bcp, err := guildraid.LoadQuests(ctx, d, rc.c, rc.guild.GuildID, rc.key, rc.identity.UserID, roomID)
	if err != nil {
		return nil, err
	}
	return guildraid.QuestGroups(rc.c, rc.key, rc.guild.GuildID, rc.identity.UserID, roomID, user, team, bcp), nil
}

// GuildRaidQuestObjective is GuildRaidQuestObjectiveRequest (fd54Sey, empty body), the
// objectives screen: those of the team (ldHdS87) and of the player (Nds65hg), the BCP and the
// counters (M94dsd6H), the tables (PjfsG32, LH8Hss0).
func GuildRaidQuestObjective(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildRaidQuestObjective", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		groups, err := questReply(ctx, tx, rc)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		out, err := encodeJSON(groups)
		return handlers.Success(out), false, err
	})
}

// GuildQuestClaim is GuildQuestClaimRequest (dsRW32K), the claim of a reached objective
// (vx432dSQ: Kd87d5gW, 1ZF3zLrC 1 player or 2 team) or of all of them (1ZF3zLrC 3). The client
// then reloads its in-memory lists: the response carries the updated objectives (claimed:
// state 4) and the gems.
func GuildQuestClaim(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withRaid(ctx, session, "GuildQuestClaim", body, func(tx *db.Tx, rc raidCtx, _ researchReq) (handlers.HandleResult, bool, error) {
		req := readGroup("GuildQuestClaim", body, "vx432dSQ")
		quest := req.int32("Kd87d5gW")
		if req.fields["1ZF3zLrC"] == "3" {
			quest = 0
		}
		rooms, err := guildraid.LoadRooms(ctx, tx, rc.guild.GuildID, rc.key)
		if err != nil {
			return handlers.HandleResult{}, false, err
		}
		n, why, err := guildraid.ClaimQuests(ctx, tx, rc.c, rc.guild.GuildID, rc.key, rc.identity.UserID,
			guildraid.RoomOf(rooms, rc.identity.UserID), quest, gme.UnixNow())
		if err != nil || why != "" {
			return handlers.RefuseToRetry(why), false, err
		}
		groups, err := questReply(ctx, tx, rc)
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
		logInfo("Guild: GuildQuestClaim for " + rc.identity.UserID + ": " + itoa(n) + " quest(s)")
		return handlers.Success(out), true, nil
	})
}
