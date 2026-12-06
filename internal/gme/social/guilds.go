package social

// Port of gme/common/Guilds.hpp and Guilds.cpp: founding a guild, the guild block and its
// members. Guilds between real players (search, requests, invitations, leaving) are in
// guild_social.go.
//
// THE FOUNDER IS A MEMBER: they are written to user_guild_members at creation, not deduced
// from user_guilds.owner_user_id, so that the member count, the cap and the growth all read
// a single table.

import (
	"context"
	"fmt"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// GuildRow is GuildRow, a guild as stored, with its member count.
type GuildRow struct {
	GuildID       int32  // guild_id
	OwnerUserID   string // owner_user_id
	Name          string // name
	Description   string // description
	GuildArtID    int32  // guild_art_id (1 by default in the C++)
	Experience    int32  // experience
	PrestigePoint int32  // prestige_point
	CreatedDay    string // created_day
	MembersCount  int32  // members_count
}

// The rank of a member, GuildMemberInfo.member_type (gr48vsdJ). SMALLER IS HIGHER: the
// client sends type - 1 to promote, type + 1 to demote, 0 to dismiss (or, with its own id,
// to leave).
const (
	KGuildRankMaster  int32 = 1 // kGuildRankMaster: "Guild Master"
	KGuildRankVice    int32 = 2 // kGuildRankVice: "Vice Guild Master"
	KGuildRankOfficer int32 = 3 // kGuildRankOfficer: "Officer"
	KGuildRankMember  int32 = 4 // kGuildRankMember: "Member"
	KGuildRankRemoved int32 = 0 // kGuildRankRemoved: GuildMemberUpdate, dismissal or leaving
)

// GuildMemberChange is enum class GuildMemberChange, what a GuildMemberUpdate node did.
type GuildMemberChange int

const (
	GuildMemberChangeRankSet    GuildMemberChange = iota // a member's rank changed
	GuildMemberChangeDismissed                           // a member was dismissed
	GuildMemberChangeDissolved                           // the last real member left: guild dissolved
	GuildMemberChangeLeft                                // the player left
	GuildMemberChangeHandedOver                          // the Guild Master handed over
	GuildMemberChangeRefused                             // nothing changed (see the log)
)

// KGuildCreateCurrency is kGuildCreateCurrency, the currency of the founding cost (3 = zel,
// in the vocabulary of the Presents box). Value chosen by the server.
const KGuildCreateCurrency int32 = 3

// KGuildCreateCost is kGuildCreateCost, the founding cost.
const KGuildCreateCost int64 = 50000

// KDefaultGuildArtID is kDefaultGuildArtId, the emblem used when the client sends an
// unreadable one.
const KDefaultGuildArtID int32 = 1

// KGuildRaidSeason is kGuildRaidSeason, the number of guild raid seasons of the server. The
// ranking indexes the season list without checking that it is empty: one is enough.
const KGuildRaidSeason int32 = 1

// GuildRaidRound is guildRaidRound(), the clock of the guild raid round (one row of
// Nebq4d8x): a FINISHED season, all deadlines passed.
func GuildRaidRound() packets.GuildRaidRoundInfo {
	now := int32(gme.UnixNow()) // static_cast<int32_t>(std::time(nullptr))
	var out packets.GuildRaidRoundInfo
	out.SeasonID = packets.I32Str(KGuildRaidSeason)
	out.RoundID = 1
	out.ServerTime = packets.I32Str(now)
	out.PreparationEndTime = packets.I32Str(now - 4*86400)
	out.BattlePreparationEndTime = packets.I32Str(now - 3*86400)
	out.BattleEndTime = packets.I32Str(now - 2*86400)
	out.ConsolidationEndTime = packets.I32Str(now - 86400)
	out.CurrentPhase = 4
	out.CurrentPhaseEndTime = packets.I32Str(now - 86400)
	out.OutpostRelocateRemainTime = 0
	return out
}

// GuildLevelFor is guildLevelFor(experience), the guild level that an experience total is
// worth (GuildInfoMst, 180 rows); 1 without a table.
func GuildLevelFor(experience int32) int32 {
	mst := theCache().GuildInfoMst()
	if len(mst) == 0 {
		logWarn("Guilds: GuildInfoMst is empty; every guild reads as level 1")
		return 1
	}
	best := int32(1)
	for _, row := range mst {
		// The brackets follow each other: the highest one whose floor is reached gives the
		// level, and the last one absorbs everything beyond the curve.
		if experience >= int32(row.NeedExp) && int32(row.Level) > best {
			best = int32(row.Level)
		}
	}
	return best
}

// GuildMaxMembers is guildMaxMembers(level), how many members a guild of this level holds
// (GuildInfoMst.max_member); 10, the level 1 cap, without a row.
func GuildMaxMembers(level int32) int32 {
	for _, row := range theCache().GuildInfoMst() {
		if int32(row.Level) == level {
			return int32(row.MaxMember)
		}
	}
	return 10
}

// guildByID is guildById(database, guildId), a guild and its real member count.
func guildByID(ctx context.Context, database db.Database, guildID int32) (GuildRow, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT guild_id, owner_user_id, name, description, guild_art_id,"+
			" experience, prestige_point, created_day FROM user_guilds WHERE guild_id = $1;",
		guildID)
	if err != nil {
		return GuildRow{}, false, err
	}
	if rows.Empty() {
		return GuildRow{}, false, nil
	}
	r := rows.At(0)
	row := GuildRow{
		GuildID:       r.Int32("guild_id"),
		OwnerUserID:   r.String("owner_user_id"),
		Name:          r.String("name"),
		Description:   r.String("description"),
		GuildArtID:    r.Int32("guild_art_id"),
		Experience:    r.Int32("experience"),
		PrestigePoint: r.Int32("prestige_point"),
		CreatedDay:    r.String("created_day"),
	}
	count, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_guild_members WHERE guild_id = $1;",
		guildID)
	if err != nil {
		return GuildRow{}, false, err
	}
	row.MembersCount = count.At(0).Int32("n")
	return row, true, nil
}

