package forge

// Go extension (X20, docs/intended-deviations.md; docs/web/workshop.md § "AT6"):
// <balance_root>/server/client_places.json, the dungeons, missions and recipes that the
// server has and the client does not.
//
// The finding (proof on the emulator of 2026-11-21, a private study
// § 9 ter): a mission or a dungeon unknown to the client appears and can be played as soon as
// its F_MISSION_MST and F_DUNGEON_MST tables carry them (lines added at the end of the last
// part, new version) and the server permits them. The row's plain-text names are displayed.
// A new area only needs an area_mst row on the server (UserInfo carries it): no client table
// here.
//
// The file names the dungeons and missions to publish; their rows are those of the server
// tables as startup loads them (the image, then server/mst/dungeon_mst.json and
// mission_mst.json), published as they are: the client's columns are the server's, in the
// same order (survey of 2026-11-21). The lands (F_LAND_MST, which the server does not have)
// are whole rows of the file. The file is validated as a whole: a dungeon absent from the
// server, already known to the client, in an unknown area… gets it rejected, and nothing is
// published. Without a file, nothing is read: the previous path.
//
// The recipes (batch AT4b, proof on the emulator of 2026-11-22): the client reads the recipes of the synthesis screen from its
// F_RECIPE_MST table, not from the recipe_mst that Initialize sends. A recipe named in recipes
// is published there in the same way: its recipe_mst row from the server (the ten columns, in
// the same order) at the end of the single part.
//
// The published tables go through the X9 hooks (ClientUnitTables, ClientUnitPart):
// Initialize announces them, /mst/ serves them.

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

const (
	// PathClientPlaces is the file, relative to the balance root.
	PathClientPlaces = "server/client_places.json"

	kMaxClientPlacesBytes   = 1 << 20
	kMaxClientPlaceDungeons = 512
	kMaxClientPlaceMissions = 4096
	kMaxClientPlaceLands    = 16
	kMaxClientPlaceRecipes  = 512
)

// Columns of the place tables.
const (
	colDungeon = "MHx05sXt" // the dungeon id (dungeon_mst), the dungeon of a mission (mission_mst)
	colMission = "j28VNcUW" // the mission id
	colArea    = "VjCY7rX4" // the area
	colLand    = "9C64Qwe0" // the land
	colRecipe  = "4HqhTf3a" // the recipe id (recipe_mst)
)

// The client tables that X20 publishes: file keys and AES keys found in libgame.so
// (a working file outside the repository), replaceable by BF_CLIENT_MST_KEYS.
// F_LAND_MST has no server table: its rows come from the file.
var (
	clientDungeonSpec = clientTableSpec{"dungeon_mst.json", "01pzrTCm", []string{colDungeon}, "F_DUNGEON_MST", "B57MJYoF", "w5W8RPSG"}
	clientMissionSpec = clientTableSpec{"mission_mst.json", "oXeC1Ak9", []string{colMission}, "F_MISSION_MST", "4gA3WCQX", "y1hZzE74"}
	clientLandSpec    = clientTableSpec{"", "", []string{colLand}, "F_LAND_MST", "1M65tIPz", "drCPNM10"}
	// clientRecipeSpec: the recipes (batch AT4b); AES key found like the others
	// (cles-tables-client.json), proven by the hand-rebuilt table of the proof.
	clientRecipeSpec = clientTableSpec{"recipe_mst.json", "8f0bCciN", []string{colRecipe}, "F_RECIPE_MST", "3TM68IaF", "na7Wb8u1"}
	// serverAreaSpec: the server's area_mst, read to validate a dungeon's area (no client
	// table: UserInfo sends the areas).
	serverAreaSpec = clientTableSpec{File: "area_mst.json", Wrapper: "3SG2wX0R", Key: []string{colArea}}
)

// clientPlaceSpecs: the X20 client tables, in publication order.
var clientPlaceSpecs = []clientTableSpec{clientDungeonSpec, clientMissionSpec, clientLandSpec, clientRecipeSpec}

// clientPlaceSpecOf returns the X20 table whose server file is file (dungeon_mst.json,
// mission_mst.json, recipe_mst.json).
func clientPlaceSpecOf(file string) (clientTableSpec, bool) {
	for _, s := range clientPlaceSpecs {
		if s.File != "" && s.File == file {
			return s, true
		}
	}
	return clientTableSpec{}, false
}

