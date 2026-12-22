package db

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testEnv returns the dependencies of the migrations, reproduced from the C++
// (GameDay.hpp, ExtraSkills.hpp) with a fixed clock and a small cache.
func testEnv() *MigrationEnv {
	floorDiv := func(v, d int64) int64 {
		if v >= 0 {
			return v / d
		}
		return -((-v + d - 1) / d)
	}
	return &MigrationEnv{
		UnixNow: func() int64 { return 1793904535 },
		GameDayShiftAt: func(t int64) int64 {
			return floorDiv(t, 86400) - floorDiv(t-8*3600, 86400)
		},
		DayClockKeys: DayClockKeys{
			DailyTasks: "daily_task_day_shift",
			DailySpin:  "daily_spin_day_shift",
			Gifts:      "gift_day_shift",
		},
		RandomElgifSkillSQL: func() string {
			skills := []int{1012700, 1012710, 1012720, 1012730, 1012740, 1012750, 1012760, 1012770,
				1012780, 1012790, 1015800, 1015810, 1015820, 1015830, 1015840}
			sql := fmt.Sprintf("CASE abs(random()) %% %d", len(skills))
			for i, s := range skills {
				sql += fmt.Sprintf(" WHEN %d THEN %d", i, s)
			}
			return sql + " END"
		},
		ElgifUnitID: 50792,
		AchievementTradeMst: func() []AchievementTradeOffer {
			return []AchievementTradeOffer{{ID: 1, Price: 100}, {ID: 2, Price: 250}}
		},
		UnitEvoMst: func() []UnitEvo {
			return []UnitEvo{{UnitID: 10011, EvoUnitID: 10012}, {UnitID: 10012, EvoUnitID: 10013}}
		},
	}
}

func migratedTest(t *testing.T) *DB {
	t.Helper()
	d := openTest(t)
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func TestMigrateFresh(t *testing.T) {
	d := migratedTest(t)
	var names []string
	var all []migrationEntry
	registerMigrations(&all)
	for _, m := range all {
		names = append(names, m.name)
	}
	if len(names) != 124 {
		t.Errorf("%d migrations, 124 en C++", len(names))
	}
	var recorded []string
	for _, row := range mustExec(t, d, "SELECT hash FROM migration_status ORDER BY rowid;").Rows() {
		recorded = append(recorded, row.String("hash"))
	}
	if !slices.Equal(recorded, names) {
		t.Errorf("migration_status out of order:\n%v\n%v", recorded, names)
	}

	seq := map[string]int64{}
	for _, row := range mustExec(t, d, "SELECT name, seq FROM sqlite_sequence;").Rows() {
		seq[row.String("name")] = row.Int64("seq")
	}
	// Initial id values set by the migrations.
	for name, want := range map[string]int64{"user_units": 999, "user_mission_runs": 1000000000} {
		if seq[name] != want {
			t.Errorf("sqlite_sequence %s = %d, expected %d", name, seq[name], want)
		}
	}
	state := map[string]int64{}
	for _, row := range mustExec(t, d, "SELECT name, value FROM server_state;").Rows() {
		state[row.String("name")] = row.Int64("value")
	}
	want := map[string]int64{
		"daily_task_day_shift": 0, "daily_spin_day_shift": 0, "gift_day_shift": 0,
		"level_race_started": 1793904535,
	}
	if fmt.Sprint(state) != fmt.Sprint(want) {
		t.Errorf("server_state = %v, expected %v", state, want)
	}

	// Go extension: the migrations specific to the Go, in their own tracking.
	if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
		t.Errorf("go_migration_status = %v, expected %v", got, extensionMigrationNames())
	}

	// A second pass does nothing.
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatal(err)
	}
	if n := mustExec(t, d, "SELECT count(*) AS n FROM migration_status;").Front().Int32("n"); n != 124 {
		t.Errorf("%d migrations after a second pass", n)
	}
	if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
		t.Errorf("go_migration_status after a second pass = %v", got)
	}
}

