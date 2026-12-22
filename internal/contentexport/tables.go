package contentexport

// The inventory of the database tables, classified (docs/operations.md § 8.5): what the
// export carries over, and why the rest is not in it. A test (TestEveryTableClassified)
// compares this list with the tables of a migrated database: a new table must be classified
// here before the tests pass.

// Classes of a table.
const (
	// ClassContent: a content created in the admin, carried over by the export.
	ClassContent = "content"
	// ClassPlayer: player data (account, progress, purchases, deliveries…).
	ClassPlayer = "player"
	// ClassUser: an admin account, its sessions, its two-factor authentication.
	ClassUser = "user"
	// ClassLog: a log or a history (audit, overlay versions).
	ClassLog = "journal"
	// ClassState: an execution state the server rebuilds by itself (migrations, day offsets,
	// statistics derived from the game tables).
	ClassState = "state"
)

// Tables maps each table of a migrated database to its class.
var Tables = map[string]string{
	// ---- Admin contents (carried over) ----
	"web_content":          ClassContent, // page texts and public site settings
	"web_bounties":         ClassContent, // bounties of the public site
	"admin_gift_campaigns": ClassContent, // gift campaigns (carried over as drafts)
	"shop_categories":      ClassContent, // shop categories
	"shop_offers":          ClassContent, // shop offers (sales reset to zero)
	"shop_offer_periods":   ClassContent, // sale periods of the offers

	// ---- Admin accounts, sessions and two-factor authentication ----
	"admin_accounts":      ClassUser,
	"admin_sessions":      ClassUser,
	"admin_totp_recovery": ClassUser,
	"admin_mcp_keys":      ClassUser, // MCP server keys (batch 131): linked to the accounts, never exported with the contents
	// Backup settings (docs/web/backups.md): the destination and its secrets (secret key,
	// repository password) belong to this server, never exported with the contents.
	"backup_settings": ClassUser,
	// Image generation settings (docs/web/imagegen.md): the provider key and the tokens of the
	// local servers (secrets), the models and the monthly cap belong to this server, never
	// exported with the contents.
	"imagegen_settings": ClassUser,
	// ComfyUI workflows of the local image servers (batch IG5): this server's configuration,
	// with its settings.
	"imagegen_workflows": ClassUser,

	// ---- Logs and histories ----
	"admin_audit_log":        ClassLog,
	"admin_overlay_versions": ClassLog, // versions of the overlay files; the files travel with the data
	"admin_overlay_schedule": ClassLog, // scheduled changes (X31): checked against this server's files, written for its accounts
	"admin_restart_requests": ClassLog, // restart requests: about this server and its accounts
	// Creation workshop (batches AT1 and AT2): what is published lives in the overlay and in
	// <balance_root>/atelier/, which travel with the data; drafts and publications remain
	// this server's history.
	"admin_workshop_drafts":       ClassLog,
	"admin_workshop_files":        ClassLog,
	"admin_workshop_publications": ClassLog,
	// Seasonal themes (extension X19): each theme has its own export (zip, Themes page); the
	// uploaded files live in <balance_root>/themes/, which travels with the data. The
	// switches remain this server's history.
	"admin_themes":         ClassLog,
	"admin_theme_files":    ClassLog,
	"admin_theme_switches": ClassLog,
	"admin_theme_force":    ClassLog,
	// Game files (extensions X24 and X25): the record of the missing files and the repair rows
	// of F_RELOAD_FILE_MST, this server's history.
	"content_misses":       ClassLog,
	"admin_reload_repairs": ClassLog,
	// Guild raids (X18): the schedule of the seasons and their rounds, specific to this server.
	"guild_raid_seasons": ClassLog,
	"guild_raid_rounds":  ClassLog,
	// Backups: the requests of the admin and the runs of the bfbackup agent, this server's
	// history.
	"backup_requests": ClassLog,
	"backup_runs":     ClassLog,
	// Image generation jobs: this server's history (and spending); the candidates live in
	// <balance_root>/workshop/generated/, which travels with the data.
	"imagegen_jobs": ClassLog,
	// Announcements: drafts and notifications of this server; what is online lives in
	// news/posts.json, which travels with the data.
	"admin_announcements": ClassLog,

	// ---- Execution states ----
	"migration_status":    ClassState,
	"go_migration_status": ClassState,
	"server_state":        ClassState, // day offsets, start of the level race
	"guild_raid_state":    ClassState, // guild raids: key of the real-time hub (X18)
	"unit_stat_basis":     ClassState, // derived from unit_mst at each startup
	"sqlite_sequence":     ClassState, // SQLite AUTOINCREMENT counters
	"backup_agent":        ClassState, // heartbeat of the bfbackup agent, rewritten every 30 s

	// ---- Player data ----
	// Extensions of the Go server.
	"player_accounts":       ClassPlayer,
	"account_page_tokens":   ClassPlayer,
	"player_languages":      ClassPlayer,
	"push_endpoints":        ClassPlayer, // push registration of each player (docs/push-notifications.md)
	"push_milestones":       ClassState,  // scheduled push announcements already made
	"admin_gift_deliveries": ClassPlayer, // gifts of a campaign, per player served
	"shop_player_counts":    ClassPlayer, // purchases of a player per window
	"shop_purchases":        ClassPlayer, // shop purchases
	// Guild raids (X18), research center: progress of a guild, donations of a player per
	// window, guardians of a guild, contribution points of a member.
	"guild_research":      ClassPlayer,
	"guild_research_user": ClassPlayer,
	"guild_guardians":     ClassPlayer,
	"guild_member_cp":     ClassPlayer,
	// Guild raid rooms: a room, its members, its guardians.
	"guild_raid_rooms":          ClassPlayer,
	"guild_raid_room_members":   ClassPlayer,
	"guild_raid_room_guardians": ClassPlayer,
	"guild_raid_squads":         ClassPlayer, // guild raid squads
	"guild_raid_battle_log":     ClassPlayer, // battles of the map (BCP)
	"guild_raid_unit_hp":        ClassPlayer, // HP of the squad units during a match
	"guild_raid_quest_claims":   ClassPlayer, // claimed objectives of the guild raids
	"guild_raid_round_rewards":  ClassPlayer, // end-of-round rewards delivered
	// Device accounts, transfers.
	"gumi_live_users":           ClassPlayer,
	"transfer_device_claims":    ClassPlayer,
	"account_transfer_codes":    ClassPlayer,
	"account_transfer_attempts": ClassPlayer,
	"account_transfers":         ClassPlayer,
	"account_reset_queue":       ClassPlayer,
	// Battles and rankings.
	"arena_battle":     ClassPlayer,
	"colosseum_battle": ClassPlayer,
	"level_race":       ClassPlayer,
	// Raids: rooms, runs, members, loot.
	"raid_blacklist":     ClassPlayer,
	"raid_chat":          ClassPlayer,
	"raid_clear":         ClassPlayer,
	"raid_equip_items":   ClassPlayer,
	"raid_mission_bag":   ClassPlayer,
	"raid_mission_boss":  ClassPlayer,
	"raid_mission_event": ClassPlayer,
	"raid_mission_kill":  ClassPlayer,
	"raid_mission_party": ClassPlayer,
	"raid_mission_user":  ClassPlayer,
	"raid_room":          ClassPlayer,
	"raid_room_member":   ClassPlayer,
	"raid_room_mission":  ClassPlayer,
	"raid_user":          ClassPlayer,
	"raid_user_stat":     ClassPlayer,
	// The player: user_info and the user_* tables.
	"user_info":                      ClassPlayer,
	"user_achievement_deliver":       ClassPlayer,
	"user_achievement_subjects":      ClassPlayer,
	"user_achievement_trades":        ClassPlayer,
	"user_arena":                     ClassPlayer,
	"user_brave_medals":              ClassPlayer,
	"user_campaign_deck_pos":         ClassPlayer,
	"user_campaign_decks":            ClassPlayer,
	"user_campaign_missions":         ClassPlayer,
	"user_campaign_state":            ClassPlayer,
	"user_colosseum":                 ClassPlayer,
	"user_colosseum_class":           ClassPlayer,
	"user_colosseum_reward":          ClassPlayer,
	"user_colosseum_season":          ClassPlayer,
	"user_daily_challenges":          ClassPlayer,
	"user_daily_spin":                ClassPlayer,
	"user_daily_task_claims":         ClassPlayer,
	"user_daily_tasks":               ClassPlayer,
	"user_decks":                     ClassPlayer,
	"user_dungeon_keys":              ClassPlayer,
	"user_entered_features":          ClassPlayer,
	"user_equip_bonus_items":         ClassPlayer,
	"user_equip_items":               ClassPlayer,
	"user_event_tokens":              ClassPlayer,
	"user_exchange_purchases":        ClassPlayer,
	"user_friends":                   ClassPlayer,
	"user_frohun_claims":             ClassPlayer,
	"user_frohun_rewards":            ClassPlayer,
	"user_frohun_scores":             ClassPlayer,
	"user_frontier_gate_run":         ClassPlayer,
	"user_frontier_gates":            ClassPlayer,
	"user_gifts":                     ClassPlayer,
	"user_guild_board":               ClassPlayer,
	"user_guild_members":             ClassPlayer,
	"user_guild_requests":            ClassPlayer,
	"user_guilds":                    ClassPlayer,
	"user_helper_lends":              ClassPlayer,
	"user_items":                     ClassPlayer,
	"user_journal_tasks":             ClassPlayer,
	"user_login_campaign":            ClassPlayer,
	"user_mission_continue_receipts": ClassPlayer,
	"user_mission_continues":         ClassPlayer,
	"user_mission_runs":              ClassPlayer,
	"user_mystery_boxes":             ClassPlayer,
	"user_presents":                  ClassPlayer,
	"user_race_pick":                 ClassPlayer,
	"user_recipe_crafts":             ClassPlayer,
	"user_relations":                 ClassPlayer,
	"user_scenarios":                 ClassPlayer,
	"user_selector_tickets":          ClassPlayer,
	"user_sounds":                    ClassPlayer,
	"user_summon_tickets_v2":         ClassPlayer,
	"user_summoner":                  ClassPlayer,
	"user_summoner_arm_levels":       ClassPlayer,
	"user_summoner_arms":             ClassPlayer,
	"user_team_archive":              ClassPlayer,
	"user_town_facilities":           ClassPlayer,
	"user_town_locations":            ClassPlayer,
	"user_trial_decks":               ClassPlayer,
	"user_unit_alt_art":              ClassPlayer,
	"user_unit_dbb":                  ClassPlayer,
	"user_unit_dictionary":           ClassPlayer,
	"user_unit_pick":                 ClassPlayer,
	"user_units":                     ClassPlayer,
	"user_warehouse_rows":            ClassPlayer,
}
