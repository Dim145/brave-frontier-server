package forge

// Port of forge/Capture.hpp and Capture.cpp: <balance_root>/server/
// capture.json, which units can be captured and how often (#155).
// MissionStart applies them to the battle it serves, after the slot pulls and
// the bosses' base-form captures: archive, hand-built battles and snapshots.
// Tutorial missions 1 and 2 are left alone.
//
//	{"units":    {"<unit id>": {"enabled": false} | {"rate": 25} | {"enabled": true, "rate": 10}},
//	 "missions": {"<mission id>": {"<unit id>": {… same …}}}}
//
// Go extension (X39, docs/intended-deviations.md): a mission's rule also takes
// "first_clear": true. The capture is then certain until the player's first clear of
// the mission; afterwards the rest of the rule applies ({"first_clear": true, "rate": 0}:
// never again).
//
// A unit the file does not name keeps the archive's chance; without a file
// nothing changes. The file is reloaded when it changes (size and date); an
// unreadable file or a bad value keeps the last good rules.

import (
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// KDefaultCaptureRate is MissionArchiver::kMinCaptureChance, the archive's 40 % floor.
const KDefaultCaptureRate uint32 = 40

// CaptureRule is forge::CaptureRule.
type CaptureRule struct {
	Enabled *bool
	Rate    *uint32
	// FirstClear: certain until the player's first clear of the mission (X39); mission
	// rules only.
	FirstClear bool
}

// CaptureRules is forge::CaptureRules.
type CaptureRules struct {
	Units    map[uint32]*CaptureRule
	Missions map[uint32]map[uint32]*CaptureRule
}

// Find is CaptureRules::find: the rule for unit in mission, or nil if the
// file names neither.
func (c *CaptureRules) Find(mission, unit uint32) *CaptureRule {
	if m, ok := c.Missions[mission]; ok {
		if r, ok := m[unit]; ok {
			return r
		}
	}
	return c.Units[unit]
}

// FirstClear reports whether mission guarantees the capture of unit until the player's first
// clear (X39). Never in tutorial missions 1 and 2.
func (c *CaptureRules) FirstClear(mission, unit uint32) bool {
	if mission == 1 || mission == 2 {
		return false
	}
	r := c.Missions[mission][unit]
	return r != nil && r.FirstClear
}

type rawCaptureRule struct {
	enabled    *bool
	rate       *float64
	firstClear *bool
}

type rawCapture struct {
	units    map[string]*rawCaptureRule
	missions map[string]map[string]*rawCaptureRule
}

// kCaptureOpts: unknown key ignored, text after the value rejected.
var kCaptureOpts = packets.Options{ValidateTrailingWhitespace: true}

// readRule reads a RawRule into the existing value (std::map::operator[]:
// a repeated key reads the same element again).
func readRule(r *GlzReader, m map[string]*rawCaptureRule, key string) {
	rule, ok := m[key]
	if !ok {
		rule = &rawCaptureRule{}
		m[key] = rule
	}
	r.Object([]GlzField{
		{"enabled", false, func(r *GlzReader) { r.OptBool(&rule.enabled) }},
		{"rate", false, func(r *GlzReader) { r.OptFloat64(&rule.rate) }},
		{"first_clear", false, func(r *GlzReader) { r.OptBool(&rule.firstClear) }},
	})
}

func (raw *rawCapture) read(r *GlzReader) {
	raw.units = map[string]*rawCaptureRule{}
	raw.missions = map[string]map[string]*rawCaptureRule{}
	r.Object([]GlzField{
		{"units", false, func(r *GlzReader) {
			r.Map(func(key string) { readRule(r, raw.units, key) })
		}},
		{"missions", false, func(r *GlzReader) {
			r.Map(func(mkey string) {
				rules, ok := raw.missions[mkey]
				if !ok {
					rules = map[string]*rawCaptureRule{}
					raw.missions[mkey] = rules
				}
				r.Map(func(ukey string) { readRule(r, rules, ukey) })
			})
		}},
	})
}

// captureID is idOf: a non-zero id written in decimal.
func captureID(text string) (uint32, bool) {
	id, ok := fromCharsUint32Whole(text)
	return id, ok && id != 0
}

// captureRuleOf is ruleOf: the reason for a rejection, or "" and the rule written into out.
func captureRuleOf(raw *rawCaptureRule, where string, out *CaptureRule) string {
	out.FirstClear = raw.firstClear != nil && *raw.firstClear
	if raw.enabled == nil && raw.rate == nil && !out.FirstClear {
		return where + " needs \"enabled\" or \"rate\""
	}
	if raw.rate != nil {
		r := *raw.rate
		if !(r >= 0.0 && r <= 100.0) || r != float64(uint32(r)) {
			return where + " rate must be a whole number from 0 to 100"
		}
		v := uint32(r)
		out.Rate = &v
	}
	out.Enabled = raw.enabled
	return ""
}

func parseCapture(text string, out *CaptureRules) string {
	var raw rawCapture
	r := NewGlzReader([]byte(text), kCaptureOpts)
	if err := r.Read(raw.read); err != nil {
		return "not valid JSON: " + glzFormatError(err, []byte(text))
	}
	next := CaptureRules{Units: map[uint32]*CaptureRule{}, Missions: map[uint32]map[uint32]*CaptureRule{}}
	slot := func(m map[uint32]*CaptureRule, id uint32) *CaptureRule {
		if r, ok := m[id]; ok {
			return r
		}
		r := &CaptureRule{}
		m[id] = r
		return r
	}
	// std::map<std::string, …>: keys walked in string order.
	for _, key := range sortedKeys(raw.units) {
		unit, ok := captureID(key)
		if !ok {
			return "units: \"" + key + "\" is not a unit id"
		}
		rule := slot(next.Units, unit)
		if why := captureRuleOf(raw.units[key], "unit "+key, rule); why != "" {
			return why
		}
		if rule.FirstClear {
			return "unit " + key + ": \"first_clear\" only goes in a mission's rule"
		}
	}
	for _, mkey := range sortedKeys(raw.missions) {
		mission, ok := captureID(mkey)
		if !ok {
			return "missions: \"" + mkey + "\" is not a mission id"
		}
		rules := raw.missions[mkey]
		for _, ukey := range sortedKeys(rules) {
			unit, ok := captureID(ukey)
			if !ok {
				return "mission " + mkey + ": \"" + ukey + "\" is not a unit id"
			}
			m, ok := next.Missions[mission]
			if !ok {
				m = map[uint32]*CaptureRule{}
				next.Missions[mission] = m
			}
			if why := captureRuleOf(rules[ukey], "mission "+mkey+" unit "+ukey, slot(m, unit)); why != "" {
				return why
			}
		}
	}
	*out = next
	return ""
}

var captureState = struct {
	sync.Mutex
	file  liveFile
	rules atomic.Pointer[CaptureRules]
}{}

func init() {
	captureState.rules.Store(&CaptureRules{})
}

func refreshCapture() {
	l := &captureState
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "capture.json")
	present, changed := l.file.changed(path)
	if !changed {
		return
	}
	if !present {
		l.rules.Store(&CaptureRules{})
		logger().Info("forge: no capture.json; every battle keeps the archive's capture chances")
		return
	}
	b, _ := storage.ReadFile(path)
	var next CaptureRules
	if why := parseCapture(string(b), &next); why != "" {
		logger().Warn("forge: capture.json REJECTED: " + why + "; the last good rules stay in force")
		return
	}
	missionRules := 0
	for _, rules := range next.Missions {
		missionRules += len(rules)
	}
	logger().Info("forge: capture.json taken: " + strconv.Itoa(len(next.Units)) + " unit rule(s), " +
		strconv.Itoa(missionRules) + " quest rule(s) in " + strconv.Itoa(len(next.Missions)) + " quest(s)")
	l.rules.Store(&next)
}

