package admincore

import (
	"testing"

	"bfserver/internal/cache"
)

// TestGiftName: what the tables do not know has no name, and nothing panics without a cache.
func TestGiftName(t *testing.T) {
	prev := cache.Instance()
	t.Cleanup(func() { cache.SetInstance(prev) })
	cache.SetInstance(cache.New())
	for _, kind := range []string{"summon_ticket_v2", "selector_ticket", "summoner_arm", "dungeon_key", "medal", "gems", "unit"} {
		for _, id := range []string{"", "x", "99999999999999", "1"} {
			if name, picture := GiftName(kind, id); name != "" || picture != "" {
				t.Errorf("%s %q: %q %q", kind, id, name, picture)
			}
		}
	}
}
