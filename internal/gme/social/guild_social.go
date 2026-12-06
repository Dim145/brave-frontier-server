package social

// Port of gme/common/GuildSocial.hpp and GuildSocial.cpp: guilds between REAL players:
// search, requests, invitations, who manages whom, settings and board.
//
// ONE GUILD PER PLAYER: every path that puts a real player into a guild goes through a
// transaction that first checks they have none. NPC friends are exempt: their ids are slots
// in an owner's list.
//
// CHOSEN RULES (those of the official server are not known):
//   - Guild Master, Vice and Officers recruit: they invite and decide on requests;
//   - requests and invitations wait: the other side decides;
//   - the Guild Master manages everyone, a Vice manages the Officers and the Members;
//   - a single Vice; making someone Guild Master hands over;
//   - a Guild Master who leaves hands over to the highest-ranked and longest-standing real
//     member; without one, the guild is dissolved. Their NPC friends leave with them.

import (
	"context"
	"fmt"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// user_guild_requests.kind
const (
	KGuildRequestApply  int32 = 1 // kGuildRequestApply
	KGuildRequestInvite int32 = 2 // kGuildRequestInvite
)

// Limits chosen by the server.
const (
	KMaxOpenApplications      int32 = 10             // kMaxOpenApplications: open requests of a player
	KMaxOpenGuildInvites      int32 = 30             // kMaxOpenGuildInvites: open invitations of a guild
	KGuildRequestExpirySec    int64 = 14 * 24 * 3600 // kGuildRequestExpirySec
	KGuildSearchLimit         int32 = 30             // kGuildSearchLimit: guilds of a search
	KGuildNameMaxBytes              = 48             // kGuildNameMaxBytes
	KGuildDescriptionMaxBytes       = 400            // kGuildDescriptionMaxBytes
	KGuildBoardKeep           int32 = 100            // kGuildBoardKeep: posts kept per guild
	KGuildBoardPostMaxBytes         = 400            // kGuildBoardPostMaxBytes
)

// GuildRequestRow is GuildRequestRow, an open request or invitation.
type GuildRequestRow struct {
	RequestID  int32  // request_id
	GuildID    int32  // guild_id
	UserID     string // user_id: the applicant, or the invited player
	Kind       int32  // kind
	FromUserID string // from_user_id: the one who invites (invitations only)
	CreatedAt  int64  // created_at
}

// GuildBoardPost is GuildBoardPost, a post on the board.
type GuildBoardPost struct {
	PostID     int32  // post_id
	UserID     string // user_id
	HandleName string // handle_name
	Message    string // message
	CreatedAt  int64  // created_at
}

// GuildApplyOutcome is enum class GuildApplyOutcome.
type GuildApplyOutcome int

const (
	GuildApplyApplied GuildApplyOutcome = iota
	GuildApplyAlreadyApplied
	GuildApplyAlreadyMember
	GuildApplyInAnotherGuild
	GuildApplyNoSuchGuild
	GuildApplyGuildFull
	GuildApplyLimited
)

// GuildInviteOutcome is enum class GuildInviteOutcome.
type GuildInviteOutcome int

const (
	GuildInviteInvited GuildInviteOutcome = iota
	GuildInviteAlreadyInvited
	GuildInviteAlreadyInGuild
	GuildInviteNotAllowed
	GuildInviteGuildFull
	GuildInviteNotFound
	GuildInviteLimited
)

// GuildRequestOutcome is enum class GuildRequestOutcome.
type GuildRequestOutcome int

const (
	GuildRequestJoined GuildRequestOutcome = iota
	GuildRequestDeclined
	GuildRequestNotFound
	GuildRequestNotAllowed
	GuildRequestGuildFull
	GuildRequestInAnotherGuild
)

// GuildLeaveOutcome is enum class GuildLeaveOutcome.
type GuildLeaveOutcome int

const (
	GuildLeaveLeft GuildLeaveOutcome = iota
	GuildLeaveHandedOver
	GuildLeaveDissolved
	GuildLeaveNotMember
)

// nowSec is nowSec() from GuildSocial.cpp, std::time(nullptr).
func nowSec() int64 { return gme.UnixNow() }

// kGuildSelect is kGuildSelect, the columns of every guild read, with the real member
// count.
const kGuildSelect = "SELECT g.guild_id, g.owner_user_id, g.name, g.description, g.guild_art_id," +
	" g.experience, g.prestige_point, g.created_day," +
	" (SELECT COUNT(*) FROM user_guild_members m WHERE m.guild_id = g.guild_id) AS members_count" +
	" FROM user_guilds g"

// guildFromRow is guildFromRow(r).
func guildFromRow(r db.Row) GuildRow {
	return GuildRow{
		GuildID:       r.Int32("guild_id"),
		OwnerUserID:   r.String("owner_user_id"),
		Name:          r.String("name"),
		Description:   r.String("description"),
		GuildArtID:    r.Int32("guild_art_id"),
		Experience:    r.Int32("experience"),
		PrestigePoint: r.Int32("prestige_point"),
		CreatedDay:    r.String("created_day"),
		MembersCount:  r.Int32("members_count"),
	}
}

// requestFromRow is requestFromRow(r).
func requestFromRow(r db.Row) GuildRequestRow {
	return GuildRequestRow{
		RequestID:  r.Int32("request_id"),
		GuildID:    r.Int32("guild_id"),
		UserID:     r.String("user_id"),
		Kind:       r.Int32("kind"),
		FromUserID: r.String("from_user_id"),
		CreatedAt:  r.Int64("created_at"),
	}
}

// hasRoom is hasRoom(guild): the guild can still take a member.
func hasRoom(guild GuildRow) bool {
	return guild.MembersCount < GuildMaxMembers(GuildLevelFor(guild.Experience))
}

// recruits is recruits(rank): Guild Master, Vice and Officers recruit (the client enables
// the Invite button for ranks 1 to 3).
func recruits(rank int32) bool {
	return rank >= KGuildRankMaster && rank <= KGuildRankOfficer
}

// successorOf is successorOf(database, guild), the real member who takes over the guild
// when the Guild Master leaves: the highest rank, then the longest-standing.
func successorOf(ctx context.Context, database db.Database, guild GuildRow) (string, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT m.member_id FROM user_guild_members m JOIN user_info i ON i.id = m.member_id"+
			" WHERE m.guild_id = $1 AND m.member_id != $2"+
			" ORDER BY m.member_type ASC, m.joined_day ASC, m.member_id ASC LIMIT 1;",
		guild.GuildID, guild.OwnerUserID)
	if err != nil {
		return "", false, err
	}
	if rows.Empty() {
		return "", false, nil
	}
	return rows.At(0).String("member_id"), true, nil
}

