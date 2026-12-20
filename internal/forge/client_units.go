package forge

// Go extension (X9, docs/intended-deviations.md; docs/web/units.md):
// <balance_root>/server/client_units.json, the units that the server knows and that the
// client does not know.
//
// The finding (docs/public-sources.md, 2026-11-12): the server's tables (mst_root)
// carry units that the client's tables (the dump's .dat files, <racine>/mst) lack.
// A client that receives such a unit crashes (UnitMstList::getObject returns null). This
// file names the units to make known to the client, and carries the rows they lack around
// the unit row (SP enhancements, skill texts…):
//
//   - its rows enter the server's tables at startup, through the path of the MST
//     overrides (MergedMstText);
//   - for each unit table, the rows of these units that the client lacks are added to
//     the table in use on the client: a new version, announced by Initialize
//     (gme/boot.MstVersions) and served under /mst/ (internal/server).
//
// The file is validated as a whole before being accepted: an incomplete unit (missing
// skill, Omni unit without SP enhancements…) gets it rejected, and nothing is published.
// Without a file, nothing is read: the previous path.
//
// Since 2026-11-14 (batch 106), the file can also name items that the client does not
// know (items): their rows enter the server's item_mst if it lacks them
// (rows.item_mst.json), and the client's item table, F_ITEM_MST, is published with them
// like the unit tables. Without items, F_ITEM_MST is only read (evolution materials),
// never published.

