package overlay

// Server settings (batch W10, docs/web/gifts.md): the four "bonus" files of the overlay,
// read and rewritten for the admin forms.
//
//   - server/tuning.json: a flat object of numbers (fusion, evolution by duplicate, capture
//     floor, boss captures by rarity); reloaded live. An unknown key is kept.
//   - server/capture.json: the capture per unit and per mission; reloaded live.
//   - server/starter.json: the end-of-tutorial pack; reloaded live.
//   - server/archive/boss_drops.json: the policy of capturable bosses, whole file read
//     at startup.
//
// The bounds and the verdict stay those of the server (internal/forge, internal/archive),
// which Service.Validate and Service.Write apply; this file only reads and writes the shapes.
// A file empty of meaning leaves the overlay: empty overlay, game as before.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
)

// The settings files.
const (
	PathTuning    = "server/tuning.json"
	PathCapture   = "server/capture.json"
	PathStarter   = "server/starter.json"
	PathBossDrops = "server/archive/boss_drops.json"
)

// ---- tuning.json ---------------------------------------------------------------------------

// TuningKey is a key of tuning.json that the server reads.
type TuningKey struct {
	Key     string
	Default string // the server's value without the key ("": that of boss_drops.json)
	Whole   bool   // whole percentage
	Flag    bool   // 0 or 1
}

// TuningKeys lists the keys read by the server (internal/forge/tuning.go), in the order of
// the written file.
var TuningKeys = func() []TuningKey {
	keys := []TuningKey{
		{Key: "fusion_sp_chance_pct", Default: "20"},
		{Key: "fusion_sp_chance_per_star_pct", Default: "1"},
		{Key: "dup_evo_enabled", Default: "1", Flag: true},
		{Key: "dup_evo_zel_pct", Default: "0"},
		{Key: "dup_evo_karma_pct", Default: "0"},
		{Key: "capture_floor_pct", Default: "40", Whole: true},
	}
	for rarity := 1; rarity <= 8; rarity++ {
		keys = append(keys, TuningKey{Key: "boss_drop_pct_r" + strconv.Itoa(rarity), Whole: true})
	}
	return append(keys, TuningKey{Key: "boss_drop_merit_pct", Whole: true})
}()

// TuningFile is tuning.json as written. Values: the known keys present; Extra: the unknown
// keys (a newer tool may add some), kept as they are.
type TuningFile struct {
	Values map[string]float64
	Extra  map[string]json.RawMessage
}

// ParseTuningFile reloads tuning.json for the form. An *ErrForm error: the file is not an
// object of numbers and is fixed in expert mode.
func ParseTuningFile(b []byte) (*TuningFile, error) {
	var raw map[string]json.RawMessage
	if err := strictJSON(b, &raw); err != nil || raw == nil {
		return nil, &ErrForm{PathTuning, tr.N("the file is not a readable JSON object")}
	}
	f := &TuningFile{Values: map[string]float64{}, Extra: map[string]json.RawMessage{}}
	known := map[string]bool{}
	for _, k := range TuningKeys {
		known[k.Key] = true
	}
	for key, value := range raw {
		if !known[key] {
			f.Extra[key] = value
			continue
		}
		var n float64
		if err := json.Unmarshal(value, &n); err != nil {
			return nil, &ErrForm{PathTuning, tr.M("key %s is not a number", key)}
		}
		f.Values[key] = n
	}
	return f, nil
}

// Empty reports whether there is no key.
func (f *TuningFile) Empty() bool { return len(f.Values) == 0 && len(f.Extra) == 0 }

// Marshal returns the written file, the known keys in the order of TuningKeys, then the others.
func (f *TuningFile) Marshal() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{")
	n := 0
	put := func(key string, value []byte) {
		if n > 0 {
			b.WriteString(",")
		}
		n++
		name, _ := json.Marshal(key)
		b.WriteString("\n  ")
		b.Write(name)
		b.WriteString(": ")
		b.Write(value)
	}
	for _, k := range TuningKeys {
		if v, ok := f.Values[k.Key]; ok {
			put(k.Key, []byte(strconv.FormatFloat(v, 'f', -1, 64)))
		}
	}
	extra := make([]string, 0, len(f.Extra))
	for key := range f.Extra {
		extra = append(extra, key)
	}
	slices.Sort(extra)
	for _, key := range extra {
		var compact bytes.Buffer
		if err := json.Compact(&compact, f.Extra[key]); err != nil {
			return nil, err
		}
		put(key, compact.Bytes())
	}
	b.WriteString("\n}\n")
	return b.Bytes(), nil
}

