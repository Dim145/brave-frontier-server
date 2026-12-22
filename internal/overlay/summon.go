package overlay

// The "Gates" domain (batch W7, docs/web/gates.md): summon gates (server/mst/gacha_mst.json
// and server/archive/gacha.json), rail tiles (gacha_category_mst.json), tickets
// (summon_ticket_v2_mst.json) and weekly rotation (summon_rotation.json), read as the next
// startup will read them (the image, plus the overlay as it is written), and the changes that
// modify them: a row or a record replaced or added by its key, the rest of the file kept as
// it is. Everything then goes through Validate and Write, like the JSON editor.
//
// The domain's own effects are added to the preview of Validate: gates that leave or join
// the rail of the week, rates per rarity, names and prices.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/summon"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// Files of the domain.
const (
	PathGachaMst      = "server/mst/gacha_mst.json"
	PathGachaCategory = "server/mst/gacha_category_mst.json"
	PathSummonTickets = "server/mst/summon_ticket_v2_mst.json"
	PathGacha         = "server/archive/gacha.json"
	PathRotation      = "server/archive/summon_rotation.json"
)

// SummonPaths returns the files of the domain.
func SummonPaths() []string {
	return []string{PathGachaMst, PathGachaCategory, PathSummonTickets, PathGacha, PathRotation}
}

// Columns of the tables (packets.GachaMst, GachaCategory, SummonTicketV2Mst).
const (
	ColGachaID    = "7Ffmi96v"
	ColGachaName  = "4N27mkt1"
	ColGachaType  = "S1oz60Hc"
	ColGachaHonor = "J3stQ7jd"
	ColGachaGems  = "03UGMHxF"
	ColTileID     = "vx9uyQVQ"
	ColTileImg    = "In7lGGLn"
	ColTileOrder  = "2r4EoNt4"
	ColTileGates  = "3rCmq58M"
	ColTicketID   = "b0D2iq2d"
	ColTicketGate = "7Ffmi96v"
	ColTicketName = "s35idar9"
	ColTicketImg  = "b38adb8i"
	ColTicketNeed = "JRqU2bS6"
)

// summonKeys maps the tables the domain writes to their key (that of the forge).
var summonKeys = map[string]string{
	"gacha_mst.json":            ColGachaID,
	"gacha_category_mst.json":   ColTileID,
	"summon_ticket_v2_mst.json": ColTicketID,
}

// ErrForm is a file of the domain the forms cannot modify (groups or object mode, unreadable
// JSON…): expert mode can. Its text is in the reader's language through i18n.Localize.
type ErrForm struct {
	Path string
	Why  i18n.Msg
}

func (e *ErrForm) Error() string { return e.msg().String() }

// Unwrap returns the text as an *i18n.Error, for i18n.Localize.
func (e *ErrForm) Unwrap() error { return &i18n.Error{Msg: e.msg()} }

func (e *ErrForm) msg() i18n.Msg {
	return tr.M("%s: %s; edit it in expert mode (Overlay).", e.Path, e.Why)
}

// ---- Table rows ----------------------------------------------------------------------

// Row is a row of an MST table, columns and values as the table writes them (numbers as
// json.Number, kept as they are).
type Row map[string]any

// Text returns the value of col as text ("": absent or null).
func (r Row) Text(col string) string {
	switch v := r[col].(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	b, _ := json.Marshal(r[col])
	return string(b)
}

// Set gives col the value text, of the kind of its current value (number or text; an absent
// or null column takes text).
func (r Row) Set(col, text string) error {
	if _, isNum := r[col].(json.Number); isNum {
		if _, err := strconv.ParseInt(text, 10, 64); err != nil {
			return tr.Errorf("%s: an integer is expected, not %q", col, text)
		}
		r[col] = json.Number(text)
		return nil
	}
	r[col] = text
	return nil
}

// Clone returns a copy of the row.
func (r Row) Clone() Row {
	out := make(Row, len(r))
	for k, v := range r {
		out[k] = v
	}
	return out
}

// DecodeRow reads a table row from JSON (numbers kept as they are).
func DecodeRow(raw []byte) (Row, error) { return decodeRow(raw) }

func decodeRow(raw []byte) (Row, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var r Row
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, tr.Errorf("a row must be an object")
	}
	return r, nil
}

// encodeJSON uses two-space indentation, without escaping < > & (game texts), and an LF line
// ending.
func encodeJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// marshal returns compact JSON, without escaping < > & (the game texts are full of them).
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

func rawText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// mstRowsFile is an MST override in rows mode (the only one the forms write).
type mstRowsFile struct {
	Format  json.RawMessage   `json:"format"`
	Table   string            `json:"table"`
	Wrapper json.RawMessage   `json:"wrapper,omitempty"`
	Key     json.RawMessage   `json:"key,omitempty"`
	Rows    []json.RawMessage `json:"rows"`
	Delete  []json.RawMessage `json:"delete,omitempty"`
}

