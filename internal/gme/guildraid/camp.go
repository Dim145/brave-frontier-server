package guildraid

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"bfserver/internal/db"
)

// Squads on the map (batch R8): HP kept from one battle to the next during a match, revival of a
// fallen squad, rest and instant revive (GuildShopUse). Client analysis: shared notes,
// raids-guilde-camp-spec.md. The wiki only says that resting (1 AP) restores part of the HP and
// revives fallen units with a little HP; the numbers are invented.
const (
	squadReviveSeconds = 30 * 60 // a fallen squad revives on its own after 30 minutes
	restHealPercent    = 30      // resting restores 30 % of max HP
	restRevivePercent  = 10      // and revives fallen units at 10 %
	instantReviveAP    = 5       // instant revive costs 5 AP (client button "Instant Revive 5AP"; maintainer decision)
)

// GuildShopUse actions (60IsqxDt).
const (
	ShopRest          = 100
	ShopInstantRevive = 102
)

// NextAPIn returns the seconds before the next AP (Wrefr6yA, GuildRaidRoomMember::setActionTimer);
// 0 at full AP.
func NextAPIn(ap int32, at, now int64) int64 {
	if ap >= defaultMaxActionPoints || at == 0 {
		return 0
	}
	return max(apRegenSeconds-(now-at)%apRegenSeconds, 0)
}

// parseRevive parses "t0,t1,t2" (revive_at); a missing or invalid field is 0.
func parseRevive(s string) [3]int64 {
	var out [3]int64
	for i, f := range strings.Split(s, ",") {
		if i < 3 {
			out[i], _ = strconv.ParseInt(strings.TrimSpace(f), 10, 64)
		}
	}
	return out
}

func formatRevive(r [3]int64) string {
	return fmt.Sprintf("%d,%d,%d", r[0], r[1], r[2])
}

// reviveRemaining returns jziKq19b (GuildRaidRoomMember::setReviveDuration), the seconds before
// each squad's revival, "d0,d1,d2". The client counts them down from reception and asks for the
// state again (GuildCampRequest −1) at 0: it is a duration, never a constant.
func reviveRemaining(r [3]int64, now int64) string {
	var d [3]int64
	for i, t := range r {
		if t > now {
			d[i] = t - now
		}
	}
	return formatRevive(d)
}

// LoadUnitHP returns the kept HP of a player's units in a room (missing: full HP).
func LoadUnitHP(ctx context.Context, d db.Database, roomID int64, userID string) (map[int64]int64, error) {
	out := map[int64]int64{}
	if roomID == 0 {
		return out, nil
	}
	rows, err := d.Exec(ctx, "SELECT user_unit_id, hp FROM guild_raid_unit_hp WHERE room_id = $1 AND user_id = $2;", roomID, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		out[r.Int64("user_unit_id")] = r.Int64("hp")
	}
	return out, nil
}

// UnitHP is the HP of a unit of the active squad, according to the client.
type UnitHP struct {
	UserUnitID int64
	HP         int64
}

// member returns the member userID of the room, or nil.
func (r *Room) member(userID string) *RoomMember {
	for i := range r.Members {
		if r.Members[i].UserID == userID {
			return &r.Members[i]
		}
	}
	return nil
}

func validDeck(deck int32) bool { return deck >= 0 && deck <= 2 }

// deckUnits returns the units of one of the player's squads.
func deckUnits(ctx context.Context, d db.Database, userID string, deck int32) ([]int64, error) {
	slots, err := LoadSquads(ctx, d, userID)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, s := range slots {
		if s.Deck == deck {
			out = append(out, s.UserUnitID)
		}
	}
	return out, nil
}

// SaveSquadHP keeps the HP of the active squad sent by the client at the end of a turn and at the
// end of a battle (GuildRaidBattleProgressRequest, IxiGlf2f). Units of other squads or of friends
// are ignored. All at 0: the squad falls and will revive on its own in 30 minutes.
func SaveSquadHP(ctx context.Context, tx db.Database, room *Room, userID string, units []UnitHP, now int64) error {
	m := room.member(userID)
	if m == nil || !validDeck(m.DeckNum) {
		return nil
	}
	ids, err := deckUnits(ctx, tx, userID, m.DeckNum)
	if err != nil || len(ids) == 0 {
		return err
	}
	mine := map[int64]bool{}
	for _, id := range ids {
		mine[id] = true
	}
	seen := 0
	for _, u := range units {
		if !mine[u.UserUnitID] {
			continue
		}
		seen++
		if _, err := tx.Exec(ctx, "INSERT OR REPLACE INTO guild_raid_unit_hp (room_id, user_id, user_unit_id, hp) VALUES ($1, $2, $3, $4);",
			room.ID, userID, u.UserUnitID, max(u.HP, 0)); err != nil {
			return err
		}
	}
	if seen == 0 {
		return nil
	}
	hp, err := LoadUnitHP(ctx, tx, room.ID, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if v, ok := hp[id]; !ok || v > 0 {
			return nil
		}
	}
	if m.ReviveAt[m.DeckNum] > now {
		return nil
	}
	m.ReviveAt[m.DeckNum] = now + squadReviveSeconds
	_, err = tx.Exec(ctx, "UPDATE guild_raid_room_members SET revive_at = $1 WHERE room_id = $2 AND user_id = $3;",
		formatRevive(m.ReviveAt), room.ID, userID)
	return err
}

