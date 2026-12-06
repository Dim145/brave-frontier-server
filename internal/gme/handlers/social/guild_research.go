package social

// Go extension: the guild research center and its guardians (guild raids, batch R3;
// docs/guild-raids.md § 6, internal/gme/guildraid). Mode disabled (BF_GUILD_RAID) or no
// data (server/guild_raid.json): the empty body of the C++ server (GuildUnimplemented), as
// today.

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
)

// Ids of the research center requests.
const (
	guildResearchInfoID   = "0Dl4rdsn" // GuildResearchInfoRequest
	guildUpgradeContID    = "38bad198" // GuildUpgradeContRequest: a donation to a skill
	guildUpgradeID        = "a38B82bG" // GuildUpgradeRequest: reset of the donations (gems)
	guildGuardianSummonID = "yDDcC0vW" // GuildGuardianSummonContributeRequest
	guildResearchGroup    = "ac38ao1b" // the block of the three donation requests
)

// guildResearchHandlers are the requests served when the mode is on.
var guildResearchHandlers = map[string]handlers.Func{
	guildResearchInfoID:   GuildResearchInfo,
	guildUpgradeContID:    GuildUpgradeCont,
	guildUpgradeID:        GuildUpgrade,
	guildGuardianSummonID: GuildGuardianSummonContribute,
}

// researchReq is the login header and the ac38ao1b block of the donation requests. The
// values are strings or numbers depending on the field (JsonNode::addParam).
type researchReq struct {
	login  packets.LoginInfoReq
	fields map[string]string
}

func readResearchReq(name, body string) researchReq { return readGroup(name, body, guildResearchGroup) }

// readGroup returns the login header and the first node of the group block.
func readGroup(name, body, group string) researchReq {
	var head packets.GuildInfoReq
	_ = handlers.ReadRequest(name, body, &head)
	out := researchReq{login: head.LoginInfo, fields: map[string]string{}}
	if nodes := readNodes(body, group); len(nodes) > 0 {
		out.fields = nodes[0]
	}
	return out
}

// readNodes returns the nodes of the group block (array or single object), values as text.
func readNodes(body, group string) []map[string]string {
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &raw) != nil {
		return nil
	}
	var nodes []map[string]json.RawMessage
	if json.Unmarshal(raw[group], &nodes) != nil {
		var one map[string]json.RawMessage
		if json.Unmarshal(raw[group], &one) != nil {
			return nil
		}
		nodes = []map[string]json.RawMessage{one}
	}
	var out []map[string]string
	for _, n := range nodes {
		m := map[string]string{}
		for k, v := range n {
			var s string
			if json.Unmarshal(v, &s) == nil {
				m[k] = s
				continue
			}
			m[k] = strings.TrimSpace(string(v))
		}
		out = append(out, m)
	}
	return out
}

func (r researchReq) int32(k string) int32 {
	v, _ := strconv.Atoi(r.fields[k])
	return int32(v)
}

// researchOn reports whether the mode is on and its data is in service.
func researchOn() (*guildraid.Content, bool) {
	c := guildraid.CurrentContent()
	return c, guildraid.Enabled() && c != nil
}

// researchState returns the player's guild and its research center, in tx.
func researchState(ctx context.Context, tx db.Database, c *guildraid.Content, identity gme.UserIdentity) (gsocial.GuildRow, guildraid.ResearchState, bool, error) {
	guild, ok, err := gsocial.LoadGuild(ctx, tx, identity)
	if err != nil || !ok {
		return guild, guildraid.ResearchState{}, ok, err
	}
	st, err := guildraid.LoadResearch(ctx, tx, c, guild.GuildID, gsocial.GuildLevelFor(guild.Experience),
		identity.UserID, gme.UnixNow())
	return guild, st, true, err
}

// researchReply returns the state of the research center, the team summary (zel, karma,
// gems) and the members (tokens, contribution points).
func researchReply(ctx context.Context, tx db.Database, c *guildraid.Content, identity gme.UserIdentity, st guildraid.ResearchState, withMst bool) (string, error) {
	groups := guildraid.StateGroups(c, st, gme.UnixNow())
	if withMst {
		groups = guildraid.Merge(guildraid.MstGroups(c), groups)
	}
	team, err := gme.GetTeamInfo(ctx, tx, identity)
	if err != nil {
		return "", err
	}
	if t, err := team.NonEmpty(); err == nil {
		groups[guildraid.GroupTeamInfo] = t
	}
	members, err := rosterWithCP(ctx, tx, identity, st.GuildID)
	if err != nil {
		return "", err
	}
	groups[guildraid.GroupGuildMembers] = members
	b, err := json.Marshal(groups)
	return string(b), err
}

// rosterWithCP returns the guild members with their contribution points (9SVsdnwl).
func rosterWithCP(ctx context.Context, d db.Database, identity gme.UserIdentity, guildID int32) ([]packets.GuildMemberInfo, error) {
	members, err := gsocial.GuildRoster(ctx, d, identity)
	if err != nil {
		return nil, err
	}
	cp, err := guildraid.MemberCP(ctx, d, guildID)
	if err != nil {
		return nil, err
	}
	for i := range members {
		members[i].CpPoints = packets.I32Str(int32(min(cp[members[i].UserID], 1<<31-1)))
	}
	return members, nil
}

