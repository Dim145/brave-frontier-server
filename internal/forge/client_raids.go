package forge

// Go extension (X21, docs/intended-deviations.md; docs/web/workshop.md § "AT8b"):
// <balance_root>/server/client_raids.json, the raid quests, bosses and maps that the
// server has and the client does not.
//
// The finding (proof on the emulator of 2026-11-22, a private study
// § 9 quater): the server sends no raid table; the client shows, in a class's list, the rows
// of ITS F_RAID_MISSION_MST table that the server's permit names. A quest, a boss, a map
// unknown to the client appear and can be played as soon as its F_RAID_* tables carry them
// (rows added at the end of the last part, new version). The server's 14 raid tables have
// the client's columns, in the same order: the server rows are published as they are.
// F_RAID_BATTLE_GROUP_MST is never published: neither the server nor the client needs it for
// a new quest (proof P4), and it weighs 1.17 MB.
//
// The file names the quests, bosses and maps to publish; their rows are those of the server
// tables as startup loads them (the image, then server/mst/raid_*.json):
//   - a map: its raid_map_mst row and its points (raid_point_mst);
//   - a boss: its raid_boss_mst row and its parts (raid_boss_parts_mst);
//   - a quest: its raid_mission_mst row, its boss placements (raid_mission_boss_mst),
//     the routes of these bosses (raid_boss_route_mst), its clear conditions
//     (raid_mission_clear_cnd_mst), its harvest points (raid_mission_point_mst) and its routes
//     (raid_user_route_mst).
// F_RAID_ELEMENTAL_LOCK_MST (which the server does not have): whole rows of the file. The file
// is validated as a whole: a quest absent from the server, already known to the client, on a
// map the client does not know… gets it rejected, and nothing is published. Without a file,
// nothing is read: the previous path.
//
// Removal: removing a quest from the file by hand while a room names it risks
// RAID_QUESTDATA_NULL for the players of the room (the client no longer finds it in its
// table); not tested. The workshop never removes published content.
//
// The published tables go through the X9 hooks (ClientUnitTables, ClientUnitPart), like
// those of X20: Initialize announces them, /mst/ serves them.

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

const (
	// PathClientRaids is the file, relative to the balance root.
	PathClientRaids = "server/client_raids.json"

	kMaxClientRaidsBytes  = 1 << 20
	kMaxClientRaidQuests  = 512
	kMaxClientRaidBosses  = 512
	kMaxClientRaidMaps    = 64
	kMaxClientRaidLocks   = 512
	kClientRaidMaxClass   = 7
	kClientRaidMinClass   = 1
	kClientRaidTargetKill = "2"
	kClientRaidTargetBoss = "1"
)

// Columns of the raid tables (internal/packets/mst_raid_gen.go).
const (
	colRaidMap       = "H9sx5D08" // the map (raid_map_mst), that of a point or of a quest
	colRaidPoint     = "PV3gH1Yf" // the point of a map
	colRaidBoss      = "tA4T0GXB" // the boss (raid_boss_mst), that of a part or of a placement
	colRaidMonster   = "o49dYfpH" // the monster of a boss part
	colRaidBody      = "7Hf3DnVj" // 1: the part is the boss's body
	colRaidPlacement = "SP29fLtH" // the placement of a boss (raid_mission_boss_mst), that of a boss route
	colRaidInit      = "i5r7Vjkq" // the starting point of a placement
	colRaidRest      = "E0yfb8eK" // the rest point of a placement
	colRaidClear     = "FcKX8O65" // a clear condition
	colRaidTargets   = "3l52Vq2h" // its targets "1:<placement>:0" or "2:<monster>:<n>"
	colRaidHarvest   = "yx4YL1Ua" // a harvest point of a quest
	colRaidRoute     = "E0VbaLr7" // a player route
	colRaidBossRoute = "WB6bsRX9" // a boss route
	colRaidFrom      = "4vSjr6zw" // the starting point of a route
	colRaidTo        = "Qf67k1ut" // the end point of a route
	colRaidClass     = "7x3pPB2C" // the class of a quest
)