// Tuning returns tuning.json as it is written and its hash ("": absent, empty file).
func (s *Service) Tuning() (*TuningFile, string, error) {
	data, present, err := s.readFile(PathTuning)
	if err != nil {
		return nil, "", err
	}
	if !present {
		return &TuningFile{Values: map[string]float64{}, Extra: map[string]json.RawMessage{}}, "", nil
	}
	f, err := ParseTuningFile(data)
	if err != nil {
		return nil, sha(data), err
	}
	return f, sha(data), nil
}

// TuningChange returns the change that writes f; without any key, the file is deleted (the
// server goes back to its defaults).
func (s *Service) TuningChange(f *TuningFile, baseSHA string) (Change, error) {
	if f.Empty() {
		return Change{Path: PathTuning, Delete: true, BaseSHA: baseSHA}, nil
	}
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathTuning, Content: b, BaseSHA: baseSHA}, nil
}

// ---- capture.json --------------------------------------------------------------------------

// CaptureRule is a capture rule as written. Mission 0: the rule applies to the unit
// everywhere; otherwise in this mission only (it takes precedence).
type CaptureRule struct {
	Mission uint32
	Unit    uint32
	Enabled *bool   // nil: not stated
	Rate    *uint32 // nil: the archive's chance
	// FirstClear: certain until the player's first clear, then the rest of the rule (X39);
	// only with a Mission.
	FirstClear bool
}

// CaptureFile is capture.json, its rules in the order of the written file (units, then
// missions, by id).
type CaptureFile struct {
	Rules []CaptureRule
}

type captureRuleJSON struct {
	Enabled *bool    `json:"enabled,omitempty"`
	Rate    *float64 `json:"rate,omitempty"`

	FirstClear bool `json:"first_clear,omitempty"`
}

// ParseCaptureFile reloads capture.json for the form. An *ErrForm error: the file cannot be
// read this way (unknown key, invalid id or rate).
func ParseCaptureFile(b []byte) (*CaptureFile, error) {
	var raw struct {
		Units    map[string]captureRuleJSON            `json:"units"`
		Missions map[string]map[string]captureRuleJSON `json:"missions"`
	}
	if err := strictJSON(b, &raw); err != nil {
		return nil, &ErrForm{PathCapture, tr.M("the file cannot be read (%s)", err.Error())}
	}
	f := &CaptureFile{}
	add := func(mission uint32, key string, r captureRuleJSON) error {
		unit, err := strconv.ParseUint(key, 10, 32)
		if err != nil || unit == 0 {
			return &ErrForm{PathCapture, tr.M("the unit id \"%s\" is not a number", key)}
		}
		if r.FirstClear && mission == 0 {
			return &ErrForm{PathCapture, tr.M("the rule of unit %s guarantees a first capture (\"first_clear\"), which only a rule with a mission can do", key)}
		}
		rule := CaptureRule{Mission: mission, Unit: uint32(unit), Enabled: r.Enabled, FirstClear: r.FirstClear}
		if r.Rate != nil {
			if *r.Rate < 0 || *r.Rate > 100 || *r.Rate != float64(uint32(*r.Rate)) {
				return &ErrForm{PathCapture, tr.M("the rate of unit %s is not an integer from 0 to 100", key)}
			}
			rate := uint32(*r.Rate)
			rule.Rate = &rate
		}
		f.Rules = append(f.Rules, rule)
		return nil
	}
	for key, r := range raw.Units {
		if err := add(0, key, r); err != nil {
			return nil, err
		}
	}
	for mkey, rules := range raw.Missions {
		mission, err := strconv.ParseUint(mkey, 10, 32)
		if err != nil || mission == 0 {
			return nil, &ErrForm{PathCapture, tr.M("the mission id \"%s\" is not a number", mkey)}
		}
		for key, r := range rules {
			if err := add(uint32(mission), key, r); err != nil {
				return nil, err
			}
		}
	}
	f.sort()
	return f, nil
}

func (f *CaptureFile) sort() {
	slices.SortStableFunc(f.Rules, func(a, b CaptureRule) int {
		return cmp.Or(cmp.Compare(a.Mission, b.Mission), cmp.Compare(a.Unit, b.Unit))
	})
}

