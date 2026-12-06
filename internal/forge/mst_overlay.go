package forge

// Port of forge/MstOverlay.hpp and MstOverlay.cpp: the MST overlays,
// <balance_root>/server/mst/<file from deploy/mst>.
//
// An external tool writes whole rows (or groups, or object keys) of a table; at
// startup each load from mst_root goes through LoadMst (internal/cache, CacheHooks
// hooks), which merges the overlay at the JSON level, checks that each row keeps the
// columns and types of the base table, then does the same typed read as LoadJson. A
// file that fails is logged, reported in forgeStatus.php and ignored: the base table
// loads as if there were no overlay.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"bfserver/internal/storage"
)

// kMaxOverlayBytes is 32 MiB.
const kMaxOverlayBytes = 32 << 20

var mstState = struct {
	sync.Mutex
	balanceRoot string
	consumed    map[string]bool    // server/mst files that a loader asked for
	texts       map[string]*string // file -> merged text (nil: no overlay / rejected)
}{consumed: map[string]bool{}, texts: map[string]*string{}}

// overlayRefusal is forge::Refusal from MstOverlay.cpp: a check failed, the whole file
// is rejected with this sentence.
type overlayRefusal struct{ msg string }

func (e *overlayRefusal) Error() string { return e.msg }

func refuse(msg string) error { return &overlayRefusal{msg} }

// SetBalanceRoot is forge::setBalanceRoot: the balance root ("": overlays disabled),
// set before the first LoadMst.
func SetBalanceRoot(root string) {
	mstState.Lock()
	defer mstState.Unlock()
	mstState.balanceRoot = root
}

// BalanceRoot is forge::balanceRoot().
func BalanceRoot() string {
	mstState.Lock()
	defer mstState.Unlock()
	return mstState.balanceRoot
}

// knownKeys lists the tables the forge edits and whose key the server knows.
var knownKeys = map[string][]string{
	"gacha_mst.json":          {"7Ffmi96v"},
	"gacha_category_mst.json": {"vx9uyQVQ"},
	"mission_mst.json":        {"j28VNcUW"},
	"dungeon_mst.json":        {"MHx05sXt"},
	// NOT the first column: that one is the parent area (sHMai2ZG).
	"area_mst.json":                 {"VjCY7rX4"},
	"unit_evo_mst.json":             {"pn16CNah"},
	"achievement_trade_mst.json":    {"Mdgsh04u"},
	"guild_point_exchange_mst.json": {"Yxo3bEic"},
	// NOT the first column either (that one is the Brave Points tier).
	"daily_task_prize_mst.json":           {"d83aQ39U"},
	"login_campaign_reward_mst.json":      {"H1Dkq93v", "n0He37p1"},
	"item_mst.json":                       {"kixHbe54"},
	"unit_selector_gacha_ticket_mst.json": {"XIvaD6Jp"},
	"summon_ticket_v2_mst.json":           {"b0D2iq2d"},
	// Extension X21 (batch AT8b): the raid tables, which the workshop publishes (client_raids.go).
	// The key of each is unique in the game's table (checked on 2026-11-22).
	"raid_world_mst.json":             {"43hMuY2I"},
	"raid_map_mst.json":               {"H9sx5D08"},
	"raid_point_mst.json":             {"H9sx5D08", "PV3gH1Yf"},
	"raid_rc_mst.json":                {"7x3pPB2C"},
	"raid_playstyle_mst.json":         {"NQR1Vd3t"},
	"raid_boss_mst.json":              {"tA4T0GXB"},
	"raid_boss_parts_mst.json":        {"tA4T0GXB", "o49dYfpH"},
	"raid_boss_route_mst.json":        {"WB6bsRX9"},
	"raid_mission_mst.json":           {"j28VNcUW"},
	"raid_mission_boss_mst.json":      {"SP29fLtH"},
	"raid_mission_clear_cnd_mst.json": {"FcKX8O65"},
	"raid_mission_point_mst.json":     {"yx4YL1Ua"},
	"raid_user_route_mst.json":        {"E0VbaLr7"},
	"raid_battle_group_mst.json":      {"ZSf8e1MG"},
}