func parseRowsFile(p string, b []byte) (*mstRowsFile, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, &ErrForm{p, tr.N("the file is not a readable JSON object")}
	}
	for k := range top {
		switch k {
		case "format", "table", "wrapper", "key", "rows", "delete":
		case "groups", "object", "group_key":
			return nil, &ErrForm{p, tr.M("the file is in %s mode, not in rows mode", k)}
		default:
			return nil, &ErrForm{p, tr.M("unknown key \"%s\"", k)}
		}
	}
	if _, ok := top["rows"]; !ok {
		return nil, &ErrForm{p, tr.N("the file has no rows list")}
	}
	var f mstRowsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, &ErrForm{p, tr.N("rows or delete cannot be read")}
	}
	return &f, nil
}

// MstTable is a table as the next startup will read it: the rows of the image, replaced,
// added or removed by the override as it is written.
type MstTable struct {
	Table string
	// Key: the key column; Cols: the columns of the key (a single one, Key, most often; several
	// for town_facility_lv_mst: building and level, batch AT4b). The keys of a multi-column key
	// are their values joined by KeySep.
	Key     string
	Cols    []string
	Rows    []Row
	Base    map[string]bool // keys of the image
	Overlay map[string]bool // keys the override replaces or adds
	Deleted []string        // keys the override removes
	SHA     string          // hash of the override ("": absent)
	Problem i18n.Msg        // the override cannot be read in rows mode: the image alone
}

// Row returns the row with key k.
func (t *MstTable) Row(k string) (Row, bool) {
	for _, r := range t.Rows {
		if t.KeyOf(r) == k {
			return r, true
		}
	}
	return nil, false
}

// KeySep is the separator of the values of a multi-column key.
const KeySep = "\x1f"

// KeyOf returns the key of the row r (the values of the key columns, joined by KeySep).
func (t *MstTable) KeyOf(r Row) string {
	if len(t.Cols) == 0 {
		return r.Text(t.Key)
	}
	return rowKey(r, t.Cols)
}

// rowKey returns the values of the columns cols of r, joined by KeySep.
func rowKey(r Row, cols []string) string {
	if len(cols) == 1 {
		return r.Text(cols[0])
	}
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = r.Text(c)
	}
	return strings.Join(parts, KeySep)
}

// deleteEntryKey returns the key of a delete entry (a value, or the list of values of a
// multi-column key).
func deleteEntryKey(raw json.RawMessage, cols int) string {
	if cols <= 1 {
		return rawText(raw)
	}
	var vals []json.RawMessage
	if json.Unmarshal(raw, &vals) != nil {
		return rawText(raw)
	}
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = rawText(v)
	}
	return strings.Join(parts, KeySep)
}

func (s *Service) mstBaseRows(table string) ([]Row, error) {
	b, err := s.mstFile(table)
	if err != nil {
		return nil, err
	}
	t, ok := mstTables[table]
	if !ok || t.Wrapper == "" {
		return nil, fmt.Errorf("%s: unknown table", table)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, fmt.Errorf("the image's %s: %w", table, err)
	}
	dec := json.NewDecoder(bytes.NewReader(top[t.Wrapper]))
	dec.UseNumber()
	var rows []Row
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("the image's %s: %w", table, err)
	}
	return rows, nil
}

// SummonTable returns gacha_mst.json, gacha_category_mst.json or summon_ticket_v2_mst.json
// as the next startup will read them (override included if it can be read).
func (s *Service) SummonTable(table string) (*MstTable, error) {
	key, ok := summonKeys[table]
	if !ok {
		return nil, fmt.Errorf("%s: table outside the gates domain", table)
	}
	return s.KeyedTable(table, key)
}

// KeyedTable returns a table the server reads (server/mst/<table>), keyed by the column key,
// as the next startup will read it (override in rows mode included if it can be read). The
// creation workshop (docs/web/workshop.md) reads its templates there.
func (s *Service) KeyedTable(table, key string) (*MstTable, error) {
	return s.KeyedTableCols(table, []string{key})
}