// raidColumns: the raid columns the validation reads (cuColumns).
var raidColumns = []string{colRaidMap, colRaidPoint, colRaidBoss, colRaidMonster, colRaidBody, colRaidPlacement, colRaidInit,
	colRaidRest, colRaidClear, colRaidTargets, colRaidHarvest, colRaidRoute, colRaidBossRoute, colRaidFrom, colRaidTo, colRaidClass}

// The client tables that X21 publishes: file keys and AES keys found in libgame.so (batch
// 130; a working file outside the repository § 1), replaceable by BF_CLIENT_MST_KEYS.
// raid_boss_parts_mst.json is a local copy of the server's (envelope F_RAID_BOSS_PARTS_MST).
var (
	raidMapSpec          = clientTableSpec{"raid_map_mst.json", "K3H0uzhE", []string{colRaidMap}, "F_RAID_MAP_MST", "39mGIANe", "HMib7V50"}
	raidPointSpec        = clientTableSpec{"raid_point_mst.json", "4XA9m7of", []string{colRaidMap, colRaidPoint}, "F_RAID_POINT_MST", "79MTkNus", "76rVpcGL"}
	raidBossSpec         = clientTableSpec{"raid_boss_mst.json", "0qK4FXpC", []string{colRaidBoss}, "F_RAID_BOSS_MST", "4KAXRjg0", "a4jIgR2T"}
	raidBossPartsSpec    = clientTableSpec{"raid_boss_parts_mst.json", "F_RAID_BOSS_PARTS_MST", []string{colRaidBoss, colRaidMonster}, "F_RAID_BOSS_PARTS_MST", "w8Phatd4", "6de7rGsP"}
	raidMissionSpec      = clientTableSpec{"raid_mission_mst.json", "8J0dh4YZ", []string{colMission}, "F_RAID_MISSION_MST", "f9eHCSc8", "4WbIjfB3"}
	raidMissionBossSpec  = clientTableSpec{"raid_mission_boss_mst.json", "7pJD5tNd", []string{colRaidPlacement}, "F_RAID_MISSION_BOSS_MST", "W3Q62S1F", "yu28TMIo"}
	raidBossRouteSpec    = clientTableSpec{"raid_boss_route_mst.json", "VyDP51hx", []string{colRaidBossRoute}, "F_RAID_BOSS_ROUTE_MST", "z7UiGPQ1", "L4pBaT0q"}
	raidClearSpec        = clientTableSpec{"raid_mission_clear_cnd_mst.json", "9EmPTqn3", []string{colRaidClear}, "F_RAID_MISSION_CLEAR_CND_MST", "Pgnu7d8k", "E81Hkv3g"}
	raidMissionPointSpec = clientTableSpec{"raid_mission_point_mst.json", "6hLn3bBr", []string{colRaidHarvest}, "F_RAID_MISSION_POINT_MST", "gVmh3Lw2", "qga56iME"}
	raidUserRouteSpec    = clientTableSpec{"raid_user_route_mst.json", "maU6riN7", []string{colRaidRoute}, "F_RAID_USER_ROUTE_MST", "2sjB0RvV", "Ny6rB7HV"}
	raidLockSpec         = clientTableSpec{"", "", []string{colMission}, "F_RAID_ELEMENTAL_LOCK_MST", "aIG5sQwe", "VymTrQvy"}
)

// clientRaidSpecs: the X21 client tables, in publication order.
var clientRaidSpecs = []clientTableSpec{raidMapSpec, raidPointSpec, raidBossSpec, raidBossPartsSpec, raidMissionSpec,
	raidMissionBossSpec, raidBossRouteSpec, raidClearSpec, raidMissionPointSpec, raidUserRouteSpec, raidLockSpec}

// clientRaidSpecOf returns the X21 table whose server file is file.
func clientRaidSpecOf(file string) (clientTableSpec, bool) {
	for _, s := range clientRaidSpecs {
		if s.File != "" && s.File == file {
			return s, true
		}
	}
	return clientTableSpec{}, false
}

// ClientRaidsSource is what the X21 validation reads; the same roots as X20 (Overlay: the
// server/mst/<file> override of the validated state, nil: the one of BalanceRoot on disk).
type ClientRaidsSource = ClientPlacesSource

// ---- reading the file ----

type clientRaidsFile struct {
	quests, bosses, maps []string
	locks                []json.RawMessage
}

