package unit

// Port of gme/handlers/DbbBond.cpp: DbbBond (0EtanubR / Tr7dR4dR), bonds two units for a
// Dual Brave Burst, or unbonds the pair (deKa4iva: 1 bond, 2 unbond). A bond is free; its
// rank is the one the server stored for the DBB (never the request's). Both DBB slots must
// be open (golem fused).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

func init() { handlers.Register("DbbBond", DbbBond) }

// DbbBond is HANDLEF(DbbBond).
func DbbBond(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.DbbBondReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("DbbBond: parse error: " + err.Error())
	}
	if len(req.Nodes) == 0 {
		return handlers.Error("Invalid bond request", "no units named"), nil
	}

	node := req.Nodes[0]
	mainUnitID, subUnitID := int32(node.MainUnitID), int32(node.SubUnitID)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	unbond := int32(node.BondType) == 2

	var resp packets.DbbBondResp
	resp.SignalKey.Key = "5EdKHavF"
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		if unbond {
			// Unbonded from either side.
			dropped, err := tx.Exec(ctx,
				"DELETE FROM user_unit_dbb WHERE user_id = $1"+
					" AND (user_unit_id = $2 OR bonded_user_unit_id = $2"+
					"      OR user_unit_id = $3 OR bonded_user_unit_id = $3)"+
					" RETURNING user_unit_id;",
				identity.UserID, mainUnitID, subUnitID)
			if err != nil {
				return nil, err
			}
			if dropped.Empty() {
				_ = tx.Rollback()
				return result(handlers.Error("Invalid bond request", "those units are not bonded"))
			}
			logInfo("DbbBond: " + identity.UserID + " released " +
				itoa(mainUnitID) + " / " + itoa(subUnitID))
		} else {
			// Both units belong to the player, and a pair of species the catalogue names.
			owned, err := tx.Exec(ctx,
				"SELECT user_unit_id, unit_id, dbb_unlocked FROM user_units"+
					" WHERE user_id = $1 AND user_unit_id IN ($2, $3);",
				identity.UserID, mainUnitID, subUnitID)
			if err != nil {
				return nil, err
			}
			if owned.Len() != 2 || mainUnitID == subUnitID {
				_ = tx.Rollback()
				return result(handlers.Error("Invalid bond request", "unit not owned"))
			}
			var mainSpecies, subSpecies string
			for _, row := range owned.Rows() {
				if row.Int32("user_unit_id") == mainUnitID {
					mainSpecies = row.String("unit_id")
				} else {
					subSpecies = row.String("unit_id")
				}
			}

			// BOTH SLOTS MUST BE OPEN (golem of the fused element).
			var locked []int32
			for _, row := range owned.Rows() {
				if row.Int32("dbb_unlocked") == 0 {
					locked = append(locked, row.Int32("user_unit_id"))
				}
			}
			if len(locked) > 0 {
				_ = tx.Rollback()
				which := ""
				for _, id := range locked {
					if which != "" {
						which += ", "
					}
					which += itoa(id)
				}
				logInfo("DbbBond: " + identity.UserID +
					" tried to bond with an unopened DBB slot on unit(s) " + which)
				return result(handlers.Error("Invalid bond request",
					"fuse an Elemental Golem of the unit's own element first (unit "+which+")"))
			}

			dbbID := ginventory.DbbIDForPair(mainSpecies, subSpecies)
			if dbbID == "" {
				_ = tx.Rollback()
				logWarn("DbbBond: " + mainSpecies + " + " + subSpecies +
					" is not a pairing DbbMst names")
				return result(handlers.Error("Invalid bond request", "those units have no shared DBB"))
			}

			// THE RANK IS THE SERVER'S (#166): read BEFORE the DELETE, which may remove the row
			// that a new bond of the same pair replaces.
			stored, err := tx.Exec(ctx,
				"SELECT COALESCE(MAX(bond_level), 1) AS bond_level FROM user_unit_dbb"+
					" WHERE user_id = $1 AND dbb_id = $2;",
				identity.UserID, dbbID)
			if err != nil {
				return nil, err
			}
			level := int32(1)
			if !stored.Empty() {
				level = stored.At(0).Int32("bond_level")
			}
			level = min(max(level, 1), ginventory.KDbbMaxBondLevel)
			if bondLevel := int32(node.BondLevel); bondLevel != level && bondLevel >= 1 {
				logInfo("DbbBond: " + identity.UserID + " sent rank " + itoa(bondLevel) +
					" for DBB " + dbbID + ", stored rank is " + itoa(level) + "; kept the stored one")
			}

			// A unit holds one bond, on one side or the other: delete first.
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_unit_dbb WHERE user_id = $1"+
					" AND (user_unit_id = $2 OR bonded_user_unit_id = $2"+
					"      OR user_unit_id = $3 OR bonded_user_unit_id = $3);",
				identity.UserID, mainUnitID, subUnitID); err != nil {
				return nil, err
			}

			if _, err := tx.Exec(ctx,
				"INSERT INTO user_unit_dbb"+
					" (user_id, user_unit_id, bonded_user_unit_id, dbb_id, bond_level)"+
					" VALUES ($1, $2, $3, $4, $5);",
				identity.UserID, mainUnitID, subUnitID, dbbID, level); err != nil {
				return nil, err
			}

			logInfo("DbbBond: " + identity.UserID + " bonded unit " +
				itoa(mainUnitID) + " (" + mainSpecies + ") to " +
				itoa(subUnitID) + " (" + subSpecies + ") as DBB " + dbbID +
				" at rank " + itoa(level))
		}

		var released []int32
		if unbond {
			released = []int32{mainUnitID, subUnitID}
		}
		return nil, ginventory.FillDbbOptional(ctx, tx, identity, &resp.DbbInfo, &resp.DbbLevelInfo, released)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}

	return handlers.SuccessPacket(&resp), nil
}
