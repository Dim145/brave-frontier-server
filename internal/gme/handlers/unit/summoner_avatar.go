package unit

// Port of gme/handlers/SummonerAvatar.cpp: the three requests of the Summoner Avatar
// screens.
//
//	UserSummonerInfoEdit  ZJYkXcHo / lyR0us9b   appearance (gender, hairstyle, element)
//	SummonerMix           nv4d3O7F / vM65bAB4   fuse frogs into the summoner
//	SummonerSkillGet      qWkYyw5i / mrXjLLJB   raise a Parameter with SP
//
// THE ECONOMY IS THE MSTs': SummonerAbilityLevelMst.need_sp prices a Parameter level;
// F_UNIT_EP3_MST (process 1: SP, process 2: arts EXP) prices fusion.
// summoner_ability_info PACKS the levels as "id:lv/id:lv".

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("UserSummonerInfoEdit", UserSummonerInfoEdit)
	handlers.Register("SummonerMix", SummonerMix)
	handlers.Register("SummonerSkillGet", SummonerSkillGet)
}

// kSummonerSpCap is the SP cap (99,999).
const kSummonerSpCap int32 = 99_999

// The SummonerMix processes in F_UNIT_EP3_MST.
const (
	kMixPaysSp         int32 = 1
	kMixPaysElementExp int32 = 2
)

// mixValueFor is mixValueFor(unitId), the F_UNIT_EP3_MST row of a fused unit; nil if none
// (fusion DESTROYS what it consumes: rejected rather than silently consumed).
func mixValueFor(unitID int32) *packets.UnitEp3Mst {
	rows := theCache().UnitEp3Mst()
	for i := range rows {
		process := int32(rows[i].ProcessID)
		if int32(rows[i].UnitID) == unitID && (process == kMixPaysSp || process == kMixPaysElementExp) {
			return &rows[i]
		}
	}
	return nil
}

// unpackAbilities is unpackAbilities(packed), the Parameter levels from "id:lv/id:lv".
func unpackAbilities(packed string) *util.SortedMap[string, int32] {
	out := &util.SortedMap[string, int32]{}
	start := 0
	for start <= len(packed) {
		slash := strings.IndexByte(packed[start:], '/')
		entry := packed[start:]
		if slash >= 0 {
			entry = packed[start : start+slash]
		}
		if colon := strings.IndexByte(entry, ':'); colon >= 0 {
			// try { out[key] = std::stoi(…); }: stoi evaluated first, no entry created if it
			// throws.
			if v, err := util.Stoi(entry[colon+1:]); err == nil {
				out.Set(entry[:colon], v)
			}
		}
		if slash < 0 {
			break
		}
		start += slash + 1
	}
	return out
}

// packAbilities is packAbilities(levels), "id:lv/id:lv" in id order (std::map).
func packAbilities(levels *util.SortedMap[string, int32]) string {
	var out strings.Builder
	for id, lv := range levels.All() {
		if out.Len() > 0 {
			out.WriteByte('/')
		}
		out.WriteString(id + ":" + itoa(lv))
	}
	return out.String()
}

// summonerReply is summonerReply(database, identity, signal), the response every summoner
// screen expects: the refreshed block.
func summonerReply(ctx context.Context, database db.Database, identity gme.UserIdentity, signal packets.SignalKey) (string, error) {
	summoner, err := gme.LoadSummonerInfo(ctx, database, identity)
	if err != nil {
		return "", err
	}
	resp := packets.UserSummonerInfoEditResp{
		SignalKey:    signal,
		SummonerInfo: []packets.UserSummonerInfo{summoner},
	}
	return string(packets.Marshal(&resp)), nil
}

// UserSummonerInfoEdit is HANDLEF(UserSummonerInfoEdit). THE ELEMENT IS NOT COSMETIC: it
// decides which arts level a quest feeds.
func UserSummonerInfoEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UserSummonerInfoEditReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("UserSummonerInfoEdit deserialization failed: " + e)
		return handlers.Error("Deserialization error", e), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// Upsert: a save that never entered the arc has no row.
	d := handlers.TheDb()
	if _, err := d.Exec(ctx,
		"INSERT INTO user_summoner (user_id, sex, element, hair_id) VALUES ($1, $2, $3, $4)"+
			" ON CONFLICT(user_id) DO UPDATE SET"+
			" sex = excluded.sex, element = excluded.element, hair_id = excluded.hair_id;",
		identity.UserID, int32(req.Edit.Sex), int32(req.Edit.Element), req.Edit.HairID); err != nil {
		return handlers.HandleResult{}, err
	}

	logInfo("UserSummonerInfoEdit: " + identity.UserID +
		" set sex " + itoa(int32(req.Edit.Sex)) + ", element " + itoa(int32(req.Edit.Element)) +
		", hair " + req.Edit.HairID)

	body, err := summonerReply(ctx, d, identity, req.SignalKey)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}