// LoadGuild is loadGuild(database, identity), the player's guild; false without a guild.
// Read through the MEMBERS table, not through owner_user_id: a player who joins someone
// else's guild resolves like a founder.
func LoadGuild(ctx context.Context, database db.Database, identity gme.UserIdentity) (GuildRow, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT guild_id FROM user_guild_members WHERE member_id = $1 LIMIT 1;",
		identity.UserID)
	if err != nil {
		return GuildRow{}, false, err
	}
	if rows.Empty() {
		return GuildRow{}, false, nil
	}
	return guildByID(ctx, database, rows.At(0).Int32("guild_id"))
}

// CreateGuild is createGuild(database, identity, name, description, artId); it founds a
// guild and installs the player in it as the first member (Guild Master); false when they
// already had one. A single transaction for the check and both inserts.
func CreateGuild(ctx context.Context, database db.Database, identity gme.UserIdentity, name, description string, artID int32) (GuildRow, bool, error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return GuildRow{}, false, err
	}
	defer tx.Release() // shared_ptr destruction: commit if still open

	if _, has, err := LoadGuild(ctx, tx, identity); err != nil {
		return GuildRow{}, false, err
	} else if has {
		_ = tx.Rollback()
		logInfo("Guilds: " + identity.UserID + " already belongs to a guild; not creating another")
		return GuildRow{}, false, nil
	}

	// An ARCHIVE date (founding shown): the UTC date, not the game day key.
	today := gme.UtcDateToday()
	if _, err := tx.Exec(ctx,
		"INSERT INTO user_guilds"+
			" (owner_user_id, name, description, guild_art_id, experience, prestige_point, created_day)"+
			" VALUES ($1, $2, $3, $4, 0, 0, $5);",
		identity.UserID, name, description, artID, today); err != nil {
		return GuildRow{}, false, err
	}

	created, err := tx.Exec(ctx,
		"SELECT guild_id FROM user_guilds WHERE owner_user_id = $1"+
			" ORDER BY guild_id DESC LIMIT 1;",
		identity.UserID)
	if err != nil {
		return GuildRow{}, false, err
	}
	if created.Empty() {
		_ = tx.Rollback()
		return GuildRow{}, false, nil
	}

	guildID := created.At(0).Int32("guild_id")

	// The founder is a MEMBER, not only the owner.
	if _, err := tx.Exec(ctx,
		"INSERT OR IGNORE INTO user_guild_members (guild_id, member_id, joined_day, member_type)"+
			" VALUES ($1, $2, $3, $4);",
		guildID, identity.UserID, today, KGuildRankMaster); err != nil {
		return GuildRow{}, false, err
	}
	// Founding answers all their open requests and invitations.
	if _, err := tx.Exec(ctx, "DELETE FROM user_guild_requests WHERE user_id = $1;", identity.UserID); err != nil {
		return GuildRow{}, false, err
	}
	if !gme.CommitTransaction(tx) {
		return GuildRow{}, false, nil
	}

	logInfo("Guilds: " + identity.UserID + " founded \"" + name + "\" (guild " + itoa(guildID) + ")")
	return guildByID(ctx, database, guildID)
}

