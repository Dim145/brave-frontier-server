package db

// Go extension: the migrations specific to the Go server, outside the 124 migrations of the C++.
// They create the tables of the player accounts (username and password, Account page:
// docs/accounts.md), those of the web admin interface (docs/web.md) and the one for the
// bounties of the public site (docs/web/public-site.md).
//
// They have their own tracking, the go_migration_status table (same shape as
// migration_status): migration_status stays the oracle's one, row for row, and the
// tests that compare it to the C++ do not change.
//
// Rules of an extension migration:
//   - it only creates or modifies its own tables (extensionTables), never a table
//     of the C++. So the order between the two lists does not matter: a C++ migration
//     added later will run, on an existing database, after the extensions already
//     applied, without touching them;
//   - SQL in the SQLite dialect only: the PostgreSQL engine translates it, like the C++ one;
//   - name DDMMYYYY_Name, like the C++ migrations, never reused;
//   - every new table is declared in extensionTables: the schema test compares the
//     rest to the oracle's database, and import-sqlite accepts a source that lacks it
//     (the oracle's database, the database of an older Go server).

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// ExtensionStatusTable is the tracking table of the extension migrations.
const ExtensionStatusTable = "go_migration_status"

// extensionTables lists the tables created by the extension migrations (with their indexes).
var extensionTables = []string{ExtensionStatusTable, "player_accounts", "account_page_tokens",
	// Web interface (09112026_AdminWeb).
	"admin_accounts", "admin_sessions", "admin_audit_log", "admin_overlay_versions",
	"admin_gift_campaigns", "admin_gift_deliveries", "web_content",
	// Two-factor authentication of the admin (11112026_AdminTotp).
	"admin_totp_recovery",
	// Bounties of the public site (12112026_WebBounties).
	"web_bounties",
	// Game language of each player (13112026_PlayerLanguages, multilingual batch B4).
	"player_languages",
	// Shop managed by the admin (14112026_Shop, batch B1, docs/web/shop.md).
	"shop_categories", "shop_offers", "shop_offer_periods", "shop_player_counts", "shop_purchases",
	// Keys of the admin MCP server (16112026_McpKeys, batch 131, docs/web/mcp.md).
	"admin_mcp_keys",
	// Content creation workshop (16112026_Atelier, batches AT1 and AT2, docs/web/workshop.md;
	// admin_atelier_* before 06122026_TablesEnglish).
	"admin_workshop_drafts", "admin_workshop_files", "admin_workshop_publications",
	// Guild raids (21112026_GuildRaid*, docs/guild-raids.md, extension X18).
	"guild_raid_state", "guild_research", "guild_research_user", "guild_guardians", "guild_member_cp",
	"guild_raid_seasons", "guild_raid_rounds", "guild_raid_rooms", "guild_raid_room_members", "guild_raid_room_guardians",
	"guild_raid_squads", "guild_raid_battle_log", "guild_raid_unit_hp", "guild_raid_quest_claims", "guild_raid_round_rewards",
	// Seasonal themes (21112026_Themes, docs/web/themes.md, extension X19).
	"admin_themes", "admin_theme_files", "admin_theme_switches", "admin_theme_force",
	// Push notifications (28112026_Push, docs/push-notifications.md; push_milestones was
	// push_jalons before 06122026_TablesEnglish).
	"push_endpoints", "push_milestones",
	// Game files: missing-files record and repair rows of F_RELOAD_FILE_MST (12122026_ContentMisses).
	"content_misses", "admin_reload_repairs",
	// Backups: settings, requests, runs and heartbeat of the bfbackup agent (12122026_Backups,
	// docs/web/backups.md).
	"backup_settings", "backup_requests", "backup_runs", "backup_agent",
	// Scheduled overlay changes (13122026_OverlaySchedule, extension X31, docs/web/overlay.md).
	"admin_overlay_schedule",
	// Restart requests of the web admin (22122026_RestartRequests).
	"admin_restart_requests",
	// AI image generation of the workshop (20122026_ImageGen, docs/web/imagegen.md; workflows:
	// 20122026_ImageGenLocal).
	"imagegen_settings", "imagegen_jobs", "imagegen_workflows",
	// Announcements and their drafts (22122026_Announcements, docs/web/news.md).
	"admin_announcements"}

// IsExtensionTable reports whether the table comes from an extension migration (absent from
// the C++).
func IsExtensionTable(name string) bool { return slices.Contains(extensionTables, name) }

