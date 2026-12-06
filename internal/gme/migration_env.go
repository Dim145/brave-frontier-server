package gme

// What MigrationManager (internal/db) reads from gme: in C++, the migrations call
// gme::unixNow, gme::gameDayShiftAt, gme::dayClockKey, gme::randomElgifSkillSql and
// gme::kElgifUnitId. internal/db cannot import gme (which imports it): the server
// fills db.MigrationEnv with FillMigrationEnv, and the cache adds its tables to it
// (cache.ServerCache.FillMigrationEnv).

import "bfserver/internal/db"

// FillMigrationEnv fills the fields of db.MigrationEnv that come from gme (game day,
// clocks, Elgif).
//
// Startup order, as in standalone_frontend/main.cpp:
//
//	env := &db.MigrationEnv{}
//	gme.FillMigrationEnv(env)
//	c.FillMigrationEnv(env)          // cache: AchievementTradeMst, UnitEvoMst
//	err := d.Migrate(ctx, env)       // MigrationManager::RunMigrations
//	err = gme.LoadDayShifts(ctx, d)  // gme::loadDayShifts: refuses to start on error
func FillMigrationEnv(env *db.MigrationEnv) {
	env.UnixNow = UnixNow
	env.GameDayShiftAt = GameDayShiftAt
	env.DayClockKeys = db.DayClockKeys{
		DailyTasks: DayClockKey(DayClockDailyTasks),
		DailySpin:  DayClockKey(DayClockDailySpin),
		Gifts:      DayClockKey(DayClockGifts),
	}
	env.RandomElgifSkillSQL = RandomElgifSkillSQL
	env.ElgifUnitID = KElgifUnitID
}
