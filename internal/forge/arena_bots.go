package forge

// Extension X27 (docs/intended-deviations.md, docs/web/challenges.md): generated Arena bots,
// set by <balance_root>/server/arena_bots.json. The C++ server draws its Arena bots from
// npc_mst (two rows in the image, Seria and Kevin), at the attacker's level, and offers one
// only when no player fits. Without the file nothing changes: nothing is read, nothing is
// logged, and the npc_mst bots stay.
//
//	{"format": 1, "enabled": true, "bot_share_pct": 30, "level_pct": 100, "stats_pct": 100,
//	 "rarity_min": 5, "rarity_max": 8, "style": "balanced", "elements": "mixed",
//	 "names": ["Akras Recruit"]}
//
// The file is read again when it changes (size, date, ETag: looked at by each ArenaMatching
// and ArenaBattleStart, like tuning.json). Strict reading, 16 KiB at most: "format" and
// "enabled" are required, the other fields may be left out (their defaults below), an unknown
// field or a field given twice is rejected. A rejected file keeps the settings taken before
// (none since the startup: the npc_mst bots).

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"bfserver/internal/storage"
)

const (
	kMaxArenaBotsBytes = 16 << 10
	// ArenaBotNamesMax and ArenaBotNameRunes bound the names list.
	ArenaBotNamesMax  = 32
	ArenaBotNameRunes = 20
)

// The styles and the element modes of the generated squads.
const (
	ArenaBotStyleBalanced  = "balanced"  // any unit of the pool
	ArenaBotStyleOffensive = "offensive" // the strongest attackers of the pool
	ArenaBotStyleDefensive = "defensive" // the sturdiest units of the pool (HP + DEF)

	ArenaBotElementsMixed   = "mixed"   // any element
	ArenaBotElementsMono    = "mono"    // the five units share one element
	ArenaBotElementsCounter = "counter" // one element, the one strong against the player's leader
)

// ArenaBots holds the settings of the generated Arena bots.
type ArenaBots struct {
	// Enabled: generated squads replace the npc_mst bots. False: the file changes nothing.
	Enabled bool
	// SharePct: the chance, at each search, to meet a bot even when a player fits (0: a bot
	// only when nobody fits, as the C++ server does).
	SharePct int32
	// LevelPct: the level of the bot's units, in % of the player's level (capped at 100, as
	// the npc_mst bots), then by each unit's max level.
	LevelPct int32
	// StatsPct: HP, ATK, DEF and REC of the bot's units, in % of their stats at that level.
	StatsPct int32
	// RarityMin, RarityMax: the rarities of the pool (8: Omni).
	RarityMin, RarityMax int32
	Style                string
	Elements             string
	// Names: the bots' names; empty: the server's list.
	Names []string
}

// DefaultArenaBots returns the value of each field the file leaves out (Enabled false).
func DefaultArenaBots() ArenaBots {
	return ArenaBots{LevelPct: 100, StatsPct: 100, RarityMin: 5, RarityMax: 8,
		Style: ArenaBotStyleBalanced, Elements: ArenaBotElementsMixed}
}

// ArenaBotsParse is the verdict on an arena_bots.json; Bots nil: rejected (Error).
type ArenaBotsParse struct {
	Bots  *ArenaBots
	Error string
}

// arenaBotsInts lists the whole-number fields with their bounds.
var arenaBotsInts = []struct {
	key    string
	lo, hi int32
	into   func(*ArenaBots) *int32
}{
	{"bot_share_pct", 0, 100, func(b *ArenaBots) *int32 { return &b.SharePct }},
	{"level_pct", 10, 200, func(b *ArenaBots) *int32 { return &b.LevelPct }},
	{"stats_pct", 50, 300, func(b *ArenaBots) *int32 { return &b.StatsPct }},
	{"rarity_min", 1, 8, func(b *ArenaBots) *int32 { return &b.RarityMin }},
	{"rarity_max", 1, 8, func(b *ArenaBots) *int32 { return &b.RarityMax }},
}

// ArenaBotsKeys returns the fields the reader knows, in the order of the written file.
func ArenaBotsKeys() []string {
	keys := []string{"format", "enabled"}
	for _, f := range arenaBotsInts {
		keys = append(keys, f.key)
	}
	return append(keys, "style", "elements", "names")
}