// dissolve is dissolve(database, guildId).
func dissolve(ctx context.Context, database db.Database, guildID int32) error {
	for _, sql := range []string{
		"DELETE FROM user_guild_members WHERE guild_id = $1;",
		"DELETE FROM user_guild_requests WHERE guild_id = $1;",
		"DELETE FROM user_guild_board WHERE guild_id = $1;",
		"DELETE FROM user_guilds WHERE guild_id = $1;",
	} {
		if _, err := database.Exec(ctx, sql, guildID); err != nil {
			return err
		}
	}
	return nil
}

// trimmed is trimmed(text), without the "\t\r\n" blanks at both ends.
func trimmed(text string) string {
	isBlank := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
	first := 0
	for first < len(text) && isBlank(text[first]) {
		first++
	}
	if first == len(text) {
		return ""
	}
	last := len(text) - 1
	for isBlank(text[last]) {
		last--
	}
	return text[first : last+1]
}

// clipUtf8 is clipUtf8(text, limit), cut to at most limit bytes without splitting a UTF-8
// sequence.
func clipUtf8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	end := limit
	for end > 0 && text[end]&0xC0 == 0x80 {
		end--
	}
	return text[:end]
}

// DropComputerRunMembers is dropComputerRunMembers(database, guildId); it removes the NPC
// members of a guild: they come from the OWNER's list and leave with them when the guild
// changes hands.
func DropComputerRunMembers(ctx context.Context, database db.Database, guildID int32) error {
	dropped, err := database.Exec(ctx,
		"DELETE FROM user_guild_members WHERE guild_id = $1"+
			" AND member_id NOT IN (SELECT id FROM user_info);", guildID)
	if err != nil {
		return err
	}
	if n := dropped.AffectedRows(); n > 0 {
		logInfo("Guilds: " + itoa(n) + " computer-run member(s) left guild " + itoa(guildID) +
			" with its old Guild Master")
	}
	return nil
}

// CleanGuildText is cleanGuildText(text, limit), without blanks at the ends, cut to limit
// bytes without splitting a UTF-8 character.
func CleanGuildText(text string, limit int) string {
	return clipUtf8(trimmed(text), limit)
}

// CleanGuildArtID is cleanGuildArtId(artId), an emblem the server keeps: 1 to 999,
// otherwise the default emblem.
func CleanGuildArtID(artID int32) int32 {
	if artID >= 1 && artID < 1000 {
		return artID
	}
	return KDefaultGuildArtID
}

// ShownRank is shownRank(guild, memberId, stored), the SHOWN rank: the owner is always 1,
// the others 2 to 4.
func ShownRank(guild GuildRow, memberID string, stored int32) int32 {
	if memberID == guild.OwnerUserID {
		return KGuildRankMaster
	}
	if stored >= KGuildRankVice && stored <= KGuildRankMember {
		return stored
	}
	return KGuildRankMember
}

