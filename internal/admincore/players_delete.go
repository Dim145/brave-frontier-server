package admincore

// Complete deletion of a player (batch W4, Q12: owner only, after export;
// plan § 4.1). Order:
//  1. a successful export less than one hour old (audit log), otherwise rejection;
//  2. the guild is left through the game (social.LeaveGuild, its own transaction: a Guild
//     Master hands over or disbands the guild; the guild's own data, guildTables, goes with
//     a disbanded guild);
//  3. one transaction, with the game's write lock held: open raid rooms left
//     (raid.LeaveRoom: the room passes to another member or closes), guild raid rooms left
//     (guildraid.RemovePlayer: same rule, a room with a recorded score stays), mission helper chosen
//     by others reset (reinforce_user_id), the player's rows deleted table by table
//     (two-sided tables included), device session closed (token_hash to NULL, otherwise
//     "User ID mismatch" in a loop) and device row kept or deleted, user_info last,
//     audit row.
// What remains: the transfer traces, the place in the level 999 race, the arena and
// Colosseum battles where they defended, the closed raid rooms of which they were the
// master (with their missions), the guild raid battles (the match scores), the gift
// campaign traces and the audit log (playerTables, Kept).

import (
	"context"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/raid"
	"bfserver/internal/gme/social"
	"bfserver/internal/i18n"
)

// DeleteOptions holds the choices of the deletion.
type DeleteOptions struct {
	DropDevice bool // also delete the device row (otherwise: kept, session closed)
	Reason     string
}

// DeleteReport is what the deletion did.
type DeleteReport struct {
	Rows  map[string]int64 // deleted rows, by table (non-zero)
	Total int64
	Guild i18n.Msg // leaving the guild
	Rooms int      // raid rooms and guild raid rooms left
}

func guildOutcome(o social.GuildLeaveOutcome) i18n.Msg {
	switch o {
	case social.GuildLeaveLeft:
		return tr.N("guild left")
	case social.GuildLeaveHandedOver:
		return tr.N("guild left, leadership handed to another member")
	case social.GuildLeaveDissolved:
		return tr.N("guild disbanded (last member)")
	}
	return tr.N("no guild")
}

// DeletePlayer deletes a player and their rows; players.delete.
func (s *Service) DeletePlayer(ctx context.Context, actor Actor, id string, opt DeleteOptions) (rep DeleteReport, err error) {
	reason := truncate(opt.Reason, 200)
	device := tr.N("kept (session closed)")
	if opt.DropDevice {
		device = tr.N("deleted")
	}
	c := &change{actor: actor, action: "players.delete", kind: "player", target: id, summary: tr.N("deletion requested"),
		after: map[string]any{"device": device, "reason": reason}}
	rep.Rows = map[string]int64{}
	if _, err = s.PlayerName(ctx, id); err != nil {
		s.refused(ctx, c, err)
		return rep, err
	}
	last, err := s.LastExport(ctx, id)
	if err != nil {
		s.refused(ctx, c, err)
		return rep, err
	}
	if last == 0 || s.now().Unix()-last > int64(ExportFreshness/time.Second) {
		err = &Error{StatusConflict, "export_required", tr.N("export the player first: the deletion requires an export less than one hour old")}
		s.refused(ctx, c, err)
		return rep, err
	}
	// The guild before leaving it: its own data goes if the departure disbands it.
	guild, inGuild, err := social.GuildOfUser(ctx, s.db, id)
	if err != nil {
		s.refused(ctx, c, err)
		return rep, err
	}
	outcome, err := social.LeaveGuild(ctx, s.db, id)
	if err != nil {
		s.refused(ctx, c, err)
		return rep, err
	}
	rep.Guild = guildOutcome(outcome)
	err = s.write(ctx, c, func(tx *db.Tx) error {
		info, err := tx.Exec(ctx, "SELECT username, COALESCE(friend_id, '') AS friend_id, level, gumi_user_id FROM user_info WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if info.Empty() {
			return ErrNoPlayer
		}
		gumi := info.At(0).String("gumi_user_id")
		c.before = map[string]any{"name": info.At(0).String("username"), "friend_id": info.At(0).String("friend_id"),
			"level": info.At(0).Int64("level"), "export": last}
		// Open raid rooms: the game leaves them like a departure (master replaced, room
		// closed by the last one).
		rooms, err := tx.Exec(ctx,
			"SELECT m.room_id AS room_id FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
				" WHERE m.user_id = $1 AND m.kicked = 0 AND r.status <> $2 ORDER BY m.room_id;", id, raid.KRoomClosed)
		if err != nil {
			return err
		}
		for _, r := range rooms.Rows() {
			if err := raid.LeaveRoom(ctx, tx, id, r.String("room_id")); err != nil {
				return err
			}
			rep.Rooms++
		}
		// Guild raid rooms (X18): left like a departure, a room with a recorded score stays.
		gr, err := guildraid.RemovePlayer(ctx, tx, id)
		if err != nil {
			return err
		}
		rep.Rooms += gr
		if inGuild && outcome == social.GuildLeaveDissolved {
			for _, t := range guildTables {
				res, err := tx.Exec(ctx, t.Delete, guild.GuildID)
				if err != nil {
					return err
				}
				if n := res.AffectedRows(); n > 0 {
					rep.Rows[t.Name] += n
					rep.Total += n
				}
			}
		}
		if _, err := tx.Exec(ctx, "UPDATE user_info SET reinforce_user_id = '' WHERE reinforce_user_id = $1 AND id <> $1;", id); err != nil {
			return err
		}
		for _, t := range playerTables[1:] { // user_info last
			if t.Delete == "" {
				continue
			}
			res, err := tx.Exec(ctx, t.Delete, id)
			if err != nil {
				return err
			}
			if n := res.AffectedRows(); n > 0 {
				rep.Rows[t.Name] += n
				rep.Total += n
			}
		}
		if opt.DropDevice {
			res, err := tx.Exec(ctx, "DELETE FROM gumi_live_users WHERE id = $1;", gumi)
			if err != nil {
				return err
			}
			if n := res.AffectedRows(); n > 0 {
				rep.Rows["gumi_live_users"] = n
				rep.Total += n
			}
		} else if _, err := tx.Exec(ctx, "UPDATE gumi_live_users SET token_hash=NULL WHERE id=$1;", gumi); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, playerTables[0].Delete, id)
		if err != nil {
			return err
		}
		rep.Rows["user_info"] = res.AffectedRows()
		rep.Total += res.AffectedRows()
		c.summary = tr.M("player deleted: %d rows; %s; device %s", rep.Total, rep.Guild, device)
		c.after = map[string]any{"rows": rep.Rows, "total": rep.Total, "guild": rep.Guild, "raid_rooms": rep.Rooms,
			"device": device, "reason": reason}
		return nil
	})
	return rep, err
}
