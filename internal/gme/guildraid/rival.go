package guildraid

import (
	"context"
	"sort"

	"bfserver/internal/db"
)

// Rival of a room (batch R9). Maintainer decision: other guilds or ghosts, as chosen. During a
// match, the guilds that have rooms in it pair up two by two by id; their rooms, in opening
// order. A guild or room without a counterpart, or a GhostOnly season, faces the ghost: the
// reflection of its own guardians.

// Rival is the rival of a room. Room nil: the ghost.
type Rival struct {
	Room       *Room
	GuildID    int32
	GuildName  string
	GuildArtID int32
	Guardians  []Guardian // guardians of the rival guild (empty for the ghost)
}

// Ghost: is the rival the ghost?
func (r Rival) Ghost() bool { return r.Room == nil }

// outpostCooldownSeconds: a captured outpost cannot be recaptured for 15 minutes (wiki).
const outpostCooldownSeconds = 15 * 60

// FindRival returns the rival of room room of guild guildID during match k.
func FindRival(ctx context.Context, d db.Database, c *Content, guildID int32, k MatchKey, room *Room, ghostOnly bool) (Rival, error) {
	if room == nil || ghostOnly {
		return Rival{}, nil
	}
	rows, err := d.Exec(ctx, "SELECT DISTINCT guild_id FROM guild_raid_rooms WHERE season_id = $1 AND round_id = $2 AND match_id = $3;",
		k.Season, k.Round, k.Match)
	if err != nil {
		return Rival{}, err
	}
	var guilds []int32
	for _, r := range rows.Rows() {
		guilds = append(guilds, r.Int32("guild_id"))
	}
	sort.Slice(guilds, func(a, b int) bool { return guilds[a] < guilds[b] })
	rivalGuild := int32(0)
	for i, g := range guilds {
		if g != guildID {
			continue
		}
		if i%2 == 0 && i+1 < len(guilds) {
			rivalGuild = guilds[i+1]
		} else if i%2 == 1 {
			rivalGuild = guilds[i-1]
		}
	}
	if rivalGuild == 0 {
		return Rival{}, nil
	}
	ours, err := LoadRooms(ctx, d, guildID, k)
	if err != nil {
		return Rival{}, err
	}
	theirs, err := LoadRooms(ctx, d, rivalGuild, k)
	if err != nil {
		return Rival{}, err
	}
	for i := range ours {
		if ours[i].ID != room.ID {
			continue
		}
		if i >= len(theirs) {
			return Rival{}, nil
		}
		out := Rival{Room: &theirs[i], GuildID: rivalGuild}
		if g, err := d.Exec(ctx, "SELECT name, guild_art_id FROM user_guilds WHERE guild_id = $1;", rivalGuild); err == nil && g.Len() > 0 {
			out.GuildName, out.GuildArtID = g.Front().String("name"), g.Front().Int32("guild_art_id")
		}
		st, err := LoadResearch(ctx, d, c, rivalGuild, 1, "", 0)
		if err != nil {
			return Rival{}, err
		}
		out.Guardians = st.Guardians
		return out, nil
	}
	return Rival{}, nil
}

// BossBattleID returns the battle guardian id (8b6adw7h, SP29fLtH) of the rival boss: that of
// the rival room, or the ghost of the room itself.
func BossBattleID(own *Room, rival Rival) int64 {
	if rival.Ghost() {
		return GhostRoomID(own.ID)
	}
	return GhostRoomID(rival.Room.ID)
}

// RivalRoomID returns the rival room on the map (8VYd6xSX): the real one, or the ghost room.
func RivalRoomID(own *Room, rival Rival) int64 {
	if rival.Ghost() {
		return GhostRoomID(own.ID)
	}
	return rival.Room.ID
}

// DefenderID returns the battle guardian id of the defender of an outpost held by a room (the
// client reads it as an int: below 2^31).
func DefenderID(room int64, point int32) int64 { return 1_500_000_000 + room*100 + int64(point) }

// OutpostCaptures returns the time of the last capture of each outpost by a room during the
// battle hour.
func OutpostCaptures(ctx context.Context, d db.Database, roomID, slot int64) (map[int32]int64, error) {
	out := map[int32]int64{}
	if roomID == 0 {
		return out, nil
	}
	rows, err := d.Exec(ctx, "SELECT map_point, MAX(created_at) AS at FROM guild_raid_battle_log WHERE room_id = $1 AND slot = $2"+
		" AND kind = 'OUTPOST' AND victory = 1 GROUP BY map_point;", roomID, slot)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		out[r.Int32("map_point")] = r.Int64("at")
	}
	return out, nil
}

// defender returns the room guardian that defends a room's outposts: its outpost guardian
// (MINI), failing that its boss.
func defender(room *Room) (RoomGuardian, bool) {
	var boss RoomGuardian
	found := false
	for _, rg := range room.Guardians {
		if rg.Type == GuardMini {
			return rg, true
		}
		if rg.Type == GuardBoss {
			boss, found = rg, true
		}
	}
	return boss, found
}

// RivalRoomGuardianRows returns the guardians of the rival room (71ocHdQe, 3quwOva9), which the
// client looks up to build its monsters (GuildUtils::createMonsterMstForBattleGuardian); nothing
// for the ghost, which reflects the guardians of the room itself.
func RivalRoomGuardianRows(c *Content, k MatchKey, rival Rival) (groups, parts []row) {
	if rival.Ghost() {
		return nil, nil
	}
	g := RoomGroups(c, k, []Room{*rival.Room}, nil, rival.Guardians, 0)
	groups, _ = g[GroupRoomGuardGroup].([]row)
	parts, _ = g[GroupRoomGuardPart].([]row)
	return groups, parts
}