// KeyedTableCols is KeyedTable for a key of one or more columns (town_facility_lv_mst:
// building and level). The keys of the table are the values joined by KeySep.
func (s *Service) KeyedTableCols(table string, key []string) (*MstTable, error) {
	if _, ok := mstTables[table]; !ok || len(key) == 0 || slices.Contains(key, "") {
		return nil, fmt.Errorf("%s: a table the server does not read", table)
	}
	base, err := s.mstBaseRows(table)
	if err != nil {
		return nil, err
	}
	t := &MstTable{Table: table, Key: key[0], Base: map[string]bool{}, Overlay: map[string]bool{}}
	if len(key) > 1 {
		t.Key, t.Cols = strings.Join(key, "+"), slices.Clone(key)
	}
	for _, r := range base {
		t.Base[t.KeyOf(r)] = true
	}
	p := "server/mst/" + table
	data, present, err := s.readFile(p)
	if err != nil {
		return nil, err
	}
	if !present {
		t.Rows = base
		return t, nil
	}
	t.SHA = sha(data)
	f, err := parseRowsFile(p, data)
	if err != nil {
		t.Problem = errMsg(err)
		t.Rows = base
		return t, nil
	}
	repl := map[string]Row{}
	var added []Row
	for _, raw := range f.Rows {
		r, err := decodeRow(raw)
		if err != nil {
			continue
		}
		k := t.KeyOf(r)
		if _, dup := repl[k]; dup {
			continue
		}
		repl[k] = r
		t.Overlay[k] = true
		if !t.Base[k] {
			added = append(added, r)
		}
	}
	del := map[string]bool{}
	for _, d := range f.Delete {
		k := deleteEntryKey(d, len(key))
		del[k] = true
		t.Deleted = append(t.Deleted, k)
	}
	for _, r := range base {
		k := t.KeyOf(r)
		switch {
		case del[k]:
		case repl[k] != nil:
			t.Rows = append(t.Rows, repl[k])
		default:
			t.Rows = append(t.Rows, r)
		}
	}
	t.Rows = append(t.Rows, added...)
	return t, nil
}

// MstEdit is what a form changes in a table.
type MstEdit struct {
	// Upsert: rows replaced or added, by their key.
	Upsert []Row
	// Remove: keys removed from the table (a row added by the override leaves the file; a
	// row of the image goes into delete).
	Remove []string
	// Revert: keys returned to the image (their row and their removal leave the override).
	Revert []string
}

// MstChange returns the change of server/mst/<table> that applies e; the rest of the file is
// kept. baseSHA: the hash on which the form was prepared.
func (s *Service) MstChange(table string, e MstEdit, baseSHA string) (Change, error) {
	key, ok := summonKeys[table]
	if !ok {
		return Change{}, fmt.Errorf("%s: table outside the gates domain", table)
	}
	return s.keyedMstChange(table, []string{key}, e, baseSHA, false)
}

// KeyedChange is MstChange for any table the server reads, keyed by the column key (merge by
// key: the rest of the file is kept). A new file, or one without a key, names key
// (`"key": [key]`): the forge does not know the key of every table. The creation workshop
// publishes its rows there.
func (s *Service) KeyedChange(table, key string, e MstEdit, baseSHA string) (Change, error) {
	return s.keyedMstChange(table, []string{key}, e, baseSHA, true)
}

// KeyedChangeCols is KeyedChange for a key of one or more columns (town_facility_lv_mst:
// building and level, batch AT4b); the keys of Remove and Revert are the values joined by
// KeySep (a written delete entry: the list of these values, as text). A file that names
// another key is rejected.
func (s *Service) KeyedChangeCols(table string, key []string, e MstEdit, baseSHA string) (Change, error) {
	return s.keyedMstChange(table, key, e, baseSHA, true)
}

func (s *Service) keyedMstChange(table string, key []string, e MstEdit, baseSHA string, nameKey bool) (Change, error) {
	upsert, remove := e.Upsert, e.Remove
	if _, ok := mstTables[table]; !ok || len(key) == 0 || slices.Contains(key, "") {
		return Change{}, fmt.Errorf("%s: a table the server does not read", table)
	}
	p := "server/mst/" + table
	data, present, err := s.readFile(p)
	if err != nil {
		return Change{}, err
	}
	f := &mstRowsFile{Format: json.RawMessage("1"), Table: table}
	if present {
		if f, err = parseRowsFile(p, data); err != nil {
			return Change{}, err
		}
	}
	if len(key) > 1 && len(f.Key) > 0 {
		var named []string
		if json.Unmarshal(f.Key, &named) != nil || !slices.Equal(named, key) {
			return Change{}, &ErrForm{p, tr.M("the file names the key %s, not %s", string(f.Key), strings.Join(key, " + "))}
		}
	}
	if nameKey && len(f.Key) == 0 {
		f.Key, _ = json.Marshal(key)
	}
	base, err := s.mstBaseRows(table)
	if err != nil {
		return Change{}, err
	}
	inBase := map[string]bool{}
	for _, r := range base {
		inBase[rowKey(r, key)] = true
	}
	keyOf := func(raw json.RawMessage) string {
		r, err := decodeRow(raw)
		if err != nil {
			return ""
		}
		return rowKey(r, key)
	}
	dropDelete := func(k string) {
		f.Delete = slices.DeleteFunc(f.Delete, func(d json.RawMessage) bool { return deleteEntryKey(d, len(key)) == k })
	}
	for _, r := range upsert {
		k := rowKey(r, key)
		if strings.Trim(k, KeySep) == "" {
			return Change{}, tr.Errorf("%s: a row without key %s", table, strings.Join(key, " + "))
		}
		raw, err := marshal(r)
		if err != nil {
			return Change{}, err
		}
		if i := slices.IndexFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == k }); i >= 0 {
			f.Rows[i] = raw
		} else {
			f.Rows = append(f.Rows, raw)
		}
		dropDelete(k)
	}
	for _, k := range remove {
		f.Rows = slices.DeleteFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == k })
		if inBase[k] && !slices.ContainsFunc(f.Delete, func(d json.RawMessage) bool { return deleteEntryKey(d, len(key)) == k }) {
			var quoted []byte
			if len(key) > 1 {
				quoted, _ = json.Marshal(strings.Split(k, KeySep))
			} else {
				quoted, _ = json.Marshal(k)
			}
			f.Delete = append(f.Delete, quoted)
		}
	}
	for _, k := range e.Revert {
		f.Rows = slices.DeleteFunc(f.Rows, func(x json.RawMessage) bool { return keyOf(x) == k })
		dropDelete(k)
	}
	if len(f.Rows) == 0 && len(f.Delete) == 0 {
		return Change{Path: p, Delete: true, BaseSHA: baseSHA}, nil
	}
	if f.Rows == nil {
		f.Rows = []json.RawMessage{}
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: p, Content: out, BaseSHA: baseSHA}, nil
}

