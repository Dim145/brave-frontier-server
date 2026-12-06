package workshop

// The workshop raids (batch AT8b, docs/web/workshop.md § "AT8b"): what the kinds "raid_quest",
// "raid_boss" and "raid_map" share. The tables read are those of the next startup (the image and
// server/mst/raid_*.json); a workshop content not yet published is read from its draft.
//
// What the proof on the emulator showed (2026-11-22, a working file outside the repository
// § 8): the server sends no raid table; in a class's list, the client shows the quests of ITS
// F_RAID_MISSION_MST table that the server's permit names. A new quest, boss or map is therefore
// published on both sides: server rows (server/mst/raid_*.json, merge by key) and client tables
// (server/client_raids.json, extension X21). Their battles and their loot are written in
// server/raids.json (X8). Plain names are shown, except that of a boss part, taken from its
// monster id: a workshop boss takes new monster ids.

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/overlay"
)

// Raid tables and columns (internal/packets/mst_raid_gen.go).
const (
	raidMissionTable   = "raid_mission_mst.json"
	raidPlacementTable = "raid_mission_boss_mst.json"
	raidBossRouteTable = "raid_boss_route_mst.json"
	raidClearTable     = "raid_mission_clear_cnd_mst.json"
	raidHarvestTable   = "raid_mission_point_mst.json"
	raidRouteTable     = "raid_user_route_mst.json"
	raidBossTable      = "raid_boss_mst.json"
	raidPartsTable     = "raid_boss_parts_mst.json"
	raidMapTable       = "raid_map_mst.json"
	raidPointTable     = "raid_point_mst.json"

	colRaidQuest      = "j28VNcUW" // the id of a quest (raid_mission_mst), the quest of a child row
	colRaidQuestName  = "0iAIR2LP"
	colRaidClass      = "7x3pPB2C"
	colRaidMap        = "H9sx5D08" // the map (raid_map_mst), that of a quest or of a point
	colRaidTime       = "qY49LBjw"
	colRaidPlayers    = "KR6JacN8"
	colRaidRequires   = "HSRhkf70"
	colRaidZel        = "Najhr8m6"
	colRaidKarma      = "HTVh8a65"
	colRaidMedals     = "b5yeVr61" // "1:<count>": Brave Medals
	colRaidDesc       = "qp37xTDh"
	colRaidTarget     = "WDUyI85C" // the "Target:" line of the sheet
	colRaidPlacement  = "SP29fLtH" // a boss placement, that of a boss route
	colRaidBoss       = "tA4T0GXB" // a boss (raid_boss_mst), that of a part or of a placement
	colRaidInit       = "i5r7Vjkq"
	colRaidRest       = "E0yfb8eK"
	colRaidBossRoute  = "WB6bsRX9"
	colRaidFrom       = "4vSjr6zw"
	colRaidTo         = "Qf67k1ut"
	colRaidClear      = "FcKX8O65"
	colRaidClearOrder = "XuJL4pc5"
	colRaidClearKind  = "JRqU2bS6"
	colRaidTargets    = "3l52Vq2h"
	colRaidHarvest    = "yx4YL1Ua"
	colRaidRoute      = "E0VbaLr7"
	colRaidRouteCost  = "69vnphig"
	colRaidPoint      = "PV3gH1Yf"
	colRaidPointName  = "f3L8HeKn"
	colRaidMapName    = "0QyCU1dR"
	colRaidBossName   = "K1sM9FtZ"
	colRaidEscape     = "ogFx8s2Y"
	colRaidMonster    = "o49dYfpH"
	colRaidBody       = "7Hf3DnVj"
	colRaidZOrder     = "2gZIRQ7D"

	raidQuestKindID = "raid_quest"
	bossRaidKindID  = "raid_boss"
	raidMapKindID   = "raid_map"

	// kMaxRaidName is the length of a name in server/raids.json (the forge's reader).
	kMaxRaidName = 64
	// kMaxRaidWire is a number in raids.json (HP read as int32 by the client).
	kMaxRaidWire = 2147483647
)

// raidPointCols, raidPartCols are the two-column keys of a map's points and of a boss's parts.
var (
	raidPointCols = []string{colRaidMap, colRaidPoint}
	raidPartCols  = []string{colRaidBoss, colRaidMonster}
)

// raidTable returns a raid table of the next startup, keyed by the column key.
func (e *Env) raidTable(table, key string) (*overlay.MstTable, error) { return e.Table(table, key) }

// raidRowsOf returns the rows of the table whose column col equals v, in table order.
func raidRowsOf(t *overlay.MstTable, col, v string) []overlay.Row {
	var out []overlay.Row
	for _, r := range t.Rows {
		if r.Text(col) == v {
			out = append(out, r)
		}
	}
	return out
}

