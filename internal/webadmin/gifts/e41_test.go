package gifts

import (
	"net/url"
	"testing"

	"bfserver/internal/forge"
)

// TestStarterItemUnknownToClientE41 (fix E41) checks that the starter pack rejects an item
// the client does not know.
func TestStarterItemUnknownToClientE41(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	t.Cleanup(forge.SetClientItemsForTest("20000"))
	const path = "/gifts/starter"
	r := b.post(path, path, url.Values{"op": {"save"}, "gems": {"10"}, "zel": {"0"}, "karma": {"0"}, "item0_text": {"21000"}, "item0_n": {"1"}})
	checkPage(t, "rejection", r, 422, "Item 1: item 21000 unknown to the client")
	if e.read("server/starter.json") != "" {
		t.Fatal("a rejection wrote")
	}
}