// ClientPlacesSource is what the X20 validation reads, all through internal/storage.
type ClientPlacesSource struct {
	// MstRoot: the image's server tables, including version_info_mst.json.
	MstRoot string
	// AssetRoots: the content roots; the client tables are <root>/mst/Ver<N>_<key>[_i].dat.
	AssetRoots []string
	// BalanceRoot: the overlay ("": none). A table published by hand under content/<TABLE>/
	// gets the file rejected.
	BalanceRoot string
	// Overlay: the server/mst/<file> override of the validated state (present false: absent);
	// nil: the one of BalanceRoot, on disk (startup). The admin passes the proposed state
	// there: a publication that adds a dungeon to dungeon_mst and names it here is validated
	// in one go.
	Overlay func(file string) (data []byte, present bool, err error)
	// memo: the tables read go through the dry-run validation memory (client_units_memo.go).
	memo bool
}

func (s ClientPlacesSource) units() ClientUnitsSource {
	return ClientUnitsSource{MstRoot: s.MstRoot, AssetRoots: s.AssetRoots, BalanceRoot: s.BalanceRoot, memo: s.memo}
}

// ---- reading the file ----

type clientPlacesFile struct {
	dungeons, missions, recipes []string
	lands                       []json.RawMessage
}

// parseClientPlaces checks the shape of the file, without reading anything else.
func parseClientPlaces(b []byte) (*clientPlacesFile, error) {
	if len(b) > kMaxClientPlacesBytes {
		return nil, refuse("client_places.json is " + strconv.Itoa(len(b)) + " bytes; at most 1 MiB is read.")
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, refuse("The file is not a JSON object: {\"format\": 1, \"dungeons\": [...], \"missions\": [...], \"lands\": [...], \"recipes\": [...]}.")
	}
	if dec.More() {
		return nil, refuse("The file has text after its JSON object.")
	}
	for name := range top {
		if name != "format" && name != "dungeons" && name != "missions" && name != "lands" && name != "recipes" {
			return nil, refuse("Unknown top-level key \"" + name + "\"; a client_places.json has format, dungeons, missions, lands and recipes.")
		}
	}
	if string(bytes.TrimSpace(top["format"])) != "1" {
		return nil, refuse("format must be 1.")
	}
	f := &clientPlacesFile{}
	for _, l := range []struct {
		name, what string
		max        int
		dst        *[]string
	}{{"dungeons", "dungeon", kMaxClientPlaceDungeons, &f.dungeons}, {"missions", "mission", kMaxClientPlaceMissions, &f.missions},
		{"recipes", "recipe", kMaxClientPlaceRecipes, &f.recipes}} {
		raw, ok := top[l.name]
		if !ok {
			continue
		}
		if err := json.Unmarshal(raw, l.dst); err != nil || len(*l.dst) == 0 {
			return nil, refuse(l.name + " must be a non-empty list of " + l.what + " ids written as text ([\"970000\"]).")
		}
		if len(*l.dst) > l.max {
			return nil, refuse(l.name + " lists " + strconv.Itoa(len(*l.dst)) + " " + l.what + "s; at most " + strconv.Itoa(l.max) + " are taken.")
		}
		seen := map[string]bool{}
		for _, id := range *l.dst {
			if n, err := strconv.ParseUint(id, 10, 31); err != nil || n == 0 || strconv.FormatUint(n, 10) != id {
				return nil, refuse("\"" + id + "\" is not a " + l.what + " id (digits only, no leading zero).")
			}
			if seen[id] {
				return nil, refuse(upperFirstASCII(l.what) + " " + id + " is listed twice.")
			}
			seen[id] = true
		}
	}
	if raw, ok := top["lands"]; ok {
		if err := json.Unmarshal(raw, &f.lands); err != nil || len(f.lands) == 0 {
			return nil, refuse("lands must be a non-empty list of rows of F_LAND_MST, written like the client's own rows.")
		}
		if len(f.lands) > kMaxClientPlaceLands {
			return nil, refuse("lands lists " + strconv.Itoa(len(f.lands)) + " lands; at most " + strconv.Itoa(kMaxClientPlaceLands) + " are taken.")
		}
	}
	if len(f.dungeons) == 0 && len(f.missions) == 0 && len(f.lands) == 0 && len(f.recipes) == 0 {
		return nil, refuse("The file lists no dungeon, no mission, no land and no recipe: dungeons, missions, lands or recipes must name at least one.")
	}
	return f, nil
}