// InviteFriends is inviteFriends(database, identity, memberIds); it adds NPC friends to the
// player's guild; they always accept. Only ids from their own friend list count, and the
// adding stops at the level cap. Returns how many joined.
func InviteFriends(ctx context.Context, database db.Database, identity gme.UserIdentity, memberIDs []string) (int32, error) {
	guild, ok, err := LoadGuild(ctx, database, identity)
	if err != nil {
		return 0, err
	}
	if !ok {
		logInfo("Guilds: " + identity.UserID + " has no guild to invite into")
		return 0, nil
	}

	cap := GuildMaxMembers(GuildLevelFor(guild.Experience))
	held := guild.MembersCount

	// Only people from the list: the list of recommended ones is drawn from it.
	roster, err := gme.LoadFriendRoster(ctx, database, identity, false)
	if err != nil {
		return 0, err
	}
	today := gme.UtcDateToday()

	joined := int32(0)
	for _, id := range memberIDs {
		if held >= cap {
			logInfo("Guilds: guild " + itoa(guild.GuildID) + " is full at " + itoa(held) +
				"/" + itoa(cap) + "; " + id + " not invited")
			break
		}

		i := slices.IndexFunc(roster, func(r gme.FriendRow) bool { return r.FriendID == id })
		if i < 0 {
			logWarn("Guilds: " + id + " is not on " + identity.UserID + "'s roster; invite ignored")
			continue
		}
		mate := &roster[i]

		// The cap is checked again by the INSERT itself: a request accepted since the
		// count above must not overflow the guild.
		result, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO user_guild_members (guild_id, member_id, joined_day, member_type)"+
				" SELECT $1, $2, $3, $4"+
				" WHERE (SELECT COUNT(*) FROM user_guild_members WHERE guild_id = $1) < $5;",
			guild.GuildID, id, today, KGuildRankMember, cap)
		if err != nil {
			return 0, err
		}
		if result.AffectedRows() > 0 {
			joined++
			held++
			logInfo("Guilds: " + mate.HandleName + " joined guild " + itoa(guild.GuildID))
		}
	}
	return joined, nil
}

// GuildInfoBlock is guildInfoBlock(row, masterName), the IkdSufj5 block (a singleton on
// the client side: a full row or nothing).
func GuildInfoBlock(row GuildRow, masterName string) packets.GuildInfo {
	level := GuildLevelFor(row.Experience)

	var info packets.GuildInfo
	info.ID = packets.I32Str(row.GuildID)
	info.Name = row.Name
	info.Description = row.Description
	info.GuildArtID = packets.I32Str(row.GuildArtID)
	info.Level = packets.I32Str(level)
	// P_RANK: the ranking place; 1 as long as the server has only one guild.
	info.Rank = 1
	info.PrestigePoint = packets.I32Str(row.PrestigePoint)
	info.MembersCount = packets.I32Str(row.MembersCount)
	info.MasterName = masterName
	info.Experience = packets.I32Str(row.Experience)
	// The numerator of the bar: the experience gained WITHIN the level, from its floor.
	floorExp := int32(0)
	for _, band := range theCache().GuildInfoMst() {
		if int32(band.Level) == level {
			floorExp = int32(band.NeedExp)
			break
		}
	}
	info.ExperienceObtained = packets.I32Str(row.Experience - floorExp)
	info.BoardFlag = false
	info.CreateDate = row.CreatedDay
	return info
}

// GuildRoster is guildRoster(database, identity), the members of the player's guild as
// the Hall draws them; empty without a guild. THE HALL NEEDS THESE ROWS: touching a member
// of an empty list crashes the client.
func GuildRoster(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.GuildMemberInfo, error) {
	guild, ok, err := LoadGuild(ctx, database, identity)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []packets.GuildMemberInfo{}, nil
	}
	return GuildRosterOf(ctx, database, guild)
}