// refusedTable lists the tables whose overlay is rejected (another path holds them).
func refusedTable(file string) (string, bool) {
	switch file {
	case "unit_mst.json":
		return "Unit rows go in server/unit_mst.json (the unit balance file), not server/mst/unit_mst.json; nothing was applied.", true
	case "version_info_mst.json":
		return "Client table versions come from content/<table>/manifest.json, not from version_info_mst.json; nothing was applied.", true
	}
	return "", false
}

// isProtected lists the rows the game needs; replaceable, never deleted.
func isProtected(table, id string) bool {
	rows := map[string][]string{
		// the tutorial pair, the template every missing battle borrows, the
		// Battle Simulator punching bag
		"mission_mst.json": {"1", "2", "10", "6000000"},
		// Honor, the tutorial gate, the welcome banner gate
		"gacha_mst.json": {"1000", "2000", "11960"},
		// the welcome banner leads to tile 1; the tutorial touches tile 3
		"gacha_category_mst.json": {"1", "3"},
	}
	return slices.Contains(rows[table], id)
}

// jsonKind is the JSON kinds that the type check compares with the base.
type jsonKind int

const (
	kindNull jsonKind = iota
	kindBool
	kindInt
	kindReal
	kindString
	kindArray
	kindObject
)

func kindOf(v *jsonValue) jsonKind {
	switch v.t {
	case jsonInt, jsonUint:
		return kindInt
	case jsonReal:
		return kindReal
	case jsonString:
		return kindString
	case jsonBool:
		return kindBool
	case jsonArray:
		return kindArray
	case jsonObject:
		return kindObject
	}
	return kindNull
}

func kindName(k jsonKind) string {
	switch k {
	case kindNull:
		return "null"
	case kindBool:
		return "true/false"
	case kindInt:
		return "a whole number"
	case kindReal:
		return "a decimal number"
	case kindString:
		return "text"
	case kindArray:
		return "a list"
	case kindObject:
		return "an object"
	}
	return "?"
}

// kindSet is std::set<Kind>, walked in enumeration order.
type kindSet uint8

func (s kindSet) has(k jsonKind) bool  { return s&(1<<k) != 0 }
func (s *kindSet) add(k jsonKind)      { *s |= 1 << k }
func kindSetOf(k jsonKind) (s kindSet) { s.add(k); return s }

// kindAllowed: an integer written where the base has decimals still reads; nothing
// else changes kind.
func kindAllowed(allowed kindSet, k jsonKind) bool {
	return allowed.has(k) || (k == kindInt && allowed.has(kindReal))
}

func kindsText(kinds kindSet) string {
	var parts []string
	for k := kindNull; k <= kindObject; k++ {
		if kinds.has(k) {
			parts = append(parts, kindName(k))
		}
	}
	return strings.Join(parts, " or ")
}

// ---- files ----