// ---- Records of gacha.json ---------------------------------------------------------

// GachaPull is a unit of the pool of a gate.
type GachaPull struct {
	UnitID uint32 `json:"unit_id"`
	Weight uint32 `json:"weight"`
	Name   string `json:"name"`
}

// GachaRecord is a record of gacha.json, in the forge format. A null (omitted) visual or text
// takes that of the gacha_mst row.
type GachaRecord struct {
	ID         uint32      `json:"id"`
	Priority   uint32      `json:"priority"`
	Button     *string     `json:"button,omitempty"`
	Background *string     `json:"background,omitempty"`
	Door       *string     `json:"door,omitempty"`
	Banner     *string     `json:"banner,omitempty"`
	CaptionMsg *string     `json:"caption_msg,omitempty"`
	DetailMsg  *string     `json:"detail_msg,omitempty"`
	Pool       []GachaPull `json:"pool"`
}

// Packet returns the record in its game form.
func (r GachaRecord) Packet() packets.GachaRecord {
	out := packets.GachaRecord{ID: packets.U32Int(r.ID), Priority: packets.U32Int(r.Priority), Button: r.Button,
		Background: r.Background, Door: r.Door, Banner: r.Banner, CaptionMsg: r.CaptionMsg, DetailMsg: r.DetailMsg}
	for _, p := range r.Pool {
		out.Pool = append(out.Pool, packets.GachaPull{Name: p.Name, UnitID: packets.U32Int(p.UnitID), Weight: packets.U32Int(p.Weight)})
	}
	return out
}

// RecordOf turns a game record into the forge format.
func RecordOf(r packets.GachaRecord) GachaRecord {
	out := GachaRecord{ID: uint32(r.ID), Priority: uint32(r.Priority), Button: r.Button, Background: r.Background,
		Door: r.Door, Banner: r.Banner, CaptionMsg: r.CaptionMsg, DetailMsg: r.DetailMsg, Pool: []GachaPull{}}
	for _, p := range r.Pool {
		out.Pool = append(out.Pool, GachaPull{UnitID: uint32(p.UnitID), Weight: uint32(p.Weight), Name: p.Name})
	}
	return out
}

type recordsFile struct {
	Format  json.RawMessage   `json:"format"`
	File    string            `json:"file"`
	Records []json.RawMessage `json:"records"`
}

func parseGachaFile(b []byte) (*recordsFile, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return nil, &ErrForm{PathGacha, tr.N("the file is not a readable JSON object")}
	}
	for k := range top {
		if k != "format" && k != "file" && k != "records" {
			return nil, &ErrForm{PathGacha, tr.M("unknown key \"%s\"", k)}
		}
	}
	var f recordsFile
	if err := json.Unmarshal(b, &f); err != nil || f.Records == nil {
		return nil, &ErrForm{PathGacha, tr.N("records cannot be read")}
	}
	return &f, nil
}

func recordID(raw json.RawMessage) (uint32, bool) {
	var head struct {
		ID *json.Number `json:"id"`
	}
	if json.Unmarshal(raw, &head) != nil || head.ID == nil {
		return 0, false
	}
	n, err := strconv.ParseUint(head.ID.String(), 10, 32)
	return uint32(n), err == nil
}