import (
	"bytes"
	"crypto/aes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

const (
	// PathClientUnits is the file, relative to the balance root.
	PathClientUnits = "server/client_units.json"
	// PathClientUnitsWorkshop (extension X17) is the second file, of the same form, that the
	// creation workshop writes; validated together with the first as a single file.
	PathClientUnitsWorkshop = "server/client_units_workshop.json"
	// PathClientUnitsWorkshopLegacy is that file under the name the code before 2026-12-06
	// wrote: read when PathClientUnitsWorkshop is absent, for good (nothing is moved).
	PathClientUnitsWorkshopLegacy = "server/client_units_atelier.json"

	// Caps raised for the batch of the layers' units (extension X10): 285 units and their
	// records weigh 186 KiB; the 331 units that the client does not know fit. Raised again
	// on 2026-12-13 for the batch of the 665 units with seven-digit ids: with the 425 units
	// of the earlier batches, 1,090 units and 1,112 records. 16 MiB is also the most the
	// overlay imports and keeps in a file's history (internal/overlay: MaxImport,
	// MaxVersionSize).
	kMaxClientUnitsBytes = 16 << 20
	kMaxClientUnits      = 2048
	// kMaxClientArchive is the maximum number of archive records (extension X10).
	kMaxClientArchive = 2048
	// kMaxClientItems is the maximum number of items in items (2026-11-14).
	kMaxClientItems = 256
)

// clientTableSpec is a unit table, server side (mst_root file, wrapper, columns that name
// a row) and client side (id, file key, AES key: the client's constants, those of
// scripts/mst_decode.py).
type clientTableSpec struct {
	File    string
	Wrapper string
	Key     []string
	ID      string
	FileKey string
	aesKey  string
}

// Columns read in the rows.
const (
	colUnit     = "pn16CNah"
	colSkill    = "nj9Lw7mV"
	colLeader   = "oS3kTZ2W"
	colExtra    = "cP83zNsv"
	colFeSkill  = "ri6D9yBi"
	colCategory = "VgU78CYj"
	colRarity   = "7ofj5xa1"
	colSbb      = "iEFZ6H19"
	colUbb      = "cb0P4mp1"
	colFeCost   = "G5wFDad6"
	colFeNeeds  = "FHThxDv4"
	// colEvoTarget: the unit obtained by an evolution (unit_evo_mst); colItem: the id of an
	// item (F_ITEM_MST).
	colEvoTarget = "74VFwuTd"
	colItem      = "kixHbe54"
	// Columns of item_mst that the sphere check reads (2026-11-14): the item kind (3 and 6:
	// spheres), the skill types and their parameters (groups separated by @), the
	// thumbnail.
	colItemType   = "h0K7wjeH"
	colItemSkills = "hjAy9St3"
	colItemParams = "2Smu5Mtq"
	colItemThumb  = "Mt3Y0bo5"
)

// The nine material slots of an evolution (unit_evo_mst): the kind (1 unit, 2 item) and
// the id, slot by slot (upstream/bf-private-server/server/scripts/gen_reda_evo.py).
var (
	evoKinds = []string{"Xyt6rhx2", "0tna4Idu", "6GwnugW3", "hdF8ND2H", "nB7pFdR0", "IZUvR489", "bNRUuatB", "2BFgYLjg", "18Oz7z8k"}
	evoMats  = []string{"85X6JHQA", "wh3YRU08", "7MxucW2J", "j7fTS3ca", "Hb8yfmv7", "Voht18AP", "3g8brFoq", "agp4CKEV", "eKPWNoLn"}
)

// clientItemSpec is the item table, read to validate the item materials of an evolution,
// and published to the client only when the file carries items (2026-11-14). Keys found
// in libgame.so (docs/public-sources.md, "Client tables that name a unit"); the
// columns of F_ITEM_MST are those of the server's item_mst, in the same order (checked on
// the game tables on 2026-11-14): the server row is published as is.
var clientItemSpec = clientTableSpec{"item_mst.json", "2C7LDzYk", []string{colItem}, "F_ITEM_MST", "83JWTCGy", "houmK14R"}

// clientTableSpecs are the unit tables that the file gets published. The last two (unit
// comments, evolutions) since 2026-11-13: without them, fusing a published unit crashes
// the client (UnitCommentMst::getCommentMix) and its evolutions are not offered.
var clientTableSpecs = []clientTableSpec{
	{"unit_mst.json", "2r9cNSdt", []string{colUnit}, "F_UNIT_MST", "2r9cNSdt", "7nL1WTUb"},
	{"unit_cgs_mst.json", "07bx6EXN", []string{colUnit}, "F_UNIT_CGS_MST", "6rjmY7tV", "Y7ezNyn2"},
	{"skill_mst.json", "8aiBoHg5", []string{colSkill}, "F_SKILL_MST", "wkCyV73D", "JA03wvHG"},
	{"skill_level_mst.json", "3ktU0D2e", []string{colSkill}, "F_SKILL_LEVEL_MST", "zLIvD5o2", "rF97pVdT"},
	{"leader_skill_mst.json", "2bGtP7vV", []string{colLeader}, "F_LEADER_SKILL_MST", "4dE8UKcw", "HGYZ1Ag5"},
	{"extra_passive_skill_mst.json", "z5U7utsm", []string{colExtra}, "F_EXTRA_PASSIVE_SKILL_MST", "kP4pTJ7n", "PDGK5sk3"},
	{"fe_skill_mst.json", "2h9r3yEY", []string{colFeSkill}, "F_FE_SKILL_MST", "2h9r3yEY", "w3Z9EeUR"},
	{"unit_fe_skill_mst.json", "kXes8fSi", []string{colUnit, colFeSkill}, "F_UNIT_FE_SKILL_MST", "8gu2U4Mh", "dc0jxn8u"},
	{"unit_fe_category_mst.json", "kvSPgNAk", []string{colUnit, colCategory}, "F_UNIT_FE_CATEGORY_MST", "nd18wpsy", "XZvyRf62"},
	{"unit_comment_mst.json", "gkVH5p8r", []string{colUnit}, "F_UNIT_COMMENT_MST", "2npmC9Nw", "Apc5eIw6"},
	{"unit_evo_mst.json", "yY3Mvp51", []string{colUnit, colEvoTarget}, "F_UNIT_EVO_MST", "Ef6oG0mz", "R9IryC5v"},
}

// ---- AES keys of the client tables: configurable (BF_CLIENT_MST_KEYS) ----

// clientKeys holds the AES keys given by the environment, by table id (F_UNIT_MST…).
// Empty: the keys written above, those of today's client.
var clientKeys struct {
	sync.Mutex
	byID map[string]string
}

// ParseClientTableKeys reads BF_CLIENT_MST_KEYS: "F_UNIT_MST=<clé>,F_SKILL_MST=<clé>",
// each table at most once, a table that this server reads (the eleven unit tables,
// F_ITEM_MST and F_RESOURCE_MST), a key of 1 to 16 printable ASCII characters, without
// space, comma or "=". Empty: no key replaced.
func ParseClientTableKeys(text string) (map[string]string, error) {
	out := map[string]string{}
	if strings.TrimSpace(text) == "" {
		return out, nil
	}
	// Extension X13: F_RESOURCE_MST, the list of the client's dictionaries (client_texts.json).
	known := map[string]bool{clientItemSpec.ID: true, clientResourceSpec.ID: true}
	var ids []string
	for _, s := range clientTableSpecs {
		known[s.ID] = true
		ids = append(ids, s.ID)
	}
	ids = append(ids, clientItemSpec.ID, clientResourceSpec.ID)
	// Extension X20: F_DUNGEON_MST, F_MISSION_MST, F_LAND_MST and F_RECIPE_MST
	// (client_places.json); extension X21: the raid tables (client_raids.json).
	for _, s := range append(slices.Clone(clientPlaceSpecs), clientRaidSpecs...) {
		known[s.ID] = true
		ids = append(ids, s.ID)
	}
	for _, entry := range strings.Split(text, ",") {
		entry = strings.TrimSpace(entry)
		id, key, ok := strings.Cut(entry, "=")
		id = strings.TrimSpace(id)
		switch {
		case !ok || id == "":
			return nil, errors.New("BF_CLIENT_MST_KEYS: entry " + entry + " is not <TABLE>=<key> (for example F_UNIT_MST=7nL1WTUb)")
		case !known[id]:
			return nil, errors.New("BF_CLIENT_MST_KEYS: table " + id + " is unknown; allowed tables: " + strings.Join(ids, ", "))
		case out[id] != "":
			return nil, errors.New("BF_CLIENT_MST_KEYS: table " + id + " named twice")
		case len(key) == 0 || len(key) > 16:
			return nil, errors.New("BF_CLIENT_MST_KEYS: the key of " + id + " must have 1 to 16 characters")
		}
		for _, c := range []byte(key) {
			if c <= ' ' || c > '~' || c == '=' {
				return nil, errors.New("BF_CLIENT_MST_KEYS: the key of " + id + " must be in printable ASCII characters, with no space and no \"=\"")
			}
		}
		out[id] = key
	}
	return out, nil
}

// SetClientTableKeys sets the keys read by ParseClientTableKeys (nil: the original keys),
// before the tables are loaded.
func SetClientTableKeys(keys map[string]string) {
	clientKeys.Lock()
	defer clientKeys.Unlock()
	clientKeys.byID = maps.Clone(keys)
}

// key returns the AES key of the table, that of the environment if it is given.
func (s clientTableSpec) key() string {
	clientKeys.Lock()
	defer clientKeys.Unlock()
	if k, ok := clientKeys.byID[s.ID]; ok {
		return k
	}
	return s.aesKey
}

func clientTableSpecOf(file string) (clientTableSpec, bool) {
	for _, s := range clientTableSpecs {
		if s.File == file {
			return s, true
		}
	}
	return clientTableSpec{}, false
}

// rowSpecOf returns the table of a rows list: a unit table, or item_mst.json (the items of
// items, 2026-11-14).
func rowSpecOf(file string) (clientTableSpec, bool) {
	if file == clientItemSpec.File {
		return clientItemSpec, true
	}
	return clientTableSpecOf(file)
}

// ClientUnitsSource is what the reader consults, all through internal/storage.
type ClientUnitsSource struct {
	// MstRoot holds the server's tables (mst_root), including version_info_mst.json.
	MstRoot string
	// AssetRoots are the content roots; the client's tables are
	// <racine>/mst/Ver<N>_<clé>[_i].dat.
	AssetRoots []string
	// BalanceRoot is the overlay ("": none). A table published by hand under
	// content/<TABLE>/ gets the file rejected.
	BalanceRoot string
	// ArchiveRoot is the image's archive (archive_root), including unit.json ("": not
	// consulted). A record of the file does not replace a record of the image (extension X10).
	ArchiveRoot string
	// memo: the tables read go through the dry-run validation memory (batch AT4b,
	// client_units_memo.go); startup does not use it.
	memo bool
}

// ClientTableInfo is a table published to the client.
type ClientTableInfo struct {
	ID        string
	Version   int32 // the announced version
	Base      int32 // the dump's version, on which it is built
	FileCount int32
	RecordNum int32
	Added     int    // rows added to the client's table
	Replaced  int    // client rows whose texts are replaced (2026-11-13)
	FileKey   string // the table's file key (Ver<N>_<clé>[_i].dat)
	// Source is the overlay file that gets it published (PathClientUnits, X9 and X17;
	// PathClientPlaces, X20): the log names it (batch AT7b).
	Source string
}

// PartName returns the name of part i (from 1), as the client requests it.
func (t ClientTableInfo) PartName(i int32) string {
	return mstPartFileName(t.Version, t.FileKey, i, t.FileCount)
}

// ClientUnitsStatus is what startup did with client_units.json (and, extension X17, with
// client_units_workshop.json, validated with it: Present says that one of the two is there).
type ClientUnitsStatus struct {
	Present bool
	Applied bool
	Sha256  string
	Error   string
	Units   []string
	Rows    int // rows of the file, entered into the server's tables
	Tables  []ClientTableInfo
	Archive int // records added to the unit archive (extension X10)
	EvoLeft int // evolutions left out (target, base or material unknown to the client)
	Added   int // units added to the server's unit_mst (2026-11-14)
	// Items: the items published to the client (items, 2026-11-14); ItemsAdded: those that the
	// file adds to the server's item_mst (rows.item_mst.json).
	Items      []string
	ItemsAdded int
	// AltFrames: the units the client knows whose row is republished with the alternate frames
	// of the file (extension X38).
	AltFrames []string

	// Workshop, WorkshopSha256: server/client_units_workshop.json was there (extension X17).
	Workshop       bool
	WorkshopSha256 string
}

// clientTable is a published table. All its parts except the last are those of the dump,
// served as is under their new name; the last one carries the extra rows. A part that
// carries a row with replaced texts is re-encrypted (rebuilt).
type clientTable struct {
	info      ClientTableInfo
	fileKey   string
	baseFiles []string       // paths of the dump's parts, in order
	rebuilt   map[int][]byte // rebuilt parts (index from 0), except the last
	last      []byte         // the last part, re-encrypted
}

// What a row of the file can change in a row that already exists (2026-11-13):
//   - unitRowFixable: in the server's unit_mst, the row of a unit of the file (its extra
//     skill, which the tables sometimes leave at 0; since 2026-11-14, the frames of its
//     artwork, imageFrames);
//   - textColumns: the name and description of a skill that the client's table already
//     has (units of the Japanese series have Japanese texts there).
var (
	unitRowFixable = map[string]bool{colExtra: true, "1W9CxaFK": true, "6z54rgb3": true, "MYK1fq6c": true, "KC3Jk8Br": true, "7hLR6pDN": true}
	textColumns    = map[string]map[string]bool{
		"skill_mst.json":               {"0nxpBDz2": true, "qp37xTDh": true},
		"leader_skill_mst.json":        {"dJPf9a5v": true, "qp37xTDh": true},
		"extra_passive_skill_mst.json": {"0nxpBDz2": true, "qp37xTDh": true},
	}
)

// imageFrames are the frames of a unit's artwork (unit_ills_full), screen by screen
// (internal/packets: HomeImgPos, DetailImgPos, ConfirmImgPos, SummonImagePos,
// SkillCutImagePos): x, y, width, height, plus a flag for the confirmation and the
// summon. The client scales the image to the frame. Artwork from another source than the
// rows' (2048 by 2048 images of the EU units, served by a layer) falls off the screen: the
// file then corrects these frames (batch 109, 2026-11-14). Only the summon frame accepts
// decimals (the client reads it as text; some game rows have them); width and height are
// positive.
var imageFrames = map[string]struct {
	values   int
	decimals bool
}{
	"1W9CxaFK": {4, false}, // home: the crop shown in the squad
	"6z54rgb3": {4, false}, // unit details
	"MYK1fq6c": {5, false}, // confirmation
	"KC3Jk8Br": {5, true},  // summon
	"7hLR6pDN": {4, false}, // Brave Burst cut-in
}

// altImageFrames are the frames of a unit's alternate artwork (unit_ills_full_<id>_2), each with
// the ordinary frame whose shape it has (internal/packets: ExtHomeImgPos…; the game's 60
// alternate artworks). Extension X38 (alternate artworks study, lot AA5, 2026-12-19): a row
// of a unit the client knows may set those that are empty in the server's row; the client's
// row is then republished with them (withAltFrames).
var altImageFrames = map[string]string{
	"jyj6bl9P": "1W9CxaFK", // home
	"QHhOLCuk": "6z54rgb3", // unit details
	"S0BjxW1F": "MYK1fq6c", // confirmation
	"psOjpTAv": "KC3Jk8Br", // summon
	"9y1vaEJk": "7hLR6pDN", // Brave Burst cut-in
}

// unitRowFixableText returns the columns that a unit row can correct, for rejections.
func unitRowFixableText() string {
	return colExtra + " (its extra skill), the image frames (" + strings.Join(slices.Sorted(maps.Keys(imageFrames)), ", ") +
		") and the empty alternate frames (" + strings.Join(slices.Sorted(maps.Keys(altImageFrames)), ", ") + ")"
}

// checkImageFrame returns "" if the value of frame col (in row raw) reads like those of the
// game; otherwise why.
func checkImageFrame(raw json.RawMessage, col string) string {
	spec, ok := imageFrames[col]
	if !ok {
		spec = imageFrames[altImageFrames[col]] // extension X38: an alternate frame
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "the row cannot be read"
	}
	v, _ := m[col].(string)
	parts := strings.Split(v, ",")
	kind := "whole numbers"
	if spec.decimals {
		kind = "numbers"
	}
	bad := "column " + col + " must be " + strconv.Itoa(spec.values) + " " + kind + " separated by commas (x,y,width,height" +
		map[bool]string{true: ",flag", false: ""}[spec.values == 5] + "), with a positive width and height, not \"" + v + "\""
	if len(parts) != spec.values {
		return bad
	}
	for i, p := range parts {
		var x float64
		if spec.decimals {
			f, err := strconv.ParseFloat(p, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || strings.TrimSpace(p) != p {
				return bad
			}
			x = f
		} else {
			n, err := strconv.Atoi(p)
			if err != nil {
				return bad
			}
			x = float64(n)
		}
		if (i == 2 || i == 3) && x <= 0 {
			return bad
		}
	}
	return ""
}

// rowText returns the text of column col of row raw ("" when absent or not text).
func rowText(raw json.RawMessage, col string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var v string
	_ = json.Unmarshal(m[col], &v)
	return v
}

// withAltFrames returns the client's unit row client with the alternate frames cols of row set
// (extension X38); otherwise why not: the client's row lacks a column, or already has an
// alternate artwork (it is never replaced).
func withAltFrames(client, row json.RawMessage, cols []string) (json.RawMessage, string) {
	var m map[string]json.RawMessage
	if json.Unmarshal(client, &m) != nil || m == nil {
		return nil, "the client's row cannot be read"
	}
	for _, c := range cols {
		old, ok := m[c]
		if !ok {
			return nil, "the client's row has no column " + c
		}
		var v string
		if json.Unmarshal(old, &v) != nil || strings.TrimSpace(v) != "" {
			return nil, "the client's row already has an alternate artwork (" + c + " = " + string(old) + "); it is never replaced"
		}
		b, err := json.Marshal(rowText(row, c))
		if err != nil {
			return nil, "the frame cannot be written"
		}
		m[c] = b
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, "the row cannot be written"
	}
	return out, ""
}

func textColumnsText(file string) string {
	if len(textColumns[file]) == 0 {
		return "none in " + file
	}
	return strings.Join(slices.Sorted(maps.Keys(textColumns[file])), ", ")
}

// diffColumns returns the columns where two rows differ (false: one of them does not parse).
func diffColumns(a, b json.RawMessage) ([]string, bool) {
	var ma, mb map[string]any
	if json.Unmarshal(a, &ma) != nil || json.Unmarshal(b, &mb) != nil || ma == nil || mb == nil {
		return nil, false
	}
	var out []string
	for k, v := range ma {
		if w, ok := mb[k]; !ok || !reflect.DeepEqual(v, w) {
			out = append(out, k)
		}
	}
	for k := range mb {
		if _, ok := ma[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, true
}

// clientUnits is an accepted file.
type clientUnits struct {
	units  []string
	rows   map[string][]json.RawMessage // rows of the file, by server table
	nrows  int
	tables []clientTable
	// archive: the records that the file adds to the unit archive (extension X10).
	archive []packets.UnitRecord
	// evoLeft: the server's evolutions that touch a unit of the file and are not published to
	// the client, because a unit or an item they name is unknown to it.
	evoLeft []string
	// unitsAdded: the units that the file adds to the server's unit_mst (2026-11-14).
	unitsAdded []string
	// items: the items published to the client; itemsAdded: those that the file adds to the
	// server's item_mst (2026-11-14).
	items, itemsAdded []string
	// altFrames: the units the client knows whose row is republished with alternate frames
	// (extension X38).
	altFrames []string
}

var clientUnitsState struct {
	sync.Mutex
	assetRoots []string
	archiveDir string
	loaded     bool
	status     ClientUnitsStatus
	applied    *clientUnits
}

// clientUnitsLoad serializes the startup loading.
var clientUnitsLoad sync.Mutex

// SetClientAssetRoots sets the content roots (BF_ASSETS_DIRS), before the tables are
// loaded.
func SetClientAssetRoots(roots []string) {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	clientUnitsState.assetRoots = slices.Clone(roots)
}

// SetClientArchiveRoot sets the directory of the image's archive (archive_root, already
// resolved), before the tables are loaded: a record of server/client_units.json does not
// replace a record of unit.json there (extension X10).
func SetClientArchiveRoot(dir string) {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	clientUnitsState.archiveDir = dir
}

// ClientAssetRoots returns the roots that were set.
func ClientAssetRoots() []string {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	return slices.Clone(clientUnitsState.assetRoots)
}

// GetClientUnitsStatus returns the report of client_units.json at the last startup.
func GetClientUnitsStatus() ClientUnitsStatus {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	return clientUnitsState.status
}

// ResetClientUnitsForTest forgets the accepted file (tests).
func ResetClientUnitsForTest() {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	clientUnitsState.loaded, clientUnitsState.status, clientUnitsState.applied = false, ClientUnitsStatus{}, nil
	clientUnitsState.archiveDir = ""
	resetClientUnitsMemo()
	resetClientPlacesForTest() // extension X20
	resetClientRaidsForTest()  // extension X21
	resetClientTradesForTest() // extension X37
}

// ---- rows ----

// cuRow is a row, its compact encoding and the columns read.
type cuRow struct {
	raw  json.RawMessage
	cols map[string]string
}

func (r cuRow) key(cols []string) string {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = r.cols[c]
	}
	return strings.Join(parts, "\x1f")
}

func keyLabel(k string) string { return strings.ReplaceAll(k, "\x1f", " / ") }

// cuColumns are the columns the validation needs (extension X20: those of dungeons,
// missions, areas, lands and recipes, client_places.go; extension X21: those of raids,
// client_raids.go; extension X37: the Merit Shop offer, client_trades.go).
var cuColumns = append(append([]string{colUnit, colSkill, colLeader, colExtra, colFeSkill, colCategory, colRarity, colSbb,
	colUbb, colFeCost, colFeNeeds, colEvoTarget, colItem, colDungeon, colMission, colArea, colLand, colRecipe, colTrade},
	append(slices.Clone(evoKinds), evoMats...)...), raidColumns...)

// cuParseRow reads a row: an object; the columns of cuColumns are kept (a value that is
// not text keeps its JSON encoding). names: all the column names, sorted.
func cuParseRow(raw json.RawMessage, wantNames bool) (row cuRow, names []string, allText bool, err error) {
	var m map[string]json.RawMessage
	if err = json.Unmarshal(raw, &m); err != nil || m == nil {
		return row, nil, false, errors.New("not an object")
	}
	row.cols = make(map[string]string, 4)
	allText = true
	for _, c := range cuColumns {
		v, ok := m[c]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			row.cols[c] = s
		} else {
			row.cols[c] = string(v)
		}
	}
	if wantNames {
		names = make([]string, 0, len(m))
		for name, v := range m {
			names = append(names, name)
			if len(v) == 0 || v[0] != '"' {
				allText = false
			}
		}
		sort.Strings(names)
	}
	var buf bytes.Buffer
	if err = json.Compact(&buf, raw); err != nil {
		return row, nil, false, err
	}
	row.raw = buf.Bytes()
	return row, names, allText, nil
}

func cuParseRows(raws []json.RawMessage) ([]cuRow, error) {
	out := make([]cuRow, 0, len(raws))
	for i, raw := range raws {
		r, _, _, err := cuParseRow(raw, false)
		if err != nil {
			return nil, errors.New("row #" + strconv.Itoa(i+1) + " is " + err.Error())
		}
		out = append(out, r)
	}
	return out, nil
}

// ---- the client's tables: AES-128-ECB, PKCS#7, Base64 ----

func cuCipherKey(key string) []byte {
	k := make([]byte, 16)
	copy(k, key)
	return k
}

func cuDecryptPart(blob []byte, key string) ([]json.RawMessage, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(blob)))
	if err != nil || len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, errors.New("not a Base64 block of AES data")
	}
	block, _ := aes.NewCipher(cuCipherKey(key))
	for i := 0; i < len(raw); i += aes.BlockSize {
		block.Decrypt(raw[i:i+aes.BlockSize], raw[i:i+aes.BlockSize])
	}
	pad := int(raw[len(raw)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(raw) {
		return nil, errors.New("bad padding (wrong key?)")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw[:len(raw)-pad], &rows); err != nil {
		return nil, errors.New("not a JSON list of rows")
	}
	return rows, nil
}

func cuEncryptPart(rows []json.RawMessage, key string) []byte {
	var plain bytes.Buffer
	plain.WriteByte('[')
	for i, r := range rows {
		if i > 0 {
			plain.WriteByte(',')
		}
		plain.Write(r)
	}
	plain.WriteByte(']')
	pad := aes.BlockSize - plain.Len()%aes.BlockSize
	plain.Write(bytes.Repeat([]byte{byte(pad)}, pad))
	raw := plain.Bytes()
	block, _ := aes.NewCipher(cuCipherKey(key))
	for i := 0; i < len(raw); i += aes.BlockSize {
		block.Encrypt(raw[i:i+aes.BlockSize], raw[i:i+aes.BlockSize])
	}
	out := make([]byte, base64.StdEncoding.EncodedLen(len(raw)))
	base64.StdEncoding.Encode(out, raw)
	return out
}

// mstPartFileName returns the name of a part, as the client requests it.
func mstPartFileName(version int32, fileKey string, part, count int32) string {
	name := "Ver" + strconv.Itoa(int(version)) + "_" + fileKey
	if count != 1 {
		name += "_" + strconv.Itoa(int(part))
	}
	return name + ".dat"
}

// ---- reading the file ----

type clientUnitsFile struct {
	units   []string
	rows    map[string][]json.RawMessage
	archive []json.RawMessage // archive records (extension X10)
	items   []string          // items to make known to the client (2026-11-14)
}

// rowTablesText returns the tables for which the file can carry rows.
func rowTablesText() string {
	var names []string
	for _, s := range clientTableSpecs {
		names = append(names, s.File)
	}
	return strings.Join(names, ", ")
}

// parseClientUnitsForm checks the form of the file, without reading anything else.
func parseClientUnitsForm(b []byte) (*clientUnitsFile, error) {
	return parseClientUnitsFormOf(b, false)
}

// parseClientUnitsFormOf checks the form of server/client_units.json, or (workshop,
// extension X17) that of server/client_units_workshop.json: the same, except that units may
// be missing when items names an item (a workshop that publishes only items).
func parseClientUnitsFormOf(b []byte, workshop bool) (*clientUnitsFile, error) {
	name := "client_units.json"
	if workshop {
		name = "client_units_workshop.json"
	}
	if len(b) > kMaxClientUnitsBytes {
		return nil, refuse(name + " is " + strconv.Itoa(len(b)) + " bytes; at most " + strconv.Itoa(kMaxClientUnitsBytes>>20) + " MiB is read.")
	}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, refuse("The file is not a JSON object: {\"format\": 1, \"units\": [...], \"rows\": {...}}.")
	}
	if dec.More() {
		return nil, refuse("The file has text after its JSON object.")
	}
	for name := range top {
		if name != "format" && name != "units" && name != "rows" && name != "archive" && name != "items" {
			return nil, refuse("Unknown top-level key \"" + name + "\"; a client_units.json has format, units, rows, archive and items.")
		}
	}
	if string(bytes.TrimSpace(top["format"])) != "1" {
		return nil, refuse("format must be 1.")
	}
	f := &clientUnitsFile{rows: map[string][]json.RawMessage{}}
	if _, listed := top["units"]; listed || !workshop {
		if err := json.Unmarshal(top["units"], &f.units); err != nil || len(f.units) == 0 {
			return nil, refuse("units must be a non-empty list of unit ids written as text ([\"750257\"]).")
		}
	}
	if len(f.units) > kMaxClientUnits {
		return nil, refuse("units lists " + strconv.Itoa(len(f.units)) + " units; at most " + strconv.Itoa(kMaxClientUnits) + " are taken.")
	}
	seen := map[string]bool{}
	for _, u := range f.units {
		if n, err := strconv.ParseUint(u, 10, 31); err != nil || n == 0 || strconv.FormatUint(n, 10) != u {
			return nil, refuse("\"" + u + "\" is not a unit id (digits only, no leading zero).")
		}
		if seen[u] {
			return nil, refuse("Unit " + u + " is listed twice.")
		}
		seen[u] = true
	}
	if raw, ok := top["rows"]; ok {
		var tables map[string]json.RawMessage
		if err := json.Unmarshal(raw, &tables); err != nil || tables == nil {
			return nil, refuse("rows must be an object: {\"<table>.json\": [rows...]}.")
		}
		for name, list := range tables {
			if _, ok := rowSpecOf(name); !ok {
				return nil, refuse("rows names " + name + ", which is not a unit table this file adds rows to (" + rowTablesText() +
					") nor " + clientItemSpec.File + ".")
			}
			var rows []json.RawMessage
			if err := json.Unmarshal(list, &rows); err != nil || len(rows) == 0 {
				return nil, refuse("rows." + name + " must be a non-empty list of rows.")
			}
			f.rows[name] = rows
		}
	}
	if raw, ok := top["archive"]; ok {
		if err := json.Unmarshal(raw, &f.archive); err != nil || len(f.archive) == 0 {
			return nil, refuse("archive must be a non-empty list of unit archive records, written like the records of unit.json.")
		}
		if len(f.archive) > kMaxClientArchive {
			return nil, refuse("archive lists " + strconv.Itoa(len(f.archive)) + " records; at most " + strconv.Itoa(kMaxClientArchive) + " are taken.")
		}
	}
	// The items that the client does not know (2026-11-14): optional, read like units.
	if raw, ok := top["items"]; ok {
		if err := json.Unmarshal(raw, &f.items); err != nil || len(f.items) == 0 {
			return nil, refuse("items must be a non-empty list of item ids written as text ([\"700003\"]).")
		}
		if len(f.items) > kMaxClientItems {
			return nil, refuse("items lists " + strconv.Itoa(len(f.items)) + " items; at most " + strconv.Itoa(kMaxClientItems) + " are taken.")
		}
		seen := map[string]bool{}
		for _, it := range f.items {
			if n, err := strconv.ParseUint(it, 10, 31); err != nil || n == 0 || strconv.FormatUint(n, 10) != it {
				return nil, refuse("\"" + it + "\" is not an item id (digits only, no leading zero).")
			}
			if seen[it] {
				return nil, refuse("Item " + it + " is listed twice.")
			}
			seen[it] = true
		}
	}
	if workshop && len(f.units) == 0 && len(f.items) == 0 && len(f.rows["unit_mst.json"]) == 0 {
		return nil, refuse("The file lists no unit and no item: units or items must name at least one " +
			"(or rows.unit_mst.json set the alternate frames of a unit the client knows).")
	}
	return f, nil
}

