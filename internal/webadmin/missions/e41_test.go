package missions

import (
	"net/url"
	"strconv"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
)

// TestMissionRewardsItemUnknownToClientE41 (fix E41) checks that a mission reward that
// gives an item (types 4, 5 and 7) the client does not know is rejected, without writing;
// a known item passes the dry-run validation.
func TestMissionRewardsItemUnknownToClientE41(t *testing.T) {
	e := newBootEnv(t, nil)
	b := e.owner()
	var ms catalog.Mission
	for _, m := range e.cat.Missions() {
		if m.Land == 1 && m.Name != "" && m.ID > 10 {
			ms = m
			break
		}
	}
	t.Cleanup(forge.SetClientItemsForTest("20000"))
	page := "/missions/rewards/" + strconv.Itoa(int(ms.ID))
	for _, list := range []string{"4:30000:1:0:0", "8:0:1:0:0,5:30000:1:0:0", "7:30000:1:0:0"} {
		r := b.post(page, page, url.Values{"first": {list}, "repeated": {""}, "op": {"save"}})
		checkPage(t, "rejection "+list, r, 422, "Nothing was written", "item 30000 unknown to the client")
	}
	r := b.post(page, page, url.Values{"first": {""}, "repeated": {"4:30000:1:0:0"}, "op": {"save"}})
	checkPage(t, "rejection of the repeated clears", r, 422, "item 30000 unknown to the client")
	if _, ok := e.file("server/mst/mission_mst.json"); ok {
		t.Fatal("a rejected list was written")
	}
	r = b.post(page, page, url.Values{"first": {"4:20000:3:0:0"}, "repeated": {""}, "op": {"check"}})
	checkPage(t, "known item", r, 200, "The server would take this change")
}