func parseClientRaids(b []byte) (*clientRaidsFile, error) {
	if len(b) > kMaxClientRaidsBytes {
		return nil, refuse("client_raids.json is " + strconv.Itoa(len(b)) + " bytes; at most 1 MiB is read.")
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, refuse("The file is not a JSON object: {\"format\": 1, \"quests\": [...], \"bosses\": [...], \"maps\": [...], \"elemental_locks\": [...]}.")
	}
	if dec.More() {
		return nil, refuse("The file has text after its JSON object.")
	}
	for name := range top {
		switch name {
		case "format", "quests", "bosses", "maps", "elemental_locks":
		default:
			return nil, refuse("Unknown top-level key \"" + name + "\"; a client_raids.json has format, quests, bosses, maps and elemental_locks.")
		}
	}
	if string(bytes.TrimSpace(top["format"])) != "1" {
		return nil, refuse("format must be 1.")
	}
	f := &clientRaidsFile{}
	for _, l := range []struct {
		name, what string
		max        int
		dst        *[]string
	}{{"quests", "raid quest", kMaxClientRaidQuests, &f.quests}, {"bosses", "raid boss", kMaxClientRaidBosses, &f.bosses},
		{"maps", "raid map", kMaxClientRaidMaps, &f.maps}} {
		raw, ok := top[l.name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, l.dst); err != nil || len(*l.dst) == 0 {
			return nil, refuse(l.name + " must be a non-empty list of " + l.what + " ids written as text ([\"89000\"]).")
		}
		if len(*l.dst) > l.max {
			return nil, refuse(l.name + " lists " + strconv.Itoa(len(*l.dst)) + " " + l.what + "s; at most " + strconv.Itoa(l.max) + " are taken.")
		}
		seen := map[string]bool{}
		for _, id := range *l.dst {
			if !digitID(id) {
				return nil, refuse("\"" + id + "\" is not a " + l.what + " id (digits only, no leading zero).")
			}
			if seen[id] {
				return nil, refuse(upperFirstASCII(l.what) + " " + id + " is listed twice.")
			}
			seen[id] = true
		}
	}
	if raw, ok := top["elemental_locks"]; ok {
		if err := json.Unmarshal(raw, &f.locks); err != nil || len(f.locks) == 0 {
			return nil, refuse("elemental_locks must be a non-empty list of rows of F_RAID_ELEMENTAL_LOCK_MST, written like the client's own rows.")
		}
		if len(f.locks) > kMaxClientRaidLocks {
			return nil, refuse("elemental_locks lists " + strconv.Itoa(len(f.locks)) + " rows; at most " + strconv.Itoa(kMaxClientRaidLocks) + " are taken.")
		}
	}
	if len(f.quests) == 0 && len(f.bosses) == 0 && len(f.maps) == 0 && len(f.locks) == 0 {
		return nil, refuse("The file lists no quest, no boss and no map: quests, bosses or maps must name at least one.")
	}
	return f, nil
}

// digitID: an id written in decimal, with no leading zero, from 1 to 2^31 − 1.
func digitID(id string) bool {
	n, err := strconv.ParseUint(id, 10, 31)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == id
}

// ---- the tables ----

// raidDecoder is the typed cache read of a raid table (loadMstCache).
func raidDecoder[T any, P util.PacketPtr[T]](wrapper string) func([]byte) error {
	return func(text []byte) error {
		_, err := util.DecodeJSONWrapped[T, P](text, wrapper)
		return err
	}
}

var raidDecoders = map[string]func([]byte) error{
	raidMapSpec.File:          raidDecoder[packets.RaidMapMst](raidMapSpec.Wrapper),
	raidPointSpec.File:        raidDecoder[packets.RaidPointMst](raidPointSpec.Wrapper),
	raidBossSpec.File:         raidDecoder[packets.RaidBossMst](raidBossSpec.Wrapper),
	raidBossPartsSpec.File:    raidDecoder[packets.RaidBossPartsMst](raidBossPartsSpec.Wrapper),
	raidMissionSpec.File:      raidDecoder[packets.RaidMissionMst](raidMissionSpec.Wrapper),
	raidMissionBossSpec.File:  raidDecoder[packets.RaidMissionBossMst](raidMissionBossSpec.Wrapper),
	raidBossRouteSpec.File:    raidDecoder[packets.RaidBossRouteMst](raidBossRouteSpec.Wrapper),
	raidClearSpec.File:        raidDecoder[packets.RaidMissionClearCndMst](raidClearSpec.Wrapper),
	raidMissionPointSpec.File: raidDecoder[packets.RaidMissionPointMst](raidMissionPointSpec.Wrapper),
	raidUserRouteSpec.File:    raidDecoder[packets.RaidUserRouteMst](raidUserRouteSpec.Wrapper),
}

