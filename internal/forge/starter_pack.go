package forge

// Port of forge/StarterPack.hpp and StarterPack.cpp: <balance_root>/server/
// starter.json, what the player finds in their Presents box on finishing the tutorial,
// on top of what CreateUser gives every account.
//
//	{"format": 1, "gems": 5, "zel": 10000, "karma": 0,
//	 "items": [{"id": 20000, "count": 3}], "units": [{"id": 10011}]}
//
// Each key is required and no other is accepted. A file that fails is not used at all:
// the defaults stay in force and forgeStatus.php says why. The file is checked at each
// end of tutorial and at each forgeStatus.php (reread only if it changed).

import (
	"fmt"
	"path/filepath"
	"strconv"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// StarterItem is forge::StarterItem.
type StarterItem struct {
	ID    int32
	Count int32
}

// StarterPack is forge::StarterPack.
type StarterPack struct {
	Gems  int32
	Zel   int32
	Karma int32
	Items []StarterItem
	Units []int32
}

// DefaultStarterPack returns StarterPack{}, what the server gave before an overlay could
// change it (5 gems, 10,000 zel, three 20000 items).
func DefaultStarterPack() StarterPack {
	return StarterPack{Gems: 5, Zel: 10000, Karma: 0, Items: []StarterItem{{ID: 20000, Count: 3}}}
}

const (
	KStarterMaxGems      = 9_999
	KStarterMaxCurrency  = 99_999_999
	KStarterMaxItems     = 10
	KStarterMaxItemCount = 999
	KStarterMaxUnits     = 10
	kMaxStarterBytes     = 64 << 10
)

// starter.json as written. Strict: an unknown or absent key rejects the file.
type rawStarterItem struct{ id, count int64 }

type rawStarter struct {
	format, gems, zel, karma int64
	items                    []rawStarterItem
	units                    []int64
}

// kStarterOpts: unknown key, absent key, text after the value: errors.
var kStarterOpts = packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true}

func (raw *rawStarter) read(r *GlzReader) {
	r.Object([]GlzField{
		{"format", true, func(r *GlzReader) { r.Int64(&raw.format) }},
		{"gems", true, func(r *GlzReader) { r.Int64(&raw.gems) }},
		{"zel", true, func(r *GlzReader) { r.Int64(&raw.zel) }},
		{"karma", true, func(r *GlzReader) { r.Int64(&raw.karma) }},
		{"items", true, func(r *GlzReader) {
			readVector(r, &raw.items, func() rawStarterItem { return rawStarterItem{} },
				func(it *rawStarterItem, r *GlzReader) {
					r.Object([]GlzField{
						{"id", true, func(r *GlzReader) { r.Int64(&it.id) }},
						{"count", true, func(r *GlzReader) { r.Int64(&it.count) }},
					})
				})
		}},
		{"units", true, func(r *GlzReader) {
			readVector(r, &raw.units, func() int64 { return 0 },
				func(id *int64, r *GlzReader) {
					r.Object([]GlzField{{"id", true, func(r *GlzReader) { r.Int64(id) }}})
				})
		}},
	})
}

// withCommas: "99,999,999".
func withCommas(n int64) string {
	s := strconv.FormatInt(n, 10)
	for at := len(s) - 3; at > 0; at -= 3 {
		s = s[:at] + "," + s[at:]
	}
	return s
}

func amountProblem(what string, n, maxValue int64) string {
	if n < 0 || n > maxValue {
		return "The starter " + what + " must be from 0 to " + withCommas(maxValue) + "."
	}
	return ""
}

// StarterParse is forge::StarterParse.
type StarterParse struct {
	Pack  *StarterPack
	Error string // a sentence when Pack is nil
}

