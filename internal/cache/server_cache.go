// Package cache ports drogon/ServerCache (ServerCache.hpp, ServerCache.cpp and
// ServerCacheMst.hpp): the MST tables and system files loaded once at startup, the common parts of
// the responses (Initialize, UserInfo, GachaList, slots), and the derived indexes (missions by
// dungeon, topology permits of the Vortex, of the Frontier Gate…).
//
// The accessors return the cache's data, like the C++ `const auto&`: the slices, tables and
// pointers returned must not be modified. A handler that edits a copied response
// (InitializeResp resp = cache…) must make a deep copy of it (util.DeepCopy) before writing.
package cache

import (
	"sync/atomic"

	"bfserver/internal/config"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// ServerCache is the server cache (class ServerCache).
type ServerCache struct {
	dls              string
	feature          packets.FeatureCheck
	initrsp          packets.InitializeResp
	controlCenterRsp packets.SlotGameInfoR
	serverConfig     config.ServerConfig
	userrsp          packets.UserInfoResp
	gachaListRsp     packets.GachaListResp

	unitMst              []packets.UnitMst
	unitMstBeforeBalance util.SortedMap[int32, packets.UnitMst]
	itemMst              []packets.ItemMst

	achievementSubjectMst     []packets.AchievementSubjectMst
	achievementTradeMst       []packets.AchievementTradeMst
	achievementDeliverRateMst []packets.AchievementDeliverRateMst
	grandMissionMst           []packets.GrandMissionMst
	grandMissionMapMst        []packets.GrandMissionMapMst
	grandMissionSpotMst       []packets.GrandMissionSpotMst
	grandMissionRouteMst      []packets.GrandMissionRouteMst
	grandMissionIconMst       []packets.GrandMissionIconMst
	grandMissionTreasureMst   []packets.GrandMissionTreasureMst
	grandMissionFlgMst        []packets.GrandMissionFlgMst
	grandMissionEndCndMst     []packets.GrandMissionEndCndMst
	grandMissionEventMst      []packets.GrandMissionEventMst
	grandMissionRewardMst     []packets.GrandMissionRewardMst

	raidWorldMst           []packets.RaidWorldMst
	raidMapMst             []packets.RaidMapMst
	raidRcMst              []packets.RaidRcMst
	raidPlaystyleMst       []packets.RaidPlaystyleMst
	raidBossMst            []packets.RaidBossMst
	raidBossRouteMst       []packets.RaidBossRouteMst
	raidMissionMst         []packets.RaidMissionMst
	raidMissionBossMst     []packets.RaidMissionBossMst
	raidMissionClearCndMst []packets.RaidMissionClearCndMst
	raidMissionPointMst    []packets.RaidMissionPointMst
	raidPointMst           []packets.RaidPointMst
	raidUserRouteMst       []packets.RaidUserRouteMst
	raidBattleGroupMst     []packets.RaidBattleGroupMst
	raidBossPartsMst       []packets.RaidBossPartsMst

	colosseumClassMst     []packets.ColosseumClassMst
	colosseumExtraRuleMst []packets.ColosseumExtraRuleMst
	colosseumFormationMst []packets.ColosseumFormationMst
	colosseumSupportMst   []packets.ColosseumSupportMst

	dbbMst           []packets.DbbMst
	dbbBondRecipeMst []packets.DbbBondRecipeMst

	guildInfoMst          []packets.GuildInfoMst
	guildMemberSkillMst   []packets.GuildMemberSkillMst
	guildPointExchangeMst []packets.GuildPointExchangeMst

	purchaseAgeLimitMst []packets.PurchaseAgeLimitMst

	frontierGateMst        []packets.FrontierGateMst
	frontierGateSupportMst []packets.FrontierGateSupportMst
	frontierGateRewardMst  []packets.FrontierGateRewardMst
	functionReleaseMst     []packets.FunctionReleaseMst

	missionsByDungeon   util.SortedMap[int32, []int32]
	vortexMissions      util.SortedSet[int32]
	missionClearRewards util.SortedMap[int32, string]
	missionNeeds        util.SortedMap[int32, []int32]
	activeChallengeID   int32
	hunter              hunterRotation // extension X30, frontier_hunter_rotation.go

	frontierGatePermits TopologyPermits
	grandQuestPermits   TopologyPermits
	vortexPermits       TopologyPermits
	trialPermits        TopologyPermits
	challengePermits    TopologyPermits
	vortexDayPermits    [7]TopologyPermits
	vortexPlates        atomic.Pointer[map[int32]bool] // E57, vortex_plates.go

	missionQuestDungeon util.SortedMap[int32, int32]
	vortexHiddenAreas   util.SortedSet[int32]
	clientAreaMst       []packets.AreaMst

	summonerAbilityMst      []packets.SummonerAbilityMst
	summonerAbilityLevelMst []packets.SummonerAbilityLevelMst
	summonerAbilityUpMst    []packets.SummonerAbilityUpMst
	summonerArmMst          []packets.SummonerArmMst
	summonerArmElementMst   []packets.SummonerArmElementMst
	summonerElementLevelMst []packets.SummonerElementLevelMst
	summonerExSkillMst      []packets.SummonerExSkillMst
	summonerImageMst        []packets.SummonerImageMst
	summonerLevelMst        []packets.SummonerLevelMst

	skillMst       []packets.SkillMst
	skillLevelMst  []packets.SkillLevelMst
	leaderSkillMst []packets.LeaderSkillMst

	unitEvoMst           []packets.UnitEvoMst
	unitEvoOmniMst       []packets.UnitEvoOmniMst
	unitEvoOmniTypeMst   []packets.UnitEvoOmniTypeMst
	unitEvoOmniRecipeMst []packets.UnitEvoOmniRecipeMst

	unitTypeMst       []packets.UnitTypeMst
	unitExtMst        []packets.UnitExtMst
	unitEp3Mst        []packets.UnitEp3Mst
	unitCgsMst        []packets.UnitCgsMst
	unitCommentMst    []packets.UnitCommentMst
	unitFeSkillMst    []packets.UnitFeSkillMst
	unitFeCategoryMst []packets.UnitFeCategoryMst
	feSkillMst        []packets.FeSkillMst
	missionEp3Mst     []packets.MissionEp3Mst

	gateMst    []packets.GateMst
	areaMst    []packets.AreaMst
	dungeonMst []packets.DungeonMst
	// scenarioMst: scenario_mst.json, optional (intended deviation E47: the Gate of memories).
	scenarioMst []packets.ScenarioMst

	shopItemMst        []packets.ShopItemMst
	medalMst           []packets.MedalMst
	helpDetailMst      []packets.HelpDetailMst
	pvpFixedSettingMst []packets.PvpFixedSettingMst

	unitSelectorGacha []packets.UnitSelectorGachaMst
	missionMst        []packets.MissionMst
	eventTokenMst     []packets.EventTokenInfo
}

// TopologyPermits is ServerCache::TopologyPermits: the ids that PermitPlace must allow for a mode
// to be displayed. Sets and tables are iterated in id order, like std::set and std::map.
type TopologyPermits struct {
	Lands    util.SortedSet[int32]
	Areas    util.SortedSet[int32]
	Dungeons util.SortedSet[int32]
	Missions util.SortedSet[int32]

	// GatedMissions: missions with prerequisites (MissionMst.need_mission_id), kept out of
	// Missions; PermitPlace decides them per request. Mission -> missions to finish first.
	GatedMissions util.SortedMap[int32, []int32]

	// GatedDungeons: dungeons whose missions are all in GatedMissions, kept out of Dungeons.
	// Dungeon -> its missions.
	GatedDungeons util.SortedMap[int32, []int32]

	// KeyGatedMissions: missions of a dungeon opened by a DungeonKey; only UserInfo knows which
	// tier the player bought.
	KeyGatedMissions util.SortedSet[int32]
}

// Dls returns the /dls response already encrypted (SREE), as JSON.
func (c *ServerCache) Dls() string { return c.dls }

// Feature returns features.json (FeatureCheck).
func (c *ServerCache) Feature() *packets.FeatureCheck { return &c.feature }

// InitializeResp returns the common part of the Initialize response.
func (c *ServerCache) InitializeResp() *packets.InitializeResp { return &c.initrsp }

// UserInfoResp returns the common part of the UserInfo response.
func (c *ServerCache) UserInfoResp() *packets.UserInfoResp { return &c.userrsp }

// DungeonKeyMst returns the catalogue of Vortex dungeon keys: a view on the copy of the
// Initialize response (dungeon_keys), as in C++.
func (c *ServerCache) DungeonKeyMst() []packets.DungeonKeyMst { return c.initrsp.DungeonKeys }

// GachaListRsp returns the cached GachaList response (categories only).
func (c *ServerCache) GachaListRsp() *packets.GachaListResp { return &c.gachaListRsp }

// BraveSlotsResp returns brave_slots.json (ControlCenter response).
func (c *ServerCache) BraveSlotsResp() *packets.SlotGameInfoR { return &c.controlCenterRsp }

// ServerConfig returns the server configuration.
func (c *ServerCache) ServerConfig() *config.ServerConfig { return &c.serverConfig }

// UnitMst returns F_UNIT_MST: unit_mst.json, plus unit_mst_homebrew.json, plus the rows of
// <balance_root>/server/unit_mst.json that replace theirs.
func (c *ServerCache) UnitMst() []packets.UnitMst { return c.unitMst }

// UnitMstBeforeBalance returns the rows replaced by the balance override, as they were before
// the override, by unit id.
func (c *ServerCache) UnitMstBeforeBalance() *util.SortedMap[int32, packets.UnitMst] {
	return &c.unitMstBeforeBalance
}

// ItemMst returns F_ITEM_MST.
func (c *ServerCache) ItemMst() []packets.ItemMst { return c.itemMst }

// Randall Achievement and Grand Mission ("Campaign") tables.
func (c *ServerCache) AchievementSubjectMst() []packets.AchievementSubjectMst {
	return c.achievementSubjectMst
}
func (c *ServerCache) AchievementTradeMst() []packets.AchievementTradeMst {
	return c.achievementTradeMst
}
func (c *ServerCache) AchievementDeliverRateMst() []packets.AchievementDeliverRateMst {
	return c.achievementDeliverRateMst
}
func (c *ServerCache) GrandMissionMst() []packets.GrandMissionMst { return c.grandMissionMst }
func (c *ServerCache) GrandMissionMapMst() []packets.GrandMissionMapMst {
	return c.grandMissionMapMst
}
func (c *ServerCache) GrandMissionSpotMst() []packets.GrandMissionSpotMst {
	return c.grandMissionSpotMst
}
func (c *ServerCache) GrandMissionRouteMst() []packets.GrandMissionRouteMst {
	return c.grandMissionRouteMst
}
func (c *ServerCache) GrandMissionIconMst() []packets.GrandMissionIconMst {
	return c.grandMissionIconMst
}
func (c *ServerCache) GrandMissionTreasureMst() []packets.GrandMissionTreasureMst {
	return c.grandMissionTreasureMst
}
func (c *ServerCache) GrandMissionFlgMst() []packets.GrandMissionFlgMst {
	return c.grandMissionFlgMst
}
func (c *ServerCache) GrandMissionEndCndMst() []packets.GrandMissionEndCndMst {
	return c.grandMissionEndCndMst
}
func (c *ServerCache) GrandMissionEventMst() []packets.GrandMissionEventMst {
	return c.grandMissionEventMst
}
func (c *ServerCache) GrandMissionRewardMst() []packets.GrandMissionRewardMst {
	return c.grandMissionRewardMst
}

// Raid Battle tables.
func (c *ServerCache) RaidWorldMst() []packets.RaidWorldMst         { return c.raidWorldMst }
func (c *ServerCache) RaidMapMst() []packets.RaidMapMst             { return c.raidMapMst }
func (c *ServerCache) RaidRcMst() []packets.RaidRcMst               { return c.raidRcMst }
func (c *ServerCache) RaidPlaystyleMst() []packets.RaidPlaystyleMst { return c.raidPlaystyleMst }
func (c *ServerCache) RaidBossMst() []packets.RaidBossMst           { return c.raidBossMst }
func (c *ServerCache) RaidBossRouteMst() []packets.RaidBossRouteMst { return c.raidBossRouteMst }
func (c *ServerCache) RaidMissionMst() []packets.RaidMissionMst     { return c.raidMissionMst }
func (c *ServerCache) RaidMissionBossMst() []packets.RaidMissionBossMst {
	return c.raidMissionBossMst
}
func (c *ServerCache) RaidMissionClearCndMst() []packets.RaidMissionClearCndMst {
	return c.raidMissionClearCndMst
}
func (c *ServerCache) RaidMissionPointMst() []packets.RaidMissionPointMst {
	return c.raidMissionPointMst
}
func (c *ServerCache) RaidPointMst() []packets.RaidPointMst         { return c.raidPointMst }
func (c *ServerCache) RaidUserRouteMst() []packets.RaidUserRouteMst { return c.raidUserRouteMst }
func (c *ServerCache) RaidBattleGroupMst() []packets.RaidBattleGroupMst {
	return c.raidBattleGroupMst
}
func (c *ServerCache) RaidBossPartsMst() []packets.RaidBossPartsMst { return c.raidBossPartsMst }

// Colosseum tables (PvP arena).
func (c *ServerCache) ColosseumClassMst() []packets.ColosseumClassMst { return c.colosseumClassMst }
func (c *ServerCache) ColosseumExtraRuleMst() []packets.ColosseumExtraRuleMst {
	return c.colosseumExtraRuleMst
}
func (c *ServerCache) ColosseumFormationMst() []packets.ColosseumFormationMst {
	return c.colosseumFormationMst
}
func (c *ServerCache) ColosseumSupportMst() []packets.ColosseumSupportMst {
	return c.colosseumSupportMst
}

// Dual Brave Burst tables.
func (c *ServerCache) DbbMst() []packets.DbbMst                     { return c.dbbMst }
func (c *ServerCache) DbbBondRecipeMst() []packets.DbbBondRecipeMst { return c.dbbBondRecipeMst }

// Guild tables.
func (c *ServerCache) GuildInfoMst() []packets.GuildInfoMst { return c.guildInfoMst }
func (c *ServerCache) GuildMemberSkillMst() []packets.GuildMemberSkillMst {
	return c.guildMemberSkillMst
}
func (c *ServerCache) GuildPointExchangeMst() []packets.GuildPointExchangeMst {
	return c.guildPointExchangeMst
}

// PurchaseAgeLimitMst returns the spending caps by age.
func (c *ServerCache) PurchaseAgeLimitMst() []packets.PurchaseAgeLimitMst {
	return c.purchaseAgeLimitMst
}

// Frontier Gate and FunctionReleaseMst tables.
func (c *ServerCache) FrontierGateMst() []packets.FrontierGateMst { return c.frontierGateMst }
func (c *ServerCache) FrontierGateSupportMst() []packets.FrontierGateSupportMst {
	return c.frontierGateSupportMst
}
func (c *ServerCache) FrontierGateRewardMst() []packets.FrontierGateRewardMst {
	return c.frontierGateRewardMst
}
func (c *ServerCache) FunctionReleaseMst() []packets.FunctionReleaseMst {
	return c.functionReleaseMst
}

// MissionsByDungeon returns the index dungeon -> its missions, ascending (derived from
// F_MISSION_MST: id and dungeon_id only).
func (c *ServerCache) MissionsByDungeon() *util.SortedMap[int32, []int32] {
	return &c.missionsByDungeon
}

// VortexMissions returns all the Vortex missions (daily task VV).
func (c *ServerCache) VortexMissions() *util.SortedSet[int32] { return &c.vortexMissions }

// MissionClearRewards returns mission -> first-clear reward (clear_rewards), for the missions
// that have one.
func (c *ServerCache) MissionClearRewards() *util.SortedMap[int32, string] {
	return &c.missionClearRewards
}

// MissionNeeds returns mission -> missions to finish before it (need_mission_id); a missing
// mission is open from the start.
func (c *ServerCache) MissionNeeds() *util.SortedMap[int32, []int32] { return &c.missionNeeds }

// ActiveChallengeID returns the Frontier Hunter event kept open (0 if the table is empty).
func (c *ServerCache) ActiveChallengeID() int32 { return c.activeChallengeID }

// FrontierGatePermits returns the topology that the Frontier Gate must see permitted.
func (c *ServerCache) FrontierGatePermits() *TopologyPermits { return &c.frontierGatePermits }

// GrandQuestPermits returns the topology of F_GRAND_MISSION_MST.
func (c *ServerCache) GrandQuestPermits() *TopologyPermits { return &c.grandQuestPermits }

// VortexPermits returns the always-open part of the Vortex.
func (c *ServerCache) VortexPermits() *TopologyPermits { return &c.vortexPermits }

// ChallengePermits returns the topology of the active Frontier Hunter challenge.
func (c *ServerCache) ChallengePermits() *TopologyPermits { return &c.challengePermits }

// TrialPermits returns the topology of the trials (Trial of the Gods…).
func (c *ServerCache) TrialPermits() *TopologyPermits { return &c.trialPermits }

// VortexDayPermits returns the Vortex rotation of day weekdayIndex (0 = Monday … 6 = Sunday).
// Out of bounds, it panics as std::array::at throws std::out_of_range.
func (c *ServerCache) VortexDayPermits(weekdayIndex int) *TopologyPermits {
	if weekdayIndex < 0 || weekdayIndex >= len(c.vortexDayPermits) {
		util.Throw(util.OutOfRange, "array::at: __n (which is "+itoa(weekdayIndex)+") >= _Nm (which is 7)")
	}
	return &c.vortexDayPermits[weekdayIndex]
}

// MissionQuestDungeon returns mission -> Grand Gaia quest dungeon that pays a gem once fully
// cleared.
func (c *ServerCache) MissionQuestDungeon() *util.SortedMap[int32, int32] {
	return &c.missionQuestDungeon
}

// ClientAreaMst returns the area table as the client must hold it (UserInfo, 3SG2wX0R): areaMst
// minus the hidden Vortex areas, Parade Garden moved up, banners translated.
func (c *ServerCache) ClientAreaMst() []packets.AreaMst { return c.clientAreaMst }

// VortexHiddenAreas returns the Vortex areas that are not drawn.
func (c *ServerCache) VortexHiddenAreas() *util.SortedSet[int32] { return &c.vortexHiddenAreas }

// Summoner tables.
func (c *ServerCache) SummonerAbilityMst() []packets.SummonerAbilityMst {
	return c.summonerAbilityMst
}
func (c *ServerCache) SummonerAbilityLevelMst() []packets.SummonerAbilityLevelMst {
	return c.summonerAbilityLevelMst
}
func (c *ServerCache) SummonerAbilityUpMst() []packets.SummonerAbilityUpMst {
	return c.summonerAbilityUpMst
}
func (c *ServerCache) SummonerArmMst() []packets.SummonerArmMst { return c.summonerArmMst }
func (c *ServerCache) SummonerArmElementMst() []packets.SummonerArmElementMst {
	return c.summonerArmElementMst
}
func (c *ServerCache) SummonerElementLevelMst() []packets.SummonerElementLevelMst {
	return c.summonerElementLevelMst
}
func (c *ServerCache) SummonerExSkillMst() []packets.SummonerExSkillMst {
	return c.summonerExSkillMst
}
func (c *ServerCache) SummonerImageMst() []packets.SummonerImageMst { return c.summonerImageMst }
func (c *ServerCache) SummonerLevelMst() []packets.SummonerLevelMst { return c.summonerLevelMst }

// Skills.
func (c *ServerCache) SkillMst() []packets.SkillMst             { return c.skillMst }
func (c *ServerCache) SkillLevelMst() []packets.SkillLevelMst   { return c.skillLevelMst }
func (c *ServerCache) LeaderSkillMst() []packets.LeaderSkillMst { return c.leaderSkillMst }

// Unit evolutions, standard and Omni.
func (c *ServerCache) UnitEvoMst() []packets.UnitEvoMst         { return c.unitEvoMst }
func (c *ServerCache) UnitEvoOmniMst() []packets.UnitEvoOmniMst { return c.unitEvoOmniMst }
func (c *ServerCache) UnitEvoOmniTypeMst() []packets.UnitEvoOmniTypeMst {
	return c.unitEvoOmniTypeMst
}
func (c *ServerCache) UnitEvoOmniRecipeMst() []packets.UnitEvoOmniRecipeMst {
	return c.unitEvoOmniRecipeMst
}

// Auxiliary unit tables.
func (c *ServerCache) UnitTypeMst() []packets.UnitTypeMst       { return c.unitTypeMst }
func (c *ServerCache) UnitExtMst() []packets.UnitExtMst         { return c.unitExtMst }
func (c *ServerCache) UnitEp3Mst() []packets.UnitEp3Mst         { return c.unitEp3Mst }
func (c *ServerCache) UnitCgsMst() []packets.UnitCgsMst         { return c.unitCgsMst }
func (c *ServerCache) UnitCommentMst() []packets.UnitCommentMst { return c.unitCommentMst }
func (c *ServerCache) UnitFeSkillMst() []packets.UnitFeSkillMst { return c.unitFeSkillMst }
func (c *ServerCache) UnitFeCategoryMst() []packets.UnitFeCategoryMst {
	return c.unitFeCategoryMst
}
func (c *ServerCache) FeSkillMst() []packets.FeSkillMst       { return c.feSkillMst }
func (c *ServerCache) MissionEp3Mst() []packets.MissionEp3Mst { return c.missionEp3Mst }

// Geography.
func (c *ServerCache) GateMst() []packets.GateMst       { return c.gateMst }
func (c *ServerCache) AreaMst() []packets.AreaMst       { return c.areaMst }
func (c *ServerCache) DungeonMst() []packets.DungeonMst { return c.dungeonMst }

// ScenarioMst returns the client's cutscenes (F_SCENARIO_MST); empty if scenario_mst.json is
// missing.
func (c *ServerCache) ScenarioMst() []packets.ScenarioMst { return c.scenarioMst }

// Shop, medals, help, fixed PvP.
func (c *ServerCache) ShopItemMst() []packets.ShopItemMst     { return c.shopItemMst }
func (c *ServerCache) MedalMst() []packets.MedalMst           { return c.medalMst }
func (c *ServerCache) HelpDetailMst() []packets.HelpDetailMst { return c.helpDetailMst }
func (c *ServerCache) PvpFixedSettingMst() []packets.PvpFixedSettingMst {
	return c.pvpFixedSettingMst
}

// UnitSelectorGacha, MissionMst and EventTokenMst: handler tables (selector summons, Bazaar).
func (c *ServerCache) UnitSelectorGacha() []packets.UnitSelectorGachaMst {
	return c.unitSelectorGacha
}
func (c *ServerCache) MissionMst() []packets.MissionMst        { return c.missionMst }
func (c *ServerCache) EventTokenMst() []packets.EventTokenInfo { return c.eventTokenMst }

// BalanceTunedUnits returns the `tuned` vector that GimuServer::initAndStart passes to
// UnitArchiver::applyBalanceStats: for each id replaced by the balance override (ascending
// order), the first unit_mst row of that id, with the override applied. Empty without an override.
func (c *ServerCache) BalanceTunedUnits() []packets.UnitMst {
	var tuned []packets.UnitMst
	for id := range c.unitMstBeforeBalance.All() {
		if i := c.findUnit(id); i >= 0 {
			tuned = append(tuned, c.unitMst[i])
		}
	}
	return tuned
}