func upperFirstASCII(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// ---- the tables ----

// cpServerTable returns a server table as startup loads it: the image, merged with its
// server/mst/<file> override when it is accepted (MergedMstText, then the typed read of the
// cache, loadMstCache); rejected or unreadable once merged, the image (like the cache).
// decode: the typed read of the cache.
func cpServerTable(src ClientPlacesSource, spec clientTableSpec, decode func([]byte) error) ([]cuRow, []string, error) {
	base, err := storage.ReadFile(filepath.Join(src.MstRoot, spec.File))
	if err != nil {
		return nil, nil, refuse("The game's own " + spec.File + " could not be read: " + errnoText(err) + ".")
	}
	var over []byte
	present := false
	if src.Overlay != nil {
		if over, present, err = src.Overlay(spec.File); err != nil {
			return nil, nil, refuse("server/mst/" + spec.File + " could not be read: " + err.Error() + ".")
		}
	} else if src.BalanceRoot != "" {
		if path := filepath.Join(src.BalanceRoot, "server", "mst", spec.File); isRegularFile(path) {
			if over, err = readOverlayBytes(path); err == nil {
				present = true
			}
		}
	}
	if present && len(over) <= kMaxOverlayBytes {
		if text, ok := cpMerged(spec.File, base, over, decode, src.memo); ok {
			return cuServerRowsOf(text, spec, src.memo)
		}
	}
	return cuServerRowsOf(base, spec, src.memo)
}

// cpMerged returns the base table merged with the over override, if the merge is accepted and
// reads.
func cpMerged(file string, base, over []byte, decode func([]byte) error, memo bool) ([]byte, bool) {
	var key [32]byte
	if memo {
		h := sha256.New()
		h.Write([]byte("merged\x00" + file + "\x00"))
		h.Write(base)
		h.Write([]byte{0})
		h.Write(over)
		h.Sum(key[:0])
		cuMemo.Lock()
		m, ok := cuMemo.merged[key]
		if ok {
			cuMemo.hits++
			cuMemoTouch()
		}
		cuMemo.Unlock()
		if ok {
			return m.text, m.ok
		}
	}
	var status MstStatus
	text, err := mergeMst(base, over, file, &status)
	ok := err == nil && decode([]byte(text)) == nil
	out := []byte(text)
	if !ok {
		out = nil
	}
	if memo {
		cuMemo.Lock()
		cuMemo.misses++
		cuMemoTouch()
		cuMemo.merged[key] = cuMergedText{text: out, ok: ok}
		cuMemo.Unlock()
	}
	return out, ok
}

func decodeDungeons(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.DungeonMst](text, clientDungeonSpec.Wrapper)
	return err
}

func decodeMissions(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.MissionMst](text, clientMissionSpec.Wrapper)
	return err
}

func decodeRecipes(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.ReceipeMst](text, clientRecipeSpec.Wrapper)
	return err
}

func decodeAreas(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.AreaMst](text, serverAreaSpec.Wrapper)
	return err
}

// cpClientTable is a client table as the game ships it (its .dat parts), without the check
// on tables published by hand of X9 (X20 states its own, for the tables it publishes).
type cpClientTable struct {
	spec    clientTableSpec
	files   []string
	parts   []*cuPart
	version int32
	names   []string // the columns of its first row, sorted
	where   map[string][2]int
	rows    map[string]cuRow
	total   int
}