// ParseStarter is forge::parseStarter: reads and checks starter.json; unitKnown and
// itemKnown say whether an id is in the game.
func ParseStarter(text string, unitKnown, itemKnown func(int32) bool) StarterParse {
	var out StarterParse
	var raw rawStarter
	r := NewGlzReader([]byte(text), kStarterOpts)
	if err := r.Read(raw.read); err != nil {
		out.Error = "starter.json does not read: " + PlainReadError(err, []byte(text))
		return out
	}
	if raw.format != 1 {
		out.Error = "starter.json must say \"format\": 1."
		return out
	}
	for _, a := range []struct {
		what string
		n    int64
		max  int64
	}{{"gems", raw.gems, KStarterMaxGems}, {"zel", raw.zel, KStarterMaxCurrency}, {"karma", raw.karma, KStarterMaxCurrency}} {
		if why := amountProblem(a.what, a.n, a.max); why != "" {
			out.Error = why
			return out
		}
	}
	if len(raw.items) > KStarterMaxItems {
		out.Error = "The starter pack has " + strconv.Itoa(len(raw.items)) + " item lines; at most " +
			strconv.Itoa(KStarterMaxItems) + "."
		return out
	}
	if len(raw.units) > KStarterMaxUnits {
		out.Error = "The starter pack has " + strconv.Itoa(len(raw.units)) + " units; at most " +
			strconv.Itoa(KStarterMaxUnits) + "."
		return out
	}
	pack := StarterPack{Gems: int32(raw.gems), Zel: int32(raw.zel), Karma: int32(raw.karma)}
	seen := map[int64]bool{}
	for _, it := range raw.items {
		if it.id < 1 || it.id > 2147483647 || !itemKnown(int32(it.id)) {
			out.Error = "Item " + strconv.FormatInt(it.id, 10) + " is not in the game."
			return out
		}
		if seen[it.id] {
			out.Error = "Item " + strconv.FormatInt(it.id, 10) + " is listed twice; give one line a bigger count."
			return out
		}
		seen[it.id] = true
		if it.count < 1 || it.count > KStarterMaxItemCount {
			out.Error = "Item " + strconv.FormatInt(it.id, 10) + " must count from 1 to " +
				strconv.Itoa(KStarterMaxItemCount) + "."
			return out
		}
		pack.Items = append(pack.Items, StarterItem{ID: int32(it.id), Count: int32(it.count)})
	}
	for _, id := range raw.units {
		if id < 1 || id > 2147483647 || !unitKnown(int32(id)) {
			out.Error = "Unit " + strconv.FormatInt(id, 10) + " is not one the game server can give."
			return out
		}
		pack.Units = append(pack.Units, int32(id))
	}
	if pack.Gems == 0 && pack.Zel == 0 && pack.Karma == 0 && len(pack.Items) == 0 && len(pack.Units) == 0 {
		out.Error = "The starter pack gives nothing; the tutorial's last dialog promises gifts."
		return out
	}
	out.Pack = &pack
	return out
}

var starterState = struct {
	sync.Mutex
	looked bool
	seen   *fileKey
	pack   StarterPack
	status StarterStatus
}{pack: DefaultStarterPack()}

// reportStarter is called with the lock held.
func reportStarter() {
	l := &starterState
	s := &l.status
	s.Engine = true
	s.Gems, s.Zel, s.Karma = l.pack.Gems, l.pack.Zel, l.pack.Karma
	s.Items = nil
	for _, it := range l.pack.Items {
		s.Items = append(s.Items, starterStatusItem(it))
	}
	s.Units = append([]int32(nil), l.pack.Units...)
	SetStarterStatus(*s)
}

// unitInGame: a unit gift is claimed through the archive (gme::fromArchivedUnit).
func unitInGame(id int32) bool { return sources.unitArchived(uint32(id)) }

func itemInGame(id int32) bool {
	for _, it := range sources.cache().ItemMst() {
		if int64(int32(it.ID)) == int64(id) {
			return true
		}
	}
	return false
}

// refreshStarter is called with the lock held; checks the file and rereads it if it
// changed.
func refreshStarter() {
	l := &starterState
	root := BalanceRoot()
	var path string
	var key fileKey
	ok := false
	if root != "" {
		path = filepath.Join(root, "server", "starter.json")
		key, ok = statKey(path)
	}
	if l.looked && sameKey(l.seen, key, ok) {
		return
	}
	l.looked = true
	if ok {
		k := key
		l.seen = &k
	} else {
		l.seen = nil
	}
	l.status = StarterStatus{LoadedAt: unixNow()}
	l.pack = DefaultStarterPack()
	if !ok {
		logger().Info("forge: no starter.json; the tutorial gives the server's own starter pack")
		reportStarter()
		return
	}
	l.status.Present = true
	refuse := func(why string) {
		logger().Warn("forge: starter.json REJECTED: " + why + "; the server's own starter pack stays in force")
		l.status.Error = why
		reportStarter()
	}
	if key.size > kMaxStarterBytes {
		refuse("starter.json is " + strconv.FormatInt(key.size, 10) + " bytes; at most 64 KiB is read.")
		return
	}
	b, err := storage.ReadFile(path)
	if err != nil {
		refuse("starter.json cannot be opened.")
		return
	}
	l.status.Sha256 = Sha256Hex(b)
	parsed := ParseStarter(string(b), unitInGame, itemInGame)
	if parsed.Pack == nil {
		refuse(parsed.Error)
		return
	}
	l.pack = *parsed.Pack
	l.status.Applied = true
	logger().Info(fmt.Sprintf("forge: starter.json taken: %d gems, %d zel, %d karma, %d item line(s), %d unit(s)",
		l.pack.Gems, l.pack.Zel, l.pack.Karma, len(l.pack.Items), len(l.pack.Units)))
	reportStarter()
}

// GetStarterPack is forge::starterPack(): the pack in force (rereads the file if it
// changed); keeps forgeStatus.php up to date.
func GetStarterPack() StarterPack {
	starterState.Lock()
	defer starterState.Unlock()
	refreshStarter()
	p := starterState.pack
	p.Items = append([]StarterItem(nil), p.Items...)
	p.Units = append([]int32(nil), p.Units...)
	return p
}

// LoadStarterAtBoot is forge::loadStarterAtBoot: at the end of startup, so that
// forgeStatus.php reports on the file before anyone finishes the tutorial.
func LoadStarterAtBoot() { _ = GetStarterPack() }