// registerExtensionMigrations registers the extension migrations, in the order in which
// they run, after those of the C++.
func registerExtensionMigrations(m *[]migrationEntry) {
	migrate := func(name string, fn func(p *migrationClient)) {
		*m = append(*m, migrationEntry{name: name, fn: fn})
	}

	// Player accounts: a username (unique regardless of case: username_key in
	// lower case) and a hashed password (PBKDF2, like the transfer codes) per
	// player; the tokens of the Account page (digests only, 15 minutes).
	migrate("08112026_PlayerAccounts", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS player_accounts(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"username TEXT NOT NULL," +
				"username_key TEXT NOT NULL," +
				"password_hash TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"failed_attempts INTEGER NOT NULL DEFAULT 0," +
				"locked_until INTEGER NOT NULL DEFAULT 0," +
				"last_check_ok_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS player_accounts_username " +
				"ON player_accounts(username_key);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS account_page_tokens(" +
				"id INTEGER PRIMARY KEY," +
				"token_hash TEXT NOT NULL," +
				"user_id TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"expires_at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE UNIQUE INDEX IF NOT EXISTS account_page_tokens_hash " +
				"ON account_page_tokens(token_hash);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_page_tokens_user " +
				"ON account_page_tokens(user_id, id);",
		)
		p.execSqlSync(
			"CREATE INDEX IF NOT EXISTS account_page_tokens_expiry " +
				"ON account_page_tokens(expires_at);",
		)
	})

	// Web interface (docs/web.md): all the tables of the admin, created at once
	// so that the following batches have no migration to serialize. Dates in Unix
	// seconds. Accounts are never deleted (the audit keeps their references).
	//   - admin_accounts: admin accounts (login_key in lower case, unique; password in
	//     the format of the transfer codes, PBKDF2);
	//   - admin_sessions: sessions by cookie (only the SHA-256 digest of the id is
	//     kept), CSRF token, re-authentication;
	//   - admin_audit_log: audit log, append-only;
	//   - admin_overlay_versions: versions of the overlay files (batch W3);
	//   - admin_gift_campaigns, admin_gift_deliveries: bulk gifts (batch W10);
	//   - web_content: texts of the in-game pages and of the public site (batch W9).
	migrate("09112026_AdminWeb", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_accounts(" +
				"id INTEGER PRIMARY KEY," +
				"login TEXT NOT NULL," +
				"login_key TEXT NOT NULL," +
				"display_name TEXT NOT NULL DEFAULT ''," +
				"role TEXT NOT NULL," +
				"password_hash TEXT NOT NULL," +
				"must_change_password INTEGER NOT NULL DEFAULT 1," +
				"disabled INTEGER NOT NULL DEFAULT 0," +
				"failed_attempts INTEGER NOT NULL DEFAULT 0," +
				"locked_until INTEGER NOT NULL DEFAULT 0," +
				"totp_secret TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL DEFAULT 0," +
				"updated_at INTEGER NOT NULL," +
				"password_changed_at INTEGER NOT NULL DEFAULT 0," +
				"last_login_at INTEGER NOT NULL DEFAULT 0," +
				"last_login_ip TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_accounts_login ON admin_accounts(login_key);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_sessions(" +
				"id INTEGER PRIMARY KEY," +
				"token_hash TEXT NOT NULL," +
				"account_id INTEGER NOT NULL," +
				"csrf_token TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"last_seen_at INTEGER NOT NULL," +
				"expires_at INTEGER NOT NULL," +
				"reauth_at INTEGER NOT NULL DEFAULT 0," +
				"ip TEXT NOT NULL DEFAULT ''," +
				"user_agent TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_sessions_token ON admin_sessions(token_hash);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_sessions_account ON admin_sessions(account_id);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_sessions_expiry ON admin_sessions(expires_at);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_audit_log(" +
				"id INTEGER PRIMARY KEY," +
				"created_at INTEGER NOT NULL," +
				"actor_kind TEXT NOT NULL," +
				"actor_id TEXT NOT NULL DEFAULT ''," +
				"actor_name TEXT NOT NULL DEFAULT ''," +
				"ip TEXT NOT NULL DEFAULT ''," +
				"action TEXT NOT NULL," +
				"target_kind TEXT NOT NULL DEFAULT ''," +
				"target_id TEXT NOT NULL DEFAULT ''," +
				"result TEXT NOT NULL," +
				"summary TEXT NOT NULL DEFAULT ''," +
				"before_json TEXT NOT NULL DEFAULT ''," +
				"after_json TEXT NOT NULL DEFAULT ''," +
				"error TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_audit_created ON admin_audit_log(created_at);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_audit_target ON admin_audit_log(target_kind, target_id);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_audit_actor ON admin_audit_log(actor_kind, actor_id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_overlay_versions(" +
				"id INTEGER PRIMARY KEY," +
				"path TEXT NOT NULL," +
				"sha256 TEXT NOT NULL," +
				"size INTEGER NOT NULL," +
				"content TEXT NOT NULL," +
				"origin TEXT NOT NULL," +
				"audit_id INTEGER NOT NULL DEFAULT 0," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_overlay_versions_path ON admin_overlay_versions(path, id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_gift_campaigns(" +
				"id INTEGER PRIMARY KEY," +
				"title TEXT NOT NULL," +
				"description TEXT NOT NULL," +
				"rewards_json TEXT NOT NULL," +
				"target_json TEXT NOT NULL," +
				"scheduled_at INTEGER NOT NULL," +
				"state TEXT NOT NULL," +
				"delivered INTEGER NOT NULL DEFAULT 0," +
				"created_by INTEGER NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"started_at INTEGER NOT NULL DEFAULT 0," +
				"finished_at INTEGER NOT NULL DEFAULT 0," +
				"error TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_gift_campaigns_state ON admin_gift_campaigns(state, scheduled_at);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_gift_deliveries(" +
				"campaign_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"present_ids TEXT NOT NULL," +
				"delivered_at INTEGER NOT NULL," +
				"PRIMARY KEY(campaign_id, user_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS web_content(" +
				"content_key TEXT NOT NULL," +
				"lang TEXT NOT NULL," +
				"title TEXT NOT NULL DEFAULT ''," +
				"body TEXT NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"updated_by INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY(content_key, lang));",
		)
	})

	// Two-factor authentication of the admin accounts (batch W14, docs/web/security.md). The
	// secret is in admin_accounts.totp_secret, created by 09112026_AdminWeb; what was missing:
	//   - admin_accounts.totp_last_step: the last accepted TOTP step (a code only works
	//     once);
	//   - admin_totp_recovery: the single-use recovery codes (digests only).
	migrate("11112026_AdminTotp", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE admin_accounts ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_totp_recovery(" +
				"id INTEGER PRIMARY KEY," +
				"account_id INTEGER NOT NULL," +
				"code_hash TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"used_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_totp_recovery_account ON admin_totp_recovery(account_id, code_hash);")
	})

	// Bounties of the public site (docs/web/public-site.md): what the server lacks
	// and the community can help find. One row per bounty:
	//   - code: the public id ("COMBAT-1"), unique, which serves as the anchor on the page;
	//   - category, state, priority: the section, the state (wanted, partial, found) and the
	//     priority (high, medium, low), as keys of internal/bounty;
	//   - sort_order: the rank in the list;
	//   - content_json: the texts in English and in French and the "where it was
	//     found" links; list_text: the full list, one entry per line.
	migrate("12112026_WebBounties", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS web_bounties(" +
				"id INTEGER PRIMARY KEY," +
				"code TEXT NOT NULL," +
				"category TEXT NOT NULL," +
				"sort_order INTEGER NOT NULL DEFAULT 0," +
				"state TEXT NOT NULL," +
				"priority TEXT NOT NULL," +
				"content_json TEXT NOT NULL," +
				"list_text TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"updated_by INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS web_bounties_code ON web_bounties(code);")
	})

	// Game language of each player (multilingual batch B4, docs/intended-deviations.md X14): the one
	// the client announces at Initialize (h7LYasNK, otherwise Accept-Language), in two letters.
	// The in-game pages follow it; without a row, English.
	migrate("13112026_PlayerLanguages", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS player_languages(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"lang TEXT NOT NULL," +
				"updated_at INTEGER NOT NULL);",
		)
	})

	// Shop managed by the admin (batch B1, docs/web/shop.md § 4; extension X15).
	// Dates in Unix seconds (UTC). The keys are declared like the one of admin_gift_campaigns.
	//   - shop_categories: sections of the page and categories of the Shop menu (state draft,
	//     active, archived);
	//   - shop_offers: the offers. rewards_json and cost_json: the "what you
	//     receive" and "cost" lines (internal/shop.Line); player_limit and global_stock NULL:
	//     no limit and no stock; sold: sales, in units of quantity; version: +1 on each
	//     change of the content; always_open: "always" ticked (no period);
	//     sandbox: 1 if players in Sandbox mode can also buy;
	//   - shop_offer_periods: the [starts_at, ends_at) windows of an offer;
	//   - shop_player_counts: purchases of a player per renewal window (window_key:
	//     start of the period, of the day or of the week in Paris time, 0 for "never");
	//   - shop_purchases: a purchase, cost and content frozen (totals), units consumed,
	//     gifts created; request_key: the replay token, unique per player; state done or
	//     refunded, refund_present_ids: the gifts of the refund.
	migrate("14112026_Shop", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS shop_categories(" +
				"id INTEGER PRIMARY KEY," +
				"title_en TEXT NOT NULL," +
				"title_fr TEXT NOT NULL DEFAULT ''," +
				"image TEXT NOT NULL DEFAULT ''," +
				"sort_order INTEGER NOT NULL DEFAULT 0," +
				"state TEXT NOT NULL DEFAULT 'draft'," +
				"created_at INTEGER NOT NULL DEFAULT 0," +
				"updated_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS shop_offers(" +
				"id INTEGER PRIMARY KEY," +
				"category_id INTEGER NOT NULL DEFAULT 0," +
				"state TEXT NOT NULL DEFAULT 'draft'," +
				"channels TEXT NOT NULL DEFAULT 'page'," +
				"title_en TEXT NOT NULL," +
				"title_fr TEXT NOT NULL DEFAULT ''," +
				"text_en TEXT NOT NULL DEFAULT ''," +
				"text_fr TEXT NOT NULL DEFAULT ''," +
				"image TEXT NOT NULL DEFAULT ''," +
				"icon TEXT NOT NULL DEFAULT ''," +
				"rewards_json TEXT NOT NULL," +
				"cost_json TEXT NOT NULL DEFAULT '[]'," +
				"player_limit INTEGER," +
				"limit_reset TEXT NOT NULL DEFAULT 'period'," +
				"max_per_purchase INTEGER NOT NULL DEFAULT 1," +
				"global_stock INTEGER," +
				"sold INTEGER NOT NULL DEFAULT 0," +
				"min_level INTEGER NOT NULL DEFAULT 0," +
				"sandbox INTEGER NOT NULL DEFAULT 0," +
				"always_open INTEGER NOT NULL DEFAULT 0," +
				"sort_order INTEGER NOT NULL DEFAULT 0," +
				"version INTEGER NOT NULL DEFAULT 1," +
				"created_by TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS shop_offer_periods(" +
				"offer_id INTEGER NOT NULL," +
				"starts_at INTEGER NOT NULL," +
				"ends_at INTEGER NOT NULL," +
				"PRIMARY KEY(offer_id, starts_at));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS shop_player_counts(" +
				"offer_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"window_key INTEGER NOT NULL," +
				"count INTEGER NOT NULL," +
				"PRIMARY KEY(offer_id, user_id, window_key));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS shop_purchases(" +
				"id INTEGER PRIMARY KEY," +
				"offer_id INTEGER NOT NULL," +
				"offer_version INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"quantity INTEGER NOT NULL," +
				"window_key INTEGER NOT NULL," +
				"channel TEXT NOT NULL," +
				"request_key TEXT NOT NULL," +
				"cost_json TEXT NOT NULL," +
				"rewards_json TEXT NOT NULL," +
				"consumed_units TEXT NOT NULL DEFAULT ''," +
				"present_ids TEXT NOT NULL DEFAULT ''," +
				"state TEXT NOT NULL DEFAULT 'done'," +
				"created_at INTEGER NOT NULL," +
				"refunded_at INTEGER NOT NULL DEFAULT 0," +
				"refunded_by TEXT NOT NULL DEFAULT ''," +
				"refund_present_ids TEXT NOT NULL DEFAULT ''," +
				"UNIQUE(user_id, request_key));",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS shop_purchases_offer ON shop_purchases(offer_id, created_at);")
		p.execSqlSync("CREATE INDEX IF NOT EXISTS shop_purchases_user ON shop_purchases(user_id, created_at);")
	})

	// Keys of the admin MCP server (batch 131, docs/web/mcp.md; extension X16). One
	// row per key, never deleted (the audit keeps its references):
	//   - secret_hash: the SHA-256 digest (hex) of the secret, the only thing kept; hint: the
	//     readable start of the secret ("bfmcp_AbCd…"), to recognize a key;
	//   - scopes: the scopes, separated by a space (internal/mcpkeys);
	//   - created_by: the creating admin account, whose rights bound those of the key;
	//   - dates in Unix seconds; revoked_at 0: not revoked.
	migrate("16112026_McpKeys", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_mcp_keys(" +
				"id INTEGER PRIMARY KEY," +
				"name TEXT NOT NULL," +
				"secret_hash TEXT NOT NULL," +
				"hint TEXT NOT NULL," +
				"scopes TEXT NOT NULL," +
				"created_by INTEGER NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"expires_at INTEGER NOT NULL," +
				"last_used_at INTEGER NOT NULL DEFAULT 0," +
				"last_used_ip TEXT NOT NULL DEFAULT ''," +
				"revoked_at INTEGER NOT NULL DEFAULT 0," +
				"revoked_by INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_mcp_keys_hash ON admin_mcp_keys(secret_hash);")
	})

	// Content creation workshop (batches AT1 and AT2, docs/web/workshop.md; the tables are named
	// admin_workshop_* since 06122026_TablesEnglish). Nothing in these
	// tables is read by the game: publication writes the overlay and the workshop content root.
	//   - admin_atelier_drafts: one content per row (kind, id unique within its
	//     kind); form: the draft (JSON, field by field); published_form: what is
	//     published ('': never published; a published content cannot be deleted); revision:
	//     optimistic concurrency; verdict, verdict_text: the last dry-run validation;
	//   - admin_atelier_files: one uploaded file per slot of a content (target path
	//     under content/, hash of the file kept in <balance_root>/workshop/uploads/ (atelier/depot/ before 2026-12-06),
	//     size, dimensions, source "depot" or "copie:<game path>"); published_at
	//     non-zero: written to <balance_root>/workshop/content/ (atelier/contenu/ before 2026-12-06), never replaced;
	//   - admin_atelier_publications: one row per publication (account, summary; contents,
	//     files and overlay versions in JSON).
	// Dates in Unix seconds.
	migrate("16112026_Atelier", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_atelier_drafts(" +
				"id INTEGER PRIMARY KEY," +
				"kind TEXT NOT NULL," +
				"ident TEXT NOT NULL," +
				"form TEXT NOT NULL," +
				"published_form TEXT NOT NULL DEFAULT ''," +
				"revision INTEGER NOT NULL DEFAULT 1," +
				"verdict TEXT NOT NULL DEFAULT ''," +
				"verdict_text TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"updated_by INTEGER NOT NULL," +
				"published_at INTEGER NOT NULL DEFAULT 0," +
				"publication_id INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_atelier_drafts_ident ON admin_atelier_drafts(kind, ident);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_atelier_files(" +
				"id INTEGER PRIMARY KEY," +
				"draft_id INTEGER NOT NULL," +
				"slot TEXT NOT NULL," +
				"path TEXT NOT NULL," +
				"sha256 TEXT NOT NULL," +
				"size INTEGER NOT NULL," +
				"width INTEGER NOT NULL DEFAULT 0," +
				"height INTEGER NOT NULL DEFAULT 0," +
				"source TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL," +
				"published_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_atelier_files_slot ON admin_atelier_files(draft_id, slot);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_atelier_publications(" +
				"id INTEGER PRIMARY KEY," +
				"created_at INTEGER NOT NULL," +
				"actor_id INTEGER NOT NULL," +
				"actor_login TEXT NOT NULL," +
				"summary TEXT NOT NULL," +
				"contents TEXT NOT NULL," +
				"files TEXT NOT NULL," +
				"versions TEXT NOT NULL);",
		)
	})

	// Guild raids (docs/guild-raids.md, extension X18), batch R1: the state of the mode, one
	// text value per name (key of the real-time hub when BF_GUILD_RAID_KEY is missing).
	migrate("21112026_GuildRaidState", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_state(" +
				"name TEXT PRIMARY KEY NOT NULL," +
				"value TEXT NOT NULL);",
		)
	})

	// Guild raids, batch R3: the research center of the guild.
	//   - guild_research: the progress of a guild research (kind: GUILD_SKILL,
	//     GUARDIAN_SUMMON; skill_id 0 for the summon): level reached, donations towards the next;
	//   - guild_research_user: the zel and karma donated by a player in the current
	//     window (window_start);
	//   - guild_guardians: the guardians of the guild (guard_group_id: 80101…);
	//   - guild_member_cp: the contribution points of a member in their guild.
	migrate("21112026_GuildResearch", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_research(" +
				"guild_id INTEGER NOT NULL," +
				"kind TEXT NOT NULL," +
				"skill_id INTEGER NOT NULL," +
				"level INTEGER NOT NULL DEFAULT 0," +
				"zel INTEGER NOT NULL DEFAULT 0," +
				"karma INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (guild_id, kind, skill_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_research_user(" +
				"user_id TEXT NOT NULL," +
				"kind TEXT NOT NULL," +
				"window_start INTEGER NOT NULL DEFAULT 0," +
				"zel INTEGER NOT NULL DEFAULT 0," +
				"karma INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, kind));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_guardians(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"guild_id INTEGER NOT NULL," +
				"guard_group_id INTEGER NOT NULL," +
				"level INTEGER NOT NULL DEFAULT 1," +
				"exp INTEGER NOT NULL DEFAULT 0," +
				"created_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS idx_guild_guardians_guild ON guild_guardians (guild_id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_member_cp(" +
				"guild_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"cp INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (guild_id, user_id));",
		)
	})

	// Guild raids, batch R4: the seasons and their matches (round round_id, match match_id,
	// like the game's "Match 1-2"), scheduled by the admin (times in Unix seconds;
	// phases: docs/guild-raids.md § 7).
	migrate("21112026_GuildRaidSeasons", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_seasons(" +
				"id INTEGER PRIMARY KEY NOT NULL," +
				"map_id INTEGER NOT NULL," +
				"result_end INTEGER NOT NULL," +
				"end_at INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_rounds(" +
				"season_id INTEGER NOT NULL," +
				"round_id INTEGER NOT NULL," +
				"match_id INTEGER NOT NULL," +
				"prep_start INTEGER NOT NULL," +
				"prep_end INTEGER NOT NULL," +
				"battle_start INTEGER NOT NULL," +
				"battle_end INTEGER NOT NULL," +
				"consolidation_end INTEGER NOT NULL," +
				"PRIMARY KEY (season_id, round_id, match_id));",
		)
	})

	// Guild raids, batch R5: the rooms of a guild for a match, their members (rank,
	// starting and current points, AP, squad) and their guardians (BOSS, MINI; a guardian of the
	// guild serves in only one room).
	migrate("22112026_GuildRaidRooms", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_rooms(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"guild_id INTEGER NOT NULL," +
				"season_id INTEGER NOT NULL," +
				"round_id INTEGER NOT NULL," +
				"match_id INTEGER NOT NULL," +
				"difficulty INTEGER NOT NULL," +
				"master_user_id TEXT NOT NULL," +
				"created_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS idx_guild_raid_rooms_match ON guild_raid_rooms (guild_id, season_id, round_id, match_id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_room_members(" +
				"room_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"room_rank INTEGER NOT NULL DEFAULT 2," +
				"start_point INTEGER NOT NULL DEFAULT 0," +
				"now_point INTEGER NOT NULL DEFAULT 0," +
				"action_points INTEGER NOT NULL DEFAULT 0," +
				"deck_num INTEGER NOT NULL DEFAULT 1," +
				"joined_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (room_id, user_id));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_room_guardians(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"room_id INTEGER NOT NULL," +
				"guardian_id INTEGER NOT NULL," +
				"guard_type TEXT NOT NULL," +
				"skills TEXT NOT NULL DEFAULT '');",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS idx_guild_raid_room_guardians_room ON guild_raid_room_guardians (room_id);")
		// The three squads of a player (one row per position), kept from one match to the next.
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_squads(" +
				"user_id TEXT NOT NULL," +
				"deck_num INTEGER NOT NULL," +
				"user_unit_id INTEGER NOT NULL," +
				"member_type INTEGER NOT NULL DEFAULT 0," +
				"disp_order INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (user_id, deck_num, user_unit_id));",
		)
	})

	// Guild raids, batch R7: the battle log of the map (BCP, damage to the ghost boss
	// per battle hour).
	migrate("22112026_GuildRaidBattles", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_battle_log(" +
				"id INTEGER PRIMARY KEY AUTOINCREMENT," +
				"room_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"slot INTEGER NOT NULL," +
				"map_point INTEGER NOT NULL," +
				"kind TEXT NOT NULL DEFAULT ''," +
				"victory INTEGER NOT NULL DEFAULT 0," +
				"boss_damage INTEGER NOT NULL DEFAULT 0," +
				"bcp INTEGER NOT NULL DEFAULT 0," +
				"created_at INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS idx_guild_raid_battle_log_room ON guild_raid_battle_log (room_id, slot);")
	})

	// Guild raids, batch R8: the time of the last AP counted for a member (recovery: one AP
	// every 7 minutes, docs/guild-raids.md § 11).
	migrate("22112026_GuildRaidActionPoints", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE guild_raid_room_members ADD COLUMN ap_at INTEGER NOT NULL DEFAULT 0;")
	})

	// Guild raids, batch R8: the HP of the squad units during a match (guild_raid_unit_hp,
	// absent: full HP) and the revive time of each squad of a member
	// (revive_at: "t0,t1,t2", 0 or empty: standing).
	migrate("22112026_GuildRaidSquadHP", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_unit_hp(" +
				"room_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"user_unit_id INTEGER NOT NULL," +
				"hp INTEGER NOT NULL," +
				"PRIMARY KEY (room_id, user_id, user_unit_id));")
		p.execSqlSync("ALTER TABLE guild_raid_room_members ADD COLUMN revive_at TEXT NOT NULL DEFAULT '';")
	})

	// Guild raids, batch R8: the objectives claimed by a player during a round.
	migrate("22112026_GuildRaidQuests", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_quest_claims(" +
				"season_id INTEGER NOT NULL," +
				"round_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"quest_id INTEGER NOT NULL," +
				"claimed_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (season_id, round_id, user_id, quest_id));")
	})

	// Guild raids, batch R9: a season where each room fights the ghost (ghost_only).
	migrate("22112026_GuildRaidGhostOnly", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE guild_raid_seasons ADD COLUMN ghost_only INTEGER NOT NULL DEFAULT 0;")
	})

	// Guild raids: the end-of-round rewards delivered (one per player and per round).
	migrate("23112026_GuildRaidRoundRewards", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS guild_raid_round_rewards(" +
				"season_id INTEGER NOT NULL," +
				"round_id INTEGER NOT NULL," +
				"user_id TEXT NOT NULL," +
				"guild_rank INTEGER NOT NULL DEFAULT 0," +
				"delivered_at INTEGER NOT NULL DEFAULT 0," +
				"PRIMARY KEY (season_id, round_id, user_id));")
	})

	// Seasonal themes (docs/web/themes.md, extension X19):
	//   - admin_themes: a theme, its activation rules (rule_kind: manuel, fenetre,
	//     annuel, evenement; starts and ends in the format of the rule; condition_kind and
	//     condition_ref for an event);
	//   - admin_theme_files: one file per slot (slot; "titre": background of the title
	//     screen), from the upload (source depot, ref = hash) or from the game (source jeu,
	//     ref = path under content/);
	//   - admin_theme_switches: the switches; reload_id is the id of the row of
	//     F_RELOAD_FILE_MST and the version of the table; files and wallpaper in JSON;
	//   - admin_theme_force: the manual switch (one row, id 1).
	// Dates in Unix seconds.
	migrate("21112026_Themes", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_themes(" +
				"id INTEGER PRIMARY KEY," +
				"name TEXT NOT NULL," +
				"description TEXT NOT NULL DEFAULT ''," +
				"enabled INTEGER NOT NULL DEFAULT 0," +
				"priority INTEGER NOT NULL DEFAULT 0," +
				"rule_kind TEXT NOT NULL," +
				"starts TEXT NOT NULL DEFAULT ''," +
				"ends TEXT NOT NULL DEFAULT ''," +
				"condition_kind TEXT NOT NULL DEFAULT ''," +
				"condition_ref TEXT NOT NULL DEFAULT ''," +
				"preset TEXT NOT NULL DEFAULT ''," +
				"revision INTEGER NOT NULL DEFAULT 1," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"updated_by INTEGER NOT NULL);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_theme_files(" +
				"theme_id INTEGER NOT NULL," +
				"slot TEXT NOT NULL," +
				"source TEXT NOT NULL," +
				"ref TEXT NOT NULL," +
				"sha256 TEXT NOT NULL," +
				"size INTEGER NOT NULL DEFAULT 0," +
				"width INTEGER NOT NULL DEFAULT 0," +
				"height INTEGER NOT NULL DEFAULT 0," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL," +
				"PRIMARY KEY(theme_id, slot));",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_theme_switches(" +
				"id INTEGER PRIMARY KEY," +
				"switched_at INTEGER NOT NULL," +
				"reload_id INTEGER NOT NULL," +
				"theme_id INTEGER NOT NULL," +
				"theme_name TEXT NOT NULL," +
				"reason TEXT NOT NULL," +
				"files TEXT NOT NULL," +
				"wallpaper TEXT NOT NULL," +
				"actor_id INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE UNIQUE INDEX IF NOT EXISTS admin_theme_switches_reload ON admin_theme_switches(reload_id);")
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_theme_force(" +
				"id INTEGER PRIMARY KEY," +
				"mode TEXT NOT NULL," +
				"theme_id INTEGER NOT NULL DEFAULT 0," +
				"until_at INTEGER NOT NULL DEFAULT 0," +
				"updated_at INTEGER NOT NULL DEFAULT 0," +
				"updated_by INTEGER NOT NULL DEFAULT 0);",
		)
	})

	// Seasonal themes, batch T4 (docs/web/themes.md): what goes with a theme (gate,
	// event, window of rules.json, announcement), in JSON: [{"kind","ref"}]; empty: none.
	migrate("21112026_ThemeLinks", func(p *migrationClient) {
		p.execSqlSync("ALTER TABLE admin_themes ADD COLUMN links TEXT NOT NULL DEFAULT ''")
	})

	// Push notifications (docs/push-notifications.md, internal/push):
	//   - push_endpoints: the UnifiedPush registration of each player (one device per player;
	//     a device that changes account moves its row); categories is the mask of the
	//     allowed channels (raid 1, event 2, gift 4, friend 8, server 16); token_hash,
	//     the hash of the last string received (written only if it changes);
	//   - push_jalons (push_milestones since 06122026_TablesEnglish): the scheduled announcements
	//     already made, so that a restart announces nothing twice.
	migrate("28112026_Push", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS push_endpoints(" +
				"user_id TEXT PRIMARY KEY NOT NULL," +
				"endpoint TEXT NOT NULL UNIQUE," +
				"p256dh TEXT NOT NULL," +
				"auth TEXT NOT NULL," +
				"categories INTEGER NOT NULL DEFAULT 31," +
				"token_hash TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"updated_at INTEGER NOT NULL," +
				"last_ok_at INTEGER NOT NULL DEFAULT 0," +
				"last_error TEXT NOT NULL DEFAULT ''," +
				"failures INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS push_jalons(" +
				"cle TEXT PRIMARY KEY NOT NULL," +
				"fait_le INTEGER NOT NULL);",
		)
	})

	// The scope ids of the MCP keys in English (docs/web/mcp.md): each old id stored in
	// admin_mcp_keys.scopes becomes its new one (jeu.lire: game.read…); a new id, or an id
	// this table does not know, stays as it is, and a key that ends up holding an id twice
	// keeps it once. Idempotent: run again, it changes nothing. internal/mcpkeys still reads
	// an old id as its new one for one release (LegacyScopes).
	migrate("06122026_McpScopesEnglish", renameMCPScopes)

	// Push notifications, contract 2 (docs/push-notifications.md § 3.2): the contract each
	// endpoint registered with ("up1|…": 1, "up2|…": 2). The rows already there were all
	// written by clients of contract 1, hence the default. Idempotent: the column is added only
	// if it is missing.
	migrate("06122026_PushContract", addPushContract)

	// The admin journal in English (docs/web.md § Audit log): action codes, target kinds,
	// server actor names and the JSON keys of before/after of the existing rows
	// (migration_audit.go). Batched, resumable, idempotent. internal/audit still reads an old
	// filter value as its new one for one release (LegacyAction, LegacyTargetKind).
	migrate("06122026_AuditLogEnglish", renameAuditLog)

	// The workshop and push tables in English (migration_tables.go): admin_atelier_* become
	// admin_workshop_*, push_jalons(cle, fait_le) becomes push_milestones(name, done_at), with
	// their indexes and the keys of the recorded milestones. The migrations above keep creating
	// the former names: their text is what ran on the existing databases.
	migrate("06122026_TablesEnglish", renameTables)

	// The values the admin stores in English (migration_values.go): theme rules, conditions,
	// presets, slots, sources, switch reasons and the manual mode; the workshop origin of an
	// overlay version; the key with_pseudo of a campaign target. Batched, guarded, resumable.
	migrate("06122026_StoredValuesEnglish", renameStoredValues)

	// The workshop in English (migration_workshop.go): the kinds and verdicts of the drafts, the
	// field names and fixed values of their forms, the slots and sources of their files, the
	// keys of the publications. Batched, guarded, resumable.
	migrate("06122026_WorkshopEnglish", renameWorkshop)

	// The i18n domains in English (migration_domains.go): the texts the admin tables store name
	// the renamed domains. The journal keeps its rows; its reader maps the former domains.
	migrate("06122026_I18nDomainsEnglish", renameI18nDomains)

	// Game files (docs/web/challenges.md, docs/intended-deviations.md; extensions X24 and X25):
	//   - content_misses: the record of the game files requested and missing, kept across
	//     restarts (internal/content): first and last request, number of requests, when the
	//     file was found again (0: still missing) and the F_RELOAD_FILE_MST row that announced
	//     it (0: not announced);
	//   - admin_reload_repairs: the names each repair row of F_RELOAD_FILE_MST lists (internal/
	//     themes), so that a phone deletes the replacement image it kept; append-only.
	migrate("12122026_ContentMisses", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS content_misses(" +
				"path TEXT PRIMARY KEY NOT NULL," +
				"first_seen INTEGER NOT NULL," +
				"last_seen INTEGER NOT NULL," +
				"requests INTEGER NOT NULL DEFAULT 0," +
				"found_at INTEGER NOT NULL DEFAULT 0," +
				"announced_id INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_reload_repairs(" +
				"reload_id INTEGER NOT NULL," +
				"name TEXT NOT NULL," +
				"created_at INTEGER NOT NULL," +
				"PRIMARY KEY(reload_id, name));",
		)
	})

	// Backups (migration_backups.go, docs/web/backups.md): the settings written by the admin,
	// the requests, the runs and the heartbeat of the bfbackup agent.
	migrate("12122026_Backups", createBackupTables)

	// Recurring gift campaigns (extension X28, docs/web/gifts.md): admin_gift_campaigns.repeat_every,
	// '' (sent once), 'weekly' or 'monthly'.
	migrate("12122026_GiftRepeat", addCampaignRepeat)

	// Scheduled overlay changes (extension X31, internal/overlay/schedule.go): the files of each
	// change (JSON: path, content, hashes before and after), its date and its state.
	migrate("13122026_OverlaySchedule", func(p *migrationClient) {
		p.execSqlSync(
			"CREATE TABLE IF NOT EXISTS admin_overlay_schedule(" +
				"id INTEGER PRIMARY KEY," +
				"run_at INTEGER NOT NULL," +
				"label TEXT NOT NULL DEFAULT ''," +
				"paths TEXT NOT NULL," +
				"changes TEXT NOT NULL," +
				"restart INTEGER NOT NULL DEFAULT 0," +
				"state TEXT NOT NULL," +
				"error TEXT NOT NULL DEFAULT ''," +
				"created_at INTEGER NOT NULL," +
				"created_by INTEGER NOT NULL DEFAULT 0," +
				"created_login TEXT NOT NULL DEFAULT ''," +
				"done_at INTEGER NOT NULL DEFAULT 0," +
				"undo_of INTEGER NOT NULL DEFAULT 0);",
		)
		p.execSqlSync("CREATE INDEX IF NOT EXISTS admin_overlay_schedule_state ON admin_overlay_schedule(state, run_at);")
	})

	// AI image generation of the workshop (migration_imagegen.go, docs/web/imagegen.md): its
	// settings (provider key, models, monthly cap) and its jobs.
	migrate("20122026_ImageGen", createImageGenTables)

	// Local image servers (batch IG5, migration_imagegen.go): the servers of the settings, the
	// server of each job, the ComfyUI workflows.
	migrate("20122026_ImageGenLocal", addImageGenLocal)

	// PostgreSQL: the id trigger of the tables renamed before the translation wrote it again
	// on a rename (migration_rowid.go): no workshop draft could be created since 06/12/2026.
	migrate("20122026_RowidTriggers", repairRowidTriggers)

	// Announcements of the web admin and their drafts (migration_announcements.go,
	// docs/web/news.md).
	migrate("22122026_Announcements", createAnnouncements)

	// Restart requests of the web admin (migration_restart_requests.go, docs/web/overlay.md).
	migrate("22122026_RestartRequests", createRestartRequests)

	// French version of the announcements and of the gift campaigns (docs/web/news.md,
	// docs/web/gifts.md): '' for the rows already there, which stay in English.
	migrate("25122026_FrenchTexts", addFrenchTexts)

	// Stand-ins (extension X42, docs/intended-deviations.md): content_misses.stand_in, the kind
	// of the stand-in the server serves at this path ('': none). Such a row has a found_at (the
	// game is served) and its original is still wanted.
	migrate("26122026_ContentStandIn", addContentStandIn)

	// content_misses.stand_in_sum: the SHA-256 of the stand-in served ('': none, or a row older
	// than the column); replaced_stand_in: the kind of the stand-in the file served took the
	// place of ('': none). The phones may hold that stand-in: a repair row names the file (X42).
	migrate("27122026_ContentStandInReplaced", addContentStandInReplaced)
}

