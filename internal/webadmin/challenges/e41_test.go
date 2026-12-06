package challenges

import (
	"net/http"
	"net/url"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// TestRankRewardItemUnknownToClientE41 (fix E41) checks that a Frontier Hunter rank reward
// that gives an item the client does not know is rejected, without writing.
func TestRankRewardItemUnknownToClientE41(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	t.Cleanup(forge.SetClientItemsForTest("20000"))
	const page = "/challenges/frontier-hunter/rewards"
	for _, typ := range []string{"4", "5", "7"} {
		f := url.Values{"id": {"7002"}, "ranking": {"1"}, "place_min": {"1"}, "place_max": {"10"}, "type": {typ}, "target_id": {"21000"},
			"quantity": {"5"}, "param": {" "}, "quote": {"Wow"}, "op": {"save"}}
		checkPage(t, "type "+typ, b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, "item 21000 unknown to the client")
	}
	if e.read(overlay.PathRankRewardMst) != "" {
		t.Fatal("a rejection wrote")
	}
	f := url.Values{"id": {"7002"}, "ranking": {"1"}, "place_min": {"1"}, "place_max": {"10"}, "type": {"4"}, "target_id": {"20000"},
		"quantity": {"5"}, "param": {" "}, "quote": {"Wow"}, "op": {"check"}}
	checkPage(t, "known item", b.post(page+"?line=7002", page, f), http.StatusOK, "The server would take this change")
}