// raidTables holds the server tables (rows, in their order, and index by key) and the client
// tables that the validation reads, each one once.
type raidTables struct {
	src      ClientRaidsSource
	versions map[string][2]int32
	server   map[string][]cuRow
	byKey    map[string]map[string]cuRow
	client   map[string]*cpClientTable
}

func (t *raidTables) serverRows(spec clientTableSpec) ([]cuRow, map[string]cuRow, error) {
	if rows, ok := t.server[spec.File]; ok {
		return rows, t.byKey[spec.File], nil
	}
	rows, _, err := cpServerTable(t.src, spec, raidDecoders[spec.File])
	if err != nil {
		return nil, nil, err
	}
	t.server[spec.File] = rows
	t.byKey[spec.File] = cpRowsByKey(rows, spec)
	return rows, t.byKey[spec.File], nil
}

func (t *raidTables) clientTable(spec clientTableSpec) (*cpClientTable, error) {
	if c, ok := t.client[spec.ID]; ok {
		return c, nil
	}
	c, err := cpReadClientTable(t.src, spec, t.versions)
	if err != nil {
		return nil, err
	}
	t.client[spec.ID] = c
	return c, nil
}

// ---- the validation ----

// clientRaids is an accepted file.
type clientRaids struct {
	quests, bosses, maps []string
	locks                int
	tables               []clientTable
}

func (c *clientRaids) infos() []ClientTableInfo {
	out := make([]ClientTableInfo, 0, len(c.tables))
	for _, t := range c.tables {
		info := t.info
		info.Source = PathClientRaids
		out = append(out, info)
	}
	return out
}

// clientRaidsManifest: a table published by hand (the C++ server's channel) gets the file rejected.
func clientRaidsManifest(src ClientRaidsSource, spec clientTableSpec) error {
	for _, root := range append([]string{src.BalanceRoot}, src.AssetRoots...) {
		if root != "" && isRegularFile(filepath.Join(root, "content", spec.ID, "manifest.json")) {
			return refuse("content/" + spec.ID + "/manifest.json already publishes " + spec.ID +
				" by hand; client_raids.json builds on the game's own tables only. Remove one of the two.")
		}
	}
	return nil
}

// raidPublish holds the rows added to each client table, in the order of clientRaidSpecs.
type raidPublish map[string][]json.RawMessage

// add validates the row row (label) of the table spec against the client table: same columns,
// as text, and a key the client does not have yet.
func (p raidPublish) add(t *raidTables, spec clientTableSpec, label string, row cuRow) error {
	client, err := t.clientTable(spec)
	if err != nil {
		return err
	}
	if err := cpCheckRow(label, row.raw, client); err != nil {
		return err
	}
	k := row.key(spec.Key)
	if client.knows(k) {
		return refuse(label + ": the client's " + spec.ID + " already has the row " + keyLabel(k) + "; a published quest, boss or map takes new ids.")
	}
	p[spec.ID] = append(p[spec.ID], row.raw)
	return nil
}