// extensionStatus returns the recorded extension migrations, in the order of the names of
// extensionMigrationNames (set comparison: SQLite and PostgreSQL).
func extensionStatus(t *testing.T, d *DB) []string {
	t.Helper()
	have := map[string]bool{}
	for _, row := range mustExec(t, d, "SELECT hash FROM go_migration_status;").Rows() {
		have[row.String("hash")] = true
	}
	var out []string
	for _, name := range extensionMigrationNames() {
		if have[name] {
			out = append(out, name)
			delete(have, name)
		}
	}
	for name := range have {
		out = append(out, "unknown:"+name)
	}
	return out
}

// Go extension: a database migrated before the extension migrations (older Go
// server, or the oracle's database) receives them at the next startup, without losing
// anything or touching migration_status.
func TestMigrateExtensionsOnExistingBase(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, d *DB, wantC []string) {
		t.Helper()
		var gotC []string
		for _, row := range mustExec(t, d, "SELECT hash FROM migration_status ORDER BY rowid;").Rows() {
			gotC = append(gotC, row.String("hash"))
		}
		if !slices.Equal(gotC, wantC) {
			t.Errorf("migration_status changed:\n%v\n%v", gotC, wantC)
		}
		if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
			t.Errorf("go_migration_status = %v", got)
		}
		for _, name := range extensionTables {
			if mustExec(t, d, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = $1;", name).Empty() {
				t.Errorf("extension table %s missing", name)
			}
		}
	}

	t.Run("Go database from before the extension", func(t *testing.T) {
		d := migratedTest(t)
		for _, name := range extensionTables {
			mustExec(t, d, "DROP TABLE "+name+";")
		}
		mustExec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ('u1', 'g1', 'd1', 'Hero');")
		var all []migrationEntry
		registerMigrations(&all)
		var want []string
		for _, m := range all {
			want = append(want, m.name)
		}
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatal(err)
		}
		check(t, d, want)
		if row := mustExec(t, d, "SELECT username FROM user_info WHERE id = 'u1';"); row.Front().String("username") != "Hero" {
			t.Error("player lost")
		}
		mustExec(t, d, "INSERT INTO player_accounts (user_id, username, username_key, password_hash, created_at, updated_at)"+
			" VALUES ('u1', 'Hero', 'hero', 'x', 1, 1);")
		if _, err := d.Exec(ctx, "INSERT INTO player_accounts (user_id, username, username_key, password_hash, created_at, updated_at)"+
			" VALUES ('u2', 'HERO', 'hero', 'x', 1, 1);"); err == nil {
			t.Error("duplicate username accepted")
		}
	})

	t.Run("oracle database", func(t *testing.T) {
		d := openOracleCopy(t)
		if d == nil {
			t.Skip("oracle database missing")
		}
		var want []string
		for _, row := range mustExec(t, d, "SELECT hash FROM migration_status ORDER BY rowid;").Rows() {
			want = append(want, row.String("hash"))
		}
		users := mustExec(t, d, "SELECT count(*) AS n FROM user_info;").Front().Int64("n")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatal(err)
		}
		check(t, d, want)
		if n := mustExec(t, d, "SELECT count(*) AS n FROM user_info;").Front().Int64("n"); n != users {
			t.Errorf("%d players, %d before", n, users)
		}
	})
}

func TestMigrateEnvRequired(t *testing.T) {
	d := openTest(t)
	if err := d.Migrate(context.Background(), nil); err == nil {
		t.Error("Migrate without MigrationEnv accepted")
	}
	env := testEnv()
	env.UnitEvoMst = nil
	if err := d.Migrate(context.Background(), env); err == nil || !strings.Contains(err.Error(), "UnitEvoMst") {
		t.Errorf("MigrationEnv incomplete: %v", err)
	}
}