// Marshal returns the written file; a repeated rule (same mission, same unit) keeps the
// last one.
func (f *CaptureFile) Marshal() ([]byte, error) {
	f.sort()
	rule := func(r CaptureRule) string {
		var parts []string
		if r.Enabled != nil {
			parts = append(parts, `"enabled": `+strconv.FormatBool(*r.Enabled))
		}
		if r.Rate != nil {
			parts = append(parts, `"rate": `+strconv.FormatUint(uint64(*r.Rate), 10))
		}
		if r.FirstClear {
			parts = append(parts, `"first_clear": true`)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	last := map[[2]uint32]int{}
	for i, r := range f.Rules {
		last[[2]uint32{r.Mission, r.Unit}] = i
	}
	var units, missions bytes.Buffer
	nUnits, nMissions, open := 0, 0, uint32(0)
	for i, r := range f.Rules {
		if last[[2]uint32{r.Mission, r.Unit}] != i {
			continue
		}
		id := strconv.FormatUint(uint64(r.Unit), 10)
		if r.Mission == 0 {
			if nUnits > 0 {
				units.WriteString(",")
			}
			nUnits++
			units.WriteString("\n    \"" + id + "\": " + rule(r))
			continue
		}
		if r.Mission != open {
			if open != 0 {
				missions.WriteString("\n    }")
			}
			if nMissions > 0 {
				missions.WriteString(",")
			}
			nMissions++
			missions.WriteString("\n    \"" + strconv.FormatUint(uint64(r.Mission), 10) + "\": {")
			open = r.Mission
		} else {
			missions.WriteString(",")
		}
		missions.WriteString("\n      \"" + id + "\": " + rule(r))
	}
	if open != 0 {
		missions.WriteString("\n    }")
	}
	var b bytes.Buffer
	b.WriteString("{\n  \"units\": {")
	b.Write(units.Bytes())
	if nUnits > 0 {
		b.WriteString("\n  ")
	}
	b.WriteString("},\n  \"missions\": {")
	b.Write(missions.Bytes())
	if nMissions > 0 {
		b.WriteString("\n  ")
	}
	b.WriteString("}\n}\n")
	return b.Bytes(), nil
}

// Capture returns capture.json as it is written and its hash ("": absent).
func (s *Service) Capture() (*CaptureFile, string, error) {
	data, present, err := s.readFile(PathCapture)
	if err != nil {
		return nil, "", err
	}
	if !present {
		return &CaptureFile{}, "", nil
	}
	f, err := ParseCaptureFile(data)
	if err != nil {
		return nil, sha(data), err
	}
	return f, sha(data), nil
}

// CaptureChange returns the change that writes f; without a rule, the file is deleted (each
// unit keeps the archive's chance).
func (s *Service) CaptureChange(f *CaptureFile, baseSHA string) (Change, error) {
	if len(f.Rules) == 0 {
		return Change{Path: PathCapture, Delete: true, BaseSHA: baseSHA}, nil
	}
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathCapture, Content: b, BaseSHA: baseSHA}, nil
}

// ---- starter.json --------------------------------------------------------------------------

// StarterItem is an item line of the starter pack.
type StarterItem struct {
	ID    int64 `json:"id"`
	Count int64 `json:"count"`
}

// StarterUnit is a unit of the starter pack.
type StarterUnit struct {
	ID int64 `json:"id"`
}

// StarterFile is starter.json; each key is required, no other is accepted.
type StarterFile struct {
	Format int64         `json:"format"`
	Gems   int64         `json:"gems"`
	Zel    int64         `json:"zel"`
	Karma  int64         `json:"karma"`
	Items  []StarterItem `json:"items"`
	Units  []StarterUnit `json:"units"`
}

// Bounds of the starter pack (internal/forge/starter_pack.go).
const (
	StarterMaxGems      = forge.KStarterMaxGems
	StarterMaxCurrency  = forge.KStarterMaxCurrency
	StarterMaxItems     = forge.KStarterMaxItems
	StarterMaxItemCount = forge.KStarterMaxItemCount
	StarterMaxUnits     = forge.KStarterMaxUnits
)

// DefaultStarter returns the server's pack without starter.json.
func DefaultStarter() *StarterFile {
	d := forge.DefaultStarterPack()
	f := &StarterFile{Format: 1, Gems: int64(d.Gems), Zel: int64(d.Zel), Karma: int64(d.Karma), Items: []StarterItem{}, Units: []StarterUnit{}}
	for _, it := range d.Items {
		f.Items = append(f.Items, StarterItem{ID: int64(it.ID), Count: int64(it.Count)})
	}
	for _, id := range d.Units {
		f.Units = append(f.Units, StarterUnit{ID: int64(id)})
	}
	return f
}

// ParseStarterFile reloads starter.json for the form. An *ErrForm error: the file cannot be
// read this way.
func ParseStarterFile(b []byte) (*StarterFile, error) {
	var f StarterFile
	if err := strictJSON(b, &f); err != nil {
		return nil, &ErrForm{PathStarter, tr.M("the file cannot be read (%s)", err.Error())}
	}
	return &f, nil
}

// Marshal returns the written file (two spaces, final LF).
func (f *StarterFile) Marshal() ([]byte, error) {
	out := *f
	out.Format = 1
	if out.Items == nil {
		out.Items = []StarterItem{}
	}
	if out.Units == nil {
		out.Units = []StarterUnit{}
	}
	return encodeJSON(out)
}

// Starter returns starter.json as it is written and its hash; when absent, the server's
// default pack and an empty hash.
func (s *Service) Starter() (f *StarterFile, baseSHA string, present bool, err error) {
	data, present, err := s.readFile(PathStarter)
	if err != nil {
		return nil, "", false, err
	}
	if !present {
		return DefaultStarter(), "", false, nil
	}
	f, err = ParseStarterFile(data)
	if err != nil {
		return nil, sha(data), true, err
	}
	return f, sha(data), true, nil
}

// StarterChange returns the change that writes f.
func (s *Service) StarterChange(f *StarterFile, baseSHA string) (Change, error) {
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathStarter, Content: b, BaseSHA: baseSHA}, nil
}