// masterName is the name of the Guild Master (SELECT username), "" without an account.
func masterName(ctx context.Context, database db.Database, guild GuildRow) (string, error) {
	master, err := database.Exec(ctx,
		"SELECT username FROM user_info WHERE id = $1;", guild.OwnerUserID)
	if err != nil {
		return "", err
	}
	if master.Empty() {
		return "", nil
	}
	return master.At(0).String("username"), nil
}

// GuildInfoFor is guildInfoFor(database, guild, viewerId, withMaxMembers = false), the
// GuildInfo block as a player sees it: the name of the real Guild Master, the ranking place
// (P_RANK) and, for a member, the unread board badge. withMaxMembers adds Nt38aDqi
// (GuildMemberGuildInfo only).
func GuildInfoFor(ctx context.Context, database db.Database, guild GuildRow, viewerID string, withMaxMembers bool) (packets.GuildInfo, error) {
	name, err := masterName(ctx, database, guild)
	if err != nil {
		return packets.GuildInfo{}, err
	}
	info := GuildInfoBlock(guild, name)
	place, err := GuildLeaderboardPlace(ctx, database, guild.GuildID)
	if err != nil {
		return packets.GuildInfo{}, err
	}
	info.Rank = packets.I32Str(place)
	if viewerID != "" {
		rank, err := RankIn(ctx, database, guild, viewerID)
		if err != nil {
			return packets.GuildInfo{}, err
		}
		if rank != 0 {
			unread, err := GuildBoardUnread(ctx, database, guild.GuildID, viewerID)
			if err != nil {
				return packets.GuildInfo{}, err
			}
			info.BoardFlag = packets.BoolInt(unread)
		}
	}
	if withMaxMembers {
		info.MaxMembers = packets.Ptr(packets.I32Str(GuildMaxMembers(GuildLevelFor(guild.Experience))))
	}
	return info, nil
}

// GuildInfoList is guildInfoList(database, guilds), the GuildInfo blocks of a list of
// guilds (search, recommended): without the board badge.
func GuildInfoList(ctx context.Context, database db.Database, guilds []GuildRow) ([]packets.GuildInfo, error) {
	var out []packets.GuildInfo
	if len(guilds) == 0 {
		return out, nil
	}
	board, err := GuildLeaderboard(ctx, database)
	if err != nil {
		return nil, err
	}
	for _, guild := range guilds {
		name, err := masterName(ctx, database, guild)
		if err != nil {
			return nil, err
		}
		info := GuildInfoBlock(guild, name)
		info.Rank = 0
		for i := range board {
			if board[i].GuildID == guild.GuildID {
				info.Rank = packets.I32Str(int32(i + 1))
				break
			}
		}
		out = append(out, info)
	}
	return out, nil
}

// LoadGuildByID is loadGuildById(database, guildId), the guild with this id, with its real
// member count.
func LoadGuildByID(ctx context.Context, database db.Database, guildID int32) (GuildRow, bool, error) {
	rows, err := database.Exec(ctx, kGuildSelect+" WHERE g.guild_id = $1;", guildID)
	if err != nil {
		return GuildRow{}, false, err
	}
	if rows.Empty() {
		return GuildRow{}, false, nil
	}
	return guildFromRow(rows.At(0)), true, nil
}

// GuildOfUser is guildOfUser(database, userId), a player's guild, by their user_id.
func GuildOfUser(ctx context.Context, database db.Database, userID string) (GuildRow, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT guild_id FROM user_guild_members WHERE member_id = $1 ORDER BY joined_day LIMIT 1;",
		userID)
	if err != nil {
		return GuildRow{}, false, err
	}
	if rows.Empty() {
		return GuildRow{}, false, nil
	}
	return LoadGuildByID(ctx, database, rows.At(0).Int32("guild_id"))
}

// RankIn is rankIn(database, guild, userId), the shown rank of a member, 0 if they are not
// in this guild.
func RankIn(ctx context.Context, database db.Database, guild GuildRow, userID string) (int32, error) {
	rows, err := database.Exec(ctx,
		"SELECT member_type FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;",
		guild.GuildID, userID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}
	return ShownRank(guild, userID, rows.At(0).Int32("member_type")), nil
}