// SummonerMix is HANDLEF(SummonerMix).
func SummonerMix(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.SummonerMixReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("SummonerMix deserialization failed: " + e)
		return handlers.Error("Deserialization error", e), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if req.Materials == nil || len(*req.Materials) == 0 {
		return handlers.Error("Invalid fusion", "no units offered"), nil
	}

	var body string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		// The units offered, resolved into species on the server side: a favorite, a
		// foreign one or one that is not a frog is simply not spent.
		offered := ""
		for _, material := range *req.Materials {
			if offered != "" {
				offered += ","
			}
			offered += itoa(int32(material.UserUnitID))
		}

		zelCost := int64(0)
		spGain := int32(0)
		elemGain := int64(0)
		eaten := int32(0)
		spend := ""
		rows, err := tx.Exec(ctx,
			"SELECT user_unit_id, unit_id FROM user_units"+
				" WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN ("+offered+");",
			identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows.Rows() {
			value := mixValueFor(row.Int32("unit_id"))
			if value == nil {
				continue
			}
			zelCost += int64(max(int32(value.Zel), 0))
			if int32(value.ProcessID) == kMixPaysSp {
				spGain += max(int32(value.Value), 0)
			} else {
				elemGain += int64(max(int32(value.Value), 0))
			}
			eaten++
			if spend != "" {
				spend += ","
			}
			spend += itoa(row.Int32("user_unit_id"))
		}

		if spend == "" {
			_ = tx.Rollback()
			return result(handlers.Error("Invalid fusion",
				"the Summoner only takes Frogs, Ghosts, Kings, Gods and Crystals"))
		}

		// Debited in the query that checks it is affordable.
		paid, err := tx.Exec(ctx,
			"UPDATE user_info SET zel = zel - $1"+
				" WHERE id = $2 AND zel >= $1 RETURNING zel;",
			zelCost, identity.UserID)
		if err != nil {
			return nil, err
		}
		if paid.Empty() {
			_ = tx.Rollback()
			return result(handlers.Error("Invalid fusion", "not enough Zel"))
		}

		// Spheres first, like UnitSell and UnitMix.
		if _, err := gme.ReturnEquippedSpheres(ctx, tx, identity, spend); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx,
			"DELETE FROM user_units WHERE user_id = $1 AND user_unit_id IN ("+spend+");",
			identity.UserID); err != nil {
			return nil, err
		}

		// CAPPED IN THE QUERY THAT ADDS (five-digit counter).
		if _, err := tx.Exec(ctx,
			"INSERT INTO user_summoner (user_id, sp) VALUES ($1, MIN($2, $3))"+
				" ON CONFLICT(user_id) DO UPDATE SET sp = MIN(user_summoner.sp + $2, $3);",
			identity.UserID, spGain, kSummonerSpCap); err != nil {
			return nil, err
		}
		// The arts EXP goes to the CURRENT element, like a Chapter 3 quest.
		if elemGain > 0 {
			if _, err := ginventory.CreditSummoner(ctx, tx, identity, ginventory.SummonerGain{ElemExp: elemGain}); err != nil {
				return nil, err
			}
		}

		logInfo("SummonerMix: " + identity.UserID + " fused " + itoa(eaten) +
			" unit(s) for " + itoa(spGain) + " SP and " + itoa(elemGain) +
			" Summoning Arts EXP at " + itoa(zelCost) + " zel")

		body, err = summonerReply(ctx, tx, identity, req.SignalKey)
		return nil, err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}
	return handlers.Success(body), nil
}

// SummonerSkillGet is HANDLEF(SummonerSkillGet).
func SummonerSkillGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.SummonerSkillGetReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("SummonerSkillGet deserialization failed: " + e)
		return handlers.Error("Deserialization error", e), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// "<id>" or "<id>:<level>": the id in both cases.
	abilityID := ""
	if req.AbilityID != nil {
		abilityID = *req.AbilityID
	}
	if colon := strings.IndexByte(abilityID, ':'); colon >= 0 {
		abilityID = abilityID[:colon]
	}
	if abilityID == "" {
		return handlers.Error("Invalid parameter", "no Parameter named"), nil
	}

	var body string
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	early, err := guard(tx, func() (*handlers.HandleResult, error) {
		held, err := tx.Exec(ctx,
			"SELECT sp, ability_info FROM user_summoner WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return nil, err
		}
		if !held.Empty() {
			_ = held.At(0).Int32("sp") // ISO C++: read (as<int32_t>) but never used
		}
		packed := ""
		if !held.Empty() && !held.At(0).IsNull("ability_info") {
			packed = held.At(0).String("ability_info")
		}
		levels := unpackAbilities(packed)

		// A Parameter starts at level 1: the first purchase pays for level 2.
		current := int32(1)
		if v, ok := levels.Get(abilityID); ok {
			current = v
		}
		want := current + 1

		table := theCache().SummonerAbilityLevelMst()
		i := slices.IndexFunc(table, func(row packets.SummonerAbilityLevelMst) bool {
			return itoa(int32(row.AbilityID)) == abilityID && int32(row.Lv) == want
		})
		if i < 0 {
			_ = tx.Rollback()
			return result(handlers.Error("Invalid parameter",
				"that Parameter is already at its maximum"))
		}
		next := &table[i]

		// Spent and saved together.
		spent, err := tx.Exec(ctx,
			"UPDATE user_summoner SET sp = sp - $1"+
				" WHERE user_id = $2 AND sp >= $1 RETURNING sp;",
			int32(next.NeedSp), identity.UserID)
		if err != nil {
			return nil, err
		}
		if spent.Empty() {
			_ = tx.Rollback()
			return result(handlers.Error("Invalid parameter", "not enough SP"))
		}

		levels.Set(abilityID, want)
		if _, err := tx.Exec(ctx,
			"UPDATE user_summoner SET ability_info = $1 WHERE user_id = $2;",
			packAbilities(levels), identity.UserID); err != nil {
			return nil, err
		}

		logInfo("SummonerSkillGet: " + identity.UserID + " raised Parameter " +
			abilityID + " to level " + itoa(want) + " for " + itoa(int32(next.NeedSp)) + " SP")

		body, err = summonerReply(ctx, tx, identity, req.SignalKey)
		return nil, err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if early != nil {
		return *early, nil
	}
	return handlers.Success(body), nil
}
