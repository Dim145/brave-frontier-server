package forge

// Extension E59 (docs/intended-deviations.md): the areas that rules.json names keep their
// Vortex tile even when their banners are those of another area. At startup the cache hides
// a Vortex area whose set of dungeon banners is already that of another area (as the C++
// does): every day of a "Paradise of the day" series has the same banner, so only the first
// day could ever show. An area that rules.json opens and closes by name is the calendar's
// business, not a leftover copy.

import (
	"encoding/json"
	"path/filepath"
	"strconv"

	"bfserver/internal/storage"
)

// scheduledAreasHook reads <balance_root>/server/rules.json once, at startup. The cache decides
// then which Vortex tiles exist, before the rules engine starts (LoadRulesAtBoot) and before
// the game tables it checks rules against are complete: only the area ids are read, without
// the engine's checks. nil without a file or for a file that is not JSON.
func scheduledAreasHook() map[int32]bool {
	root := BalanceRoot()
	if root == "" {
		return nil
	}
	b, err := storage.ReadFile(filepath.Join(root, "server", "rules.json"))
	if err != nil || len(b) > kMaxRulesBytes {
		return nil
	}
	return scheduledAreas(b)
}

// scheduledAreas lists the areas named by the windows ("schedules") and the rotation items
// ("rotations", "pool") of a rules.json text; nil when the text is not JSON.
func scheduledAreas(text []byte) map[int32]bool {
	type named struct {
		Areas []json.RawMessage `json:"areas"`
	}
	var f struct {
		Schedules []named `json:"schedules"`
		Rotations []struct {
			Pool []named `json:"pool"`
		} `json:"rotations"`
	}
	if err := json.Unmarshal(text, &f); err != nil {
		return nil
	}
	out := map[int32]bool{}
	add := func(n named) {
		for _, raw := range n.Areas {
			s := string(raw)
			if len(s) >= 2 && s[0] == '"' {
				s = s[1 : len(s)-1]
			}
			if v, err := strconv.ParseInt(s, 10, 32); err == nil && v > 0 {
				out[int32(v)] = true
			}
		}
	}
	for _, n := range f.Schedules {
		add(n)
	}
	for _, r := range f.Rotations {
		for _, n := range r.Pool {
			add(n)
		}
	}
	return out
}