// judgeClientRaids validates the whole file against the server and client tables.
func judgeClientRaids(b []byte, src ClientRaidsSource) (*clientRaids, error) {
	f, err := parseClientRaids(b)
	if err != nil {
		return nil, err
	}
	// The tables published by hand first: the rejection easiest to lift.
	var touched []clientTableSpec
	if len(f.maps) > 0 {
		touched = append(touched, raidMapSpec, raidPointSpec)
	}
	if len(f.bosses) > 0 {
		touched = append(touched, raidBossSpec, raidBossPartsSpec)
	}
	if len(f.quests) > 0 {
		touched = append(touched, raidMissionSpec, raidMissionBossSpec, raidBossRouteSpec, raidClearSpec, raidMissionPointSpec, raidUserRouteSpec)
	}
	if len(f.locks) > 0 {
		touched = append(touched, raidLockSpec)
	}
	for _, spec := range touched {
		if err := clientRaidsManifest(src, spec); err != nil {
			return nil, err
		}
	}
	versions, err := cuBaseVersions(src.units())
	if err != nil {
		return nil, err
	}
	t := &raidTables{src: src, versions: versions, server: map[string][]cuRow{}, byKey: map[string]map[string]cuRow{},
		client: map[string]*cpClientTable{}}
	out := &clientRaids{quests: f.quests, bosses: f.bosses, maps: f.maps, locks: len(f.locks)}
	pub := raidPublish{}

	// The points of each server map (the validation of the quests refers to them).
	mapPoints := map[string]map[string]bool{}
	pointRows := map[string][]cuRow{}
	if len(f.maps) > 0 || len(f.quests) > 0 {
		rows, _, err := t.serverRows(raidPointSpec)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			m := r.cols[colRaidMap]
			if mapPoints[m] == nil {
				mapPoints[m] = map[string]bool{}
			}
			mapPoints[m][r.cols[colRaidPoint]] = true
			pointRows[m] = append(pointRows[m], r)
		}
	}

	// The maps.
	publishedMaps := map[string]bool{}
	if len(f.maps) > 0 {
		_, maps, err := t.serverRows(raidMapSpec)
		if err != nil {
			return nil, err
		}
		clientMaps, err := t.clientTable(raidMapSpec)
		if err != nil {
			return nil, err
		}
		for _, id := range f.maps {
			row, ok := maps[id]
			if !ok {
				return nil, refuse("Raid map " + id + " is not in the server's raid_map_mst; server/mst/raid_map_mst.json must add it first.")
			}
			if clientMaps.knows(id) {
				return nil, refuse("The client already knows raid map " + id + "; listing it publishes nothing.")
			}
			if err := pub.add(t, raidMapSpec, "Raid map "+id+" (its row in the server's raid_map_mst)", row); err != nil {
				return nil, err
			}
			if len(pointRows[id]) == 0 {
				return nil, refuse("Raid map " + id + " has no point in the server's raid_point_mst; server/mst/raid_point_mst.json must add its points.")
			}
			for _, p := range pointRows[id] {
				label := "Point " + p.cols[colRaidPoint] + " of raid map " + id
				if err := pub.add(t, raidPointSpec, label, p); err != nil {
					return nil, err
				}
			}
			publishedMaps[id] = true
		}
	}

	// The bosses.
	publishedBosses := map[string]bool{}
	var serverBosses map[string]cuRow
	if len(f.bosses) > 0 || len(f.quests) > 0 {
		if _, serverBosses, err = t.serverRows(raidBossSpec); err != nil {
			return nil, err
		}
	}
	if len(f.bosses) > 0 {
		partRows, _, err := t.serverRows(raidBossPartsSpec)
		if err != nil {
			return nil, err
		}
		parts := map[string][]cuRow{}
		for _, r := range partRows {
			parts[r.cols[colRaidBoss]] = append(parts[r.cols[colRaidBoss]], r)
		}
		clientBosses, err := t.clientTable(raidBossSpec)
		if err != nil {
			return nil, err
		}
		for _, id := range f.bosses {
			row, ok := serverBosses[id]
			if !ok {
				return nil, refuse("Raid boss " + id + " is not in the server's raid_boss_mst; server/mst/raid_boss_mst.json must add it first.")
			}
			if clientBosses.knows(id) {
				return nil, refuse("The client already knows raid boss " + id + "; listing it publishes nothing.")
			}
			if err := pub.add(t, raidBossSpec, "Raid boss "+id+" (its row in the server's raid_boss_mst)", row); err != nil {
				return nil, err
			}
			bodies := 0
			for _, p := range parts[id] {
				if p.cols[colRaidBody] == "1" {
					bodies++
				}
				if err := pub.add(t, raidBossPartsSpec, "Part "+p.cols[colRaidMonster]+" of raid boss "+id, p); err != nil {
					return nil, err
				}
			}
			if len(parts[id]) == 0 || bodies == 0 {
				return nil, refuse("Raid boss " + id + " needs its parts in the server's raid_boss_parts_mst, one of them its body (" +
					colRaidBody + " 1): the boss battle is built from them.")
			}
			publishedBosses[id] = true
		}
	}

	// The quests.
	publishedQuests := map[string]bool{}
	if len(f.quests) > 0 {
		_, missions, err := t.serverRows(raidMissionSpec)
		if err != nil {
			return nil, err
		}
		clientMissions, err := t.clientTable(raidMissionSpec)
		if err != nil {
			return nil, err
		}
		clientMaps, err := t.clientTable(raidMapSpec)
		if err != nil {
			return nil, err
		}
		clientBosses, err := t.clientTable(raidBossSpec)
		if err != nil {
			return nil, err
		}
		byQuest := func(spec clientTableSpec, col string) (map[string][]cuRow, error) {
			rows, _, err := t.serverRows(spec)
			if err != nil {
				return nil, err
			}
			out := map[string][]cuRow{}
			for _, r := range rows {
				out[r.cols[col]] = append(out[r.cols[col]], r)
			}
			return out, nil
		}
		placements, err := byQuest(raidMissionBossSpec, colMission)
		if err != nil {
			return nil, err
		}
		bossRoutes, err := byQuest(raidBossRouteSpec, colRaidPlacement)
		if err != nil {
			return nil, err
		}
		clears, err := byQuest(raidClearSpec, colMission)
		if err != nil {
			return nil, err
		}
		harvests, err := byQuest(raidMissionPointSpec, colMission)
		if err != nil {
			return nil, err
		}
		routes, err := byQuest(raidUserRouteSpec, colMission)
		if err != nil {
			return nil, err
		}
		for _, id := range f.quests {
			row, ok := missions[id]
			if !ok {
				return nil, refuse("Raid quest " + id + " is not in the server's raid_mission_mst; server/mst/raid_mission_mst.json must add it first.")
			}
			if clientMissions.knows(id) {
				return nil, refuse("The client already knows raid quest " + id + "; listing it publishes nothing.")
			}
			if err := pub.add(t, raidMissionSpec, "Raid quest "+id+" (its row in the server's raid_mission_mst)", row); err != nil {
				return nil, err
			}
			if c, err := strconv.Atoi(row.cols[colRaidClass]); err != nil || c < kClientRaidMinClass || c > kClientRaidMaxClass {
				return nil, refuse("Raid quest " + id + " has the class " + colRaidClass + " \"" + row.cols[colRaidClass] + "\"; a raid class goes from 1 to 7.")
			}
			m := row.cols[colRaidMap]
			if !clientMaps.knows(m) && !publishedMaps[m] {
				return nil, refuse("Raid quest " + id + " is on raid map " + m + ", which the client does not know (F_RAID_MAP_MST) and maps does not publish.")
			}
			points := mapPoints[m]
			onMap := func(label, point string) error {
				if !points[point] {
					return refuse(label + " names point " + point + ", which raid map " + m + " does not have (raid_point_mst).")
				}
				return nil
			}
			placed := map[string]bool{}
			for _, pl := range placements[id] {
				pid := pl.cols[colRaidPlacement]
				label := "Boss placement " + pid + " of raid quest " + id
				boss := pl.cols[colRaidBoss]
				if _, ok := serverBosses[boss]; !ok {
					return nil, refuse(label + " places raid boss " + boss + ", which is not in the server's raid_boss_mst.")
				}
				if !clientBosses.knows(boss) && !publishedBosses[boss] {
					return nil, refuse(label + " places raid boss " + boss + ", which the client does not know (F_RAID_BOSS_MST) and bosses does not publish.")
				}
				for _, p := range []string{pl.cols[colRaidInit], pl.cols[colRaidRest]} {
					if err := onMap(label, p); err != nil {
						return nil, err
					}
				}
				if err := pub.add(t, raidMissionBossSpec, label, pl); err != nil {
					return nil, err
				}
				placed[pid] = true
			}
			for pid := range placed {
				for _, br := range bossRoutes[pid] {
					label := "Boss route " + br.cols[colRaidBossRoute] + " of placement " + pid
					for _, p := range []string{br.cols[colRaidFrom], br.cols[colRaidTo]} {
						if err := onMap(label, p); err != nil {
							return nil, err
						}
					}
					if err := pub.add(t, raidBossRouteSpec, label, br); err != nil {
						return nil, err
					}
				}
			}
			if len(clears[id]) == 0 {
				return nil, refuse("Raid quest " + id + " has no clear condition in the server's raid_mission_clear_cnd_mst: the run could never be won.")
			}
			for _, c := range clears[id] {
				label := "Clear condition " + c.cols[colRaidClear] + " of raid quest " + id
				for _, target := range strings.Split(c.cols[colRaidTargets], ",") {
					fields := strings.Split(target, ":")
					switch {
					case len(fields) == 3 && fields[0] == kClientRaidTargetBoss && placed[fields[1]]:
					case len(fields) == 3 && fields[0] == kClientRaidTargetKill && (fields[1] == "0" || digitID(fields[1])) && digitID(fields[2]):
					default:
						return nil, refuse(label + " has the target \"" + target + "\"; a target is 1:<placement of the quest>:0 (that boss is down) or 2:<monster>:<count> (monsters defeated).")
					}
				}
				if err := pub.add(t, raidClearSpec, label, c); err != nil {
					return nil, err
				}
			}
			for _, h := range harvests[id] {
				label := "Harvest point " + h.cols[colRaidHarvest] + " of raid quest " + id
				if err := onMap(label, h.cols[colRaidPoint]); err != nil {
					return nil, err
				}
				if err := pub.add(t, raidMissionPointSpec, label, h); err != nil {
					return nil, err
				}
			}
			if len(routes[id]) == 0 {
				return nil, refuse("Raid quest " + id + " has no route in the server's raid_user_route_mst: the party could not move.")
			}
			for _, r := range routes[id] {
				label := "Route " + r.cols[colRaidRoute] + " of raid quest " + id
				for _, p := range []string{r.cols[colRaidFrom], r.cols[colRaidTo]} {
					if err := onMap(label, p); err != nil {
						return nil, err
					}
				}
				if err := pub.add(t, raidUserRouteSpec, label, r); err != nil {
					return nil, err
				}
			}
			publishedQuests[id] = true
		}
	}

	// The element locks: whole client rows.
	if len(f.locks) > 0 {
		seen := map[string]bool{}
		for n, raw := range f.locks {
			label := "Row #" + strconv.Itoa(n+1) + " of elemental_locks"
			row, _, _, err := cuParseRow(raw, false)
			if err != nil {
				return nil, refuse(label + " must be an object of text values, like the rows of " + raidLockSpec.ID + ".")
			}
			q := row.cols[colMission]
			switch {
			case !publishedQuests[q]:
				return nil, refuse(label + " is for raid quest \"" + q + "\", which quests does not publish.")
			case seen[q]:
				return nil, refuse("The elemental lock of raid quest " + q + " is listed twice.")
			}
			seen[q] = true
			if err := pub.add(t, raidLockSpec, label, row); err != nil {
				return nil, err
			}
		}
	}

	for _, spec := range clientRaidSpecs {
		if rows := pub[spec.ID]; len(rows) > 0 {
			client, err := t.clientTable(spec)
			if err != nil {
				return nil, err
			}
			out.tables = append(out.tables, client.publish(rows, nil))
		}
	}
	return out, nil
}