// errnoText is the message of std::error_code::message() (glibc strerror) for a file
// error.
func errnoText(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		s := errno.Error()
		if s != "" {
			return strings.ToUpper(s[:1]) + s[1:]
		}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// readOverlayBytes is readBytes from MstOverlay.cpp and ArchiveOverlay.cpp.
func readOverlayBytes(path string) ([]byte, error) {
	fi, err := storage.Stat(path)
	if err != nil {
		return nil, refuse("The file could not be read: " + errnoText(err) + ".")
	}
	if fi.Size() > kMaxOverlayBytes {
		return nil, refuse("The file is larger than 32 MiB.")
	}
	b, err := storage.ReadFile(path)
	if err != nil {
		return nil, refuse("The file could not be opened.")
	}
	return b, nil
}

// parseStrictOverlay is parseStrict: jsoncpp in strictMode.
func parseStrictOverlay(b []byte) (*jsonValue, error) {
	root, errs, ok, rerr := jsonParse(b, jsonStrictFeatures)
	if rerr != nil {
		return nil, rerr
	}
	if !ok {
		return nil, refuse("The file is not valid JSON: " + trimJSONErrors(errs))
	}
	return root, nil
}

// parseBase reads the image's table with the default jsoncpp reader.
func parseBase(b []byte, file string) (*jsonValue, error) {
	root, _, ok, rerr := jsonParse(b, jsonDefaultFeatures)
	if rerr != nil {
		return nil, rerr
	}
	if !ok {
		return nil, refuse("The game's own " + file + " could not be read, so nothing was merged.")
	}
	return root, nil
}

// ---- rows: the column profile of the base table ----

// mstProfile holds each distinct column set (key: sorted names joined by
// \x00, order of std::set<std::set<std::string>>), the kinds of each
// column, all the columns.
type mstProfile struct {
	shapes  map[string][]string
	kinds   map[string]kindSet
	columns map[string]bool
}

func shapeKey(cols []string) string { return strings.Join(cols, "\x00") }

func profileOf(rows *jsonValue, table string) (*mstProfile, error) {
	p := &mstProfile{shapes: map[string][]string{}, kinds: map[string]kindSet{}, columns: map[string]bool{}}
	for _, row := range rows.elems() {
		if !row.isObject() {
			return nil, refuse("The game's own " + table + " has a row that is not an object; it cannot take an overlay.")
		}
		cols := row.memberNames()
		for _, c := range cols {
			s := p.kinds[c]
			s.add(kindOf(row.get(c)))
			p.kinds[c] = s
			p.columns[c] = true
		}
		p.shapes[shapeKey(cols)] = cols
	}
	if len(p.shapes) == 0 {
		return nil, refuse("The game's own " + table + " has no rows, so there is nothing to check an overlay row against.")
	}
	return p, nil
}

// checkRow: same columns as a base row, each value of a kind that the base uses for
// this column.
func checkRow(row *jsonValue, p *mstProfile, label string) error {
	if !row.isObject() {
		return refuse(label + " is not an object.")
	}
	cols := row.memberNames()
	if _, ok := p.shapes[shapeKey(cols)]; !ok {
		var extra []string
		for _, c := range cols {
			if !p.columns[c] {
				extra = append(extra, c)
			}
		}
		if len(extra) > 0 {
			return refuse(label + " has a column the table does not have: " + strings.Join(extra, ", ") + ".")
		}
		// The closest base shape names what is missing.
		has := map[string]bool{}
		for _, c := range cols {
			has[c] = true
		}
		keys := make([]string, 0, len(p.shapes))
		for k := range p.shapes {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var nearest []string
		best := -1
		for _, k := range keys {
			shape := p.shapes[k]
			inShape := map[string]bool{}
			diff := 0
			for _, c := range shape {
				inShape[c] = true
				if !has[c] {
					diff++
				}
			}
			for _, c := range cols {
				if !inShape[c] {
					diff++
				}
			}
			if best < 0 || diff < best {
				best = diff
				nearest = shape
			}
		}
		var missing []string
		for _, c := range nearest {
			if !has[c] {
				missing = append(missing, c)
			}
		}
		if len(missing) > 0 {
			return refuse(label + " is missing a column the table's rows carry: " + strings.Join(missing, ", ") + ".")
		}
		return refuse(label + " carries a set of columns no row of the table has together.")
	}
	for _, c := range cols {
		allowed := p.kinds[c]
		k := kindOf(row.get(c))
		if !kindAllowed(allowed, k) {
			return refuse(label + ": " + c + " must be " + kindsText(allowed) +
				" like the table's own rows, not " + kindName(k) + ".")
		}
	}
	return nil
}

func stringList(v *jsonValue, what string) ([]string, error) {
	if !v.isArray() || v.empty() {
		return nil, refuse(what + " must be a non-empty list of column names.")
	}
	var out []string
	for _, c := range v.elems() {
		if !c.isString() || c.s == "" {
			return nil, refuse(what + " must be a non-empty list of column names.")
		}
		if slices.Contains(out, c.s) {
			return nil, refuse(what + " names " + c.s + " twice.")
		}
		out = append(out, c.s)
	}
	return out, nil
}

// tupleKey is the key of a tuple, tagged with the kind ("1" and 1 are not confused).
func tupleKey(values []*jsonValue) string {
	var b strings.Builder
	for _, v := range values {
		b.WriteByte(byte('0' + int(kindOf(v))))
		b.WriteString(valueText(v))
		b.WriteByte('\x1f')
	}
	return b.String()
}

func tupleLabel(values []*jsonValue) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, valueText(v))
	}
	return strings.Join(parts, " / ")
}