// raidRow returns the row with key id (nil: absent).
func raidRow(t *overlay.MstTable, id string) overlay.Row {
	r, _ := t.Row(id)
	return r
}

// raidIDs returns the (integer) ids of a table of the next startup and of the client table file.
func (e *Env) raidIDs(table, key string) (map[int64]bool, error) {
	t, err := e.raidTable(table, key)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	add := func(id string) {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out[n] = true
		}
	}
	for _, r := range t.Rows {
		add(r.Text(key))
	}
	for id := range e.clientTableKeys(table) {
		add(id)
	}
	return out, nil
}

// mapPoints returns the points of map id at the next startup or, for a workshop map not yet
// published, those of its template map (a workshop map copies the points of its template).
// False: unknown map.
func (e *Env) mapPoints(id string) (map[string]bool, bool) {
	points, err := e.TableCols(raidPointTable, raidPointCols)
	if err != nil {
		return nil, false
	}
	maps, err := e.raidTable(raidMapTable, colRaidMap)
	if err != nil {
		return nil, false
	}
	src := id
	if raidRow(maps, id) == nil {
		d, ok := e.placeDrafts(raidMapKindID)[id]
		if !ok {
			return nil, false
		}
		src = formOf(d).Get("template")
		if raidRow(maps, src) == nil {
			return nil, false
		}
	}
	out := map[string]bool{}
	for _, r := range raidRowsOf(points, colRaidMap, src) {
		out[r.Text(colRaidPoint)] = true
	}
	return out, true
}

// raidBossKnown reports whether boss id is in raid_boss_mst of the next startup, or is a workshop
// boss. atelier: a workshop draft.
func (e *Env) raidBossKnown(id string) (workshop, ok bool) {
	if _, draft := e.placeDrafts(bossRaidKindID)[id]; draft {
		return true, true
	}
	t, err := e.raidTable(raidBossTable, colRaidBoss)
	if err != nil {
		return false, false
	}
	return false, raidRow(t, id) != nil
}

// raidsFile returns server/raids.json of the overlay (X8), nil if it is absent or does not read.
func (e *Env) raidsFile() *overlay.RaidsFile {
	if e.s.cfg.Overlay == nil {
		return nil
	}
	f, err := e.s.cfg.Overlay.Raids()
	if err != nil || !f.Present {
		return nil
	}
	return f
}

// clipRaidName returns a name held to the 64 bytes of raids.json, cut on a whole character.
func clipRaidName(name string) string {
	if len(name) <= kMaxRaidName {
		return name
	}
	cut := kMaxRaidName
	for cut > 0 && name[cut]&0xC0 == 0x80 {
		cut--
	}
	return name[:cut]
}

// jsonText returns v as compact JSON (without HTML escaping), "" for an empty list.
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" || string(b) == "[]" {
		return ""
	}
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(string(b), `<`, "<"), `>`, ">"), `&`, "&")
}

// numericOrder returns the rows sorted by the integer value of column col (a map's points).
func numericOrder(rows []overlay.Row, col string) []overlay.Row {
	out := slices.Clone(rows)
	slices.SortStableFunc(out, func(a, b overlay.Row) int {
		x, _ := strconv.ParseInt(a.Text(col), 10, 64)
		y, _ := strconv.ParseInt(b.Text(col), 10, 64)
		return int(x - y)
	})
	return out
}

// rowTexts returns row r, all its columns as text.
func rowTexts(r overlay.Row) map[string]string {
	out := make(map[string]string, len(r))
	for col := range r {
		out[col] = r.Text(col)
	}
	return out
}

// raidTextRow returns a row of texts (a copy), ready to publish.
func raidTextRow(m map[string]string) overlay.Row {
	out := make(overlay.Row, len(m))
	for col, v := range m {
		out[col] = v
	}
	return out
}

// RaidDrafts returns the raid quests and bosses the workshop owns (batch AT8b), by id: the content
// number. The "Raids: content" page (AT8a) refuses to write their raids.json entry.
func (s *Service) RaidDrafts(ctx context.Context) (quests, bosses map[int32]int64, err error) {
	quests, bosses = map[int32]int64{}, map[int32]int64{}
	if s == nil || s.cfg.DB == nil {
		return quests, bosses, nil
	}
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range drafts {
		n, err := strconv.ParseInt(d.Ident, 10, 32)
		if err != nil {
			continue
		}
		switch d.Kind {
		case raidQuestKindID:
			quests[int32(n)] = d.ID
		case bossRaidKindID:
			bosses[int32(n)] = d.ID
		}
	}
	return quests, bosses, nil
}