// ---- dry-run verdict ----

// ClientRaidsVerdict is the dry-run verdict on server/client_raids.json.
type ClientRaidsVerdict struct {
	Error                string
	Quests, Bosses, Maps []string
	Locks                int
	Tables               []ClientTableInfo
}

// ValidateClientRaids returns the verdict server/client_raids.json would get at startup on
// these bytes, without recording anything.
func ValidateClientRaids(b []byte, src ClientRaidsSource) ClientRaidsVerdict {
	src.memo = true
	c, err := judgeClientRaids(b, src)
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			return ClientRaidsVerdict{Error: r.msg}
		}
		return ClientRaidsVerdict{Error: "The file could not be judged: " + err.Error()}
	}
	return ClientRaidsVerdict{Quests: c.quests, Bosses: c.bosses, Maps: c.maps, Locks: c.locks, Tables: c.infos()}
}

// ---- startup ----

// ClientRaidsStatus is what startup did with server/client_raids.json.
type ClientRaidsStatus struct {
	Present, Applied     bool
	Sha256, Error        string
	Quests, Bosses, Maps []string
	Locks                int
	Tables               []ClientTableInfo
}

var clientRaidsState struct {
	sync.Mutex
	loaded  bool
	status  ClientRaidsStatus
	applied *clientRaids
}

