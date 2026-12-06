package gme

import (
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

// TestLevelUp checks the MissionEnd loop, moved as is (batch W4).
func TestLevelUp(t *testing.T) {
	c := cache.New()
	c.InitializeResp().Progression = []packets.UserLevelMst{{Level: 1, Exp: 10}, {Level: 2, Exp: 10}, {Level: 3, Exp: 20}, {Level: 4, Exp: 30}}
	useCache(t, c)

	level, exp := uint32(1), uint32(35)
	if !LevelUp(&level, &exp, 999) || level != 3 || exp != 5 {
		t.Errorf("LevelUp: level %d, exp %d", level, exp)
	}
	// At the cap, nothing remains.
	level, exp = uint32(1), uint32(25)
	if !LevelUp(&level, &exp, 2) || level != 2 || exp != 0 {
		t.Errorf("cap: level %d, exp %d", level, exp)
	}
	// Without a next row: we stop.
	level, exp = uint32(4), uint32(1000)
	if LevelUp(&level, &exp, 999) || level != 4 || exp != 1000 {
		t.Errorf("without a row: level %d, exp %d", level, exp)
	}
}