// ---- two files validated as one (extension X17) ----

// cuWithPrefix returns the same rejection reason, preceded by prefix (other errors as is).
func cuWithPrefix(prefix string, err error) error {
	var r *overlayRefusal
	if errors.As(err, &r) {
		return refuse(prefix + r.msg)
	}
	return err
}

// cuBothFilesText is the start of the rejections of the combined validation.
const cuBothFilesText = "server/client_units.json and server/client_units_workshop.json, judged as one file: "

// mergeClientUnitsForms merges the two files into one (lists appended). An id present in
// both (unit, item, table row by its key, archive record) gets the whole rejected:
// neither file replaces the other.
func mergeClientUnitsForms(main, workshop *clientUnitsFile) (*clientUnitsFile, error) {
	both := func(what string) error {
		return refuse(cuBothFilesText + what + " is in both files; a content belongs to one of them only.")
	}
	out := &clientUnitsFile{rows: map[string][]json.RawMessage{}}
	for _, l := range []struct {
		what      string
		a, b, dst *[]string
	}{{"Unit ", &main.units, &workshop.units, &out.units}, {"Item ", &main.items, &workshop.items, &out.items}} {
		seen := map[string]bool{}
		for _, id := range *l.a {
			seen[id] = true
		}
		for _, id := range *l.b {
			if seen[id] {
				return nil, both(l.what + id)
			}
		}
		*l.dst = append(slices.Clone(*l.a), *l.b...)
	}
	names := map[string]bool{}
	for name := range main.rows {
		names[name] = true
	}
	for name := range workshop.rows {
		names[name] = true
	}
	for name := range names {
		spec, _ := rowSpecOf(name)
		keys := map[string]bool{}
		for _, raw := range main.rows[name] {
			if r, _, _, err := cuParseRow(raw, false); err == nil {
				keys[r.key(spec.Key)] = true
			}
		}
		for _, raw := range workshop.rows[name] {
			if r, _, _, err := cuParseRow(raw, false); err == nil && keys[r.key(spec.Key)] {
				return nil, both("Row " + keyLabel(r.key(spec.Key)) + " of rows." + name)
			}
		}
		out.rows[name] = append(slices.Clone(main.rows[name]), workshop.rows[name]...)
	}
	recordID := func(raw json.RawMessage) string {
		var rec struct {
			ID json.Number `json:"id"`
		}
		if json.Unmarshal(raw, &rec) != nil {
			return ""
		}
		return rec.ID.String()
	}
	ids := map[string]bool{}
	for _, raw := range main.archive {
		if id := recordID(raw); id != "" {
			ids[id] = true
		}
	}
	for _, raw := range workshop.archive {
		if id := recordID(raw); id != "" && ids[id] {
			return nil, both("Archive record " + id)
		}
	}
	out.archive = append(slices.Clone(main.archive), workshop.archive...)
	return out, nil
}