// SearchGuilds is searchGuilds(database, viewerId, text), the guilds of a search. Digits
// designate an exact id or a name; other text, a name, case-insensitive. Empty text gives
// the recommended ones: guilds with room, the most populated first. The player's own guild
// is left out.
func SearchGuilds(ctx context.Context, database db.Database, viewerID, text string) ([]GuildRow, error) {
	// Longer than a guild name can be: this is not a search.
	query := clipUtf8(trimmed(text), KGuildNameMaxBytes)
	own, ok, err := GuildOfUser(ctx, database, viewerID)
	if err != nil {
		return nil, err
	}
	ownID := int32(0)
	if ok {
		ownID = own.GuildID
	}

	var out []GuildRow
	if query == "" {
		rows, err := database.Exec(ctx,
			kGuildSelect+" WHERE g.guild_id != $1"+
				" ORDER BY members_count DESC, g.guild_id DESC LIMIT 200;", ownID)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Rows() {
			row := guildFromRow(r)
			if !hasRoom(row) {
				continue
			}
			out = append(out, row)
			if int32(len(out)) >= KGuildSearchLimit {
				break
			}
		}
		return out, nil
	}

	// instr(lower(...)) rather than LIKE: % and _ stay plain characters. A run of digits can
	// also be an id.
	digits := len(query) <= 9
	for i := 0; digits && i < len(query); i++ {
		digits = util.IsDigit(query[i])
	}
	asID := int32(-1)
	if digits {
		v, err := util.Stoi(query)
		if err != nil {
			return nil, err
		}
		asID = v
	}
	rows, err := database.Exec(ctx,
		kGuildSelect+" WHERE g.guild_id = $1 OR instr(lower(g.name), lower($2)) > 0"+
			" ORDER BY (g.guild_id = $1) DESC, members_count DESC, g.guild_id DESC LIMIT $3;",
		asID, query, KGuildSearchLimit)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		out = append(out, guildFromRow(r))
	}
	return out, nil
}

// purgeExpiredRequests is the query that removes expired requests.
func purgeExpiredRequests(ctx context.Context, database db.Database) error {
	_, err := database.Exec(ctx, "DELETE FROM user_guild_requests WHERE created_at < $1;",
		nowSec()-KGuildRequestExpirySec)
	return err
}

// ApplyToGuild is applyToGuild(database, applicantId, guildId); it asks to join a guild; a
// recruiting member (rank 1 to 3) decides.
func ApplyToGuild(ctx context.Context, database db.Database, applicantID string, guildID int32) (GuildApplyOutcome, error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return 0, err
	}
	defer tx.Release()

	current, in, err := GuildOfUser(ctx, tx, applicantID)
	if err != nil {
		return 0, err
	}
	if in {
		_ = tx.Rollback()
		if current.GuildID == guildID {
			return GuildApplyAlreadyMember, nil
		}
		return GuildApplyInAnotherGuild, nil
	}
	guild, ok, err := LoadGuildByID(ctx, tx, guildID)
	if err != nil {
		return 0, err
	}
	if !ok {
		_ = tx.Rollback()
		return GuildApplyNoSuchGuild, nil
	}
	if !hasRoom(guild) {
		_ = tx.Rollback()
		return GuildApplyGuildFull, nil
	}
	if err := purgeExpiredRequests(ctx, tx); err != nil {
		return 0, err
	}
	open, err := tx.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_guild_requests WHERE user_id = $1 AND kind = $2;",
		applicantID, KGuildRequestApply)
	if err != nil {
		return 0, err
	}
	if open.At(0).Int32("n") >= KMaxOpenApplications {
		_ = tx.Rollback()
		return GuildApplyLimited, nil
	}
	inserted, err := tx.Exec(ctx,
		"INSERT OR IGNORE INTO user_guild_requests (guild_id, user_id, kind, from_user_id, created_at)"+
			" VALUES ($1, $2, $3, '', $4);",
		guildID, applicantID, KGuildRequestApply, nowSec())
	if err != nil {
		return 0, err
	}
	if inserted.AffectedRows() == 0 {
		_ = tx.Rollback()
		return GuildApplyAlreadyApplied, nil
	}
	if !gme.CommitTransaction(tx) {
		return GuildApplyLimited, nil
	}
	logInfo("Guilds: " + applicantID + " applied to guild " + itoa(guildID))
	return GuildApplyApplied, nil
}

