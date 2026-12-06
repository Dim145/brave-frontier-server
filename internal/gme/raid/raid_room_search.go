package raid

// Port of gme/common/RaidRoomSearch.hpp and RaidRoomSearch.cpp: RaidRoomList (YF9UQpn6), the
// request behind the search, auto-join and the "friends" and "guild" shortcuts of the worlds
// screen.
//
// EVERY LISTED ROOM IS A ROOM THE CALLER COULD ENTER NOW: the RaidEnter checks pass here
// first. Each candidate is pruned (3.3) before being judged.
//
// THE RESPONSE IS NEVER "NOTHING" UNLESS THE CLIENT HAS CLEARED ITS LIST: an empty 8iBuZa3n
// never reaches RaidRoomInfoResponse::readParam, the previous rows remain. Only type 1 search
// scenes clear the list; the others get a dummy row the client reads as "no room".

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/social"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Search types ouU5H7qm (RaidRoomListRequest::setParam).
const (
	KSearchFilter  int32 = 1 // RaidRoomSearchScene2, RaidRoomSearchListScene
	KSearchFriends int32 = 2 // RaidWorldScene shortcut, RaidFriendListScene
	KSearchAuto    int32 = 3 // RaidRoomMenuScene, RaidRoomAutoEnterScene
	KSearchGuild   int32 = 4 // RaidWorldScene "guild" shortcut
)

// kSearchScanMax is the number of candidates read per search before the per-room checks.
// Pruning writes: this bounds the work of a search on a busy server.
const kSearchScanMax int32 = 100

// RoomSearch is struct RoomSearch, an 8iBuZa3n node of RaidRoomList; an absent key keeps
// its default ("no filter").
type RoomSearch struct {
	Type        int32  // ouU5H7qm: 1 search, 2 friends, 3 auto, 4 guild
	WorldID     string // 43hMuY2I (absent for 2/4)
	PlaystyleID string // NQR1Vd3t
	Rc          int32  // wYmg52xp (auto sends -1)
	MissionID   string // j28VNcUW
	Kick        int32  // j3sGA1zt
	Joinable    int32  // 1Txpza2u
	Level       int32  // 0TfXnP3m (string on the wire)
}

// NewRoomSearch is the C++ RoomSearch{} (type 1, kick and joinable at -1).
func NewRoomSearch() RoomSearch { return RoomSearch{Type: KSearchFilter, Kick: -1, Joinable: -1} }

// sqlFilter is struct SqlFilter, the SQL-side filters of a search, those its type ignores
// neutralised.
type sqlFilter struct {
	worldID      string
	playstyleID  string
	missionID    string
	minRcAtLeast int32
	kick         int32
	joinable     int32
	minLvAtLeast int32
	quickMatch   int32
}

// searcher is struct Searcher, what the per-room checks know about the caller.
type searcher struct {
	identity gme.UserIdentity
	search   RoomSearch
	rc       int32
	blocked  *util.SortedSet[string] // blackListLinks: both directions
	known    *util.SortedSet[string] // friends (type 2) or guild members (type 4)
	guildID  int32                   // type 4: the caller's guild
	sandbox  bool                    // only rooms whose master is in the caller's pool
}

// candidate is struct Candidate, a room the SQL filters let through.
type candidate struct {
	roomID    string
	roomNum   int64
	missionID string
	inField   bool
	createdAt int64
}

// listed is struct Listed, a row that passed every check, with what the automatic choice
// sorts on.
type listed struct {
	createdAt int64
	roomNum   int64
	row       packets.RaidRoomInfo
}

// toInt32 is toInt32(value), bounded to the limits of an int32.
func toInt32(value int64) int32 {
	return int32(min(max(value, -2147483648), 2147483647))
}

// needsKnownMember is needsKnownMember(type), types 2 and 4.
func needsKnownMember(kind int32) bool { return kind == KSearchFriends || kind == KSearchGuild }