// The data migrations, on a database that already holds players.
func TestMigrationDataBackfills(t *testing.T) {
	d := migratedTest(t)
	ctx := context.Background()
	// 23102026_UnitDictionaryLowerForms then 25102026_BurstCalendarTokens,
	// replayed on rows inserted afterwards.
	mustExec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ('u1', 'g1', 'd1');")
	mustExec(t, d, "INSERT INTO user_unit_dictionary (user_id, unit_id) VALUES ('u1', 10013);")
	mustExec(t, d, "INSERT INTO user_login_campaign (user_id, current_day) VALUES ('u1', 4);")
	mustExec(t, d, "DELETE FROM migration_status WHERE hash IN ('23102026_UnitDictionaryLowerForms', '25102026_BurstCalendarTokens');")
	if err := d.Migrate(ctx, testEnv()); err != nil {
		t.Fatal(err)
	}
	var units []string
	for _, row := range mustExec(t, d, "SELECT unit_id FROM user_unit_dictionary WHERE user_id = 'u1' ORDER BY unit_id;").Rows() {
		units = append(units, row.String("unit_id"))
	}
	if strings.Join(units, ",") != "10011,10012,10013" {
		t.Errorf("lower forms: %v", units)
	}
	// Day 4 claimed: 200 (d1) + 200 (d3) = 400 tokens.
	row := mustExec(t, d, "SELECT present_type, target_id, target_cnt FROM user_presents WHERE user_id = 'u1';").Front()
	if row.Int32("present_type") != 8004 || row.String("target_id") != "61" || row.Int32("target_cnt") != 400 {
		t.Errorf("present: %d %s %d", row.Int32("present_type"), row.String("target_id"), row.Int32("target_cnt"))
	}
}

// schemaObject is a row of sqlite_master.
type schemaObject struct {
	Type    string  `json:"type"`
	Name    string  `json:"name"`
	TblName string  `json:"tbl_name"`
	SQL     *string `json:"sql"`
}

func dumpSchema(t *testing.T, d *DB) []schemaObject {
	t.Helper()
	var out []schemaObject
	for _, row := range mustExec(t, d, "SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name;").Rows() {
		o := schemaObject{Type: row.String("type"), Name: row.String("name"), TblName: row.String("tbl_name")}
		if !row.IsNull("sql") {
			s := row.String("sql")
			o.SQL = &s
		}
		out = append(out, o)
	}
	return out
}

// diffSchema returns the differences between two schemas, object by object.
func diffSchema(got, want []schemaObject) []string {
	key := func(o schemaObject) string { return o.Type + " " + o.Name }
	text := func(o schemaObject) string {
		if o.SQL == nil {
			return "(no SQL) on " + o.TblName
		}
		return *o.SQL
	}
	g := map[string]schemaObject{}
	for _, o := range got {
		g[key(o)] = o
	}
	w := map[string]schemaObject{}
	for _, o := range want {
		w[key(o)] = o
	}
	var diffs []string
	for _, o := range want {
		x, ok := g[key(o)]
		switch {
		case !ok:
			diffs = append(diffs, "missing: "+key(o))
		case text(x) != text(o) || x.TblName != o.TblName:
			diffs = append(diffs, fmt.Sprintf("different: %s\n  Go:     %s\n  oracle: %s", key(o), text(x), text(o)))
		}
	}
	for _, o := range got {
		if _, ok := w[key(o)]; !ok {
			diffs = append(diffs, "extra: "+key(o))
		}
	}
	return diffs
}

const (
	oracleDB     = "../../upstream/bf-private-server/server/deploy/gme.sqlite"
	oracleSchema = "testdata/oracle_schema.json"
)

