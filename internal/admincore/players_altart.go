package admincore

// Alternate artworks of a player (batch AA2, docs/web/units.md § "Alternate artworks"): the
// species whose alternate artwork the player has unlocked (user_unit_alt_art, which the Merit
// Shop's reward type 15 writes and gme.LoadUnitDictionary turns into the dictionary's flag),
// with how many of their units show it (unit_img_type 2). Give and remove, like the other
// writes: game lock, audit in the transaction. The client learns the change from the next unit
// dictionary: login, end of a mission or summon.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// AltArt is an alternate artwork the player has unlocked.
type AltArt struct {
	UnitID int64
	Known  bool  // the species still has an alternate artwork in unit_mst (its five frames)
	Owned  int64 // the player's units of this species
	Shown  int64 // those of them that show it (unit_img_type 2)
}

// AltArtSpecies returns the species that have an alternate artwork (gme.AltArtUnitIDs), as
// int64.
func AltArtSpecies() []int64 {
	ids := gme.AltArtUnitIDs()
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return out
}

// PlayerAltArts returns the alternate artworks the player has unlocked, by species id.
func (s *Service) PlayerAltArts(ctx context.Context, id string) (out []AltArt, err error) {
	defer db.Recover(&err)
	if _, err := s.PlayerName(ctx, id); err != nil {
		return nil, err
	}
	return playerAltArts(ctx, s.db, id)
}

func playerAltArts(ctx context.Context, d db.Database, id string) ([]AltArt, error) {
	rows, err := d.Exec(ctx, "SELECT a.unit_id,"+
		" (SELECT COUNT(*) FROM user_units u WHERE u.user_id = a.user_id AND CAST(u.unit_id AS INTEGER) = a.unit_id) AS owned,"+
		" (SELECT COUNT(*) FROM user_units u WHERE u.user_id = a.user_id AND CAST(u.unit_id AS INTEGER) = a.unit_id"+
		"  AND u.unit_img_type = 2) AS shown"+
		" FROM user_unit_alt_art a WHERE a.user_id = $1 ORDER BY a.unit_id;", id)
	if err != nil {
		return nil, err
	}
	known := AltArtSpecies()
	out := make([]AltArt, 0, rows.Len())
	for _, r := range rows.Rows() {
		uid := r.Int64("unit_id")
		out = append(out, AltArt{UnitID: uid, Known: slices.Contains(known, uid), Owned: r.Int64("owned"), Shown: r.Int64("shown")})
	}
	return out, nil
}

// GiveAltArt unlocks the alternate artwork of species unitID for the player
// (players.altart.give). Rejected: a species without an alternate artwork, one already
// unlocked.
func (s *Service) GiveAltArt(ctx context.Context, actor Actor, id string, unitID int64, reason string) (err error) {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.altart.give", kind: "player", target: id,
		summary: tr.M("alternate artwork of unit %d given", unitID), after: map[string]any{"unit": unitID, "reason": reason}}
	if unitID <= 0 || unitID > 2147483647 || !slices.Contains(AltArtSpecies(), unitID) {
		err = invalid("no_alt_art", tr.M("unit %d has no alternate artwork (the five alternate frames of its unit_mst row)", unitID))
		s.refused(ctx, c, err)
		return err
	}
	return s.write(ctx, c, func(tx *db.Tx) error {
		identity, _, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		added, err := gme.UnlockAltArt(ctx, tx, identity.UserID, uint32(unitID))
		if err != nil {
			return err
		}
		if !added {
			return conflict("alt_art_owned", tr.M("the player already has the alternate artwork of unit %d", unitID))
		}
		return nil
	})
}

// AltArtRemoved is what removing an alternate artwork undid.
type AltArtRemoved struct {
	Units int64 // units of the species brought back to the ordinary artwork
}

// RemoveAltArt takes the alternate artwork of species unitID away from the player
// (players.altart.remove): the unlock row goes, and their units of that species show the
// ordinary artwork again. Rejected: an artwork the player does not have.
func (s *Service) RemoveAltArt(ctx context.Context, actor Actor, id string, unitID int64, reason string) (out AltArtRemoved, err error) {
	reason = truncate(reason, 200)
	c := &change{actor: actor, action: "players.altart.remove", kind: "player", target: id,
		summary: tr.M("alternate artwork of unit %d removed", unitID), after: map[string]any{"unit": unitID, "reason": reason}}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		if _, _, err := identityOf(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, "DELETE FROM user_unit_alt_art WHERE user_id = $1 AND unit_id = $2;", id, unitID)
		if err != nil {
			return err
		}
		if res.AffectedRows() == 0 {
			return conflict("alt_art_missing", tr.M("the player does not have the alternate artwork of unit %d", unitID))
		}
		reset, err := tx.Exec(ctx, "UPDATE user_units SET unit_img_type = 0"+
			" WHERE user_id = $1 AND CAST(unit_id AS INTEGER) = $2 AND unit_img_type <> 0;", id, unitID)
		if err != nil {
			return err
		}
		out.Units = reset.AffectedRows()
		c.after = map[string]any{"unit": unitID, "units_reset": out.Units, "reason": reason}
		return nil
	})
	return out, err
}
