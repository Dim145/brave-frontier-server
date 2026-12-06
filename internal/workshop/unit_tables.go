package workshop

// The unit tables as the next startup will read them, for the "unit" kind (batch AT5): the
// image and its override server/mst/<table> (Env.Table), plus the rows of
// server/client_units.json (the imported batches: X9 adds them to the server table, or replaces
// the row with the same key there). Read once per Env, indexed by key.

import (
	"encoding/json"
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// Unit tables and columns (internal/packets: UnitMst, UnitCgsMst, UnitCommentMst, SkillMst,
// SkillLevelMst, LeaderSkillMst, ExtraPassiveSkillMst, UnitFe*, UnitEvoMst).
const (
	unitTable        = "unit_mst.json"
	unitCgsTable     = "unit_cgs_mst.json"
	unitCommentTable = "unit_comment_mst.json"
	skillTable       = "skill_mst.json"
	skillLevelTable  = "skill_level_mst.json"
	leaderTable      = "leader_skill_mst.json"
	extraTable       = "extra_passive_skill_mst.json"
	feSkillTable     = "fe_skill_mst.json"
	unitFeSkillTable = "unit_fe_skill_mst.json"
	unitFeCatTable   = "unit_fe_category_mst.json"
	unitEvoTable     = "unit_evo_mst.json"
	expPatternTable  = "unit_exp_pattern_mst.json"

	colUnitID     = "pn16CNah"
	colSkillID    = "nj9Lw7mV"
	colLeaderID   = "oS3kTZ2W"
	colExtraID    = "cP83zNsv"
	colFeSkillID  = "ri6D9yBi"
	colFeCategory = "VgU78CYj"
	colEvoTarget  = "74VFwuTd"
	colExpPattern = "5UvTp7q1"
	colLevel      = "D9wXQI2V"
)

// unitTableKeys holds the key of each unit table (one or more columns).
var unitTableKeys = map[string][]string{
	unitTable: {colUnitID}, unitCgsTable: {colUnitID}, unitCommentTable: {colUnitID},
	skillTable: {colSkillID}, skillLevelTable: {colSkillID}, leaderTable: {colLeaderID}, extraTable: {colExtraID},
	feSkillTable: {colFeSkillID}, unitFeSkillTable: {colUnitID, colFeSkillID}, unitFeCatTable: {colUnitID, colFeCategory},
	unitEvoTable: {colUnitID, colEvoTarget}, expPatternTable: {colExpPattern, colLevel},
}

// unitTab is a unit table, its rows and their index by key (values joined by overlay.KeySep for
// a multi-column key).
type unitTab struct {
	key   []string
	rows  []overlay.Row
	byKey map[string]overlay.Row
	// lot: the keys that server/client_units.json gives.
	batch map[string]bool
}

// keyOf returns the key of row r.
func (t *unitTab) keyOf(r overlay.Row) string {
	if len(t.key) == 1 {
		return r.Text(t.key[0])
	}
	parts := make([]string, len(t.key))
	for i, c := range t.key {
		parts[i] = r.Text(c)
	}
	return strings.Join(parts, overlay.KeySep)
}

// row returns the row with key k (false: absent).
func (t *unitTab) row(k string) (overlay.Row, bool) {
	r, ok := t.byKey[k]
	return r, ok
}

// batchFile is server/client_units.json, read once (absent: empty).
type batchFile struct {
	units map[string]bool
	rows  map[string][]overlay.Row
}

// batchRows returns server/client_units.json (the imported batches).
func (e *Env) batchRows() *batchFile {
	if e.batch != nil {
		return e.batch
	}
	l := &batchFile{units: map[string]bool{}, rows: map[string][]overlay.Row{}}
	e.batch = l
	ov := e.s.cfg.Overlay
	if ov == nil {
		return l
	}
	data, present, err := ov.ReadFile(overlay.PathClientUnits)
	if err != nil || !present {
		return l
	}
	var f struct {
		Units []string                     `json:"units"`
		Rows  map[string][]json.RawMessage `json:"rows"`
	}
	if json.Unmarshal(data, &f) != nil {
		return l
	}
	for _, u := range f.Units {
		l.units[strings.TrimSpace(u)] = true
	}
	for table, raws := range f.Rows {
		for _, raw := range raws {
			if r, err := overlay.DecodeRow(raw); err == nil {
				l.rows[table] = append(l.rows[table], r)
			}
		}
	}
	return l
}

// unitTable returns unit table file as the next startup will read it (image, override, rows of
// the imported batches).
func (e *Env) unitTable(file string) (*unitTab, error) {
	if t, ok := e.units[file]; ok {
		return t, nil
	}
	key := unitTableKeys[file]
	base, err := e.TableCols(file, key)
	if err != nil {
		return nil, err
	}
	t := &unitTab{key: key, byKey: make(map[string]overlay.Row, len(base.Rows)), batch: map[string]bool{}}
	index := map[string]int{}
	for _, r := range base.Rows {
		k := t.keyOf(r)
		index[k] = len(t.rows)
		t.rows = append(t.rows, r)
	}
	for _, r := range e.batchRows().rows[file] {
		k := t.keyOf(r)
		t.batch[k] = true
		if i, ok := index[k]; ok {
			t.rows[i] = r
			continue
		}
		index[k] = len(t.rows)
		t.rows = append(t.rows, r)
	}
	for _, r := range t.rows {
		t.byKey[t.keyOf(r)] = r
	}
	if e.units == nil {
		e.units = map[string]*unitTab{}
	}
	e.units[file] = t
	return t, nil
}

// clientTableKeys returns the keys of the client table matching file (the content's .dat,
// without what X9 publishes), read once; nil when it does not read (content absent, tests):
// nothing is then rejected on that ground, X9 validates at publication.
func (e *Env) clientTableKeys(file string) map[string]bool {
	if keys, ok := e.clientKeys[file]; ok {
		return keys
	}
	var keys map[string]bool
	if ov := e.s.cfg.Overlay; ov != nil {
		if k, err := forge.ClientTableKeys(forge.ClientUnitsSource{MstRoot: ov.MstRoot(), AssetRoots: e.s.cfg.GameRoots}, file); err == nil {
			keys = k
		}
	}
	if e.clientKeys == nil {
		e.clientKeys = map[string]map[string]bool{}
	}
	e.clientKeys[file] = keys
	return keys
}

// workshopUnits returns the workshop units (all drafts of the kind, published or not): a
// publication publishes them all together.
func (e *Env) workshopUnits() map[string]*Draft {
	out := map[string]*Draft{}
	drafts, err := e.drafts()
	if err != nil {
		return out
	}
	for _, d := range drafts {
		if d.Kind == unitKindID {
			out[d.Ident] = d
		}
	}
	return out
}

// clientKnowsUnit reports whether the client will know unit id at publication (its table, an
// imported batch, a workshop unit). True when its table does not read.
func (e *Env) clientKnowsUnit(id string) bool {
	keys := e.clientTableKeys(unitTable)
	if keys == nil || keys[id] || e.batchRows().units[id] {
		return true
	}
	_, ok := e.workshopUnits()[id]
	return ok
}

// clientKnowsItem reports whether the client will know item id (F_ITEM_MST, a batch, a workshop
// item). True when its table does not read.
func (e *Env) clientKnowsItem(id string) bool {
	client, _ := e.clientItems()
	if client == nil || client[id] {
		return true
	}
	drafts, err := e.drafts()
	if err != nil {
		return false
	}
	for _, d := range drafts {
		if d.Kind == "item" && d.Ident == id {
			return true
		}
	}
	return false
}

// itemExists reports whether item id is in item_mst of the next startup (image, override), in an
// imported batch or in the workshop.
func (e *Env) itemExists(id string) bool {
	if t, err := itemRows(e); err == nil {
		for _, r := range t.Rows {
			if r.Text(colItemID) == id {
				return true
			}
		}
	}
	if _, batch := e.clientItems(); batch[id] {
		return true
	}
	drafts, err := e.drafts()
	if err != nil {
		return false
	}
	for _, d := range drafts {
		if d.Kind == "item" && d.Ident == id {
			return true
		}
	}
	return false
}

// itoa returns an integer as text.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }
