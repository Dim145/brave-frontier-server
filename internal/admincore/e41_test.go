package admincore

import (
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// TestItemUnknownToClientE41 (fix E41) checks that an item missing from the client's item table
// is rejected as a gift (item, material, sphere), in a campaign, as a cost or content
// (CheckGiftTarget, which the shop calls) and when added to the inventory; a known item
// passes, and removing an unknown item stays allowed. Unreadable table: nothing is
// rejected.
func TestItemUnknownToClientE41(t *testing.T) {
	s, _ := newService(t)
	withTables(t)
	restore := forge.SetClientItemsForTest("20000")
	t.Cleanup(restore)

	unknown := func(err error) bool {
		e := AsError(err)
		return e != nil && e.Code == "unknown_item" && strings.Contains(e.Msg.In("en"), "unknown to the client")
	}
	for _, kind := range []string{"item", "material", "sphere"} {
		if _, err := s.SendGift(ctx, admin, "P1", GiftRequest{Type: kind, ID: "30000"}); !unknown(err) {
			t.Errorf("gift %s unknown to the client: %v", kind, err)
		}
	}
	if _, err := s.SendGift(ctx, admin, "P1", GiftRequest{Type: "item", ID: "20000"}); err != nil {
		t.Errorf("gift of a known item: %v", err)
	}
	if _, problems := CheckCampaign(CampaignInput{Title: "a", Rewards: []CampaignReward{{Type: "sphere", ID: "30000", Count: 1}},
		Target: CampaignTarget{All: true}}); len(problems) != 1 || problems[0].Field != "reward-0" || !strings.Contains(problems[0].Msg.In("en"), "unknown to the client") {
		t.Errorf("campaign: %+v", problems)
	}
	if err := CheckGiftTarget(GiftKind{Code: 4}, "30000"); !unknown(err) {
		t.Errorf("cost in an unknown item (shop): %v", err)
	}
	// The inventory: the addition is rejected, nothing is written; the removal goes through.
	if _, _, err := s.ChangeItem(ctx, admin, "P1", 30000, Change{Delta: i64(1)}, ""); !unknown(err) {
		t.Errorf("adding to the inventory: %v", err)
	}
	if _, _, err := s.ChangeItem(ctx, admin, "P1", 30000, Change{Set: i64(2)}, ""); !unknown(err) {
		t.Errorf("setting to 2 in the inventory: %v", err)
	}
	if _, a, err := s.ChangeItem(ctx, admin, "P1", 30000, Change{Set: i64(0)}, ""); err != nil || a != 0 {
		t.Errorf("setting an unknown item to 0: %d %v", a, err)
	}
	if _, a, err := s.ChangeItem(ctx, admin, "P1", 20000, Change{Delta: i64(1)}, ""); err != nil || a != 1 {
		t.Errorf("adding a known item: %d %v", a, err)
	}
	// Client table unreadable: nothing is rejected.
	forge.SetClientItemsForTest()
	if _, err := s.SendGift(ctx, admin, "P1", GiftRequest{Type: "item", ID: "30000"}); err != nil {
		t.Errorf("unreadable table: %v", err)
	}
}