func cpReadClientTable(src ClientPlacesSource, spec clientTableSpec, versions map[string][2]int32) (*cpClientTable, error) {
	vc, ok := versions[spec.ID]
	if !ok {
		return nil, refuse("version_info_mst.json has no " + spec.ID + " row, so the client's table cannot be found.")
	}
	t := &cpClientTable{spec: spec, version: vc[0], where: map[string][2]int{}, rows: map[string]cuRow{}}
	for i := int32(1); i <= vc[1]; i++ {
		name := mstPartFileName(t.version, spec.FileKey, i, vc[1])
		path := ""
		for _, root := range src.AssetRoots {
			if p := filepath.Join(root, "mst", name); isRegularFile(p) {
				path = p
				break
			}
		}
		if path == "" {
			return nil, refuse("The client's " + spec.ID + " part mst/" + name + " is not in the game content.")
		}
		blob, err := storage.ReadFile(path)
		if err != nil {
			return nil, refuse("The client's " + spec.ID + " part mst/" + name + " could not be read: " + errnoText(err) + ".")
		}
		part, err := cuClientPartOf(blob, spec.key(), src.memo)
		if err != nil {
			return nil, refuse("The client's " + spec.ID + " part mst/" + name + " could not be decoded: " + err.Error() + ".")
		}
		rows, err := part.parsed()
		if err != nil {
			return nil, refuse("The client's " + spec.ID + " part " + strconv.Itoa(int(i)) + ": " + err.Error() + ".")
		}
		for j, r := range rows {
			k := r.key(spec.Key)
			t.where[k] = [2]int{int(i - 1), j}
			t.rows[k] = r
		}
		if t.names == nil && len(part.raws) > 0 {
			if _, names, _, err := cuParseRow(part.raws[0], true); err == nil {
				t.names = names
			}
		}
		t.total += len(rows)
		t.files = append(t.files, path)
		t.parts = append(t.parts, part)
	}
	if t.names == nil {
		return nil, refuse("The client's " + spec.ID + " has no rows.")
	}
	return t, nil
}

func (t *cpClientTable) knows(id string) bool { _, ok := t.rows[id]; return ok }

// publish returns the published table with the added rows on top, at the end of the last
// part, and the replaced rows (by key, intended deviation E48) put in place of the client's,
// in their part; the version is drawn from the content, like X9's (the same rows keep their
// number from one startup to the next; other rows get another one, which the client
// downloads).
func (t *cpClientTable) publish(added []json.RawMessage, replaced map[string]json.RawMessage) clientTable {
	sum := sha256.New()
	sum.Write([]byte(t.spec.ID + "\x00" + strconv.Itoa(int(t.version)) + "\x00"))
	for _, r := range added {
		sum.Write(r)
		sum.Write([]byte{0})
	}
	for _, k := range slices.Sorted(maps.Keys(replaced)) {
		sum.Write([]byte("=" + k + "\x00"))
		sum.Write(replaced[k])
		sum.Write([]byte{0})
	}
	v := int32(1000000 + binary.BigEndian.Uint32(sum.Sum(nil)[:4])%9000000)
	parts := make([][]json.RawMessage, len(t.parts))
	for k, raw := range replaced {
		at := t.where[k]
		if parts[at[0]] == nil {
			parts[at[0]] = slices.Clone(t.parts[at[0]].raws)
		}
		parts[at[0]][at[1]] = raw
	}
	lastAt := len(t.parts) - 1
	rebuilt := map[int][]byte{}
	for i, raws := range parts {
		if raws != nil && i != lastAt {
			rebuilt[i] = cuEncryptPart(raws, t.spec.key())
		}
	}
	last := parts[lastAt]
	if last == nil {
		last = slices.Clone(t.parts[lastAt].raws)
	}
	last = append(last, added...)
	return clientTable{
		info: ClientTableInfo{ID: t.spec.ID, Version: v, Base: t.version, FileCount: int32(len(t.parts)),
			RecordNum: int32(t.total + len(added)), Added: len(added), FileKey: t.spec.FileKey},
		fileKey: t.spec.FileKey, baseFiles: t.files, rebuilt: rebuilt, last: cuEncryptPart(last, t.spec.key()),
	}
}

// cpDungeonPlacementDiffers: the server row puts the dungeon in another area or another
// land than the client's does (E48).
func cpDungeonPlacementDiffers(server, client cuRow) bool {
	return server.cols[colArea] != client.cols[colArea] || server.cols[colLand] != client.cols[colLand]
}

// cpRowsByKey returns the rows of a server table, by key (the first one wins, like the
// cache indexes).
func cpRowsByKey(rows []cuRow, spec clientTableSpec) map[string]cuRow {
	out := make(map[string]cuRow, len(rows))
	for _, r := range rows {
		k := r.key(spec.Key)
		if _, dup := out[k]; !dup {
			out[k] = r
		}
	}
	return out
}