// addContentStandIn adds content_misses.stand_in if it is missing (26122026_ContentStandIn).
func addContentStandIn(p *migrationClient) {
	if _, err := p.db.Exec(p.ctx, "SELECT stand_in FROM content_misses WHERE 0;"); err == nil {
		return
	}
	p.execSqlSync("ALTER TABLE content_misses ADD COLUMN stand_in TEXT NOT NULL DEFAULT '';")
}

// addContentStandInReplaced adds content_misses.stand_in_sum and replaced_stand_in if they are
// missing (27122026_ContentStandInReplaced).
func addContentStandInReplaced(p *migrationClient) {
	if _, err := p.db.Exec(p.ctx, "SELECT stand_in_sum FROM content_misses WHERE 0;"); err != nil {
		p.execSqlSync("ALTER TABLE content_misses ADD COLUMN stand_in_sum TEXT NOT NULL DEFAULT '';")
	}
	if _, err := p.db.Exec(p.ctx, "SELECT replaced_stand_in FROM content_misses WHERE 0;"); err != nil {
		p.execSqlSync("ALTER TABLE content_misses ADD COLUMN replaced_stand_in TEXT NOT NULL DEFAULT '';")
	}
}

// frenchTexts are the columns of 25122026_FrenchTexts, per table.
var frenchTexts = []struct{ table, column string }{
	{"admin_announcements", "title_fr"}, {"admin_announcements", "body_fr"},
	{"admin_announcements", "push_title_fr"}, {"admin_announcements", "push_text_fr"},
	{"admin_gift_campaigns", "title_fr"}, {"admin_gift_campaigns", "description_fr"},
}

