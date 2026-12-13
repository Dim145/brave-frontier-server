package summon

// Port of gme/common/SummonRotation.hpp and SummonRotation.cpp: the weekly rotation of the
// summon banners.
//
// The rail is a fixed core of always-open tiles (gacha_category_mst.json) plus a few FEATURED
// slots whose gates change every game week (Monday 08:00 UTC, GameWeek), the same for
// everyone. No stored state: a week's gates are a pure function of its number (the pool, in a
// fixed order, moves forward by a number of slots per week). A pool gate is only open during
// its weeks, whatever static tile names it. Data: archive_root/summon_rotation.json.

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// rotationGate is RotationGate, a pool gate; art: the image of its tile, empty for the
// default one.
type rotationGate struct {
	gate uint32
	art  string
}

func (g *rotationGate) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "gate", Required: true, Read: func(r *forge.GlzReader) { r.Uint32(&g.gate) }},
		{Key: "art", Required: true, Read: func(r *forge.GlzReader) { r.String(&g.art) }},
	}
}

// rotationFile is RotationFile, deploy/archive/summon_rotation.json.
type rotationFile struct {
	about string
	// firstWeek is first_week, "YYYY-MM-DD", a Monday: the week that starts that day at 08:00
	// UTC shows pool[0..slots).
	firstWeek string
	// graceSeconds is grace_seconds, how long after Monday 08:00 the gates of the past week
	// stay pullable.
	graceSeconds int64
	// defaultArt is default_art, the image of a pool gate without its own image.
	defaultArt string
	// afterTile is after_tile: the featured tiles follow this core tile.
	afterTile int32
	// slotTiles is slot_tiles, one tile id per featured slot, fixed for good.
	slotTiles []int32
	// pool: THE ORDER IS THE SCHEDULE.
	pool []rotationGate
}

func (f *rotationFile) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "about", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.about) }},
		{Key: "first_week", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.firstWeek) }},
		{Key: "grace_seconds", Required: true, Read: func(r *forge.GlzReader) { r.Int64(&f.graceSeconds) }},
		{Key: "default_art", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.defaultArt) }},
		{Key: "after_tile", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&f.afterTile) }},
		{Key: "slot_tiles", Required: true, Read: func(r *forge.GlzReader) { r.Int32s(&f.slotTiles) }},
		{Key: "pool", Required: true, Read: func(r *forge.GlzReader) {
			// std::vector<RotationGate> read into an empty vector (RotationFile{}).
			r.Array(func(int) {
				var g rotationGate
				r.Object(g.fields())
				f.pool = append(f.pool, g)
			})
		}},
	}
}

var (
	gRotation  rotationFile
	gFirstWeek int64
	gPoolGates = map[uint32]bool{} // std::unordered_set<uint32_t>
)

// floorMod is floorMod(value, divisor), a remainder that is always positive.
func floorMod(value, divisor int64) int64 {
	return value - gme.FloorDiv(value, divisor)*divisor
}

// artFor is artFor(gate), the gate's own image, otherwise default_art.
func artFor(gate uint32) string {
	for _, entry := range gRotation.pool {
		if entry.gate == gate && entry.art != "" {
			return entry.art
		}
	}
	return gRotation.defaultArt
}

// withoutPoolGates is withoutPoolGates(list), a comma-separated list of gates without those
// of the pool.
//
// Faithful port: a non-numeric piece (from_chars) is kept, even an empty one in the middle of
// the list; the empty piece after a trailing comma is not read.
func withoutPoolGates(list string) string {
	var kept strings.Builder
	for list != "" {
		comma := strings.IndexByte(list, ',')
		id := list
		if comma >= 0 {
			id = list[:comma]
		}
		gate, _, ec := util.FromCharsUint32(id)
		numeric := ec == util.FromCharsOK
		if !numeric || !gPoolGates[gate] {
			if kept.Len() > 0 {
				kept.WriteByte(',')
			}
			kept.WriteString(id)
		}
		if comma < 0 {
			break
		}
		list = list[comma+1:]
	}
	return kept.String()
}