// GuildRosterOf is guildRosterOf(database, guild), the members of a guild, whoever is
// looking. Real members come from their own account; NPC members, from the friend list of
// the owner they were invited from.
func GuildRosterOf(ctx context.Context, database db.Database, guild GuildRow) ([]packets.GuildMemberInfo, error) {
	var out []packets.GuildMemberInfo

	owner := gme.UserIdentity{GumiUserID: "", UserID: guild.OwnerUserID}
	peak, err := gme.GetPlayerPeak(ctx, database, owner)
	if err != nil {
		return nil, err
	}
	roster, err := gme.LoadFriendRoster(ctx, database, owner, false)
	if err != nil {
		return nil, err
	}
	now := gme.UnixNow()

	rows, err := database.Exec(ctx,
		"SELECT m.member_id, m.member_type, i.username, i.level, i.guild_tokens,"+
			" COALESCE(i.friend_id, '') AS fid, COALESCE(g.last_login_at, 0) AS lla,"+
			" (i.id IS NOT NULL) AS real_player"+
			" FROM user_guild_members m"+
			" LEFT JOIN user_info i ON i.id = m.member_id"+
			" LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id"+
			" WHERE m.guild_id = $1 ORDER BY m.joined_day, m.member_id;",
		guild.GuildID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		memberID := row.String("member_id")

		var info packets.GuildMemberInfo
		info.GuildID = packets.I32Str(guild.GuildID)
		info.UserID = memberID
		info.MemberType = packets.I32Str(ShownRank(guild, memberID, row.Int32("member_type")))
		info.LastOnline = packets.I64Str(now)
		info.ActiveGuildDeck = 1

		if row.Int32("real_player") != 0 {
			// A real account: its name, its level and its leader, the card from the social
			// list.
			info.HandleName = row.String("username")
			info.TeamLv = packets.I32Str(row.Int32("level"))
			info.Tokens = packets.I32Str(row.Int32("guild_tokens"))
			info.FriendID = row.String("fid")
			if lla := row.Int64("lla"); lla > 0 {
				info.LastOnline = packets.I64Str(lla)
			}

			// EVERY CARD NEEDS A UNIT: an empty card crashes the Hall.
			card, ok, err := gme.LoadPlayerCard(ctx, database, memberID)
			if err != nil {
				return nil, err
			}
			if ok {
				info.UnitID = packets.I32Str(card.UnitID)
				info.UnitLv = packets.I32Str(card.UnitLv)
				info.BaseHp = packets.I32Str(card.BaseHp)
				info.BaseAtk = packets.I32Str(card.BaseAtk)
				info.BaseDef = packets.I32Str(card.BaseDef)
				info.BaseHeal = packets.I32Str(card.BaseRec)
				info.ExtHp = packets.I32Str(card.ExtHp)
				info.ExtAtk = packets.I32Str(card.ExtAtk)
				info.ExtDef = packets.I32Str(card.ExtDef)
				info.ExtHeal = packets.I32Str(card.ExtRec)
				info.SkillID = packets.I32Str(card.BbID)
				info.SkillLv = packets.I32Str(card.BbLvl)
				info.ExtraSkillID = packets.I32Str(card.SbbID)
				info.ExtraSkillLv = packets.I32Str(card.SbbLvl)
				info.EquipitemID = packets.I32Str(card.Sphere1)
				info.EquipitemId2 = packets.I32Str(card.Sphere2)
			}
			// The growth type is not an artwork variant: the base image.
			info.UnitImgType = 1
			out = append(out, info)
			continue
		}

		i := slices.IndexFunc(roster, func(r gme.FriendRow) bool { return r.FriendID == memberID })
		if i < 0 {
			// Removed from friends since: a NAMED row anyway, so that the Hall has as many
			// rows as members_count.
			info.HandleName = memberID
			info.TeamLv = 999
			out = append(out, info)
			continue
		}
		mate := roster[i]

		unit := gme.FriendUnitFor(mate, peak)
		info.HandleName = mate.HandleName
		info.TeamLv = 999
		info.FriendID = mate.FriendID
		if mate.IsDev != 0 {
			info.FriendMessage = "decompfrontier"
		} else {
			info.FriendMessage = "GG WP"
		}
		info.UnitID = packets.I32Str(unit.UnitID)
		info.UnitLv = packets.I32Str(unit.Level)
		info.UnitImgType = 1 // the base image, whatever the growth type
		info.BaseHp = packets.I32Str(unit.BaseHp)
		info.BaseAtk = packets.I32Str(unit.BaseAtk)
		info.BaseDef = packets.I32Str(unit.BaseDef)
		info.BaseHeal = packets.I32Str(unit.BaseRec)
		info.SkillID = packets.I32Str(unit.BbID)
		info.SkillLv = packets.I32Str(unit.BbLvl)
		info.ExtraSkillID = packets.I32Str(unit.SbbID)
		info.ExtraSkillLv = packets.I32Str(unit.SbbLvl)
		info.EquipitemID = packets.I32Str(mate.Sphere1)
		if unit.Rarity >= gme.KSecondSphereRarity {
			info.EquipitemId2 = packets.I32Str(mate.Sphere2)
		} else {
			info.EquipitemId2 = 0
		}
		out = append(out, info)
	}
	return out, nil
}