// InviteToGuild is inviteToGuild(database, inviterId, guildId, inviteeId); it invites a
// real player into the inviter's guild; the invitee decides.
func InviteToGuild(ctx context.Context, database db.Database, inviterID string, guildID int32, inviteeID string) (GuildInviteOutcome, error) {
	if inviteeID == "" || inviteeID == inviterID {
		return GuildInviteNotFound, nil
	}

	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return 0, err
	}
	defer tx.Release()

	guild, ok, err := GuildOfUser(ctx, tx, inviterID)
	if err != nil {
		return 0, err
	}
	allowed := ok && guild.GuildID == guildID
	if allowed {
		rank, err := RankIn(ctx, tx, guild, inviterID)
		if err != nil {
			return 0, err
		}
		allowed = recruits(rank)
	}
	if !allowed {
		_ = tx.Rollback()
		return GuildInviteNotAllowed, nil
	}
	real, err := gme.IsRealPlayer(ctx, tx, inviteeID)
	if err != nil {
		return 0, err
	}
	if !real {
		_ = tx.Rollback()
		return GuildInviteNotFound, nil
	}
	if _, in, err := GuildOfUser(ctx, tx, inviteeID); err != nil {
		return 0, err
	} else if in {
		_ = tx.Rollback()
		return GuildInviteAlreadyInGuild, nil
	}
	if !hasRoom(guild) {
		_ = tx.Rollback()
		return GuildInviteGuildFull, nil
	}
	if err := purgeExpiredRequests(ctx, tx); err != nil {
		return 0, err
	}
	open, err := tx.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_guild_requests WHERE guild_id = $1 AND kind = $2;",
		guildID, KGuildRequestInvite)
	if err != nil {
		return 0, err
	}
	if open.At(0).Int32("n") >= KMaxOpenGuildInvites {
		_ = tx.Rollback()
		return GuildInviteLimited, nil
	}
	inserted, err := tx.Exec(ctx,
		"INSERT OR IGNORE INTO user_guild_requests (guild_id, user_id, kind, from_user_id, created_at)"+
			" VALUES ($1, $2, $3, $4, $5);",
		guildID, inviteeID, KGuildRequestInvite, inviterID, nowSec())
	if err != nil {
		return 0, err
	}
	if inserted.AffectedRows() == 0 {
		_ = tx.Rollback()
		return GuildInviteAlreadyInvited, nil
	}
	if !gme.CommitTransaction(tx) {
		return GuildInviteLimited, nil
	}
	logInfo("Guilds: " + inviterID + " invited " + inviteeID + " to guild " + itoa(guildID))
	return GuildInviteInvited, nil
}

// ResolveGuildRequest is resolveGuildRequest(database, actorId, requestId, accept); it
// accepts or declines a request by its id. A REQUEST is decided by a recruiting member; an
// INVITATION by the invitee, or withdrawn by a recruiting member. Accepting checks that
// there is still room and that the player still has no guild, then removes all their other
// requests.
func ResolveGuildRequest(ctx context.Context, database db.Database, actorID string, requestID int32, accept bool) (GuildRequestOutcome, error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return 0, err
	}
	defer tx.Release()

	// Expired requests are purged lazily: the age is checked again here.
	rows, err := tx.Exec(ctx,
		"SELECT request_id, guild_id, user_id, kind, from_user_id, created_at"+
			" FROM user_guild_requests WHERE request_id = $1 AND created_at >= $2;",
		requestID, nowSec()-KGuildRequestExpirySec)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		_ = tx.Rollback()
		return GuildRequestNotFound, nil
	}
	request := requestFromRow(rows.At(0))
	guild, ok, err := LoadGuildByID(ctx, tx, request.GuildID)
	if err != nil {
		return 0, err
	}
	if !ok {
		if _, err := tx.Exec(ctx, "DELETE FROM user_guild_requests WHERE request_id = $1;", requestID); err != nil {
			return 0, err
		}
		gme.CommitTransaction(tx)
		return GuildRequestNotFound, nil
	}

	var allowed bool
	if request.Kind == KGuildRequestInvite {
		allowed = actorID == request.UserID
	} else {
		rank, err := RankIn(ctx, tx, guild, actorID)
		if err != nil {
			return 0, err
		}
		allowed = recruits(rank)
	}
	// A guild can also withdraw an invitation it sent (Cancel).
	withdrawsInvite := false
	if !accept && request.Kind == KGuildRequestInvite {
		rank, err := RankIn(ctx, tx, guild, actorID)
		if err != nil {
			return 0, err
		}
		withdrawsInvite = recruits(rank)
	}
	if !allowed && !withdrawsInvite {
		_ = tx.Rollback()
		logWarn("Guilds: " + actorID + " may not decide request " + itoa(requestID))
		return GuildRequestNotAllowed, nil
	}

	if !accept {
		if _, err := tx.Exec(ctx, "DELETE FROM user_guild_requests WHERE request_id = $1;", requestID); err != nil {
			return 0, err
		}
		if !gme.CommitTransaction(tx) {
			return GuildRequestNotFound, nil
		}
		logInfo("Guilds: " + actorID + " declined request " + itoa(requestID) +
			" (" + request.UserID + ", guild " + itoa(request.GuildID) + ")")
		return GuildRequestDeclined, nil
	}

	if _, in, err := GuildOfUser(ctx, tx, request.UserID); err != nil {
		return 0, err
	} else if in {
		// Joined another one in the meantime: this request is worth nothing now.
		if _, err := tx.Exec(ctx, "DELETE FROM user_guild_requests WHERE request_id = $1;", requestID); err != nil {
			return 0, err
		}
		gme.CommitTransaction(tx)
		return GuildRequestInAnotherGuild, nil
	}
	if !hasRoom(guild) {
		_ = tx.Rollback()
		return GuildRequestGuildFull, nil
	}

	if _, err := tx.Exec(ctx,
		"INSERT INTO user_guild_members (guild_id, member_id, joined_day, member_type)"+
			" VALUES ($1, $2, $3, $4);",
		guild.GuildID, request.UserID, gme.UtcDateToday(), KGuildRankMember); err != nil {
		return 0, err
	}
	// In a guild now: all their other requests are moot.
	if _, err := tx.Exec(ctx, "DELETE FROM user_guild_requests WHERE user_id = $1;", request.UserID); err != nil {
		return 0, err
	}
	if !gme.CommitTransaction(tx) {
		return GuildRequestNotFound, nil
	}
	logInfo("Guilds: " + request.UserID + " joined guild " + itoa(guild.GuildID) +
		" (request " + itoa(requestID) + " accepted by " + actorID + ")")
	return GuildRequestJoined, nil
}