// cpCheckRow checks that the row (label) is an object of strings and carries exactly the
// columns of the client table.
func cpCheckRow(label string, raw json.RawMessage, client *cpClientTable) error {
	_, names, allText, err := cuParseRow(raw, true)
	if err != nil || !allText {
		return refuse(label + " must be an object of text values, like the rows of " + client.spec.ID + ".")
	}
	return columnsRefusal(label, client.spec.ID, client.names, names)
}

// ---- the validation ----

// clientPlaces is an accepted file.
type clientPlaces struct {
	dungeons, missions, lands, recipes []string
	tables                             []clientTable
}

func (c *clientPlaces) infos() []ClientTableInfo {
	out := make([]ClientTableInfo, 0, len(c.tables))
	for _, t := range c.tables {
		info := t.info
		info.Source = PathClientPlaces
		out = append(out, info)
	}
	return out
}

// clientPlacesManifest: a table published by hand (the C++ server's channel) gets the file
// rejected.
func clientPlacesManifest(src ClientPlacesSource, spec clientTableSpec) error {
	for _, root := range append([]string{src.BalanceRoot}, src.AssetRoots...) {
		if root != "" && isRegularFile(filepath.Join(root, "content", spec.ID, "manifest.json")) {
			return refuse("content/" + spec.ID + "/manifest.json already publishes " + spec.ID +
				" by hand; client_places.json builds on the game's own tables only. Remove one of the two.")
		}
	}
	return nil
}

