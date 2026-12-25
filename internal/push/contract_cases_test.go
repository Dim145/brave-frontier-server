package push

// The notifications of the golden test of contract 1 (contract_test.go): every event kind, the
// admin sends of each category, in English and in French. This file compiles against the code
// before contract 2 too: testdata/payload-v1.golden was written from it by that code.

import (
	"strconv"
	"strings"
)

type payloadCase struct {
	name string
	n    Notification
}

func payloadCases() []payloadCase {
	cs := []payloadCase{
		{"gift", GiftNotification("")},
		{"gift-description", GiftNotification("  Ten   gems <for> you & \"friends\"  ")},
		{"campaign", CampaignNotification(42, "", "")},
		{"campaign-title", CampaignNotification(7, "Winter campaign", "")},
		{"friend-request", FriendRequestNotification("Summoner")},
		{"friend-accepted", FriendAcceptedNotification("Élise")},
		{"raid-capture-ours", RaidCaptureNotification(true, 3, 12)},
		{"raid-capture-theirs", RaidCaptureNotification(false, 0, 13)},
		{"raid-boss", RaidBossNotification(14)},
		{"raid-battle", RaidBattleNotification(2)},
		{"raid-rewards", RaidRewardsNotification(3)},
		{"week", WeekNotification(118, "Hall of Ice", []string{"Gate A", "Gate B"})},
		{"week-empty", WeekNotification(119, "", nil)},
		{"server", ServerNotification("Maintenance", "Back at 10:00.")},
		{"restart", RestartNotification()},
		{"long", Notification{Category: Raid, Tag: "g", Title: "t", Body: strings.Repeat("é", 3000)}},
	}
	for i, c := range Categories { // by bit: the names of the categories differ between the two codes
		cs = append(cs, payloadCase{"admin-" + strconv.Itoa(i), Notification{Category: c, Title: "Test", Body: "Hello", Tag: "admin"}})
	}
	return cs
}