// boundaryText is boundaryText(unixSeconds), "Mon 27 Oct, 00:00 CET" for a week boundary, in
// the server's time zone.
//
// Intended deviation E44: the C++ server writes UTC time and "UTC" ("Mon 27 Oct, 08:00 UTC").
func boundaryText(unixSeconds int64) string {
	days := [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	months := [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun",
		"Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	t := gme.GameTime(unixSeconds)
	abbr, _ := gme.ZoneAbbrev(unixSeconds)
	return fmt.Sprintf("%s %d %s, %02d:%02d %s",
		days[t.Weekday()], t.Day(), months[t.Month()-1], t.Hour(), t.Minute(), abbr)
}

// captionTitle is captionTitle(caption), the title between the first [ ], tags removed.
func captionTitle(caption string) string {
	open := strings.IndexByte(caption, '[')
	if open < 0 {
		return ""
	}
	rel := strings.IndexByte(caption[open:], ']')
	if rel < 0 {
		return ""
	}
	closing := open + rel
	var title strings.Builder
	inTag := false
	for _, c := range []byte(caption[open+1 : closing]) {
		switch {
		case c == '<':
			inTag = true
		case c == '>':
			inTag = false
		case !inTag:
			title.WriteByte(c)
		}
	}
	return title.String()
}

// jsonString is jsonString(text), a JSON string: '"' and '\' escaped, control characters as
// \u00XX, the rest (UTF-8 included) as is.
func jsonString(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, c := range []byte(text) {
		if c == '"' || c == '\\' {
			out.WriteByte('\\')
		}
		if c < 0x20 {
			fmt.Fprintf(&out, "\\u%04x", c)
		} else {
			out.WriteByte(c)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// forgeRotationProblem is forgeRotationProblem(file), why the summon_rotation.json override
// cannot be used; false if it can. The checks of the base loader, made strict: where it would
// log and discard a gate, an override is rejected.
func forgeRotationProblem(file *rotationFile) (string, bool) {
	if _, ok := gme.GameWeekOfDate(file.firstWeek); !ok {
		return "first_week " + file.firstWeek + " is not a YYYY-MM-DD Monday.", true
	}
	if file.graceSeconds < 0 || file.graceSeconds > 86400 {
		return "grace_seconds must be from 0 to 86400.", true
	}
	seen := map[uint32]bool{}
	for _, entry := range file.pool {
		if _, ok := archive.GachaArchiverInstance().Lookup(entry.gate); !ok {
			return "Banner " + utoa(entry.gate) + " is not in gacha.json, so it cannot rotate.", true
		}
		if seen[entry.gate] {
			return "Banner " + utoa(entry.gate) + " is in the pool twice.", true
		}
		seen[entry.gate] = true
	}
	if len(file.slotTiles) == 0 {
		return "slot_tiles must list at least one tile.", true
	}
	if len(file.pool) < len(file.slotTiles) {
		return "The pool has " + itoa(len(file.pool)) + " banners for " + itoa(len(file.slotTiles)) +
			" featured slots; it needs at least one per slot.", true
	}
	staticTiles := map[int32]bool{}
	for _, tile := range theCache().GachaListRsp().GachaCategories {
		staticTiles[int32(tile.ID)] = true
	}
	for _, tile := range file.slotTiles {
		if staticTiles[tile] {
			return "Featured slot tile " + itoa(tile) + " is also a tile in gacha_category_mst; pick another id.", true
		}
	}
	if !staticTiles[file.afterTile] {
		return "after_tile " + itoa(file.afterTile) + " is not a tile in gacha_category_mst.", true
	}
	return "", false
}

// loadForgeRotation is loadForgeRotation(), the rotation of the override when it passes;
// false otherwise (the verdict is recorded in the forge report).
func loadForgeRotation() bool {
	overlay, ok := forge.ReadFileOverlay("summon_rotation.json")
	if !ok {
		return false
	}
	var file rotationFile
	why := ""
	if missing, ok := forge.MissingTopKey(overlay.Bytes,
		[]string{"first_week", "grace_seconds", "default_art", "after_tile", "slot_tiles", "pool"}); ok {
		why = missing
	} else if err := readFields(overlay.Bytes, file.fields()); err != nil {
		why = "The file does not read: " + forge.PlainReadError(err, overlay.Bytes)
	} else if problem, ok := forgeRotationProblem(&file); ok {
		why = problem
	}
	forge.RecordFileOverlay("summon_rotation.json", overlay.Sha256, why == "", why)
	if why != "" {
		return false
	}

	gRotation = file
	gFirstWeek, _ = gme.GameWeekOfDate(gRotation.firstWeek)
	for _, entry := range gRotation.pool {
		gPoolGates[entry.gate] = true
	}
	logger().Info("SummonRotation: " + itoa(len(gRotation.pool)) + " gates over " +
		itoa(len(gRotation.slotTiles)) + " slots, first week " + gRotation.firstWeek + " (overlay)")
	return true
}

// LoadSummonRotation is loadSummonRotation(archiveRoot); it loads
// archive_root/summon_rotation.json (or its forge override). GachaArchiver and the static
// rail of the cache must be ready.
func LoadSummonRotation(archiveRoot string) {
	gRotation = rotationFile{}
	gPoolGates = map[uint32]bool{}
	if loadForgeRotation() {
		return
	}
	var file rotationFile
	if err := loadJSONFields(archiveRoot, "summon_rotation.json", file.fields()); err != nil {
		logger().Error("SummonRotation: failed to load summon_rotation.json, no featured banners: " + err.Error())
		return
	}
	gRotation = file

	firstWeek, ok := gme.GameWeekOfDate(gRotation.firstWeek)
	if !ok {
		logger().Error("SummonRotation: first_week \"" + gRotation.firstWeek +
			"\" is not a YYYY-MM-DD Monday, no featured banners")
		gRotation = rotationFile{}
		return
	}
	gFirstWeek = firstWeek

	// A gate the archive cannot sell would be a tile the client hides and a pull that
	// GachaAction rejects: it leaves the pool, the rest rotates.
	var pool []rotationGate
	for _, entry := range gRotation.pool {
		if _, ok := archive.GachaArchiverInstance().Lookup(entry.gate); !ok {
			logger().Error("SummonRotation: gate " + utoa(entry.gate) + " is not in gacha.json, left out of the rotation")
			continue
		}
		if gPoolGates[entry.gate] {
			logger().Error("SummonRotation: gate " + utoa(entry.gate) + " is in the pool twice, second one left out")
			continue
		}
		gPoolGates[entry.gate] = true
		pool = append(pool, entry)
	}
	gRotation.pool = pool

	if len(gRotation.slotTiles) == 0 || len(gRotation.pool) < len(gRotation.slotTiles) {
		logger().Error("SummonRotation: " + itoa(len(gRotation.pool)) + " gates for " +
			itoa(len(gRotation.slotTiles)) + " slots, no featured banners")
		gRotation = rotationFile{}
		gPoolGates = map[uint32]bool{}
		return
	}

	for _, tile := range theCache().GachaListRsp().GachaCategories {
		if slices.Contains(gRotation.slotTiles, int32(tile.ID)) {
			logger().Error("SummonRotation: slot tile id " + itoa(int32(tile.ID)) +
				" is also a static tile in gacha_category_mst.json")
		}
	}

	logger().Info("SummonRotation: " + itoa(len(gRotation.pool)) + " gates over " +
		itoa(len(gRotation.slotTiles)) + " slots, first week " + gRotation.firstWeek)
}

// SummonRotationActive is summonRotationActive(): the rotation is loaded and has gates to
// feature.
func SummonRotationActive() bool { return len(gRotation.pool) > 0 }

// FeaturedGates is featuredGates(week), the gates featured in a game week, one per slot, in
// slot order; empty without a rotation.
func FeaturedGates(week int64) []uint32 {
	var gates []uint32
	if !SummonRotationActive() {
		return gates
	}
	slots := int64(len(gRotation.slotTiles))
	size := int64(len(gRotation.pool))
	for slot := int64(0); slot < slots; slot++ {
		gates = append(gates, gRotation.pool[floorMod((week-gFirstWeek)*slots+slot, size)].gate)
	}
	return gates
}

// IsRotatingGate is isRotatingGate(gachaId): the gate is in the pool (open only during its
// weeks).
func IsRotatingGate(gachaID uint32) bool { return gPoolGates[gachaID] }

// IsFeaturedNow is isFeaturedNow(gachaId, now): a pool gate can be pulled now: featured this
// week, or the past week and the week rolled over less than the grace period ago.
func IsFeaturedNow(gachaID uint32, now int64) bool {
	week := gme.GameWeekAt(now)
	if slices.Contains(FeaturedGates(week), gachaID) {
		return true
	}
	return now-gme.GameWeekStart(week) < gRotation.graceSeconds && slices.Contains(FeaturedGates(week-1), gachaID)
}

// ApplyWeeklyRail is applyWeeklyRail(categories, now, wholePool = false); it turns the static
// rail into the week's rail, in place: removes the pool gates from the static tiles (emptied
// tiles go), inserts one tile per featured slot right after the after_tile tile, and
// renumbers disp_order from 1 to n. The player's own tiles are added afterwards by the
// caller. wholePool: rail of a Sandbox account, each featured tile then carries a share of
// the rest of the pool.
//
// categories must be a copy (the elements are modified in place).
func ApplyWeeklyRail(categories *[]packets.GachaCategory, now int64, wholePool bool) {
	if !SummonRotationActive() {
		return
	}

	cats := *categories
	for i := range cats {
		cats[i].GachaIDList = withoutPoolGates(cats[i].GachaIDList)
	}
	cats = slices.DeleteFunc(cats, func(tile packets.GachaCategory) bool { return tile.GachaIDList == "" })
	slices.SortStableFunc(cats, func(a, b packets.GachaCategory) int {
		return cmp.Compare(int32(a.DispOrder), int32(b.DispOrder))
	})

	gates := FeaturedGates(gme.GameWeekAt(now))
	lists := make([]string, 0, len(gates))
	for _, gate := range gates {
		lists = append(lists, utoa(gate))
	}
	if wholePool && len(lists) > 0 {
		next := 0
		for _, entry := range gRotation.pool {
			if !slices.Contains(gates, entry.gate) {
				lists[next%len(lists)] += "," + utoa(entry.gate)
				next++
			}
		}
	}
	featured := make([]packets.GachaCategory, 0, len(gates))
	for slot := range gates {
		featured = append(featured, packets.GachaCategory{
			ID:          packets.I32Str(gRotation.slotTiles[slot]),
			Img:         artFor(gates[slot]),
			GachaIDList: lists[slot],
			StartDate:   0,
			EndDate:     kUnixEndOfTime,
		})
	}

	// Right after the core tile, so that the ones before keep their place: the tutorial
	// taps the Rare gate tile (3) at a fixed position on the screen.
	at := slices.IndexFunc(cats, func(tile packets.GachaCategory) bool { return int32(tile.ID) == gRotation.afterTile })
	if at < 0 {
		at = 0
	} else {
		at++
	}
	cats = slices.Insert(cats, at, featured...)

	for i := range cats {
		cats[i].DispOrder = packets.I32Int(int32(i + 1))
	}
	*categories = cats
}

// KFeaturedToken is kFeaturedToken, the marker gate_info.py writes in the text of the pool
// gates.
const KFeaturedToken = "{featured_until}"

// KOpenToken is the marker of a gate that rules.json opens for a while (extension X36).
const KOpenToken = "{open_until}"

// ApplyFeaturedNotes is applyFeaturedNotes(gates, now); it replaces the {featured_until}
// marker in the text of the pool gates with "Featured until Mon 27 Oct, 08:00 UTC", or with
// "Weekly featured banner" outside their week. The elements are modified in place.
// Extension X36: it also replaces {open_until} with "Open until …", the time the windows and
// rotations of rules.json close the gate, or with nothing when they do not close it.
func ApplyFeaturedNotes(gates []packets.GachaInfoMst, now int64) {
	applyOpenNotes(gates, forge.Rules(), now)
	if !SummonRotationActive() {
		return
	}
	week := gme.GameWeekAt(now)
	thisWeek := FeaturedGates(week)
	until := "Featured until " + boundaryText(gme.GameWeekStart(week+1))
	for i := range gates {
		id := uint32(int32(gates[i].ID))
		token := strings.Index(gates[i].CaptionMsg, KFeaturedToken)
		if !IsRotatingGate(id) || token < 0 {
			continue
		}
		note := "Weekly featured banner"
		if slices.Contains(thisWeek, id) {
			note = until
		}
		caption := gates[i].CaptionMsg
		gates[i].CaptionMsg = caption[:token] + note + caption[token+len(KFeaturedToken):]
	}
}

// applyOpenNotes replaces the {open_until} marker (extension X36).
func applyOpenNotes(gates []packets.GachaInfoMst, rules *forge.RulesSnapshot, now int64) {
	for i := range gates {
		caption := gates[i].CaptionMsg
		token := strings.Index(caption, KOpenToken)
		if token < 0 {
			continue
		}
		note := ""
		if ends, ok := rules.GateClosesAt(int32(gates[i].ID), now); ok {
			note = "Open until " + boundaryText(ends)
		}
		gates[i].CaptionMsg = caption[:token] + note + caption[token+len(KOpenToken):]
	}
}

// ---------------------------------------------------------------------------
// Typed views (Go extension, batch W2): what summonRotation.php and summonUnits.php show, as
// structures, for the catalogue of the web interface. The text of both pages is derived from
// them word for word (JSON), byte for byte as before (summon_rotation_ref_test.go): no
// response changes.

// FeaturedGate is a featured gate of the rotation.
type FeaturedGate struct {
	Gate  uint32
	Title string // the title from caption_msg (gacha.json), tags removed; "" without a caption
	Art   string // the image of its tile (pool art, otherwise default_art)
}

// RotationWeek is the rotation of a game week, that of summonRotation.php.
type RotationWeek struct {
	Week     int64
	Starts   int64 // Monday 08:00 UTC
	Ends     int64 // next Monday 08:00 UTC
	Featured []FeaturedGate
	Next     []FeaturedGate // the featured gates of the next week
}

// featuredGateInfo returns the featured gates with their title and image.
func featuredGateInfo(gates []uint32) []FeaturedGate {
	out := make([]FeaturedGate, 0, len(gates))
	for _, gate := range gates {
		title := ""
		if record, ok := archive.GachaArchiverInstance().Lookup(gate); ok && record.CaptionMsg != nil {
			title = captionTitle(*record.CaptionMsg)
		}
		out = append(out, FeaturedGate{Gate: gate, Title: title, Art: artFor(gate)})
	}
	return out
}

// SummonRotationAt returns the rotation of the game week of now and the next one (empty
// without a rotation).
func SummonRotationAt(now int64) RotationWeek {
	week := gme.GameWeekAt(now)
	return RotationWeek{Week: week, Starts: gme.GameWeekStart(week), Ends: gme.GameWeekStart(week + 1),
		Featured: featuredGateInfo(FeaturedGates(week)), Next: featuredGateInfo(FeaturedGates(week + 1))}
}

// JSON returns the text of summonRotation.php.
func (v RotationWeek) JSON() string {
	list := func(gates []FeaturedGate) string {
		out := "["
		for _, g := range gates {
			if len(out) > 1 {
				out += ","
			}
			out += "{\"gate\":" + utoa(g.Gate) + ",\"title\":" + jsonString(g.Title) + ",\"art\":" + jsonString(g.Art) + "}"
		}
		return out + "]"
	}
	return "{\"week\":" + itoa(v.Week) + ",\"starts\":" + itoa(v.Starts) +
		",\"ends\":" + itoa(v.Ends) +
		",\"featured\":" + list(v.Featured) + ",\"next\":" + list(v.Next) + "}"
}

// SummonRotationJSON is summonRotationJson(now), the week's rotation for the Discord bot and
// the site:
// {"week","starts","ends","featured":[{"gate","title","art"}],"next":[...]}.
func SummonRotationJSON(now int64) string { return SummonRotationAt(now).JSON() }

// SummonGate is a gate of summonUnits.php.
type SummonGate struct {
	Gate     uint32
	Title    string // the title from caption_msg
	Gems     uint32 // need_gems, as the page writes it (uint32 of the int32 of gacha_mst)
	Honor    uint32 // need_friend_point, likewise
	Rotating bool   // in the rotation pool
	Featured bool   // featured this week
	Until    int64  // end of the featured week, 0 when not featured
	Next     int64  // next featured week (pool gate not featured), 0 otherwise
}

// GateShare is a unit's chance in a gate, in percent.
type GateShare struct {
	Gate    uint32
	Percent float64 // 100 × the unit's weight ÷ total of the gate's positive weights
}

// SummonableUnit is a summonable unit and the gates that give it.
type SummonableUnit struct {
	ID     uint32
	Name   string // the name from the last pull that names it (gacha.json)
	Rarity int32  // unit_mst (first row of the id), 0 without a row
	In     []GateShare
}

// SummonUnits is the summonUnits.php page, sorted by unit id.
type SummonUnits struct {
	Week  int64
	Gates []SummonGate
	Units []SummonableUnit
}

// SummonUnitsAt returns all the units a player can summon, and where. The gates are those of
// the static rail (without the tutorial one), then those of the pool.
func SummonUnitsAt(now int64) SummonUnits {
	week := gme.GameWeekAt(now)

	// The gates of the static rail in tile order, then those of the pool.
	var gates []uint32
	add := func(gate uint32) {
		if gate != KTutorialGachaID && !slices.Contains(gates, gate) {
			gates = append(gates, gate)
		}
	}
	for _, tile := range theCache().GachaListRsp().GachaCategories {
		list := tile.GachaIDList
		for list != "" {
			comma := strings.IndexByte(list, ',')
			id := list
			if comma >= 0 {
				id = list[:comma]
			}
			if gate, _, ec := util.FromCharsUint32(id); ec == util.FromCharsOK {
				add(gate)
			}
			if comma < 0 {
				break
			}
			list = list[comma+1:]
		}
	}
	for _, entry := range gRotation.pool {
		add(entry.gate)
	}

	// std::unordered_map::emplace: the first row of an id wins.
	rarity := map[int32]int32{}
	for _, unit := range theCache().UnitMst() {
		if _, ok := rarity[int32(unit.ID)]; !ok {
			rarity[int32(unit.ID)] = int32(unit.Rarity)
		}
	}

	type unitEntry struct {
		name string
		in   []GateShare
	}
	units := util.SortedMap[uint32, *unitEntry]{} // std::map<uint32_t, Unit>
	unitOf := func(id uint32) *unitEntry {
		u, ok := units.Get(id)
		if !ok {
			u = &unitEntry{}
			units.Set(id, u)
		}
		return u
	}

	out := SummonUnits{Week: week, Gates: []SummonGate{}, Units: []SummonableUnit{}}
	for _, gate := range gates {
		record, ok := archive.GachaArchiverInstance().Lookup(gate)
		var mst packets.GachaInfoMst
		if !ok || !archive.GachaArchiverInstance().PopulatePacket(&record, &mst) {
			continue
		}

		featured := false
		var next int64
		if IsRotatingGate(gate) {
			featured = slices.Contains(FeaturedGates(week), gate)
			for k := int64(1); k <= int64(len(gRotation.pool)) && next == 0; k++ {
				if slices.Contains(FeaturedGates(week+k), gate) {
					next = gme.GameWeekStart(week + k)
				}
			}
		}
		caption := mst.CaptionMsg
		if record.CaptionMsg != nil {
			caption = *record.CaptionMsg
		}
		var until int64
		if featured {
			until = gme.GameWeekStart(week + 1)
		}
		out.Gates = append(out.Gates, SummonGate{Gate: gate, Title: captionTitle(caption),
			Gems: uint32(mst.Gems), Honor: uint32(mst.FriendPoints), Rotating: IsRotatingGate(gate),
			Featured: featured, Until: until, Next: next})

		// A unit's chance: its weight over the gate's total.
		var total uint64
		weights := util.SortedMap[uint32, uint64]{} // std::map<uint32_t, uint64_t>
		for _, pull := range record.Pool {
			if pull.Weight == 0 {
				continue
			}
			total += uint64(pull.Weight)
			w, _ := weights.Get(uint32(pull.UnitID))
			weights.Set(uint32(pull.UnitID), w+uint64(pull.Weight))
			unitOf(uint32(pull.UnitID)).name = pull.Name
		}
		for unit, weight := range weights.All() {
			u := unitOf(unit)
			u.in = append(u.in, GateShare{gate, 100.0 * float64(weight) / float64(total)})
		}
	}

	for id, unit := range units.All() {
		r, ok := rarity[int32(id)]
		if !ok {
			r = 0
		}
		out.Units = append(out.Units, SummonableUnit{ID: id, Name: unit.name, Rarity: r, In: unit.in})
	}
	return out
}

// JSON returns the text of summonUnits.php (percentages with two decimals, {:.2f}).
func (v SummonUnits) JSON() string {
	gateJSON := "["
	for _, g := range v.Gates {
		if len(gateJSON) > 1 {
			gateJSON += ","
		}
		gateJSON += "{\"gate\":" + utoa(g.Gate) + ",\"title\":" + jsonString(g.Title) +
			",\"gems\":" + utoa(g.Gems) + ",\"honor\":" + utoa(g.Honor) +
			",\"rotating\":" + strconv.FormatBool(g.Rotating) +
			",\"featured\":" + strconv.FormatBool(g.Featured) +
			",\"until\":" + itoa(g.Until) + ",\"next\":" + itoa(g.Next) + "}"
	}
	gateJSON += "]"

	unitJSON := "["
	for _, unit := range v.Units {
		if len(unitJSON) > 1 {
			unitJSON += ","
		}
		unitJSON += "{\"id\":" + utoa(unit.ID) + ",\"name\":" + jsonString(unit.Name) + ",\"rarity\":" + itoa(unit.Rarity) + ",\"in\":["
		for i, share := range unit.In {
			if i > 0 {
				unitJSON += ","
			}
			unitJSON += "[" + utoa(share.Gate) + "," + strconv.FormatFloat(share.Percent, 'f', 2, 64) + "]"
		}
		unitJSON += "]}"
	}
	unitJSON += "]"

	return "{\"week\":" + itoa(v.Week) + ",\"gates\":" + gateJSON + ",\"units\":" + unitJSON + "}"
}

// SummonUnitsJSON is summonUnitsJson(now), all the units a player can summon, and where, for
// the /unit command of the Discord bot:
// {"week","gates":[{"gate","title","gems","honor","rotating","featured","until","next"}],
// "units":[{"id","name","rarity","in":[[gate, percent], ...]}]}. The gates are those of the
// static rail (without the tutorial one), then those of the pool.
func SummonUnitsJSON(now int64) string { return SummonUnitsAt(now).JSON() }

// RotationEntry is a pool gate and the image of its tile ("": default_art).
type RotationEntry struct {
	Gate uint32
	Art  string
}

// RotationConfig is the loaded rotation (summon_rotation.json or its override), read-only,
// for the catalogue and the calendar.
type RotationConfig struct {
	FirstWeek    string // first_week, "YYYY-MM-DD", a Monday
	FirstWeekNum int64  // its game week (GameWeekOfDate)
	GraceSeconds int64
	DefaultArt   string
	AfterTile    int32
	SlotTiles    []int32
	Pool         []RotationEntry // THE ORDER IS THE SCHEDULE
}

// SummonRotation returns a copy of the rotation in service; empty without a rotation (empty
// Pool).
func SummonRotation() RotationConfig {
	if !SummonRotationActive() {
		return RotationConfig{}
	}
	cfg := RotationConfig{FirstWeek: gRotation.firstWeek, FirstWeekNum: gFirstWeek, GraceSeconds: gRotation.graceSeconds,
		DefaultArt: gRotation.defaultArt, AfterTile: gRotation.afterTile, SlotTiles: slices.Clone(gRotation.slotTiles),
		Pool: make([]RotationEntry, 0, len(gRotation.pool))}
	for _, entry := range gRotation.pool {
		cfg.Pool = append(cfg.Pool, RotationEntry{Gate: entry.gate, Art: entry.art})
	}
	return cfg
}

// GateArt returns the image of a pool gate's tile (art, otherwise default_art).
func GateArt(gate uint32) string { return artFor(gate) }

// CaptionTitle returns the title between the first [ ] of a caption, tags removed
// (captionTitle), as summonRotation.php shows it.
func CaptionTitle(caption string) string { return captionTitle(caption) }