// SummonGate is a gate of gacha.json as the next startup will read it.
type SummonGate struct {
	ID     uint32
	Record GachaRecord
	// RecordOverlay: the record comes from the overlay; InImage: the image has one.
	RecordOverlay, InImage bool
	// Row: its gacha_mst row (nil: none, the gate is not sold).
	Row        Row
	RowOverlay bool
	// Rejected: the server's reason if the overlay record is discarded.
	Rejected string
}

// Gates holds the gates of the next startup (image and overlay), by id.
type Gates struct {
	List     []SummonGate
	SHA      string   // hash of gacha.json of the overlay ("": absent)
	Problem  i18n.Msg // gacha.json of the overlay cannot be read as records
	MstSHA   string   // hash of gacha_mst.json of the overlay
	MstIssue i18n.Msg
	Mst      *MstTable
}

// Gate returns the gate id.
func (g *Gates) Gate(id uint32) (SummonGate, bool) {
	i := slices.IndexFunc(g.List, func(x SummonGate) bool { return x.ID == id })
	if i < 0 {
		return SummonGate{}, false
	}
	return g.List[i], true
}

// SummonGates returns the gates as the next startup will read them: the image, the records
// of the overlay on top (a record discarded by validation keeps its reason), each with its
// gacha_mst row.
func (s *Service) SummonGates() (*Gates, error) {
	base, err := s.gachaBase()
	if err != nil {
		return nil, missingFile(SettingArchive, s.cfg.ArchiveRoot, "gacha.json", err)
	}
	mst, err := s.SummonTable("gacha_mst.json")
	if err != nil {
		return nil, err
	}
	out := &Gates{MstSHA: mst.SHA, MstIssue: mst.Problem, Mst: mst}
	idx := map[uint32]int{}
	for _, r := range base {
		id := uint32(r.ID)
		if _, dup := idx[id]; dup {
			continue
		}
		idx[id] = len(out.List)
		out.List = append(out.List, SummonGate{ID: id, Record: RecordOf(r), InImage: true})
	}
	data, present, err := s.readFile(PathGacha)
	if err != nil {
		return nil, err
	}
	if present {
		out.SHA = sha(data)
		f, err := parseGachaFile(data)
		if err != nil {
			out.Problem = errMsg(err)
		} else {
			rejected := map[string]string{}
			for _, r := range s.VerdictNow(PathGacha).Rejected {
				rejected[r.ID] = r.Reason
			}
			seen := map[uint32]bool{}
			for _, raw := range f.Records {
				id, ok := recordID(raw)
				if !ok || seen[id] {
					continue
				}
				seen[id] = true
				var rec GachaRecord
				if json.Unmarshal(raw, &rec) != nil {
					continue
				}
				g := SummonGate{ID: id, Record: rec, RecordOverlay: true, Rejected: rejected[strconv.FormatUint(uint64(id), 10)]}
				if i, ok := idx[id]; ok {
					g.InImage = true
					out.List[i] = g
				} else {
					idx[id] = len(out.List)
					out.List = append(out.List, g)
				}
			}
		}
	}
	for i := range out.List {
		k := strconv.FormatUint(uint64(out.List[i].ID), 10)
		if row, ok := mst.Row(k); ok {
			out.List[i].Row, out.List[i].RowOverlay = row, mst.Overlay[k]
		}
	}
	sort.SliceStable(out.List, func(i, j int) bool { return out.List[i].ID < out.List[j].ID })
	return out, nil
}

// GachaChange returns the change of server/archive/gacha.json that replaces or adds the
// records upsert (by id) and returns the ids revert to the image (their record leaves the
// overlay); the other records are kept as they are.
func (s *Service) GachaChange(upsert []GachaRecord, revert []uint32, baseSHA string) (Change, error) {
	data, present, err := s.readFile(PathGacha)
	if err != nil {
		return Change{}, err
	}
	f := &recordsFile{Format: json.RawMessage("1"), File: "gacha.json", Records: []json.RawMessage{}}
	if present {
		if f, err = parseGachaFile(data); err != nil {
			return Change{}, err
		}
	}
	idOf := func(raw json.RawMessage) uint32 { id, _ := recordID(raw); return id }
	for _, r := range upsert {
		if r.Pool == nil {
			r.Pool = []GachaPull{}
		}
		raw, err := marshal(r)
		if err != nil {
			return Change{}, err
		}
		if i := slices.IndexFunc(f.Records, func(x json.RawMessage) bool { return idOf(x) == r.ID }); i >= 0 {
			f.Records[i] = raw
		} else {
			f.Records = append(f.Records, raw)
		}
	}
	for _, id := range revert {
		f.Records = slices.DeleteFunc(f.Records, func(x json.RawMessage) bool { return idOf(x) == id })
	}
	if len(f.Records) == 0 {
		return Change{Path: PathGacha, Delete: true, BaseSHA: baseSHA}, nil
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathGacha, Content: out, BaseSHA: baseSHA}, nil
}

