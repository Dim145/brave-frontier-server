package raid_test

import (
	"strings"
	"testing"

	"bfserver/internal/gme/handlers"
	_ "bfserver/internal/gme/handlers/all" // all handler packages, like cmd/bfserver
)

// TestRaidHandlersRegistered checks that the 41 raid requests are served (no stub), and that
// all handler packages register together without double registration (a panic at startup
// otherwise).
func TestRaidHandlersRegistered(t *testing.T) {
	for _, name := range handlers.Stubs() {
		if strings.HasPrefix(name, "Raid") {
			t.Errorf("raid request still stubbed: %s", name)
		}
	}
	ported := 0
	for _, name := range handlers.Ported() {
		if strings.HasPrefix(name, "Raid") && name != "RaidUpScenarioInfo" {
			ported++
		}
	}
	if ported != 41 {
		t.Fatalf("%d raid requests ported, want 41", ported)
	}
}