func keyValues(row *jsonValue, key []string) []*jsonValue {
	out := make([]*jsonValue, 0, len(key))
	for _, c := range key {
		out = append(out, row.get(c))
	}
	return out
}

func hasKey(row *jsonValue, key []string) bool {
	if !row.isObject() {
		return false
	}
	for _, c := range key {
		if !row.isMember(c) {
			return false
		}
	}
	return true
}

// tupleOf: a delete entry or a group key, a list of key values (a bare value when the
// key has only one column).
func tupleOf(entry *jsonValue, key []string, p *mstProfile, what string) ([]*jsonValue, error) {
	var values []*jsonValue
	if entry.isArray() {
		values = append(values, entry.arr...)
	} else if len(key) == 1 {
		values = append(values, entry)
	}
	if len(values) != len(key) {
		return nil, refuse(what + " must list " + strconv.Itoa(len(key)) + " key value(s): " + strings.Join(key, ", ") + ".")
	}
	for i := range key {
		allowed := p.kinds[key[i]]
		if !kindAllowed(allowed, kindOf(values[i])) {
			return nil, refuse(what + ": " + key[i] + " must be " + kindsText(allowed) + " like the table's own rows.")
		}
	}
	return values, nil
}

// ---- the three modes ----

type mstBase struct {
	root    *jsonValue
	wrapper string // "" for an object table
}

func splitBase(root *jsonValue, table string) (mstBase, error) {
	if !root.isObject() {
		return mstBase{}, refuse("The game's own " + table + " is not a JSON object; it cannot take an overlay.")
	}
	base := mstBase{root: root}
	if root.size() == 1 && root.get(root.memberNames()[0]).isArray() {
		base.wrapper = root.memberNames()[0]
	}
	return base, nil
}