// judgeClientPlaces validates the whole file against the server and client tables.
func judgeClientPlaces(b []byte, src ClientPlacesSource) (*clientPlaces, error) {
	f, err := parseClientPlaces(b)
	if err != nil {
		return nil, err
	}
	// The tables published by hand first: the rejection easiest to lift.
	for _, p := range []struct {
		publish bool
		spec    clientTableSpec
	}{{len(f.dungeons) > 0, clientDungeonSpec}, {len(f.missions) > 0, clientMissionSpec}, {len(f.lands) > 0, clientLandSpec},
		{len(f.recipes) > 0, clientRecipeSpec}} {
		if p.publish {
			if err := clientPlacesManifest(src, p.spec); err != nil {
				return nil, err
			}
		}
	}
	versions, err := cuBaseVersions(src.units())
	if err != nil {
		return nil, err
	}
	out := &clientPlaces{dungeons: f.dungeons, missions: f.missions, recipes: f.recipes}

	// The lands: whole rows of F_LAND_MST.
	var lands *cpClientTable
	landIDs := map[string]bool{}
	var landRows []json.RawMessage
	if len(f.lands) > 0 || len(f.dungeons) > 0 {
		if lands, err = cpReadClientTable(src, clientLandSpec, versions); err != nil {
			return nil, err
		}
	}
	for n, raw := range f.lands {
		label := "Row #" + strconv.Itoa(n+1) + " of lands"
		if err := cpCheckRow(label, raw, lands); err != nil {
			return nil, err
		}
		row, _, _, _ := cuParseRow(raw, false)
		id := row.cols[colLand]
		if n, err := strconv.ParseUint(id, 10, 31); err != nil || n == 0 || strconv.FormatUint(n, 10) != id {
			return nil, refuse(label + " has the land id " + colLand + " \"" + id + "\", which is not a land id (digits only, no leading zero).")
		}
		if landIDs[id] {
			return nil, refuse("Land " + id + " is listed twice.")
		}
		if lands.knows(id) {
			return nil, refuse("The client already knows land " + id + "; listing it publishes nothing.")
		}
		landIDs[id] = true
		out.lands = append(out.lands, id)
		landRows = append(landRows, row.raw)
	}

	// The server tables, as startup loads them.
	var serverDungeons, serverMissions, serverAreas map[string]cuRow
	var clientDungeons, clientMissions *cpClientTable
	if len(f.dungeons) > 0 || len(f.missions) > 0 {
		rows, _, err := cpServerTable(src, clientDungeonSpec, decodeDungeons)
		if err != nil {
			return nil, err
		}
		serverDungeons = cpRowsByKey(rows, clientDungeonSpec)
		if clientDungeons, err = cpReadClientTable(src, clientDungeonSpec, versions); err != nil {
			return nil, err
		}
	}
	if len(f.dungeons) > 0 {
		rows, _, err := cpServerTable(src, serverAreaSpec, decodeAreas)
		if err != nil {
			return nil, err
		}
		serverAreas = cpRowsByKey(rows, serverAreaSpec)
	}
	if len(f.missions) > 0 {
		rows, _, err := cpServerTable(src, clientMissionSpec, decodeMissions)
		if err != nil {
			return nil, err
		}
		serverMissions = cpRowsByKey(rows, clientMissionSpec)
		if clientMissions, err = cpReadClientTable(src, clientMissionSpec, versions); err != nil {
			return nil, err
		}
	}

	// The dungeons.
	published := map[string]bool{}
	var dungeonRows []json.RawMessage
	dungeonFixes := map[string]json.RawMessage{}
	for _, id := range f.dungeons {
		row, ok := serverDungeons[id]
		if !ok {
			return nil, refuse("Dungeon " + id + " is not in the server's dungeon_mst; server/mst/dungeon_mst.json must add it first.")
		}
		// Intended deviation E48: a dungeon the client knows, but that its table places
		// differently from the server's (Winter Paradise, 80013400: area 100003 on the client,
		// 80013400 on the server), is published in place of its row.
		known := clientDungeons.knows(id)
		if known && !cpDungeonPlacementDiffers(row, clientDungeons.rows[id]) {
			return nil, refuse("The client already knows dungeon " + id + " in the same area and land; listing it publishes nothing.")
		}
		label := "Dungeon " + id + " (its row in the server's dungeon_mst)"
		if err := cpCheckRow(label, row.raw, clientDungeons); err != nil {
			return nil, err
		}
		area, land := row.cols[colArea], row.cols[colLand]
		a, ok := serverAreas[area]
		if !ok {
			return nil, refuse("Dungeon " + id + " is in area " + area + ", which is not in the server's area_mst; server/mst/area_mst.json must add it.")
		}
		if a.cols[colLand] != land {
			return nil, refuse("Dungeon " + id + " is in land " + land + " but its area " + area + " is in land " + a.cols[colLand] + "; a dungeon belongs to the land of its area.")
		}
		if !lands.knows(land) && !landIDs[land] {
			return nil, refuse("Dungeon " + id + " is in land " + land + ", which the client does not know (F_LAND_MST) and lands does not publish.")
		}
		published[id] = true
		if known {
			dungeonFixes[id] = row.raw
		} else {
			dungeonRows = append(dungeonRows, row.raw)
		}
	}

	// The missions.
	var missionRows []json.RawMessage
	for _, id := range f.missions {
		row, ok := serverMissions[id]
		if !ok {
			return nil, refuse("Mission " + id + " is not in the server's mission_mst; server/mst/mission_mst.json must add it first.")
		}
		if clientMissions.knows(id) {
			return nil, refuse("The client already knows mission " + id + "; listing it publishes nothing.")
		}
		label := "Mission " + id + " (its row in the server's mission_mst)"
		if err := cpCheckRow(label, row.raw, clientMissions); err != nil {
			return nil, err
		}
		dungeon := row.cols[colDungeon]
		if !clientDungeons.knows(dungeon) && !published[dungeon] {
			return nil, refuse("Mission " + id + " is in dungeon " + dungeon + ", which the client does not know (F_DUNGEON_MST) and dungeons does not publish.")
		}
		d, ok := serverDungeons[dungeon]
		if !ok {
			return nil, refuse("Mission " + id + " is in dungeon " + dungeon + ", which is not in the server's dungeon_mst.")
		}
		if row.cols[colArea] != d.cols[colArea] || row.cols[colLand] != d.cols[colLand] {
			return nil, refuse("Mission " + id + " is in area " + row.cols[colArea] + " of land " + row.cols[colLand] + ", but its dungeon " +
				dungeon + " is in area " + d.cols[colArea] + " of land " + d.cols[colLand] + "; a mission belongs to the area and land of its dungeon.")
		}
		missionRows = append(missionRows, row.raw)
	}

	// The recipes (batch AT4b): the server's recipe_mst row, as it is.
	var recipeRows []json.RawMessage
	var clientRecipes *cpClientTable
	if len(f.recipes) > 0 {
		rows, _, err := cpServerTable(src, clientRecipeSpec, decodeRecipes)
		if err != nil {
			return nil, err
		}
		serverRecipes := cpRowsByKey(rows, clientRecipeSpec)
		if clientRecipes, err = cpReadClientTable(src, clientRecipeSpec, versions); err != nil {
			return nil, err
		}
		for _, id := range f.recipes {
			row, ok := serverRecipes[id]
			if !ok {
				return nil, refuse("Recipe " + id + " is not in the server's recipe_mst; server/mst/recipe_mst.json must add it first.")
			}
			if clientRecipes.knows(id) {
				return nil, refuse("The client already knows recipe " + id + "; listing it publishes nothing.")
			}
			if err := cpCheckRow("Recipe "+id+" (its row in the server's recipe_mst)", row.raw, clientRecipes); err != nil {
				return nil, err
			}
			recipeRows = append(recipeRows, row.raw)
		}
	}

	if len(dungeonRows) > 0 || len(dungeonFixes) > 0 {
		out.tables = append(out.tables, clientDungeons.publish(dungeonRows, dungeonFixes))
	}
	if len(missionRows) > 0 {
		out.tables = append(out.tables, clientMissions.publish(missionRows, nil))
	}
	if len(landRows) > 0 {
		out.tables = append(out.tables, lands.publish(landRows, nil))
	}
	if len(recipeRows) > 0 {
		out.tables = append(out.tables, clientRecipes.publish(recipeRows, nil))
	}
	return out, nil
}

