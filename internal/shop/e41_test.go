package shop

import (
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// TestOfferItemUnknownToClientE41 (fix E41) checks that an offer whose content or cost is
// an item the client does not know is rejected (admincore.CheckGiftTarget); the sale
// rejects it too (CheckOfferInput is replayed at purchase).
func TestOfferItemUnknownToClientE41(t *testing.T) {
	t.Cleanup(forge.SetClientItemsForTest("20000"))
	for _, c := range []struct {
		name  string
		edit  func(in *OfferInput)
		field string
	}{
		{"known item", func(in *OfferInput) { in.Rewards = []Line{{Type: "item", ID: "20000", Count: 1}} }, ""},
		{"item unknown to the client", func(in *OfferInput) { in.Rewards = []Line{{Type: "item", ID: "30000", Count: 1}} }, "reward-0"},
		{"sphere unknown to the client", func(in *OfferInput) { in.Rewards = []Line{{Type: "sphere", ID: "30000", Count: 1}} }, "reward-0"},
		{"cost unknown to the client", func(in *OfferInput) { in.Cost = []Line{{Type: CostItem, ID: "30000", Count: 1}} }, "cost-0"},
	} {
		in := basic()
		c.edit(&in)
		_, problems := CheckOfferInput(in)
		switch {
		case c.field == "" && len(problems) > 0:
			t.Errorf("%s: rejected: %v", c.name, problems)
		case c.field != "" && (len(problems) == 0 || problems[0].Field != c.field || !strings.Contains(problems[0].Msg.In("en"), "unknown to the client")):
			t.Errorf("%s: %v, field %q expected", c.name, problems, c.field)
		}
	}
}
