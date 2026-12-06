// Package campaign ports the game handlers of the "campaigns (Grand Quest)" domain
// (gme/handlers in the C++ server).
//
// Each handler registers itself from init() and thereby replaces its stub (see
// internal/gme/handlers/README.md). One Go file per C++ file:
//   - CampaignStart.cpp (campaign_start.go): CampaignStart
//   - CampaignMissionGet.cpp (campaign_mission_get.go): CampaignMissionGet
//   - CampaignDeckGet.cpp (campaign_deck_get.go): CampaignDeckGet
//   - CampaignBattleStart.cpp (campaign_battle_start.go): CampaignBattleStart
//   - CampaignBattleEnd.cpp (campaign_battle_end.go): CampaignBattleEnd
//   - CampaignReceipt.cpp (campaign_receipt.go): CampaignReceipt (Serial Code screen: SANDBOX,
//     AUTOSELL)
//   - CampaignEnd.cpp (campaign_end.go): CampaignEnd
//   - CampaignEdit.cpp (campaign_edit.go): CampaignDeckEdit, CampaignItemEdit, CampaignSave,
//     CampaignRestart
//
// The helpers of gme/common/Campaign.hpp are in internal/gme/mission (campaign.go).
package campaign
