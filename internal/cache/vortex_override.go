package cache

// Extension X6 (docs/intended-deviations.md): the Vortex days requested by
// <balance_root>/server/vortex.json, which the forge reads at startup. Without a file (or without a
// forge), nothing changes: buildVortexPermits follows the banners and the configuration, like the
// C++ server.

// VortexOverride is what server/vortex.json requests.
type VortexOverride struct {
	// Days: dungeon → day mask (bit 0 = Monday … bit 6 = Sunday), never 0. Its days replace
	// the one of its banner; named here, a dungeon is no longer "always open".
	Days map[int32]uint8
	// AlwaysOpen: dungeons open every day, in addition to vortex_always_open_dungeons.
	AlwaysOpen []int32
	// WeekendOpensAll: nil: vortex_weekend_opens_all.
	WeekendOpensAll *bool
}

// applyVortexOverride reads the override through the forge hook and applies it to the Vortex
// settings (always-open dungeons, weekend effect); returns the days per dungeon, nil without
// an override. isVortexArea and keyed are those of buildVortexPermits.
func (s *setup) applyVortexOverride(isVortexArea func(int32) bool, keyed func(int32) bool) map[int32]uint8 {
	if s.forge.VortexOverride == nil {
		return nil
	}
	c := s.c
	// A Vortex dungeon: one that buildVortexPermits keeps (Vortex land, Vortex area that has
	// a tile).
	kind := func(dungeonID int32) (bool, bool) {
		for i := range c.dungeonMst {
			d := &c.dungeonMst[i]
			if int32(d.DungeonID) == dungeonID && d.LandID == kVortexLandID && isVortexArea(int32(d.AreaID)) &&
				!c.vortexHiddenAreas.Contains(int32(d.AreaID)) {
				return true, keyed(dungeonID)
			}
		}
		return false, keyed(dungeonID)
	}
	o := s.forge.VortexOverride(kind)
	if o == nil {
		return nil
	}
	for _, id := range o.AlwaysOpen {
		c.serverConfig.VortexAlwaysOpenDungeons.Insert(id)
	}
	for id := range o.Days {
		c.serverConfig.VortexAlwaysOpenDungeons.Erase(id)
	}
	if o.WeekendOpensAll != nil {
		c.serverConfig.VortexWeekendOpensAll = *o.WeekendOpensAll
	}
	return o.Days
}
