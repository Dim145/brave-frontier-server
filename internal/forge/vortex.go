package forge

// Extension X6 (docs/intended-deviations.md, batch W6 of the web interface): the Vortex days can
// be changed through <balance_root>/server/vortex.json. The C++ server has no such file:
// without it, nothing is read, nothing is logged, and the Vortex follows the dungeon banners
// (sp_quest_banner_<jour>) and the configuration (vortex_always_open_dungeons,
// vortex_weekend_opens_all), as before.
//
//	{"format": 1,
//	 "weekend_opens_all": true,
//	 "days": {"100200": ["mon", "wed"], "100210": ["sat", "sun"]},
//	 "always_open": [100300]}
//
//   - days: the days of a dungeon (instead of those of its banner, and instead of
//     "always open" if the configuration names it);
//   - always_open: dungeons open every day, on top of those of the configuration;
//   - weekend_opens_all: the weekend effect, instead of the one of the configuration.
//
// The file is read once, at startup, when the cache builds the Vortex permits
// (cache.buildVortexPermits); a rejected file applies nothing. Strict reading: unknown key
// rejected, 64 KiB at most, each dungeon must be a Vortex dungeon that the server offers and
// that no dungeon key opens.

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/storage"
)

const kMaxVortexBytes = 64 << 10

// VortexDayTokens are the days of a vortex.json, in bit order (bit 0 = Monday).
var VortexDayTokens = [7]string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// VortexDays is what a vortex.json asks for.
type VortexDays struct {
	// Days: dungeon → day mask (bit 0 = Monday … bit 6 = Sunday), never 0.
	Days map[int32]uint8
	// AlwaysOpen: dungeons open every day, in file order.
	AlwaysOpen []int32
	// WeekendOpensAll: nil means the one of the configuration.
	WeekendOpensAll *bool
}

// VortexParse is the verdict on a vortex.json; Days nil: the file is rejected (Error).
type VortexParse struct {
	Days  *VortexDays
	Error string
}

// VortexStatus is what startup did with vortex.json.
type VortexStatus struct {
	Present    bool // the file existed at startup
	Applied    bool
	Sha256     string
	Error      string
	Dungeons   int // dungeons that received their days
	AlwaysOpen int
	Weekend    *bool
}

var vortexState struct {
	sync.Mutex
	status  VortexStatus
	applied *VortexDays
}

// GetVortexStatus returns the outcome of vortex.json at the last startup.
func GetVortexStatus() VortexStatus {
	vortexState.Lock()
	defer vortexState.Unlock()
	return vortexState.status
}

// VortexApplied returns what startup took from vortex.json; nil without a file, or for a
// rejected file.
func VortexApplied() *VortexDays {
	vortexState.Lock()
	defer vortexState.Unlock()
	return vortexState.applied
}

type vortexDayEntry struct {
	key  string
	days []string
}

// vortexDayEntries returns the "days" object in file order, duplicates included.
func vortexDayEntries(raw json.RawMessage) ([]vortexDayEntry, bool) {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var out []vortexDayEntry
	for dec.More() {
		tok, err := dec.Token()
		key, isString := tok.(string)
		if err != nil || !isString {
			return nil, false
		}
		var days []string
		if err := dec.Decode(&days); err != nil || days == nil {
			return nil, false
		}
		out = append(out, vortexDayEntry{key, days})
	}
	return out, true
}