// judgeClientUnitsFiles (extension X17) validates server/client_units.json and
// server/client_units_workshop.json as a single file. Without the second, the usual
// validation, byte for byte (judgeClientUnits).
func judgeClientUnitsFiles(main []byte, hasMain bool, workshop []byte, hasWorkshop bool, src ClientUnitsSource) (*clientUnits, error) {
	if !hasWorkshop {
		return judgeClientUnits(main, src)
	}
	f, err := parseClientUnitsFormOf(workshop, true)
	if err != nil {
		return nil, cuWithPrefix(PathClientUnitsWorkshop+": ", err)
	}
	prefix := PathClientUnitsWorkshop + ": "
	if hasMain {
		mf, err := parseClientUnitsForm(main)
		if err != nil {
			return nil, cuWithPrefix(PathClientUnits+": ", err)
		}
		if f, err = mergeClientUnitsForms(mf, f); err != nil {
			return nil, err
		}
		prefix = cuBothFilesText
	}
	c, err := judgeClientUnitsForm(f, src)
	if err != nil {
		return nil, cuWithPrefix(prefix, err)
	}
	return c, nil
}

// ---- archive records (extension X10) ----

// Columns of unit_mst that an archive record copies.
const (
	colElement = "iNy0ZU5M"
	colMinHp   = "UZ1Bj7w2"
	colMinAtk  = "i9Tn7kYr"
	colMinDef  = "q78KoWsg"
	colMinRec  = "92ij6UGB"
)

// archiveImageIDs returns the units of the image's archive (<archive_root>/unit.json).
func archiveImageIDs(dir string) (map[string]bool, error) {
	b, err := storage.ReadFile(filepath.Join(dir, "unit.json"))
	if err != nil {
		return nil, refuse("The game's own unit.json could not be read: " + errnoText(err) + ".")
	}
	var records []struct {
		ID json.Number `json:"id"`
	}
	if err := json.Unmarshal(b, &records); err != nil {
		return nil, refuse("The game's own unit.json is not a list of records.")
	}
	ids := make(map[string]bool, len(records))
	for _, r := range records {
		ids[r.ID.String()] = true
	}
	return ids, nil
}