// readRequests returns the rows of a user_guild_requests read.
func readRequests(rows db.Result) []GuildRequestRow {
	var out []GuildRequestRow
	for _, r := range rows.Rows() {
		out = append(out, requestFromRow(r))
	}
	return out
}

// PendingApplications is pendingApplications(database, guildId), the open requests to a
// guild, oldest first (expired ones removed beforehand).
func PendingApplications(ctx context.Context, database db.Database, guildID int32) ([]GuildRequestRow, error) {
	if err := purgeExpiredRequests(ctx, database); err != nil {
		return nil, err
	}
	rows, err := database.Exec(ctx,
		"SELECT request_id, guild_id, user_id, kind, from_user_id, created_at"+
			" FROM user_guild_requests WHERE guild_id = $1 AND kind = $2 ORDER BY request_id;",
		guildID, KGuildRequestApply)
	if err != nil {
		return nil, err
	}
	return readRequests(rows), nil
}

// PendingInvites is pendingInvites(database, userId), the open invitations to a player,
// most recent first.
func PendingInvites(ctx context.Context, database db.Database, userID string) ([]GuildRequestRow, error) {
	if err := purgeExpiredRequests(ctx, database); err != nil {
		return nil, err
	}
	rows, err := database.Exec(ctx,
		"SELECT request_id, guild_id, user_id, kind, from_user_id, created_at"+
			" FROM user_guild_requests WHERE user_id = $1 AND kind = $2 ORDER BY request_id DESC;",
		userID, KGuildRequestInvite)
	if err != nil {
		return nil, err
	}
	return readRequests(rows), nil
}

// PendingApplicationsBy is pendingApplicationsBy(database, userId), the guilds a player
// asked to join with no answer yet.
func PendingApplicationsBy(ctx context.Context, database db.Database, userID string) ([]GuildRequestRow, error) {
	rows, err := database.Exec(ctx,
		"SELECT request_id, guild_id, user_id, kind, from_user_id, created_at"+
			" FROM user_guild_requests WHERE user_id = $1 AND kind = $2 AND created_at >= $3"+
			" ORDER BY request_id DESC;",
		userID, KGuildRequestApply, nowSec()-KGuildRequestExpirySec)
	if err != nil {
		return nil, err
	}
	return readRequests(rows), nil
}

// DropOwnRequest is dropOwnRequest(database, userId, requestId); it withdraws one's own
// request, or declines a received invitation (the message box).
func DropOwnRequest(ctx context.Context, database db.Database, userID string, requestID int32) (bool, error) {
	removed, err := database.Exec(ctx,
		"DELETE FROM user_guild_requests WHERE request_id = $1 AND user_id = $2;", requestID, userID)
	if err != nil {
		return false, err
	}
	if removed.AffectedRows() > 0 {
		logInfo("Guilds: " + userID + " withdrew or declined request " + itoa(requestID))
	}
	return removed.AffectedRows() > 0, nil
}