// UpdateGuildMember is updateGuildMember(database, identity, memberId, memberType), a
// GuildMemberUpdate node: it changes a member's rank, dismisses them, or (with one's own id
// and 0) leaves the guild. Chosen rules: the Guild Master manages everyone, a Vice manages
// the Officers and the Members, nobody else manages anyone; a single Vice.
func UpdateGuildMember(ctx context.Context, database db.Database, identity gme.UserIdentity, memberID string, memberType int32) (GuildMemberChange, error) {
	guild, ok, err := GuildOfUser(ctx, database, identity.UserID)
	if err != nil {
		return 0, err
	}
	if !ok {
		logWarn("Guilds: " + identity.UserID + " is in no guild; member update ignored")
		return GuildMemberChangeRefused, nil
	}

	if memberID == identity.UserID {
		if memberType != KGuildRankRemoved {
			logWarn("Guilds: " + identity.UserID + " asked to change their own rank to " +
				itoa(memberType) + "; refused")
			return GuildMemberChangeRefused, nil
		}
		outcome, err := LeaveGuild(ctx, database, identity.UserID)
		if err != nil {
			return 0, err
		}
		switch outcome {
		case GuildLeaveLeft, GuildLeaveHandedOver:
			return GuildMemberChangeLeft, nil
		case GuildLeaveDissolved:
			return GuildMemberChangeDissolved, nil
		case GuildLeaveNotMember:
			return GuildMemberChangeRefused, nil
		}
		return GuildMemberChangeRefused, nil
	}

	mine, err := RankIn(ctx, database, guild, identity.UserID)
	if err != nil {
		return 0, err
	}
	theirs, err := RankIn(ctx, database, guild, memberID)
	if err != nil {
		return 0, err
	}
	if theirs == 0 {
		logWarn("Guilds: " + memberID + " is not in guild " + itoa(guild.GuildID) + "; update ignored")
		return GuildMemberChangeRefused, nil
	}
	manages := mine == KGuildRankMaster || (mine == KGuildRankVice && theirs >= KGuildRankOfficer)
	if !manages {
		logWarn("Guilds: " + identity.UserID + " (rank " + itoa(mine) + ") may not manage " +
			memberID + " (rank " + itoa(theirs) + ") in guild " + itoa(guild.GuildID))
		return GuildMemberChangeRefused, nil
	}

	if memberType == KGuildRankRemoved {
		if _, err := database.Exec(ctx,
			"DELETE FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;",
			guild.GuildID, memberID); err != nil {
			return 0, err
		}
		logInfo("Guilds: " + identity.UserID + " dismissed " + memberID + " from guild " + itoa(guild.GuildID))
		return GuildMemberChangeDismissed, nil
	}

	if memberType == KGuildRankMaster {
		return handOver(ctx, database, identity, guild, mine, memberID)
	}

	// A Vice gives only Officer and Member.
	lowest := KGuildRankOfficer
	if mine == KGuildRankMaster {
		lowest = KGuildRankVice
	}
	if memberType < lowest || memberType > KGuildRankMember {
		logWarn("Guilds: rank " + itoa(memberType) + " for " + memberID +
			" refused for a rank-" + itoa(mine) + " member")
		return GuildMemberChangeRefused, nil
	}

	// Only one Vice Guild Master at a time.
	if memberType == KGuildRankVice {
		vice, err := database.Exec(ctx,
			"SELECT 1 FROM user_guild_members WHERE guild_id = $1 AND member_type = $2"+
				" AND member_id != $3 AND member_id != $4;",
			guild.GuildID, KGuildRankVice, memberID, guild.OwnerUserID)
		if err != nil {
			return 0, err
		}
		if !vice.Empty() {
			logWarn("Guilds: guild " + itoa(guild.GuildID) + " already has a Vice; " + memberID + " not promoted")
			return GuildMemberChangeRefused, nil
		}
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_guild_members SET member_type = $1 WHERE guild_id = $2 AND member_id = $3;",
		memberType, guild.GuildID, memberID); err != nil {
		return 0, err
	}
	logInfo("Guilds: " + memberID + " is now rank " + itoa(memberType) + " in guild " + itoa(guild.GuildID))
	return GuildMemberChangeRankSet, nil
}