// ---- Rotation -------------------------------------------------------------------------

// RotationGate is a gate of the rotation pool and the image of its tile ("": the default
// one).
type RotationGate struct {
	Gate uint32 `json:"gate"`
	Art  string `json:"art"`
}

// Rotation is summon_rotation.json, as the file writes it. The order of the pool is the
// calendar.
type Rotation struct {
	About        string         `json:"about"`
	FirstWeek    string         `json:"first_week"`
	GraceSeconds int64          `json:"grace_seconds"`
	DefaultArt   string         `json:"default_art"`
	AfterTile    int32          `json:"after_tile"`
	SlotTiles    []int32        `json:"slot_tiles"`
	Pool         []RotationGate `json:"pool"`
}

// RotationState is the rotation to modify.
type RotationState struct {
	Rotation Rotation
	// FromOverlay: the override of the overlay (otherwise the file of the image); SHA: its
	// hash ("": absent); Problem: the override cannot be read.
	FromOverlay bool
	SHA         string
	Problem     i18n.Msg
}

func parseRotation(b []byte) (Rotation, error) {
	var r Rotation
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Rotation{}, err
	}
	return r, nil
}

// SummonRotation returns the rotation as it is written: the override if it can be read,
// otherwise the file of the image.
func (s *Service) SummonRotation() (RotationState, error) {
	var st RotationState
	data, present, err := s.readFile(PathRotation)
	if err != nil {
		return st, err
	}
	if present {
		st.SHA = sha(data)
		if r, err := parseRotation(data); err == nil {
			st.Rotation, st.FromOverlay = r, true
			return st, nil
		}
		st.Problem = tr.N("the override of the rotation cannot be read")
	}
	img, err := s.archiveFile("summon_rotation.json")
	if err != nil {
		return st, err
	}
	r, err := parseRotation(img)
	if err != nil {
		return st, fmt.Errorf("the image's summon_rotation.json: %w", err)
	}
	st.Rotation = r
	return st, nil
}

// RotationChange returns the summon_rotation.json file of the overlay that writes r.
func (s *Service) RotationChange(r Rotation, baseSHA string) (Change, error) {
	if r.SlotTiles == nil {
		r.SlotTiles = []int32{}
	}
	if r.Pool == nil {
		r.Pool = []RotationGate{}
	}
	out, err := encodeJSON(r)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathRotation, Content: out, BaseSHA: baseSHA}, nil
}

// RotationWeeks returns the featured gates of weeks from to from+weeks-1 according to r (false
// if the rotation cannot rotate: first_week, slots, pool too short).
func RotationWeeks(r Rotation, from int64, weeks int) ([]summon.OverlayRotationWeek, bool) {
	b, err := json.Marshal(r)
	if err != nil {
		return nil, false
	}
	return summon.OverlayRotationSchedule(b, from, weeks)
}

// RotationFrom returns the same calendar as r, written from week: the pool starts with the gates
// of that week. The order of the pool is the calendar, counted from first_week: once the rotation
// has gone round, a gate added to or taken from the pool would move every week, the one in
// progress included. Written from last week, the weeks before the gate stay as they are.
func RotationFrom(r Rotation, week int64) Rotation {
	first, ok := gme.GameWeekOfDate(r.FirstWeek)
	size := int64(len(r.Pool))
	if !ok || size == 0 || len(r.SlotTiles) == 0 {
		return r
	}
	at := (week - first) * int64(len(r.SlotTiles)) % size
	if at < 0 {
		at += size
	}
	r.Pool = append(slices.Clone(r.Pool[at:]), r.Pool[:at]...)
	r.FirstWeek = gme.GameTime(gme.GameWeekStart(week)).Format("2006-01-02")
	return r
}

// RotationWith adds a gate at the end of the calendar; week is the one in progress. No week before
// the first one of the gate moves.
func RotationWith(r Rotation, g RotationGate, week int64) Rotation {
	r = RotationFrom(r, week-1)
	r.Pool = append(slices.Clone(r.Pool), g)
	return r
}

// RotationWithout takes a gate out of the calendar; no week before its next one moves.
func RotationWithout(r Rotation, gate uint32, week int64) Rotation {
	r = RotationFrom(r, week-1)
	r.Pool = slices.DeleteFunc(slices.Clone(r.Pool), func(e RotationGate) bool { return e.Gate == gate })
	return r
}

// ---- Domain's own effects ----------------------------------------------------------------

func init() { domainEffects = append(domainEffects, summonDomainEffects) }