func mergeRows(base mstBase, overlay *jsonValue, table string, status *MstStatus) (*jsonValue, error) {
	rows := base.root.get(base.wrapper)
	profile, err := profileOf(rows, table)
	if err != nil {
		return nil, err
	}

	known, isKnown := knownKeys[table]
	var key []string
	if overlay.isMember("key") {
		if key, err = stringList(overlay.get("key"), "key"); err != nil {
			return nil, err
		}
	}
	switch {
	case isKnown:
		if len(key) == 0 {
			key = known
		} else if !slices.Equal(key, known) {
			return nil, refuse("The key for " + table + " is " + strings.Join(known, " + ") +
				", not " + strings.Join(key, " + ") + ".")
		}
	case len(key) == 0:
		return nil, refuse("Say which column(s) identify a row: \"key\": [\"<column>\"].")
	}

	// The key must name a base row exactly once.
	index := map[string]bool{}
	for _, row := range rows.elems() {
		if !hasKey(row, key) {
			return nil, refuse("Not every row of " + table + " has " + strings.Join(key, " + ") + "; use groups or another key.")
		}
		k := tupleKey(keyValues(row, key))
		if index[k] {
			return nil, refuse("The key " + strings.Join(key, " + ") + " is not unique in " + table + "; use groups.")
		}
		index[k] = true
	}

	list := overlay.get("rows")
	if !list.isArray() {
		return nil, refuse("rows must be a list of rows.")
	}
	byKey := map[string]*jsonValue{}
	var order []string
	var overlayRows []*jsonValue
	for n, row := range list.arr {
		if !hasKey(row, key) {
			return nil, refuse("Row #" + strconv.Itoa(n+1) + " of the file has no " + strings.Join(key, " + ") + ".")
		}
		values := keyValues(row, key)
		label := "Row " + tupleLabel(values)
		if err := checkRow(row, profile, label); err != nil {
			return nil, err
		}
		k := tupleKey(values)
		if _, dup := byKey[k]; dup {
			return nil, refuse(label + " is listed twice.")
		}
		byKey[k] = row
		order = append(order, k)
		overlayRows = append(overlayRows, row)
	}

	deletes := map[string]bool{}
	if overlay.isMember("delete") {
		del := overlay.get("delete")
		if !del.isArray() {
			return nil, refuse("delete must be a list of key values.")
		}
		for _, entry := range del.arr {
			values, err := tupleOf(entry, key, profile, "A delete entry")
			if err != nil {
				return nil, err
			}
			label := tupleLabel(values)
			k := tupleKey(values)
			switch {
			case !index[k]:
				return nil, refuse("Cannot delete row " + label + ": the table has no such row.")
			case len(key) == 1 && isProtected(table, label):
				return nil, refuse("Row " + label + " cannot be deleted: the game needs it.")
			case byKey[k] != nil:
				return nil, refuse("Row " + label + " is both replaced and deleted.")
			case deletes[k]:
				return nil, refuse("Row " + label + " is deleted twice.")
			}
			deletes[k] = true
		}
	}

	merged := newJSONArray()
	for _, row := range rows.elems() {
		k := tupleKey(keyValues(row, key))
		if deletes[k] {
			status.RowsDeleted++
			continue
		}
		if repl, ok := byKey[k]; ok {
			merged.append(repl)
			status.RowsReplaced++
			continue
		}
		merged.append(row)
	}
	added := map[string]bool{}
	for _, k := range order {
		if index[k] {
			continue
		}
		row := byKey[k]
		merged.append(row)
		added[tupleLabel(keyValues(row, key))] = true
		status.RowsAdded++
	}

	if why, bad := tableProblem(table, overlayRows, added, merged); bad {
		return nil, refuse(why)
	}
	return merged, nil
}

