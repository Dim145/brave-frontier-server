package gme

// Player level: the level-up loop of MissionEnd, moved here as is (batch W4 of the web
// interface) so that the admin adds EXP by the same rule as the game. No change of
// behaviour: MissionEnd calls it as before.

// LevelUp is levelUp(level, exp, maxLevel): it applies the pending EXP to the player's
// level (UserLevelMst::exp is the amount needed to reach the next level). Never beyond
// maxLevel; at the cap, nothing remains. True if at least one level is gained.
func LevelUp(level, exp *uint32, maxLevel uint32) bool {
	leveled := false
	for *level < maxLevel {
		mst, ok := GetLevelMst(*level + 1)
		if !ok || int64(*exp) < int64(mst.Exp) {
			break
		}
		*level++
		*exp = uint32(int64(*exp) - int64(mst.Exp))
		leveled = true
	}
	if *level >= maxLevel {
		*exp = 0
	}
	return leveled
}