// addFrenchTexts adds the columns that are missing (25122026_FrenchTexts).
func addFrenchTexts(p *migrationClient) {
	for _, c := range frenchTexts {
		if _, err := p.db.Exec(p.ctx, "SELECT "+c.column+" FROM "+c.table+" WHERE 0;"); err != nil {
			p.execSqlSync("ALTER TABLE " + c.table + " ADD COLUMN " + c.column + " TEXT NOT NULL DEFAULT '';")
		}
	}
}

// addCampaignRepeat adds admin_gift_campaigns.repeat_every if it is missing (12122026_GiftRepeat).
func addCampaignRepeat(p *migrationClient) {
	if _, err := p.db.Exec(p.ctx, "SELECT repeat_every FROM admin_gift_campaigns WHERE 0;"); err == nil {
		return
	}
	p.execSqlSync("ALTER TABLE admin_gift_campaigns ADD COLUMN repeat_every TEXT NOT NULL DEFAULT '';")
}

// addPushContract adds push_endpoints.contract if it is missing (06122026_PushContract).
func addPushContract(p *migrationClient) {
	if _, err := p.db.Exec(p.ctx, "SELECT contract FROM push_endpoints WHERE 0;"); err == nil {
		return
	}
	p.execSqlSync("ALTER TABLE push_endpoints ADD COLUMN contract INTEGER NOT NULL DEFAULT 1;")
}

