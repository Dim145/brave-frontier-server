package guildraid

// Guild raid rooms (batch R5): one room per team of a guild for a match (season, round,
// match), opened by an officer during preparation, with its members and its guardians (a
// boss guardian, BOSS, and an outpost one, MINI). docs/guild-raids.md § 8.

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/db"
)

// Ranks in a room (b9D7bi3y).
const (
	RoomRankMaster = 1
	RoomRankMember = 2
)

// Guardian types of a room (938AbXie).
const (
	GuardBoss = "BOSS"
	GuardMini = "MINI"
)

// Room limits when the data gives none (GuildDefineMst).
const (
	defaultMaxPlayersInRoom = 20
	defaultMaxRoomsInMatch  = 3
	defaultMaxActionPoints  = 70 // wiki: 70 AP, one more every 7 minutes
	apRegenSeconds          = 7 * 60
)

// MatchKey is a match of a season (season, round, match).
type MatchKey struct{ Season, Round, Match int32 }

// KeyOf returns the match of the current round.
func KeyOf(r Round) MatchKey { return MatchKey{r.SeasonID, r.RoundID, r.MatchID} }

// Room is a room.
type Room struct {
	ID         int64
	GuildID    int32
	Difficulty int32
	Master     string
	Members    []RoomMember
	Guardians  []RoomGuardian
}

// RoomMember is a member of a room.
type RoomMember struct {
	UserID       string
	Rank         int32
	StartPoint   int32
	NowPoint     int32
	ActionPoints int32
	DeckNum      int32
	ApAt         int64    // time of the last AP counted (ap_at)
	ReviveAt     [3]int64 // revival time of each squad (0: standing)
}

// RoomGuardian is a guardian placed in a room.
type RoomGuardian struct {
	ID         int64 // RoomGuardGroupID (fOwC6mI9)
	GuardianID int64 // the guild guardian (GuardGroupInfoID, vn83gRn8)
	Type       string
	Skills     string // chosen skills (6c3vHQJY)
}

// MaxPlayersInRoom and MaxRoomsInMatch return the limits from the data (raid), otherwise 20 and 3.
func (c *Content) MaxPlayersInRoom() int32 {
	if c != nil && c.Raid.MaxPlayersInRoom > 0 {
		return c.Raid.MaxPlayersInRoom
	}
	return defaultMaxPlayersInRoom
}

// MaxRoomsInMatch returns the number of rooms of a guild for a match.
func (c *Content) MaxRoomsInMatch() int32 {
	if c != nil && c.Raid.MaxRoomsInMatch > 0 {
		return c.Raid.MaxRoomsInMatch
	}
	return defaultMaxRoomsInMatch
}

// RegenActionPoints regenerates the AP of the members of a guild's rooms (one AP every 7
// minutes, 70 at most), counted on read: ap_at is the time of the last AP counted.
func RegenActionPoints(ctx context.Context, d db.Database, guildID int32, k MatchKey, now int64) error {
	rows, err := d.Exec(ctx, "SELECT m.room_id, m.user_id, m.action_points, m.ap_at FROM guild_raid_room_members m"+
		" JOIN guild_raid_rooms r ON r.id = m.room_id WHERE r.guild_id = $1 AND r.season_id = $2 AND r.round_id = $3 AND r.match_id = $4;",
		guildID, k.Season, k.Round, k.Match)
	if err != nil {
		return err
	}
	for _, r := range rows.Rows() {
		ap, at := r.Int32("action_points"), r.Int64("ap_at")
		nap, nat := RegenAP(ap, at, now)
		if nap != ap || nat != at {
			if _, err := d.Exec(ctx, "UPDATE guild_raid_room_members SET action_points = $1, ap_at = $2 WHERE room_id = $3 AND user_id = $4;",
				nap, nat, r.Int64("room_id"), r.String("user_id")); err != nil {
				return err
			}
		}
	}
	return nil
}

// RegenAP returns the AP and the time of the last AP counted at time now.
func RegenAP(ap int32, at, now int64) (int32, int64) {
	if ap >= defaultMaxActionPoints || at == 0 {
		return ap, now
	}
	gained := (now - at) / apRegenSeconds
	if gained <= 0 {
		return ap, at
	}
	if ap+int32(gained) >= defaultMaxActionPoints {
		return defaultMaxActionPoints, now
	}
	return ap + int32(gained), at + gained*apRegenSeconds
}