// judgeArchiveRecords validates the records that the file adds to the unit archive. Each
// one reads like a record of unit.json, names a unit of the server's tables that the
// client knows (its table, or units of the file), does not already exist in the image's
// archive, and agrees with unit_mst on what the server reads from it: rarity, element,
// Brave Burst, SBB, level 1 stats. A unit becomes giftable only if the client knows
// it.
func judgeArchiveRecords(raws []json.RawMessage, serverUnits map[string]json.RawMessage,
	listed, clientKnows map[string]bool, archiveDir string) ([]packets.UnitRecord, error) {
	var image map[string]bool
	if archiveDir != "" {
		ids, err := archiveImageIDs(archiveDir)
		if err != nil {
			return nil, err
		}
		image = ids
	}
	out := make([]packets.UnitRecord, 0, len(raws))
	seen := map[string]bool{}
	for n, raw := range raws {
		var rec packets.UnitRecord
		if why := ReadStrict(&rec, string(raw)); why != nil {
			return nil, refuse("Archive record #" + strconv.Itoa(n+1) + " does not read like a record of unit.json: " + *why)
		}
		id := strconv.FormatUint(uint64(rec.ID), 10)
		label := "Archive record " + id
		switch {
		case rec.ID == 0:
			return nil, refuse("Archive record #" + strconv.Itoa(n+1) + " has no unit id.")
		case seen[id]:
			return nil, refuse(label + " is listed twice.")
		case len(rec.Stats) == 0 || len(rec.Stats) > 2:
			return nil, refuse(label + " must carry one or two stats rows (level 1, then the level cap).")
		}
		seen[id] = true
		rowText, ok := serverUnits[id]
		if !ok {
			return nil, refuse(label + ": the unit is not in the server's unit_mst.")
		}
		if image[id] {
			return nil, refuse(label + ": the unit already has a record in the game's own unit.json; this file only adds records.")
		}
		if !listed[id] && !clientKnows[id] {
			return nil, refuse(label + ": the client does not know this unit, and giving it would crash the game; list it in units.")
		}
		var row map[string]string
		if err := json.Unmarshal(rowText, &row); err != nil {
			return nil, refuse(label + ": the unit's unit_mst row is not an object of text values.")
		}
		skill := func(col string) string {
			if notZero(row[col]) {
				return row[col]
			}
			return ""
		}
		u32 := func(v packets.U32Int) string { return strconv.FormatUint(uint64(v), 10) }
		for _, c := range []struct{ what, got, want string }{
			{"rarity", u32(rec.Rarity), row[colRarity]},
			{"element", u32(rec.Element), row[colElement]},
			{"bb_id", rec.BbID, skill(colSkill)},
			{"sbb_id", rec.SbbID, skill(colSbb)},
			{"stats[0].hp", u32(rec.Stats[0].Hp), row[colMinHp]},
			{"stats[0].atk", u32(rec.Stats[0].Atk), row[colMinAtk]},
			{"stats[0].def", u32(rec.Stats[0].Def), row[colMinDef]},
			{"stats[0].rec", u32(rec.Stats[0].Rec), row[colMinRec]},
		} {
			if c.got != c.want {
				return nil, refuse(label + ": " + c.what + " is \"" + c.got + "\", unit_mst says \"" + c.want + "\".")
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// ---- validation ----

// cuServerTable reads a server table: its rows.
func cuServerTable(src ClientUnitsSource, spec clientTableSpec) ([]cuRow, []string, error) {
	b, err := storage.ReadFile(filepath.Join(src.MstRoot, spec.File))
	if err != nil {
		return nil, nil, refuse("The game's own " + spec.File + " could not be read: " + errnoText(err) + ".")
	}
	return cuServerRowsOf(b, spec, src.memo)
}

// cuServerItemTable (2026-11-14) reads the server's item_mst as startup loads it before
// the file's rows: the image's table, merged with server/mst/item_mst.json when that
// override is accepted (MergedMstText, then the cache's typed read); if rejected, the
// image's table. Nothing is recorded in the overrides report. adds: the file adds rows;
// an override that merges but does not parse would then make the cache load the image's
// table without them (the merged text, rows included, is discarded entirely):
// rejected.
func cuServerItemTable(src ClientUnitsSource, adds bool) ([]cuRow, []string, error) {
	spec := clientItemSpec
	if src.BalanceRoot != "" {
		if path := filepath.Join(src.BalanceRoot, "server", "mst", spec.File); isRegularFile(path) {
			over, err1 := readOverlayBytes(path)
			base, err2 := readOverlayBytes(filepath.Join(src.MstRoot, spec.File))
			if err1 == nil && err2 == nil {
				var status MstStatus
				if text, err := mergeMst(base, over, spec.File, &status); err == nil {
					rerr := itemRowsRead([]byte(text))
					if rerr == nil {
						return cuServerRowsOf([]byte(text), spec, src.memo)
					}
					if adds {
						return nil, nil, refuse("server/mst/item_mst.json merges, but the merged table does not read (" +
							PlainReadError(rerr, []byte(text)) + "): the server would load item_mst without the rows of this file. Fix or remove that overlay first.")
					}
				}
			}
		}
	}
	return cuServerTable(src, spec)
}

// itemRowsRead runs the cache's typed read of item_mst (internal/cache, loadMstCache) on
// this text: nil if it accepts it.
func itemRowsRead(text []byte) error {
	_, err := util.DecodeJSONWrapped[packets.ItemMst](text, clientItemSpec.Wrapper)
	return err
}

// leadingNumber reports whether the value starts with a number (minus sign allowed).
func leadingNumber(v string) bool {
	i := 0
	if i < len(v) && v[i] == '-' {
		i++
	}
	start := i
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	return i > start
}

// sphereShapeProblem (2026-11-14) returns "" if the item row is not a sphere (h0K7wjeH 3
// or 6) or if its shape reads like that of the game's spheres; otherwise the end of the
// rejection. A light check: as many groups separated by @ in the skill types (hjAy9St3)
// as in their parameters (2Smu5Mtq), each type a positive integer, each parameter
// (separated by commas) starting with a number, the thumbnail (Mt3Y0bo5) given. The
// parameters are not checked more tightly: the 1,054 spheres of the server and client
// tables have decimals ("0.5"), values joined by &, $ or : ("1&2&3,100", "1:3:5,1"), a
// trailing &, a trailing line break, and two a Japanese text ("0:無し"). All pass this
// check (checked on 2026-11-14).
// SphereShapeProblem is sphereShapeProblem for the creation workshop (batch AT4): "" if
// the item row raw is not a sphere or has its shape; otherwise the end of the X9 rejection.
func SphereShapeProblem(raw json.RawMessage) string { return sphereShapeProblem(raw) }

func sphereShapeProblem(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "whose row cannot be read"
	}
	text := func(col string) string { s, _ := m[col].(string); return s }
	if t := text(colItemType); t != "3" && t != "6" {
		return ""
	}
	skills, params := strings.Split(text(colItemSkills), "@"), strings.Split(text(colItemParams), "@")
	if len(skills) != len(params) {
		return "whose " + colItemSkills + " (its skill types) has " + strconv.Itoa(len(skills)) + " group(s) separated by @ and " +
			colItemParams + " (their parameters) " + strconv.Itoa(len(params)) + "; each skill type needs its group of parameters"
	}
	for _, s := range skills {
		if n, err := strconv.ParseUint(s, 10, 31); err != nil || n == 0 || strconv.FormatUint(n, 10) != s {
			return "whose skill type \"" + s + "\" in " + colItemSkills + " is not a positive whole number"
		}
	}
	for _, g := range params {
		for _, v := range strings.Split(g, ",") {
			if !leadingNumber(v) {
				return "whose parameters \"" + g + "\" in " + colItemParams + " are not numbers separated by commas"
			}
		}
	}
	if text(colItemThumb) == "" {
		// No string that starts with "with": the PostgreSQL inventory would take it for SQL.
		return "whose thumbnail (" + colItemThumb + ") is empty"
	}
	return ""
}

// columnsRefusal returns nil if the row (label) carries exactly the columns of table file
// (names, sorted); otherwise the rejection, which names the missing and unknown columns.
func columnsRefusal(label, file string, names, rowNames []string) error {
	if slices.Equal(rowNames, names) {
		return nil
	}
	var missing, unknown []string
	for _, c := range names {
		if !slices.Contains(rowNames, c) {
			missing = append(missing, c)
		}
	}
	for _, c := range rowNames {
		if !slices.Contains(names, c) {
			unknown = append(unknown, c)
		}
	}
	why := label + " does not carry the columns of " + file
	if len(missing) > 0 {
		why += "; missing: " + strings.Join(missing, ", ")
	}
	if len(unknown) > 0 {
		why += "; unknown: " + strings.Join(unknown, ", ")
	}
	return refuse(why + ".")
}

// cuServerRows returns the rows of a server table (b: its text) and its column names.
func cuServerRows(b []byte, spec clientTableSpec) ([]cuRow, []string, error) {
	var doc map[string][]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil || doc[spec.Wrapper] == nil {
		return nil, nil, refuse("The game's own " + spec.File + " is not {\"" + spec.Wrapper + "\": [rows]}.")
	}
	raws := doc[spec.Wrapper]
	if len(raws) == 0 {
		return nil, nil, refuse("The game's own " + spec.File + " has no rows.")
	}
	_, names, _, err := cuParseRow(raws[0], true)
	if err != nil {
		return nil, nil, refuse("The game's own " + spec.File + " has a row that is not an object.")
	}
	rows, err := cuParseRows(raws)
	if err != nil {
		return nil, nil, refuse("The game's own " + spec.File + ": " + err.Error() + ".")
	}
	return rows, names, nil
}

// cuBaseVersions reads version_info_mst.json: the version and part count of each table.
func cuBaseVersions(src ClientUnitsSource) (map[string][2]int32, error) {
	b, err := storage.ReadFile(filepath.Join(src.MstRoot, "version_info_mst.json"))
	if err != nil {
		return nil, refuse("version_info_mst.json could not be read: " + errnoText(err) + ".")
	}
	var doc map[string][]map[string]string
	if err := json.Unmarshal(b, &doc); err != nil || len(doc) != 1 {
		return nil, refuse("version_info_mst.json is not one list of rows.")
	}
	out := map[string][2]int32{}
	for _, rows := range doc {
		for _, r := range rows {
			v, err1 := strconv.ParseInt(r["d2RFtP8T"], 10, 32)
			n, err2 := strconv.ParseInt(r["H6k1LIxC"], 10, 32)
			if err1 == nil && err2 == nil && v > 0 && n > 0 {
				out[r["moWQ30GH"]] = [2]int32{int32(v), int32(n)}
			}
		}
	}
	return out, nil
}

// cuClientTable reads the table in use on the client: its parts and their rows.
func cuClientTable(src ClientUnitsSource, spec clientTableSpec, versions map[string][2]int32) (files []string, parts [][]json.RawMessage, version int32, err error) {
	files, cps, version, err := cuClientParts(src, spec, versions)
	if err != nil {
		return nil, nil, 0, err
	}
	for _, p := range cps {
		parts = append(parts, p.raws)
	}
	return files, parts, version, nil
}

// cuClientParts is cuClientTable with the decrypted parts (their rows read on demand),
// through the dry-run validation memory when src.memo is true.
func cuClientParts(src ClientUnitsSource, spec clientTableSpec, versions map[string][2]int32) (files []string, parts []*cuPart, version int32, err error) {
	vc, ok := versions[spec.ID]
	if !ok {
		return nil, nil, 0, refuse("version_info_mst.json has no " + spec.ID + " row, so the client's table cannot be found.")
	}
	version = vc[0]
	for _, root := range append([]string{src.BalanceRoot}, src.AssetRoots...) {
		if root != "" && isRegularFile(filepath.Join(root, "content", spec.ID, "manifest.json")) {
			return nil, nil, 0, refuse("content/" + spec.ID + "/manifest.json already publishes " + spec.ID +
				" by hand; client_units.json builds on the game's own tables only. Remove one of the two.")
		}
	}
	for i := int32(1); i <= vc[1]; i++ {
		name := mstPartFileName(version, spec.FileKey, i, vc[1])
		path := ""
		for _, root := range src.AssetRoots {
			if p := filepath.Join(root, "mst", name); isRegularFile(p) {
				path = p
				break
			}
		}
		if path == "" {
			return nil, nil, 0, refuse("The client's " + spec.ID + " part mst/" + name + " is not in the game content.")
		}
		blob, err := storage.ReadFile(path)
		if err != nil {
			return nil, nil, 0, refuse("The client's " + spec.ID + " part mst/" + name + " could not be read: " + errnoText(err) + ".")
		}
		part, err := cuClientPartOf(blob, spec.key(), src.memo)
		if err != nil {
			return nil, nil, 0, refuse("The client's " + spec.ID + " part mst/" + name + " could not be decoded: " + err.Error() + ".")
		}
		files = append(files, path)
		parts = append(parts, part)
	}
	return files, parts, version, nil
}

func notZero(id string) bool { return id != "" && id != "0" }

// judgeClientUnits validates the whole file against the server's and the client's tables.
func judgeClientUnits(b []byte, src ClientUnitsSource) (*clientUnits, error) {
	f, err := parseClientUnitsForm(b)
	if err != nil {
		return nil, err
	}
	return judgeClientUnitsForm(f, src)
}

// judgeClientUnitsForm validates a parsed file (or the two files merged, extension X17)
// against the server's and the client's tables.
func judgeClientUnitsForm(f *clientUnitsFile, src ClientUnitsSource) (*clientUnits, error) {
	listed := map[string]bool{}
	for _, u := range f.units {
		listed[u] = true
	}

	// The server's tables, with the file's rows merged (replacement by key, or addition).
	merged := map[string][]cuRow{}
	fromFile := map[string]map[string]bool{} // table -> keys given by the file
	nrows := 0
	var unitsAdded []string // units added to the server's unit_mst by the file (2026-11-14)
	// Extension X38: the units the client knows whose empty alternate frames the file sets
	// (unit -> the columns set), in file order.
	altFix := map[string][]string{}
	var altOrder []string
	for _, spec := range clientTableSpecs {
		base, names, err := cuServerTable(src, spec)
		if err != nil {
			return nil, err
		}
		given := map[string]bool{}
		index := map[string]int{}
		for i, r := range base {
			index[r.key(spec.Key)] = i
		}
		for n, raw := range f.rows[spec.File] {
			label := "Row #" + strconv.Itoa(n+1) + " of rows." + spec.File
			row, rowNames, allText, err := cuParseRow(raw, true)
			if err != nil || !allText {
				return nil, refuse(label + " must be an object of text values, like the table's own rows.")
			}
			if err := columnsRefusal(label, spec.File, names, rowNames); err != nil {
				return nil, err
			}
			k := row.key(spec.Key)
			if strings.Trim(k, "\x1f") == "" {
				return nil, refuse(label + " has an empty " + strings.Join(spec.Key, " + ") + ".")
			}
			if given[k] {
				return nil, refuse("Row " + keyLabel(k) + " of rows." + spec.File + " is listed twice.")
			}
			given[k] = true
			if spec.File == "unit_mst.json" {
				// A unit row corrects the server's (only the columns of unitRowFixable
				// change) or, since 2026-11-14, adds a unit that the server's unit_mst
				// lacks (a community creation): the unit is then in units of the same
				// file, and validated as complete like the others, further down.
				i, ok := index[k]
				if !ok {
					if !listed[k] {
						return nil, refuse(label + ": unit " + k + " is not in the server's unit_mst and not in units; a row may add only a unit this file lists.")
					}
					index[k] = len(base)
					base = append(base, row)
					nrows++
					unitsAdded = append(unitsAdded, k)
					continue
				}
				cols, ok := diffColumns(base[i].raw, row.raw)
				if !ok || len(cols) == 0 {
					return nil, refuse(label + " (unit " + k + ") changes nothing in the server's row.")
				}
				var alt []string
				for _, c := range cols {
					if _, frame := altImageFrames[c]; frame {
						alt = append(alt, c)
					}
				}
				for _, c := range cols {
					if _, frame := altImageFrames[c]; frame {
						// Extension X38: an empty alternate frame set; the game's alternate
						// artworks stay as they are.
						if old := rowText(base[i].raw, c); strings.TrimSpace(old) != "" {
							return nil, refuse(label + " (unit " + k + ") changes its alternate frame " + c + " (\"" + old +
								"\"); only an empty one can be set: the game's alternate artworks are never replaced.")
						}
						if why := checkImageFrame(row.raw, c); why != "" {
							return nil, refuse(label + " (unit " + k + "): " + why + ".")
						}
						continue
					}
					if !listed[k] && len(alt) > 0 {
						return nil, refuse(label + " (unit " + k + ") changes column " + c + "; a unit that is not in units can only get its empty alternate frames (" +
							strings.Join(slices.Sorted(maps.Keys(altImageFrames)), ", ") + ").")
					}
					if !unitRowFixable[c] {
						return nil, refuse(label + " (unit " + k + ") changes column " + c + "; only " + unitRowFixableText() + " can be corrected.")
					}
					if _, frame := imageFrames[c]; frame {
						if why := checkImageFrame(row.raw, c); why != "" {
							return nil, refuse(label + " (unit " + k + "): " + why + ".")
						}
					}
				}
				if len(alt) > 0 && !listed[k] {
					slices.Sort(alt)
					altFix[k] = alt
					altOrder = append(altOrder, k)
				}
			}
			if i, ok := index[k]; ok {
				base[i] = row
			} else {
				index[k] = len(base)
				base = append(base, row)
			}
			nrows++
		}
		merged[spec.File], fromFile[spec.File] = base, given
	}

	// Each unit: complete, and what belongs to it.
	owned := map[string]map[string]bool{} // table -> keys of the rows of the file's units
	for _, spec := range clientTableSpecs {
		owned[spec.File] = map[string]bool{}
	}
	// has: does a row of the merged table file have id in column col? The values of a
	// column are collected once (batch AT4b: the row-by-row search, for each unit, took
	// nearly half of the validation of a batch of 328 units).
	hasIndex := map[string]map[string]bool{}
	has := func(file, col, id string) bool {
		k := file + "\x00" + col
		idx, ok := hasIndex[k]
		if !ok {
			idx = make(map[string]bool, len(merged[file]))
			for _, r := range merged[file] {
				idx[r.cols[col]] = true
			}
			hasIndex[k] = idx
		}
		return idx[id]
	}
	// The rows of each unit in the SP enhancement tables, in table order, and the
	// enhancements by id (the last one wins): collected once.
	byUnit := func(file string) map[string][]cuRow {
		out := map[string][]cuRow{}
		for _, r := range merged[file] {
			out[r.cols[colUnit]] = append(out[r.cols[colUnit]], r)
		}
		return out
	}
	feCategories, feLinks := byUnit("unit_fe_category_mst.json"), byUnit("unit_fe_skill_mst.json")
	fe := map[string]cuRow{}
	for _, r := range merged["fe_skill_mst.json"] {
		fe[r.cols[colFeSkill]] = r
	}
	units := map[string]cuRow{}
	for _, r := range merged["unit_mst.json"] {
		if listed[r.cols[colUnit]] {
			units[r.cols[colUnit]] = r
		}
	}
	for _, u := range f.units {
		row, ok := units[u]
		if !ok {
			return nil, refuse("Unit " + u + " is not in the server's unit_mst.")
		}
		owned["unit_mst.json"][u] = true
		if !has("unit_cgs_mst.json", colUnit, u) {
			return nil, refuse("Unit " + u + " has no unit_cgs_mst row (its animations).")
		}
		owned["unit_cgs_mst.json"][u] = true
		for _, s := range []struct{ col, what string }{{colSkill, "Brave Burst"}, {colSbb, "Super Brave Burst"}, {colUbb, "Ultimate Brave Burst"}} {
			id := row.cols[s.col]
			if !notZero(id) {
				continue
			}
			for _, file := range []string{"skill_mst.json", "skill_level_mst.json"} {
				if !has(file, colSkill, id) {
					return nil, refuse("Unit " + u + ": its " + s.what + " " + id + " is not in " + file + ".")
				}
				owned[file][id] = true
			}
		}
		if id := row.cols[colLeader]; notZero(id) {
			if !has("leader_skill_mst.json", colLeader, id) {
				return nil, refuse("Unit " + u + ": its leader skill " + id + " is not in leader_skill_mst.json.")
			}
			owned["leader_skill_mst.json"][id] = true
		}
		if id := row.cols[colExtra]; notZero(id) {
			if !has("extra_passive_skill_mst.json", colExtra, id) {
				return nil, refuse("Unit " + u + ": its extra skill " + id + " is not in extra_passive_skill_mst.json.")
			}
			owned["extra_passive_skill_mst.json"][id] = true
		}
		// Its texts (description, lines): the client reads its row without looking it up,
		// at the end of a fusion (UnitCommentMst::getCommentMix): without it, it crashes.
		if !has("unit_comment_mst.json", colUnit, u) {
			return nil, refuse("Unit " + u + " has no unit_comment_mst row (its texts); the client crashes at the end of a fusion without it.")
		}
		owned["unit_comment_mst.json"][u] = true
		cats := map[string]bool{}
		for _, r := range feCategories[u] {
			cats[r.cols[colCategory]] = true
			owned["unit_fe_category_mst.json"][r.key([]string{colUnit, colCategory})] = true
		}
		mine := map[string]bool{}
		links := feLinks[u]
		for _, r := range links {
			mine[r.cols[colFeSkill]] = true
		}
		if row.cols[colRarity] == "8" && len(links) == 0 {
			return nil, refuse("Unit " + u + " is an Omni unit (rarity 8) with no SP enhancement: give its unit_fe_category_mst, unit_fe_skill_mst and fe_skill_mst rows.")
		}
		for _, l := range links {
			id := l.cols[colFeSkill]
			skill, ok := fe[id]
			if !ok {
				return nil, refuse("Unit " + u + ": SP enhancement " + id + " is not in fe_skill_mst.json.")
			}
			if n, err := strconv.Atoi(skill.cols[colFeCost]); err != nil || n <= 0 {
				return nil, refuse("Unit " + u + ": SP enhancement " + id + " costs nothing (" + colFeCost + " must be above 0); the server would refuse to teach it.")
			}
			if !cats[l.cols[colCategory]] {
				return nil, refuse("Unit " + u + ": SP enhancement " + id + " is in category " + l.cols[colCategory] + ", which has no unit_fe_category_mst row.")
			}
			if needs := l.cols[colFeNeeds]; notZero(needs) {
				for _, term := range strings.Split(needs, "/") {
					kind, dep, ok := strings.Cut(term, "@")
					if !ok || kind != "1" || !mine[dep] {
						return nil, refuse("Unit " + u + ": SP enhancement " + id + " depends on \"" + term + "\", which is not \"1@<one of its enhancements>\".")
					}
				}
			}
			owned["unit_fe_skill_mst.json"][l.key([]string{colUnit, colFeSkill})] = true
			owned["fe_skill_mst.json"][id] = true
		}
	}
	// The evolutions that start from a unit of the file or lead to one. They are published
	// only if the client knows everything they name: validated further down, with its unit
	// table (evoUnknown).
	evoSpec, _ := clientTableSpecOf("unit_evo_mst.json")
	for _, r := range merged[evoSpec.File] {
		if listed[r.cols[colUnit]] || listed[r.cols[colEvoTarget]] {
			owned[evoSpec.File][r.key(evoSpec.Key)] = true
		}
	}
	// A row of the file that belongs to none of its units: rejected.
	for _, spec := range clientTableSpecs {
		for k := range fromFile[spec.File] {
			if spec.File == "unit_mst.json" && altFix[k] != nil {
				continue // extension X38: the alternate frames of a unit the client knows
			}
			if !owned[spec.File][k] {
				return nil, refuse("Row " + keyLabel(k) + " of rows." + spec.File + " belongs to no unit of this file.")
			}
		}
	}

	// The items that the client does not know (2026-11-14, batch 106): each in the server's
	// item_mst (after its server/mst/item_mst.json override), or added by a row of
	// rows.item_mst.json, never replaced; a sphere has the shape of the game's. Without items
	// or item rows, item_mst is not read: the previous path.
	listedItems := map[string]bool{}
	for _, it := range f.items {
		listedItems[it] = true
	}
	var itemsAdded []string
	if itemFile := clientItemSpec.File; len(f.items) > 0 || len(f.rows[itemFile]) > 0 {
		base, names, err := cuServerItemTable(src, len(f.rows[itemFile]) > 0)
		if err != nil {
			return nil, err
		}
		index := map[string]int{}
		for i, r := range base {
			index[r.cols[colItem]] = i
		}
		given := map[string]bool{}
		for n, raw := range f.rows[itemFile] {
			label := "Row #" + strconv.Itoa(n+1) + " of rows." + itemFile
			row, rowNames, allText, err := cuParseRow(raw, true)
			if err != nil || !allText {
				return nil, refuse(label + " must be an object of text values, like the table's own rows.")
			}
			if err := columnsRefusal(label, itemFile, names, rowNames); err != nil {
				return nil, err
			}
			k := row.cols[colItem]
			switch {
			case k == "":
				return nil, refuse(label + " has an empty " + colItem + ".")
			case given[k]:
				return nil, refuse("Row " + k + " of rows." + itemFile + " is listed twice.")
			case !listedItems[k]:
				return nil, refuse(label + ": item " + k + " is not in items; a row may add only an item this file lists.")
			}
			if _, ok := index[k]; ok {
				return nil, refuse(label + ": item " + k + " is already in the server's item_mst; a row may add only an item the server does not have.")
			}
			// The cache's typed read: a row it cannot read would make it load item_mst
			// without any of the file's rows.
			wrapped := append(append([]byte(`{"`+clientItemSpec.Wrapper+`":[`), row.raw...), "]}"...)
			if err := itemRowsRead(wrapped); err != nil {
				return nil, refuse(label + " (item " + k + ") does not read as a row of item_mst: " + PlainReadError(err, wrapped))
			}
			given[k] = true
			index[k] = len(base)
			base = append(base, row)
			nrows++
			itemsAdded = append(itemsAdded, k)
		}
		for _, it := range f.items {
			i, ok := index[it]
			if !ok {
				return nil, refuse("Item " + it + " is not in the server's item_mst and no row of rows." + itemFile + " adds it.")
			}
			if why := sphereShapeProblem(base[i].raw); why != "" {
				return nil, refuse("Item " + it + " is a sphere " + why + ".")
			}
		}
		merged[itemFile] = base
		owned[itemFile] = listedItems
	}

	// The client's tables: what each one lacks.
	versions, err := cuBaseVersions(src)
	if err != nil {
		return nil, err
	}
	out := &clientUnits{units: f.units, rows: f.rows, nrows: nrows, unitsAdded: unitsAdded, items: f.items, itemsAdded: itemsAdded}
	var clientUnitIDs map[string]bool // the client's unit table
	var clientItems map[string]bool   // its item table, read at the first item material
	// The client's item table, read once: for the evolution materials and, with items, to
	// publish it.
	var itemTable struct {
		done    bool
		files   []string
		parts   []*cuPart
		version int32
		err     error
	}
	clientItemTable := func() ([]string, []*cuPart, int32, error) {
		if !itemTable.done {
			itemTable.done = true
			itemTable.files, itemTable.parts, itemTable.version, itemTable.err = cuClientParts(src, clientItemSpec, versions)
		}
		return itemTable.files, itemTable.parts, itemTable.version, itemTable.err
	}
	// evoUnknown returns what an evolution names that the client will not know (its base, its
	// target, a unit or item material), "" if it knows everything. An evolution to a unit it
	// does not know would crash it.
	evoUnknown := func(r cuRow) (string, error) {
		unit := func(id string) bool { return listed[id] || clientUnitIDs[id] }
		for _, id := range []string{r.cols[colUnit], r.cols[colEvoTarget]} {
			if !unit(id) {
				return "unit " + id, nil
			}
		}
		for i, kindCol := range evoKinds {
			id := r.cols[evoMats[i]]
			if !notZero(id) {
				continue
			}
			switch r.cols[kindCol] {
			case "1":
				if !unit(id) {
					return "material unit " + id, nil
				}
			case "2":
				if listedItems[id] {
					continue // an item that the file publishes (2026-11-14)
				}
				if clientItems == nil {
					_, parts, _, err := clientItemTable()
					if err != nil {
						return "", err
					}
					clientItems = map[string]bool{}
					for _, part := range parts {
						rows, err := part.parsed()
						if err != nil {
							return "", refuse("The client's " + clientItemSpec.ID + ": " + err.Error() + ".")
						}
						for _, it := range rows {
							clientItems[it.cols[colItem]] = true
						}
					}
				}
				if !clientItems[id] {
					return "material item " + id, nil
				}
			default:
				return "material kind \"" + r.cols[kindCol] + "\"", nil
			}
		}
		return "", nil
	}
	// The eleven unit tables, then, with items, the item table (2026-11-14).
	published := clientTableSpecs
	if len(f.items) > 0 {
		published = append(slices.Clone(clientTableSpecs), clientItemSpec)
	}
	for _, spec := range published {
		var wanted []cuRow
		for _, r := range merged[spec.File] {
			if owned[spec.File][r.key(spec.Key)] {
				wanted = append(wanted, r)
			}
		}
		altRows := spec.File == "unit_mst.json" && len(altFix) > 0 // extension X38
		if len(wanted) == 0 && !altRows {
			continue
		}
		var files []string
		var cps []*cuPart
		var version int32
		if spec.ID == clientItemSpec.ID {
			files, cps, version, err = clientItemTable()
		} else {
			files, cps, version, err = cuClientParts(src, spec, versions)
		}
		if err != nil {
			return nil, err
		}
		parts := make([][]json.RawMessage, len(cps))
		known := map[string]bool{}
		where := map[string][2]int{} // key -> (part, index) in the client's table
		total := 0
		for i, part := range cps {
			parts[i] = part.raws
			rows, err := part.parsed()
			if err != nil {
				return nil, refuse("The client's " + spec.ID + " part " + strconv.Itoa(i+1) + ": " + err.Error() + ".")
			}
			for j, r := range rows {
				known[r.key(spec.Key)] = true
				where[r.key(spec.Key)] = [2]int{i, j}
			}
			total += len(rows)
		}
		if spec.File == "unit_mst.json" {
			clientUnitIDs = known
		}
		var added []json.RawMessage
		replaced := map[int]map[int]json.RawMessage{} // part -> index -> replacing row
		nreplaced := 0
		sum := sha256.New()
		sum.Write([]byte(spec.ID + "\x00" + strconv.Itoa(int(version)) + "\x00"))
		for _, r := range wanted {
			k := r.key(spec.Key)
			if known[k] {
				switch {
				case spec.File == "unit_mst.json":
					return nil, refuse("The client already knows unit " + k + "; listing it publishes nothing.")
				case spec.ID == clientItemSpec.ID:
					return nil, refuse("The client already knows item " + k + "; listing it publishes nothing.")
				case fromFile[spec.File][k]:
					// The texts of a row the client already has (2026-11-13): only the
					// columns of textColumns may differ from its row; it replaces it.
					at := where[k]
					cols, ok := diffColumns(parts[at[0]][at[1]], r.raw)
					why := ""
					switch {
					case !ok:
						why = "cannot be compared with the client's row"
					case len(cols) == 0:
						why = "already exists in the client's table, unchanged"
					}
					for _, c := range cols {
						if why == "" && !textColumns[spec.File][c] {
							why = "already exists in the client's table and changes its column " + c +
								"; only the texts of a row the client has can be replaced (" + textColumnsText(spec.File) + ")"
						}
					}
					if why != "" {
						return nil, refuse("Row " + keyLabel(k) + " of rows." + spec.File + " " + why + ".")
					}
					if replaced[at[0]] == nil {
						replaced[at[0]] = map[int]json.RawMessage{}
					}
					replaced[at[0]][at[1]] = r.raw
					nreplaced++
					sum.Write([]byte("~"))
					sum.Write(r.raw)
					sum.Write([]byte{0})
				}
				continue
			}
			if spec.File == "unit_evo_mst.json" {
				what, err := evoUnknown(r)
				if err != nil {
					return nil, err
				}
				if what != "" {
					if fromFile[spec.File][k] {
						return nil, refuse("Row " + keyLabel(k) + " of rows." + spec.File + " names " + what +
							", which the client does not know and this file does not publish; the client would crash on this evolution.")
					}
					out.evoLeft = append(out.evoLeft, keyLabel(k)+" ("+what+")")
					continue
				}
			}
			added = append(added, r.raw)
			sum.Write(r.raw)
			sum.Write([]byte{0})
		}
		if altRows {
			// Extension X38: the client's row of each unit, its alternate frames set, in place.
			rows := map[string]json.RawMessage{}
			for _, r := range merged[spec.File] {
				if altFix[r.key(spec.Key)] != nil {
					rows[r.key(spec.Key)] = r.raw
				}
			}
			for _, k := range altOrder {
				at, ok := where[k]
				if !known[k] || !ok {
					return nil, refuse("Row " + k + " of rows.unit_mst.json sets alternate frames of a unit the client does not know; " +
						"list it in units to publish it whole.")
				}
				raw, why := withAltFrames(parts[at[0]][at[1]], rows[k], altFix[k])
				if why != "" {
					return nil, refuse("Row " + k + " of rows.unit_mst.json sets alternate frames, but " + why + ".")
				}
				if replaced[at[0]] == nil {
					replaced[at[0]] = map[int]json.RawMessage{}
				}
				replaced[at[0]][at[1]] = raw
				nreplaced++
				sum.Write([]byte("~"))
				sum.Write(raw)
				sum.Write([]byte{0})
				out.altFrames = append(out.altFrames, k)
			}
		}
		if len(added) == 0 && nreplaced == 0 {
			continue
		}
		// The version: derived from the content. The same rows keep their number from one
		// startup to the next; changed rows get another one, which the client downloads
		// (it compares "server != local").
		v := int32(1000000 + binary.BigEndian.Uint32(sum.Sum(nil)[:4])%9000000)
		withText := func(i int) []json.RawMessage {
			rows := slices.Clone(parts[i])
			for j, raw := range replaced[i] {
				rows[j] = raw
			}
			return rows
		}
		lastIdx := len(parts) - 1
		rebuilt := map[int][]byte{} // dump parts rebuilt for a replaced text
		for i := range replaced {
			if i != lastIdx {
				rebuilt[i] = cuEncryptPart(withText(i), spec.key())
			}
		}
		last := append(withText(lastIdx), added...)
		out.tables = append(out.tables, clientTable{
			info: ClientTableInfo{ID: spec.ID, Version: v, Base: version, FileCount: int32(len(parts)),
				RecordNum: int32(total + len(added)), Added: len(added), Replaced: nreplaced, FileKey: spec.FileKey},
			fileKey: spec.FileKey, baseFiles: files, rebuilt: rebuilt, last: cuEncryptPart(last, spec.key()),
		})
	}
	if len(out.tables) == 0 {
		return nil, refuse("The client already has every row of these units; there is nothing to publish.")
	}
	// Go extension (X10): the archive records, validated against unit_mst and the client's table.
	if len(f.archive) > 0 {
		serverUnits := make(map[string]json.RawMessage, len(merged["unit_mst.json"]))
		for _, r := range merged["unit_mst.json"] {
			serverUnits[r.cols[colUnit]] = r.raw
		}
		records, err := judgeArchiveRecords(f.archive, serverUnits, listed, clientUnitIDs, src.ArchiveRoot)
		if err != nil {
			return nil, err
		}
		out.archive = records
	}
	return out, nil
}

// ClientUnitsVerdict is the dry-run verdict.
type ClientUnitsVerdict struct {
	Error   string
	Units   []string
	Rows    int
	Tables  []ClientTableInfo
	Archive int // records added to the unit archive (extension X10)
	EvoLeft int // evolutions left out (target, base or material unknown to the client)
	Added   int // units added to the server's unit_mst (2026-11-14)
	// Items: the items published to the client; ItemsAdded: those added to the server's
	// item_mst (2026-11-14).
	Items      []string
	ItemsAdded int
	// AltFrames: the units the client knows whose row is republished with alternate frames
	// (extension X38).
	AltFrames []string
}

func (c *clientUnits) infos() []ClientTableInfo {
	out := make([]ClientTableInfo, 0, len(c.tables))
	for _, t := range c.tables {
		info := t.info
		info.Source = PathClientUnits
		out = append(out, info)
	}
	return out
}

// ValidateClientUnits returns the verdict client_units.json would get at startup on these
// bytes, without recording anything.
func ValidateClientUnits(b []byte, src ClientUnitsSource) ClientUnitsVerdict {
	src.memo = true
	return verdictOf(judgeClientUnits(b, src))
}

// ValidateClientUnitsFiles (extension X17) returns the verdict that client_units.json and
// client_units_workshop.json would get at startup on these bytes (has false: absent),
// validated as a single file. Without the second, that of ValidateClientUnits.
func ValidateClientUnitsFiles(main []byte, hasMain bool, workshop []byte, hasWorkshop bool, src ClientUnitsSource) ClientUnitsVerdict {
	src.memo = true
	return verdictOf(judgeClientUnitsFiles(main, hasMain, workshop, hasWorkshop, src))
}

func verdictOf(c *clientUnits, err error) ClientUnitsVerdict {
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			return ClientUnitsVerdict{Error: r.msg}
		}
		return ClientUnitsVerdict{Error: "The file could not be judged: " + err.Error()}
	}
	return ClientUnitsVerdict{Units: c.units, Rows: c.nrows, Tables: c.infos(), Archive: len(c.archive), EvoLeft: len(c.evoLeft),
		Added: len(c.unitsAdded), Items: c.items, ItemsAdded: len(c.itemsAdded), AltFrames: c.altFrames}
}

// ---- startup ----

// LoadClientUnitsAtBoot reads <balance_root>/server/client_units.json once, at the first
// table load (or when startup calls it), and records the report. Without a root or
// without a file: nothing is read or logged.
func LoadClientUnitsAtBoot(mstRoot string) {
	// A single load, even if two tables load at the same time: the second waits for the
	// first, it does not read a table without the file's rows.
	clientUnitsLoad.Lock()
	defer clientUnitsLoad.Unlock()
	clientUnitsState.Lock()
	done := clientUnitsState.loaded
	roots := slices.Clone(clientUnitsState.assetRoots)
	archiveDir := clientUnitsState.archiveDir
	clientUnitsState.Unlock()
	if done {
		return
	}

	var status ClientUnitsStatus
	var applied *clientUnits
	defer func() {
		clientUnitsState.Lock()
		clientUnitsState.loaded, clientUnitsState.status, clientUnitsState.applied = true, status, applied
		clientUnitsState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "client_units.json")
	// Extension X17: the workshop's file, validated with the first. Without it, the
	// previous path, log included.
	workshopPath := filepath.Join(root, filepath.FromSlash(PathClientUnitsWorkshop))
	if legacy := filepath.Join(root, filepath.FromSlash(PathClientUnitsWorkshopLegacy)); !isRegularFile(workshopPath) && isRegularFile(legacy) {
		workshopPath = legacy // written before 2026-12-06
	}
	hasMain, hasWorkshop := isRegularFile(path), isRegularFile(workshopPath)
	if !hasMain && !hasWorkshop {
		return
	}
	status.Present, status.Workshop = true, hasWorkshop
	name := "client_units.json"
	switch {
	case hasWorkshop && hasMain:
		name = "client_units.json + " + filepath.Base(workshopPath)
	case hasWorkshop:
		name = filepath.Base(workshopPath)
	}
	const kept = " The units stay as the tables have them: nothing is published to the client."
	var b, workshop []byte
	var err error
	if hasMain {
		if b, err = storage.ReadFile(path); err != nil {
			status.Error = "The file could not be read: " + err.Error() + "."
			logger().Warn("forge: " + name + " REJECTED: " + status.Error + kept)
			return
		}
		status.Sha256 = Sha256Hex(b)
	}
	if hasWorkshop {
		if workshop, err = storage.ReadFile(workshopPath); err != nil {
			status.Error = "server/" + filepath.Base(workshopPath) + " could not be read: " + err.Error() + "."
			logger().Warn("forge: " + name + " REJECTED: " + status.Error + kept)
			return
		}
		status.WorkshopSha256 = Sha256Hex(workshop)
	}
	v, err := judgeClientUnitsFiles(b, hasMain, workshop, hasWorkshop,
		ClientUnitsSource{MstRoot: mstRoot, AssetRoots: roots, BalanceRoot: root, ArchiveRoot: archiveDir})
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			status.Error = r.msg
		} else {
			status.Error = "The file could not be judged: " + err.Error()
		}
		logger().Warn("forge: " + name + " REJECTED: " + status.Error + kept)
		return
	}
	applied = v
	status.Applied, status.Units, status.Rows, status.Tables = true, v.units, v.nrows, v.infos()
	status.Archive, status.EvoLeft, status.Added = len(v.archive), len(v.evoLeft), len(v.unitsAdded)
	status.Items, status.ItemsAdded, status.AltFrames = v.items, len(v.itemsAdded), v.altFrames
	var names []string
	for _, t := range status.Tables {
		n := t.ID + " v" + strconv.Itoa(int(t.Version)) + " (+" + strconv.Itoa(t.Added)
		switch {
		case t.Replaced > 0 && t.ID == "F_UNIT_MST":
			n += ", " + strconv.Itoa(t.Replaced) + " row(s) with alternate frames"
		case t.Replaced > 0:
			n += ", " + strconv.Itoa(t.Replaced) + " text(s) replaced"
		}
		names = append(names, n+")")
	}
	items := "" // without items, the previous line
	if len(v.items) > 0 {
		items = strconv.Itoa(len(v.items)) + " item(s), "
	}
	logger().Info("forge: " + name + " taken: " + strconv.Itoa(len(v.units)) + " unit(s), " + items +
		strconv.Itoa(v.nrows) + " row(s) into the server's tables, " + strconv.Itoa(len(v.tables)) +
		" client table(s) published: " + strings.Join(names, ", "))
	if len(v.unitsAdded) > 0 {
		logger().Info("forge: client_units.json: " + strconv.Itoa(len(v.unitsAdded)) +
			" unit(s) added to the server's unit_mst: " + strings.Join(v.unitsAdded, ", "))
	}
	if len(v.itemsAdded) > 0 {
		logger().Info("forge: client_units.json: " + strconv.Itoa(len(v.itemsAdded)) +
			" item(s) added to the server's item_mst: " + strings.Join(v.itemsAdded, ", "))
	}
	if len(v.evoLeft) > 0 {
		logger().Info("forge: client_units.json: " + strconv.Itoa(len(v.evoLeft)) +
			" evolution(s) not published to the client, which does not know what they name: " + strings.Join(v.evoLeft, ", "))
	}
	if len(v.archive) > 0 {
		logger().Info("forge: client_units.json: " + strconv.Itoa(len(v.archive)) + " unit archive record(s) to add (extension X10)")
	}
}

