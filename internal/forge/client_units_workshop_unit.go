package forge

// Helpers of the creation workshop for the "unit" kind (batch AT5, docs/web/workshop.md):
// what the workshop must know about the client's tables and the frames of an artwork,
// without re-encrypting or rewriting the X9 rules.

import (
	"encoding/json"
	"strings"
)

// ClientTableKeys returns the row keys of a client unit table as the game ships it (the
// .dat parts of the content, without what X9 publishes); file is the server file that
// matches it (unit_mst.json, skill_mst.json, leader_skill_mst.json…). A multi-column key
// is made of their values joined by "\x1f". The parts go through the dry-run validation
// memory (client_units_memo.go). The workshop looks up the taken ids in it (a unit, a
// copied skill). Extension X20 (batch AT6): also dungeon_mst.json and mission_mst.json,
// the client's F_DUNGEON_MST and F_MISSION_MST tables (the ids of a new dungeon or
// mission), and recipe_mst.json, F_RECIPE_MST (the id of a new recipe, batch AT4b).
func ClientTableKeys(src ClientUnitsSource, file string) (map[string]bool, error) {
	if spec, ok := clientPlaceSpecOf(file); ok {
		return clientPlaceKeys(src, spec)
	}
	// Extension X21 (batch AT8b): the client's raid tables (the ids of a new quest, boss,
	// map, and of their child rows).
	if spec, ok := clientRaidSpecOf(file); ok {
		return clientPlaceKeys(src, spec)
	}
	spec, ok := clientTableSpecOf(file)
	if !ok {
		return nil, refuse(file + " is not a unit table nor a dungeon, mission or recipe table of the client.")
	}
	src.memo = true
	versions, err := cuBaseVersions(src)
	if err != nil {
		return nil, err
	}
	_, parts, _, err := cuClientParts(src, spec, versions)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, part := range parts {
		rows, err := part.parsed()
		if err != nil {
			return nil, refuse("The client's " + spec.ID + ": " + err.Error() + ".")
		}
		for _, r := range rows {
			keys[r.key(spec.Key)] = true
		}
	}
	return keys, nil
}

// ImageFrameProblem returns "" if value reads like a frame col of the game rows (the X9
// check for a unit row that corrects its frames: 4 values, 5 with the flag, integers
// except for the summon, positive width and height); otherwise why, in English like X9.
// A column that is not a frame: "".
func ImageFrameProblem(col, value string) string {
	if _, ok := imageFrames[col]; !ok {
		return ""
	}
	raw, err := json.Marshal(map[string]string{col: value})
	if err != nil {
		return "the frame cannot be written"
	}
	return strings.TrimSpace(checkImageFrame(raw, col))
}