// filterFor : filterFor(search).
func filterFor(search RoomSearch) sqlFilter {
	filter := sqlFilter{kick: -1, joinable: -1}
	// Types 2/4 come without a world: a friend's room in any world counts, and each row
	// names its own.
	if needsKnownMember(search.Type) {
		return filter
	}
	filter.worldID = search.WorldID
	filter.missionID = search.MissionID
	if search.Type == KSearchAuto {
		// The menu's kick 0 / level "1" and the RC -1 / level "0" of 1224 are constants of
		// the call: auto only looks at the mission, among the rooms that chose Auto-join
		// On (KQA1oWj7).
		filter.quickMatch = 1
		return filter
	}
	// "1" is RaidPlaystyleMst "Not Specified": no filter.
	if search.PlaystyleID != "1" {
		filter.playstyleID = search.PlaystyleID
	}
	// DEDUCED: "RC n Over" lists the rooms that require at least n; the level filter
	// reads the same way, and "0"/"1" mean none. Kick and joinable: -1 any, otherwise
	// exact.
	filter.minRcAtLeast = max(0, search.Rc)
	filter.kick = max(-1, search.Kick)
	filter.joinable = max(-1, search.Joinable)
	if search.Level > 1 {
		filter.minLvAtLeast = search.Level
	}
	return filter
}

// missionPermitted is missionPermitted(missionId, rc), 4.3 rule 7: a quest in progress only
// takes newcomers if they can play it.
func missionPermitted(missionID string, rc int32) bool {
	mission := FindMission(missionID)
	return mission != nil && int32(mission.RcID) <= rc
}

// knownWorld is knownWorld(requested), a RaidWorldMst id: the one requested if it exists,
// otherwise the first world.
func knownWorld(requested string) string {
	worlds := theCache().RaidWorldMst()
	for _, world := range worlds {
		if itoa(int32(world.ID)) == requested {
			return requested
		}
	}
	if len(worlds) == 0 {
		return "1"
	}
	return itoa(int32(worlds[0].ID))
}