// ClientUnitsArchiveRecords (extension X10) returns the records that the accepted file adds
// to the unit archive, for UnitArchiver.Setup. The file is read here if it has not been
// yet (mst_root is known from the first table load). Without a root, without a file or
// with a rejected file: nothing.
func ClientUnitsArchiveRecords() []packets.UnitRecord {
	if BalanceRoot() == "" {
		return nil
	}
	clientUnitsState.Lock()
	loaded := clientUnitsState.loaded
	clientUnitsState.Unlock()
	if !loaded {
		clientKnown.Lock()
		mstRoot := clientKnown.mstRoot
		clientKnown.Unlock()
		if mstRoot == "" {
			return nil
		}
		LoadClientUnitsAtBoot(mstRoot)
	}
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	if clientUnitsState.applied == nil {
		return nil
	}
	return slices.Clone(clientUnitsState.applied.archive)
}

// clientUnitsMergedText returns the text of a server table with the rows of the accepted
// file. text, ok: what the server/mst/<file> override already returned (ok false: the
// image's table). Returns text, ok as is if the file does not touch this table.
func clientUnitsMergedText(mstRoot, file, text string, ok bool) (string, bool) {
	noteClientMstRoot(mstRoot) // fix E24: where to read the client's unit table
	// The unit tables, and item_mst (2026-11-14).
	spec, known := rowSpecOf(file)
	if !known || BalanceRoot() == "" {
		return text, ok
	}
	LoadClientUnitsAtBoot(mstRoot)
	clientUnitsState.Lock()
	applied := clientUnitsState.applied
	clientUnitsState.Unlock()
	if applied == nil || len(applied.rows[file]) == 0 {
		return text, ok
	}
	base := []byte(text)
	if !ok {
		b, err := storage.ReadFile(filepath.Join(mstRoot, file))
		if err != nil {
			logger().Error("forge: client_units.json: " + file + " could not be read again; its rows are NOT in the server's table")
			return text, ok
		}
		base = b
	}
	var doc map[string][]json.RawMessage
	if err := json.Unmarshal(base, &doc); err != nil || doc[spec.Wrapper] == nil {
		logger().Error("forge: client_units.json: " + file + " is not readable; its rows are NOT in the server's table")
		return text, ok
	}
	rows := doc[spec.Wrapper]
	index := map[string]int{}
	for i, raw := range rows {
		if r, _, _, err := cuParseRow(raw, false); err == nil {
			index[r.key(spec.Key)] = i
		}
	}
	for _, raw := range applied.rows[file] {
		r, _, _, err := cuParseRow(raw, false)
		if err != nil {
			continue
		}
		if i, found := index[r.key(spec.Key)]; found {
			rows[i] = r.raw
		} else {
			rows = append(rows, r.raw)
		}
	}
	out, err := json.Marshal(map[string][]json.RawMessage{spec.Wrapper: rows})
	if err != nil {
		return text, ok
	}
	return string(out), true
}

