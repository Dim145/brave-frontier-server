package db

// Port of gimuserver/db/PacketInterfaceSchemas.hpp: for each packet, its
// fields (KDL name of the member), their column and their operations, in the
// order of the C++. The C++ comments explain each choice; the main ones are
// repeated here.

var (
	opsR   = Ops{Read: true}
	opsRI  = Ops{Read: true, Insert: true}
	opsRU  = Ops{Read: true, Update: true}
	opsRUI = Ops{Read: true, Update: true, Insert: true}
)

// packetSchemas is PacketInterfaceFor<T>::fields(), by type name.
var packetSchemas = map[string][]PacketField{
	// Player identity, in user_info.
	"LoginInfoResp": {
		{"user_id", "id", opsRI},
		{"gumi_live_userid", "gumi_user_id", opsRI},
		{"handle_name", "username", opsRUI},
		{"tutorial_status", "tutorial_status", opsRUI},
		// sv6BEI8X: sent back by the client at each login, stored by
		// TutorialUpdate, returned here.
		{"tutorial_end_flag", "tutorial_end_flag", opsRUI},
		// nrg19RGe: incremented by each account transfer; the column has
		// a default value, hence read-only.
		{"model_change_count", "model_change_count", opsR},
	},

	// Summary of the squad and the account, in user_info.
	"UserTeamInfo": {
		{"user_id", "id", opsRI},
		{"level", "level", opsRUI},
		{"exp", "exp", opsRUI},
		{"energy", "energy", opsRUI},
		// The Arena orbs (fight points), not the Hunter's.
		{"fight_point", "fight_point", opsRUI},
		{"max_fight_point", "max_fight_point", opsRUI},
		{"max_unit_count", "max_unit_count", opsRUI},
		{"warehouse_count", "max_warehouse_count", opsRUI},
		{"active_deck", "active_deck", opsRUI},
		// Read-only: DeckEdit writes the column directly.
		{"arena_deck_num", "active_arena_deck", opsR},
		{"zel", "zel", opsRUI},
		{"karma", "karma", opsRUI},
		// The gems shown by the client come from brave_coin
		// (03UGMHxF): intentionally bound to the gems column.
		{"brave_coin", "gems", opsRUI},
		{"friend_point", "friend_points", opsRUI},
		{"summon_ticket", "summon_tickets", opsR},
		{"rainbow_coin", "rainbow_coins", opsR},
		{"colosseum_ticket", "colosseum_tickets", opsR},
		{"brave_points_total", "total_brave_points", opsR},
		{"current_brave_points", "avail_brave_points", opsR},
		{"want_gift", "want_gift", opsR},
		// A single wallet: the whole balance as free gems, paid at 0.
		{"free_gems", "gems", opsR},
	},

	// Owned units, in user_units.
	"UserUnitInfo": {
		{"user_unit_id", "user_unit_id", opsR},
		{"received_order", "user_unit_id", opsR},
		{"user_id", "user_id", opsRI},
		{"unit_id", "unit_id", opsRI},
		{"unit_type_id", "unit_type_id", opsRUI},
		{"unit_lvl", "unit_lvl", opsRUI},
		{"base_hp", "base_hp", opsRUI},
		{"base_atk", "base_atk", opsRUI},
		{"base_def", "base_def", opsRUI},
		// base_rec is NOT NULL with no default: the INSERT must supply it.
		{"base_rec", "base_rec", opsRUI},
		{"ext_hp", "ext_hp", opsRUI},
		{"ext_atk", "ext_atk", opsRUI},
		{"ext_def", "ext_def", opsRUI},
		{"ext_rec", "ext_rec", opsRUI},
		{"bb_id", "bb_id", opsRUI},
		{"bb_lvl", "bb_lvl", opsRUI},
		{"sbb_id", "sbb_id", opsRUI},
		{"sbb_lvl", "sbb_lvl", opsRUI},
		{"exp", "exp", opsRUI},
		{"total_exp", "total_exp", opsRUI},
		{"add_hp", "add_hp", opsRUI},
		{"add_atk", "add_atk", opsRUI},
		{"add_def", "add_def", opsRUI},
		{"add_rec", "add_rec", opsRUI},
		{"limit_over_hp", "limit_over_hp", opsRUI},
		{"limit_over_atk", "limit_over_atk", opsRUI},
		{"limit_over_def", "limit_over_def", opsRUI},
		{"limit_over_rec", "limit_over_rec", opsRUI},
		{"element", "element", opsRUI},
		{"leader_skill_id", "leader_skill_id", opsRUI},
		{"equipitem_id", "eqip_item_id", opsRUI},
		{"equipitem_frame_id", "eqip_item_frame_id", opsRUI},
		{"equipitem_id2", "eqip_item_id2", opsRUI},
		{"equipitem_frame_id2", "eqip_item_frame_id2", opsRUI},
		{"is_new", "new", opsRUI},
		// The extra sphere slot (Sphere Frog).
		{"ext_count", "sphere_ext", opsRUI},
		// Omni enhancement SP: read-only, UnitMix is the only
		// writer and a new unit keeps the column defaults.
		{"fe_bp", "fe_sp", opsR},
		{"fe_used_bp", "fe_used_sp", opsR},
		{"fe_max_usable_bp", "fe_max_sp", opsR},
		{"fe_skill_info", "fe_skill_info", opsR},
		// Omni+ level: UnitOmniEvo is the only writer.
		{"omni_level", "omni_level", opsR},
		// Written only by UnitFavorite; 0 = base appearance.
		{"unit_img_type", "unit_img_type", opsR},
		// Elgif skills (#38): read and copied on insert, never
		// updated (UnitMix and grants write them).
		{"extra_passive_skill_id2", "extra_passive_skill_id2", opsRI},
		{"add_extra_passive_skill_id", "add_extra_passive_skill_id", opsRI},
	},

	// Discovered unit species, in user_unit_dictionary.
	"UserUnitDictionary": {
		{"user_id", "user_id", opsRI},
		{"unit_id", "unit_id", opsRI},
		{"img_type_flag", "img_type_flag", opsRUI},
	},

	// Owned item stacks, in user_items.
	"UserWarehouseInfo": {
		{"instance_id", "instance_id", opsR},
		{"item_id", "item_id", opsRI},
		{"item_num", "item_num", opsRUI},
		// Read-only and intentionally different names: the column is the
		// lock (favorite_flg), the member is the client's NEW badge;
		// loadWarehouseSnapshot resets the member right away.
		{"new_flg", "favorite_flg", opsR},
		{"disp_order", "disp_order", opsRU},
	},

	// Squad slots, in user_decks.
	"UserPartyDeckInfo": {
		{"user_unit_id", "user_unit_id", opsRUI},
		{"deck_type", "deck_type", opsRI},
		{"deck_num", "deck_num", opsRI},
		{"member_type", "member_type", opsRUI},
		{"disp_order", "disp_order", opsRI},
	},

	// Vortex dungeon keys, in user_dungeon_keys. Only the durable
	// columns: receipt_possible_flg and next_receipt_possible_date are
	// recomputed on each request, cnt is not bound.
	"UserDungeonKeyInfo": {
		{"user_id", "user_id", opsRI},
		{"dungeon_key_id", "dungeon_key_id", opsRI},
		{"possession", "possession", opsRUI},
		{"last_receipt_day", "last_receipt_day", opsRUI},
		{"active_type", "active_type", opsRUI},
	},
}