func mergeGroups(base mstBase, overlay *jsonValue, table string, status *MstStatus) (*jsonValue, error) {
	if known, ok := knownKeys[table]; ok {
		return nil, refuse(table + " takes rows by " + strings.Join(known, " + ") + "; use rows, not groups.")
	}
	rows := base.root.get(base.wrapper)
	profile, err := profileOf(rows, table)
	if err != nil {
		return nil, err
	}
	if !overlay.isMember("group_key") {
		return nil, refuse("Say which column(s) name a group: \"group_key\": [\"<column>\"].")
	}
	key, err := stringList(overlay.get("group_key"), "group_key")
	if err != nil {
		return nil, err
	}
	for _, row := range rows.elems() {
		if !hasKey(row, key) {
			return nil, refuse("Not every row of " + table + " has " + strings.Join(key, " + ") + ".")
		}
	}

	baseGroups := map[string]bool{}
	for _, row := range rows.elems() {
		baseGroups[tupleKey(keyValues(row, key))] = true
	}

	groups := overlay.get("groups")
	if !groups.isArray() {
		return nil, refuse("groups must be a list of {\"key\": [...], \"rows\": [...]}.")
	}
	byKey := map[string]*jsonValue{}
	var order []string
	var overlayRows []*jsonValue
	for _, group := range groups.arr {
		if !group.isObject() || group.size() != 2 || !group.isMember("key") || !group.isMember("rows") || !group.get("rows").isArray() {
			return nil, refuse("Every group must be exactly {\"key\": [...], \"rows\": [...]}.")
		}
		values, err := tupleOf(group.get("key"), key, profile, "A group key")
		if err != nil {
			return nil, err
		}
		label := "Group " + tupleLabel(values)
		k := tupleKey(values)
		if _, dup := byKey[k]; dup {
			return nil, refuse(label + " is listed twice.")
		}
		byKey[k] = group
		if group.get("rows").empty() && !baseGroups[k] {
			return nil, refuse(label + " is not in the table, so it cannot be deleted.")
		}
		order = append(order, k)
		for n, row := range group.get("rows").arr {
			rowLabel := label + ", row #" + strconv.Itoa(n+1)
			if err := checkRow(row, profile, rowLabel); err != nil {
				return nil, err
			}
			if tupleKey(keyValues(row, key)) != k {
				return nil, refuse(rowLabel + " does not carry the group's key " + tupleLabel(values) + ".")
			}
			overlayRows = append(overlayRows, row)
		}
	}

	merged := newJSONArray()
	emitted := map[string]bool{}
	for _, row := range rows.elems() {
		k := tupleKey(keyValues(row, key))
		group, ok := byKey[k]
		if !ok {
			merged.append(row)
			continue
		}
		status.RowsDeleted++
		if emitted[k] {
			continue
		}
		emitted[k] = true
		// The new rows take the place of the first old row of the group.
		replacement := group.get("rows")
		for _, r := range replacement.arr {
			merged.append(r)
			status.RowsAdded++
		}
		if replacement.empty() {
			status.GroupsDeleted++
		} else {
			status.GroupsReplaced++
		}
	}
	for _, k := range order {
		if baseGroups[k] {
			continue
		}
		for _, r := range byKey[k].get("rows").arr {
			merged.append(r)
			status.RowsAdded++
		}
		status.GroupsAdded++
	}

	if why, bad := tableProblem(table, overlayRows, nil, merged); bad {
		return nil, refuse(why)
	}
	return merged, nil
}

func mergeObject(base mstBase, overlay *jsonValue, status *MstStatus) (*jsonValue, error) {
	values := overlay.get("object")
	if !values.isObject() || values.empty() {
		return nil, refuse("object must be a non-empty object of keys to replace.")
	}
	merged := base.root.shallowCopy()
	for _, name := range values.memberNames() {
		if !base.root.isMember(name) {
			return nil, refuse("The table has no key " + name + "; an object overlay only replaces existing keys.")
		}
		allowed := kindSetOf(kindOf(base.root.get(name)))
		if !kindAllowed(allowed, kindOf(values.get(name))) {
			return nil, refuse(name + " must be " + kindsText(allowed) + " like the table's own value, not " +
				kindName(kindOf(values.get(name))) + ".")
		}
		merged.set(name, values.get(name))
		status.RowsReplaced++
	}
	return merged, nil
}

var allowedOverlayKeys = map[string]bool{"format": true, "table": true, "wrapper": true, "key": true,
	"rows": true, "delete": true, "group_key": true, "groups": true, "object": true}

