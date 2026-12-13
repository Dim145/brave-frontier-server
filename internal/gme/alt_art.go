package gme

// Alternate artworks of the units (a private study). A species has one
// when its unit_mst row carries the five "Ext" frames (ExtHomeImgPos, ExtDetailImgPos,
// ExtConfirmImgPos, ExtSummonImgPos, ExtSkillCutinImgPos): the client then places
// unit_ills_full_<id>_2.png, unit_ills_battle_<id>_2.png and unit_ills_thum_<id>_2.png with
// them. The battle sprites do not change. A player unlocks the artwork of a species (a row of
// user_unit_alt_art, which LoadUnitDictionary turns into the dictionary's flag); each of their
// units of that species then shows it when its unit_img_type is 2.

import (
	"context"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// UnitImgTypeAlt is the unit_img_type of a unit that shows its alternate artwork (the client
// appends "_2" to the artwork, portrait and thumbnail names).
const UnitImgTypeAlt = 2

// UnitHasAltArt reports whether the unit_mst row gives the species an alternate artwork (one of
// its five alternate frames is filled).
func UnitHasAltArt(m *packets.UnitMst) bool {
	for _, v := range []string{m.ExtHomeImgPos, m.ExtDetailImgPos, m.ExtConfirmImgPos, m.ExtSummonImgPos, m.ExtSkillCutinImgPos} {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// AltArtUnitIDs returns the species that have an alternate artwork, in unit_mst order (the
// effective table, overlay and published units included).
func AltArtUnitIDs() []int32 {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	var out []int32
	seen := map[int32]bool{}
	rows := c.UnitMst()
	for i := range rows {
		id := int32(rows[i].ID)
		if seen[id] {
			continue
		}
		seen[id] = true
		if UnitHasAltArt(&rows[i]) {
			out = append(out, id)
		}
	}
	return out
}

// UnlockAltArt unlocks the alternate artwork of species unitID for the player (a row of
// user_unit_alt_art, like the Merit Shop's reward type 15). It reports whether the row is new.
// The client learns it from the next unit dictionary (login, end of a mission, summon).
func UnlockAltArt(ctx context.Context, database db.Database, userID string, unitID uint32) (bool, error) {
	res, err := database.Exec(ctx,
		"INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ($1, $2) ON CONFLICT(user_id, unit_id) DO NOTHING;",
		userID, unitID)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() > 0, nil
}
