package boot

// Port of gme/common/FeatureGates.hpp: the home screen padlocks (2375D38i,
// FeatureGatingInfoResponse, the only source of the client's LevelGatingInfo).
//
// FeatureGatingHandler::shouldGateLocked compares the player's level with the required level
// of the feature's row; WITHOUT A ROW, THE FEATURE IS OPEN. One row per unfinished feature is
// therefore enough, with a level nobody reaches (the level is never shown: the padlock is only
// an image).

import (
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// UnreachableLevel is unreachableLevel(), a level no player reaches: DefineMst max_team_lv +
// 1, or 100000 if the definition is missing.
func UnreachableLevel() uint32 {
	if limit := int32(theCache().InitializeResp().Defines.MaxTeamLv); limit > 0 {
		return uint32(limit) + 1
	}
	return 100000
}

// The Colosseum row, intended deviation (E28, docs/intended-deviations.md). The Colosseum tile stays
// chained as long as the player does not have the Warrior rank in the Arena (original rule,
// kept: ColosseumCommonInfo::isColosseumOpen, 0x12d9214). Touching it sets featurename
// (FeatureGatingHandler::getFeatureName(16)) and rankreq (the name of Arena rank 4), then
// shows getLockedText(16) (ChallengeArenaSelectScene::touchBegan, 0xeaf964): without a row,
// an empty window. The text takes these two values through the client's <param=…> tag.
const (
	ColosseumFeatureID  = 16
	ColosseumName       = "Colosseum"
	ColosseumLockedText = "Reach <param=rankreq> rank in the Arena to unlock the <param=featurename>."
)

// FeatureGates is featureGates(), the padlock catalogue sent with each UserInfo: one row per
// unfinished feature. FeatureGatingHandler::addObj (0x1c8738c) keeps from EVERY row the name
// and texts of its feature (FeatureGatingInfo, getLockedText); it only makes it a level lock
// (LevelGatingInfo, required level req_value) if req_id is 1.
//
// localize: a text of the row in the player's language (handlers.LocalizedText, X14); nil:
// English.
func FeatureGates(localize func(string) string) []packets.FeatureGatingInfo {
	if localize == nil {
		localize = func(s string) string { return s }
	}
	locked := UnreachableLevel()

	// Id and name (the name is shown nowhere: documentation on the wire). 5 (standard
	// Arena), 14 (Raid) and 17 (Guild) are no longer listed: they work.
	unfinished := []struct {
		id   uint32
		name string
	}{
		{15, "Challenge Arena (second arena id; setNewForArena marks both)"},
	}

	gates := make([]packets.FeatureGatingInfo, 0, len(unfinished)+1)
	for _, entry := range unfinished {
		gates = append(gates, packets.FeatureGatingInfo{
			FeatureID:   packets.U32Str(entry.id),
			FeatureName: entry.name,
			ReqID:       1, // level requirement: the only value that makes a level lock
			ReqValue:    packets.U32Str(locked),
		})
	}

	// Intended deviation (E28): the text of the Colosseum window, in the player's language.
	// req_id 0: no level lock (1 would add one, and the "feature unlocked" windows on level
	// up); the tile keeps its rule (Warrior rank).
	if gme.LockFixes() {
		text := localize(ColosseumLockedText)
		gates = append(gates, packets.FeatureGatingInfo{
			FeatureID:   ColosseumFeatureID,
			FeatureName: localize(ColosseumName),
			ReqID:       0,
			ReqValue:    0,
			LockedText:  &text,
		})
	}
	return gates
}