// ApplyRevives: squads whose revival time has passed revive, at full HP (called on every raid
// request, like the AP regeneration).
func ApplyRevives(ctx context.Context, d db.Database, guildID int32, k MatchKey, now int64) error {
	rooms, err := LoadRooms(ctx, d, guildID, k)
	if err != nil {
		return err
	}
	for ri := range rooms {
		for _, m := range rooms[ri].Members {
			changed := false
			for deck, t := range m.ReviveAt {
				if t == 0 || t > now {
					continue
				}
				if err := healDeck(ctx, d, &rooms[ri], m.UserID, int32(deck), 100, 100); err != nil {
					return err
				}
				m.ReviveAt[deck], changed = 0, true
			}
			if changed {
				if _, err := d.Exec(ctx, "UPDATE guild_raid_room_members SET revive_at = $1 WHERE room_id = $2 AND user_id = $3;",
					formatRevive(m.ReviveAt), rooms[ri].ID, m.UserID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// healDeck restores heal % of max HP to the standing units of the squad, and revives the fallen
// ones at revive % (100 and 100: full HP for all).
func healDeck(ctx context.Context, d db.Database, room *Room, userID string, deck int32, heal, revive int64) error {
	ids, err := deckUnits(ctx, d, userID, deck)
	if err != nil {
		return err
	}
	hp, err := LoadUnitHP(ctx, d, room.ID, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		cur, ok := hp[id]
		if !ok {
			continue // full HP
		}
		r, err := d.Exec(ctx, "SELECT base_hp + ext_hp AS hp FROM user_units WHERE user_id = $1 AND user_unit_id = $2;", userID, id)
		if err != nil {
			return err
		}
		if r.Len() == 0 {
			continue
		}
		full := r.Front().Int64("hp")
		next := cur + full*heal/100
		if cur <= 0 {
			next = full * revive / 100
		}
		if next >= full {
			_, err = d.Exec(ctx, "DELETE FROM guild_raid_unit_hp WHERE room_id = $1 AND user_id = $2 AND user_unit_id = $3;", room.ID, userID, id)
		} else {
			_, err = d.Exec(ctx, "UPDATE guild_raid_unit_hp SET hp = $1 WHERE room_id = $2 AND user_id = $3 AND user_unit_id = $4;",
				max(next, 1), room.ID, userID, id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ShopUse handles GuildShopUse (cXi7b58e): rest (100, the cost of the RECOVER action) or instant
// revive (102, 5 AP, as the client button says) of one of the player's squads (deck −1: the
// active squad). The client does not check AP: the rejection comes from here. Non-empty why: the
// rejection.
func ShopUse(ctx context.Context, tx db.Database, c *Content, room *Room, userID string, action, deck int32, now int64) (string, error) {
	m := room.member(userID)
	if m == nil {
		return "You are not in a Room.", nil
	}
	if deck < 0 {
		deck = m.DeckNum
	}
	if !validDeck(deck) {
		return "Choose a squad.", nil
	}
	switch action {
	case ShopRest:
		cost := c.ActionCost(room.Difficulty, ActionRecover, 1)
		if m.ActionPoints < cost {
			return fmt.Sprintf("Out of AP (You need %dAP to rest)", cost), nil
		}
		if err := healDeck(ctx, tx, room, userID, deck, restHealPercent, restRevivePercent); err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET ap_at = CASE WHEN action_points >= $1 THEN $2 ELSE ap_at END,"+
			" action_points = action_points - $3 WHERE room_id = $4 AND user_id = $5;",
			defaultMaxActionPoints, now, cost, room.ID, userID); err != nil {
			return "", err
		}
	case ShopInstantRevive:
		if m.ReviveAt[deck] <= now {
			return "This squad is not defeated.", nil
		}
		if m.ActionPoints < instantReviveAP {
			return fmt.Sprintf("Out of AP (You need %dAP to revive)", instantReviveAP), nil
		}
		if err := healDeck(ctx, tx, room, userID, deck, 100, 100); err != nil {
			return "", err
		}
		if _, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET ap_at = CASE WHEN action_points >= $1 THEN $2 ELSE ap_at END,"+
			" action_points = action_points - $3 WHERE room_id = $4 AND user_id = $5;",
			defaultMaxActionPoints, now, instantReviveAP, room.ID, userID); err != nil {
			return "", err
		}
	default:
		return "This item cannot be used.", nil
	}
	m.ReviveAt[deck] = 0
	_, err := tx.Exec(ctx, "UPDATE guild_raid_room_members SET revive_at = $1 WHERE room_id = $2 AND user_id = $3;",
		formatRevive(m.ReviveAt), room.ID, userID)
	return "", err
}
