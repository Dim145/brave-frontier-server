package db

// Port of gimuserver/db/MigrationManager.cpp: the database schema and its
// initial data, in 124 versioned migrations (migration_status table).
// The migrations specific to the Go are separate: migration_extensions.go.
//
// The SQL is the C++ one, word for word and in the same order; the body of
// registerMigrations was converted automatically from the C++ (adjacent
// strings turned into concatenations), except the eleven migrations that
// contain code (loops, computed values), ported by hand. The
// C++ comments that justify each migration were not copied:
// the name of the migration lets you find them in MigrationManager.cpp.
//
// Identical to the C++: a migration is not a transaction. If one of its queries
// fails, the previous ones stay applied, the migration is not
// recorded and the server stops (Migrate returns the error).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
)

// MigrationEnv is what the migrations read outside the database. In C++ they
// call gme and the MST cache; internal/db cannot depend on these
// packages, which depend on it: the caller provides them.
type MigrationEnv struct {
	// UnixNow: gme::unixNow(), seconds since the epoch.
	UnixNow func() int64
	// GameDayShiftAt : gme::gameDayShiftAt(unixSeconds).
	GameDayShiftAt func(unixSeconds int64) int64
	// DayClockKeys: gme::dayClockKey() of each clock.
	DayClockKeys DayClockKeys
	// RandomElgifSkillSQL : gme::randomElgifSkillSql().
	RandomElgifSkillSQL func() string
	// ElgifUnitID : gme::kElgifUnitId.
	ElgifUnitID int32
	// AchievementTradeMst : theServer()->cache().achievementTradeMst().
	AchievementTradeMst func() []AchievementTradeOffer
	// UnitEvoMst : theServer()->cache().unitEvoMst().
	UnitEvoMst func() []UnitEvo
}

// DayClockKeys is gme::dayClockKey(gme::DayClock::…), the name of the server_state
// row that keeps the shift of each clock.
type DayClockKeys struct {
	DailyTasks string // DayClock::DailyTasks : "daily_task_day_shift"
	DailySpin  string // DayClock::DailySpin : "daily_spin_day_shift"
	Gifts      string // DayClock::Gifts : "gift_day_shift"
}

// AchievementTradeOffer is what 20102026_MeritPointLifetimeTotal reads from a
// row of AchievementTradeMst.
type AchievementTradeOffer struct {
	ID    int32 // id
	Price int32 // price
}

// UnitEvo is what 23102026_UnitDictionaryLowerForms reads from a row
// of UnitEvoMst.
type UnitEvo struct {
	UnitID    int32 // unit_id
	EvoUnitID int32 // evo_unit_id
}

func (e *MigrationEnv) validate() error {
	if e == nil {
		return errors.New("db: MigrationEnv missing")
	}
	var missing []string
	if e.UnixNow == nil {
		missing = append(missing, "UnixNow")
	}
	if e.GameDayShiftAt == nil {
		missing = append(missing, "GameDayShiftAt")
	}
	if e.DayClockKeys.DailyTasks == "" || e.DayClockKeys.DailySpin == "" || e.DayClockKeys.Gifts == "" {
		missing = append(missing, "DayClockKeys")
	}
	if e.RandomElgifSkillSQL == nil {
		missing = append(missing, "RandomElgifSkillSQL")
	}
	if e.ElgifUnitID == 0 {
		missing = append(missing, "ElgifUnitID")
	}
	if e.AchievementTradeMst == nil {
		missing = append(missing, "AchievementTradeMst")
	}
	if e.UnitEvoMst == nil {
		missing = append(missing, "UnitEvoMst")
	}
	if len(missing) > 0 {
		return fmt.Errorf("db: MigrationEnv incomplete: %s", strings.Join(missing, ", "))
	}
	return nil
}

// migrationEntry is a migration (MigrationEntry), its name and its function.
type migrationEntry struct {
	name string
	fn   func(p *migrationClient)
}

// migrationClient is the DbClientPtr a migration receives. execSqlSync
// panics on an error, as it throws an exception in C++; Migrate
// recovers it.
type migrationClient struct {
	ctx context.Context
	db  *DB
	env *MigrationEnv
	log *slog.Logger
}

// migrationError is the panic of execSqlSync (DrogonDbException).
type migrationError struct{ err error }

func (p *migrationClient) execSqlSync(sql string, args ...any) Result {
	res, err := p.db.Exec(p.ctx, sql, args...)
	if err != nil {
		panic(migrationError{err})
	}
	return res
}

// Migrate applies the missing migrations, in the declared order:
// MigrationManager::RunMigrations. To call after Open, before serving. The
// Go extension migrations (migration_extensions.go) run afterwards.
func (d *DB) Migrate(ctx context.Context, env *MigrationEnv) error {
	if err := env.validate(); err != nil {
		return err
	}
	var migrations []migrationEntry
	registerMigrations(&migrations)

	// A duplicate name would run a migration twice or hide one.
	var seenNames []string
	for _, m := range migrations {
		if slices.Contains(seenNames, m.name) {
			d.log.Error("Duplicate migration name: " + m.name)
			return fmt.Errorf("db: Duplicate migration name: %s", m.name)
		}
		seenNames = append(seenNames, m.name)
	}

	runnedMigrations, err := d.getMigrationStatus(ctx)
	if err != nil {
		return err
	}

	p := &migrationClient{ctx: ctx, db: d, env: env, log: d.log}
	for _, m := range migrations {
		if slices.Contains(runnedMigrations, m.name) {
			continue
		}
		d.log.Info("Execute migration " + m.name)
		if err := p.run(m); err != nil {
			d.log.Error("Cannot execute migration: " + err.Error())
			return fmt.Errorf("db: migration %s: %w", m.name, err)
		}
	}
	// Go extension: the migrations specific to the Go server, tracked separately
	// (migration_extensions.go).
	return d.migrateExtensions(ctx, p)
}

// run executes a migration then records it in migration_status.
func (p *migrationClient) run(m migrationEntry) error {
	return p.runWith(m, "INSERT INTO migration_status(hash) VALUES ($1);")
}

// runWith executes a migration then records it with the record query (its name in $1).
func (p *migrationClient) runWith(m migrationEntry, record string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			me, ok := r.(migrationError)
			if !ok {
				panic(r)
			}
			err = me.err
		}
	}()
	m.fn(p)
	p.execSqlSync(record, m.name)
	return nil
}

// getMigrationStatus is GetMigrationStatus: it creates migration_status if needed
// and returns the migrations already applied.
func (d *DB) getMigrationStatus(ctx context.Context) ([]string, error) {
	if _, err := d.Exec(ctx,
		"CREATE TABLE IF NOT EXISTS migration_status("+
			"hash TEXT PRIMARY KEY NOT NULL"+
			");",
	); err != nil {
		return nil, err
	}
	res, err := d.Exec(ctx,
		"SELECT hash FROM migration_status;",
	)
	if err != nil {
		return nil, err
	}
	var hash []string
	for _, x := range res.Rows() {
		str := x.At(0).String()
		d.log.Debug("Migration found: " + str)
		hash = append(hash, str)
	}
	return hash, nil
}

