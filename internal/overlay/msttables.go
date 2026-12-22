package overlay

// The MST tables the cache loads at startup (internal/cache, setup*.go), and the typed
// read it makes of them after merging an override (loadMst, loadMstCache): a merged table
// that can no longer be read is rejected and the image is loaded instead.
// List checked against the cache code by a test (msttables_test.go).
//
// Code written from internal/cache/setup*.go; to keep in sync with it.

import (
	"reflect"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// mstTable is the typed read of a table (empty Wrapper: a single object).
type mstTable struct {
	Type    string // the package (packets.<Type>)
	Wrapper string // the key of the auto_cache envelope
	decode  func(text []byte) error
}

// rowTypes maps the key of a table's envelope to the type of its rows, filled by wrapped: the
// names of its columns (readable.go).
var rowTypes = map[string]reflect.Type{}

func wrapped[T any, P util.PacketPtr[T]](key string) func([]byte) error {
	rowTypes[key] = reflect.TypeFor[T]()
	return func(text []byte) error {
		_, err := util.DecodeJSONWrapped[T, P](text, key)
		return err
	}
}

func object[T any, P util.PacketPtr[T]]() func([]byte) error {
	return func(text []byte) error {
		_, err := util.DecodeJSON[T, P](text)
		return err
	}
}

// mstTables maps a mst_root file -> the cache's read.
var mstTables = map[string]mstTable{
	"achievement_deliver_rate_mst.json":   {"AchievementDeliverRateMst", "1tJiqKgZ", wrapped[packets.AchievementDeliverRateMst]("1tJiqKgZ")},
	"achievement_subject_mst.json":        {"AchievementSubjectMst", "H9ATfJ38", wrapped[packets.AchievementSubjectMst]("H9ATfJ38")},
	"achievement_trade_mst.json":          {"AchievementTradeMst", "82CcMZhp", wrapped[packets.AchievementTradeMst]("82CcMZhp")},
	"area_mst.json":                       {"AreaMst", "3SG2wX0R", wrapped[packets.AreaMst]("3SG2wX0R")},
	"arena_rank_mst.json":                 {"ArenaRankMst", "6kWq78zx", wrapped[packets.ArenaRankMst]("6kWq78zx")},
	"banner_info_mst.json":                {"BannerInfoMst", "Pk5F1vhx", wrapped[packets.BannerInfoMst]("Pk5F1vhx")},
	"challenge_hr_mst.json":               {"ChallengeHrMst", "h09mEvDR", wrapped[packets.ChallengeHrMst]("h09mEvDR")},
	"challenge_mst.json":                  {"ChallengeMst", "mQC4s5ka", wrapped[packets.ChallengeMst]("mQC4s5ka")},
	"challenge_mvp_mst.json":              {"ChallengeMvpMst", "nUmaEC41", wrapped[packets.ChallengeMvpMst]("nUmaEC41")},
	"challenge_rank_reward_mst.json":      {"ChallengeRankRewardMst", "P8V71kbw", wrapped[packets.ChallengeRankRewardMst]("P8V71kbw")},
	"chlng_mission_grade_mst.json":        {"ChallengeGradeMst", "zW1i02aG", wrapped[packets.ChallengeGradeMst]("zW1i02aG")},
	"chlng_mission_item_set_mst.json":     {"ChallengeItemMst", "dn0NfRy1", wrapped[packets.ChallengeItemMst]("dn0NfRy1")},
	"chlng_mission_mst.json":              {"ChallengeMisMst", "5M8jI4cP", wrapped[packets.ChallengeMisMst]("5M8jI4cP")},
	"chlng_mission_reward_mst.json":       {"ChallengeRewardMst", "4C1Wt8sS", wrapped[packets.ChallengeRewardMst]("4C1Wt8sS")},
	"colosseum_class_mst.json":            {"ColosseumClassMst", "wmpLokaR", wrapped[packets.ColosseumClassMst]("wmpLokaR")},
	"colosseum_extra_rule_mst.json":       {"ColosseumExtraRuleMst", "iG9H7mHS", wrapped[packets.ColosseumExtraRuleMst]("iG9H7mHS")},
	"colosseum_formation_mst.json":        {"ColosseumFormationMst", "aCmTmaOx", wrapped[packets.ColosseumFormationMst]("aCmTmaOx")},
	"colosseum_support_mst.json":          {"ColosseumSupportMst", "kaQtidz4", wrapped[packets.ColosseumSupportMst]("kaQtidz4")},
	"daily_task_bonus_mst.json":           {"DailyTaskBonusMst", "", object[packets.DailyTaskBonusMst]()},
	"daily_task_mst.json":                 {"DailyTaskMst", "k23D7d43", wrapped[packets.DailyTaskMst]("k23D7d43")},
	"daily_task_prize_mst.json":           {"DailyTaskPrizeMst", "a739yK18", wrapped[packets.DailyTaskPrizeMst]("a739yK18")},
	"dbb_bond_recipe_mst.json":            {"DbbBondRecipeMst", "keTrog0p", wrapped[packets.DbbBondRecipeMst]("keTrog0p")},
	"dbb_mst.json":                        {"DbbMst", "fTV3A0By", wrapped[packets.DbbMst]("fTV3A0By")},
	"defines_mst.json":                    {"DefineMst", "", object[packets.DefineMst]()},
	"dungeon_key_mst.json":                {"DungeonKeyMst", "4NG79sX1", wrapped[packets.DungeonKeyMst]("4NG79sX1")},
	"dungeon_mst.json":                    {"DungeonMst", "01pzrTCm", wrapped[packets.DungeonMst]("01pzrTCm")},
	"scenario_mst.json":                   {"ScenarioMst", "scenario_mst", wrapped[packets.ScenarioMst]("scenario_mst")},
	"event_token_mst.json":                {"EventTokenInfo", "l234vdKs", wrapped[packets.EventTokenInfo]("l234vdKs")},
	"excluded_dungeon_mission_mst.json":   {"ExcludedDungeonMissionMst", "3aDk1xk7", wrapped[packets.ExcludedDungeonMissionMst]("3aDk1xk7")},
	"extra_passive_skill_mst.json":        {"ExtraPassiveSkillMst", "z5U7utsm", wrapped[packets.ExtraPassiveSkillMst]("z5U7utsm")},
	"fe_skill_mst.json":                   {"FeSkillMst", "2h9r3yEY", wrapped[packets.FeSkillMst]("2h9r3yEY")},
	"first_desc_mst.json":                 {"FirstDescMst", "8UawtzHw", wrapped[packets.FirstDescMst]("8UawtzHw")},
	"frontier_gate_mst.json":              {"FrontierGateMst", "olzMKWSZ", wrapped[packets.FrontierGateMst]("olzMKWSZ")},
	"frontier_gate_reward_mst.json":       {"FrontierGateRewardMst", "F_FROGATE_REWARD_MST", wrapped[packets.FrontierGateRewardMst]("F_FROGATE_REWARD_MST")},
	"frontier_gate_support_mst.json":      {"FrontierGateSupportMst", "uxpnA5rF", wrapped[packets.FrontierGateSupportMst]("uxpnA5rF")},
	"function_release_mst.json":           {"FunctionReleaseMst", "F_FUNCTION_RELEASE_MST", wrapped[packets.FunctionReleaseMst]("F_FUNCTION_RELEASE_MST")},
	"gacha_category_mst.json":             {"GachaCategory", "IBs49NiH", wrapped[packets.GachaCategory]("IBs49NiH")},
	"gacha_effect_mst.json":               {"GachaEffectMst", "Pf97SzVw", wrapped[packets.GachaEffectMst]("Pf97SzVw")},
	"gacha_mst.json":                      {"GachaMst", "5Y4GJeo3", wrapped[packets.GachaMst]("5Y4GJeo3")},
	"gate_mst.json":                       {"GateMst", "uYHZWC73", wrapped[packets.GateMst]("uYHZWC73")},
	"general_event_mst.json":              {"GeneralEventMst", "Md9gG3c0", wrapped[packets.GeneralEventMst]("Md9gG3c0")},
	"gift_item_mst.json":                  {"GiftItemMst", "Bm1WNDQ0", wrapped[packets.GiftItemMst]("Bm1WNDQ0")},
	"grand_mission_end_cnd_mst.json":      {"GrandMissionEndCndMst", "0sT4d2zV", wrapped[packets.GrandMissionEndCndMst]("0sT4d2zV")},
	"grand_mission_event_mst.json":        {"GrandMissionEventMst", "x3kCNR4Y", wrapped[packets.GrandMissionEventMst]("x3kCNR4Y")},
	"grand_mission_flg_mst.json":          {"GrandMissionFlgMst", "27tgwCUN", wrapped[packets.GrandMissionFlgMst]("27tgwCUN")},
	"grand_mission_icon_mst.json":         {"GrandMissionIconMst", "HUo5G8gz", wrapped[packets.GrandMissionIconMst]("HUo5G8gz")},
	"grand_mission_map_mst.json":          {"GrandMissionMapMst", "iyCP4N1h", wrapped[packets.GrandMissionMapMst]("iyCP4N1h")},
	"grand_mission_mst.json":              {"GrandMissionMst", "as8G75gK", wrapped[packets.GrandMissionMst]("as8G75gK")},
	"grand_mission_reward_mst.json":       {"GrandMissionRewardMst", "Q83eyrJM", wrapped[packets.GrandMissionRewardMst]("Q83eyrJM")},
	"grand_mission_route_mst.json":        {"GrandMissionRouteMst", "Ri1S0JQX", wrapped[packets.GrandMissionRouteMst]("Ri1S0JQX")},
	"grand_mission_spot_mst.json":         {"GrandMissionSpotMst", "aqb6LS9y", wrapped[packets.GrandMissionSpotMst]("aqb6LS9y")},
	"grand_mission_treasure_mst.json":     {"GrandMissionTreasureMst", "hpGBs2R1", wrapped[packets.GrandMissionTreasureMst]("hpGBs2R1")},
	"guild_info_mst.json":                 {"GuildInfoMst", "p3bDi1jq", wrapped[packets.GuildInfoMst]("p3bDi1jq")},
	"guild_member_skill_mst.json":         {"GuildMemberSkillMst", "fDLao3cs", wrapped[packets.GuildMemberSkillMst]("fDLao3cs")},
	"guild_point_exchange_mst.json":       {"GuildPointExchangeMst", "baD81eqw", wrapped[packets.GuildPointExchangeMst]("baD81eqw")},
	"help_detail_mst.json":                {"HelpDetailMst", "a3IgzZ0q", wrapped[packets.HelpDetailMst]("a3IgzZ0q")},
	"help_mst.json":                       {"HelpMst", "9x4zZCeN", wrapped[packets.HelpMst]("9x4zZCeN")},
	"help_sub_mst.json":                   {"HelpSubMst", "5C9LuNrk", wrapped[packets.HelpSubMst]("5C9LuNrk")},
	"information_mst.json":                {"InformationMst", "5nBa3CAe", wrapped[packets.InformationMst]("5nBa3CAe")},
	"interactive_banner_info_mst.json":    {"InteractiveBannerInfoMst", "B8lchAPr", wrapped[packets.InteractiveBannerInfoMst]("B8lchAPr")},
	"item_mst.json":                       {"ItemMst", "2C7LDzYk", wrapped[packets.ItemMst]("2C7LDzYk")},
	"leader_skill_mst.json":               {"LeaderSkillMst", "2bGtP7vV", wrapped[packets.LeaderSkillMst]("2bGtP7vV")},
	"login_campaign_mst.json":             {"LoginCampaignMst", "", object[packets.LoginCampaignMst]()},
	"login_campaign_reward_mst.json":      {"LoginCampaignReward", "bD18x9Ti", wrapped[packets.LoginCampaignReward]("bD18x9Ti")},
	"medal_mst.json":                      {"MedalMst", "GHUsyi76", wrapped[packets.MedalMst]("GHUsyi76")},
	"mission_ep3_mst.json":                {"MissionEp3Mst", "vE0Qdg33", wrapped[packets.MissionEp3Mst]("vE0Qdg33")},
	"mission_mst.json":                    {"MissionMst", "oXeC1Ak9", wrapped[packets.MissionMst]("oXeC1Ak9")},
	"npc_mst.json":                        {"NpcMst", "hV5vWu6C", wrapped[packets.NpcMst]("hV5vWu6C")},
	"purchase_age_limit_mst.json":         {"PurchaseAgeLimitMst", "UVz5cuZ4", wrapped[packets.PurchaseAgeLimitMst]("UVz5cuZ4")},
	"pvp_fixed_setting_mst.json":          {"PvpFixedSettingMst", "KFJBwYbR", wrapped[packets.PvpFixedSettingMst]("KFJBwYbR")},
	"raid_battle_group_mst.json":          {"RaidBattleGroupMst", "QEv8VG6C", wrapped[packets.RaidBattleGroupMst]("QEv8VG6C")},
	"raid_boss_mst.json":                  {"RaidBossMst", "0qK4FXpC", wrapped[packets.RaidBossMst]("0qK4FXpC")},
	"raid_boss_parts_mst.json":            {"RaidBossPartsMst", "F_RAID_BOSS_PARTS_MST", wrapped[packets.RaidBossPartsMst]("F_RAID_BOSS_PARTS_MST")},
	"raid_boss_route_mst.json":            {"RaidBossRouteMst", "VyDP51hx", wrapped[packets.RaidBossRouteMst]("VyDP51hx")},
	"raid_map_mst.json":                   {"RaidMapMst", "K3H0uzhE", wrapped[packets.RaidMapMst]("K3H0uzhE")},
	"raid_mission_boss_mst.json":          {"RaidMissionBossMst", "7pJD5tNd", wrapped[packets.RaidMissionBossMst]("7pJD5tNd")},
	"raid_mission_clear_cnd_mst.json":     {"RaidMissionClearCndMst", "9EmPTqn3", wrapped[packets.RaidMissionClearCndMst]("9EmPTqn3")},
	"raid_mission_mst.json":               {"RaidMissionMst", "8J0dh4YZ", wrapped[packets.RaidMissionMst]("8J0dh4YZ")},
	"raid_mission_point_mst.json":         {"RaidMissionPointMst", "6hLn3bBr", wrapped[packets.RaidMissionPointMst]("6hLn3bBr")},
	"raid_playstyle_mst.json":             {"RaidPlaystyleMst", "n2kNWdq5", wrapped[packets.RaidPlaystyleMst]("n2kNWdq5")},
	"raid_point_mst.json":                 {"RaidPointMst", "4XA9m7of", wrapped[packets.RaidPointMst]("4XA9m7of")},
	"raid_rc_mst.json":                    {"RaidRcMst", "Yr5PCpo3", wrapped[packets.RaidRcMst]("Yr5PCpo3")},
	"raid_user_route_mst.json":            {"RaidUserRouteMst", "maU6riN7", wrapped[packets.RaidUserRouteMst]("maU6riN7")},
	"raid_world_mst.json":                 {"RaidWorldMst", "S9zI8iPU", wrapped[packets.RaidWorldMst]("S9zI8iPU")},
	"recipe_mst.json":                     {"ReceipeMst", "8f0bCciN", wrapped[packets.ReceipeMst]("8f0bCciN")},
	"resummon_gacha_mst.json":             {"ResummonGachaMst", "da3qD39b", wrapped[packets.ResummonGachaMst]("da3qD39b")},
	"shop_item_mst.json":                  {"ShopItemMst", "5DXlaudE", wrapped[packets.ShopItemMst]("5DXlaudE")},
	"skill_level_mst.json":                {"SkillLevelMst", "3ktU0D2e", wrapped[packets.SkillLevelMst]("3ktU0D2e")},
	"skill_mst.json":                      {"SkillMst", "8aiBoHg5", wrapped[packets.SkillMst]("8aiBoHg5")},
	"sound_mst.json":                      {"SoundMst", "36Sd0Aub", wrapped[packets.SoundMst]("36Sd0Aub")},
	"summon_ticket_v2_mst.json":           {"SummonTicketV2Mst", "hE1d083b", wrapped[packets.SummonTicketV2Mst]("hE1d083b")},
	"summoner_ability_level_mst.json":     {"SummonerAbilityLevelMst", "6XHRamCn", wrapped[packets.SummonerAbilityLevelMst]("6XHRamCn")},
	"summoner_ability_mst.json":           {"SummonerAbilityMst", "aYcBePEP", wrapped[packets.SummonerAbilityMst]("aYcBePEP")},
	"summoner_ability_up_mst.json":        {"SummonerAbilityUpMst", "xUo0D9Xb", wrapped[packets.SummonerAbilityUpMst]("xUo0D9Xb")},
	"summoner_arm_element_mst.json":       {"SummonerArmElementMst", "kgaeVEzx", wrapped[packets.SummonerArmElementMst]("kgaeVEzx")},
	"summoner_arm_mst.json":               {"SummonerArmMst", "JuBeb6YR", wrapped[packets.SummonerArmMst]("JuBeb6YR")},
	"summoner_element_level_mst.json":     {"SummonerElementLevelMst", "eKPdSFdy", wrapped[packets.SummonerElementLevelMst]("eKPdSFdy")},
	"summoner_ex_skill_mst.json":          {"SummonerExSkillMst", "cq1n3Nfy", wrapped[packets.SummonerExSkillMst]("cq1n3Nfy")},
	"summoner_image_mst.json":             {"SummonerImageMst", "BbmQBxhV", wrapped[packets.SummonerImageMst]("BbmQBxhV")},
	"summoner_level_mst.json":             {"SummonerLevelMst", "LRB9Z5zm", wrapped[packets.SummonerLevelMst]("LRB9Z5zm")},
	"town_facility_lv_mst.json":           {"TownFacilityLvMst", "d0EkJ4TB", wrapped[packets.TownFacilityLvMst]("d0EkJ4TB")},
	"town_facility_mst.json":              {"TownFacilityMst", "Lh1I3dGo", wrapped[packets.TownFacilityMst]("Lh1I3dGo")},
	"town_location_lv_mst.json":           {"TownLocationLvMst", "9ekQ4tZq", wrapped[packets.TownLocationLvMst]("9ekQ4tZq")},
	"town_location_mst.json":              {"TownLocationMst", "1y2JDv79", wrapped[packets.TownLocationMst]("1y2JDv79")},
	"trophy_grade_mst.json":               {"TrophyGradeMst", "Ked15IpH", wrapped[packets.TrophyGradeMst]("Ked15IpH")},
	"trophy_group_mst.json":               {"TrophyGroupMst", "1NTG2oVZ", wrapped[packets.TrophyGroupMst]("1NTG2oVZ")},
	"trophy_mst.json":                     {"TrophyMst", "6CTU8m2v", wrapped[packets.TrophyMst]("6CTU8m2v")},
	"unit_cgs_mst.json":                   {"UnitCgsMst", "07bx6EXN", wrapped[packets.UnitCgsMst]("07bx6EXN")},
	"unit_comment_mst.json":               {"UnitCommentMst", "gkVH5p8r", wrapped[packets.UnitCommentMst]("gkVH5p8r")},
	"unit_ep3_mst.json":                   {"UnitEp3Mst", "XFD1gtfo", wrapped[packets.UnitEp3Mst]("XFD1gtfo")},
	"unit_evo_mst.json":                   {"UnitEvoMst", "yY3Mvp51", wrapped[packets.UnitEvoMst]("yY3Mvp51")},
	"unit_evo_omni_mst.json":              {"UnitEvoOmniMst", "K4d9sl4s", wrapped[packets.UnitEvoOmniMst]("K4d9sl4s")},
	"unit_evo_omni_recipe_mst.json":       {"UnitEvoOmniRecipeMst", "Odks40sl", wrapped[packets.UnitEvoOmniRecipeMst]("Odks40sl")},
	"unit_evo_omni_type_mst.json":         {"UnitEvoOmniTypeMst", "34d0Slkf", wrapped[packets.UnitEvoOmniTypeMst]("34d0Slkf")},
	"unit_exp_pattern_mst.json":           {"UnitExpPatternMst", "JYFGe9y6", wrapped[packets.UnitExpPatternMst]("JYFGe9y6")},
	"unit_ext_mst.json":                   {"UnitExtMst", "0H1hV6iD", wrapped[packets.UnitExtMst]("0H1hV6iD")},
	"unit_fe_category_mst.json":           {"UnitFeCategoryMst", "kvSPgNAk", wrapped[packets.UnitFeCategoryMst]("kvSPgNAk")},
	"unit_fe_skill_mst.json":              {"UnitFeSkillMst", "kXes8fSi", wrapped[packets.UnitFeSkillMst]("kXes8fSi")},
	"unit_mst.json":                       {"UnitMst", "2r9cNSdt", wrapped[packets.UnitMst]("2r9cNSdt")},
	"unit_selector_gacha_ticket_mst.json": {"UnitSelectorGachaMst", "JukkSeNA", wrapped[packets.UnitSelectorGachaMst]("JukkSeNA")},
	"unit_type_mst.json":                  {"UnitTypeMst", "LBY10TPU", wrapped[packets.UnitTypeMst]("LBY10TPU")},
	"url_mst.json":                        {"UrlMst", "At7Gny2V", wrapped[packets.UrlMst]("At7Gny2V")},
	"user_level_mst.json":                 {"UserLevelMst", "YDv9bJ3s", wrapped[packets.UserLevelMst]("YDv9bJ3s")},
	"version_info_mst.json":               {"VersionInfo", "KeC10fuL", wrapped[packets.VersionInfo]("KeC10fuL")},
	"video_ad_info_mst.json":              {"VideoAdInfo", "j129kD6r", wrapped[packets.VideoAdInfo]("j129kD6r")},
	"video_ad_region_mst.json":            {"VideoAdRegion", "bpD29eiQ", wrapped[packets.VideoAdRegion]("bpD29eiQ")},
	"video_ad_slot_game_info_mst.json":    {"VideoAdsSlotGameInfo", "", object[packets.VideoAdsSlotGameInfo]()},
}