// The schema of a new database is the one of the oracle's database (the C++
// server), recorded in testdata/oracle_schema.json. If the oracle's database is
// there, we also check that the record is up to date; BF_UPDATE_GOLDEN=1
// regenerates it.
func TestMigrateSchemaMatchesOracle(t *testing.T) {
	if oracle := openOracleCopy(t); oracle != nil {
		live := dumpSchema(t, oracle)
		if os.Getenv("BF_UPDATE_GOLDEN") == "1" {
			b, err := json.MarshalIndent(live, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(oracleSchema, append(b, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var golden []schemaObject
		readJSON(t, oracleSchema, &golden)
		for _, d := range diffSchema(live, golden) {
			t.Errorf("stale record (BF_UPDATE_GOLDEN=1): %s", d)
		}
	}

	var golden []schemaObject
	readJSON(t, oracleSchema, &golden)
	fresh := dumpSchema(t, migratedTest(t))
	// Go extension: the objects of the extension tables are declared separately
	// (migration_extensions.go); the rest is the C++ schema, object for object.
	var cpp, ext []schemaObject
	for _, o := range fresh {
		if IsExtensionTable(o.TblName) {
			ext = append(ext, o)
		} else {
			cpp = append(cpp, o)
		}
	}
	for _, d := range diffSchema(cpp, golden) {
		t.Errorf("schema: %s", d)
	}
	if len(cpp) != len(golden) {
		t.Errorf("%d objects, %d in the oracle", len(cpp), len(golden))
	}
	for _, o := range golden {
		if IsExtensionTable(o.TblName) {
			t.Errorf("%s %s: extension table already in the oracle schema", o.Type, o.Name)
		}
	}
	// The extension objects are exactly the declared ones.
	var got []string
	for _, o := range ext {
		got = append(got, o.Type+" "+o.Name)
	}
	want := []string{
		"index account_page_tokens_expiry", "index account_page_tokens_hash", "index account_page_tokens_user",
		// Web interface (09112026_AdminWeb).
		"index admin_accounts_login",
		// Announcements (22122026_Announcements).
		"index admin_announcements_push",
		"index admin_audit_actor", "index admin_audit_created",
		"index admin_audit_target", "index admin_gift_campaigns_state", "index admin_mcp_keys_hash", "index admin_overlay_schedule_state", "index admin_overlay_versions_path", "index admin_restart_requests_state",
		"index admin_sessions_account", "index admin_sessions_expiry", "index admin_sessions_token",
		// Seasonal themes (21112026_Themes, X19).
		"index admin_theme_switches_reload",
		"index admin_totp_recovery_account",
		// Content creation workshop (16112026_Atelier, batches AT1 and AT2; 06122026_TablesEnglish).
		"index admin_workshop_drafts_ident", "index admin_workshop_files_slot",
		// Guild raids, research center (21112026_GuildResearch, X18).
		"index idx_guild_guardians_guild",
		"index idx_guild_raid_battle_log_room",
		"index idx_guild_raid_room_guardians_room", "index idx_guild_raid_rooms_match",
		// AI image generation (20122026_ImageGen).
		"index imagegen_jobs_created", "index imagegen_jobs_draft", "index imagegen_jobs_state",
		"index player_accounts_username",
		// Shop (14112026_Shop, batch B1).
		"index shop_purchases_offer", "index shop_purchases_user",
		"index sqlite_autoindex_admin_gift_deliveries_1",
		// Game files (12122026_ContentMisses, X24 and X25).
		"index sqlite_autoindex_admin_reload_repairs_1",
		"index sqlite_autoindex_admin_theme_files_1",
		"index sqlite_autoindex_content_misses_1",
		"index sqlite_autoindex_go_migration_status_1",
		// Guild raids (21112026_GuildRaidState, 21112026_GuildResearch, X18).
		"index sqlite_autoindex_guild_member_cp_1",
		"index sqlite_autoindex_guild_raid_quest_claims_1",
		"index sqlite_autoindex_guild_raid_room_members_1",
		"index sqlite_autoindex_guild_raid_round_rewards_1",
		"index sqlite_autoindex_guild_raid_rounds_1",
		"index sqlite_autoindex_guild_raid_squads_1",
		"index sqlite_autoindex_guild_raid_state_1",
		"index sqlite_autoindex_guild_raid_unit_hp_1",
		"index sqlite_autoindex_guild_research_1", "index sqlite_autoindex_guild_research_user_1",
		// ComfyUI workflows (20122026_ImageGenLocal).
		"index sqlite_autoindex_imagegen_workflows_1",
		"index sqlite_autoindex_player_accounts_1",
		// Player language (13112026_PlayerLanguages, multilingual batch B4).
		"index sqlite_autoindex_player_languages_1",
		// Push notifications (28112026_Push).
		"index sqlite_autoindex_push_endpoints_1", "index sqlite_autoindex_push_endpoints_2",
		"index sqlite_autoindex_push_milestones_1",
		"index sqlite_autoindex_shop_offer_periods_1", "index sqlite_autoindex_shop_player_counts_1",
		"index sqlite_autoindex_shop_purchases_1",
		"index sqlite_autoindex_web_content_1",
		// Bounties (12112026_WebBounties).
		"index web_bounties_code",
		"table account_page_tokens", "table admin_accounts",
		"table admin_announcements",
		"table admin_audit_log",
		"table admin_gift_campaigns", "table admin_gift_deliveries", "table admin_mcp_keys", "table admin_overlay_schedule", "table admin_overlay_versions",
		"table admin_reload_repairs", "table admin_restart_requests",
		"table admin_sessions",
		"table admin_theme_files", "table admin_theme_force", "table admin_theme_switches", "table admin_themes",
		"table admin_totp_recovery",
		"table admin_workshop_drafts", "table admin_workshop_files", "table admin_workshop_publications",
		// Backups (12122026_Backups).
		"table backup_agent", "table backup_requests", "table backup_runs", "table backup_settings",
		// Game files (12122026_ContentMisses).
		"table content_misses",
		"table go_migration_status",
		"table guild_guardians", "table guild_member_cp", "table guild_raid_battle_log", "table guild_raid_quest_claims",
		"table guild_raid_room_guardians",
		"table guild_raid_room_members", "table guild_raid_rooms", "table guild_raid_round_rewards", "table guild_raid_rounds",
		"table guild_raid_seasons",
		"table guild_raid_squads",
		"table guild_raid_state",
		"table guild_raid_unit_hp",
		"table guild_research", "table guild_research_user",
		// AI image generation (20122026_ImageGen, 20122026_ImageGenLocal).
		"table imagegen_jobs", "table imagegen_settings", "table imagegen_workflows",
		"table player_accounts",
		"table player_languages",
		"table push_endpoints", "table push_milestones",
		"table shop_categories", "table shop_offer_periods", "table shop_offers", "table shop_player_counts",
		"table shop_purchases",
		"table web_bounties", "table web_content",
	}
	if !slices.Equal(got, want) {
		t.Errorf("extension objects:\n%v\nexpected\n%v", got, want)
	}
}

// The migrations recorded by the oracle are those of the Go, in order.
func TestMigrationStatusMatchesOracle(t *testing.T) {
	oracle := openOracleCopy(t)
	if oracle == nil {
		t.Skip("oracle database missing")
	}
	var got, want []string
	for _, row := range mustExec(t, oracle, "SELECT hash FROM migration_status ORDER BY rowid;").Rows() {
		want = append(want, row.String("hash"))
	}
	var all []migrationEntry
	registerMigrations(&all)
	for _, m := range all {
		got = append(got, m.name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("migrations:\nGo     %v\noracle %v", got, want)
	}
}

// openOracleCopy opens a copy of the oracle's database (database and WAL), or
// returns nil if it is absent.
func openOracleCopy(t *testing.T) *DB {
	t.Helper()
	if _, err := os.Stat(oracleDB); err != nil {
		return nil
	}
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		src, err := os.Open(oracleDB + suffix)
		if err != nil {
			continue
		}
		dst, err := os.Create(filepath.Join(dir, "gme.sqlite"+suffix))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(dst, src); err != nil {
			t.Fatal(err)
		}
		src.Close()
		dst.Close()
	}
	d, err := Open(filepath.Join(dir, "gme.sqlite"), WithLogger(quietLog))
	if err != nil {
		t.Fatalf("oracle database: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}
