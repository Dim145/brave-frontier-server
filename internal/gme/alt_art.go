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

// AltArtWithdrawal is the deletion of a species' alternate artwork (workshop lots AA4 and AA5,
// docs/web/workshop.md § "Alternate artwork"): its holders lose it; those who bought it through
// Merit Shop offer Offer may get the points back (Price per purchase), and every holder may get a
// gift in their Presents box (GiftType, a present_type; 0: none).
type AltArtWithdrawal struct {
	Unit      int32
	Offer     int32 // 0: no offer
	Price     int64
	Refund    bool
	GiftType  int32
	GiftCount int32
	GiftText  string
}

// AltArtWithdrawn is what a withdrawal did.
type AltArtWithdrawn struct {
	Holders  int   // players who lost the artwork
	Units    int64 // their units set back to the ordinary artwork
	Refunded int   // players refunded
	Points   int64 // Merit points given back (before the 999,999 cap)
	Gifted   []string
}

// AltArtHolders returns the players who hold the alternate artwork of species unit, and for those
// who bought it through offer, their number of purchases.
func AltArtHolders(ctx context.Context, database db.Database, unit, offer int32) (holders []string, bought map[string]int64, err error) {
	res, err := database.Exec(ctx, "SELECT user_id FROM user_unit_alt_art WHERE unit_id = $1 ORDER BY user_id;", unit)
	if err != nil {
		return nil, nil, err
	}
	held := map[string]bool{}
	for i := range res.Len() {
		id := res.At(i).String("user_id")
		holders = append(holders, id)
		held[id] = true
	}
	bought = map[string]int64{}
	if offer == 0 || len(holders) == 0 {
		return holders, bought, nil
	}
	res, err = database.Exec(ctx, "SELECT user_id, count FROM user_achievement_trades WHERE trade_id = $1 AND count > 0;", offer)
	if err != nil {
		return nil, nil, err
	}
	for i := range res.Len() {
		r := res.At(i)
		if id := r.String("user_id"); held[id] {
			bought[id] += r.Int64("count")
		}
	}
	return holders, bought, nil
}

// WithdrawAltArt applies w in transaction tx: the unlock rows of the species go, the holders'
// units of the species show the ordinary artwork again, the buyers are refunded (their purchase
// records of the offer go, so that a later refund cannot pay twice) and the holders get the gift.
// The client learns it from the next unit dictionary and the next login.
func WithdrawAltArt(ctx context.Context, tx *db.Tx, w AltArtWithdrawal) (out AltArtWithdrawn, err error) {
	holders, bought, err := AltArtHolders(ctx, tx, w.Unit, w.Offer)
	if err != nil {
		return out, err
	}
	out.Holders = len(holders)
	if len(holders) == 0 {
		return out, nil
	}
	if _, err := tx.Exec(ctx, "DELETE FROM user_unit_alt_art WHERE unit_id = $1;", w.Unit); err != nil {
		return out, err
	}
	reset, err := tx.Exec(ctx, "UPDATE user_units SET unit_img_type = 0 WHERE CAST(unit_id AS INTEGER) = $1 AND unit_img_type <> 0;", w.Unit)
	if err != nil {
		return out, err
	}
	out.Units = reset.AffectedRows()
	for _, id := range holders {
		if n := bought[id]; w.Refund && n > 0 && w.Price > 0 {
			points := n * w.Price
			if _, err := tx.Exec(ctx, "UPDATE user_info SET achieve_point = MIN(achieve_point + $1, 999999) WHERE id = $2;", points, id); err != nil {
				return out, err
			}
			if _, err := tx.Exec(ctx, "DELETE FROM user_achievement_trades WHERE user_id = $1 AND trade_id = $2;", id, w.Offer); err != nil {
				return out, err
			}
			out.Refunded++
			out.Points += points
		}
		if w.GiftType != 0 && w.GiftCount > 0 {
			res, err := tx.Exec(ctx, "SELECT gumi_user_id FROM user_info WHERE id = $1;", id)
			if err != nil {
				return out, err
			}
			if res.Empty() {
				continue
			}
			identity := UserIdentity{GumiUserID: res.At(0).String("gumi_user_id"), UserID: id}
			if err := AddUserPresent(ctx, tx, identity, w.GiftType, "", w.GiftCount, 0, w.GiftText, 0); err != nil {
				return out, err
			}
			out.Gifted = append(out.Gifted, id)
		}
	}
	return out, nil
}
