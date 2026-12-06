package admincore_test

import (
	"slices"
	"testing"

	"bfserver/internal/admincore"
	"bfserver/internal/contentexport"
)

// TestEveryPlayerTableHandled: every table classified as player data (contenus.Tables) is in
// playerTables, deleted with the player or kept with a stated reason, so that the deletion
// and the bf-player/1 export cannot forget a new table (finding PUSH-1). The reverse holds
// too: playerTables names only tables classified as player data.
func TestEveryPlayerTableHandled(t *testing.T) {
	listed := admincore.PlayerTableNames()
	var missing, unclassified, noReason []string
	for name, class := range contentexport.Tables {
		if class != contentexport.ClassPlayer {
			continue
		}
		if !listed[name] {
			missing = append(missing, name)
		} else if !admincore.PlayerTableConsistent(name) {
			noReason = append(noReason, name)
		}
	}
	for name := range listed {
		if contentexport.Tables[name] != contentexport.ClassPlayer {
			unclassified = append(unclassified, name)
		}
	}
	slices.Sort(missing)
	slices.Sort(unclassified)
	slices.Sort(noReason)
	if len(missing) > 0 {
		t.Errorf("player tables missing from playerTables (delete them with the player or keep them with a reason): %v", missing)
	}
	if len(unclassified) > 0 {
		t.Errorf("playerTables names tables not classified as player data in contenus.Tables: %v", unclassified)
	}
	if len(noReason) > 0 {
		t.Errorf("playerTables keeps rows without a reason: %v", noReason)
	}
}
