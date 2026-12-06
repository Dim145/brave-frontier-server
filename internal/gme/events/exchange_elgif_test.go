package events

import "testing"

// Intended deviation E25: a Bazaar Elgif carries its skill as a sixth field; the other
// offers keep the C++ form ("type:target:quantity:0:0").
func TestExchangeRewardStringElgif(t *testing.T) {
	cases := []struct {
		offer ExchangeOffer
		want  string
	}{
		{ExchangeOffer{RewardType: 6, TargetID: 750003, Quantity: 1}, "6:750003:1:0:0"},
		{ExchangeOffer{RewardType: 4, TargetID: 21010, Quantity: 2}, "4:21010:2:0:0"},
		{ExchangeOffer{RewardType: 6, TargetID: 50792, Quantity: 1, ExtraSkill: 8850008}, "6:50792:1:0:0:8850008"},
		// A skill on an offer that is not a unit (rejected at load time): nothing.
		{ExchangeOffer{RewardType: 4, TargetID: 21010, Quantity: 1, ExtraSkill: 8850008}, "4:21010:1:0:0"},
	}
	for _, c := range cases {
		if got := exchangeRewardString(c.offer); got != c.want {
			t.Errorf("%+v: %q, expected %q", c.offer, got, c.want)
		}
	}
}
