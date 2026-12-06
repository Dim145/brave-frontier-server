package events

import (
	"net/url"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// TestItemUnknownToClientE41 (E41 fix) checks that a permanent Bazaar offer, a featured
// event offer and a login calendar prize that give an item the client does not know are
// rejected; nothing is written.
func TestItemUnknownToClientE41(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	t.Cleanup(forge.SetClientItemsForTest("21000"))

	offer := url.Values{"o_token": {"61"}, "o_name": {"Tonic"}, "o_price": {"7"}, "o_limit": {"4"}, "o_type": {"5"}, "o_item_text": {"21010"},
		"o_qty": {"2"}, "op": {"save"}}
	checkPage(t, "Bazaar", b.post("/events/bazaar", "/events/bazaar", offer), 422, "item 21010 unknown to the client")
	n := url.Values{"name": {"Forge"}, "token": {"8"}, "keep": {"1"}, "np_mission_text": {"2002"}, "np_amount": {"5"}, "np_mode": {"daily"},
		"no_name": {"Tonic"}, "no_price": {"3"}, "no_limit": {"2"}, "no_type": {"4"}, "no_item_text": {"21010"}, "no_qty": {"1"}, "op": {"save"}}
	checkPage(t, "event", b.post("/events/event/new", "/events/event/new", n), 422, "item 21010 unknown to the client")
	cal := url.Values{"days": {"2"}, "pd": {"1", "2"}, "pk": {"gem", "item"}, "pi": {"0", "21010"}, "pc": {"1", "2"}, "pn": {"Gem", "Potion"},
		"op": {"save"}}
	checkPage(t, "calendar", b.post("/login-calendar", "/login-calendar", cal), 422, "item 21010 unknown to the client")
	for _, p := range []string{overlay.PathEventExchange, overlay.PathEventRotation, overlay.PathLoginCampaign} {
		if e.read(p) != "" {
			t.Errorf("%s written despite the rejection", p)
		}
	}
	// A known item passes.
	cal["pi"] = []string{"0", "21000"}
	cal.Set("op", "check")
	checkPage(t, "known calendar", b.post("/login-calendar", "/login-calendar", cal), 200, "The server would take this change")
}