// ParseArenaBots reads an arena_bots.json strictly (see the top of the file).
func ParseArenaBots(text []byte) ArenaBotsParse {
	fail := func(msg string) ArenaBotsParse { return ArenaBotsParse{Error: msg} }
	fields, why := strictObject("arena_bots.json", text, kMaxArenaBotsBytes, ArenaBotsKeys())
	if why != "" {
		return fail(why)
	}
	if raw, ok := fields["format"]; !ok || string(raw) != "1" {
		return fail("format must be 1.")
	}
	bots := DefaultArenaBots()
	raw, ok := fields["enabled"]
	if !ok {
		return fail("enabled is missing: true puts the generated bots in service, false keeps the npc_mst bots.")
	}
	if err := json.Unmarshal(raw, &bots.Enabled); err != nil {
		return fail("enabled must be true or false.")
	}
	for _, f := range arenaBotsInts {
		raw, ok := fields[f.key]
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(string(raw), 10, 32)
		if err != nil || int32(n) < f.lo || int32(n) > f.hi {
			return fail(f.key + " must be a whole number from " + strconv.Itoa(int(f.lo)) + " to " + strconv.Itoa(int(f.hi)) + ".")
		}
		*f.into(&bots) = int32(n)
	}
	if bots.RarityMin > bots.RarityMax {
		return fail("rarity_min must not be above rarity_max.")
	}
	choice := func(key string, into *string, allowed ...string) string {
		raw, ok := fields[key]
		if !ok {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil {
			for _, a := range allowed {
				if s == a {
					*into = s
					return ""
				}
			}
		}
		return key + " must be one of " + strings.Join(allowed, ", ") + "."
	}
	if why := choice("style", &bots.Style, ArenaBotStyleBalanced, ArenaBotStyleOffensive, ArenaBotStyleDefensive); why != "" {
		return fail(why)
	}
	if why := choice("elements", &bots.Elements, ArenaBotElementsMixed, ArenaBotElementsMono, ArenaBotElementsCounter); why != "" {
		return fail(why)
	}
	if raw, ok := fields["names"]; ok {
		var names []string
		if err := json.Unmarshal(raw, &names); err != nil {
			return fail("names must be a list of texts.")
		}
		if len(names) > ArenaBotNamesMax {
			return fail("names holds " + strconv.Itoa(len(names)) + " names; " + strconv.Itoa(ArenaBotNamesMax) + " at most.")
		}
		for i, name := range names {
			if why := ArenaBotNameProblem(name); why != "" {
				return fail("names[" + strconv.Itoa(i) + "]: " + why)
			}
		}
		bots.Names = names
	}
	return ArenaBotsParse{Bots: &bots}
}

// ArenaBotNameProblem returns what is wrong with a bot name ("": nothing): 1 to 20 characters,
// no control character, no space at either end.
func ArenaBotNameProblem(name string) string {
	n := utf8.RuneCountInString(name)
	switch {
	case !utf8.ValidString(name):
		return "the name is not valid UTF-8."
	case n == 0 || n > ArenaBotNameRunes:
		return "a name has 1 to " + strconv.Itoa(ArenaBotNameRunes) + " characters."
	case strings.TrimSpace(name) != name:
		return "a name does not start or end with a space."
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "a name has no control character."
		}
	}
	return ""
}

// Marshal returns the file as the admin writes it: every field, in the order of
// ArenaBotsKeys.
func (b ArenaBots) Marshal() []byte {
	var out bytes.Buffer
	out.WriteString("{\n  \"format\": 1,\n  \"enabled\": ")
	out.WriteString(strconv.FormatBool(b.Enabled))
	for _, f := range arenaBotsInts {
		out.WriteString(",\n  \"" + f.key + "\": " + strconv.Itoa(int(*f.into(&b))))
	}
	out.WriteString(",\n  \"style\": " + strconv.Quote(b.Style))
	out.WriteString(",\n  \"elements\": " + strconv.Quote(b.Elements))
	names, _ := json.Marshal(b.Names)
	if b.Names == nil {
		names = []byte("[]")
	}
	out.WriteString(",\n  \"names\": ")
	out.Write(names)
	out.WriteString("\n}\n")
	return out.Bytes()
}

// ArenaBotsStatus is what the server did with arena_bots.json at its last look.
type ArenaBotsStatus struct {
	Present bool // the file exists
	Applied bool // its settings are in force
	Kept    bool // rejected, the settings taken before stay in force
	Sha256  string
	Error   string
}

var arenaBotsState = struct {
	sync.Mutex
	file   liveFile
	bots   *ArenaBots // nil: no file taken, the npc_mst bots
	status ArenaBotsStatus
}{}

func refreshArenaBots() {
	l := &arenaBotsState
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "arena_bots.json")
	present, changed := l.file.changed(path)
	if !changed {
		return
	}
	if !present {
		if l.status.Present {
			logger().Info("forge: arena_bots.json removed: the Arena keeps the npc_mst bots")
		}
		l.bots, l.status = nil, ArenaBotsStatus{}
		return
	}
	status := ArenaBotsStatus{Present: true}
	b, err := storage.ReadFile(path)
	var p ArenaBotsParse
	if err != nil {
		p.Error = "The file could not be read: " + err.Error()
	} else {
		status.Sha256 = Sha256Hex(b)
		p = ParseArenaBots(b)
	}
	if p.Bots == nil {
		status.Error = p.Error
		status.Kept = l.bots != nil
		kept := " The Arena keeps the npc_mst bots."
		if status.Kept {
			kept = " The settings taken before stay in force."
		}
		logger().Warn("forge: arena_bots.json REJECTED: " + p.Error + kept)
		l.status = status
		return
	}
	status.Applied = true
	l.bots, l.status = p.Bots, status
	v := p.Bots
	logger().Info("forge: arena_bots.json taken: enabled " + strconv.FormatBool(v.Enabled) +
		", bot_share_pct " + strconv.Itoa(int(v.SharePct)) + ", level_pct " + strconv.Itoa(int(v.LevelPct)) +
		", stats_pct " + strconv.Itoa(int(v.StatsPct)) + ", rarity " + strconv.Itoa(int(v.RarityMin)) + "-" +
		strconv.Itoa(int(v.RarityMax)) + ", style " + v.Style + ", elements " + v.Elements +
		", " + strconv.Itoa(len(v.Names)) + " name(s)")
}

// GetArenaBots returns the settings in force, reading the file again if it changed; ok false:
// no file taken (or generated bots disabled), the Arena keeps the npc_mst bots.
func GetArenaBots() (bots ArenaBots, ok bool) {
	arenaBotsState.Lock()
	defer arenaBotsState.Unlock()
	refreshArenaBots()
	if arenaBotsState.bots == nil || !arenaBotsState.bots.Enabled {
		return DefaultArenaBots(), false
	}
	return *arenaBotsState.bots, true
}

// GetArenaBotsStatus returns what the server did with the file at its last look.
func GetArenaBotsStatus() ArenaBotsStatus {
	arenaBotsState.Lock()
	defer arenaBotsState.Unlock()
	refreshArenaBots()
	return arenaBotsState.status
}
