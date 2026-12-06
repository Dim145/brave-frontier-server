package config

// The settings the C++ server reads in system_root (deploy/system) that are not game data:
// features.json (flags of featureCheck.php) and notice_info.json (the announcement of
// Initialize and UserInfo). The Go server takes them from the environment (BF_FEATURES,
// BF_NOTICE_ID, BF_NOTICE_URL, see cmd/bfserver/settings.go); their defaults are the C++
// server's files, copied here: without a variable, the responses are byte-identical to the
// oracle's. brave_slots.json (the slot machine) stays game data, read in system_root.

import (
	"fmt"

	"bfserver/internal/packets"
)

// DefaultFeaturesJSON is deploy/system/features.json of the C++ server, as is.
const DefaultFeaturesJSON = `{
    "amazon_conins_reward_control": 0,
    "arx_popup_enable": 0,
    "arx_popup_ios_enable": 0,
    "arx_punish_enable": 0,
    "autobattle_record": 1,
    "battle_item_limit": 100,
    "bb_timer": 1000,
    "bf_achievement_ext": 1,
    "challenge_arena_banner_lock": 0,
    "corrupted_mst_check": 1,
    "cooldown_timer": 5,
    "daily_dungeon_list": "100000,100050,100100,100200,100300,100310,100320,100400,100500",
    "dailylogin_gem": 1,
    "dailytask_notify": 1,
    "dict": 1,
    "dlc_popup_android": 1,
    "dungeon_key": 1,
    "dungeon_key_cnt": 1,
    "bf_achievement": 1,
    "autobattle": 1,
    "battle_speed": 1,
    "battle_speed_arena_pvp": 1,
    "battle_speed_ca": 1,
    "challenge_arena": 0,
    "character_voice": 0,
    "ischeat_enable": 1,
    "colosseum_enable": 1,
    "bf_campaign_grand_quest": 1,
    "guild": 1,
    "mystery_chest": 1,
    "name_change_func": 1,
    "video_ads_slots": 0,
    "old_video_ads_slots": 0,
    "raid_battle_restart": 1,
    "sg_resummon_gacha_enable": 1,
    "gacha_category": 1,
    "exclude_ca_fusion_unit": 0,
    "exp_window": 1,
    "facebook_stories": 0,
    "feature_gate": 1,
    "felloplay_community": 0,
    "felloplay_community_ios": 0,
    "fish": 1,
    "force_use_summon_tickets": 0,
    "freepaid_gems": 1,
    "frontierhunter": 1,
    "frontiergate_plus": 1,
    "full_unit_ills_esclude": 0,
    "google_felloplay": 0,
    "guild_visible": 1,
    "multisummon": 1,
    "multiaccept": 1,
    "new_164_trial": 1,
    "raid": 1,
    "raid_beta": 0,
    "randall": 1,
    "randall_facility": 1,
    "randall_library_memories": 1,
    "recommend_app": 1,
    "reload_file_mst": 1,
    "sandbag_enable": 1,
    "select_dlc_android": 1,
    "banner_mst": 1,
    "sg_target_bundle_flag": 1,
    "shop_friend": 1,
    "slot": 1,
    "social_special": 1,
    "sort": 1,
    "supersonic_google": 0,
    "trial": 1,
    "tutorial_skip": 0,
    "unit_type_bonus_skill": 1,
    "va_sp_skill": 1,
    "video_ads": 0
}
`

// DefaultNoticeID, DefaultNoticeURL: deploy/system/notice_info.json of the C++ server
// (xJNom6i0, jsRoN50z).
const (
	DefaultNoticeID  = 3876
	DefaultNoticeURL = "http://ios21900.bfww.gumi.sg//news.gumi.sg/bravefrontier/news/files/html/2022-03/Closure_Announcement_033022_1648608188.html"
)

// Features returns the FeatureCheck of featureCheck.php. The defaults (DefaultFeaturesJSON)
// are read the way the C++ server reads features.json (glz::read_json: an unknown key is an
// error), then override (BF_FEATURES: a JSON object with the keys of features.json, for
// example {"guild":0,"raid_beta":1}) is read on top: only its keys change.
func Features(override string) (packets.FeatureCheck, error) {
	var f packets.FeatureCheck
	if err := packets.UnmarshalStrict([]byte(DefaultFeaturesJSON), &f); err != nil {
		return f, fmt.Errorf("default features: %w", err)
	}
	if override == "" {
		return f, nil
	}
	err := packets.UnmarshalWith([]byte(override), &f,
		packets.Options{ErrorOnUnknownKeys: true, ValidateTrailingWhitespace: true})
	if err != nil {
		return f, fmt.Errorf("BF_FEATURES: JSON object with the keys of features.json expected: %w", err)
	}
	return f, nil
}

// NoticeInfo returns the announcement (NoticeInfo) of Initialize and UserInfo, the one of
// notice_info.json by default.
func NoticeInfo(id int32, url string) packets.NoticeInfo {
	return packets.NoticeInfo{ID: packets.I32Str(id), URL: url}
}

// DefaultNoticeInfo returns the C++ server's notice_info.json.
func DefaultNoticeInfo() packets.NoticeInfo { return NoticeInfo(DefaultNoticeID, DefaultNoticeURL) }