// mergeMst is merge(baseBytes, overlayBytes, table, status): the text of the merged
// table, or the rejection.
func mergeMst(baseBytes, overlayBytes []byte, table string, status *MstStatus) (string, error) {
	overlay, err := parseStrictOverlay(overlayBytes)
	if err != nil {
		return "", err
	}
	if !overlay.isObject() {
		return "", refuse("The file must be a JSON object: {\"format\": 1, \"table\": ..., ...}.")
	}
	for _, name := range overlay.memberNames() {
		if !allowedOverlayKeys[name] {
			return "", refuse("Unknown top-level key \"" + name + "\".")
		}
	}
	if !overlay.isMember("format") || !overlay.get("format").isInt() || overlay.get("format").asInt() != 1 {
		return "", refuse("format must be 1.")
	}
	if !overlay.isMember("table") || !overlay.get("table").isString() || overlay.get("table").s != table {
		return "", refuse("table must be \"" + table + "\", the file's own name.")
	}
	modes := 0
	for _, m := range []string{"rows", "groups", "object"} {
		if overlay.isMember(m) {
			modes++
		}
	}
	if modes != 1 {
		return "", refuse("Use exactly one of rows, groups or object.")
	}
	switch {
	case overlay.isMember("rows"):
		status.Mode = "rows"
	case overlay.isMember("groups"):
		status.Mode = "groups"
	default:
		status.Mode = "object"
	}
	if (overlay.isMember("key") || overlay.isMember("delete")) && status.Mode != "rows" {
		return "", refuse("key and delete belong to rows.")
	}
	if overlay.isMember("group_key") && status.Mode != "groups" {
		return "", refuse("group_key belongs to groups.")
	}

	baseRoot, err := parseBase(baseBytes, table)
	if err != nil {
		return "", err
	}
	base, err := splitBase(baseRoot, table)
	if err != nil {
		return "", err
	}
	if overlay.isMember("wrapper") {
		if base.wrapper == "" {
			return "", refuse(table + " is one object with no wrapper; leave wrapper out.")
		}
		if w := overlay.get("wrapper"); !w.isString() || w.s != base.wrapper {
			return "", refuse("wrapper must be " + base.wrapper + ", the table's own wrapper.")
		}
	}

	var out *jsonValue
	if status.Mode == "object" {
		if base.wrapper != "" {
			return "", refuse(table + " is a list of rows; use rows or groups, not object.")
		}
		if out, err = mergeObject(base, overlay, status); err != nil {
			return "", err
		}
	} else {
		if base.wrapper == "" {
			return "", refuse(table + " is one object, not a list of rows; use object.")
		}
		var rows *jsonValue
		if status.Mode == "rows" {
			rows, err = mergeRows(base, overlay, table, status)
		} else {
			rows, err = mergeGroups(base, overlay, table, status)
		}
		if err != nil {
			return "", err
		}
		out = newJSONObject()
		out.set(base.wrapper, rows)
	}
	return compactJSON(out), nil
}

func logRejected(file, reason string) {
	logger().Error("forge: mst " + file + " REJECTED: " + reason)
}

// MergedMstText is forge::mergedMstText: the base text merged with server/mst/<file>,
// or false without an overlay or if it is rejected (the base table then loads as is).
// Records the result in the status report. A table loaded twice (mission_mst) is merged
// only once.
func MergedMstText(mstRoot, file string) (string, bool) {
	mstState.Lock()
	root := mstState.balanceRoot
	if root == "" {
		mstState.Unlock()
		return "", false
	}
	if cached, ok := mstState.texts[file]; ok {
		mstState.Unlock()
		if cached == nil {
			return "", false
		}
		return *cached, true
	}
	path := filepath.Join(root, "server", "mst", file)
	if !isRegularFile(path) {
		mstState.texts[file] = nil
		mstState.Unlock()
		return "", false
	}
	mstState.consumed[file] = true
	mstState.Unlock()

	var status MstStatus
	var result *string
	err := func() error {
		overlayBytes, err := readOverlayBytes(path)
		if err != nil {
			return err
		}
		status.Sha256 = Sha256Hex(overlayBytes)
		if why, refused := refusedTable(file); refused {
			return refuse(why)
		}
		baseBytes, err := readOverlayBytes(filepath.Join(mstRoot, file))
		if err != nil {
			return err
		}
		status.BaseSha256 = Sha256Hex(baseBytes)
		text, err := mergeMst(baseBytes, overlayBytes, file, &status)
		if err != nil {
			return err
		}
		result = &text
		return nil
	}()
	if err != nil {
		var r *overlayRefusal
		if errors.As(err, &r) {
			status.Applied = false
			status.Error = r.msg
			status.RowsReplaced, status.RowsAdded, status.RowsDeleted = 0, 0, 0
			status.GroupsReplaced, status.GroupsAdded, status.GroupsDeleted = 0, 0, 0
		} else {
			status.Applied = false
			status.Error = "The server could not merge this file: " + err.Error()
		}
		logRejected(file, status.Error)
		result = nil
	}
	SetMstStatus(file, status)
	mstState.Lock()
	mstState.texts[file] = result
	mstState.Unlock()
	if result == nil {
		return "", false
	}
	return *result, true
}