// ParseVortex reads a vortex.json strictly. kind says whether a dungeon is in the Vortex (a
// tile the server offers) and whether it opens with a dungeon key; nil: the dungeons are not
// checked.
func ParseVortex(text []byte, kind func(dungeonID int32) (vortex, keyed bool)) VortexParse {
	fail := func(msg string) VortexParse { return VortexParse{Error: msg} }
	var raw struct {
		Format          *json.Number    `json:"format"`
		WeekendOpensAll *bool           `json:"weekend_opens_all"`
		Days            json.RawMessage `json:"days"`
		AlwaysOpen      []json.Number   `json:"always_open"`
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return fail("vortex.json does not read: " + err.Error() + ".")
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail("vortex.json must be a single JSON object.")
	}
	if raw.Format == nil || raw.Format.String() != "1" {
		return fail("format must be 1.")
	}
	dungeon := func(id int32) string {
		if kind == nil {
			return ""
		}
		vortex, keyed := kind(id)
		name := strconv.Itoa(int(id))
		switch {
		case keyed:
			return "Dungeon " + name + " opens with a dungeon key; its days cannot be set."
		case !vortex:
			return "Dungeon " + name + " is not a Vortex dungeon the server offers."
		}
		return ""
	}
	out := &VortexDays{Days: map[int32]uint8{}, WeekendOpensAll: raw.WeekendOpensAll}
	entries, ok := vortexDayEntries(raw.Days)
	if !ok {
		return fail("days must be an object: {\"<dungeon id>\": [\"mon\", \"wed\"]}.")
	}
	for _, e := range entries {
		id, ok := fromCharsInt32Whole(e.key)
		if !ok || id <= 0 || strconv.Itoa(int(id)) != e.key {
			return fail("days: \"" + e.key + "\" is not a dungeon id.")
		}
		name := strconv.Itoa(int(id))
		if _, dup := out.Days[id]; dup {
			return fail("Dungeon " + name + " is listed twice in days.")
		}
		if len(e.days) == 0 {
			return fail("Dungeon " + name + " has no day; name at least one of mon, tue, wed, thu, fri, sat, sun.")
		}
		var mask uint8
		for _, d := range e.days {
			bit := slices.Index(VortexDayTokens[:], d)
			if bit < 0 {
				return fail("Dungeon " + name + ": \"" + d + "\" is not a day (mon, tue, wed, thu, fri, sat, sun).")
			}
			if mask&(1<<bit) != 0 {
				return fail("Dungeon " + name + " names \"" + d + "\" twice.")
			}
			mask |= 1 << bit
		}
		if why := dungeon(id); why != "" {
			return fail(why)
		}
		out.Days[id] = mask
	}
	for _, n := range raw.AlwaysOpen {
		id, ok := fromCharsInt32Whole(n.String())
		if !ok || id <= 0 {
			return fail("always_open must be a list of dungeon ids.")
		}
		name := strconv.Itoa(int(id))
		if slices.Contains(out.AlwaysOpen, id) {
			return fail("Dungeon " + name + " is listed twice in always_open.")
		}
		if _, both := out.Days[id]; both {
			return fail("Dungeon " + name + " is in both days and always_open.")
		}
		if why := dungeon(id); why != "" {
			return fail(why)
		}
		out.AlwaysOpen = append(out.AlwaysOpen, id)
	}
	return VortexParse{Days: out}
}

// ValidateVortex returns the verdict vortex.json would get at startup on these bytes
// (LoadVortexAtBoot), without reading or recording anything.
func ValidateVortex(b []byte, kind func(dungeonID int32) (vortex, keyed bool)) VortexParse {
	if len(b) > kMaxVortexBytes {
		return VortexParse{Error: "vortex.json is " + strconv.Itoa(len(b)) + " bytes; at most 64 KiB is read."}
	}
	return ParseVortex(b, kind)
}

// LoadVortexAtBoot reads <balance_root>/server/vortex.json, once, at startup, and records the
// outcome. nil without a root, without a file, or for a rejected file: the Vortex then keeps
// its original days. Without a file, nothing is logged.
func LoadVortexAtBoot(kind func(dungeonID int32) (vortex, keyed bool)) *VortexDays {
	var status VortexStatus
	var applied *VortexDays
	defer func() {
		vortexState.Lock()
		vortexState.status, vortexState.applied = status, applied
		vortexState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return nil
	}
	path := filepath.Join(root, "server", "vortex.json")
	if !isRegularFile(path) {
		return nil
	}
	status.Present = true
	b, err := storage.ReadFile(path)
	if err != nil {
		status.Error = "The file could not be read: " + err.Error()
		logger().Warn("forge: vortex.json REJECTED: " + status.Error + "; the Vortex keeps its own days")
		return nil
	}
	status.Sha256 = Sha256Hex(b)
	p := ValidateVortex(b, kind)
	if p.Days == nil {
		status.Error = p.Error
		logger().Warn("forge: vortex.json REJECTED: " + p.Error + " The Vortex keeps its own days")
		return nil
	}
	applied = p.Days
	status.Applied, status.Dungeons, status.AlwaysOpen, status.Weekend = true, len(p.Days.Days), len(p.Days.AlwaysOpen), p.Days.WeekendOpensAll
	msg := "forge: vortex.json taken: " + strconv.Itoa(status.Dungeons) + " dungeon(s) with their own days, " +
		strconv.Itoa(status.AlwaysOpen) + " always open"
	if p.Days.WeekendOpensAll != nil {
		msg += ", weekend_opens_all " + strconv.FormatBool(*p.Days.WeekendOpensAll)
	}
	logger().Info(msg)
	return applied
}

// vortexOverrideHook is the cache hook (cache.ForgeHooks.VortexOverride).
func vortexOverrideHook(kind func(dungeonID int32) (vortex, keyed bool)) *cache.VortexOverride {
	d := LoadVortexAtBoot(kind)
	if d == nil {
		return nil
	}
	return &cache.VortexOverride{Days: d.Days, AlwaysOpen: d.AlwaysOpen, WeekendOpensAll: d.WeekendOpensAll}
}