// ---- boss_drops.json -----------------------------------------------------------------------

// BossDropsFile is server/archive/boss_drops.json, the policy of capturable bosses. The
// first two keys are required; index 0 of the list is unused.
type BossDropsFile struct {
	ChanceByLineRarity []uint32 `json:"chance_by_line_rarity"`
	DropMeritPercent   uint32   `json:"drop_merit_percent"`
	Note               string   `json:"note,omitempty"`
}

// DefaultBossDrops returns the server's policy without a file in the image.
func DefaultBossDrops() *BossDropsFile {
	p := archive.DefaultBossDropPolicy()
	return &BossDropsFile{ChanceByLineRarity: slices.Clone(p.ChanceByLineRarity), DropMeritPercent: p.DropMeritPercent, Note: p.Note}
}

// ParseBossDropsFile reloads boss_drops.json for the form. An *ErrForm error: the file
// cannot be read this way (unknown key, list that does not have 9 chances).
func ParseBossDropsFile(b []byte) (*BossDropsFile, error) {
	var f BossDropsFile
	if err := strictJSON(b, &f); err != nil {
		return nil, &ErrForm{PathBossDrops, tr.M("the file cannot be read (%s)", err.Error())}
	}
	if len(f.ChanceByLineRarity) != 9 {
		return nil, &ErrForm{PathBossDrops, tr.N("chance_by_line_rarity must carry 9 chances (indices 0 to 8)")}
	}
	return &f, nil
}

// Marshal returns the written file, the list of chances on one line.
func (f *BossDropsFile) Marshal() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{\n  \"chance_by_line_rarity\": [")
	for i, c := range f.ChanceByLineRarity {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.FormatUint(uint64(c), 10))
	}
	b.WriteString("],\n  \"drop_merit_percent\": " + strconv.FormatUint(uint64(f.DropMeritPercent), 10))
	if f.Note != "" {
		note, err := marshal(f.Note)
		if err != nil {
			return nil, err
		}
		b.WriteString(",\n  \"note\": ")
		b.Write(note)
	}
	b.WriteString("\n}\n")
	return b.Bytes(), nil
}

// BossDrops returns the override of boss_drops.json as it is written and its hash; when
// absent, the policy of the image (its file if it can be read, otherwise the server's
// defaults) and an empty hash.
func (s *Service) BossDrops() (f *BossDropsFile, baseSHA string, present bool, err error) {
	data, present, err := s.readFile(PathBossDrops)
	if err != nil {
		return nil, "", false, err
	}
	if !present {
		// The image file starts from the defaults, like its loader: an absent key keeps its own.
		f = DefaultBossDrops()
		if img := s.archiveBase("boss_drops.json"); img != nil {
			if json.Unmarshal(img, f) != nil || len(f.ChanceByLineRarity) != 9 {
				f = DefaultBossDrops()
			}
		}
		return f, "", false, nil
	}
	f, err = ParseBossDropsFile(data)
	if err != nil {
		return nil, sha(data), true, err
	}
	return f, sha(data), true, nil
}

// BossDropsChange returns the change that writes f.
func (s *Service) BossDropsChange(f *BossDropsFile, baseSHA string) (Change, error) {
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathBossDrops, Content: b, BaseSHA: baseSHA}, nil
}