// clientRaidsLoad serializes the startup load.
var clientRaidsLoad sync.Mutex

// GetClientRaidsStatus returns the report on client_raids.json at the last startup.
func GetClientRaidsStatus() ClientRaidsStatus {
	clientRaidsState.Lock()
	defer clientRaidsState.Unlock()
	return clientRaidsState.status
}

// resetClientRaidsForTest forgets the accepted file (ResetClientUnitsForTest calls it).
func resetClientRaidsForTest() {
	clientRaidsState.Lock()
	defer clientRaidsState.Unlock()
	clientRaidsState.loaded, clientRaidsState.status, clientRaidsState.applied = false, ClientRaidsStatus{}, nil
}

// clientRaidsNote is the cache's MergedMstText hook (hooks.go); on the first load of a raid
// table, the file is read (mst_root is then known).
func clientRaidsNote(mstRoot, file string) {
	if !strings.HasPrefix(file, "raid_") {
		return
	}
	LoadClientRaidsAtBoot(mstRoot)
}

// LoadClientRaidsAtBoot reads <balance_root>/server/client_raids.json once and records the
// report. Without a root or without a file: nothing is read or logged.
func LoadClientRaidsAtBoot(mstRoot string) {
	clientRaidsLoad.Lock()
	defer clientRaidsLoad.Unlock()
	clientRaidsState.Lock()
	done := clientRaidsState.loaded
	clientRaidsState.Unlock()
	if done {
		return
	}
	var status ClientRaidsStatus
	var applied *clientRaids
	defer func() {
		clientRaidsState.Lock()
		clientRaidsState.loaded, clientRaidsState.status, clientRaidsState.applied = true, status, applied
		clientRaidsState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, filepath.FromSlash(PathClientRaids))
	if !isRegularFile(path) {
		return
	}
	status.Present = true
	const kept = " Nothing is published to the client: the raid quests it does not know stay out of its lists."
	b, err := storage.ReadFile(path)
	if err != nil {
		status.Error = "The file could not be read: " + err.Error() + "."
		logger().Warn("forge: client_raids.json REJECTED: " + status.Error + kept)
		return
	}
	status.Sha256 = Sha256Hex(b)
	c, err := judgeClientRaids(b, ClientRaidsSource{MstRoot: mstRoot, AssetRoots: ClientAssetRoots(), BalanceRoot: root})
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			status.Error = r.msg
		} else {
			status.Error = "The file could not be judged: " + err.Error()
		}
		logger().Warn("forge: client_raids.json REJECTED: " + status.Error + kept)
		return
	}
	applied = c
	status.Applied, status.Quests, status.Bosses, status.Maps, status.Locks, status.Tables = true, c.quests, c.bosses, c.maps, c.locks, c.infos()
	var names []string
	for _, t := range status.Tables {
		names = append(names, t.ID+" v"+strconv.Itoa(int(t.Version))+" (+"+strconv.Itoa(t.Added)+")")
	}
	logger().Info("forge: client_raids.json taken: " + strconv.Itoa(len(c.quests)) + " quest(s), " +
		strconv.Itoa(len(c.bosses)) + " boss(es), " + strconv.Itoa(len(c.maps)) + " map(s), " + strconv.Itoa(c.locks) +
		" elemental lock(s); " + strconv.Itoa(len(c.tables)) + " client table(s) published: " + strings.Join(names, ", "))
}

// clientRaidTables returns the tables the accepted file has published (ClientUnitTables adds
// them to its own).
func clientRaidTables() []ClientTableInfo {
	clientRaidsState.Lock()
	defer clientRaidsState.Unlock()
	if clientRaidsState.applied == nil {
		return nil
	}
	return clientRaidsState.applied.infos()
}

// clientRaidPart returns a part of a table the accepted file has published (ClientUnitPart).
func clientRaidPart(name string) (data []byte, file string, ok bool) {
	clientRaidsState.Lock()
	defer clientRaidsState.Unlock()
	if clientRaidsState.applied == nil {
		return nil, "", false
	}
	return tablePart(clientRaidsState.applied.tables, name)
}
