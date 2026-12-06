package unit

// Port of gme/handlers/FeSkillGet.cpp: FeSkillGet (nSQxNOeL), the purchase of ONE SP
// enhancement of an Omni unit. The full roster (4ceMWH6k) is the client's only update. The
// SP is only spent once the COMMIT has succeeded.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

func init() { handlers.Register("FeSkillGet", FeSkillGet) }

// FeSkillGet is HANDLEF(FeSkillGet).
func FeSkillGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FeSkillGetReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.RefuseToHome("Invalid enhancement request."), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	entry := req.FeSkillGet
	ownedID, ownedOK := ginventory.FeSkillSetID(entry.UserUnitID)
	unitID, unitOK := ginventory.FeSkillSetID(entry.UnitID)
	skillID, skillOK := ginventory.FeSkillSetID(entry.FeSkillID)
	if !ownedOK || ownedID <= 0 || !unitOK || unitID <= 0 || !skillOK || skillID <= 0 {
		return handlers.RefuseToHome("Invalid enhancement selection."), nil
	}

	c := theCache()
	var node *packets.UnitFeSkillMst
	feNodes := c.UnitFeSkillMst()
	for i := range feNodes {
		if int64(int32(feNodes[i].UnitID)) == unitID && int64(int32(feNodes[i].SkillID)) == skillID {
			node = &feNodes[i]
			break
		}
	}
	var skill *packets.FeSkillMst
	skills := c.FeSkillMst()
	for i := range skills {
		if int64(int32(skills[i].ID)) == skillID {
			skill = &skills[i]
			break
		}
	}
	var unit *packets.UnitMst
	units := c.UnitMst()
	for i := range units {
		if int64(int32(units[i].ID)) == unitID {
			unit = &units[i]
			break
		}
	}
	if node == nil || skill == nil || int32(skill.NeedBp) <= 0 || unit == nil {
		return handlers.RefuseToHome("This enhancement is not available for that unit."), nil
	}

	var body string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	var early *handlers.HandleResult
	err = catchStd(func() error {
		refuse := func(msg string) error {
			r := handlers.RefuseToHome(msg)
			early = &r
			return nil
		}
		rows, err := tx.Exec(ctx,
			"SELECT unit_id,unit_lvl,sbb_lvl,fe_sp,fe_used_sp,fe_max_sp,fe_skill_info"+
				" FROM user_units WHERE user_id=$1 AND user_unit_id=$2;", identity.UserID, ownedID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return refuse("The selected unit is no longer available.")
		}
		if id, ok := ginventory.FeSkillSetID(rows.At(0).String("unit_id")); !ok || id != unitID {
			return refuse("The selected unit is no longer available.")
		}
		row := rows.At(0)
		if int32(unit.Rarity) < 8 || row.Int32("unit_lvl") != int32(unit.MaxLv) || row.Int32("sbb_lvl") != 10 {
			return refuse("Unlock this unit's enhancements before purchasing a skill.")
		}

		prior := row.String("fe_skill_info")
		acquired := ginventory.FeSkillSetParse(prior)
		canonicalSkill := itoa(skillID)
		// A lost response followed by a retry refreshes without spending.
		if !acquired.Has(canonicalSkill) {
			if node.TermSkill != "" && node.TermSkill != "0" {
				for _, term := range ginventory.FeSkillSetSplit(node.TermSkill, '/') {
					fields := ginventory.FeSkillSetSplit(term, '@')
					if len(fields) != 2 || fields[0] != "1" || !acquired.Has(fields[1]) {
						return refuse("Acquire the required enhancement first.")
					}
				}
			}
			available := row.Int64("fe_sp")
			spent := row.Int64("fe_used_sp")
			limit := row.Int64("fe_max_sp")
			cost := int64(int32(skill.NeedBp))
			if available < cost || spent < 0 || limit < 0 || spent+cost > limit {
				return refuse("Not enough usable SP for this enhancement.")
			}
			acquired.Add(itoa(int32(node.CategoryID)), canonicalSkill)
			if _, err := tx.Exec(ctx,
				"UPDATE user_units SET fe_sp=$1,fe_used_sp=$2,fe_skill_info=$3"+
					" WHERE user_id=$4 AND user_unit_id=$5;",
				available-cost, spent+cost, acquired.Str(), identity.UserID, ownedID); err != nil {
				return err
			}
		}

		resp := packets.FeSkillGetResp{SignalKey: req.SignalKey}
		roster, err := readRoster(ctx, tx, identity.UserID)
		if err != nil {
			return err
		}
		resp.UnitRefresh = &roster
		body = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		_ = tx.Rollback()
		return handlers.RefuseToHome("Enhancement purchase failed. Please try again.", what(err)), nil
	}
	if early != nil {
		return *early, nil
	}
	// The SP is only spent once the commit has succeeded.
	if !gme.CommitTransaction(tx) {
		return handlers.RefuseToHome("Enhancement purchase could not be saved. Please reconnect."), nil
	}
	return handlers.Success(body), nil
}