// ClientUnitTables returns the tables that the accepted file gets published
// (gme/boot.MstVersions), then those of server/client_places.json (extension X20:
// F_DUNGEON_MST, F_MISSION_MST, F_LAND_MST; no table in common with X9), then those of
// server/client_raids.json (extension X21: the F_RAID_* tables), then the Merit Shop
// (extension X37: F_ACHIEVEMENT_TRADE_MST). nil: none.
func ClientUnitTables() []ClientTableInfo {
	places := append(append(clientPlaceTables(), clientRaidTables()...), clientTradeTables()...)
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	if clientUnitsState.applied == nil {
		return places
	}
	return append(clientUnitsState.applied.infos(), places...)
}

// ClientUnitPart returns a part of a published table, by its name (Ver<N>_<clé>[_i].dat).
// data for the last part (the extra rows), file for the others (the dump's part, served
// as is). False: this name is not a published part.
// Extension X20: also the parts of the tables of server/client_places.json; X21, of
// server/client_raids.json.
func ClientUnitPart(name string) (data []byte, file string, ok bool) {
	clientUnitsState.Lock()
	applied := clientUnitsState.applied
	clientUnitsState.Unlock()
	if applied != nil {
		if data, file, ok := tablePart(applied.tables, name); ok {
			return data, file, true
		}
	}
	if data, file, ok := clientPlacePart(name); ok {
		return data, file, true
	}
	if data, file, ok := clientRaidPart(name); ok {
		return data, file, true
	}
	return clientTradePart(name) // extension X37
}

