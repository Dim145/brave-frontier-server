package cache

// Continuation of ServerCache::Setup: tables, mission indexes and topology permits, geography
// and Vortex, end of loading.

import (
	"fmt"
	"slices"
	"strconv"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// loadTables: from achievement_subject_mst to function_release_mst.
func (s *setup) loadTables() error {
	c := s.c
	var err error
	// Randall Achievement: the list, the Merit Point shop, the rates.
	if c.achievementSubjectMst, err = loadMstCache[packets.AchievementSubjectMst](s, "achievement_subject_mst.json", keyAchievementSubjectMst); err != nil {
		return err
	}
	if c.achievementTradeMst, err = loadMstCache[packets.AchievementTradeMst](s, "achievement_trade_mst.json", keyAchievementTradeMst); err != nil {
		return err
	}
	if c.achievementDeliverRateMst, err = loadMstCache[packets.AchievementDeliverRateMst](s, "achievement_deliver_rate_mst.json", keyAchievementDeliverRateMst); err != nil {
		return err
	}

	if c.grandMissionMst, err = loadMstCache[packets.GrandMissionMst](s, "grand_mission_mst.json", keyGrandMissionMst); err != nil {
		return err
	}
	if c.grandMissionMapMst, err = loadMstCache[packets.GrandMissionMapMst](s, "grand_mission_map_mst.json", keyGrandMissionMapMst); err != nil {
		return err
	}
	if c.grandMissionSpotMst, err = loadMstCache[packets.GrandMissionSpotMst](s, "grand_mission_spot_mst.json", keyGrandMissionSpotMst); err != nil {
		return err
	}
	if c.grandMissionRouteMst, err = loadMstCache[packets.GrandMissionRouteMst](s, "grand_mission_route_mst.json", keyGrandMissionRouteMst); err != nil {
		return err
	}
	if c.grandMissionIconMst, err = loadMstCache[packets.GrandMissionIconMst](s, "grand_mission_icon_mst.json", keyGrandMissionIconMst); err != nil {
		return err
	}
	if c.grandMissionTreasureMst, err = loadMstCache[packets.GrandMissionTreasureMst](s, "grand_mission_treasure_mst.json", keyGrandMissionTreasureMst); err != nil {
		return err
	}
	if c.grandMissionFlgMst, err = loadMstCache[packets.GrandMissionFlgMst](s, "grand_mission_flg_mst.json", keyGrandMissionFlgMst); err != nil {
		return err
	}
	if c.grandMissionEndCndMst, err = loadMstCache[packets.GrandMissionEndCndMst](s, "grand_mission_end_cnd_mst.json", keyGrandMissionEndCndMst); err != nil {
		return err
	}
	if c.grandMissionEventMst, err = loadMstCache[packets.GrandMissionEventMst](s, "grand_mission_event_mst.json", keyGrandMissionEventMst); err != nil {
		return err
	}
	if c.grandMissionRewardMst, err = loadMstCache[packets.GrandMissionRewardMst](s, "grand_mission_reward_mst.json", keyGrandMissionRewardMst); err != nil {
		return err
	}

	// Raid Battle (BOSS_PARTS: server-side copy).
	if c.raidWorldMst, err = loadMstCache[packets.RaidWorldMst](s, "raid_world_mst.json", keyRaidWorldMst); err != nil {
		return err
	}
	if c.raidMapMst, err = loadMstCache[packets.RaidMapMst](s, "raid_map_mst.json", keyRaidMapMst); err != nil {
		return err
	}
	if c.raidRcMst, err = loadMstCache[packets.RaidRcMst](s, "raid_rc_mst.json", keyRaidRcMst); err != nil {
		return err
	}
	if c.raidPlaystyleMst, err = loadMstCache[packets.RaidPlaystyleMst](s, "raid_playstyle_mst.json", keyRaidPlaystyleMst); err != nil {
		return err
	}
	if c.raidBossMst, err = loadMstCache[packets.RaidBossMst](s, "raid_boss_mst.json", keyRaidBossMst); err != nil {
		return err
	}
	if c.raidBossRouteMst, err = loadMstCache[packets.RaidBossRouteMst](s, "raid_boss_route_mst.json", keyRaidBossRouteMst); err != nil {
		return err
	}
	if c.raidMissionMst, err = loadMstCache[packets.RaidMissionMst](s, "raid_mission_mst.json", keyRaidMissionMst); err != nil {
		return err
	}
	if c.raidMissionBossMst, err = loadMstCache[packets.RaidMissionBossMst](s, "raid_mission_boss_mst.json", keyRaidMissionBossMst); err != nil {
		return err
	}
	if c.raidMissionClearCndMst, err = loadMstCache[packets.RaidMissionClearCndMst](s, "raid_mission_clear_cnd_mst.json", keyRaidMissionClearCndMst); err != nil {
		return err
	}
	if c.raidMissionPointMst, err = loadMstCache[packets.RaidMissionPointMst](s, "raid_mission_point_mst.json", keyRaidMissionPointMst); err != nil {
		return err
	}
	if c.raidPointMst, err = loadMstCache[packets.RaidPointMst](s, "raid_point_mst.json", keyRaidPointMst); err != nil {
		return err
	}
	if c.raidUserRouteMst, err = loadMstCache[packets.RaidUserRouteMst](s, "raid_user_route_mst.json", keyRaidUserRouteMst); err != nil {
		return err
	}
	if c.raidBattleGroupMst, err = loadMstCache[packets.RaidBattleGroupMst](s, "raid_battle_group_mst.json", keyRaidBattleGroupMst); err != nil {
		return err
	}
	if c.raidBossPartsMst, err = loadMstCache[packets.RaidBossPartsMst](s, "raid_boss_parts_mst.json", keyRaidBossPartsMst); err != nil {
		return err
	}

	// Colosseum.
	if c.colosseumClassMst, err = loadMstCache[packets.ColosseumClassMst](s, "colosseum_class_mst.json", keyColosseumClassMst); err != nil {
		return err
	}
	if c.colosseumExtraRuleMst, err = loadMstCache[packets.ColosseumExtraRuleMst](s, "colosseum_extra_rule_mst.json", keyColosseumExtraRuleMst); err != nil {
		return err
	}
	if c.colosseumFormationMst, err = loadMstCache[packets.ColosseumFormationMst](s, "colosseum_formation_mst.json", keyColosseumFormationMst); err != nil {
		return err
	}
	if c.colosseumSupportMst, err = loadMstCache[packets.ColosseumSupportMst](s, "colosseum_support_mst.json", keyColosseumSupportMst); err != nil {
		return err
	}

	// Dual Brave Burst.
	if c.dbbMst, err = loadMstCache[packets.DbbMst](s, "dbb_mst.json", keyDbbMst); err != nil {
		return err
	}
	if c.dbbBondRecipeMst, err = loadMstCache[packets.DbbBondRecipeMst](s, "dbb_bond_recipe_mst.json", keyDbbBondRecipeMst); err != nil {
		return err
	}

	// Guild.
	if c.guildInfoMst, err = loadMstCache[packets.GuildInfoMst](s, "guild_info_mst.json", keyGuildInfoMst); err != nil {
		return err
	}
	if c.guildMemberSkillMst, err = loadMstCache[packets.GuildMemberSkillMst](s, "guild_member_skill_mst.json", keyGuildMemberSkillMst); err != nil {
		return err
	}
	if c.guildPointExchangeMst, err = loadMstCache[packets.GuildPointExchangeMst](s, "guild_point_exchange_mst.json", keyGuildPointExchangeMst); err != nil {
		return err
	}

	if c.purchaseAgeLimitMst, err = loadMstCache[packets.PurchaseAgeLimitMst](s, "purchase_age_limit_mst.json", keyPurchaseAgeLimitMst); err != nil {
		return err
	}

	// Frontier Gate (the reward table pays for the end of a run).
	if c.frontierGateMst, err = loadMstCache[packets.FrontierGateMst](s, "frontier_gate_mst.json", keyFrontierGateMst); err != nil {
		return err
	}
	if c.frontierGateSupportMst, err = loadMstCache[packets.FrontierGateSupportMst](s, "frontier_gate_support_mst.json", keyFrontierGateSupportMst); err != nil {
		return err
	}
	if c.frontierGateRewardMst, err = loadMstCache[packets.FrontierGateRewardMst](s, "frontier_gate_reward_mst.json", keyFrontierGateRewardMst); err != nil {
		return err
	}
	if c.functionReleaseMst, err = loadMstCache[packets.FunctionReleaseMst](s, "function_release_mst.json", keyFunctionReleaseMst); err != nil {
		return err
	}
	return nil
}

// permitMissionTopology adds to the permits the mission, and its area and land when the row
// exists (zero excluded).
func permitParents(p *TopologyPermits, m *packets.MissionMst) {
	if m.AreaID != 0 {
		p.Areas.Insert(int32(m.AreaID))
	}
	if m.LandID != 0 {
		p.Lands.Insert(int32(m.LandID))
	}
}

// indexMissions: the index dungeon -> missions and its neighbours, then the permits of the
// Frontier Gate, Grand Quest, Frontier Hunter and the trials. The mission_mst rows are not kept
// here.
func (s *setup) indexMissions() error {
	c := s.c
	missions, err := loadMstCache[packets.MissionMst](s, "mission_mst.json", keyMissionMst)
	if err != nil {
		return err
	}
	for i := range missions {
		mission := &missions[i]
		id, dungeonID := int32(mission.ID), int32(mission.DungeonID)
		ids, _ := c.missionsByDungeon.Get(dungeonID)
		c.missionsByDungeon.Set(dungeonID, append(ids, id))

		// First-clear rewards, for the rows that have them.
		if mission.ClearRewards != "" {
			c.missionClearRewards.Emplace(id, mission.ClearRewards)
		}
		// Repeat-clear rewards (S2ChOKo6): forge/RepeatClear.
		s.forge.noteRepeatRewards(id, mission.RepeatClearBonus)

		// Mission -> its quest dungeon, for the dungeon completion gem: Grand Gaia only
		// (land 99 and special ids excluded).
		if mission.LandID > 0 && mission.LandID < kVortexLandID &&
			mission.AreaID > 0 && mission.AreaID < kQuestSpecialIDFloor &&
			mission.DungeonID > 0 && mission.DungeonID < kQuestSpecialIDFloor &&
			mission.ID > 0 && mission.ID < kQuestSpecialIDFloor {
			c.missionQuestDungeon.Emplace(id, dungeonID)
		}

		// Prerequisites, for the progression barrier of PermitPlace.
		var needs []int32
		for _, need := range mission.NeedMissionID {
			if need != 0 {
				needs = append(needs, need)
			}
		}
		if len(needs) > 0 {
			c.missionNeeds.Emplace(id, needs)
		}
	}
	for _, dungeonID := range c.missionsByDungeon.Keys() {
		ids, _ := c.missionsByDungeon.Get(dungeonID)
		slices.Sort(ids)
	}
	s.info(fmt.Sprintf("ServerCache: indexed %d missions across %d dungeons", len(missions), c.missionsByDungeon.Len()))

	{
		var gemDungeons util.SortedSet[int32]
		for _, dungeonID := range c.missionQuestDungeon.All() {
			gemDungeons.Insert(dungeonID)
		}
		s.info(fmt.Sprintf("ServerCache: %d quest dungeon(s) pay a clear Gem, covering %d mission(s)",
			gemDungeons.Len(), c.missionQuestDungeon.Len()))
	}

	// Everything PermitPlace must allow for the Frontier Gate to be playable: collected gate
	// by gate (unordered_map::emplace: the first row of an id wins).
	missionByID := make(map[int32]*packets.MissionMst, len(missions))
	for i := range missions {
		if _, dup := missionByID[int32(missions[i].ID)]; !dup {
			missionByID[int32(missions[i].ID)] = &missions[i]
		}
	}

	for i := range c.frontierGateMst {
		gate := &c.frontierGateMst[i]
		if gate.DungeonID != 0 {
			c.frontierGatePermits.Dungeons.Insert(int32(gate.DungeonID))
		}
		if gate.NeedMissionID != 0 {
			c.frontierGatePermits.Missions.Insert(int32(gate.NeedMissionID))
		}
		// The sentinel row of MissionMst is id 0 in dungeon 0.
		if gate.DungeonID == 0 {
			continue
		}
		ids, ok := c.missionsByDungeon.Get(int32(gate.DungeonID))
		if !ok {
			continue
		}
		for _, missionID := range ids {
			c.frontierGatePermits.Missions.Insert(missionID)
			if m, ok := missionByID[missionID]; ok {
				permitParents(&c.frontierGatePermits, m)
			}
		}
	}

	// Grand Quest: the dungeon of each Grand Mission comes from the F_MISSION_MST row with the
	// same number.
	for i := range c.grandMissionMst {
		grand := &c.grandMissionMst[i]
		m, ok := missionByID[int32(grand.MissionID)]
		if !ok {
			continue
		}
		c.grandQuestPermits.Missions.Insert(int32(grand.MissionID))
		if m.DungeonID != 0 {
			c.grandQuestPermits.Dungeons.Insert(int32(m.DungeonID))
		}
		permitParents(&c.grandQuestPermits, m)
	}

	// FRONTIER HUNTER: only the active challenge is collected; with a rotation (extension X30),
	// each of its events gets its own.
	c.challengePermitsOf(&c.challengePermits, c.activeChallengeID, missionByID)
	for _, id := range c.hunter.events {
		p := &TopologyPermits{}
		c.challengePermitsOf(p, id, missionByID)
		c.hunter.permits[id] = p
	}

	// THE TRIALS, by dungeon id. The prerequisite chain is not applied here (PermitPlace does
	// it per request), nor the filter of missions without an archive (MissionArchiver is not
	// loaded yet).
	for _, dungeonID := range kTrialDungeonIDs {
		ids, ok := c.missionsByDungeon.Get(dungeonID)
		if !ok {
			continue
		}
		for _, missionID := range ids {
			c.trialPermits.Missions.Insert(missionID)
			m, ok := missionByID[missionID]
			if !ok {
				continue
			}
			c.trialPermits.Dungeons.Insert(dungeonID)
			permitParents(&c.trialPermits, m)
		}
	}

	s.info(fmt.Sprintf("ServerCache: Trial of the Gods permits — %d area(s), %d dungeon(s), %d mission(s)",
		c.trialPermits.Areas.Len(), c.trialPermits.Dungeons.Len(), c.trialPermits.Missions.Len()))
	s.info(fmt.Sprintf("ServerCache: Frontier Hunter permits — event %d, %d land(s), %d area(s), %d dungeon(s), %d mission(s)",
		c.activeChallengeID, c.challengePermits.Lands.Len(), c.challengePermits.Areas.Len(),
		c.challengePermits.Dungeons.Len(), c.challengePermits.Missions.Len()))
	s.info(fmt.Sprintf("ServerCache: Grand Quest permits — %d land(s), %d area(s), %d dungeon(s), %d mission(s)",
		c.grandQuestPermits.Lands.Len(), c.grandQuestPermits.Areas.Len(),
		c.grandQuestPermits.Dungeons.Len(), c.grandQuestPermits.Missions.Len()))
	s.info(fmt.Sprintf("ServerCache: Frontier Gate permits — %d land(s), %d area(s), %d dungeon(s), %d mission(s)",
		c.frontierGatePermits.Lands.Len(), c.frontierGatePermits.Areas.Len(),
		c.frontierGatePermits.Dungeons.Len(), c.frontierGatePermits.Missions.Len()))
	return nil
}

// loadTables2: summoner, skills, evolutions, auxiliary unit tables.
func (s *setup) loadTables2() error {
	c := s.c
	var err error
	if c.summonerAbilityMst, err = loadMstCache[packets.SummonerAbilityMst](s, "summoner_ability_mst.json", keySummonerAbilityMst); err != nil {
		return err
	}
	if c.summonerAbilityLevelMst, err = loadMstCache[packets.SummonerAbilityLevelMst](s, "summoner_ability_level_mst.json", keySummonerAbilityLevelMst); err != nil {
		return err
	}
	if c.summonerAbilityUpMst, err = loadMstCache[packets.SummonerAbilityUpMst](s, "summoner_ability_up_mst.json", keySummonerAbilityUpMst); err != nil {
		return err
	}
	if c.summonerArmMst, err = loadMstCache[packets.SummonerArmMst](s, "summoner_arm_mst.json", keySummonerArmMst); err != nil {
		return err
	}
	if c.summonerArmElementMst, err = loadMstCache[packets.SummonerArmElementMst](s, "summoner_arm_element_mst.json", keySummonerArmElementMst); err != nil {
		return err
	}
	if c.summonerElementLevelMst, err = loadMstCache[packets.SummonerElementLevelMst](s, "summoner_element_level_mst.json", keySummonerElementLevelMst); err != nil {
		return err
	}
	if c.summonerExSkillMst, err = loadMstCache[packets.SummonerExSkillMst](s, "summoner_ex_skill_mst.json", keySummonerExSkillMst); err != nil {
		return err
	}
	if c.summonerImageMst, err = loadMstCache[packets.SummonerImageMst](s, "summoner_image_mst.json", keySummonerImageMst); err != nil {
		return err
	}
	if c.summonerLevelMst, err = loadMstCache[packets.SummonerLevelMst](s, "summoner_level_mst.json", keySummonerLevelMst); err != nil {
		return err
	}

	if c.skillMst, err = loadMstCache[packets.SkillMst](s, "skill_mst.json", keySkillMst); err != nil {
		return err
	}
	if c.skillLevelMst, err = loadMstCache[packets.SkillLevelMst](s, "skill_level_mst.json", keySkillLevelMst); err != nil {
		return err
	}
	if c.leaderSkillMst, err = loadMstCache[packets.LeaderSkillMst](s, "leader_skill_mst.json", keyLeaderSkillMst); err != nil {
		return err
	}

	if c.unitEvoMst, err = loadMstCache[packets.UnitEvoMst](s, "unit_evo_mst.json", keyUnitEvoMst); err != nil {
		return err
	}
	if c.unitEvoOmniMst, err = loadMstCache[packets.UnitEvoOmniMst](s, "unit_evo_omni_mst.json", keyUnitEvoOmniMst); err != nil {
		return err
	}
	if c.unitEvoOmniTypeMst, err = loadMstCache[packets.UnitEvoOmniTypeMst](s, "unit_evo_omni_type_mst.json", keyUnitEvoOmniTypeMst); err != nil {
		return err
	}
	if c.unitEvoOmniRecipeMst, err = loadMstCache[packets.UnitEvoOmniRecipeMst](s, "unit_evo_omni_recipe_mst.json", keyUnitEvoOmniRecipeMst); err != nil {
		return err
	}

	if c.unitTypeMst, err = loadMstCache[packets.UnitTypeMst](s, "unit_type_mst.json", keyUnitTypeMst); err != nil {
		return err
	}
	if c.unitExtMst, err = loadMstCache[packets.UnitExtMst](s, "unit_ext_mst.json", keyUnitExtMst); err != nil {
		return err
	}
	if c.unitEp3Mst, err = loadMstCache[packets.UnitEp3Mst](s, "unit_ep3_mst.json", keyUnitEp3Mst); err != nil {
		return err
	}
	if c.unitCgsMst, err = loadMstCache[packets.UnitCgsMst](s, "unit_cgs_mst.json", keyUnitCgsMst); err != nil {
		return err
	}
	if c.unitCommentMst, err = loadMstCache[packets.UnitCommentMst](s, "unit_comment_mst.json", keyUnitCommentMst); err != nil {
		return err
	}
	if c.unitFeSkillMst, err = loadMstCache[packets.UnitFeSkillMst](s, "unit_fe_skill_mst.json", keyUnitFeSkillMst); err != nil {
		return err
	}
	if c.unitFeCategoryMst, err = loadMstCache[packets.UnitFeCategoryMst](s, "unit_fe_category_mst.json", keyUnitFeCategoryMst); err != nil {
		return err
	}
	// F_FE_SKILL_MST, the client's copy: the price of each SP enhancement.
	if c.feSkillMst, err = loadMstCache[packets.FeSkillMst](s, "fe_skill_mst.json", keyFeSkillMst); err != nil {
		return err
	}
	if c.missionEp3Mst, err = loadMstCache[packets.MissionEp3Mst](s, "mission_ep3_mst.json", keyMissionEp3Mst); err != nil {
		return err
	}
	return nil
}

// parentOf is the parentOf lambda of Setup: parent_area_id read by std::stoi, 0 if it is missing
// or does not parse.
func parentOf(area *packets.AreaMst) int32 {
	if area.ParentAreaID == nil || *area.ParentAreaID == "" {
		return 0
	}
	v, err := util.Stoi(*area.ParentAreaID)
	if err != nil {
		return 0
	}
	return v
}

// bannerSetKey encodes a vector of sorted banners as a key of
// std::map<std::vector<std::string>, int32_t> (length then bytes).
func bannerSetKey(banners []string) string {
	var b []byte
	for _, x := range banners {
		b = strconv.AppendInt(b, int64(len(x)), 10)
		b = append(b, ':')
		b = append(b, x...)
	}
	return string(b)
}

// loadGeography: gates, areas and dungeons, then the Vortex (nested areas, hidden areas, client
// area table, permits and rotation).
func (s *setup) loadGeography() error {
	c := s.c
	var err error
	if c.gateMst, err = loadMstCache[packets.GateMst](s, "gate_mst.json", keyGateMst); err != nil {
		return err
	}
	if c.areaMst, err = loadMstCache[packets.AreaMst](s, "area_mst.json", keyAreaMst); err != nil {
		return err
	}
	if c.dungeonMst, err = loadMstCache[packets.DungeonMst](s, "dungeon_mst.json", keyDungeonMst); err != nil {
		return err
	}
	// Optional (intended deviation E47): without it, GetScenarioPlayingInfo returns only the
	// recorded scenarios (user_scenarios).
	if scenarios, serr := loadMstCache[packets.ScenarioMst](s, "scenario_mst.json", keyScenarioMst); serr == nil {
		c.scenarioMst = scenarios
	} else {
		s.log.Warn("scenario_mst.json unreadable: the Memory Gate shows only the recorded scenarios", "error", serr)
	}

	// The Vortex areas beyond kVortexAreaIdMax: any area of land 99 whose parent_area_id chain
	// leads to an area of land 99 within the range (ticket #19). Trial of the Gods is left to
	// the trials.
	var nestedVortexAreas util.SortedSet[int32]
	{
		// std::map::emplace: the first row of an area_id wins.
		areaByID := map[int32]*packets.AreaMst{}
		for i := range c.areaMst {
			if _, dup := areaByID[int32(c.areaMst[i].AreaID)]; !dup {
				areaByID[int32(c.areaMst[i].AreaID)] = &c.areaMst[i]
			}
		}
		for i := range c.areaMst {
			area := &c.areaMst[i]
			if area.LandID != kVortexLandID || area.AreaID < kVortexAreaIDMax ||
				c.trialPermits.Areas.Contains(int32(area.AreaID)) {
				continue
			}
			// Bounded walk: the data nests on two levels, and a faulty row must
			// not loop.
			at := area
			for depth := 0; depth < 8; depth++ {
				parent, ok := areaByID[parentOf(at)]
				if !ok || parent.LandID != kVortexLandID {
					break
				}
				at = parent
				if at.AreaID > 0 && at.AreaID < kVortexAreaIDMax {
					nestedVortexAreas.Insert(int32(area.AreaID))
					break
				}
			}
		}
		s.info(fmt.Sprintf("ServerCache: Vortex — %d nested area(s) above %d belong to a Vortex category",
			nestedVortexAreas.Len(), kVortexAreaIDMax))
	}
	isVortexArea := func(areaID int32) bool {
		return areaID < kVortexAreaIDMax || nestedVortexAreas.Contains(areaID)
	}

	// The Vortex areas that deserve a tile: not the empty areas, nor those with a Japanese or
	// unreadable name, nor the repeats of a tile already there (same set of banners). The
	// smallest display_order of a group is kept; a parent category is never hidden.
	bannersSeen := map[string]int32{}
	{
		vortexDungeons := map[int32][]*packets.DungeonMst{}
		for i := range c.dungeonMst {
			d := &c.dungeonMst[i]
			if d.LandID == kVortexLandID && isVortexArea(int32(d.AreaID)) {
				vortexDungeons[int32(d.AreaID)] = append(vortexDungeons[int32(d.AreaID)], d)
			}
		}

		var vortexAreas []*packets.AreaMst
		for i := range c.areaMst {
			a := &c.areaMst[i]
			if a.LandID == kVortexLandID && isVortexArea(int32(a.AreaID)) {
				vortexAreas = append(vortexAreas, a)
			}
		}
		// Identical to the C++: std::sort (not stable) on (display_order, area_id).
		util.Sort(vortexAreas, func(lhs, rhs *packets.AreaMst) bool {
			if lhs.DisplayOrder != rhs.DisplayOrder {
				return lhs.DisplayOrder < rhs.DisplayOrder
			}
			return lhs.AreaID < rhs.AreaID
		})

		var parentAreas util.SortedSet[int32]
		for i := range c.areaMst {
			parent := c.areaMst[i].ParentAreaID
			if parent == nil || *parent == "" || *parent == "0" {
				continue
			}
			if v, err := util.Stoi(*parent); err == nil {
				parentAreas.Insert(v)
			}
		}

		empty, untranslated, duplicate, parents := 0, 0, 0, 0
		// Extension E59: an area that rules.json names is not a duplicate (nil: no file).
		var scheduled map[int32]bool
		if s.forge.ScheduledAreas != nil {
			scheduled = s.forge.ScheduledAreas()
		}
		keptScheduled := 0
		for _, area := range vortexAreas {
			if parentAreas.Contains(int32(area.AreaID)) {
				parents++
				continue
			}
			dungeons, ok := vortexDungeons[int32(area.AreaID)]
			if !ok {
				c.vortexHiddenAreas.Insert(int32(area.AreaID))
				empty++
				continue
			}
			readable := isDisplayableName(area.Name)
			if readable {
				for _, d := range dungeons {
					if !isDisplayableName(d.Name) {
						readable = false
						break
					}
				}
			}
			if !readable {
				c.vortexHiddenAreas.Insert(int32(area.AreaID))
				untranslated++
				continue
			}

			banners := make([]string, 0, len(dungeons))
			for _, d := range dungeons {
				banners = append(banners, d.RoomAsset)
			}
			slices.Sort(banners)
			key := bannerSetKey(banners)
			if _, seen := bannersSeen[key]; seen {
				if scheduled[int32(area.AreaID)] {
					keptScheduled++
					continue
				}
				c.vortexHiddenAreas.Insert(int32(area.AreaID))
				duplicate++
				continue
			}
			bannersSeen[key] = int32(area.AreaID)
		}
		if keptScheduled > 0 {
			s.info(fmt.Sprintf("ServerCache: %d Vortex area(s) kept although their banners are another area's: rules.json names them", keptScheduled))
		}

		// Identical to the C++: (vortexAreas.size() - m_vortexHiddenAreas.size()), as size_t.
		s.info(fmt.Sprintf("ServerCache: Vortex tiles — %d kept of %d (%d empty, %d untranslated, %d duplicate, %d kept as parent categories)",
			uint64(len(vortexAreas))-uint64(c.vortexHiddenAreas.Len()), len(vortexAreas), empty, untranslated, duplicate, parents))
	}

	// The area table served to the client: hidden areas removed, Parade Garden moved up,
	// banners translated; every other row as is.
	{
		localised := 0
		c.clientAreaMst = make([]packets.AreaMst, 0, len(c.areaMst))
		for i := range c.areaMst {
			area := &c.areaMst[i]
			if c.vortexHiddenAreas.Contains(int32(area.AreaID)) {
				continue
			}
			emitted := util.DeepCopy(*area)
			if emitted.AreaID == kParadeGardenAreaID {
				emitted.DisplayOrder = kParadeGardenDispOrder
			}
			if banner := s.localisedBanner(emitted.PlateImg); banner != emitted.PlateImg {
				emitted.PlateImg = banner
				localised++
			}
			c.clientAreaMst = append(c.clientAreaMst, emitted)
		}
		s.info(fmt.Sprintf("ServerCache: serving %d area(s) to the client, %d with translated banner art",
			len(c.clientAreaMst), localised))
	}

	s.buildVortexPermits(isVortexArea)
	if s.opts.PlateScan {
		s.startPlateScan()
	}
	return nil
}

// buildVortexPermits: everything PermitPlace must allow for the Vortex to draw its tiles, and
// the weekday rotation.
func (s *setup) buildVortexPermits(isVortexArea func(int32) bool) {
	c := s.c
	for i := range c.areaMst {
		area := &c.areaMst[i]
		if area.LandID == kVortexLandID && isVortexArea(int32(area.AreaID)) &&
			!c.vortexHiddenAreas.Contains(int32(area.AreaID)) {
			c.vortexPermits.Areas.Insert(int32(area.AreaID))
		}
	}

	keyed := func(dungeonID int32) bool {
		for i := range c.initrsp.DungeonKeys {
			if int32(c.initrsp.DungeonKeys[i].DungeonID) == dungeonID {
				return true
			}
		}
		return false
	}

	// Extension X6: the days of server/vortex.json (nil without a file: nothing changes).
	fileDays := s.applyVortexOverride(isVortexArea, keyed)

	for i := range c.dungeonMst {
		dungeon := &c.dungeonMst[i]
		dungeonID := int32(dungeon.DungeonID)
		if dungeon.LandID != kVortexLandID || !isVortexArea(int32(dungeon.AreaID)) {
			continue
		}
		// A hidden area has no tile: nothing in it is reachable.
		if c.vortexHiddenAreas.Contains(int32(dungeon.AreaID)) {
			continue
		}
		// The area is permitted even for a dungeon of the rotation: only the dungeon's
		// tile comes and goes.
		c.vortexPermits.Areas.Insert(int32(dungeon.AreaID))

		// An always-open dungeon keeps its banner but loses its day.
		var dayMask uint8
		if mask, ok := fileDays[dungeonID]; ok {
			dayMask = mask
		} else if !c.serverConfig.VortexAlwaysOpenDungeons.Contains(dungeonID) {
			dayMask = vortexDayMaskFromBanner(dungeon.RoomAsset)
		}

		// A dungeon opened by a DungeonKey is emitted by UserInfo, which alone knows
		// whether the window is open.
		dungeonKeyed := keyed(dungeonID)

		// Outside the rotation: permanently open.
		if dayMask == 0 && !dungeonKeyed {
			c.vortexPermits.Dungeons.Insert(dungeonID)
		}

		missionIDs, hasMissions := c.missionsByDungeon.Get(dungeonID)

		// Identical to the C++: keyGated is the same test as dungeonKeyed.
		keyGated := keyed(dungeonID)

		place := func(permits *TopologyPermits, missionID int32) {
			// Every mission reachable in the Vortex, whatever its lock
			// (daily task VV).
			c.vortexMissions.Insert(missionID)
			if keyGated {
				permits.KeyGatedMissions.Insert(missionID)
				return
			}
			if need, ok := c.missionNeeds.Get(missionID); ok && len(need) > 0 {
				permits.GatedMissions.Emplace(missionID, need)
			} else {
				permits.Missions.Insert(missionID)
			}
		}

		// A dungeon none of whose missions is open yet waits with them.
		holdIfLocked := func(permits *TopologyPermits) {
			if !hasMissions || len(missionIDs) == 0 || !permits.Dungeons.Contains(dungeonID) {
				return
			}
			for _, id := range missionIDs {
				if !permits.GatedMissions.Contains(id) {
					return
				}
			}
			permits.Dungeons.Erase(dungeonID)
			permits.GatedDungeons.Emplace(dungeonID, missionIDs)
		}

		if dayMask == 0 {
			for _, missionID := range missionIDs {
				place(&c.vortexPermits, missionID)
			}
			holdIfLocked(&c.vortexPermits)
			continue
		}

		for day := range c.vortexDayPermits {
			if dayMask&(1<<day) == 0 {
				continue
			}
			permits := &c.vortexDayPermits[day]
			if !dungeonKeyed {
				permits.Dungeons.Insert(dungeonID)
			}
			for _, missionID := range missionIDs {
				place(permits, missionID)
			}
			holdIfLocked(permits)
		}
	}

	// Saturday and Sunday open all the weekday dungeons when the operator asks for it.
	if c.serverConfig.VortexWeekendOpensAll {
		for day := 5; day < len(c.vortexDayPermits); day++ {
			for weekday := 0; weekday < 5; weekday++ {
				for _, id := range c.vortexDayPermits[weekday].Dungeons.Values() {
					c.vortexDayPermits[day].Dungeons.Insert(id)
				}
				for _, id := range c.vortexDayPermits[weekday].Missions.Values() {
					c.vortexDayPermits[day].Missions.Insert(id)
				}
			}
		}
	}

	if !c.vortexPermits.Areas.Empty() {
		c.vortexPermits.Lands.Insert(kVortexLandID)
	}

	s.info(fmt.Sprintf("ServerCache: Vortex permits — %d land(s), %d area(s), %d always-open dungeon(s), %d always-open mission(s)",
		c.vortexPermits.Lands.Len(), c.vortexPermits.Areas.Len(), c.vortexPermits.Dungeons.Len(), c.vortexPermits.Missions.Len()))

	dayNames := [7]string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	for day := range c.vortexDayPermits {
		suffix := ""
		if c.serverConfig.VortexWeekendOpensAll && day >= 5 {
			suffix = "  (weekend-opens-all)"
		}
		s.info(fmt.Sprintf("ServerCache: Vortex rotation %s — %d dungeon(s), %d mission(s)%s",
			dayNames[day], c.vortexDayPermits[day].Dungeons.Len(), c.vortexDayPermits[day].Missions.Len(), suffix))
	}
}

// loadTail: shop and help, handler tables, summon categories and daily tasks.
func (s *setup) loadTail() error {
	c := s.c
	var err error
	if c.shopItemMst, err = loadMstCache[packets.ShopItemMst](s, "shop_item_mst.json", keyShopItemMst); err != nil {
		return err
	}
	if c.medalMst, err = loadMstCache[packets.MedalMst](s, "medal_mst.json", keyMedalMst); err != nil {
		return err
	}
	if c.helpDetailMst, err = loadMstCache[packets.HelpDetailMst](s, "help_detail_mst.json", keyHelpDetailMst); err != nil {
		return err
	}
	if c.pvpFixedSettingMst, err = loadMstCache[packets.PvpFixedSettingMst](s, "pvp_fixed_setting_mst.json", keyPvpFixedSettingMst); err != nil {
		return err
	}

	// gacha_info_mst.json is deliberately NOT loaded: GachaInfoMst is the RESPONSE shape (12
	// fields) served by GachaArchiver; the file has 23 columns and a strict read would fail.

	if c.unitSelectorGacha, err = loadMstCache[packets.UnitSelectorGachaMst](s, "unit_selector_gacha_ticket_mst.json", keyUnitSelectorGachaMst); err != nil {
		return err
	}
	// Identical to the C++: mission_mst.json is reread in full here (the index block above
	// keeps only indexes from it).
	if c.missionMst, err = loadMstCache[packets.MissionMst](s, "mission_mst.json", keyMissionMst); err != nil {
		return err
	}
	if c.eventTokenMst, err = loadMstCache[packets.EventTokenInfo](s, "event_token_mst.json", keyEventTokenInfo); err != nil {
		return err
	}

	// GachaList: only the categories (banners) are cached; gacha_info comes from GachaArchiver
	// on each request.
	if c.gachaListRsp.GachaCategories, err = loadMstCache[packets.GachaCategory](s, "gacha_category_mst.json", keyGachaCategory); err != nil {
		return err
	}

	r := &c.initrsp
	if r.DailyTaskBonuses, err = loadMst[packets.DailyTaskBonusMst](s, "daily_task_bonus_mst.json"); err != nil {
		return err
	}
	if r.DailyTaskPrizes, err = loadMstCache[packets.DailyTaskPrizeMst](s, "daily_task_prize_mst.json", keyDailyTaskPrizeMst); err != nil {
		return err
	}
	if r.DailyTasks, err = loadMstCache[packets.DailyTaskMst](s, "daily_task_mst.json", keyDailyTaskMst); err != nil {
		return err
	}
	return nil
}