// handOver is the "rank 1" branch of updateGuildMember. Only the Guild Master hands over,
// and only to a real player; the former one becomes Vice (Officer if there is already a
// Vice).
func handOver(ctx context.Context, database db.Database, identity gme.UserIdentity, guild GuildRow, mine int32, memberID string) (GuildMemberChange, error) {
	refused := mine != KGuildRankMaster
	if !refused {
		real, err := gme.IsRealPlayer(ctx, database, memberID)
		if err != nil {
			return 0, err
		}
		refused = !real
	}
	if refused {
		logWarn("Guilds: hand-over of guild " + itoa(guild.GuildID) + " to " + memberID + " refused")
		return GuildMemberChangeRefused, nil
	}

	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return 0, err
	}
	defer tx.Release()
	// Checked again in the transaction: the target may have left, or the player handed over.
	moved, err := tx.Exec(ctx,
		"UPDATE user_guilds SET owner_user_id = $1 WHERE guild_id = $2 AND owner_user_id = $3"+
			" AND EXISTS (SELECT 1 FROM user_guild_members WHERE guild_id = $2 AND member_id = $1);",
		memberID, guild.GuildID, identity.UserID)
	if err != nil {
		return 0, err
	}
	if moved.AffectedRows() == 0 {
		_ = tx.Rollback()
		logWarn("Guilds: hand-over of guild " + itoa(guild.GuildID) + " to " + memberID +
			" refused (no longer a member, or no longer the caller's guild)")
		return GuildMemberChangeRefused, nil
	}
	if err := DropComputerRunMembers(ctx, tx, guild.GuildID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE user_guild_members SET member_type = $1 WHERE guild_id = $2 AND member_id = $3;",
		KGuildRankMaster, guild.GuildID, memberID); err != nil {
		return 0, err
	}
	// The former master becomes Vice, or Officer when a Vice is already there.
	otherVice, err := tx.Exec(ctx,
		"SELECT 1 FROM user_guild_members WHERE guild_id = $1 AND member_type = $2"+
			" AND member_id != $3 AND member_id != $4;",
		guild.GuildID, KGuildRankVice, memberID, identity.UserID)
	if err != nil {
		return 0, err
	}
	stepDown := KGuildRankOfficer
	if otherVice.Empty() {
		stepDown = KGuildRankVice
	}
	if _, err := tx.Exec(ctx,
		"UPDATE user_guild_members SET member_type = $1 WHERE guild_id = $2 AND member_id = $3;",
		stepDown, guild.GuildID, identity.UserID); err != nil {
		return 0, err
	}
	if !gme.CommitTransaction(tx) {
		return GuildMemberChangeRefused, nil
	}
	logInfo("Guilds: " + identity.UserID + " handed guild " + itoa(guild.GuildID) + " to " + memberID)
	return GuildMemberChangeHandedOver, nil
}