// registerMigrations is RegisterMigrations: all the migrations, in the
// order in which they run (named DDMMYYYY_Name).
func registerMigrations(m *[]migrationEntry) {
	migrate := func(name string, fn func(p *migrationClient)) {
		*m = append(*m, migrationEntry{name: name, fn: fn})
	}

	migrate("29082025_CreateDefaultTables", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE gumi_live_users(" +
				"id TEXT PRIMARY KEY NOT NULL" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE user_info(" +
				"id TEXT PRIMARY KEY NOT NULL," +
				"gumi_user_id TEXT NOT NULL," +
				"device_id TEXT NOT NULL," +
				"username TEXT NOT NULL DEFAULT ''," +
				"level INTEGER(10) NOT NULL DEFAULT 1," +
				"debug_mode INTEGER(1) NOT NULL DEFAULT 0," +
				"exp INTEGER(10) NOT NULL DEFAULT 0," +
				"max_unit_count INTEGER(9) NOT NULL DEFAULT 0," +
				"max_friend_count INTEGER(9) NOT NULL DEFAULT 0," +
				"zel INTEGER(9) NOT NULL DEFAULT 0," +
				"karma INTEGER(9) NOT NULL DEFAULT 0," +
				"brave_coin INTEGER(9) NOT NULL DEFAULT 0," +
				"max_warehouse_count INTEGER(9) NOT NULL DEFAULT 0," +
				"want_gift TEXT NOT NULL DEFAULT ''," +
				"friend_points INTEGER(9) NOT NULL DEFAULT 0," +
				"gems INTEGER(4) NOT NULL DEFAULT 0," +
				"active_deck INTEGER(1) NOT NULL DEFAULT 0," +
				"tutorial_status INTEGER(3) NOT NULL DEFAULT 1," +
				"summon_tickets INTEGER(4) NOT NULL DEFAULT 0," +
				"rainbow_coins INTEGER(4) NOT NULL DEFAULT 0," +
				"colosseum_tickets INTEGER(4) NOT NULL DEFAULT 0," +
				"active_arena_deck INTEGER(1) NOT NULL DEFAULT 0," +
				"total_brave_points INTEGER(9) NOT NULL DEFAULT 0," +
				"avail_brave_points INTEGER(9) NOT NULL DEFAULT 0," +
				"energy INTEGER(10) NOT NULL DEFAULT 0," +
				"energy_full_ts INTEGER(10) NOT NULL DEFAULT 0" +
				");",
		)
	})

	migrate("08032025_CreateUserUnitsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_units (" +
				"user_unit_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id TEXT NOT NULL," +
				"unit_id INTEGER NOT NULL," +
				"unit_type_id INTEGER NOT NULL," +
				"unit_lvl INTEGER NOT NULL DEFAULT 0," +
				"base_hp INTEGER NOT NULL," +
				"base_atk INTEGER NOT NULL," +
				"base_def INTEGER NOT NULL," +
				"base_rec INTEGER NOT NULL," +
				"ext_hp INTEGER NOT NULL DEFAULT 0," +
				"ext_atk INTEGER NOT NULL DEFAULT 0," +
				"ext_def INTEGER NOT NULL DEFAULT 0," +
				"ext_rec INTEGER NOT NULL DEFAULT 0," +
				"bb_id TEXT NOT NULL DEFAULT ''," +
				"bb_lvl INTEGER NOT NULL DEFAULT 0," +
				"sbb_id TEXT NOT NULL DEFAULT ''," +
				"sbb_lvl INTEGER NOT NULL DEFAULT 0," +
				"new INTEGER NOT NULL DEFAULT 0" +
				");",
		)
		p.execSqlSync(
			"INSERT INTO sqlite_sequence(name, seq) " +
				"SELECT 'user_units', 999 " +
				"WHERE NOT EXISTS (" +
				"SELECT 1 FROM sqlite_sequence WHERE name = 'user_units'" +
				");",
		)
	})

	migrate("07062026_CreateUserDecksTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_decks (" +
				"user_id TEXT NOT NULL," +
				"user_unit_id INTEGER NOT NULL," +
				"deck_type INTEGER NOT NULL," +
				"deck_num INTEGER NOT NULL," +
				"member_type INTEGER NOT NULL," +
				"disp_order INTEGER NOT NULL," +
				"PRIMARY KEY (user_id, deck_type, deck_num, disp_order)" +
				");",
		)
	})

	migrate("02072026_ExtendUserUnitsForUnitOps", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN unit_lv INTEGER NOT NULL DEFAULT 1")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN base_heal INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN add_hp INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN add_atk INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN add_def INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN add_heal INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN ext_heal INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN limit_over_hp INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN limit_over_atk INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN limit_over_def INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN limit_over_heal INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN exp INTEGER NOT NULL DEFAULT 1")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN total_exp INTEGER NOT NULL DEFAULT 1")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN skill_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN skill_lv INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN extra_skill_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN extra_skill_lv INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN leader_skill_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN element TEXT NOT NULL DEFAULT 'fire'")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_bp INTEGER NOT NULL DEFAULT 100")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_max_usable_bp INTEGER NOT NULL DEFAULT 200")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN eqip_item_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN eqip_item_frame_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN eqip_item_id2 INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN eqip_item_frame_id2 INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN favorite_flg INTEGER NOT NULL DEFAULT 0")
	})

	migrate("25042026_CreateUserTownTables", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_town_facilities (" +
				"user_id     TEXT    NOT NULL," +
				"facility_id INTEGER NOT NULL," +
				"lv          INTEGER NOT NULL DEFAULT 1," +
				"karma       INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, facility_id)" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_town_locations (" +
				"user_id     TEXT    NOT NULL," +
				"location_id INTEGER NOT NULL," +
				"lv          INTEGER NOT NULL DEFAULT 1," +
				"karma       INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, location_id)" +
				");",
		)
	})

	migrate("03072026_CreateUserUnitDictionaryTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_unit_dictionary (" +
				"user_id TEXT NOT NULL," +
				"unit_id INTEGER NOT NULL," +
				"img_type_flag INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, unit_id)" +
				");",
		)
	})

	migrate("05072026_CreateUserItemsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_items (" +
				"instance_id  INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id      TEXT    NOT NULL," +
				"item_id      INTEGER NOT NULL," +
				"item_num     INTEGER NOT NULL DEFAULT 1," +
				"favorite_flg INTEGER NOT NULL DEFAULT 0," +
				"disp_order   INTEGER NOT NULL DEFAULT 0," +
				"UNIQUE(user_id, item_id)" +
				");",
		)
	})

	migrate("17072026_CreateUserScenariosTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_scenarios (" +
				"user_id     TEXT    NOT NULL," +
				"scenario_id INTEGER NOT NULL," +
				"viewed_at   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, scenario_id)" +
				");",
		)
	})

	migrate("25042026_CreateUserCampaignTables", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_campaign_missions (" +
				"user_id          TEXT    NOT NULL," +
				"mission_id       TEXT    NOT NULL," +
				"state            INTEGER NOT NULL DEFAULT 0," +
				"attain_percent   INTEGER NOT NULL DEFAULT 0," +
				"clear_count      INTEGER NOT NULL DEFAULT 0," +
				"last_cleared_at  INTEGER NOT NULL DEFAULT 0," +
				"reward_claimed   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, mission_id)" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_campaign_decks (" +
				"user_id      TEXT    NOT NULL," +
				"deck_num     INTEGER NOT NULL," +
				"member_type  INTEGER NOT NULL," +
				"user_unit_id INTEGER NOT NULL," +
				"disporder    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, deck_num, disporder)" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_campaign_state (" +
				"user_id            TEXT PRIMARY KEY," +
				"active_mission_id  TEXT    NOT NULL DEFAULT ''," +
				"active_battle_seed INTEGER NOT NULL DEFAULT 0," +
				"saved_state        TEXT    NOT NULL DEFAULT ''" +
				");",
		)
	})

	migrate("13052026_CreateUserSummonTicketsV2", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_summon_tickets_v2 (" +
				"user_id   TEXT    NOT NULL," +
				"ticket_id INTEGER NOT NULL," +
				"count     INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, ticket_id)" +
				");",
		)
	})

	migrate("06082026_ConsolidateUserUnitStatColumns", func(p *migrationClient) {
		p.execSqlSync(
			"UPDATE user_units SET unit_lvl = unit_lv " +
				"WHERE unit_lvl = 0 AND unit_lv != 0;",
		)
		p.execSqlSync(
			"UPDATE user_units SET base_rec = base_heal " +
				"WHERE base_rec = 0 AND base_heal != 0;",
		)
		p.execSqlSync(
			"UPDATE user_units SET ext_rec = ext_heal " +
				"WHERE ext_rec = 0 AND ext_heal != 0;",
		)
		p.execSqlSync("ALTER TABLE user_units DROP COLUMN unit_lv;")
		p.execSqlSync("ALTER TABLE user_units DROP COLUMN base_heal;")
		p.execSqlSync("ALTER TABLE user_units DROP COLUMN ext_heal;")
		p.execSqlSync("ALTER TABLE user_units RENAME COLUMN add_heal TO add_rec;")
		p.execSqlSync(
			"ALTER TABLE user_units " +
				"RENAME COLUMN limit_over_heal TO limit_over_rec;",
		)
	})

	migrate("07082026_CreateUserFrontierGatesTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_frontier_gates (" +
				"user_id         TEXT    NOT NULL," +
				"frogate_id      INTEGER NOT NULL," +
				"state           INTEGER NOT NULL DEFAULT 0," +
				"progress        INTEGER NOT NULL DEFAULT 0," +
				"score           INTEGER NOT NULL DEFAULT 0," +
				"mission_id      TEXT    NOT NULL DEFAULT ''," +
				"sel_support_id  INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, frogate_id)" +
				");",
		)
	})

	migrate("07082026_AddSpecialScenarioInfo", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN special_scenario_info TEXT NOT NULL DEFAULT '';")
	})

	migrate("07082026_AddFightPointColumns", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN fight_point INTEGER NOT NULL DEFAULT 3;")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN max_fight_point INTEGER NOT NULL DEFAULT 3;")
	})

	migrate("07082026_CreateUserFrontierGateRunTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_frontier_gate_run (" +
				"user_id         TEXT    NOT NULL PRIMARY KEY," +
				"frogate_id      INTEGER NOT NULL," +
				"frogate_num     INTEGER NOT NULL DEFAULT 0," +
				"mission_status  INTEGER NOT NULL DEFAULT 0," +
				"sel_support_id  INTEGER NOT NULL DEFAULT 0" +
				");",
		)
	})

	migrate("07082026_AddFrontierGateRunParty", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN party_deck_json TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN party_units_json TEXT NOT NULL DEFAULT '';")
	})

	migrate("08082026_CreateUserDungeonKeysTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_dungeon_keys (" +
				"user_id          TEXT    NOT NULL," +
				"dungeon_key_id   INTEGER NOT NULL," +
				"possession       INTEGER NOT NULL DEFAULT 0," +
				"last_receipt_day INTEGER NOT NULL DEFAULT 0," +
				"active_type      INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, dungeon_key_id)" +
				");",
		)
	})

	migrate("09082026_AddUserScenarioInfo", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN scenario_info TEXT NOT NULL DEFAULT '';")
	})

	migrate("11082026_CreateUserEquipItemsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_equip_items (" +
				"user_id     TEXT    NOT NULL," +
				"disp_order  INTEGER NOT NULL," +
				"item_id     INTEGER NOT NULL," +
				"item_num    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, disp_order)" +
				");",
		)
	})

	migrate("14082026_AddTutorialEndFlag", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN tutorial_end_flag INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("UPDATE user_info SET tutorial_end_flag = 1 WHERE tutorial_status >= 12;")
	})

	migrate("14082026_SeedTutorialBattleItemLoadout", func(p *migrationClient) {
		p.execSqlSync(
			"INSERT INTO user_equip_items (user_id, disp_order, item_id, item_num)" +
				" SELECT i.user_id, 0, i.item_id, 1" +
				" FROM user_items i" +
				" WHERE i.item_id = 20000 AND i.item_num > 0" +
				"   AND NOT EXISTS (" +
				"     SELECT 1 FROM user_equip_items e WHERE e.user_id = i.user_id);",
		)
	})

	migrate("15082026_CreateUserPresentsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_presents (" +
				"present_id   INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id      TEXT    NOT NULL," +
				"present_type INTEGER NOT NULL," +
				"target_id    TEXT    NOT NULL DEFAULT ''," +
				"target_cnt   INTEGER NOT NULL DEFAULT 1," +
				"target_param TEXT    NOT NULL DEFAULT ''," +
				"receipt_type INTEGER NOT NULL DEFAULT 0," +
				"description  TEXT    NOT NULL DEFAULT ''," +
				"present_date INTEGER NOT NULL DEFAULT 0," +
				"receipt_date INTEGER NOT NULL DEFAULT 0," +
				"is_receipt   INTEGER NOT NULL DEFAULT 0" +
				");",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_presents_user" +
				" ON user_presents (user_id, is_receipt);",
		)
	})

	migrate("18082026_AddTownLocationHarvestState", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_town_locations ADD COLUMN period_start INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_town_locations ADD COLUMN tap_cnt INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_town_locations ADD COLUMN drop_info TEXT NOT NULL DEFAULT ''")
	})

	migrate("18082026_AddTownLocationPeriodLevel", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_town_locations ADD COLUMN period_lv INTEGER NOT NULL DEFAULT 0")
	})

	migrate("18082026_CreateUserRecipeCraftsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_recipe_crafts (" +
				"user_id     TEXT    NOT NULL," +
				"recipe_id   INTEGER NOT NULL," +
				"craft_count INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, recipe_id)" +
				");",
		)
	})

	migrate("21082026_CreateUserBraveMedalsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_brave_medals (" +
				"user_id    TEXT    NOT NULL," +
				"medal_id   TEXT    NOT NULL," +
				"possession INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, medal_id)" +
				");",
		)
	})

	migrate("23082026_CreateUserJournalTasksTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_journal_tasks (" +
				"user_id  TEXT    NOT NULL," +
				"task_key TEXT    NOT NULL," +
				"progress INTEGER NOT NULL DEFAULT 0," +
				"claimed  INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, task_key)" +
				");",
		)
	})

	migrate("24082026_CreateUserTeamArchiveTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_team_archive (" +
				"user_id                TEXT    NOT NULL," +
				"b_crystal              INTEGER NOT NULL DEFAULT 0," +
				"h_crystal              INTEGER NOT NULL DEFAULT 0," +
				"battle_spark_cnt       INTEGER NOT NULL DEFAULT 0," +
				"battle_skill_cnt       INTEGER NOT NULL DEFAULT 0," +
				"quest_mimic_cnt        INTEGER NOT NULL DEFAULT 0," +
				"battle_turn_max_damage INTEGER NOT NULL DEFAULT 0," +
				"battle_turn_max_spark  INTEGER NOT NULL DEFAULT 0," +
				"turn_max_unit_damage   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id)" +
				");",
		)
	})

	migrate("31082026_UserTeamArchiveCountersTrancheTwo", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN zel_get INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN karma_get INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN zel_use INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN karma_use INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN zel_unit_sale INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN unit_mix_cnt INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN unit_mix_elem_cnt INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN unit_evo_cnt INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN town_harvest_cnt INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN quest_challenge_cnt INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN quest_clear_cnt INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("21082026_CreateUserMysteryBoxesTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_mystery_boxes (" +
				"user_id   TEXT    NOT NULL," +
				"box_id    TEXT    NOT NULL," +
				"chest_key TEXT    NOT NULL," +
				"reward_ts INTEGER NOT NULL DEFAULT 0," +
				"expiry_ts INTEGER NOT NULL DEFAULT 0," +
				"claimed   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, box_id)" +
				");",
		)
	})

	migrate("20082026_CreateUserDailySpinTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_daily_spin (" +
				"user_id           TEXT    NOT NULL," +
				"spin_day          INTEGER NOT NULL DEFAULT 1," +
				"spins_used        INTEGER NOT NULL DEFAULT 0," +
				"last_spin_utc_day INTEGER NOT NULL DEFAULT 0," +
				"last_reward_id    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id)" +
				");",
		)
	})

	migrate("04092026_CreateUserSummonerArmsTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_summoner_arms (" +
				"user_id         TEXT    NOT NULL," +
				"summoner_arm_id TEXT    NOT NULL," +
				"exp             INTEGER NOT NULL DEFAULT 0," +
				"level           INTEGER NOT NULL DEFAULT 1," +
				"PRIMARY KEY (user_id, summoner_arm_id)" +
				");",
		)
	})

	migrate("04092026_CreateUserSummonerTable", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_summoner (" +
				"user_id TEXT    NOT NULL," +
				"sp      INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id)" +
				");",
		)
	})

	migrate("04092026_AddUserUnitsSphereExt", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN sphere_ext INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("04092026_AddUserTeamArchiveRecordCounters", func(p *migrationClient) {
		for _, col := range []string{
			"zel_item_sale     INTEGER NOT NULL DEFAULT 0",
			"unit_sum_cnt      INTEGER NOT NULL DEFAULT 0",
			"item_mix_cnt      INTEGER NOT NULL DEFAULT 0",
			"item_mix_elem_cnt INTEGER NOT NULL DEFAULT 0",
			"sphere_mix_cnt    INTEGER NOT NULL DEFAULT 0",
			"b_crystal_max     INTEGER NOT NULL DEFAULT 0",
			"h_crystal_max     INTEGER NOT NULL DEFAULT 0",
			"quest_win_cnt     INTEGER NOT NULL DEFAULT 0",
		} {
			p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN " + col + ";")
		}
	})

	migrate("04092026_AddUserTeamArchiveLoginCounters", func(p *migrationClient) {
		for _, col := range []string{
			"login_cnt INTEGER NOT NULL DEFAULT 0",
			"serial_login_day INTEGER NOT NULL DEFAULT 0",
			"last_login_day INTEGER NOT NULL DEFAULT 0",
		} {
			p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN " + col + ";")
		}
	})

	migrate("05092026_UnitSphereCapacitySentinel", func(p *migrationClient) {
		p.execSqlSync(
			"UPDATE user_units SET eqip_item_frame_id2 = -1 " +
				"WHERE sphere_ext = 0 AND eqip_item_id2 = 0;",
		)
	})

	migrate("06092026_AddUserDungeonKeysActiveUntil", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_dungeon_keys ADD COLUMN active_until INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("07092026_AddUserDungeonKeysActiveTier", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_dungeon_keys ADD COLUMN active_tier INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("11092026_AddUserCampaignMissionsRewardsGot", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_campaign_missions ADD COLUMN rewards_got TEXT NOT NULL DEFAULT '';")
	})

	migrate("11092026_AddUserCampaignStateRun", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_campaign_state ADD COLUMN run_zel INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_campaign_state ADD COLUMN run_karma INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_campaign_state ADD COLUMN run_open INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_campaign_state ADD COLUMN eqp_items TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_campaign_state ADD COLUMN rsv_items TEXT NOT NULL DEFAULT '';")
	})

	migrate("11092026_CreateUserSelectorTickets", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_selector_tickets (" +
				"user_id   TEXT    NOT NULL," +
				"ticket_id TEXT    NOT NULL," +
				"count     INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, ticket_id)" +
				");",
		)
	})

	migrate("11092026_AddFrontierGateRewards", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_frontier_gates ADD COLUMN rewards_got TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN run_score INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN run_progress INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN run_note TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN run_od_info TEXT NOT NULL DEFAULT '';")
	})

	migrate("12092026_AddFrontierGateRunRewardsAndMerit", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_frontier_gate_run ADD COLUMN run_rewards TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN achieve_point INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("12092026_CreateUserEquipBonusItems", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_equip_bonus_items (" +
				"user_id     TEXT    NOT NULL," +
				"disp_order  INTEGER NOT NULL," +
				"item_id     INTEGER NOT NULL," +
				"item_num    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, disp_order)" +
				");",
		)
	})

	migrate("12092026_CreateUserEventTokens", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_event_tokens (" +
				"user_id  TEXT    NOT NULL," +
				"token_id TEXT    NOT NULL," +
				"count    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, token_id)" +
				");",
		)
	})

	migrate("13092026_CreateUserCampaignDeckPos", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_campaign_deck_pos (" +
				"user_id       TEXT    NOT NULL," +
				"deck_num      INTEGER NOT NULL," +
				"now_point_num INTEGER NOT NULL DEFAULT 0," +
				"arrival_order INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, deck_num)" +
				");",
		)
	})

	migrate("13092026_CreateUserAchievementSubjects", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_achievement_subjects (" +
				"user_id         TEXT    NOT NULL," +
				"subject_id      TEXT    NOT NULL," +
				"reward_received INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, subject_id)" +
				");",
		)
	})

	migrate("13092026_CreateUserAchievementTrades", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_achievement_trades (" +
				"user_id  TEXT    NOT NULL," +
				"trade_id TEXT    NOT NULL," +
				"count    INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, trade_id)" +
				");",
		)
	})

	migrate("15092026_CreateUserAchievementDeliver", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_achievement_deliver (" +
				"user_id TEXT    NOT NULL," +
				"kind    INTEGER NOT NULL," +
				"day     TEXT    NOT NULL," +
				"points  INTEGER NOT NULL DEFAULT 0," +
				"amount  INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, kind, day)" +
				");",
		)
	})

	migrate("13092026_CreateUserUnitDbb", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_unit_dbb (" +
				"user_id             TEXT    NOT NULL," +
				"user_unit_id        INTEGER NOT NULL," +
				"bonded_user_unit_id INTEGER NOT NULL," +
				"dbb_id              TEXT    NOT NULL," +
				"bond_level          INTEGER NOT NULL DEFAULT 1," +
				"PRIMARY KEY (user_id, user_unit_id)" +
				");",
		)
	})

	migrate("13092026_CreateUserUnitAltArt", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_unit_alt_art (" +
				"user_id TEXT    NOT NULL," +
				"unit_id INTEGER NOT NULL," +
				"PRIMARY KEY (user_id, unit_id)" +
				");",
		)
	})

	migrate("13092026_AddUserTeamArchiveHonorCounters", func(p *migrationClient) {
		for _, col := range []string{
			"friend_p_get INTEGER NOT NULL DEFAULT 0",
			"friend_p_use INTEGER NOT NULL DEFAULT 0",
		} {
			p.execSqlSync("ALTER TABLE user_team_archive ADD COLUMN " + col + ";")
		}
	})

	migrate("13092026_AddUserInfoReinforceUserId", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN reinforce_user_id TEXT NOT NULL DEFAULT '';")
	})

	migrate("13092026_AddUserInfoHunterOrbs", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN hunter_orbs INTEGER NOT NULL DEFAULT 3;")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN hunter_orb_rest_ts INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("13092026_CreateUserSounds", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_sounds (" +
				"user_id  TEXT    NOT NULL," +
				"sound_id INTEGER NOT NULL," +
				"PRIMARY KEY (user_id, sound_id)" +
				");",
		)
	})

	migrate("13092026_AddUserInfoMissionBreak", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN mission_break_serial TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN mission_break_info TEXT NOT NULL DEFAULT '';")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN mission_break_state INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("15092026_CreateUserFriends", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_friends (" +
				"user_id       TEXT    NOT NULL," +
				"friend_id     TEXT    NOT NULL," +
				"handle_name   TEXT    NOT NULL," +
				"base_unit_id  INTEGER NOT NULL," +
				"is_dev        INTEGER NOT NULL DEFAULT 0," +
				"favorite      INTEGER NOT NULL DEFAULT 0," +
				"added_day     TEXT    NOT NULL DEFAULT ''," +
				"PRIMARY KEY (user_id, friend_id)" +
				");",
		)
	})

	migrate("17092026_AddUserInfoStarterSelector", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN starter_selector_granted INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("17092026_AddUserFriendsSpheres", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_friends ADD COLUMN sphere_1 INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_friends ADD COLUMN sphere_2 INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("20092026_ExtendUserSummoner", func(p *migrationClient) {
		for _, column := range []string{
			"sex INTEGER NOT NULL DEFAULT 1",
			"element INTEGER NOT NULL DEFAULT 1",
			"hair_id TEXT NOT NULL DEFAULT ''",
			"level INTEGER NOT NULL DEFAULT 1",
			"exp INTEGER NOT NULL DEFAULT 0",
			"level1 INTEGER NOT NULL DEFAULT 1", "exp1 INTEGER NOT NULL DEFAULT 0",
			"level2 INTEGER NOT NULL DEFAULT 1", "exp2 INTEGER NOT NULL DEFAULT 0",
			"level3 INTEGER NOT NULL DEFAULT 1", "exp3 INTEGER NOT NULL DEFAULT 0",
			"level4 INTEGER NOT NULL DEFAULT 1", "exp4 INTEGER NOT NULL DEFAULT 0",
			"level5 INTEGER NOT NULL DEFAULT 1", "exp5 INTEGER NOT NULL DEFAULT 0",
			"level6 INTEGER NOT NULL DEFAULT 1", "exp6 INTEGER NOT NULL DEFAULT 0",
			"friend_point INTEGER NOT NULL DEFAULT 0",
			"summon_limit INTEGER NOT NULL DEFAULT 1",
			"ability_info TEXT NOT NULL DEFAULT ''",
			"arm_id TEXT NOT NULL DEFAULT '10'",
			"eqp_item_id TEXT NOT NULL DEFAULT ''",
			"extra_passive_skill_id TEXT NOT NULL DEFAULT ''",
			"extra_passive_skill_id2 TEXT NOT NULL DEFAULT ''",
			"ls_spheres_created INTEGER NOT NULL DEFAULT 0",
		} {
			p.execSqlSync("ALTER TABLE user_summoner ADD COLUMN " + column + ";")
		}
	})

	migrate("20092026_CreateUserSummonerArms", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_summoner_arm_levels (" +
				"user_id TEXT    NOT NULL," +
				"arm_id  TEXT    NOT NULL," +
				"lv      INTEGER NOT NULL DEFAULT 1," +
				"exp     INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, arm_id)" +
				");",
		)
	})

	migrate("20092026_CreateBattleRecords", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_mission_continues (" +
				"user_id    TEXT    NOT NULL," +
				"mission_id TEXT    NOT NULL," +
				"PRIMARY KEY (user_id, mission_id)" +
				");",
		)
		p.execSqlSync(
			"ALTER TABLE user_team_archive" +
				" ADD COLUMN spark_cnt_max INTEGER NOT NULL DEFAULT 0;",
		)
	})

	migrate("20092026_AddNoContinueClear", func(p *migrationClient) {
		p.execSqlSync(
			"ALTER TABLE user_campaign_missions" +
				" ADD COLUMN no_continue INTEGER NOT NULL DEFAULT 0;",
		)
	})

	migrate("20092026_CreateUserDailyTasks", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_daily_tasks (" +
				"user_id         TEXT    NOT NULL," +
				"task_key        TEXT    NOT NULL," +
				"times_completed INTEGER NOT NULL DEFAULT 0," +
				"utc_day         INTEGER NOT NULL DEFAULT 0," +
				"rewarded        INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, task_key)" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_daily_task_claims (" +
				"user_id     TEXT    NOT NULL," +
				"prize_id    INTEGER NOT NULL," +
				"claim_count INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, prize_id)" +
				");",
		)
	})

	migrate("19092026_AddUserUnitsDbbUnlocked", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN dbb_unlocked INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("17092026_CreateUserGuilds", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_guilds (" +
				"guild_id       INTEGER PRIMARY KEY AUTOINCREMENT," +
				"owner_user_id  TEXT    NOT NULL," +
				"name           TEXT    NOT NULL," +
				"description    TEXT    NOT NULL DEFAULT ''," +
				"guild_art_id   INTEGER NOT NULL DEFAULT 1," +
				"experience     INTEGER NOT NULL DEFAULT 0," +
				"prestige_point INTEGER NOT NULL DEFAULT 0," +
				"created_day    TEXT    NOT NULL DEFAULT ''" +
				");",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_guild_members (" +
				"guild_id   INTEGER NOT NULL," +
				"member_id  TEXT    NOT NULL," +
				"joined_day TEXT    NOT NULL DEFAULT ''," +
				"PRIMARY KEY (guild_id, member_id)" +
				");",
		)
	})

	migrate("17092026_CreateUserLoginCampaign", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_login_campaign (" +
				"user_id      TEXT    NOT NULL PRIMARY KEY," +
				"current_day  INTEGER NOT NULL DEFAULT 0," +
				"last_day     TEXT    NOT NULL DEFAULT ''" +
				");",
		)
	})

	migrate("15092026_CreateUserGifts", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_gifts (" +
				"id           INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id      TEXT    NOT NULL," +
				"from_user_id TEXT    NOT NULL," +
				"gift_id      INTEGER NOT NULL," +
				"day          TEXT    NOT NULL," +
				"received     INTEGER NOT NULL DEFAULT 0" +
				");",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_gifts_user" +
				" ON user_gifts (user_id, received);",
		)
	})

	migrate("25092026_CreateExchangePurchases", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN guild_tokens INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_exchange_purchases (" +
				"user_id TEXT NOT NULL, shop TEXT NOT NULL, offer_id TEXT NOT NULL," +
				"count INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,shop,offer_id));",
		)
	})

	migrate("25092026_CreateUserEnteredFeatures", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_entered_features (" +
				"user_id TEXT NOT NULL, feature_id INTEGER NOT NULL CHECK(feature_id >= 0)," +
				"dungeon_id INTEGER NOT NULL CHECK(dungeon_id >= 0)," +
				"PRIMARY KEY(user_id, feature_id, dungeon_id)," +
				"CHECK(feature_id > 0 OR dungeon_id > 0));",
		)
	})

	migrate("27092026_AddUserGuildMembersMemberType", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_guild_members ADD COLUMN member_type INTEGER NOT NULL DEFAULT 4;")
	})

	migrate("29092026_AddUserInfoOpenMission", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN open_mission_id INTEGER;")
	})

	migrate("29092026_PersistentWarehouseRows", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_warehouse_rows (" +
				"instance_id INTEGER PRIMARY KEY AUTOINCREMENT CHECK(instance_id BETWEEN 1 AND 2147483647)," +
				"user_id TEXT NOT NULL, item_id INTEGER NOT NULL," +
				"item_num INTEGER NOT NULL DEFAULT 0 CHECK(item_num >= 0)," +
				"favorite_flg INTEGER NOT NULL DEFAULT 0, disp_order INTEGER NOT NULL DEFAULT 0," +
				"equip_unit_id INTEGER NOT NULL DEFAULT 0, equip_slot INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS warehouse_owner_item ON user_warehouse_rows(user_id,item_id);")
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS warehouse_equipment ON user_warehouse_rows(user_id,equip_unit_id,equip_slot)" +
				" WHERE equip_unit_id != 0;",
		)
		p.execSqlSync(
			"INSERT OR IGNORE INTO user_warehouse_rows(instance_id,user_id,item_id,item_num,favorite_flg,disp_order)" +
				" SELECT instance_id,user_id,item_id,item_num,favorite_flg,disp_order FROM user_items;",
		)
	})

	migrate("29092026_AddWarehouseSeenMark", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN warehouse_seen_id INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("29092026_UnitEnhancementPoints", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_sp INTEGER NOT NULL DEFAULT 10;")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_used_sp INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_max_sp INTEGER NOT NULL DEFAULT 100;")
	})

	migrate("29092026_MissionRunSerials", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_mission_runs (" +
				"serial INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id TEXT NOT NULL, mission_id INTEGER NOT NULL," +
				"started_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"INSERT INTO sqlite_sequence (name, seq) SELECT 'user_mission_runs', 1000000000" +
				" WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'user_mission_runs');",
		)
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN open_mission_serial INTEGER;")
	})

	migrate("30092026_WarehouseLiveRowIndex", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS warehouse_live_rows ON user_warehouse_rows(user_id,instance_id)" +
				" WHERE item_num>0 OR equip_unit_id!=0;",
		)
	})

	migrate("30092026_UnitFeSkillInfo", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN fe_skill_info TEXT NOT NULL DEFAULT '';")
	})

	migrate("02102026_MissionContinueReceipts", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_mission_continue_receipts (" +
				"user_id      TEXT    NOT NULL," +
				"run_serial   TEXT    NOT NULL," +
				"fingerprint  TEXT    NOT NULL," +
				"seq          INTEGER NOT NULL," +
				"accepted     INTEGER NOT NULL," +
				"gems_charged INTEGER NOT NULL DEFAULT 0," +
				"first_seen   INTEGER NOT NULL," +
				"last_seen    INTEGER NOT NULL," +
				"deliveries   INTEGER NOT NULL DEFAULT 1," +
				"PRIMARY KEY (user_id, run_serial, fingerprint)" +
				");",
		)
	})

	migrate("15102026_GumiLiveDeviceAccounts", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN device_key TEXT;")
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN token_hash TEXT;")
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN last_login_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS gumi_live_users_device_key " +
				"ON gumi_live_users(device_key) WHERE device_key IS NOT NULL;",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS user_info_gumi_user_id ON user_info(gumi_user_id);")
	})

	migrate("15102026_AccountTransferCodes", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS account_transfer_codes(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"code_hash TEXT NOT NULL," +
				"password_hash TEXT NOT NULL," +
				"issued_at INTEGER NOT NULL," +
				"expires_at INTEGER NOT NULL," +
				"failed_attempts INTEGER NOT NULL DEFAULT 0," +
				"locked_until INTEGER NOT NULL DEFAULT 0," +
				"last_check_ok_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS account_transfer_codes_code " +
				"ON account_transfer_codes(code_hash);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS account_transfer_attempts(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"requester TEXT NOT NULL, kind TEXT NOT NULL," +
				"ok INTEGER NOT NULL, at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_transfer_attempts_req " +
				"ON account_transfer_attempts(requester, kind, at);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS account_transfers(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"from_gumi_user_id TEXT, from_user_id TEXT NOT NULL DEFAULT ''," +
				"from_token_hash TEXT, claim_vid_hash TEXT," +
				"to_gumi_user_id TEXT NOT NULL, to_user_id TEXT NOT NULL," +
				"via TEXT NOT NULL, created_at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_transfers_from " +
				"ON account_transfers(from_gumi_user_id, created_at);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_transfers_claim " +
				"ON account_transfers(claim_vid_hash, created_at);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS transfer_device_claims(" +
				"vid_hash TEXT PRIMARY KEY NOT NULL," +
				"to_gumi_user_id TEXT NOT NULL," +
				"created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL);",
		)
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN unbound_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN model_change_count INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("16102026_CreateArenaTables", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_arena(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"rank_id INTEGER NOT NULL DEFAULT 1," +
				"max_rank_id INTEGER NOT NULL DEFAULT 1," +
				"points INTEGER NOT NULL DEFAULT 0," +
				"battle_cnt INTEGER NOT NULL DEFAULT 0," +
				"win_cnt INTEGER NOT NULL DEFAULT 0," +
				"battle_cnt_accept INTEGER NOT NULL DEFAULT 0," +
				"win_cnt_accept INTEGER NOT NULL DEFAULT 0," +
				"atk_series_win INTEGER NOT NULL DEFAULT 0," +
				"max_atk_series_win INTEGER NOT NULL DEFAULT 0," +
				"def_series_win INTEGER NOT NULL DEFAULT 0," +
				"max_def_series_win INTEGER NOT NULL DEFAULT 0," +
				"defeat_unit_cnt INTEGER NOT NULL DEFAULT 0," +
				"max_turn_damage INTEGER NOT NULL DEFAULT 0," +
				"max_turn_spark INTEGER NOT NULL DEFAULT 0," +
				"sum_b_crystal INTEGER NOT NULL DEFAULT 0," +
				"sum_h_crystal INTEGER NOT NULL DEFAULT 0," +
				"offer_user_id TEXT NOT NULL DEFAULT ''," +
				"orb_ts INTEGER NOT NULL DEFAULT 0," +
				"updated_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS arena_battle(" +
				"battle_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"attacker_id TEXT NOT NULL," +
				"defender_id TEXT NOT NULL," +
				"is_bot INTEGER NOT NULL DEFAULT 0," +
				"enemy_points INTEGER NOT NULL DEFAULT 0," +
				"enemy_team TEXT NOT NULL," +
				"enemy_party TEXT NOT NULL," +
				"enemy_units TEXT NOT NULL," +
				"enemy_message TEXT NOT NULL DEFAULT ''," +
				"my_party TEXT NOT NULL DEFAULT '[]'," +
				"my_units TEXT NOT NULL DEFAULT '[]'," +
				"bonus_type TEXT NOT NULL DEFAULT ''," +
				"bonus_param TEXT NOT NULL DEFAULT ''," +
				"status INTEGER NOT NULL DEFAULT 0," +
				"result_json TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL DEFAULT 0," +
				"settled_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS arena_battle_attacker " +
				"ON arena_battle(attacker_id, status);",
		)
	})

	migrate("16102026_RaidSchema", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_user(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"rc INTEGER NOT NULL DEFAULT 1," +
				"agreement INTEGER NOT NULL DEFAULT 0," +
				"login_world_id TEXT NOT NULL DEFAULT ''," +
				"login_room_id TEXT NOT NULL DEFAULT ''," +
				"aube INTEGER NOT NULL DEFAULT 3," +
				"aube_ts INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_room(" +
				"room_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"world_id TEXT NOT NULL," +
				"master_user_id TEXT NOT NULL," +
				"mission_id TEXT NOT NULL DEFAULT ''," +
				"quick_start INTEGER NOT NULL DEFAULT 0," +
				"playstyle_id TEXT NOT NULL DEFAULT '1'," +
				"comment TEXT NOT NULL DEFAULT ''," +
				"password TEXT NOT NULL DEFAULT ''," +
				"min_rc INTEGER NOT NULL DEFAULT 1," +
				"min_lv INTEGER NOT NULL DEFAULT 1," +
				"kick_flg INTEGER NOT NULL DEFAULT 0," +
				"midway_joinable INTEGER NOT NULL DEFAULT 0," +
				"quick_matching INTEGER NOT NULL DEFAULT 0," +
				"status INTEGER NOT NULL DEFAULT 0," +
				"helper_json TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_room_member(" +
				"room_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"ready INTEGER NOT NULL DEFAULT 0," +
				"kicked INTEGER NOT NULL DEFAULT 0," +
				"mission_status INTEGER NOT NULL DEFAULT 0," +
				"joined_at INTEGER NOT NULL," +
				"last_seen INTEGER NOT NULL," +
				"PRIMARY KEY(room_id, user_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_clear(" +
				"user_id TEXT NOT NULL," +
				"mission_id TEXT NOT NULL," +
				"cleared_at INTEGER NOT NULL," +
				"PRIMARY KEY(user_id, mission_id));",
		)
	})

	migrate("16102026_FriendRelations", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN friend_id TEXT;")
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS user_info_friend_id " +
				"ON user_info(friend_id) WHERE friend_id IS NOT NULL;",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_relations(" +
				"user_id TEXT NOT NULL, other_id TEXT NOT NULL," +
				"state INTEGER NOT NULL, favorite INTEGER NOT NULL DEFAULT 0," +
				"created_at INTEGER NOT NULL," +
				"PRIMARY KEY (user_id, other_id));",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS user_relations_other " +
				"ON user_relations(other_id, state);",
		)
	})

	migrate("16102026_FriendRosterSeedOnce", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN friends_seeded INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync(
			"UPDATE user_info SET friends_seeded = 1" +
				" WHERE id IN (SELECT user_id FROM user_friends)" +
				" OR id IN (SELECT user_id FROM user_relations WHERE state = 1);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS user_units_user_id ON user_units(user_id);")
	})

	migrate("16102026_CreateUnitStatBasis", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS unit_stat_basis(" +
				"unit_id INTEGER PRIMARY KEY," +
				"max_lv INTEGER NOT NULL," +
				"min_hp INTEGER NOT NULL," +
				"max_hp INTEGER NOT NULL," +
				"min_atk INTEGER NOT NULL," +
				"max_atk INTEGER NOT NULL," +
				"min_def INTEGER NOT NULL," +
				"max_def INTEGER NOT NULL," +
				"min_rec INTEGER NOT NULL," +
				"max_rec INTEGER NOT NULL," +
				"imp_caps TEXT NOT NULL DEFAULT '');",
		)
	})

	migrate("16102026_RaidField", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_room_mission(" +
				"room_mission_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"room_id INTEGER NOT NULL," +
				"mission_id TEXT NOT NULL," +
				"result INTEGER NOT NULL DEFAULT 1," +
				"started_at INTEGER NOT NULL," +
				"time_limit INTEGER NOT NULL," +
				"ended_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_user(" +
				"room_mission_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"now_point INTEGER NOT NULL," +
				"dst_point INTEGER NOT NULL," +
				"player_rest INTEGER NOT NULL DEFAULT 3," +
				"camp_flg INTEGER NOT NULL DEFAULT 0," +
				"search_info TEXT NOT NULL DEFAULT ''," +
				"battle_serial INTEGER NOT NULL DEFAULT 0," +
				"battle_boss INTEGER NOT NULL DEFAULT 0," +
				"battle_boss_id TEXT NOT NULL DEFAULT ''," +
				"battle_point INTEGER NOT NULL DEFAULT 0," +
				"last_event_id INTEGER NOT NULL DEFAULT 0," +
				"warp_pending INTEGER NOT NULL DEFAULT 0," +
				"boss_escape INTEGER NOT NULL DEFAULT 0," +
				"status INTEGER NOT NULL DEFAULT 1," +
				"ended INTEGER NOT NULL DEFAULT 0," +
				"drops TEXT NOT NULL DEFAULT ''," +
				"result_json TEXT NOT NULL DEFAULT ''," +
				"PRIMARY KEY(room_mission_id, user_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_party(" +
				"room_mission_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"disp_order INTEGER NOT NULL," +
				"user_unit_id TEXT NOT NULL," +
				"unit_id TEXT NOT NULL," +
				"unit_lv INTEGER NOT NULL DEFAULT 1," +
				"member_type INTEGER NOT NULL DEFAULT 1," +
				"friend_id TEXT NOT NULL DEFAULT ''," +
				"unit_type_id TEXT NOT NULL DEFAULT ''," +
				"img_type INTEGER NOT NULL DEFAULT 0," +
				"max_hp INTEGER NOT NULL," +
				"now_hp INTEGER NOT NULL," +
				"hel INTEGER NOT NULL DEFAULT 0," +
				"bb_gauge INTEGER NOT NULL DEFAULT 0," +
				"sb_gauge INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY(room_mission_id, user_id, disp_order));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_boss(" +
				"room_mission_id INTEGER NOT NULL," +
				"mission_boss_id TEXT NOT NULL," +
				"boss_id TEXT NOT NULL," +
				"current_point INTEGER NOT NULL," +
				"visible INTEGER NOT NULL DEFAULT 1," +
				"parts_json TEXT NOT NULL," +
				"PRIMARY KEY(room_mission_id, mission_boss_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_event(" +
				"room_mission_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"event_id INTEGER NOT NULL," +
				"type INTEGER NOT NULL," +
				"applied_at INTEGER NOT NULL," +
				"PRIMARY KEY(room_mission_id, user_id, event_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_bag(" +
				"room_mission_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"frame_id INTEGER NOT NULL," +
				"item_id TEXT NOT NULL," +
				"num INTEGER NOT NULL," +
				"PRIMARY KEY(room_mission_id, user_id, frame_id));",
		)
		p.execSqlSync("ALTER TABLE raid_room ADD COLUMN mission_start_flg INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_room ADD COLUMN current_room_mission_id INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_room ADD COLUMN closed_at INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("16102026_RaidMultiplayer", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE raid_room ADD COLUMN mission_started_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_room ADD COLUMN password_flg INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_room_member ADD COLUMN helper_json TEXT NOT NULL DEFAULT '';")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_chat(" +
				"log_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"room_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"chat_type TEXT NOT NULL," +
				"content TEXT NOT NULL," +
				"created_at INTEGER NOT NULL);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS raid_chat_room ON raid_chat(room_id, log_id);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS raid_chat_user ON raid_chat(user_id, created_at);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_blacklist(" +
				"user_id TEXT NOT NULL," +
				"target_user_id TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"PRIMARY KEY(user_id, target_user_id));",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS raid_blacklist_target ON raid_blacklist(target_user_id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_user_stat(" +
				"user_id TEXT NOT NULL," +
				"stat TEXT NOT NULL," +
				"value INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY(user_id, stat));",
		)
	})

	migrate("16102026_RaidCampItems", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_equip_items(" +
				"user_id TEXT NOT NULL," +
				"kind INTEGER NOT NULL," +
				"disp_order INTEGER NOT NULL," +
				"item_id INTEGER NOT NULL," +
				"item_num INTEGER NOT NULL," +
				"PRIMARY KEY(user_id, kind, disp_order));",
		)
		p.execSqlSync("ALTER TABLE raid_mission_bag ADD COLUMN new_flg INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_mission_user ADD COLUMN camp_since INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE raid_mission_user ADD COLUMN healed_until INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("16102026_RaidKills", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS raid_mission_kill(" +
				"room_mission_id INTEGER NOT NULL," +
				"monster_id TEXT NOT NULL," +
				"num INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY(room_mission_id, monster_id));",
		)
	})

	migrate("17102026_TrialDecks", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_trial_decks (" +
				"user_id      TEXT    NOT NULL," +
				"deck_num     INTEGER NOT NULL," +
				"disp_order   INTEGER NOT NULL," +
				"member_type  INTEGER NOT NULL," +
				"user_unit_id INTEGER NOT NULL," +
				"PRIMARY KEY (user_id, deck_num, disp_order)" +
				");",
		)
	})

	migrate("17102026_UnitBoxRebase", func(p *migrationClient) {
		p.execSqlSync("UPDATE user_info SET max_unit_count = max_unit_count * 4 WHERE max_unit_count > 0;")
	})

	migrate("17102026_GuildSocial", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_guild_requests (" +
				"request_id   INTEGER PRIMARY KEY AUTOINCREMENT," +
				"guild_id     INTEGER NOT NULL," +
				"user_id      TEXT    NOT NULL," +
				"kind         INTEGER NOT NULL," +
				"from_user_id TEXT    NOT NULL DEFAULT ''," +
				"created_at   INTEGER NOT NULL DEFAULT 0," +
				"UNIQUE (guild_id, user_id, kind)" +
				");",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_guild_requests_user" +
				" ON user_guild_requests (user_id, kind);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_guild_board (" +
				"post_id    INTEGER PRIMARY KEY AUTOINCREMENT," +
				"guild_id   INTEGER NOT NULL," +
				"user_id    TEXT    NOT NULL," +
				"message    TEXT    NOT NULL," +
				"created_at INTEGER NOT NULL DEFAULT 0" +
				");",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_guild_board_guild" +
				" ON user_guild_board (guild_id, post_id);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_guild_members_member" +
				" ON user_guild_members (member_id);",
		)
		p.execSqlSync("ALTER TABLE user_guild_members ADD COLUMN board_seen_post INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("18102026_UserGiftsSendIndexes", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_gifts_from_day" +
				" ON user_gifts (from_user_id, day);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_gifts_pair_day" +
				" ON user_gifts (user_id, from_user_id, day);",
		)
	})

	migrate("18102026_HelperLends", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_helper_lends (" +
				"user_id     TEXT    NOT NULL," +
				"borrower_id TEXT    NOT NULL," +
				"day         TEXT    NOT NULL," +
				"honor       INTEGER NOT NULL," +
				"created_at  INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, borrower_id, day));",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_helper_lends_borrower" +
				" ON user_helper_lends (borrower_id);",
		)
	})

	migrate("18102026_MissionRunHunterOrb", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_mission_runs ADD COLUMN hunter_orb_paid_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_mission_runs ADD COLUMN hunter_orb_tag TEXT NOT NULL DEFAULT '';")
	})

	migrate("18102026_CreateUserDailyChallenges", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_daily_challenges (" +
				"user_id         TEXT    NOT NULL," +
				"window_day      INTEGER NOT NULL," +
				"subject_id      INTEGER NOT NULL," +
				"state           INTEGER NOT NULL DEFAULT 1," +
				"progress        INTEGER NOT NULL DEFAULT 0," +
				"reward_received INTEGER NOT NULL DEFAULT 0," +
				"fail_notified   INTEGER NOT NULL DEFAULT 0," +
				"accepted_at     INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, window_day, subject_id));",
		)
	})

	migrate("18102026_FrontierHunterScores", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_frohun_scores (" +
				"user_id    TEXT    NOT NULL," +
				"cycle      INTEGER NOT NULL," +
				"mission_id INTEGER NOT NULL," +
				"event_id   INTEGER NOT NULL DEFAULT 0," +
				"best_score INTEGER NOT NULL DEFAULT 0," +
				"service    INTEGER NOT NULL DEFAULT 0," +
				"runs       INTEGER NOT NULL DEFAULT 0," +
				"clears     INTEGER NOT NULL DEFAULT 0," +
				"sparks     INTEGER NOT NULL DEFAULT 0," +
				"overkills  INTEGER NOT NULL DEFAULT 0," +
				"multikills INTEGER NOT NULL DEFAULT 0," +
				"bbkills    INTEGER NOT NULL DEFAULT 0," +
				"oneturns   INTEGER NOT NULL DEFAULT 0," +
				"updated_at INTEGER NOT NULL DEFAULT 0," +
				"best_at       INTEGER NOT NULL DEFAULT 0," +
				"service_at    INTEGER NOT NULL DEFAULT 0," +
				"runs_at       INTEGER NOT NULL DEFAULT 0," +
				"sparks_at     INTEGER NOT NULL DEFAULT 0," +
				"overkills_at  INTEGER NOT NULL DEFAULT 0," +
				"multikills_at INTEGER NOT NULL DEFAULT 0," +
				"bbkills_at    INTEGER NOT NULL DEFAULT 0," +
				"oneturns_at   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, cycle, mission_id));",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS idx_user_frohun_scores_cycle" +
				" ON user_frohun_scores (cycle, user_id);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_frohun_rewards (" +
				"user_id   TEXT    NOT NULL," +
				"cycle     INTEGER NOT NULL," +
				"reward_id INTEGER NOT NULL," +
				"paid_at   INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, cycle, reward_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_frohun_claims (" +
				"user_id    TEXT    NOT NULL," +
				"cycle      INTEGER NOT NULL," +
				"event_id   INTEGER NOT NULL DEFAULT 0," +
				"final_rank INTEGER NOT NULL DEFAULT 0," +
				"service    INTEGER NOT NULL DEFAULT 0," +
				"hr_before  INTEGER NOT NULL DEFAULT 1," +
				"hr_after   INTEGER NOT NULL DEFAULT 1," +
				"claimed_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, cycle));",
		)
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN hunter_rank INTEGER NOT NULL DEFAULT 1;")
	})

	migrate("18102026_DailyTaskDayAt0800", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS server_state (" +
				"name  TEXT    PRIMARY KEY NOT NULL," +
				"value INTEGER NOT NULL" +
				");")
		shift := p.env.GameDayShiftAt(p.env.UnixNow())
		// OR IGNORE: a recorded shift never changes, even when rerunning.
		p.execSqlSync(
			"INSERT OR IGNORE INTO server_state (name, value) VALUES ($1, $2);",
			p.env.DayClockKeys.DailyTasks, shift)
		p.log.Info(fmt.Sprintf("Daily tasks now turn over at 08:00 UTC (day shift %d)", shift))
	})

	migrate("18102026_DailySpinAndGiftsDayAt0800", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS server_state (" +
				"name  TEXT    PRIMARY KEY NOT NULL," +
				"value INTEGER NOT NULL" +
				");")
		shift := p.env.GameDayShiftAt(p.env.UnixNow())
		// OR IGNORE: a recorded shift never changes, even when rerunning.
		p.execSqlSync(
			"INSERT OR IGNORE INTO server_state (name, value) VALUES ($1, $2);",
			p.env.DayClockKeys.DailySpin, shift)
		p.execSqlSync(
			"INSERT OR IGNORE INTO server_state (name, value) VALUES ($1, $2);",
			p.env.DayClockKeys.Gifts, shift)
		p.log.Info(fmt.Sprintf("The daily spin and the gift day now turn over at 08:00 UTC (day shift %d)", shift))
	})

	migrate("19102026_UnitExtraPassiveSkills", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN extra_passive_skill_id2 INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN add_extra_passive_skill_id INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync("ALTER TABLE user_presents ADD COLUMN unit_extra_skill INTEGER NOT NULL DEFAULT 0")
		filled := p.execSqlSync(
			"UPDATE user_units SET add_extra_passive_skill_id = "+p.env.RandomElgifSkillSQL()+
				" WHERE CAST(unit_id AS INTEGER) = $1 AND add_extra_passive_skill_id = 0;",
			p.env.ElgifUnitID)
		queued := p.execSqlSync(
			"UPDATE user_presents SET unit_extra_skill = "+p.env.RandomElgifSkillSQL()+
				" WHERE present_type = 6 AND CAST(target_id AS INTEGER) = $1 AND is_receipt = 0;",
			p.env.ElgifUnitID)
		p.log.Info(fmt.Sprintf("Elgif skills: %d Elgif(s) and %d unclaimed Elgif present(s) given a skill",
			filled.AffectedRows(), queued.AffectedRows()))
	})

	migrate("19102026_CreateUserUnitPick", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_unit_pick (" +
				"user_id      TEXT    NOT NULL PRIMARY KEY," +
				"unit_id      INTEGER NOT NULL," +
				"unit_type    INTEGER NOT NULL," +
				"ticket_id    TEXT    NOT NULL," +
				"user_unit_id INTEGER," +
				"reply_json   TEXT," +
				"picked_at    INTEGER NOT NULL" +
				");",
		)
	})

	migrate("19102026_AccountResetQueue", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS account_reset_queue(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id TEXT NOT NULL," +
				"gumi_user_id TEXT NOT NULL DEFAULT ''," +
				"requested_at INTEGER NOT NULL," +
				"state TEXT NOT NULL DEFAULT 'queued'," +
				"handled_at INTEGER," +
				"note TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_reset_queue_state " +
				"ON account_reset_queue(state, user_id);",
		)
	})

	migrate("20102026_GumiLiveUsersLastLoginIndex", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS gumi_live_users_last_login " +
				"ON gumi_live_users(last_login_at);",
		)
	})

	migrate("20102026_MeritPointLifetimeTotal", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN achieve_point_total INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("CREATE TEMP TABLE merit_seed_prices (trade_id TEXT PRIMARY KEY, price INTEGER NOT NULL);")
		for _, offer := range p.env.AchievementTradeMst() {
			p.execSqlSync("INSERT OR REPLACE INTO merit_seed_prices (trade_id, price) VALUES ($1, $2);",
				strconv.FormatInt(int64(offer.ID), 10), int64(offer.Price))
		}
		p.execSqlSync(
			"UPDATE user_info SET achieve_point_total = achieve_point + COALESCE((" +
				"SELECT SUM(t.count * m.price) FROM user_achievement_trades t" +
				" JOIN merit_seed_prices m ON m.trade_id = t.trade_id" +
				" WHERE t.user_id = user_info.id), 0);")
		p.execSqlSync("DROP TABLE merit_seed_prices;")
	})

	migrate("20102026_BestClearTurns", func(p *migrationClient) {
		p.execSqlSync(
			"ALTER TABLE user_campaign_missions" +
				" ADD COLUMN best_turns INTEGER NOT NULL DEFAULT 0;",
		)
	})

	migrate("20102026_AchievementTradePeriod", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_achievement_trades ADD COLUMN period INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("21102026_ItemBoxRebase", func(p *migrationClient) {
		p.execSqlSync(
			"UPDATE user_info SET max_warehouse_count =" +
				" MIN(3200, 200 + 4 * MAX(max_warehouse_count - 100, 0));",
		)
	})

	migrate("21102026_UserUnitSource", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN source TEXT NOT NULL DEFAULT '';")
	})

	migrate("21102026_LevelRace", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS level_race (" +
				"seq        INTEGER PRIMARY KEY AUTOINCREMENT," +
				"user_id    TEXT    NOT NULL UNIQUE," +
				"reached_at INTEGER NOT NULL" +
				");")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS server_state (" +
				"name  TEXT    PRIMARY KEY NOT NULL," +
				"value INTEGER NOT NULL" +
				");")
		p.execSqlSync(
			"INSERT OR IGNORE INTO server_state (name, value) VALUES ('level_race_started', $1);",
			p.env.UnixNow())
	})

	migrate("22102026_RacePick", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_race_pick (" +
				"user_id      TEXT    NOT NULL PRIMARY KEY," +
				"place        INTEGER NOT NULL," +
				"granted_at   INTEGER NOT NULL," +
				"unit_id      INTEGER," +
				"unit_type    INTEGER," +
				"ticket_id    TEXT," +
				"user_unit_id INTEGER," +
				"reply_json   TEXT," +
				"picked_at    INTEGER NOT NULL DEFAULT 0" +
				");",
		)
	})

	migrate("22102026_UnitOmniLevel", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN omni_level INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("23102026_GumiDeviceHint", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN device_hint TEXT;")
		p.execSqlSync("ALTER TABLE gumi_live_users ADD COLUMN device_hint_key TEXT;")
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS gumi_live_users_device_hint " +
				"ON gumi_live_users(device_hint) WHERE device_hint IS NOT NULL;",
		)
	})

	migrate("23102026_UnitDictionaryOwnedForms", func(p *migrationClient) {
		p.execSqlSync(
			"INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id) " +
				"SELECT DISTINCT user_id, CAST(unit_id AS INTEGER) FROM user_units " +
				"WHERE CAST(unit_id AS INTEGER) > 0;",
		)
	})

	migrate("23102026_CreateColosseumTables", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_colosseum(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"cbp INTEGER NOT NULL DEFAULT 0," +
				"total_cbp INTEGER NOT NULL DEFAULT 0," +
				"ticket_day INTEGER NOT NULL DEFAULT 0," +
				"notice TEXT NOT NULL DEFAULT ''," +
				"last_enemy TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_colosseum_class(" +
				"user_id TEXT NOT NULL," +
				"class_id INTEGER NOT NULL," +
				"season_id TEXT NOT NULL DEFAULT ''," +
				"points INTEGER NOT NULL DEFAULT 0," +
				"season_battle_cnt INTEGER NOT NULL DEFAULT 0," +
				"battle_cnt INTEGER NOT NULL DEFAULT 0," +
				"win_cnt INTEGER NOT NULL DEFAULT 0," +
				"battle_cnt_accept INTEGER NOT NULL DEFAULT 0," +
				"win_cnt_accept INTEGER NOT NULL DEFAULT 0," +
				"atk_series_win INTEGER NOT NULL DEFAULT 0," +
				"max_atk_series_win INTEGER NOT NULL DEFAULT 0," +
				"all_win_cnt INTEGER NOT NULL DEFAULT 0," +
				"all_series_win INTEGER NOT NULL DEFAULT 0," +
				"max_all_series_win INTEGER NOT NULL DEFAULT 0," +
				"atk_party TEXT NOT NULL DEFAULT '[]'," +
				"def_party TEXT NOT NULL DEFAULT '[]'," +
				"atk_formation INTEGER NOT NULL DEFAULT 101," +
				"atk_support INTEGER NOT NULL DEFAULT 600," +
				"def_formation INTEGER NOT NULL DEFAULT 201," +
				"def_support INTEGER NOT NULL DEFAULT 400," +
				"updated_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, class_id));",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS user_colosseum_class_rank" +
				" ON user_colosseum_class(class_id, season_id, points);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_colosseum_season(" +
				"user_id TEXT NOT NULL," +
				"season_id TEXT NOT NULL," +
				"class_id INTEGER NOT NULL," +
				"points INTEGER NOT NULL DEFAULT 0," +
				"position INTEGER NOT NULL DEFAULT 0," +
				"battle_cnt INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, season_id, class_id));",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS user_colosseum_season_rank" +
				" ON user_colosseum_season(season_id, class_id, points);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS colosseum_battle(" +
				"battle_id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"attacker_id TEXT NOT NULL," +
				"defender_id TEXT NOT NULL," +
				"class_id INTEGER NOT NULL," +
				"season_id TEXT NOT NULL DEFAULT ''," +
				"is_bot INTEGER NOT NULL DEFAULT 0," +
				"tickets INTEGER NOT NULL DEFAULT 1," +
				"enemy_json TEXT NOT NULL DEFAULT ''," +
				"party_json TEXT NOT NULL DEFAULT ''," +
				"bonus_type TEXT NOT NULL DEFAULT ''," +
				"bonus_param TEXT NOT NULL DEFAULT ''," +
				"status INTEGER NOT NULL DEFAULT 0," +
				"result_json TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL DEFAULT 0," +
				"settled_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS colosseum_battle_attacker ON colosseum_battle(attacker_id, status);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS user_colosseum_reward(" +
				"user_id TEXT NOT NULL," +
				"reward_id INTEGER NOT NULL," +
				"received_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, reward_id));",
		)
	})

	migrate("24102026_ColosseumRewardStage", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_colosseum ADD COLUMN reward_stage INTEGER NOT NULL DEFAULT 1;")
	})

	migrate("23102026_UnitDictionaryLowerForms", func(p *migrationClient) {
		var pairs strings.Builder
		for _, row := range p.env.UnitEvoMst() {
			if pairs.Len() > 0 {
				pairs.WriteByte(',')
			}
			pairs.WriteString("(" + strconv.FormatInt(int64(row.UnitID), 10) + "," + strconv.FormatInt(int64(row.EvoUnitID), 10) + ")")
		}
		if pairs.Len() == 0 {
			// Identical to the C++: the migration is still recorded as done.
			p.log.Error("UnitDictionaryLowerForms: no unit evolution table; nothing backfilled")
			return
		}
		p.execSqlSync("CREATE TEMP TABLE evo_lower (lower_id INTEGER NOT NULL, evo_id INTEGER NOT NULL);")
		p.execSqlSync("INSERT INTO evo_lower (lower_id, evo_id) VALUES " + pairs.String() + ";")
		p.execSqlSync("CREATE INDEX temp.evo_lower_evo ON evo_lower (evo_id);")
		var total int64
		for pass := 0; pass < 16; pass++ {
			added := p.execSqlSync(
				"INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id) " +
					"SELECT d.user_id, e.lower_id FROM user_unit_dictionary d " +
					"JOIN evo_lower e ON e.evo_id = d.unit_id;").AffectedRows()
			total += added
			if added == 0 {
				break
			}
		}
		p.execSqlSync("DROP TABLE temp.evo_lower;")
		p.log.Info(fmt.Sprintf("UnitDictionaryLowerForms: %d lower forms added", total))
	})

	migrate("23102026_RaidBossEncounters", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE raid_mission_user ADD COLUMN boss_encounters TEXT NOT NULL DEFAULT '';")
	})

	migrate("24102026_SandboxMode", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN sandbox_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN sandbox_asked_at INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS user_info_sandbox ON user_info(id) WHERE sandbox_at > 0;")
	})

	migrate("24102026_UnitImgType", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_units ADD COLUMN unit_img_type INTEGER NOT NULL DEFAULT 0;")
	})

	migrate("24102026_SummonerStPointsTotal", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_summoner ADD COLUMN st_points_total INTEGER NOT NULL DEFAULT 0;")
		p.execSqlSync("UPDATE user_summoner SET st_points_total = MAX(friend_point, 0);")
	})

	migrate("25102026_BurstCalendarTokens", func(p *migrationClient) {
		// Odd days pay 200 (days 1-3), 400 (5-21) and 500 (23-25).
		owed := "CASE"
		var total int32
		for day := int32(1); day <= 25; day++ {
			if day%2 == 1 {
				switch {
				case day <= 3:
					total += 200
				case day <= 21:
					total += 400
				default:
					total += 500
				}
			}
			owed += " WHEN c.current_day = " + strconv.FormatInt(int64(day), 10) + " THEN " + strconv.FormatInt(int64(total), 10)
		}
		owed += " ELSE " + strconv.FormatInt(int64(total), 10) + " END"
		p.execSqlSync(
			"INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, receipt_type," +
				" description, present_date)" +
				" SELECT c.user_id, 8004, '61', " + owed + ", 0," +
				" 'Burst Tokens from the Brave Burst login calendar', CAST(strftime('%s', 'now') AS INTEGER)" +
				" FROM user_login_campaign c JOIN user_info i ON i.id = c.user_id" +
				" WHERE c.current_day >= 1;")
	})

	migrate("25102026_AutoSell", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE user_info ADD COLUMN auto_sell INTEGER NOT NULL DEFAULT 0;")
	})
}