// mcpScopeRenames is the renaming of 06122026_McpScopesEnglish, frozen here: a migration does
// not follow the later changes of internal/mcpkeys.
var mcpScopeRenames = map[string]string{
	"serveur.lire": "server.read", "joueurs.lire": "players.read", "joueurs.ecrire": "players.write",
	"joueurs.supprimer": "players.delete", "jeu.lire": "game.read", "jeu.ecrire": "game.write",
	"site.lire": "site.read", "site.ecrire": "site.write", "surcouche.lire": "overlay.read",
	"surcouche.ecrire": "overlay.write", "surcouche.revenir": "overlay.rollback", "serveur.redemarrer": "server.restart",
	"atelier.lire": "workshop.read", "atelier.ecrire": "workshop.write", "themes.lire": "themes.read",
	"themes.ecrire": "themes.write",
}

// renameMCPScopes rewrites the scopes of each key whose list changes (06122026_McpScopesEnglish).
func renameMCPScopes(p *migrationClient) {
	for _, row := range p.execSqlSync("SELECT id, scopes FROM admin_mcp_keys;").Rows() {
		var out []string
		for _, id := range strings.Fields(row.String("scopes")) {
			if n, ok := mcpScopeRenames[id]; ok {
				id = n
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		if scopes := strings.Join(out, " "); scopes != row.String("scopes") {
			p.execSqlSync("UPDATE admin_mcp_keys SET scopes = $1 WHERE id = $2;", scopes, row.Int64("id"))
		}
	}
}

// extensionMigrationNames returns the names of the extension migrations, in order.
func extensionMigrationNames() []string {
	var all []migrationEntry
	registerExtensionMigrations(&all)
	names := make([]string, 0, len(all))
	for _, m := range all {
		names = append(names, m.name)
	}
	return names
}

// extensionStopBefore, set only by tests, stops the extension migrations before the one of this
// name: the database is then in the state the code of that time left it in.
var extensionStopBefore string

// migrateExtensions applies the missing extension migrations, after those of the C++,
// and records them in go_migration_status. Same rules as Migrate: no
// transaction per migration, the first error stops everything.
func (d *DB) migrateExtensions(ctx context.Context, p *migrationClient) error {
	var migrations []migrationEntry
	registerExtensionMigrations(&migrations)
	var seen []string
	for _, m := range migrations {
		if slices.Contains(seen, m.name) {
			d.log.Error("Duplicate Go extension migration name: " + m.name)
			return fmt.Errorf("db: duplicate extension migration: %s", m.name)
		}
		seen = append(seen, m.name)
	}

	if _, err := d.Exec(ctx,
		"CREATE TABLE IF NOT EXISTS go_migration_status("+
			"hash TEXT PRIMARY KEY NOT NULL"+
			");",
	); err != nil {
		return err
	}
	res, err := d.Exec(ctx, "SELECT hash FROM go_migration_status;")
	if err != nil {
		return err
	}
	var done []string
	for _, row := range res.Rows() {
		done = append(done, row.At(0).String())
	}

	for _, m := range migrations {
		if m.name == extensionStopBefore {
			break
		}
		if slices.Contains(done, m.name) {
			continue
		}
		d.log.Info("Execute Go extension migration " + m.name)
		if err := p.runWith(m, "INSERT INTO go_migration_status(hash) VALUES ($1);"); err != nil {
			d.log.Error("Cannot execute Go extension migration: " + err.Error())
			return fmt.Errorf("db: extension migration %s: %w", m.name, err)
		}
	}
	return nil
}
