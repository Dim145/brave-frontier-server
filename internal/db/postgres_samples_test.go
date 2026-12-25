package db

// Complete examples of the requests built at run time (⟪…⟫ templates and
// strings.Builder pieces of the inventory), for TestPostgresInventory. The key is the
// exact start of the template: a new or modified template makes the test fail until it
// has its example.

import "strings"

const pool = " AND user_id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0)"

var dynamicSamples = map[string][]string{
	// DatabaseInterface (Read, Update, Insert, Upsert, Remove) and PacketInterfaceFor.
	"SELECT ⟪joinNames(data)⟫": {
		"SELECT level, exp FROM user_info WHERE id = $1;",
		"SELECT energy, energy_full_ts FROM user_info WHERE id = $1 AND gumi_user_id = $2;",
		"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1 AND user_unit_id IN ($2, $3, $4);",
		"SELECT user_id, unit_id, img_type_flag FROM user_unit_dictionary;",
	},
	"UPDATE ⟪table⟫ SET ⟪setSQL.String()⟫": {
		"UPDATE user_info SET energy = $1, energy_full_ts = $2 WHERE id = $3;",
		"UPDATE user_mystery_boxes SET claimed = $1 WHERE user_id = $2 AND box_id = $3 AND claimed = $4;",
	},
	"INSERT OR IGNORE INTO ⟪table⟫ (⟪joinNames(data)⟫) VALUES (⟪placeholders(len(data))⟫) RETURNING *;": {
		"INSERT OR IGNORE INTO user_brave_medals (user_id, medal_id, possession) VALUES ($1, $2, $3) RETURNING *;",
		"INSERT OR IGNORE INTO user_info (id, username, gumi_user_id, tutorial_status, device_id) VALUES ($1, $2, $3, $4, $5) RETURNING *;",
	},
	"UPDATE SET ⟪setSQL.String()⟫": {}, // upsert piece: see the next example
	"INSERT INTO ⟪table⟫ (⟪joinNames(data)⟫) VALUES (⟪placeholders(len(data))⟫) ON CONFLICT(": {
		"INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, $2, $3) ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = item_num + excluded.item_num;",
		"INSERT INTO user_items (user_id, item_id, favorite_flg) VALUES ($1, $2, $3) ON CONFLICT(user_id, item_id) DO UPDATE SET favorite_flg = excluded.favorite_flg;",
		"INSERT INTO user_items (user_id, item_id) VALUES ($1, $2) ON CONFLICT(user_id, item_id) DO NOTHING;",
	},
	"DELETE FROM ⟪table⟫ WHERE ⟪whereSQL⟫;": {
		"DELETE FROM user_decks WHERE user_id = $1 AND deck_type IN ($2, $3);",
	},

	// Sandbox pool (Sandbox.PoolSQL).
	"SELECT COUNT(*) AS n FROM user_arena WHERE points > $1⟪": {
		"SELECT COUNT(*) AS n FROM user_arena WHERE points > $1" + pool + ";",
	},
	"SELECT COUNT(*) AS n FROM user_colosseum_season WHERE season_id = $1 AND class_id = $2 AND points > $3⟪": {
		"SELECT COUNT(*) AS n FROM user_colosseum_season WHERE season_id = $1 AND class_id = $2 AND points > $3" + pool + ";",
	},
	"SELECT COUNT(*) AS n FROM user_colosseum_class WHERE season_id = $1": {
		"SELECT COUNT(*) AS n FROM user_colosseum_class WHERE season_id = $1 AND class_id = $2 AND season_battle_cnt > 0 AND points > $3" + pool + ";",
	},
	"SELECT COUNT(*) AS n FROM user_colosseum_class WHERE class_id = $1": {
		"SELECT COUNT(*) AS n FROM user_colosseum_class WHERE class_id = $1 AND season_id = $2 AND season_battle_cnt > 0 AND points > $3" +
			" AND user_id IN (SELECT id FROM user_info WHERE sandbox_at > 0);",
	},
	"WITH t AS (SELECT user_id, ⟪board.value⟫": {
		"WITH t AS (SELECT user_id, SUM(service) AS v, MAX(service_at) AS ts FROM user_frohun_scores WHERE cycle = $1" + pool +
			" GROUP BY user_id HAVING SUM(service) > 0) SELECT me.v AS v, (SELECT COUNT(*) FROM t o WHERE o.v > 0 AND (o.v > me.v" +
			" OR (o.v = me.v AND (o.ts < me.ts OR (o.ts = me.ts AND o.user_id < me.user_id))))) + 1 AS r FROM t me WHERE me.user_id = $2;",
		"WITH t AS (SELECT user_id, SUM(multikills) AS v, MAX(multikills_at) AS ts FROM user_frohun_scores WHERE cycle = $1" + pool +
			" GROUP BY user_id HAVING SUM(service) > 0) SELECT t.user_id AS user_id, t.v AS v," +
			" (SELECT SUM(runs) FROM user_frohun_scores s WHERE s.cycle = $1 AND s.user_id = t.user_id) AS runs" +
			" FROM t WHERE t.v > 0 ORDER BY t.v DESC, t.ts ASC, t.user_id ASC LIMIT $2;",
	},
	"SELECT i.id AS id, i.username AS name, i.level AS level, (SELECT CAST(u.unit_id AS TEXT)": {
		"SELECT i.id AS id, i.username AS name, i.level AS level, (SELECT CAST(u.unit_id AS TEXT) || ':' || u.unit_lvl" +
			" FROM user_units u  LEFT JOIN user_decks d ON d.user_id = i.id AND d.user_unit_id = u.user_unit_id" +
			"   AND d.deck_type = 1 AND d.deck_num = i.active_deck AND d.member_type = 0  WHERE u.user_id = i.id" +
			" ORDER BY (d.user_unit_id IS NOT NULL) DESC, u.unit_lvl DESC LIMIT 1) AS leader FROM user_info i" +
			" WHERE i.id IN ('a','b');",
	},
	"SELECT other_id FROM user_relations WHERE user_id = $1 AND state = 1⟪": {
		"SELECT other_id FROM user_relations WHERE user_id = $1 AND state = 1 AND other_id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0);",
	},
	"SELECT user_id, SUM(service) AS v, SUM(runs) AS runs FROM user_frohun_scores": {
		"SELECT user_id, SUM(service) AS v, SUM(runs) AS runs FROM user_frohun_scores WHERE cycle = $1 AND user_id IN ($2,'a','b')" +
			" GROUP BY user_id HAVING SUM(service) > 0 OR user_id = $2 ORDER BY v DESC, MAX(service_at) ASC LIMIT 50;",
	},
	"SELECT cycle, MAX(event_id) AS event_id, SUM(service) AS svc": {
		"SELECT cycle, MAX(event_id) AS event_id, SUM(service) AS svc FROM user_frohun_scores s WHERE s.user_id = $1 AND s.cycle < $2" +
			" AND NOT EXISTS (SELECT 1 FROM user_frohun_claims c WHERE c.user_id = s.user_id AND c.cycle = s.cycle) GROUP BY cycle" +
			" HAVING SUM(service) > 0 ORDER BY cycle LIMIT 8;",
	},
	"INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id) SELECT $1, column1 FROM (VALUES ⟪": {
		"INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id) SELECT $1, column1 FROM (VALUES (10011),(10012),(10013));",
	},
	"INSERT OR IGNORE INTO user_town_facilities (user_id, facility_id, lv) VALUES ": {
		"INSERT OR IGNORE INTO user_town_facilities (user_id, facility_id, lv) VALUES ('u',1,1),('u',2,1);",
	},
	"INSERT OR IGNORE INTO user_town_locations (user_id, location_id, lv) VALUES ": {
		"INSERT OR IGNORE INTO user_town_locations (user_id, location_id, lv) VALUES ('u',1,1),('u',2,0);",
	},
	"INSERT INTO user_team_archive (user_id⟪": {
		"INSERT INTO user_team_archive (user_id, zel_get, karma_use) VALUES ($1, $2, $3) ON CONFLICT(user_id) DO UPDATE SET" +
			" zel_get = zel_get + excluded.zel_get, karma_use = karma_use + excluded.karma_use;",
	},
	"SELECT COUNT(*) AS n FROM user_campaign_missions WHERE user_id = $1 AND attain_percent >= 100 AND mission_id IN (⟪": {
		"SELECT COUNT(*) AS n FROM user_campaign_missions WHERE user_id = $1 AND attain_percent >= 100 AND mission_id IN ('1001','1002');",
		"SELECT COUNT(*) AS n FROM user_campaign_missions WHERE user_id = $1 AND attain_percent >= 100 AND mission_id IN (1001,1002);",
	},
	"SELECT i.id AS id FROM user_info i LEFT JOIN user_arena a": {
		"SELECT i.id AS id FROM user_info i LEFT JOIN user_arena a ON a.user_id = i.id WHERE i.id != $1 AND EXISTS (SELECT 1 FROM" +
			" user_decks d WHERE d.user_id = i.id AND d.deck_type = 1 AND d.user_unit_id > 0) AND ABS(COALESCE(a.points, 0) - $2) <= $3" +
			" AND i.id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0) ORDER BY (i.id = $4), RANDOM() LIMIT 8;",
	},
	"SELECT i.id AS id, i.username AS username, i.level AS level, COALESCE(a.rank_id, 1)": {
		"SELECT i.id AS id, i.username AS username, i.level AS level, COALESCE(a.rank_id, 1) AS rank_id, COALESCE(a.points, 0) AS points," +
			" COALESCE(a.battle_cnt, 0) AS battle_cnt, COALESCE(a.win_cnt, 0) AS win_cnt, COALESCE(a.battle_cnt_accept, 0) AS battle_cnt_accept," +
			" COALESCE(a.win_cnt_accept, 0) AS win_cnt_accept FROM user_info i LEFT JOIN user_arena a ON a.user_id = i.id WHERE i.id != $1" +
			" AND a.user_id IS NOT NULL AND i.id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0) ORDER BY points DESC, i.id LIMIT 50;",
		"SELECT i.id AS id, i.username AS username, i.level AS level, COALESCE(a.rank_id, 1) AS rank_id, COALESCE(a.points, 0) AS points," +
			" COALESCE(a.battle_cnt, 0) AS battle_cnt, COALESCE(a.win_cnt, 0) AS win_cnt, COALESCE(a.battle_cnt_accept, 0) AS battle_cnt_accept," +
			" COALESCE(a.win_cnt_accept, 0) AS win_cnt_accept FROM user_info i LEFT JOIN user_arena a ON a.user_id = i.id WHERE i.id IN" +
			" (SELECT friend_id FROM user_friends WHERE user_id = $1) AND i.id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0)" +
			" ORDER BY points DESC, i.id LIMIT 100;",
	},
	"SELECT user_id FROM user_colosseum_class WHERE class_id = $1 AND user_id != $2": {
		"SELECT user_id FROM user_colosseum_class WHERE class_id = $1 AND user_id != $2 AND atk_party != '[]' AND def_party != '[]'" +
			" AND ($3 = 0 OR ABS(points - $4) <= $5)" + pool + " ORDER BY (user_id = $6), RANDOM() LIMIT 8;",
	},
	"UPDATE user_info SET ⟪column⟫ = ⟪column⟫ + $1 WHERE id = $2;": {
		"UPDATE user_info SET zel = zel + $1 WHERE id = $2;",
	},
	"UPDATE user_info SET ⟪column⟫ = ⟪column⟫ - $1": {
		"UPDATE user_info SET karma = karma - $1 WHERE id = $2 AND karma >= $1 RETURNING id;",
	},
	"SELECT user_unit_id, unit_id, unit_lvl, source FROM user_units": {
		"SELECT user_unit_id, unit_id, unit_lvl, source FROM user_units WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN (1001,1002);",
	},
	"DELETE FROM user_units WHERE user_id = $1 AND user_unit_id IN (⟪": {
		"DELETE FROM user_units WHERE user_id = $1 AND user_unit_id IN (1001,1002);",
	},
	"SELECT item_id, item_num FROM ⟪table⟫ WHERE user_id = $1;": {
		"SELECT item_id, item_num FROM user_equip_items WHERE user_id = $1;",
		"SELECT item_id, item_num FROM user_equip_bonus_items WHERE user_id = $1;",
	},
	"UPDATE user_items SET item_num = MAX(0, item_num - (CASE item_id⟪": {
		"UPDATE user_items SET item_num = MAX(0, item_num - (CASE item_id WHEN 20 THEN 3 WHEN 21 THEN 1 ELSE 0 END)) WHERE user_id='u'" +
			" AND item_id IN (20,21);",
	},
	"INSERT INTO user_items (user_id, item_id, item_num) VALUES ": {
		"INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u',20,3),('u',21,1) ON CONFLICT(user_id, item_id) DO UPDATE SET" +
			" item_num = item_num + excluded.item_num;",
	},
	"INSERT INTO user_recipe_crafts (user_id, recipe_id, craft_count) VALUES ": {
		"INSERT INTO user_recipe_crafts (user_id, recipe_id, craft_count) VALUES ('u',1009,1) ON CONFLICT(user_id, recipe_id) DO UPDATE SET" +
			" craft_count = craft_count + excluded.craft_count;",
	},
	"UPDATE user_units SET ⟪columns⟫ WHERE user_id=$3 AND user_unit_id=$4;": {
		"UPDATE user_units SET eqip_item_id=$1,eqip_item_frame_id=$2 WHERE user_id=$3 AND user_unit_id=$4;",
		"UPDATE user_units SET eqip_item_id2=$1,eqip_item_frame_id2=$2 WHERE user_id=$3 AND user_unit_id=$4;",
	},
	"SELECT gems, ⟪column⟫ AS bought FROM user_info WHERE id = $1;": {
		"SELECT gems, max_unit_count AS bought FROM user_info WHERE id = $1;",
	},
	"UPDATE user_info SET gems = gems - $1, ⟪column⟫": {
		"UPDATE user_info SET gems = gems - $1, max_unit_count = max_unit_count + $2 WHERE id = $3 AND gems >= $4 AND max_unit_count <= $5;",
	},
	"INSERT INTO user_town_facilities (user_id, facility_id, lv, karma) VALUES ": {
		"INSERT INTO user_town_facilities (user_id, facility_id, lv, karma) VALUES ('u',1,2,30) ON CONFLICT(user_id, facility_id) DO UPDATE SET" +
			" lv=excluded.lv, karma=excluded.karma;",
	},
	"INSERT INTO user_town_locations (user_id, location_id, lv, karma) VALUES ": {
		"INSERT INTO user_town_locations (user_id, location_id, lv, karma) VALUES ('u',1,2,30) ON CONFLICT(user_id, location_id) DO UPDATE SET" +
			" lv=excluded.lv, karma=excluded.karma;",
	},
	"SELECT COUNT(DISTINCT mission_id) AS cleared FROM user_campaign_missions": {
		"SELECT COUNT(DISTINCT mission_id) AS cleared FROM user_campaign_missions WHERE user_id = $1 AND state = 2 AND mission_id IN ('1001','1002');",
	},
	"UPDATE user_info SET ⟪column⟫ = MAX(⟪column⟫, MIN(⟪column⟫ + $1, $2)) WHERE gumi_user_id = $3": {
		"UPDATE user_info SET gems = MAX(gems, MIN(gems + $1, $2)) WHERE gumi_user_id = $3 AND id = $4;",
	},
	"UPDATE user_info SET ⟪column⟫ = MAX(⟪column⟫, MIN(⟪column⟫ + $1, $2)) WHERE id = $3;": {
		"UPDATE user_info SET summon_tickets = MAX(summon_tickets, MIN(summon_tickets + $1, $2)) WHERE id = $3;",
	},
	"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN (⟪offered⟫);": {
		"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN (1001,1002);",
	},
	"DELETE FROM user_trial_decks WHERE user_id = $1 AND ⟪": {
		"DELETE FROM user_trial_decks WHERE user_id = $1 AND deck_num BETWEEN 0 AND 2;",
		"DELETE FROM user_trial_decks WHERE user_id = $1 AND deck_num = 10;",
		"DELETE FROM user_trial_decks WHERE user_id = $1 AND 0;",
	},
	"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN (⟪list.String()⟫)": {
		"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1 AND favorite_flg = 0 AND user_unit_id IN (1001,1002) AND user_unit_id" +
			" NOT IN (SELECT user_unit_id FROM user_unit_dbb WHERE user_id = $1) AND user_unit_id NOT IN (SELECT bonded_user_unit_id FROM" +
			" user_unit_dbb WHERE user_id = $1);",
	},
	"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id IN (⟪": {
		"DELETE FROM user_units WHERE user_id=$1 AND user_unit_id IN (1001,1002);",
	},
	"SELECT unit_id, unit_lvl, total_exp, add_extra_passive_skill_id FROM user_units": {
		"SELECT unit_id, unit_lvl, total_exp, add_extra_passive_skill_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (1001,1002);",
	},
	"SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (⟪": {
		"SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (1001,1002);",
	},
	"SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions WHERE user_id = $1 AND mission_id IN (⟪": {
		"SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions WHERE user_id = $1 AND mission_id IN ('1001','1002');",
		"SELECT COALESCE(SUM(clear_count), 0) FROM user_campaign_missions WHERE user_id = $1 AND mission_id IN (1001,1002);",
	},
	"UPDATE user_summoner SET level = $1, exp = $2, sp = $3, summon_limit = $4, level⟪": {
		"UPDATE user_summoner SET level = $1, exp = $2, sp = $3, summon_limit = $4, level3 = $5, exp3 = $6, friend_point = friend_point + $7," +
			" st_points_total = st_points_total + $7 WHERE user_id = $8;",
	},
	"SELECT r.room_id, r.mission_id, r.status, r.created_at FROM raid_room r": {
		"SELECT r.room_id, r.mission_id, r.status, r.created_at FROM raid_room r WHERE r.quick_start = 0 AND (r.status = $1 OR (r.status = $2" +
			" AND r.midway_joinable = 1 AND r.mission_started_at > $3)) AND ($4 = '' OR r.world_id = $5) AND r.min_rc <= $6 AND r.min_lv <= $7" +
			" AND NOT EXISTS (SELECT 1 FROM raid_room_member m WHERE m.room_id = r.room_id AND m.user_id = $8) AND ($9 = '' OR r.playstyle_id = $10)" +
			" AND ($11 = '' OR r.mission_id = $12) AND r.min_rc >= $13 AND ($14 < 0 OR r.kick_flg = $15) AND ($16 < 0 OR r.midway_joinable = $17)" +
			" AND r.min_lv >= $18 AND ($19 = 0 OR (r.quick_matching = 1 AND r.password = '')) AND ($20 = 0 OR EXISTS (SELECT 1 FROM" +
			" raid_room_member m JOIN user_relations ur ON ur.other_id = m.user_id WHERE m.room_id = r.room_id AND m.kicked = 0 AND" +
			" ur.user_id = $21 AND ur.state = $22)) AND ($23 = 0 OR EXISTS (SELECT 1 FROM raid_room_member m JOIN user_guild_members g ON" +
			" g.member_id = m.user_id WHERE m.room_id = r.room_id AND m.kicked = 0 AND g.guild_id = $24)) AND r.master_user_id NOT IN" +
			" (SELECT id FROM user_info WHERE sandbox_at > 0) ORDER BY r.created_at DESC, r.room_id DESC LIMIT $25;",
	},
	"SELECT i.id FROM gumi_live_users g CROSS JOIN user_info i ON i.gumi_user_id = g.id⟪": {
		"SELECT i.id FROM gumi_live_users g CROSS JOIN user_info i ON i.gumi_user_id = g.id" + stranger + " ORDER BY g.last_login_at DESC LIMIT $2;",
	},
	"SELECT i.id FROM user_info i LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id⟪": {
		"SELECT i.id FROM user_info i LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id" + stranger +
			" ORDER BY ABS(i.level - (SELECT level FROM user_info WHERE id = $1)), COALESCE(g.last_login_at, 0) DESC LIMIT $2;",
		"SELECT i.id FROM user_info i LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id" + stranger +
			" ORDER BY COALESCE(g.last_login_at, 0) DESC LIMIT $2;",
	},
	"INSERT INTO user_town_facilities (user_id, facility_id, lv) VALUES ": {
		"INSERT INTO user_town_facilities (user_id, facility_id, lv) VALUES ('u',1,1) ON CONFLICT(user_id, facility_id) DO UPDATE SET lv=excluded.lv;",
	},
	"INSERT INTO user_town_locations (user_id, location_id, lv, karma, period_start, tap_cnt, drop_info, period_lv) VALUES ": {
		"INSERT INTO user_town_locations (user_id, location_id, lv, karma, period_start, tap_cnt, drop_info, period_lv) VALUES" +
			" ('u',1,2,30,1793904535,4,'20:0:0,0:10:0',2) ON CONFLICT(user_id, location_id) DO UPDATE SET period_start=excluded.period_start," +
			" tap_cnt=excluded.tap_cnt, drop_info=excluded.drop_info, period_lv=excluded.period_lv;",
	},
	"INSERT INTO user_town_locations (user_id, location_id, tap_cnt) VALUES ": {
		"INSERT INTO user_town_locations (user_id, location_id, tap_cnt) VALUES ('u',1,2) ON CONFLICT(user_id, location_id) DO UPDATE SET" +
			" tap_cnt=excluded.tap_cnt;",
	},
	// AI image generation (internal/imagegen/jobs.go, Store.Jobs): all the jobs, or those of a draft.
	"SELECT COUNT(*) AS n FROM imagegen_jobs⟪where⟫": {
		"SELECT COUNT(*) AS n FROM imagegen_jobs;",
		"SELECT COUNT(*) AS n FROM imagegen_jobs WHERE draft_id = $1;",
	},
	"SELECT id, created_at, created_by, created_login, state, op, source_sha, draft_id, slot, model,": {
		"SELECT " + imagegenJobColumns + " FROM imagegen_jobs ORDER BY id DESC LIMIT $1 OFFSET $2;",
		"SELECT " + imagegenJobColumns + " FROM imagegen_jobs WHERE draft_id = $1 ORDER BY id DESC LIMIT $2 OFFSET $3;",
	},
	// Campaigns by state (admincore.OpenCampaigns, SentCampaigns).
	"SELECT id, title, description, rewards_json, target_json, scheduled_at, state, delivered, created_by, created_at, started_at, finished_at, error, repeat_every, title_fr, description_fr FROM admin_gift_campaigns WHERE ⟪where⟫": {
		"SELECT " + giftCampaignColumns + " FROM admin_gift_campaigns WHERE state IN ('draft', 'scheduled', 'running', 'failed') ORDER BY id DESC LIMIT 200;",
		"SELECT " + giftCampaignColumns + " FROM admin_gift_campaigns WHERE state = 'done' ORDER BY finished_at DESC, id DESC LIMIT 5;",
	},
	// Reason of each version of the overlay (overlay.Reasons).
	"SELECT id, summary FROM admin_audit_log WHERE id IN (⟪": {
		"SELECT id, summary FROM admin_audit_log WHERE id IN (1, 2, 3);",
	},
	// Restart requests (internal/overlay/requests.go).
	"SELECT id, created_at, created_by, created_login, note, state, decided_at, decided_login, reason FROM admin_restart_requests ⟪tail⟫": {
		"SELECT " + restartRequestColumns + " FROM admin_restart_requests WHERE state = 'pending' ORDER BY created_at, id;",
		"SELECT " + restartRequestColumns + " FROM admin_restart_requests WHERE created_by = $1 AND state IN ('done', 'declined') AND decided_at >= $2 ORDER BY decided_at DESC, id DESC LIMIT 1;",
		"SELECT " + restartRequestColumns + " FROM admin_restart_requests WHERE created_by = $1 AND state = 'pending' LIMIT 1;",
	},
	"UPDATE admin_restart_requests SET state = $1, decided_at = $2, decided_login = $3, reason = $4 WHERE state = 'pending' AND ⟪where⟫;": {
		"UPDATE admin_restart_requests SET state = $1, decided_at = $2, decided_login = $3, reason = $4 WHERE state = 'pending' AND id = $5;",
		"UPDATE admin_restart_requests SET state = $1, decided_at = $2, decided_login = $3, reason = $4 WHERE state = 'pending' AND id = $5 AND created_by = $6;",
	},
	// Migration 25122026_FrenchTexts (addFrenchTexts): one probe and one column at a time.
	"SELECT ⟪c.column⟫ FROM ⟪c.table⟫ WHERE 0;": {
		"SELECT title_fr FROM admin_announcements WHERE 0;",
		"SELECT body_fr FROM admin_announcements WHERE 0;",
		"SELECT push_title_fr FROM admin_announcements WHERE 0;",
		"SELECT push_text_fr FROM admin_announcements WHERE 0;",
		"SELECT title_fr FROM admin_gift_campaigns WHERE 0;",
		"SELECT description_fr FROM admin_gift_campaigns WHERE 0;",
	},
	"ALTER TABLE ⟪c.table⟫ ADD COLUMN ⟪c.column⟫ TEXT NOT NULL DEFAULT '';": {
		"ALTER TABLE admin_announcements ADD COLUMN title_fr TEXT NOT NULL DEFAULT '';",
	},
	// Order of the shop (shop.MoveOffer, shop.MoveCategory).
	"UPDATE ⟪table⟫ SET sort_order = $1, updated_at = $2 WHERE id = $3;": {
		"UPDATE shop_offers SET sort_order = $1, updated_at = $2 WHERE id = $3;",
		"UPDATE shop_categories SET sort_order = $1, updated_at = $2 WHERE id = $3;",
	},
}