// withResearch is the shared body of the four requests: mode, player, guild, transaction.
func withResearch(ctx context.Context, session *handlers.Session, name, body string,
	run func(tx *db.Tx, c *guildraid.Content, req researchReq, identity gme.UserIdentity, st guildraid.ResearchState) (handlers.HandleResult, bool, error)) (handlers.HandleResult, error) {
	c, on := researchOn()
	if !on {
		return GuildUnimplemented(ctx, session, body)
	}
	req := readResearchReq(name, body)
	identity, err := userIdentity(ctx, req.login)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	_, st, inGuild, err := researchState(ctx, tx, c, identity)
	if err != nil {
		_ = tx.Rollback()
		return handlers.HandleResult{}, err
	}
	if !inGuild {
		_ = tx.Rollback()
		return handlers.RefuseToHome("You are no longer in a guild.", name+": "+identity.UserID+" is in no guild"), nil
	}
	res, keep, err := run(tx, c, req, identity, st)
	if err != nil || !keep {
		_ = tx.Rollback()
	}
	return res, err
}

// GuildResearchInfo is GuildResearchInfoRequest (0Dl4rdsn), the entry of the research
// center: the tables (guild skills, donations, guardians) and the state of the guild and of
// the player.
func GuildResearchInfo(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withResearch(ctx, session, "GuildResearchInfo", body,
		func(tx *db.Tx, c *guildraid.Content, req researchReq, identity gme.UserIdentity, st guildraid.ResearchState) (handlers.HandleResult, bool, error) {
			out, err := researchReply(ctx, tx, c, identity, st, true)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			logInfo("Guild: GuildResearchInfo served to " + identity.UserID + " (guild " + itoa(st.GuildID) +
				", " + itoa(len(st.Guardians)) + " guardian(s))")
			return handlers.Success(out), true, nil
		})
}

// contribute makes a donation (guild skill or summon).
func contribute(ctx context.Context, session *handlers.Session, name, body string, kind func(researchReq) guildraid.Contribution) (handlers.HandleResult, error) {
	return withResearch(ctx, session, name, body,
		func(tx *db.Tx, c *guildraid.Content, req researchReq, identity gme.UserIdentity, st guildraid.ResearchState) (handlers.HandleResult, bool, error) {
			k := kind(req)
			now := gme.UnixNow()
			res, why, err := guildraid.Contribute(ctx, tx, c, st, identity.UserID, k, now)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			if why != "" {
				logInfo("Guild: " + name + " refused for " + identity.UserID + ": " + why)
				return handlers.RefuseToRetry(why), false, nil
			}
			_, after, _, err := researchState(ctx, tx, c, identity)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			out, err := researchReply(ctx, tx, c, identity, after, res.Summoned != 0)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			msg := "Guild: " + name + " by " + identity.UserID + " (" + k.Kind + " " + itoa(k.SkillID) +
				", paid " + strconv.FormatInt(res.Paid, 10) + ", +" + strconv.FormatInt(res.Tokens, 10) + " token(s)"
			if res.LevelUp {
				msg += ", skill level up"
			}
			if res.Summoned != 0 {
				msg += ", summoned guardian " + itoa(res.Summoned)
			}
			logInfo(msg + ")")
			return handlers.Success(out), true, nil
		})
}

// GuildUpgradeCont is GuildUpgradeContRequest (38bad198), a donation of zel (1ZF3zLrC = 1)
// or karma (2) to a guild skill (ibY38bDn); jHwRSRfL = 1: the bonus button.
func GuildUpgradeCont(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return contribute(ctx, session, "GuildUpgradeCont", body, func(r researchReq) guildraid.Contribution {
		return guildraid.Contribution{Kind: guildraid.KindGuildSkill, SkillID: r.int32("ibY38bDn"),
			Resource: r.int32("1ZF3zLrC"), Bonus: r.int32("jHwRSRfL") != 0}
	})
}

// GuildGuardianSummonContribute is GuildGuardianSummonContributeRequest (yDDcC0vW), a
// donation to the summon of the next guardian.
func GuildGuardianSummonContribute(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return contribute(ctx, session, "GuildGuardianSummonContribute", body, func(r researchReq) guildraid.Contribution {
		return guildraid.Contribution{Kind: guildraid.KindGuardianSummon, Resource: r.int32("1ZF3zLrC"),
			Bonus: r.int32("jHwRSRfL") != 0}
	})
}

// GuildUpgrade is GuildUpgradeRequest (a38B82bG), the reset of the player's donations for a
// research type (h6UL9A1B), for gems (GuildResearchDetailScene::updateEvent then shows
// GUILD_RESEARCH_CONTRIBUTE_RESET_LIMIT_SUCCESS).
func GuildUpgrade(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	return withResearch(ctx, session, "GuildUpgrade", body,
		func(tx *db.Tx, c *guildraid.Content, req researchReq, identity gme.UserIdentity, st guildraid.ResearchState) (handlers.HandleResult, bool, error) {
			kind := req.fields["h6UL9A1B"]
			why, err := guildraid.ResetWindow(ctx, tx, c, identity.UserID, kind, gme.UnixNow())
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			if why != "" {
				logInfo("Guild: GuildUpgrade refused for " + identity.UserID + ": " + why)
				return handlers.RefuseToRetry(why), false, nil
			}
			_, after, _, err := researchState(ctx, tx, c, identity)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			out, err := researchReply(ctx, tx, c, identity, after, false)
			if err != nil {
				return handlers.HandleResult{}, false, err
			}
			logInfo("Guild: GuildUpgrade (" + kind + " contributions reset) for " + identity.UserID)
			return handlers.Success(out), true, nil
		})
}
