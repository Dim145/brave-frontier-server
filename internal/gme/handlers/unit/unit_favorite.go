package unit

// Port of gme/handlers/UnitFavorite.cpp: UnitFavorite (3kcmQy7B), the units' locks
// (favorites). The request is the client's WHOLE favorites list: a missing unit has been
// removed. It also carries each unit's artwork (2pAyFjmZ: 2 = alternative artwork), kept
// only if the player has unlocked it. The response returns the entries and the complete
// helper lists.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("UnitFavorite", UnitFavorite) }

// UnitFavorite is HANDLEF(UnitFavorite).
func UnitFavorite(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UnitFavoriteReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		fmte := err.Error()
		logWarn("UnitFavorite: parse error, nothing changed: " + fmte)
		return handlers.Error("Deserialization error", fmte), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// One transaction: clear everything, then set the listed flags.
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	if _, err := guard(tx, func() (*handlers.HandleResult, error) {
		if _, err := tx.Exec(ctx,
			"UPDATE user_units SET favorite_flg = 0, unit_img_type = 0"+
				" WHERE user_id = $1 AND (favorite_flg <> 0 OR unit_img_type <> 0);",
			identity.UserID); err != nil {
			return nil, err
		}
		for _, e := range req.Entries {
			favorite := int32(0)
			if e.Favorite != 0 {
				favorite = 1
			}
			if _, err := tx.Exec(ctx,
				"UPDATE user_units SET favorite_flg = $1,"+
					" unit_img_type = CASE WHEN $2 = 2 AND EXISTS (SELECT 1 FROM user_unit_alt_art a"+
					"  WHERE a.user_id = $3 AND a.unit_id = CAST(user_units.unit_id AS INTEGER)) THEN 2 ELSE 0 END"+
					" WHERE user_id = $3 AND user_unit_id = $4;",
				favorite, int32(e.UnitImgType), identity.UserID, int32(e.UserUnitID)); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}); err != nil {
		return handlers.HandleResult{}, err
	}

	favourites, altArt := 0, 0
	for _, e := range req.Entries {
		if e.Favorite != 0 {
			favourites++
		}
		if e.UnitImgType == 2 {
			altArt++
		}
	}
	logInfo("UnitFavorite: " + identity.UserID + " now has " + itoa(favourites) +
		" favourite unit(s), " + itoa(altArt) + " on alternate art (" + itoa(len(req.Entries)) + " listed)")

	resp := packets.UnitFavoriteResp{Entries: req.Entries}
	// The helper choice shows favorite units as the player's own cards: refreshed here
	// (in the still-open transaction, like the C++).
	if err := helperLists(ctx, tx, identity, &resp.HelperList, &resp.HelperFriends); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.SuccessPacket(&resp), nil
}