// LeaveGuild is leaveGuild(database, userId); it leaves the guild. A Guild Master hands
// over or, as the last real member, dissolves the guild.
func LeaveGuild(ctx context.Context, database db.Database, userID string) (GuildLeaveOutcome, error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return 0, err
	}
	defer tx.Release()

	guild, ok, err := GuildOfUser(ctx, tx, userID)
	if err != nil {
		return 0, err
	}
	if !ok {
		_ = tx.Rollback()
		return GuildLeaveNotMember, nil
	}

	if guild.OwnerUserID != userID {
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;",
			guild.GuildID, userID); err != nil {
			return 0, err
		}
		if !gme.CommitTransaction(tx) {
			return GuildLeaveNotMember, nil
		}
		logInfo("Guilds: " + userID + " left guild " + itoa(guild.GuildID))
		return GuildLeaveLeft, nil
	}

	heir, found, err := successorOf(ctx, tx, guild)
	if err != nil {
		return 0, err
	}
	if !found {
		if err := dissolve(ctx, tx, guild.GuildID); err != nil {
			return 0, err
		}
		if !gme.CommitTransaction(tx) {
			return GuildLeaveNotMember, nil
		}
		logInfo("Guilds: " + userID + " left guild " + itoa(guild.GuildID) +
			" (\"" + guild.Name + "\") as its last real member; dissolved")
		return GuildLeaveDissolved, nil
	}

	if _, err := tx.Exec(ctx,
		"DELETE FROM user_guild_members WHERE guild_id = $1 AND member_id = $2;",
		guild.GuildID, userID); err != nil {
		return 0, err
	}
	if err := DropComputerRunMembers(ctx, tx, guild.GuildID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE user_guilds SET owner_user_id = $1 WHERE guild_id = $2;", heir, guild.GuildID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE user_guild_members SET member_type = $1 WHERE guild_id = $2 AND member_id = $3;",
		KGuildRankMaster, guild.GuildID, heir); err != nil {
		return 0, err
	}
	if !gme.CommitTransaction(tx) {
		return GuildLeaveNotMember, nil
	}
	logInfo("Guilds: Guild Master " + userID + " left guild " + itoa(guild.GuildID) +
		"; " + heir + " is the new Guild Master")
	return GuildLeaveHandedOver, nil
}

// UpdateGuildSettings is updateGuildSettings(database, actorId, name, description, artId);
// it changes the description and the emblem (all that GuildUpdate sends; a given name
// renames, which the client cannot do). Guild Master only. An absent std::optional
// parameter is nil.
func UpdateGuildSettings(ctx context.Context, database db.Database, actorID string, name, description *string, artID *int32) (bool, error) {
	guild, ok, err := GuildOfUser(ctx, database, actorID)
	if err != nil {
		return false, err
	}
	if !ok || guild.OwnerUserID != actorID {
		logWarn("Guilds: " + actorID + " is not a Guild Master; settings edit refused")
		return false, nil
	}

	newName := guild.Name
	if name != nil {
		if typed := CleanGuildText(*name, KGuildNameMaxBytes); typed != "" {
			newName = typed
		}
	}
	newDescription := guild.Description
	if description != nil {
		newDescription = CleanGuildText(*description, KGuildDescriptionMaxBytes)
	}
	newArt := guild.GuildArtID
	if artID != nil && *artID >= 1 {
		newArt = CleanGuildArtID(*artID)
	}

	if _, err := database.Exec(ctx,
		"UPDATE user_guilds SET name = $1, description = $2, guild_art_id = $3 WHERE guild_id = $4;",
		newName, newDescription, newArt, guild.GuildID); err != nil {
		return false, err
	}
	logInfo("Guilds: " + actorID + " updated guild " + itoa(guild.GuildID) +
		" (name \"" + newName + "\", art " + itoa(newArt) + ")")
	return true, nil
}

// DisbandGuild is disbandGuild(database, actorId); it dissolves the guild. Guild Master
// only.
func DisbandGuild(ctx context.Context, database db.Database, actorID string) (bool, error) {
	tx, err := gme.NewTransaction(ctx, database)
	if err != nil {
		return false, err
	}
	defer tx.Release()

	guild, ok, err := GuildOfUser(ctx, tx, actorID)
	if err != nil {
		return false, err
	}
	if !ok || guild.OwnerUserID != actorID {
		_ = tx.Rollback()
		logWarn("Guilds: " + actorID + " is not a Guild Master; disband refused")
		return false, nil
	}
	if err := dissolve(ctx, tx, guild.GuildID); err != nil {
		return false, err
	}
	if !gme.CommitTransaction(tx) {
		return false, nil
	}
	logInfo("Guilds: " + actorID + " disbanded guild " + itoa(guild.GuildID) +
		" (\"" + guild.Name + "\")")
	return true, nil
}

// GuildBoard is guildBoard(database, guildId), the board, oldest first, at most
// KGuildBoardKeep posts.
func GuildBoard(ctx context.Context, database db.Database, guildID int32) ([]GuildBoardPost, error) {
	rows, err := database.Exec(ctx,
		"SELECT b.post_id, b.user_id, COALESCE(i.username, b.user_id) AS handle_name,"+
			" b.message, b.created_at FROM user_guild_board b"+
			" LEFT JOIN user_info i ON i.id = b.user_id"+
			" WHERE b.guild_id = $1 ORDER BY b.post_id DESC LIMIT $2;",
		guildID, KGuildBoardKeep)
	if err != nil {
		return nil, err
	}
	var out []GuildBoardPost
	for _, r := range rows.Rows() {
		out = append(out, GuildBoardPost{
			PostID:     r.Int32("post_id"),
			UserID:     r.String("user_id"),
			HandleName: r.String("handle_name"),
			Message:    r.String("message"),
			CreatedAt:  r.Int64("created_at"),
		})
	}
	slices.Reverse(out)
	return out, nil
}