// LoadRooms returns the rooms of a guild for a match, with members and guardians.
func LoadRooms(ctx context.Context, d db.Database, guildID int32, k MatchKey) ([]Room, error) {
	rows, err := d.Exec(ctx, "SELECT id, difficulty, master_user_id FROM guild_raid_rooms"+
		" WHERE guild_id = $1 AND season_id = $2 AND round_id = $3 AND match_id = $4 ORDER BY id;",
		guildID, k.Season, k.Round, k.Match)
	if err != nil {
		return nil, err
	}
	var out []Room
	for _, r := range rows.Rows() {
		room := Room{ID: r.Int64("id"), GuildID: guildID, Difficulty: r.Int32("difficulty"), Master: r.String("master_user_id")}
		ms, err := d.Exec(ctx, "SELECT user_id, room_rank, start_point, now_point, action_points, deck_num, ap_at, revive_at"+
			" FROM guild_raid_room_members WHERE room_id = $1 ORDER BY joined_at, user_id;", room.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range ms.Rows() {
			room.Members = append(room.Members, RoomMember{UserID: m.String("user_id"), Rank: m.Int32("room_rank"),
				StartPoint: m.Int32("start_point"), NowPoint: m.Int32("now_point"),
				ActionPoints: m.Int32("action_points"), DeckNum: m.Int32("deck_num"), ApAt: m.Int64("ap_at"),
				ReviveAt: parseRevive(m.String("revive_at"))})
		}
		gs, err := d.Exec(ctx, "SELECT id, guardian_id, guard_type, skills FROM guild_raid_room_guardians"+
			" WHERE room_id = $1 ORDER BY id;", room.ID)
		if err != nil {
			return nil, err
		}
		for _, g := range gs.Rows() {
			room.Guardians = append(room.Guardians, RoomGuardian{ID: g.Int64("id"), GuardianID: g.Int64("guardian_id"),
				Type: g.String("guard_type"), Skills: g.String("skills")})
		}
		out = append(out, room)
	}
	return out, nil
}

// RoomOf returns the player's room among rooms, or nil.
func RoomOf(rooms []Room, userID string) *Room {
	for i := range rooms {
		for _, m := range rooms[i].Members {
			if m.UserID == userID {
				return &rooms[i]
			}
		}
	}
	return nil
}

// leaveRooms: the player leaves their room of the match; an empty room is closed and frees its
// guardians; a leaving master hands over to the oldest member.
func leaveRooms(ctx context.Context, d db.Database, rooms []Room, userID string) error {
	room := RoomOf(rooms, userID)
	if room == nil {
		return nil
	}
	if _, err := d.Exec(ctx, "DELETE FROM guild_raid_room_members WHERE room_id = $1 AND user_id = $2;", room.ID, userID); err != nil {
		return err
	}
	var rest []RoomMember
	for _, m := range room.Members {
		if m.UserID != userID {
			rest = append(rest, m)
		}
	}
	if len(rest) == 0 {
		for _, q := range []string{"DELETE FROM guild_raid_room_guardians WHERE room_id = $1;", "DELETE FROM guild_raid_rooms WHERE id = $1;"} {
			if _, err := d.Exec(ctx, q, room.ID); err != nil {
				return err
			}
		}
		return nil
	}
	if room.Master == userID {
		next := rest[0].UserID
		if _, err := d.Exec(ctx, "UPDATE guild_raid_rooms SET master_user_id = $1 WHERE id = $2;", next, room.ID); err != nil {
			return err
		}
		if _, err := d.Exec(ctx, "UPDATE guild_raid_room_members SET room_rank = $1 WHERE room_id = $2 AND user_id = $3;",
			RoomRankMaster, room.ID, next); err != nil {
			return err
		}
	}
	return nil
}

// RemovePlayer takes a deleted player (admin deletion, finding PUSH-1) out of every guild
// raid room, past matches included, with the rule of leaveRooms: a leaving master hands over
// to the oldest member, an empty room closes and frees its guardians. One exception: an empty
// room with recorded battles stays, because its score counts in the match and round results
// of both guilds (RoundRank). It returns the number of rooms left.
func RemovePlayer(ctx context.Context, d db.Database, userID string) (int, error) {
	ids, err := d.Exec(ctx, "SELECT m.room_id AS room_id, r.guild_id AS guild_id, r.master_user_id AS master_user_id"+
		" FROM guild_raid_room_members m JOIN guild_raid_rooms r ON r.id = m.room_id WHERE m.user_id = $1 ORDER BY m.room_id;", userID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range ids.Rows() {
		room := Room{ID: row.Int64("room_id"), GuildID: row.Int32("guild_id"), Master: row.String("master_user_id")}
		ms, err := d.Exec(ctx, "SELECT user_id FROM guild_raid_room_members WHERE room_id = $1 ORDER BY joined_at, user_id;", room.ID)
		if err != nil {
			return n, err
		}
		for _, m := range ms.Rows() {
			room.Members = append(room.Members, RoomMember{UserID: m.String("user_id")})
		}
		if len(room.Members) == 1 {
			battles, err := d.Exec(ctx, "SELECT 1 FROM guild_raid_battle_log WHERE room_id = $1 LIMIT 1;", room.ID)
			if err != nil {
				return n, err
			}
			if !battles.Empty() {
				if _, err := d.Exec(ctx, "DELETE FROM guild_raid_room_members WHERE room_id = $1 AND user_id = $2;", room.ID, userID); err != nil {
					return n, err
				}
				n++
				continue
			}
		}
		if err := leaveRooms(ctx, d, []Room{room}, userID); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func joinRoom(ctx context.Context, d db.Database, roomID int64, userID string, rank int32) error {
	_, err := d.Exec(ctx, "INSERT INTO guild_raid_room_members (room_id, user_id, room_rank, start_point, now_point,"+
		" action_points, deck_num, joined_at) VALUES ($1, $2, $3, 0, 0, $4, 0, $5);",
		roomID, userID, rank, defaultMaxActionPoints, time.Now().UnixNano())
	return err
}

// CreateRoom: an officer (guild rank 3 or better) opens a room during preparation and enters it
// as master. Non-empty why: the rejection.
func CreateRoom(ctx context.Context, tx db.Database, c *Content, guildID int32, k MatchKey, userID string, guildRank int32,
	difficulty int32, guardians int) (roomID int64, why string, err error) {
	if guildRank > 3 || guildRank <= 0 {
		return 0, "Only Officers, the Vice Guild Master and the Guild Master can open a Room.", nil
	}
	known := false
	for _, x := range c.Raid.Difficulties {
		known = known || x.ID == difficulty
	}
	if !known {
		return 0, "Unknown difficulty.", nil
	}
	rooms, err := LoadRooms(ctx, tx, guildID, k)
	if err != nil {
		return 0, "", err
	}
	if int32(len(rooms)) >= c.MaxRoomsInMatch() {
		return 0, "Your Guild cannot open another Room for this match.", nil
	}
	if (len(rooms)+1)*2 > guardians {
		return 0, "You do not have enough Guardians to open another Room.", nil
	}
	if err := leaveRooms(ctx, tx, rooms, userID); err != nil {
		return 0, "", err
	}
	res, err := tx.Exec(ctx, "INSERT INTO guild_raid_rooms (guild_id, season_id, round_id, match_id, difficulty,"+
		" master_user_id, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7);",
		guildID, k.Season, k.Round, k.Match, difficulty, userID, time.Now().Unix())
	if err != nil {
		return 0, "", err
	}
	roomID = res.InsertID()
	return roomID, "", joinRoom(ctx, tx, roomID, userID, RoomRankMaster)
}

// JoinOrLeave enters a room of one's guild (join) or leaves it, during preparation.
func JoinOrLeave(ctx context.Context, tx db.Database, c *Content, guildID int32, k MatchKey, userID string,
	roomID int64, join bool) (why string, err error) {
	rooms, err := LoadRooms(ctx, tx, guildID, k)
	if err != nil {
		return "", err
	}
	if !join {
		if cur := RoomOf(rooms, userID); cur == nil || cur.ID != roomID {
			return "You are not in this Room.", nil
		}
		return "", leaveRooms(ctx, tx, rooms, userID)
	}
	var target *Room
	for i := range rooms {
		if rooms[i].ID == roomID {
			target = &rooms[i]
		}
	}
	if target == nil {
		return "This Room is closed.", nil
	}
	if cur := RoomOf(rooms, userID); cur != nil && cur.ID == roomID {
		return "", nil
	}
	if int32(len(target.Members)) >= c.MaxPlayersInRoom() {
		return "This Room is full.", nil
	}
	if err := leaveRooms(ctx, tx, rooms, userID); err != nil {
		return "", err
	}
	return "", joinRoom(ctx, tx, roomID, userID, RoomRankMember)
}

// Kick: the room master (or the guild master and vice-master) removes a member.
func Kick(ctx context.Context, tx db.Database, guildID int32, k MatchKey, userID string, guildRank int32, target string) (string, error) {
	rooms, err := LoadRooms(ctx, tx, guildID, k)
	if err != nil {
		return "", err
	}
	room := RoomOf(rooms, target)
	if room == nil {
		return "This member is not in a Room.", nil
	}
	if target == userID || room.Master != userID && guildRank > 2 {
		return "Only the Room Master can do that.", nil
	}
	return "", leaveRooms(ctx, tx, rooms, target)
}

// SetGuardian: the room master places (or removes, guardianID 0) the guardian of a type; a guild
// guardian serves only in one room of the match.
func SetGuardian(ctx context.Context, tx db.Database, guildID int32, k MatchKey, userID string, roomID, guardianID int64,
	kind, skills string, owned map[int64]bool) (string, error) {
	if kind != GuardBoss && kind != GuardMini {
		return "Unknown Guardian type.", nil
	}
	rooms, err := LoadRooms(ctx, tx, guildID, k)
	if err != nil {
		return "", err
	}
	var room *Room
	for i := range rooms {
		if rooms[i].ID == roomID {
			room = &rooms[i]
		}
	}
	if room == nil {
		return "This Room is closed.", nil
	}
	if room.Master != userID {
		return "Only the Room Master can set the Guardians.", nil
	}
	if guardianID != 0 && !owned[guardianID] {
		return "Unknown Guardian.", nil
	}
	for _, r := range rooms {
		for _, g := range r.Guardians {
			if g.GuardianID == guardianID && guardianID != 0 && !(r.ID == roomID && g.Type == kind) {
				// Already placed elsewhere (or in the other place of this room): it moves.
				if _, err := tx.Exec(ctx, "DELETE FROM guild_raid_room_guardians WHERE id = $1;", g.ID); err != nil {
					return "", err
				}
			}
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM guild_raid_room_guardians WHERE room_id = $1 AND guard_type = $2;", roomID, kind); err != nil {
		return "", err
	}
	if guardianID == 0 {
		return "", nil
	}
	_, err = tx.Exec(ctx, "INSERT INTO guild_raid_room_guardians (room_id, guardian_id, guard_type, skills) VALUES ($1, $2, $3, $4);",
		roomID, guardianID, kind, skills)
	return "", err
}

// Room block keys.
const (
	GroupRoomList       = "b9Dq1xzi" // GuildRaidRoomListResponse
	GroupRoomMembers    = "b839kdi1" // GuildRaidRoomMemberListResponse
	GroupRoomGuardGroup = "71ocHdQe" // GuildRaidRoomGuardianGroupResponse
	GroupRoomGuardPart  = "3quwOva9" // GuildRaidRoomGuardianPartResponse
	GroupDefineMst      = "gJdju7aE" // GuildDefineMstResponse
)

// MemberCard is what a room shows of a member: name, friend id and leader.
type MemberCard struct {
	Name, FriendID string
	Unit           map[string]string // unit fields (pn16CNah…), those of UserUnitInfo
}

// RoomGroups returns the rooms of a match, their members and their guardians, and the limits.
func RoomGroups(c *Content, k MatchKey, rooms []Room, cards map[string]MemberCard, guardians []Guardian, now int64) map[string]any {
	out := map[string]any{GroupDefineMst: []row{{"xvbaVDkL": i32(c.MaxPlayersInRoom()), "YH1FrDVa": i32(c.MaxRoomsInMatch())}}}
	list, members, groups, parts := []row{}, []row{}, []row{}, []row{}
	byID := map[int64]Guardian{}
	for _, g := range guardians {
		byID[g.ID] = g
	}
	camp := c.DefaultCamp()
	for _, r := range rooms {
		list = append(list, row{"8VYd6xSX": i64(r.ID), "978aBi2C": i32(r.Difficulty), "dk39bDa1": i32(k.Season),
			"ceak3Pxn": strconv.Itoa(len(r.Members)), "h7eY3sAK": r.Master, "8ubiaz8i": "0"})
		for _, m := range r.Members {
			card := cards[m.UserID]
			if m.StartPoint == 0 {
				// Without a chosen camp: the first camp of the map (the map centers on the
				// player's point).
				m.StartPoint, m.NowPoint = camp, camp
			}
			mr := row{"8VYd6xSX": i64(r.ID), "h7eY3sAK": m.UserID, "B5JQyV8j": card.Name, "98WfKiyA": card.FriendID,
				"iORYsXQ4": m.UserID, "b9D7bi3y": i32(m.Rank), "tpuBKuJ7": i32(m.StartPoint), "FOkXX7Hq": i32(m.NowPoint),
				"12bDa98b": i32(m.ActionPoints), "Wrefr6yA": i64(NextAPIn(m.ActionPoints, m.ApAt, now)),
				"uIe1Bpq9": i32(defaultMaxActionPoints), "jziKq19b": reviveRemaining(m.ReviveAt, now), "zsiAn9P1": i32(m.DeckNum)}
			for key, v := range card.Unit {
				mr[key] = v
			}
			members = append(members, mr)
		}
		diff := difficultyOf(c, r.Difficulty)
		for _, rg := range r.Guardians {
			g, ok := byID[rg.GuardianID]
			if !ok {
				continue
			}
			groups = append(groups, row{"fOwC6mI9": i64(rg.ID), "vn83gRn8": i64(g.ID), "w37afraZ": i32(g.Level),
				"3Da8bm3b": i32(g.Group), "938AbXie": rg.Type, "D9wXQI2V": i32(g.Level), "8VYd6xSX": i64(r.ID),
				"P_SKIN_ID": "0"})
			st, _ := c.StatAt(g.Group, g.Level)
			hpMod, atkMod, defMod, recMod := diff.OutpostHP, diff.OutpostAtk, diff.OutpostDef, diff.OutpostRec
			if rg.Type == GuardBoss {
				hpMod, atkMod, defMod, recMod = diff.BossHP, diff.BossAtk, diff.BossDef, diff.BossRec
			}
			for i, p := range c.PartsOf(g.Group) {
				hp := scale(st.HP, hpMod)
				skills := rg.Skills
				if skills == "" {
					skills = c.DefaultPartSkills(p.SkillSlots)
				}
				id := rg.ID*10 + int64(i) + 1
				parts = append(parts, row{"BoXxssPt": i64(id), "fOwC6mI9": i64(rg.ID), "C4Bjk2wp": i64(g.ID*10 + int64(i) + 1),
					"R3DqBi3b": i32(p.ID), "e7DK0FQT": i64(hp), "3WMz78t6": i64(hp), "67CApcti": i64(scale(st.Atk, atkMod)),
					"q08xLEsy": i64(scale(st.Def, defMod)), "PWXu25cg": i64(scale(st.Rec, recMod)), "6c3vHQJY": skills})
			}
		}
	}
	out[GroupRoomList], out[GroupRoomMembers] = list, members
	out[GroupRoomGuardGroup], out[GroupRoomGuardPart] = groups, parts
	return out
}

func difficultyOf(c *Content, id int32) Difficulty {
	for _, d := range c.Raid.Difficulties {
		if d.ID == id {
			return d
		}
	}
	return Difficulty{OutpostHP: "1", OutpostAtk: "1", OutpostDef: "1", OutpostRec: "1", BossHP: "1", BossAtk: "1", BossDef: "1", BossRec: "1"}
}

// scale returns v × m, m a decimal number as text (1 if unreadable).
func scale(v int64, m string) int64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(m), 64)
	if err != nil || f <= 0 {
		f = 1
	}
	return int64(float64(v) * f)
}

// Squads (GuildDeckEdit, GuildDeckActivate): a player's three squads for guild raids, kept
// from one match to the next; each row is one place of a squad.

// SquadSlot is a squad place (ib718btd, and the GuildDeckEdit request).
type SquadSlot struct {
	Deck       int32
	UserUnitID int64
	MemberType int32
	DispOrder  int32
}

// Squad block keys.
const (
	GroupSquads     = "ib718btd" // GuildPartyDeckInfoResponse (the squad places)
	GroupSquadUnits = "IxiGlf2f" // GuildUserPartyDeckInfoResponse (units and HP in battle)
)

// LoadSquads returns a player's squads.
func LoadSquads(ctx context.Context, d db.Database, userID string) ([]SquadSlot, error) {
	rows, err := d.Exec(ctx, "SELECT deck_num, user_unit_id, member_type, disp_order FROM guild_raid_squads"+
		" WHERE user_id = $1 ORDER BY deck_num, disp_order;", userID)
	if err != nil {
		return nil, err
	}
	var out []SquadSlot
	for _, r := range rows.Rows() {
		out = append(out, SquadSlot{Deck: r.Int32("deck_num"), UserUnitID: r.Int64("user_unit_id"),
			MemberType: r.Int32("member_type"), DispOrder: r.Int32("disp_order")})
	}
	return out, nil
}

// SaveSquads replaces the player's squads; each unit must be theirs, at most once per squad,
// squads 1 to 3, six places at most.
func SaveSquads(ctx context.Context, tx db.Database, userID string, slots []SquadSlot) (string, error) {
	seen := map[[2]int64]bool{}
	count := map[int32]int{}
	for _, s := range slots {
		if s.Deck < 0 || s.Deck > 3 || s.UserUnitID <= 0 {
			return "Invalid squad.", nil
		}
		k := [2]int64{int64(s.Deck), s.UserUnitID}
		if seen[k] {
			return "A unit can only be once in a squad.", nil
		}
		seen[k] = true
		if count[s.Deck]++; count[s.Deck] > 6 {
			return "A squad holds six units at most.", nil
		}
		r, err := tx.Exec(ctx, "SELECT 1 AS ok FROM user_units WHERE user_id = $1 AND user_unit_id = $2;", userID, s.UserUnitID)
		if err != nil {
			return "", err
		}
		if r.Len() == 0 {
			return "Unknown unit.", nil
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM guild_raid_squads WHERE user_id = $1;", userID); err != nil {
		return "", err
	}
	for _, s := range slots {
		if _, err := tx.Exec(ctx, "INSERT INTO guild_raid_squads (user_id, deck_num, user_unit_id, member_type, disp_order)"+
			" VALUES ($1, $2, $3, $4, $5);", userID, s.Deck, s.UserUnitID, s.MemberType, s.DispOrder); err != nil {
			return "", err
		}
	}
	return "", nil
}

// ActivateSquad sets the player's active squad in their room (zsiAn9P1).
func ActivateSquad(ctx context.Context, tx db.Database, rooms []Room, userID string, deck int32) (string, error) {
	room := RoomOf(rooms, userID)
	if room == nil {
		return "You are not in a Room.", nil
	}
	if deck < 0 || deck > 3 {
		return "Invalid squad.", nil
	}
	_, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET deck_num = $1 WHERE room_id = $2 AND user_id = $3;", deck, room.ID, userID)
	return "", err
}

// SquadGroups returns the squad places (ib718btd) and their units (IxiGlf2f: unit, level, HP:
// those kept for the room of the match (guild_raid_unit_hp), full otherwise). 98WfKiyA stays
// "0" on the player's units: non-empty and other than "0", the client takes the unit for a
// friend's (GuildUserPartyDeckInfo::isFriend) and does not put it in the squad
// (PlayerParty::entryGuildRaid: battle without a unit, immediate defeat).
func SquadGroups(ctx context.Context, d db.Database, userID string, roomID int64, slots []SquadSlot) (map[string]any, error) {
	places, units := []row{}, []row{}
	saved, err := LoadUnitHP(ctx, d, roomID, userID)
	if err != nil {
		return nil, err
	}
	for i, s := range slots {
		places = append(places, row{"zsiAn9P1": i32(s.Deck), "edy7fq3L": i64(s.UserUnitID), "gr48vsdJ": i32(s.MemberType),
			"XuJL4pc5": i32(s.DispOrder)})
		r, err := d.Exec(ctx, "SELECT unit_id, unit_type_id, unit_lvl, base_hp, ext_hp, base_rec, ext_rec FROM user_units"+
			" WHERE user_id = $1 AND user_unit_id = $2;", userID, s.UserUnitID)
		if err != nil {
			return nil, err
		}
		if r.Len() == 0 {
			continue
		}
		u := r.Front()
		hp := u.Int64("base_hp") + u.Int64("ext_hp")
		now := hp
		if v, ok := saved[s.UserUnitID]; ok {
			now = min(max(v, 0), hp)
		}
		units = append(units, row{"b6adb7ik": strconv.Itoa(i + 1), "h7eY3sAK": userID, "edy7fq3L": i64(s.UserUnitID),
			"gr48vsdJ": i32(s.MemberType), "pn16CNah": i64(u.Int64("unit_id")), "4A6LzBxr": i64(u.Int64("unit_lvl")),
			"XuJL4pc5": i32(s.DispOrder), "3WMz78t6": i64(hp), "a3qJ6QhX": i64(now), "gU2xtQ0V": "0", "nIGZ1X9C": "0",
			"PWXu25cg": i64(u.Int64("base_rec") + u.Int64("ext_rec")), "98WfKiyA": "0",
			"nBTx56W9": i64(u.Int64("unit_type_id")), "2pAyFjmZ": "0", "zsiAn9P1": i32(s.Deck)})
	}
	return map[string]any{GroupSquads: places, GroupSquadUnits: units}, nil
}

// Boss timings (wiki, "Guild Raid"): it changes place every hour, counting from the start of
// the battle and from each respawn; defeated, it respawns 20 minutes later, elsewhere.
const (
	bossRelocateSeconds = 3600
	bossRespawnSeconds  = 20 * 60
)

// BossLife is the life of a room's ghost boss at a moment. A life starts at the start of the
// battle or at a respawn; it ends at the victory of a room member against the boss.
type BossLife struct {
	Index     int64 // 0 since the start of the battle, n after the n-th victory
	Start     int64 // start of the life (Unix time)
	DeadUntil int64 // defeated: respawn time (0: alive)
	DeadAt    int64 // defeated: time of the victory
	PrevStart int64 // defeated: start of the life that just ended
	Damage    int64 // damage received during the life
}

// LoadBossLife returns the life of the room's boss at time r.ServerTime, from the battles
// against the boss recorded since the start of the battle (guild_raid_battle_log).
func LoadBossLife(ctx context.Context, d db.Database, roomID int64, r Round) (BossLife, error) {
	life := BossLife{Start: r.BattlePreparationEnd}
	rows, err := d.Exec(ctx, "SELECT created_at, victory, boss_damage FROM guild_raid_battle_log WHERE room_id = $1"+
		" AND kind = 'BOSS' AND created_at >= $2 AND created_at <= $3 ORDER BY created_at, id;", roomID, r.BattlePreparationEnd, r.ServerTime)
	if err != nil {
		return life, err
	}
	for _, x := range rows.Rows() {
		at := x.Int64("created_at")
		if at < life.Start {
			continue // a battle while the boss was down: no effect
		}
		if x.Int32("victory") == 1 {
			life.Index++
			life.PrevStart, life.DeadAt, life.Start, life.Damage = life.Start, at, at+bossRespawnSeconds, 0
			continue
		}
		life.Damage += x.Int64("boss_damage")
	}
	if r.ServerTime < life.Start && life.Index > 0 {
		life.DeadUntil = life.Start
	}
	return life, nil
}

// bossPoint returns the boss's point during a life, at time at: a NORMAL point drawn at random
// per room, life and hour of the life, outside the outposts of the battle hour.
func bossPoint(normal []int32, outposts map[int32]bool, roomID, life, hour int64) int32 {
	order := append([]int32(nil), normal...)
	rng := rand.New(rand.NewPCG(uint64(roomID), uint64(life)<<32|uint64(hour)+1))
	rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
	for _, id := range order {
		if !outposts[id] {
			return id
		}
	}
	return 0
}

// BattleMapGroups returns the map state of a room (7boad17y, 9b7aDa71, yDa71iOw). During the
// battle: five outposts (OUTPOST), drawn at random per battle hour for the room and its rival
// (the same seed on both sides), and the rival boss (BOSS) on another NORMAL point, which
// follows its life (BossLife). An outpost is neutral (room 0; its monsters come from the
// mission tables of the response at the start of the battle), or belongs to the room that
// captured it last within the hour (ours, theirs: time of the last capture); held by the rival,
// it is defended by its outpost guardian; once captured, it cannot be recaptured for 15
// minutes (3a8dk19i, remaining time). The rival boss is that of the rival room, or the
// reflection of the boss of the room itself (the ghost, GhostRoomID); its HP drop by the damage
// of its life. Defeated, it stays on its point at 0 HP with its respawn time (da8bA15j,
// GuildRaidBattleGuardian::setBossRespawnRemainigTime); without it, the client endlessly asks
// for a relocation (GuildRaidFieldScene::countdownBossTime). The client looks for a point's
// guardian only in the rows of ANOTHER room than its own, and never on a row of room 0
// (GuildRaidFieldScene::touchPointBtn); specification: raids-guilde-r7-spec.md (shared notes)
// and docs/guild-raids.md § 10.
func BattleMapGroups(c *Content, mapID int32, room *Room, r Round, guardians []Guardian, life BossLife,
	ours map[int32]int64, rival Rival, theirs map[int32]int64) map[string]any {
	m, ok := c.MapOf(mapID)
	if !ok || room == nil {
		return map[string]any{}
	}
	outposts := map[int32]bool{}
	var normal []int32
	for _, p := range m.Points {
		if p.Type == "NORMAL" {
			normal = append(normal, p.ID)
		}
	}
	seed := room.ID
	if !rival.Ghost() {
		seed = min(room.ID, rival.Room.ID)
	}
	if r.Phase == PhaseBattle {
		order := append([]int32(nil), normal...)
		rng := rand.New(rand.NewPCG(uint64(seed), uint64(BattleSlot(r))))
		rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
		for k := 0; k < 5 && k < len(order); k++ {
			outposts[order[k]] = true
		}
	}
	rivalRoom := RivalRoomID(room, rival)
	slotEnd := max(r.BattlePreparationEnd+(BattleSlot(r)+1)*3600-r.ServerTime, 0)
	var rows, battleGuardians, battleParts []row
	// j8iZk1wb: the rooms that have "located" the point, separated by commas; the client shows
	// an outpost or the boss only if the player's room is listed there
	// (GuildRaidBattleMap::getLocated, 0x1c994ec). The outposts: both rooms.
	outpostLocated := i64(room.ID)
	if !rival.Ghost() {
		outpostLocated += "," + i64(rival.Room.ID)
	}
	// The bonus of each outpost: drawn every hour among those of the data, A (the smallest
	// point) first, with the same seed on both sides (maintainer decision of 2026-11-23).
	drawn := make([]int32, 0, len(c.Raid.OutpostBuffs))
	for _, b := range c.Raid.OutpostBuffs {
		drawn = append(drawn, b.ID)
	}
	brng := rand.New(rand.NewPCG(uint64(seed)^0xB0F, uint64(BattleSlot(r))))
	brng.Shuffle(len(drawn), func(a, b int) { drawn[a], drawn[b] = drawn[b], drawn[a] })
	buffOf, rank := map[int32]int32{}, 0
	for _, p := range m.Points {
		if outposts[p.ID] {
			if rank < len(drawn) {
				buffOf[p.ID] = drawn[rank]
			}
			rank++
		}
	}
	for _, p := range m.Points {
		owner, kind, guard, cooldown := room.ID, "NORMAL", int64(0), int64(0)
		located := ""
		if outposts[p.ID] {
			located = outpostLocated
		}
		if outposts[p.ID] {
			owner, kind = 0, "OUTPOST"
			mine, their := ours[p.ID], theirs[p.ID]
			switch {
			case mine > 0 && mine >= their:
				owner = room.ID
			case their > 0 && !rival.Ghost():
				owner = rivalRoom
				if rg, ok := defender(rival.Room); ok {
					if parts := ghostParts(c, rival.Room, rival.Guardians, rg, DefenderID(rivalRoom, p.ID), 0, 0); len(parts) > 0 {
						guard = DefenderID(rivalRoom, p.ID)
						battleGuardians = append(battleGuardians, row{"8b6adw7h": i64(guard), "fOwC6mI9": i64(guard),
							"8VYd6xSX": i64(rivalRoom), "me7eDiXs": i32(p.ID), "938AbXie": GuardMini, "da8bA15j": "0",
							"udak39bq": i64(slotEnd)})
						battleParts = append(battleParts, parts...)
					}
				}
			}
			if last := max(mine, their); last > 0 {
				cooldown = max(last+outpostCooldownSeconds-r.ServerTime, 0)
			}
		}
		rows = append(rows, row{"3ka7z8a1": i32(p.ID), "me7eDiXs": i32(p.ID), "1ZF3zLrC": kind, "8b6adw7h": i64(guard),
			"8VYd6xSX": i64(owner), "j8iZk1wb": located, "Jq2sQQJd": i32(buffOf[p.ID]), "3a8dk19i": i64(cooldown)})
	}
	out := map[string]any{GroupBattleMap: rows, GroupBattleLog: []row{}}
	if len(battleGuardians) > 0 {
		out[GroupBattleGuardian], out[GroupBattleGuardianPart] = battleGuardians, battleParts
	}
	// The boss's point: that of its life at the hour (defeated: where it fell).
	lifeIdx, lifeStart, at := life.Index, life.Start, r.ServerTime
	if life.DeadUntil != 0 {
		lifeIdx, lifeStart, at = life.Index-1, life.PrevStart, life.DeadAt
	}
	hour := max(at-lifeStart, 0) / bossRelocateSeconds
	point := bossPoint(normal, outposts, room.ID, lifeIdx, hour)
	damage := life.Damage
	if life.DeadUntil != 0 {
		damage = 1 << 62 // down: all its parts at 0 HP
	}
	bossID := BossBattleID(room, rival)
	var parts []row
	if rival.Ghost() {
		parts = GhostBossParts(c, room, guardians, damage, life.Index)
	} else {
		for _, rg := range rival.Room.Guardians {
			if rg.Type == GuardBoss {
				parts = ghostParts(c, rival.Room, rival.Guardians, rg, bossID, damage, life.Index)
			}
		}
	}
	if r.Phase != PhaseBattle || point == 0 || len(parts) == 0 {
		// Without a rival boss guardian, no boss: the client would open a battle without
		// monsters (GuildRaidBattleStartScene::nextScene has nothing to rebuild).
		return out
	}
	rows = append(rows, row{"3ka7z8a1": i64(GhostRowID(point)), "me7eDiXs": i32(point), "1ZF3zLrC": "BOSS",
		"8b6adw7h": i64(bossID), "8VYd6xSX": i64(rivalRoom), "j8iZk1wb": i64(room.ID), "Jq2sQQJd": "0", "3a8dk19i": "0"})
	out[GroupBattleMap] = rows
	relocate := lifeStart + (hour+1)*bossRelocateSeconds - r.ServerTime
	respawn := int64(0)
	if life.DeadUntil != 0 {
		respawn, relocate = life.DeadUntil-r.ServerTime, 0
	}
	out[GroupBattleGuardian] = append(battleGuardians, row{"8b6adw7h": i64(bossID), "fOwC6mI9": i64(bossID), "8VYd6xSX": i64(rivalRoom),
		"me7eDiXs": i32(point), "938AbXie": GuardBoss, "da8bA15j": i64(respawn), "udak39bq": i64(max(relocate, 0))})
	out[GroupBattleGuardianPart] = append(battleParts, parts...)
	return out
}

// ScoreBattle returns the BCP of a battle, multiplied by those of the room's difficulty
// (Difficulty.BCP: ×1, ×1.5, ×2; maintainer decision of 2026-11-23).
func ScoreBattle(kind string, victory bool, damage int64, mult float64) BattleResult {
	if mult <= 0 {
		mult = 1
	}
	scaled := func(v int64) int64 { return int64(math.Round(float64(v) * mult)) }
	res := BattleResult{Kind: kind, Victory: victory, BossDamage: damage, DamageBonus: scaled(damage / 1000)}
	if victory {
		res.VictoryBonus = scaled(100)
		switch kind {
		case "BOSS":
			res.Base = scaled(400)
		case "OUTPOST":
			res.Base = scaled(100)
		}
	}
	res.BCP = res.Base + res.VictoryBonus + res.DamageBonus
	return res
}

// BattleSlot returns the current battle hour (0 for the first).
func BattleSlot(r Round) int64 {
	if r.ServerTime < r.BattlePreparationEnd {
		return 0
	}
	return (r.ServerTime - r.BattlePreparationEnd) / 3600
}

// GhostRowID returns the id of the ghost boss's map row (distinct from the points).
func GhostRowID(point int32) int64 { return 100000 + int64(point) }

// GhostBossParts returns the parts of the ghost boss (yDa71iOw): those of the room's boss
// guardian (BoXxssPt of 3quwOva9, which the client links to the parts table), HP of the
// difficulty, the main part reduced by the damage received (all at 0 when it is down).
// da8bA15j: the number of its life (the client resets the monsters' HP when it changes,
// MissionBattleManager::updateGuildRaidInfo).
func GhostBossParts(c *Content, room *Room, guardians []Guardian, damage, respawnID int64) []row {
	for _, rg := range room.Guardians {
		if rg.Type == GuardBoss {
			return ghostParts(c, room, guardians, rg, GhostRoomID(room.ID), damage, respawnID)
		}
	}
	return []row{}
}

// ghostParts returns the parts (yDa71iOw) of battle guardian battleID, reflection of room
// guardian rg: the guardian's stats at its level, multiplied by those of the difficulty (boss
// or outpost depending on the type of rg).
func ghostParts(c *Content, room *Room, guardians []Guardian, rg RoomGuardian, battleID, damage, respawnID int64) []row {
	out := []row{}
	var g Guardian
	found := false
	for _, x := range guardians {
		if x.ID == rg.GuardianID {
			g, found = x, true
		}
	}
	if !found {
		return out
	}
	diff := difficultyOf(c, room.Difficulty)
	hpMod, atkMod, defMod, recMod := diff.OutpostHP, diff.OutpostAtk, diff.OutpostDef, diff.OutpostRec
	if rg.Type == GuardBoss {
		hpMod, atkMod, defMod, recMod = diff.BossHP, diff.BossAtk, diff.BossDef, diff.BossRec
	}
	st, _ := c.StatAt(g.Group, g.Level)
	for i, p := range c.PartsOf(g.Group) {
		hp := scale(st.HP, hpMod)
		if !p.Main {
			hp /= 2
		}
		now := hp
		if p.Main || damage >= 1<<62 {
			now = max(hp-damage, 0)
		}
		out = append(out, row{"9jKlw91z": i64(battleID*10 + int64(i) + 1), "8b6adw7h": i64(battleID),
			"BoXxssPt": i64(rg.ID*10 + int64(i) + 1), "e7DK0FQT": i64(now), "3WMz78t6": i64(hp),
			"67CApcti": i64(scale(st.Atk, atkMod)), "q08xLEsy": i64(scale(st.Def, defMod)),
			"PWXu25cg": i64(scale(st.Rec, recMod)), "da8bA15j": i64(respawnID)})
	}
	return out
}

// RoomScore returns the BCP of a room for the match (all its battles).
func RoomScore(ctx context.Context, d db.Database, roomID int64) (int64, error) {
	r, err := d.Exec(ctx, "SELECT COALESCE(SUM(bcp), 0) AS n FROM guild_raid_battle_log WHERE room_id = $1;", roomID)
	if err != nil || r.Len() == 0 {
		return 0, err
	}
	return r.Front().Int64("n"), nil
}

// BattleResult is the end of a map battle. BCP is the total; the score screen shows it as Base
// plus the victory and boss damage bonuses, which it adds itself (seen on the emulator:
// TPR79fyI 501 with 100 and 1 in bonuses showed 602).
type BattleResult struct {
	BCP, BossDamage int64
	Base            int64  // BCP excluding bonuses (TPR79fyI)
	VictoryBonus    int64  // kyCa5qvm
	DamageBonus     int64  // i5SNyDli
	Kind            string // BOSS, OUTPOST or ""
	Victory         bool
}

// RecordBattle records a battle (guild_raid_battle_log log) and its battle points (BCP).
// Invented (the wiki gives no scale): 100 BCP for a victory, 200 for capturing an outpost, 500
// against the boss, plus one BCP per 1,000 damage to the boss; the victory counts for 100 in
// the victory bonus, the rest in the base.
func RecordBattle(ctx context.Context, tx db.Database, roomID int64, userID string, slot int64, point int32,
	kind string, victory bool, damage, now int64, mult float64) (BattleResult, error) {
	res := ScoreBattle(kind, victory, damage, mult)
	_, err := tx.Exec(ctx, "INSERT INTO guild_raid_battle_log (room_id, user_id, slot, map_point, kind, victory, boss_damage, bcp, created_at)"+
		" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);", roomID, userID, slot, point, kind, b01(victory), damage, res.BCP, now)
	return res, err
}

// GhostRoomID returns the ghost rival room of a room.
func GhostRoomID(room int64) int64 { return 1_000_000_000 + room }

// Keys of the guardians in battle.
const (
	GroupBattleGuardian     = "9b7aDa71" // GuildRaidBattleGuardianResponse
	GroupBattleGuardianPart = "yDa71iOw" // GuildRaidBattleGuardianPartResponse
)

// DefaultCamp returns the first camp of the first map, or 0.
func (c *Content) DefaultCamp() int32 {
	for _, m := range c.Raid.Maps {
		for _, p := range m.Points {
			if p.Type == "CAMP" {
				return p.ID
			}
		}
	}
	return 0
}

// IsCamp: is the point a camp of the map?
func IsCamp(c *Content, mapID, point int32) bool {
	m, _ := c.MapOf(mapID)
	for _, p := range m.Points {
		if p.ID == point {
			return p.Type == "CAMP"
		}
	}
	return false
}

// SetCamp sets the player's starting camp (a CAMP point of the map) in their room; 0: the
// first camp.
func SetCamp(ctx context.Context, tx db.Database, c *Content, mapID int32, rooms []Room, userID string, point int32) (string, error) {
	room := RoomOf(rooms, userID)
	if room == nil {
		return "You are not in a Room.", nil
	}
	m, _ := c.MapOf(mapID)
	if point == 0 {
		point = c.DefaultCamp()
	}
	for _, p := range m.Points {
		if p.ID == point && p.Type == "CAMP" {
			_, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET start_point = $1, now_point = $1 WHERE room_id = $2 AND user_id = $3;",
				point, room.ID, userID)
			return "", err
		}
	}
	return "Choose a camp.", nil
}

// MoveMember moves the player to a neighboring point, during the battle: a route of the map
// leaves from their current point toward to (or arrives there, if it goes both ways). It costs
// the MOVE action of the room's difficulty, FAST MOVE on a teleport route; the client also
// deducts these AP (GuildRaidFieldScene::connectEndCheck, deductAp). Non-empty why: the
// rejection.
func MoveMember(ctx context.Context, tx db.Database, c *Content, mapID int32, room *Room, userID string, to int32, now int64) (string, error) {
	var me *RoomMember
	for i := range room.Members {
		if room.Members[i].UserID == userID {
			me = &room.Members[i]
		}
	}
	if me == nil {
		return "You are not in a Room.", nil
	}
	from := me.NowPoint
	if from == 0 {
		from = me.StartPoint
	}
	if from == 0 {
		from = c.DefaultCamp()
	}
	m, _ := c.MapOf(mapID)
	action := ""
	for _, r := range m.Routes {
		if (r.From == from && r.To == to) || (r.TwoWay && r.From == to && r.To == from) {
			action = ActionMove
			if r.Teleport {
				action = ActionFastMove
			}
			break
		}
	}
	if action == "" {
		return "You can't move there.", nil
	}
	cost := c.ActionCost(room.Difficulty, action, 1)
	if me.ActionPoints < cost {
		return fmt.Sprintf("Out of AP (You need %dAP to move)", cost), nil
	}
	// A member at full AP starts counting their regeneration again now ($n bound in the
	// order they appear).
	_, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET ap_at = CASE WHEN action_points >= $1 THEN $2 ELSE ap_at END,"+
		" now_point = $3, action_points = action_points - $4 WHERE room_id = $5 AND user_id = $6;",
		defaultMaxActionPoints, now, to, cost, room.ID, userID)
	return "", err
}