// Columns of campaignColumns (internal/admincore) and of requestColumns (internal/overlay).
const (
	giftCampaignColumns   = "id, title, description, rewards_json, target_json, scheduled_at, state, delivered, created_by, created_at, started_at, finished_at, error, repeat_every, title_fr, description_fr"
	restartRequestColumns = "id, created_at, created_by, created_login, note, state, decided_at, decided_login, reason"
)

// imagegenJobColumns is jobColumns of internal/imagegen/jobs.go.
const imagegenJobColumns = "id, created_at, created_by, created_login, state, op, source_sha, draft_id, slot, model, provider, server, endpoint, family, prompt, params, refs, images, cost_micros, counted, results, error, started_at, finished_at, deleted_at, deleted_by"

const stranger = " WHERE i.id <> $1 AND NOT EXISTS (SELECT 1 FROM user_relations r WHERE r.user_id = $1 AND r.other_id = i.id)" +
	" AND EXISTS (SELECT 1 FROM user_units u WHERE u.user_id = i.id)" +
	" AND i.id NOT IN (SELECT id FROM user_info WHERE sandbox_at > 0)"

// dynamicSamplesByPrefix returns examples chosen by the start of the template (the longest).
func dynamicSamplesByPrefix(tpl string) ([]string, bool) {
	best := ""
	for k := range dynamicSamples {
		if strings.HasPrefix(tpl, k) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		return nil, false
	}
	return dynamicSamples[best], true
}
