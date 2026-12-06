package inventory

// Port of gme/handlers/TownFacilityUpdate.cpp: TownFacilityUpdate (8v43tz7g), sent when the
// player confirms a batch of facility and tile upgrades. The client sends the COMPLETE
// wanted state of all facilities and tiles, plus the total karma injected; the server saves
// it (level AND karma accumulated towards the next level) and debits the karma. The response
// carries the two lists the client cannot recompute: the crafting menu and the tile state,
// plus the header.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("TownFacilityUpdate", TownFacilityUpdate) }

// TownFacilityUpdate is HANDLEF(TownFacilityUpdate).
func TownFacilityUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("TownFacilityUpdate: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.TownFacilityUpdateReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("TownFacilityUpdate: parse error: " + err.Error())
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := identity.UserID
	karmaCost := int64(req.KarmaPayment.Karma)

	var buffer string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchStd(func() error {
		// The level AND the accumulated karma of each facility, in one query (UPSERT: the
		// first update may come before provisionTown).
		if len(req.Facilities) > 0 {
			sql := "INSERT INTO user_town_facilities (user_id, facility_id, lv, karma) VALUES "
			for i, f := range req.Facilities {
				if i > 0 {
					sql += ","
				}
				sql += "('" + userID + "'," + itoa(int32(f.FacilityID)) + "," +
					itoa(int32(f.Lv)) + "," + itoa(max(int32(f.Karma), 0)) + ")"
			}
			sql += " ON CONFLICT(user_id, facility_id) DO UPDATE SET" +
				" lv=excluded.lv, karma=excluded.karma;"
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}

		// Likewise for the resource tiles.
		if len(req.Locations) > 0 {
			sql := "INSERT INTO user_town_locations (user_id, location_id, lv, karma) VALUES "
			for i, l := range req.Locations {
				if i > 0 {
					sql += ","
				}
				sql += "('" + userID + "'," + itoa(int32(l.LocationID)) + "," +
					itoa(int32(l.Lv)) + "," + itoa(max(int32(l.Karma), 0)) + ")"
			}
			sql += " ON CONFLICT(user_id, location_id) DO UPDATE SET" +
				" lv=excluded.lv, karma=excluded.karma;"
			if _, err := tx.Exec(ctx, sql); err != nil {
				return err
			}
		}

		// The capped payment, with the real debit counted.
		balance, err := tx.Exec(ctx, "SELECT karma FROM user_info WHERE id=$1;", userID)
		if err != nil {
			return err
		}
		spent := min(max(karmaCost, 0), max(balance.At(0).Int64("karma"), 0))
		if spent > 0 {
			if _, err := tx.Exec(ctx, "UPDATE user_info SET karma=karma-$1 WHERE id=$2;", spent, userID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_team_archive (user_id,karma_use) VALUES ($1,$2)"+
					" ON CONFLICT(user_id) DO UPDATE SET karma_use=karma_use+excluded.karma_use;", userID, spent); err != nil {
				return err
			}
		}

		// The two lists that the upgrade has just made wrong, and the header.
		var resp packets.TownFacilityUpdateResp
		cleared, err := clearedMissionSet(ctx, tx, identity)
		if err != nil {
			return err
		}
		if resp.PermitReceipes, err = gme.Town.PermittedRecipes(ctx, tx, identity, cleared); err != nil {
			return err
		}
		var unusedInfo []packets.UserTownLocationInfo
		if err := gme.Town.LocationState(ctx, tx, identity, cleared, &unusedInfo, &resp.TownLocationDetail); err != nil {
			return err
		}
		team, err := gme.GetTeamInfo(ctx, tx, identity)
		if err != nil {
			return err
		}
		teamInfo, err := team.NonEmpty()
		if err != nil {
			return err
		}
		resp.TeamInfo = &teamInfo

		buffer = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		_ = tx.Rollback()
		return handlers.Error("Town upgrade failed", what(err)), nil
	}
	return handlers.Success(buffer), nil
}