// ---- dry-run verdict ----

// ClientPlacesVerdict is the dry-run verdict on server/client_places.json.
type ClientPlacesVerdict struct {
	Error                              string
	Dungeons, Missions, Lands, Recipes []string
	Tables                             []ClientTableInfo
}

// ValidateClientPlaces returns the verdict server/client_places.json would get at startup
// on these bytes, without recording anything.
func ValidateClientPlaces(b []byte, src ClientPlacesSource) ClientPlacesVerdict {
	src.memo = true
	c, err := judgeClientPlaces(b, src)
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			return ClientPlacesVerdict{Error: r.msg}
		}
		return ClientPlacesVerdict{Error: "The file could not be judged: " + err.Error()}
	}
	return ClientPlacesVerdict{Dungeons: c.dungeons, Missions: c.missions, Lands: c.lands, Recipes: c.recipes, Tables: c.infos()}
}

// ---- startup ----

// ClientPlacesStatus is what startup did with server/client_places.json.
type ClientPlacesStatus struct {
	Present, Applied                   bool
	Sha256, Error                      string
	Dungeons, Missions, Lands, Recipes []string
	Tables                             []ClientTableInfo
}

var clientPlacesState struct {
	sync.Mutex
	loaded  bool
	status  ClientPlacesStatus
	applied *clientPlaces
}

// clientPlacesLoad serializes the startup load.
var clientPlacesLoad sync.Mutex

// GetClientPlacesStatus returns the report on client_places.json at the last startup.
func GetClientPlacesStatus() ClientPlacesStatus {
	clientPlacesState.Lock()
	defer clientPlacesState.Unlock()
	return clientPlacesState.status
}

// resetClientPlacesForTest forgets the accepted file (ResetClientUnitsForTest calls it).
func resetClientPlacesForTest() {
	clientPlacesState.Lock()
	defer clientPlacesState.Unlock()
	clientPlacesState.loaded, clientPlacesState.status, clientPlacesState.applied = false, ClientPlacesStatus{}, nil
}

// clientPlacesNote is the cache's MergedMstText hook (hooks.go); on the first load of
// dungeon_mst, mission_mst or recipe_mst, the file is read (mst_root is then known).
func clientPlacesNote(mstRoot, file string) {
	if file != clientDungeonSpec.File && file != clientMissionSpec.File && file != clientRecipeSpec.File {
		return
	}
	LoadClientPlacesAtBoot(mstRoot)
}