// knownPlayers is knownPlayers(database, identity, type), who counts as "someone I know" for
// types 2 and 4; empty for the others. REAL FRIENDS ONLY (user_relations state 1); the
// members of the caller's guild.
func knownPlayers(ctx context.Context, database db.Database, identity gme.UserIdentity, kind int32) (*util.SortedSet[string], error) {
	out := &util.SortedSet[string]{}
	switch kind {
	case KSearchFriends:
		relations, err := gme.LoadRelations(ctx, database, identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, relation := range relations {
			if relation.State == gme.KRelFriend {
				out.Insert(relation.OtherID)
			}
		}
	case KSearchGuild:
		guild, ok, err := social.LoadGuild(ctx, database, identity)
		if err != nil {
			return nil, err
		}
		if !ok || guild.GuildID == 0 {
			return out, nil
		}
		rows, err := database.Exec(ctx,
			"SELECT member_id FROM user_guild_members WHERE guild_id = $1 AND member_id != $2;",
			guild.GuildID, identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			out.Insert(row.String("member_id"))
		}
	}
	return out, nil
}

// candidateRooms is candidateRooms(database, searcher, level), the rooms that pass every
// filter a single query can decide. "mission_started_at > now - window" is
// "now < started + window" (4.3 rule 7).
func candidateRooms(ctx context.Context, database db.Database, s *searcher, level int32) ([]candidate, error) {
	filter := filterFor(s.search)
	friends := int32(0)
	if s.search.Type == KSearchFriends {
		friends = 1
	}
	guild := int32(0)
	if s.search.Type == KSearchGuild {
		guild = 1
	}
	rows, err := database.Exec(ctx,
		"SELECT r.room_id, r.mission_id, r.status, r.created_at FROM raid_room r"+
			" WHERE r.quick_start = 0"+
			" AND (r.status = $1 OR (r.status = $2 AND r.midway_joinable = 1 AND r.mission_started_at > $3))"+
			" AND ($4 = '' OR r.world_id = $5)"+
			" AND r.min_rc <= $6 AND r.min_lv <= $7"+
			" AND NOT EXISTS (SELECT 1 FROM raid_room_member m WHERE m.room_id = r.room_id AND m.user_id = $8)"+
			" AND ($9 = '' OR r.playstyle_id = $10)"+
			" AND ($11 = '' OR r.mission_id = $12)"+
			" AND r.min_rc >= $13 AND ($14 < 0 OR r.kick_flg = $15)"+
			" AND ($16 < 0 OR r.midway_joinable = $17) AND r.min_lv >= $18"+
			// Auto (type 3) never takes a password room: its RaidEnter sends none and
			// would always be rejected.
			" AND ($19 = 0 OR (r.quick_matching = 1 AND r.password = ''))"+
			// Types 2/4 look for a room with a friend / a guild member: decided here, so
			// that the read bound never hides an older friend's room behind rooms of
			// strangers.
			" AND ($20 = 0 OR EXISTS (SELECT 1 FROM raid_room_member m JOIN user_relations ur"+
			" ON ur.other_id = m.user_id WHERE m.room_id = r.room_id AND m.kicked = 0"+
			" AND ur.user_id = $21 AND ur.state = $22))"+
			" AND ($23 = 0 OR EXISTS (SELECT 1 FROM raid_room_member m JOIN user_guild_members g"+
			" ON g.member_id = m.user_id WHERE m.room_id = r.room_id AND m.kicked = 0 AND g.guild_id = $24))"+
			gme.Sandbox.PoolSQL("r.master_user_id", s.sandbox)+
			" ORDER BY r.created_at DESC, r.room_id DESC LIMIT $25;",
		KRoomLobby, KRoomInField, NowSeconds()-int64(KMidwayJoinWindowSec),
		filter.worldID, filter.worldID, s.rc, level, s.identity.UserID,
		filter.playstyleID, filter.playstyleID, filter.missionID, filter.missionID,
		filter.minRcAtLeast, filter.kick, filter.kick, filter.joinable, filter.joinable,
		filter.minLvAtLeast, filter.quickMatch,
		friends, s.identity.UserID, gme.KRelFriend,
		guild, s.guildID, kSearchScanMax)
	if err != nil {
		return nil, err
	}

	var out []candidate
	for _, row := range rows.Rows() {
		var c candidate
		c.roomNum = row.Int64("room_id")
		c.roomID = itoa(c.roomNum)
		c.missionID = row.String("mission_id")
		c.inField = row.Int32("status") == KRoomInField
		c.createdAt = row.Int64("created_at")
		out = append(out, c)
	}
	return out, nil
}

// liveMembers is liveMembers(database, roomId), the members not kicked, earliest arrivals
// first.
func liveMembers(ctx context.Context, database db.Database, roomID string) ([]string, error) {
	rows, err := database.Exec(ctx,
		"SELECT user_id FROM raid_room_member WHERE room_id = $1 AND kicked = 0"+
			" ORDER BY joined_at, user_id;", roomID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, row := range rows.Rows() {
		out = append(out, row.String("user_id"))
	}
	return out, nil
}

// firstKnown is firstKnown(members, known), the first known member, false if none.
func firstKnown(members []string, known *util.SortedSet[string]) (string, bool) {
	for _, id := range members {
		if known.Contains(id) {
			return id, true
		}
	}
	return "", false
}

// listedRow is listedRow(row, type), a room as a list shows it: no password whoever asks,
// the search type sent back, EnterableFlg 1.
func listedRow(row packets.RaidRoomInfo, kind int32) packets.RaidRoomInfo {
	// mission_start_flg stays as RoomRow set it, from the pruned state.
	row.Password = ""
	row.SearchType = packets.I32Str(kind)
	row.EnterableFlg = 1
	return row
}

// withFriend is withFriend(row, userId, profile), the friend columns name the member who
// made the room appear. Image type 0 is the base artwork.
func withFriend(row packets.RaidRoomInfo, userID string, profile RaidProfile) packets.RaidRoomInfo {
	row.FriendUserID = userID
	row.FriendUserName = profile.Name
	row.FriendUserLv = packets.I32Str(profile.Level)
	row.FriendLeaderUnitID = profile.LeaderUnitID
	row.FriendLeaderUnitLv = packets.I32Str(profile.LeaderUnitLv)
	row.FriendUnitImgType = 0
	return row
}

// judgeRoom is judgeRoom(database, searcher, candidate), a candidate's row, false when it
// does not suit this caller. Pruned first (3.3).
func judgeRoom(ctx context.Context, database db.Database, s *searcher, c candidate) (packets.RaidRoomInfo, bool, error) {
	var none packets.RaidRoomInfo
	// RaidEnter rejects a quest above the caller's class (4.3 rule 6), lobby or field:
	// never list (or take) such a room.
	if c.missionID != "" && !missionPermitted(c.missionID, s.rc) {
		return none, false, nil
	}
	if err := PruneRoom(ctx, database, c.roomID); err != nil {
		return none, false, err
	}

	members, err := liveMembers(ctx, database, c.roomID)
	if err != nil {
		return none, false, err
	}
	blocked := false
	for _, id := range members {
		if s.blocked.Contains(id) {
			blocked = true
			break
		}
	}
	if len(members) == 0 || blocked {
		return none, false, nil
	}
	known, isKnown := firstKnown(members, s.known)
	if needsKnownMember(s.search.Type) && !isKnown {
		return none, false, nil
	}

	// RoomRow folds capacity, quick start and quest window into EnterableFlg; after
	// pruning, it has the last word on "full" and "closed".
	row, ok, err := RoomRow(ctx, database, c.roomID, s.identity.UserID)
	if err != nil {
		return none, false, err
	}
	if !ok || row.EnterableFlg != 1 {
		return none, false, nil
	}
	out := listedRow(row, s.search.Type)
	if !isKnown {
		return out, true, nil
	}
	profile, err := LoadProfile(ctx, database, known)
	if err != nil {
		return none, false, err
	}
	return withFriend(out, known, profile), true, nil
}

// bestForAuto is bestForAuto(found), auto only sends its best room: the most members first,
// then the oldest (std::min_element: the first minimal one).
func bestForAuto(found []listed) []packets.RaidRoomInfo {
	if len(found) == 0 {
		return nil
	}
	less := func(a, b *listed) bool {
		ka, kb := -int32(a.row.MemberNum), -int32(b.row.MemberNum)
		if ka != kb {
			return ka < kb
		}
		if a.createdAt != b.createdAt {
			return a.createdAt < b.createdAt
		}
		return a.roomNum < b.roomNum
	}
	best := 0
	for i := 1; i < len(found); i++ {
		if less(&found[i], &found[best]) {
			best = i
		}
	}
	return []packets.RaidRoomInfo{found[best].row}
}

// emptyReply is emptyReply(search), what is sent when nothing fits (4.4, 1.3).
//   - 1: []; the search scenes have cleared the list -> RAID_ROOMSEARCH_LISTNULL.
//   - 3: KQA1oWj7 0, getObjectTop(true) returns null -> RAID_ROOMMENU_AUTONULL.
//   - 2/4: C1vG0iKh 0 and 3tWuc7de 1, which getListMissionFlg drops ->
//     RAID_WORLD_FRIEND_LISTNULL.
//
// The world must exist in RaidWorldMst, otherwise errorAll raises RAID_WORLDDATA_NULL.
func emptyReply(search RoomSearch) []packets.RaidRoomInfo {
	if search.Type == KSearchFilter {
		return []packets.RaidRoomInfo{}
	}
	var row packets.RaidRoomInfo
	row.RoomID = "0"
	row.WorldID = knownWorld(search.WorldID)
	row.SearchType = packets.I32Str(search.Type)
	row.MemberNum = 0
	row.QuickMatchingFlg = 0
	row.EnterableFlg = 0
	if search.Type != KSearchAuto {
		row.MissionStartFlg = 1
	}
	return []packets.RaidRoomInfo{row}
}

// judgeAll is judgeAll(database, searcher, candidates), judges the candidates in order until
// the list is full (type 3 judges them all to take one).
func judgeAll(ctx context.Context, database db.Database, s *searcher, candidates []candidate) ([]listed, error) {
	var found []listed
	for _, c := range candidates {
		row, ok, err := judgeRoom(ctx, database, s, c)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		found = append(found, listed{createdAt: c.createdAt, roomNum: c.roomNum, row: row})
		if s.search.Type != KSearchAuto && len(found) >= int(KRoomListMax) {
			break
		}
	}
	return found, nil
}

// ReadRoomSearch is readRoomSearch(req), the RaidRoomList node read by the lenient raid
// reader; never fails.
func ReadRoomSearch(req *gme.RaidRequest) RoomSearch {
	// One node in 8iBuZa3n (RaidRoomListRequest::createBody). Text parameters are only
	// sent when non-empty and the RC filter only when non-zero: an absent key is the
	// "no filter" default.
	node := req.Node("8iBuZa3n")
	search := NewRoomSearch()
	search.Type = toInt32(gme.RaidRequestNumberOf(node, "ouU5H7qm", int64(search.Type)))
	search.WorldID = gme.RaidRequestTextOf(node, "43hMuY2I")
	search.PlaystyleID = gme.RaidRequestTextOf(node, "NQR1Vd3t")
	search.Rc = toInt32(gme.RaidRequestNumberOf(node, "wYmg52xp", int64(search.Rc)))
	search.MissionID = gme.RaidRequestTextOf(node, "j28VNcUW")
	search.Kick = toInt32(gme.RaidRequestNumberOf(node, "j3sGA1zt", int64(search.Kick)))
	search.Joinable = toInt32(gme.RaidRequestNumberOf(node, "1Txpza2u", int64(search.Joinable)))
	search.Level = toInt32(gme.RaidRequestNumberOf(node, "0TfXnP3m", int64(search.Level)))
	return search
}

// SearchRooms is searchRooms(database, identity, search), the response rows, dummy rows of
// empty responses included. Type 1 lists up to kRoomListMax rooms, most recent first, or
// nothing; types 2/4 the rooms of friends / guild members in any world; type 3 only the best
// one. Prunes each room it judges: the caller runs it in the request's transaction.
func SearchRooms(ctx context.Context, database db.Database, identity gme.UserIdentity, search RoomSearch) ([]packets.RaidRoomInfo, error) {
	if search.Type < KSearchFilter || search.Type > KSearchGuild {
		logWarn("RaidRoomList: unknown search type " + itoa(search.Type) + " from " + identity.UserID)
		return []packets.RaidRoomInfo{}, nil
	}

	s := &searcher{identity: identity, search: search}
	user, err := LoadRaidUser(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	s.rc = user.Rc
	if s.sandbox, err = gme.Sandbox.IsOn(ctx, database, identity.UserID); err != nil {
		return nil, err
	}
	if s.blocked, err = BlackListLinks(ctx, database, identity.UserID); err != nil {
		return nil, err
	}
	if s.known, err = knownPlayers(ctx, database, identity, search.Type); err != nil {
		return nil, err
	}
	if search.Type == KSearchGuild {
		guild, ok, err := social.LoadGuild(ctx, database, identity)
		if err != nil {
			return nil, err
		}
		if ok {
			s.guildID = guild.GuildID
		}
	}
	profile, err := LoadProfile(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	level := profile.Level

	// No one to look for: no read (and no pruning) at all.
	var found []listed
	if !needsKnownMember(search.Type) || !s.known.Empty() {
		candidates, err := candidateRooms(ctx, database, s, level)
		if err != nil {
			return nil, err
		}
		if found, err = judgeAll(ctx, database, s, candidates); err != nil {
			return nil, err
		}
	}

	var rows []packets.RaidRoomInfo
	if search.Type == KSearchAuto {
		rows = bestForAuto(found)
	} else {
		for _, l := range found {
			rows = append(rows, l.row)
		}
	}

	logInfo("RaidRoomList: type " + itoa(search.Type) + " for " + identity.UserID + " -> " + itoa(len(rows)) + " room(s)")
	if len(rows) == 0 {
		return emptyReply(search), nil
	}
	return rows, nil
}