// summonDomainEffects returns names and prices (gacha_mst), rates (gacha.json), and once per
// change the rail of the week (at the first file of the domain touched).
func summonDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	var out []i18n.Msg
	switch spec.Path {
	case PathGachaMst:
		out = append(out, gachaMstEffects(cur, next)...)
	case PathGacha:
		out = append(out, gachaRecordEffects(cur, next)...)
	}
	for _, p := range []string{PathGachaCategory, PathRotation, PathGacha, PathGachaMst} {
		if _, touched := next.changes[p]; touched {
			if p == spec.Path {
				out = append(out, s.railEffects(cur, next)...)
			}
			break
		}
	}
	return out
}

// maxEffects: beyond it, "… and N other(s)".
const maxEffects = 12

func capEffects(lines []i18n.Msg) []i18n.Msg {
	if len(lines) <= maxEffects {
		return lines
	}
	return append(lines[:maxEffects], tr.M("… and %d other(s).", len(lines)-maxEffects))
}

func gachaMstEffects(cur, next *env) []i18n.Msg {
	before, ok1 := mergedRows[packets.GachaMst](cur, "gacha_mst.json")
	after, ok2 := mergedRows[packets.GachaMst](next, "gacha_mst.json")
	if !ok1 || !ok2 {
		return nil
	}
	sellable := func(e *env) map[uint32]bool { return e.gachaArchive() }
	portals := map[uint32]bool{}
	for id := range sellable(cur) {
		portals[id] = true
	}
	for id := range sellable(next) {
		portals[id] = true
	}
	old := map[int32]packets.GachaMst{}
	for _, r := range before {
		old[int32(r.ID)] = r
	}
	var out []i18n.Msg
	seen := map[int32]bool{}
	for _, r := range after {
		id := int32(r.ID)
		seen[id] = true
		if !portals[uint32(id)] {
			continue
		}
		o, had := old[id]
		if !had {
			out = append(out, tr.M("Gate %d \"%s\": gacha_mst row added (%s).", id, r.Name, priceText(r)))
			continue
		}
		var parts []i18n.Msg
		if o.Name != r.Name {
			parts = append(parts, tr.M("name \"%s\" → \"%s\"", o.Name, r.Name))
		}
		if priceText(o).String() != priceText(r).String() {
			parts = append(parts, tr.M("price %s → %s", priceText(o), priceText(r)))
		}
		if len(parts) > 0 {
			out = append(out, tr.M("Gate %d: %s.", id, list(parts...)))
		}
	}
	for _, r := range before {
		if id := int32(r.ID); !seen[id] && portals[uint32(id)] {
			out = append(out, tr.M("Gate %d \"%s\": gacha_mst row removed, it can no longer be pulled.", id, r.Name))
		}
	}
	return capEffects(out)
}

func priceText(r packets.GachaMst) i18n.Msg {
	switch {
	case r.NeedGems > 0:
		return tr.M("%d gem(s)", uint32(r.NeedGems))
	case r.NeedFriendPoint > 0:
		return tr.M("%d honor point(s)", uint32(r.NeedFriendPoint))
	}
	return tr.N("free")
}

// gachaRecords returns the records of gacha.json taken at the next startup (the image,
// merged with the override of the proposed state).
func (e *env) gachaRecords() map[uint32]packets.GachaRecord {
	return memo(e, "gachaRecords", func() map[uint32]packets.GachaRecord {
		out := map[uint32]packets.GachaRecord{}
		base, err := e.s.gachaBase()
		if err != nil {
			return out
		}
		records := base
		if overlay := e.readOpt(PathGacha); overlay != nil {
			if rf, why := forge.ParseRecordsOverlay("gacha.json", overlay, false); why == "" {
				gates, effects := e.gachaRefs()
				records, _ = archive.ValidateGachaRecords(forge.ArchiveHooks(), rf, base, &gates, &effects)
			}
		}
		for _, r := range records {
			if _, dup := out[uint32(r.ID)]; !dup {
				out[uint32(r.ID)] = r
			}
		}
		return out
	})
}

// RarityShares returns the share of each rarity of a pool (descending rarity): the uniform
// pull of SummonFrom over the positive weights. rarity: the rarity of a unit.
func RarityShares(pool []GachaPull, rarity func(unit uint32) int32) (rarities []int32, percent map[int32]float64) {
	weights := map[int32]uint64{}
	var total uint64
	for _, p := range pool {
		if p.Weight == 0 {
			continue
		}
		weights[rarity(p.UnitID)] += uint64(p.Weight)
		total += uint64(p.Weight)
	}
	percent = map[int32]float64{}
	for r, w := range weights {
		rarities = append(rarities, r)
		percent[r] = 100 * float64(w) / float64(total)
	}
	sort.Slice(rarities, func(i, j int) bool { return rarities[i] > rarities[j] })
	return rarities, percent
}

func archivedRarity(unit uint32) int32 {
	if u, ok := archive.UnitArchiverInstance().Lookup(unit); ok {
		return int32(uint32(u.Rarity))
	}
	return 0
}