// GetCaptureRules is forge::captureRules(): the rules in force (empty without a file).
func GetCaptureRules() *CaptureRules {
	captureState.Lock()
	defer captureState.Unlock()
	refreshCapture()
	return captureState.rules.Load()
}

// ApplyCaptureRules is forge::applyCaptureRules: applies the rules to a served
// battle; capturable(unit) says whether MissionEnd could give this unit
// (UnitArchiver), checked before making a unit capturable where it was not.
// In a hand-built battle (handBuilt), a capture keeps the unit the battle
// names. Returns the number of monsters changed.
func ApplyCaptureRules(record *packets.MissionRecord, rules *CaptureRules, capturable func(unit uint32) bool, handBuilt bool) int {
	// The tutorial walks a list of units it knows (MissionArchiver::applyCaptureFloor).
	if record.ID == 1 || record.ID == 2 || (len(rules.Units) == 0 && len(rules.Missions) == 0) {
		return 0
	}
	mission := uint32(record.ID)
	changed := 0
	for s := range record.Stages {
		stage := &record.Stages[s]
		for m := range stage.BattleMonsters {
			monster := &stage.BattleMonsters[m]
			// A rule that enables the unit the monster is DRAWN as wins over what it gives
			// today: a boss's base form (applyBossDrops, #82) or an archive capture of
			// another form would hide it. A hand-built battle says itself as which form a
			// capture joins ("Joins as"): it keeps it.
			chosen := handBuilt && monster.UnitDropID != 0 && monster.UnitDropChance != 0
			if !chosen && monster.UnitID != 0 && monster.UnitID != monster.UnitDropID {
				drawn := rules.Find(mission, uint32(monster.UnitID))
				if drawn != nil && drawn.Enabled != nil && *drawn.Enabled && capturable(uint32(monster.UnitID)) {
					monster.UnitDropID = monster.UnitID
					monster.UnitDropLevel = max(monster.UnitDropLevel, 1)
					monster.UnitDropChance = packets.U32Int(KDefaultCaptureRate)
					if drawn.Rate != nil {
						monster.UnitDropChance = packets.U32Int(*drawn.Rate)
					}
					changed++
					continue
				}
			}
			unit := uint32(monster.UnitID)
			if monster.UnitDropID != 0 {
				unit = uint32(monster.UnitDropID)
			}
			var rule *CaptureRule
			if unit != 0 {
				rule = rules.Find(mission, unit)
			}
			if rule == nil {
				continue
			}
			captured := monster.UnitDropID != 0 && monster.UnitDropChance != 0
			if rule.Enabled != nil && !*rule.Enabled {
				if monster.UnitDropChance != 0 {
					monster.UnitDropChance = 0
					changed++
				}
				continue
			}
			// A rate alone only changes an existing capture; "enabled" adds one.
			enabled := rule.Enabled != nil && *rule.Enabled
			if !captured && (!enabled || !capturable(unit)) {
				continue
			}
			chance := KDefaultCaptureRate
			if captured {
				chance = uint32(monster.UnitDropChance)
			}
			if rule.Rate != nil {
				chance = *rule.Rate
			}
			if captured && uint32(monster.UnitDropChance) == chance {
				continue
			}
			monster.UnitDropID = packets.U32Int(unit)
			monster.UnitDropLevel = max(monster.UnitDropLevel, 1)
			monster.UnitDropChance = packets.U32Int(chance)
			changed++
		}
	}
	return changed
}

// ApplyFirstClearCaptures makes certain the captures that the mission guarantees until the
// player's first clear (X39). MissionStart calls it after ApplyCaptureRules, for a player who
// has not cleared the mission yet. The unit an enemy gives today comes before the one it is
// drawn as. Returns the number of enemies whose capture is guaranteed.
func ApplyFirstClearCaptures(record *packets.MissionRecord, rules *CaptureRules, capturable func(unit uint32) bool) int {
	mission := uint32(record.ID)
	if len(rules.Missions[mission]) == 0 {
		return 0
	}
	sure := 0
	for s := range record.Stages {
		stage := &record.Stages[s]
		for m := range stage.BattleMonsters {
			monster := &stage.BattleMonsters[m]
			for _, unit := range [2]uint32{uint32(monster.UnitDropID), uint32(monster.UnitID)} {
				if unit == 0 || !rules.FirstClear(mission, unit) || !capturable(unit) {
					continue
				}
				monster.UnitDropID = packets.U32Int(unit)
				monster.UnitDropLevel = max(monster.UnitDropLevel, 1)
				monster.UnitDropChance = 100
				sure++
				break
			}
		}
	}
	return sure
}

// sortedKeys returns the keys of a map in order (walk of std::map / std::set).
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
