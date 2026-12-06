package boot

// Port of gme/common/Trophies.hpp: the trophy TIERS (stars of the Records screen, H18CjPKI).
// The client does not compute the reached tier: for each row of TrophyGradeMst it asks
// whether its id is in UserTrophyGradeInfoList. We derive it here from the counters the
// archive reports: a tier (trophy, tier, clear_cond) is reached when the trophy's counter has
// reached clear_cond. Only the cumulative groups (100 and 200) can be derived; the others
// stay unreached.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// trophyCounter is detail::trophyCounter(trophyId, archive), the UserTeamArchive counter that
// feeds a trophy, -1 if none (not tracked yet).
func trophyCounter(trophyID int32, a *packets.UserTeamArchive) int64 {
	switch trophyID {
	case 100010:
		return int64(a.LoginCnt) // login days
	case 100020:
		return int64(a.SerialLoginDay) // consecutive days
	case 100030:
		return int64(a.ZelGet) // Zel earned
	case 100040:
		return int64(a.ZelUse) // Zel spent
	case 100050:
		return int64(a.ZelUnitSale) // Zel from unit sales
	case 100060:
		return int64(a.ZelItemSale) // Zel from item sales
	case 100070:
		return int64(a.KarmaGet) // Karma earned
	case 100080:
		return int64(a.KarmaUse) // Karma spent
	case 100090:
		return int64(a.FriendPGet) // Honor points earned
	case 100100:
		return int64(a.FriendPUse) // Honor points spent
	case 100190:
		return int64(a.UnitSumCnt) // units obtained (each copy)
	case 100220:
		return int64(a.UnitMixCnt) // fusions
	case 100230:
		return int64(a.UnitMixElemCnt) // fusion materials
	case 100240:
		return int64(a.UnitEvoCnt) // evolutions
	case 100250:
		return int64(a.ItemMixCnt) // syntheses
	case 100260:
		return int64(a.ItemMixElemCnt) // synthesis materials
	case 100270:
		return int64(a.SphereMixCnt) // spheres crafted
	case 100280:
		return int64(a.TownHarvestCnt) // town harvests
	case 100290:
		return int64(a.BCrystalMax) // battle crystals in one hit (max)
	case 100300:
		return int64(a.HCrystalMax) // heart crystals in one hit (max)
	case 100310:
		return int64(a.BCrystal) // battle crystals, total
	case 100320:
		return int64(a.HCrystal) // heart crystals, total
	case 100325:
		return int64(a.TurnMaxUnitDamage) // biggest hit of a unit
	case 100330:
		return int64(a.BattleTurnMaxDamage) // biggest turn
	case 100340:
		return int64(a.BattleTurnMaxSpark) // most sparks in one turn
	case 100350:
		return int64(a.BattleSparkCnt) // sparks, total
	case 100360:
		return int64(a.BattleSkillCnt) // BBs cast
	case 200010:
		return int64(a.QuestChallengeCnt) // quests attempted
	case 200020:
		return int64(a.QuestClearCnt) // quests cleared
	case 200030:
		return int64(a.QuestWinCnt) // battles won
	case 200040:
		return int64(a.QuestMimicCnt) // Mimics encountered
	default:
		return -1 // no counter behind it
	}
}

// LoadTrophyGrades is loadTrophyGrades(database, identity, archive), each reached tier, as
// H18CjPKI rows, in tier id order.
func LoadTrophyGrades(ctx context.Context, database db.Database, identity gme.UserIdentity, archive *packets.UserTeamArchive) ([]packets.UserTrophyGradeInfo, error) {
	// Dictionary trophies (100110 species, 100180 items) answer from the
	// dictionaries rather than from a counter.
	unitRows, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	unitSpecies := int64(0)
	if !unitRows.Empty() {
		unitSpecies = unitRows.At(0).Int64("n")
	}

	itemRows, err := database.Exec(ctx,
		"SELECT COUNT(DISTINCT item_id) AS n FROM user_items WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	itemSpecies := int64(0)
	if !itemRows.Empty() {
		itemSpecies = itemRows.At(0).Int64("n")
	}

	var grades []packets.UserTrophyGradeInfo
	for _, row := range theCache().InitializeResp().TrophyGrade {
		have := trophyCounter(int32(row.TrophyID), archive)
		if row.TrophyID == 100110 {
			have = unitSpecies
		} else if row.TrophyID == 100180 {
			have = itemSpecies
		}
		// 100120-100170: species per element; the dictionary does not keep the element.

		if have < 0 || have < int64(row.ClearCond) {
			continue
		}
		grades = append(grades, packets.UserTrophyGradeInfo{
			UserID:  identity.UserID,
			GradeID: row.ID,
		})
	}
	return grades, nil
}