// profileFromSocialCard is profileFromSocialCard(card), the social list card copied for
// the Hall profile. Both classes share 43 keys; the guild id changes key (sD73jd20 here,
// mgNdrCEe on FriendInfo).
func profileFromSocialCard(card packets.FriendInfo) packets.GuildRecommendFriendInfo {
	var out packets.GuildRecommendFriendInfo
	out.UserID = card.UserID
	out.HandleName = card.HandleName
	out.TeamLv = card.TeamLv
	out.FriendType = card.FriendType
	out.LastLoginDate = card.LastLoginDate
	out.UnitID = card.UnitID
	out.UnitLv = card.UnitLv
	out.BaseHp = card.BaseHp
	out.BaseAtk = card.BaseAtk
	out.BaseDef = card.BaseDef
	out.BaseHeal = card.BaseHeal
	out.AddHp = card.AddHp
	out.ExtHp = card.ExtHp
	out.AddAtk = card.AddAtk
	out.ExtAtk = card.ExtAtk
	out.AddDef = card.AddDef
	out.ExtDef = card.ExtDef
	out.AddHeal = card.AddHeal
	out.ExtHeal = card.ExtHeal
	out.TodayYale = card.TodayYale
	out.WantGift = gme.PadWantGift(card.WantGift)
	out.Favorite = card.Favorite
	out.EquipitemID = card.EquipitemID
	out.EquipitemId2 = card.EquipitemId2
	out.FriendID = card.FriendID
	out.FriendMessage = card.FriendMessage
	out.FriendMessageChangeTime = card.FriendMessageChangeTime
	out.ArenaRankID = card.ArenaRankID
	out.RankingPoint = card.RankingPoint
	out.UnitTypeID = card.UnitTypeID
	out.SkillID = card.SkillID
	out.SkillLv = card.SkillLv
	out.ExtraSkillID = card.ExtraSkillID
	out.ExtraSkillLv = card.ExtraSkillLv
	out.ReqTime = card.ReqTime
	out.ElapsedAgreeTime = card.ElapsedAgreeTime
	out.FriendRc = card.Unk7x3pPB2C
	out.FriendHr = card.UnkSv80kL5r
	out.ExtraPassiveSkillID = card.ExtraPassiveSkillID
	out.ExtraPassiveSkillId2 = card.ExtraPassiveSkillId2
	// The base image, as on every guild card.
	out.UnitImgType = 1
	out.GuildID = 0 // simulated friends have no guild before being invited
	out.DeckNo = card.DeckNo
	out.Priority = card.Priority
	return out
}

// InvitableFriends is invitableFriends(database, identity), the friends the player can
// still invite: the whole GuildRecomendedMember response. TWO LISTS, ONE LOOP: the card
// (fRaBu6et) and the profile it opens (8lAroepR) cannot diverge.
func InvitableFriends(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.GuildRecomendedMemberResp, error) {
	var out packets.GuildRecomendedMemberResp

	guild, ok, err := LoadGuild(ctx, database, identity)
	if err != nil {
		return out, err
	}
	var already []string
	if ok {
		rows, err := database.Exec(ctx,
			"SELECT member_id FROM user_guild_members WHERE guild_id = $1;", guild.GuildID)
		if err != nil {
			return out, err
		}
		for _, row := range rows.Rows() {
			already = append(already, row.String("member_id"))
		}
	}

	peak, err := gme.GetPlayerPeak(ctx, database, identity)
	if err != nil {
		return out, err
	}
	roster, err := gme.LoadFriendRoster(ctx, database, identity, false)
	if err != nil {
		return out, err
	}
	now := gme.UnixNow()

	// socialList already leaves out those with no drawable unit.
	for _, card := range gme.SocialList(roster, peak) {
		if slices.Contains(already, card.UserID) {
			continue
		}
		var info packets.GuildRecomendedMemberInfo
		info.UserID = card.UserID
		info.UserName = card.HandleName
		info.UserLevel = card.TeamLv // the 999 of the helper choice
		info.FriendUnitID = card.UnitID
		info.FriendUnitLevel = card.UnitLv
		info.FriendImageType = 1 // the base image
		info.LastOnlineTime = packets.I64Str(now)
		out.Members = append(out.Members, info)
		out.Friends = append(out.Friends, profileFromSocialCard(card))
	}
	return out, nil
}

// String returns the C++ name of an outcome (logs).
func (c GuildMemberChange) String() string {
	names := [...]string{"RankSet", "Dismissed", "Dissolved", "Left", "HandedOver", "Refused"}
	if int(c) >= 0 && int(c) < len(names) {
		return names[c]
	}
	return fmt.Sprintf("GuildMemberChange(%d)", int(c))
}
