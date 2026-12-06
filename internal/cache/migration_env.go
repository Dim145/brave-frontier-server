package cache

// What MigrationManager (internal/db) reads from the MST cache: in C++,
// theServer()->cache().achievementTradeMst() and unitEvoMst(). The migrations run after
// ServerCache::Setup (plugins start before drogon's "beginning advices"), on the tables already
// loaded.

import "bfserver/internal/db"

// MigrationAchievementTradeMst returns AchievementTradeMst as seen by the migration
// 20102026_MeritPointLifetimeTotal (id, price).
func (c *ServerCache) MigrationAchievementTradeMst() []db.AchievementTradeOffer {
	out := make([]db.AchievementTradeOffer, len(c.achievementTradeMst))
	for i := range c.achievementTradeMst {
		out[i] = db.AchievementTradeOffer{
			ID:    int32(c.achievementTradeMst[i].ID),
			Price: int32(c.achievementTradeMst[i].Price),
		}
	}
	return out
}

// MigrationUnitEvoMst returns UnitEvoMst as seen by the migration
// 23102026_UnitDictionaryLowerForms (unit_id, evo_unit_id).
func (c *ServerCache) MigrationUnitEvoMst() []db.UnitEvo {
	out := make([]db.UnitEvo, len(c.unitEvoMst))
	for i := range c.unitEvoMst {
		out[i] = db.UnitEvo{
			UnitID:    int32(c.unitEvoMst[i].UnitID),
			EvoUnitID: int32(c.unitEvoMst[i].EvoUnitID),
		}
	}
	return out
}

// FillMigrationEnv fills the fields of db.MigrationEnv that come from the cache
// (AchievementTradeMst, UnitEvoMst). The others come from gme (batch G0): UnixNow and
// GameDayShiftAt (GameDay.hpp), DayClockKeys (gme::dayClockKey), RandomElgifSkillSQL and
// ElgifUnitID (ExtraSkills.hpp).
func (c *ServerCache) FillMigrationEnv(env *db.MigrationEnv) {
	env.AchievementTradeMst = c.MigrationAchievementTradeMst
	env.UnitEvoMst = c.MigrationUnitEvoMst
}