// MarkMstApplied is forge::markMstApplied: the merged text was read, the overlay is
// active.
func MarkMstApplied(file string) {
	status, ok := GetMstStatus(file)
	if !ok || status.Applied {
		return
	}
	status.Applied = true
	status.Error = ""
	var counts string
	if status.Mode == "groups" {
		counts = strconv.Itoa(int(status.GroupsReplaced)) + " group(s) replaced, " + strconv.Itoa(int(status.GroupsAdded)) +
			" added, " + strconv.Itoa(int(status.GroupsDeleted)) + " deleted"
	} else {
		counts = strconv.Itoa(int(status.RowsReplaced)) + " replaced, " + strconv.Itoa(int(status.RowsAdded)) + " added, " +
			strconv.Itoa(int(status.RowsDeleted)) + " deleted"
	}
	logger().Info("forge: mst " + file + " applied: " + counts + " (sha256 " + status.Sha256 + ")")
	SetMstStatus(file, status)
}

// RecordMstRejected is forge::recordMstRejected: the merged text does not read, the
// base is loaded instead.
func RecordMstRejected(file, reason string) {
	status, _ := GetMstStatus(file)
	status.Applied = false
	status.Error = reason
	status.RowsReplaced, status.RowsAdded, status.RowsDeleted = 0, 0, 0
	status.GroupsReplaced, status.GroupsAdded, status.GroupsDeleted = 0, 0, 0
	logRejected(file, reason)
	SetMstStatus(file, status)
	mstState.Lock()
	mstState.texts[file] = nil
	mstState.Unlock()
}

// FinishMstLoads is forge::finishMstLoads: end of startup, the merged texts kept for a
// second load are forgotten.
func FinishMstLoads() {
	mstState.Lock()
	defer mstState.Unlock()
	mstState.texts = map[string]*string{}
}

// overlayCandidates lists the *.json files of an overlay directory, except hidden files
// and those a loader asked for, sorted (the C++ follows readdir order, which only
// changes the order of the logs).
func overlayCandidates(dir string, consumed func(string) bool) []string {
	fi, err := storage.Stat(dir)
	if err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := storage.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if name == "" || name[0] == '.' || filepath.Ext(name) != ".json" || consumed(name) {
			continue
		}
		if !isRegularFile(filepath.Join(dir, name)) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// ReportUnusedMstOverlays is forge::reportUnusedMstOverlays: end of startup, the
// server/mst/*.json that no loader asked for get an error in the status report.
func ReportUnusedMstOverlays() {
	root := BalanceRoot()
	if root == "" {
		return
	}
	dir := filepath.Join(root, "server", "mst")
	names := overlayCandidates(dir, func(name string) bool {
		mstState.Lock()
		defer mstState.Unlock()
		return mstState.consumed[name]
	})
	for _, name := range names {
		var status MstStatus
		if b, err := readOverlayBytes(filepath.Join(dir, name)); err == nil {
			status.Sha256 = Sha256Hex(b)
		}
		if name == "unit_mst_homebrew.json" {
			status.Error = "unit_mst_homebrew.json is not one of the game's tables; nothing was applied."
		} else {
			status.Error = "The game server does not read " + name + "; nothing was applied."
		}
		logRejected(name, status.Error)
		SetMstStatus(name, status)
	}
}