// PostToGuildBoard is postToGuildBoard(database, userId, text); it writes on the board of
// one's own guild; false when it is rejected.
func PostToGuildBoard(ctx context.Context, database db.Database, userID, text string) (bool, error) {
	message := clipUtf8(trimmed(text), KGuildBoardPostMaxBytes)
	if message == "" {
		return false, nil
	}
	guild, ok, err := GuildOfUser(ctx, database, userID)
	if err != nil {
		return false, err
	}
	if !ok {
		logWarn("Guilds: " + userID + " is in no guild; board post refused")
		return false, nil
	}
	if _, err := database.Exec(ctx,
		"INSERT INTO user_guild_board (guild_id, user_id, message, created_at) VALUES ($1, $2, $3, $4);",
		guild.GuildID, userID, message, nowSec()); err != nil {
		return false, err
	}
	// A bounded board: only the KGuildBoardKeep most recent posts remain.
	if _, err := database.Exec(ctx,
		"DELETE FROM user_guild_board WHERE guild_id = $1 AND post_id NOT IN"+
			" (SELECT post_id FROM user_guild_board WHERE guild_id = $1 ORDER BY post_id DESC LIMIT $2);",
		guild.GuildID, KGuildBoardKeep); err != nil {
		return false, err
	}
	logInfo("Guilds: " + userID + " posted to the board of guild " + itoa(guild.GuildID))
	return true, nil
}

// GuildBoardUnread is guildBoardUnread(database, guildId, userId): the board holds a post
// from someone else more recent than what this member has seen.
func GuildBoardUnread(ctx context.Context, database db.Database, guildID int32, userID string) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT EXISTS (SELECT 1 FROM user_guild_board b WHERE b.guild_id = $1 AND b.user_id != $2"+
			" AND b.post_id > COALESCE((SELECT board_seen_post FROM user_guild_members"+
			"  WHERE guild_id = $1 AND member_id = $2), 0)) AS unread;",
		guildID, userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty() && rows.At(0).Int32("unread") != 0, nil
}

// MarkGuildBoardSeen is markGuildBoardSeen(database, guildId, userId): this member has seen
// all posts up to now.
func MarkGuildBoardSeen(ctx context.Context, database db.Database, guildID int32, userID string) error {
	_, err := database.Exec(ctx,
		"UPDATE user_guild_members SET board_seen_post ="+
			" COALESCE((SELECT MAX(post_id) FROM user_guild_board WHERE guild_id = $1), 0)"+
			" WHERE guild_id = $1 AND member_id = $2;",
		guildID, userID)
	return err
}

// GuildLeaderboard is guildLeaderboard(database), all guilds in ranking order: prestige,
// experience, members, then the oldest.
func GuildLeaderboard(ctx context.Context, database db.Database) ([]GuildRow, error) {
	rows, err := database.Exec(ctx,
		kGuildSelect+
			" ORDER BY g.prestige_point DESC, g.experience DESC, members_count DESC, g.guild_id ASC;")
	if err != nil {
		return nil, err
	}
	var out []GuildRow
	for _, r := range rows.Rows() {
		out = append(out, guildFromRow(r))
	}
	return out, nil
}

// GuildLeaderboardPlace is guildLeaderboardPlace(database, guildId), the place (from 1) of
// a guild in the ranking, 0 when it is not in it.
func GuildLeaderboardPlace(ctx context.Context, database db.Database, guildID int32) (int32, error) {
	board, err := GuildLeaderboard(ctx, database)
	if err != nil {
		return 0, err
	}
	for i := range board {
		if board[i].GuildID == guildID {
			return int32(i + 1), nil
		}
	}
	return 0, nil
}

// String returns the C++ name of the outcomes, and their integer value (static_cast<int>)
// for the logs that write it.
func (o GuildApplyOutcome) String() string {
	return enumName(int(o), "GuildApplyOutcome", "Applied", "AlreadyApplied", "AlreadyMember",
		"InAnotherGuild", "NoSuchGuild", "GuildFull", "Limited")
}

func (o GuildInviteOutcome) String() string {
	return enumName(int(o), "GuildInviteOutcome", "Invited", "AlreadyInvited", "AlreadyInGuild",
		"NotAllowed", "GuildFull", "NotFound", "Limited")
}

func (o GuildRequestOutcome) String() string {
	return enumName(int(o), "GuildRequestOutcome", "Joined", "Declined", "NotFound", "NotAllowed",
		"GuildFull", "InAnotherGuild")
}

func (o GuildLeaveOutcome) String() string {
	return enumName(int(o), "GuildLeaveOutcome", "Left", "HandedOver", "Dissolved", "NotMember")
}

func enumName(v int, typ string, names ...string) string {
	if v >= 0 && v < len(names) {
		return names[v]
	}
	return fmt.Sprintf("%s(%d)", typ, v)
}