// ClientPartSource returns the overlay file that gets part name published (batch AT7b:
// the downloads log names server/client_places.json for the X20 tables).
func ClientPartSource(name string) string {
	if _, _, ok := clientPlacePart(name); ok {
		return PathClientPlaces
	}
	if _, _, ok := clientRaidPart(name); ok {
		return PathClientRaids
	}
	if _, _, ok := clientTradePart(name); ok {
		return PathClientTrades
	}
	return PathClientUnits
}

// ClientTableBytes returns what a player downloads again when the published table info
// changes version: the size of its parts (those of the dump, under the content roots that
// were set); 0 if none is found. An order of magnitude for the preview of a publication
// (the last part, re-encrypted with the extra rows, is a bit bigger).
func ClientTableBytes(info ClientTableInfo) int64 {
	roots := ClientAssetRoots()
	var total int64
	for i := int32(1); i <= info.FileCount; i++ {
		name := mstPartFileName(info.Base, info.FileKey, i, info.FileCount)
		for _, root := range roots {
			if st, err := storage.Stat(filepath.Join(root, "mst", name)); err == nil && st.Mode().IsRegular() {
				total += st.Size()
				break
			}
		}
	}
	return total
}

// DecodeClientPart returns the rows of a client table part (the dump's format: Base64,
// AES-128-ECB, PKCS#7), for tests and tools.
func DecodeClientPart(blob []byte, aesKey string) ([]json.RawMessage, error) {
	return cuDecryptPart(blob, aesKey)
}

// ClientUnitPublished reports whether the accepted file publishes this unit to the client.
func ClientUnitPublished(unit string) bool {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	return clientUnitsState.applied != nil && slices.Contains(clientUnitsState.applied.units, unit)
}

// ---- fix E24: do not give a unit that the client does not know ----

// clientKnown holds the units of the client's unit table (the dump), read once at the
// first question. ids nil: the table does not parse (tests, missing content), and nothing
// is then rejected.
var clientKnown struct {
	sync.Mutex
	mstRoot string
	loaded  bool
	ids     map[string]bool
	// itemsLoaded, items (fix E41): the items of the client's item table, read once at the
	// first question; items nil: the table does not parse.
	itemsLoaded bool
	items       map[string]bool
}

// noteClientMstRoot remembers mst_root, given by the first table load.
func noteClientMstRoot(mstRoot string) {
	clientKnown.Lock()
	defer clientKnown.Unlock()
	if clientKnown.mstRoot != mstRoot {
		clientKnown.mstRoot, clientKnown.loaded, clientKnown.ids = mstRoot, false, nil
		clientKnown.itemsLoaded, clientKnown.items = false, nil
	}
}

// ---- fix E41: do not give an item that the client does not know ----

// ClientItemPublished reports whether the accepted file publishes this item to the client
// (items of server/client_units.json and of server/client_units_workshop.json).
func ClientItemPublished(item string) bool {
	clientUnitsState.Lock()
	defer clientUnitsState.Unlock()
	return clientUnitsState.applied != nil && slices.Contains(clientUnitsState.applied.items, item)
}

// ClientItemIDs returns the items of the client's item table as the game ships it
// (F_ITEM_MST of the content, without what X9 publishes): version_info_mst.json of
// src.MstRoot, parts under src.AssetRoots. The creation workshop (batch AT4) looks up the
// taken ids in it.
func ClientItemIDs(src ClientUnitsSource) (map[string]bool, error) {
	src.memo = true
	versions, err := cuBaseVersions(src)
	if err != nil {
		return nil, err
	}
	_, parts, _, err := cuClientParts(src, clientItemSpec, versions)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, part := range parts {
		rows, err := part.parsed()
		if err != nil {
			return nil, refuse("The client's " + clientItemSpec.ID + ": " + err.Error() + ".")
		}
		for _, r := range rows {
			ids[r.cols[colItem]] = true
		}
	}
	return ids, nil
}

// ClientLacksItem (fix E41, docs/intended-deviations.md) reports that the client does not know
// this item: it is neither in its item table (F_ITEM_MST of the content, read once at the
// first question), nor published by server/client_units.json or
// server/client_units_workshop.json (X9, X17). Giving it to the client crashes it when
// opening the Presents box (ItemMst::getItemName, seen on the emulator on 2026-11-16).
// False when the client's table does not parse: without data, nothing is rejected.
func ClientLacksItem(item uint32) bool {
	id := strconv.FormatUint(uint64(item), 10)
	if ClientItemPublished(id) {
		return false
	}
	roots := ClientAssetRoots()
	clientKnown.Lock()
	defer clientKnown.Unlock()
	if !clientKnown.itemsLoaded {
		clientKnown.itemsLoaded, clientKnown.items = true, nil
		if clientKnown.mstRoot != "" && len(roots) > 0 {
			if ids, err := ClientItemIDs(ClientUnitsSource{MstRoot: clientKnown.mstRoot, AssetRoots: roots}); err == nil {
				clientKnown.items = ids
			}
		}
	}
	return clientKnown.items != nil && !clientKnown.items[id]
}

// SetClientItemsForTest acts as if the client's item table carried exactly these items
// (nil: like an unreadable table, nothing is rejected), for the tests of the packages
// that call ClientLacksItem; returns what restores the previous state.
func SetClientItemsForTest(ids ...string) (restore func()) {
	clientKnown.Lock()
	beforeLoaded, before := clientKnown.itemsLoaded, clientKnown.items
	clientKnown.itemsLoaded, clientKnown.items = true, nil
	if ids != nil {
		clientKnown.items = map[string]bool{}
		for _, id := range ids {
			clientKnown.items[id] = true
		}
	}
	clientKnown.Unlock()
	return func() {
		clientKnown.Lock()
		clientKnown.itemsLoaded, clientKnown.items = beforeLoaded, before
		clientKnown.Unlock()
	}
}

// ClientLacksUnit (fix E24, docs/intended-deviations.md) reports that the client does not know
// this unit: it is neither in its unit table, nor published by server/client_units.json.
// Giving it to the client crashes it when opening the unit list. False when the client's
// table does not parse: without data, nothing is rejected.
func ClientLacksUnit(unit uint32) bool {
	id := strconv.FormatUint(uint64(unit), 10)
	if ClientUnitPublished(id) {
		return false
	}
	roots := ClientAssetRoots()
	clientKnown.Lock()
	defer clientKnown.Unlock()
	if !clientKnown.loaded {
		clientKnown.loaded, clientKnown.ids = true, nil
		if clientKnown.mstRoot != "" && len(roots) > 0 {
			src := ClientUnitsSource{MstRoot: clientKnown.mstRoot, AssetRoots: roots}
			if versions, err := cuBaseVersions(src); err == nil {
				if _, parts, _, err := cuClientTable(src, clientTableSpecs[0], versions); err == nil {
					ids := map[string]bool{}
					for _, part := range parts {
						rows, err := cuParseRows(part)
						if err != nil {
							ids = nil
							break
						}
						for _, r := range rows {
							ids[r.cols[colUnit]] = true
						}
					}
					clientKnown.ids = ids
				}
			}
		}
	}
	return clientKnown.ids != nil && !clientKnown.ids[id]
}
