package campaign

// Port of gme/handlers/CampaignBattleStart.cpp: CampaignBattleStart (h1RjcD3S), before
// a Grand Quest battle: the active mission kept, and a reinforcement (tojMy68W)
// taken from the player's highest-level unit.

import (
	"context"
	"strings"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("CampaignBattleStart", CampaignBattleStart) }

// CampaignBattleStart ports HANDLEF(CampaignBattleStart).
func CampaignBattleStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignBattleStart: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignBattleStartReq
	_ = handlers.ReadRequest("CampaignBattleStart", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	kUserID := identity.UserID

	// The active mission, for BattleEnd.
	if req.MissionId != "" {
		caught, err := tryDb(func() error {
			_, err := theDb().Exec(ctx,
				"INSERT INTO user_campaign_state (user_id, active_mission_id)"+
					" VALUES ($1,$2)"+
					" ON CONFLICT(user_id) DO UPDATE SET active_mission_id=$2;",
				kUserID, req.MissionId)
			return err
		})
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if caught != nil {
			logWarn("CampaignBattleStart: state UPSERT failed: " + caught.Msg)
		}
	}

	// The reinforcement slot (tojMy68W), in place of a friend: the player's
	// highest-level unit.
	friendEntry := packets.FriendInfo{AbilityInfo: "0"} // mgNdrCEe, as always
	haveFriend := false
	caught, err := tryDb(func() error {
		reinforceRows, err := theDb().Exec(ctx,
			"SELECT user_unit_id, unit_id, unit_lvl,"+
				" base_hp,  add_hp,  ext_hp,"+
				" base_atk, add_atk, ext_atk,"+
				" base_def, add_def, ext_def,"+
				" base_rec,add_rec,ext_rec,"+
				" bb_id, bb_lvl, sbb_id, sbb_lvl,"+
				" unit_type_id, element,"+
				" eqip_item_id, eqip_item_id2"+
				" FROM user_units"+
				" WHERE user_id=$1"+
				" ORDER BY unit_lvl DESC, user_unit_id DESC LIMIT 1;",
			kUserID)
		if err != nil {
			return err
		}
		if reinforceRows.Empty() {
			return nil
		}

		r := reinforceRows.At(0)
		raw := r.String("unit_id")
		mstID := int32(0)
		text := raw
		if sep := strings.IndexByte(raw, '_'); sep >= 0 {
			text = raw[:sep]
		}
		if v, err := util.Stoi(text); err == nil { // catch (...) {}
			mstID = v
		}

		// FriendInfo.element: the text form of user_units.element, inverted.
		elemID := int32(1)
		switch r.String("element") {
		case "fire":
			elemID = 1
		case "water":
			elemID = 2
		case "earth":
			elemID = 3
		case "thunder":
			elemID = 4
		case "light":
			elemID = 5
		case "dark":
			elemID = 6
		}

		friendEntry.UserID = "n9ZMPC0t"
		friendEntry.HandleName = "DecompFriend"
		friendEntry.TeamLv = 999
		friendEntry.FriendType = 1
		friendEntry.LastLoginDate = packets.I32Str(int32(gme.UnixNow()))
		friendEntry.UnitID = packets.I32Str(mstID)
		friendEntry.UnitLv = packets.I32Str(r.Int32("unit_lvl"))
		friendEntry.BaseHp = packets.I32Str(r.Int32("base_hp"))
		friendEntry.AddHp = packets.I32Str(r.Int32("add_hp"))
		friendEntry.ExtHp = packets.I32Str(r.Int32("ext_hp"))
		friendEntry.BaseAtk = packets.I32Str(r.Int32("base_atk"))
		friendEntry.AddAtk = packets.I32Str(r.Int32("add_atk"))
		friendEntry.ExtAtk = packets.I32Str(r.Int32("ext_atk"))
		friendEntry.BaseDef = packets.I32Str(r.Int32("base_def"))
		friendEntry.AddDef = packets.I32Str(r.Int32("add_def"))
		friendEntry.ExtDef = packets.I32Str(r.Int32("ext_def"))
		friendEntry.BaseHeal = packets.I32Str(r.Int32("base_rec"))
		friendEntry.AddHeal = packets.I32Str(r.Int32("add_rec"))
		friendEntry.ExtHeal = packets.I32Str(r.Int32("ext_rec"))
		// The Brave Burst, from bb_id / sbb_id (not user_units.skill_id).
		friendEntry.SkillID = r.String("bb_id")
		friendEntry.SkillLv = packets.I32Str(r.Int32("bb_lvl"))
		friendEntry.ExtraSkillID = r.String("sbb_id")
		friendEntry.ExtraSkillLv = packets.I32Str(r.Int32("sbb_lvl"))
		friendEntry.UnitTypeID = packets.I32Str(r.Int32("unit_type_id"))
		friendEntry.Element = packets.I32Str(elemID)
		// The reinforcement's spheres (INTEGER column, text fields).
		friendEntry.EquipitemID = itoa(r.Int32("eqip_item_id"))
		friendEntry.EquipitemId2 = itoa(r.Int32("eqip_item_id2"))
		friendEntry.FriendID = "DECOMP01"
		friendEntry.FriendMessage = "GG WP"
		friendEntry.Favorite = 1
		friendEntry.Priority = 1
		friendEntry.DeckNo = 0
		friendEntry.GuildID = 0

		haveFriend = true
		logInfo("CampaignBattleStart: tojMy68W friend slot populated from unit " +
			itoa(mstID) + " (lv " + itoa(int32(friendEntry.UnitLv)) + ")")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("CampaignBattleStart: friend query failed: " + caught.Msg)
	}

	if !haveFriend {
		// No unit: the original empty response.
		return handlers.Success("{}"), nil
	}

	resp := `{"tojMy68W":[` + string(packets.Marshal(&friendEntry)) + `]}`
	return handlers.Success(resp), nil
}