// sharesText returns the shares of a pool ("5★ 41.2% · 4★ 58.8%"; French "5★ 41,2 % · …"),
// the percentages written in the reader's language.
func sharesText(pool []GachaPull) i18n.Msg {
	rarities, pct := RarityShares(pool, archivedRarity)
	var out i18n.Msg
	for _, r := range rarities {
		part := tr.M("%d★ %s", r, i18n.Pct(pct[r]))
		if out.IsZero() {
			out = part
		} else {
			out = tr.M("%s · %s", out, part)
		}
	}
	if out.IsZero() {
		return tr.N("no weight")
	}
	return out
}

func gachaRecordEffects(cur, next *env) []i18n.Msg {
	before, after := cur.gachaRecords(), next.gachaRecords()
	ids := map[uint32]bool{}
	for id := range before {
		ids[id] = true
	}
	for id := range after {
		ids[id] = true
	}
	sorted := make([]uint32, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	slices.Sort(sorted)
	var out []i18n.Msg
	for _, id := range sorted {
		o, had := before[id]
		n, has := after[id]
		switch {
		case !had:
			out = append(out, tr.M("Gate %d added: %d unit(s), %s.", id, len(n.Pool), sharesText(RecordOf(n).Pool)))
		case !has:
			out = append(out, tr.M("Gate %d removed from gacha.json: it can no longer be pulled.", id))
		default:
			a, b := RecordOf(o), RecordOf(n)
			ja, _ := json.Marshal(a)
			jb, _ := json.Marshal(b)
			if bytes.Equal(ja, jb) {
				continue
			}
			pa, _ := json.Marshal(a.Pool)
			pb, _ := json.Marshal(b.Pool)
			if bytes.Equal(pa, pb) {
				out = append(out, tr.M("Gate %d: visuals, texts or priority changed; pool unchanged.", id))
				continue
			}
			out = append(out, tr.M("Gate %d: pool %d → %d unit(s); rates %s → %s.", id, len(a.Pool), len(b.Pool),
				sharesText(a.Pool), sharesText(b.Pool)))
		}
	}
	return capEffects(out)
}

// weekRail returns the gates on the rail of the week at now according to the state e, for a
// player without rule or ticket: static tiles without the pool gates, then the featured
// gates; only those the server can sell (gacha.json and gacha_mst).
func (s *Service) weekRail(e *env, now int64) map[uint32]bool {
	cats, ok := mergedRows[packets.GachaCategory](e, "gacha_category_mst.json")
	if !ok {
		if c := cache.Instance(); c != nil {
			cats = c.GachaListRsp().GachaCategories
		}
	}
	pool := map[uint32]bool{}
	var featured []uint32
	if text := s.rotationText(e, PathRotation, "summon_rotation.json"); text != nil {
		if gates, ok := summon.OverlayRotationPool(text); ok {
			if weeks, ok := summon.OverlayRotationSchedule(text, gme.GameWeekAt(now), 1); ok && len(weeks) == 1 {
				for _, g := range gates {
					pool[g] = true
				}
				featured = weeks[0].Gates
			}
		}
	}
	sellable := e.gachaArchive()
	refs, _ := e.gachaRefs()
	out := map[uint32]bool{}
	add := func(g uint32) {
		if sellable[g] && refs.Contains(int32(g)) {
			out[g] = true
		}
	}
	for _, c := range cats {
		for _, part := range strings.Split(c.GachaIDList, ",") {
			n, err := strconv.ParseUint(strings.TrimSpace(part), 10, 32)
			if err != nil || pool[uint32(n)] {
				continue
			}
			add(uint32(n))
		}
	}
	for _, g := range featured {
		add(g)
	}
	return out
}

func (s *Service) railEffects(cur, next *env) []i18n.Msg {
	now := s.now().Unix()
	before, after := s.weekRail(cur, now), s.weekRail(next, now)
	names := gateNames()
	label := func(set map[uint32]bool, other map[uint32]bool) string {
		var ids []uint32
		for g := range set {
			if !other[g] {
				ids = append(ids, g)
			}
		}
		slices.Sort(ids)
		parts := make([]string, 0, len(ids))
		for _, g := range ids {
			l := strconv.FormatUint(uint64(g), 10)
			if n := names[g]; n != "" {
				l += " " + n
			}
			parts = append(parts, l)
		}
		return strings.Join(parts, ", ")
	}
	left, joined := label(before, after), label(after, before)
	if left == "" && joined == "" {
		return []i18n.Msg{tr.M("This week's rail does not change (%d gates, excluding tickets and rules).", len(after))}
	}
	var out []i18n.Msg
	if left != "" {
		out = append(out, tr.M("Leaving this week's rail: %s.", left))
	}
	if joined != "" {
		out = append(out, tr.M("Joining this week's rail: %s.", joined))
	}
	return out
}