// LoadClientPlacesAtBoot reads <balance_root>/server/client_places.json once and records the
// report. Without a root or without a file: nothing is read or logged.
func LoadClientPlacesAtBoot(mstRoot string) {
	clientPlacesLoad.Lock()
	defer clientPlacesLoad.Unlock()
	clientPlacesState.Lock()
	done := clientPlacesState.loaded
	clientPlacesState.Unlock()
	if done {
		return
	}
	var status ClientPlacesStatus
	var applied *clientPlaces
	defer func() {
		clientPlacesState.Lock()
		clientPlacesState.loaded, clientPlacesState.status, clientPlacesState.applied = true, status, applied
		clientPlacesState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, filepath.FromSlash(PathClientPlaces))
	if !isRegularFile(path) {
		return
	}
	status.Present = true
	const kept = " Nothing is published to the client: the dungeons, missions and recipes it does not know stay hidden from it."
	b, err := storage.ReadFile(path)
	if err != nil {
		status.Error = "The file could not be read: " + err.Error() + "."
		logger().Warn("forge: client_places.json REJECTED: " + status.Error + kept)
		return
	}
	status.Sha256 = Sha256Hex(b)
	c, err := judgeClientPlaces(b, ClientPlacesSource{MstRoot: mstRoot, AssetRoots: ClientAssetRoots(), BalanceRoot: root})
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			status.Error = r.msg
		} else {
			status.Error = "The file could not be judged: " + err.Error()
		}
		logger().Warn("forge: client_places.json REJECTED: " + status.Error + kept)
		return
	}
	applied = c
	status.Applied, status.Dungeons, status.Missions, status.Lands, status.Recipes, status.Tables = true, c.dungeons, c.missions, c.lands, c.recipes, c.infos()
	var names []string
	for _, t := range status.Tables {
		names = append(names, t.ID+" v"+strconv.Itoa(int(t.Version))+" (+"+strconv.Itoa(t.Added)+")")
	}
	logger().Info("forge: client_places.json taken: " + strconv.Itoa(len(c.dungeons)) + " dungeon(s), " +
		strconv.Itoa(len(c.missions)) + " mission(s), " + strconv.Itoa(len(c.lands)) + " land(s), " + strconv.Itoa(len(c.recipes)) + " recipe(s); " +
		strconv.Itoa(len(c.tables)) + " client table(s) published: " + strings.Join(names, ", "))
}

// clientPlaceTables returns the tables the accepted file has published (ClientUnitTables adds
// them to its own).
func clientPlaceTables() []ClientTableInfo {
	clientPlacesState.Lock()
	defer clientPlacesState.Unlock()
	if clientPlacesState.applied == nil {
		return nil
	}
	return clientPlacesState.applied.infos()
}

// clientPlacePart returns a part of a table the accepted file has published (ClientUnitPart).
func clientPlacePart(name string) (data []byte, file string, ok bool) {
	clientPlacesState.Lock()
	defer clientPlacesState.Unlock()
	if clientPlacesState.applied == nil {
		return nil, "", false
	}
	return tablePart(clientPlacesState.applied.tables, name)
}

// tablePart returns the part name of one of the published tables: data for a rebuilt part
// (the last one, or a part with replaced texts), file for a part of the dump served as it is
// under its new name.
func tablePart(tables []clientTable, name string) (data []byte, file string, ok bool) {
	for _, t := range tables {
		for i := int32(1); i <= t.info.FileCount; i++ {
			if mstPartFileName(t.info.Version, t.fileKey, i, t.info.FileCount) != name {
				continue
			}
			if i == t.info.FileCount {
				return t.last, "", true
			}
			if b, ok := t.rebuilt[int(i-1)]; ok {
				return b, "", true
			}
			return nil, t.baseFiles[i-1], true
		}
	}
	return nil, "", false
}

// clientPlaceKeys returns the keys of an X20 client table as the game ships it (the workshop
// looks there for the ids taken: ClientTableKeys).
func clientPlaceKeys(src ClientUnitsSource, spec clientTableSpec) (map[string]bool, error) {
	ps := ClientPlacesSource{MstRoot: src.MstRoot, AssetRoots: src.AssetRoots, memo: true}
	versions, err := cuBaseVersions(ps.units())
	if err != nil {
		return nil, err
	}
	t, err := cpReadClientTable(ps, spec, versions)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool, len(t.rows))
	for k := range t.rows {
		keys[k] = true
	}
	return keys, nil
}
