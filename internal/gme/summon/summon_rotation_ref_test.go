package summon

// Byte-exact reference (batch W2): summonRotation.php and summonUnits.php as written before
// the typed views, copied word for word. The tests of summon_views_test.go compare their text
// with that of SummonRotationJSON and SummonUnitsJSON, week after week, on the oracle data.

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// refSummonRotationJSON is SummonRotationJSON before batch W2 (word-for-word copy), the
// week's rotation for the Discord bot and the site:
// {"week","starts","ends","featured":[{"gate","title","art"}],"next":[...]}.
func refSummonRotationJSON(now int64) string {
	week := gme.GameWeekAt(now)
	list := func(gates []uint32) string {
		out := "["
		for _, gate := range gates {
			title := ""
			if record, ok := archive.GachaArchiverInstance().Lookup(gate); ok && record.CaptionMsg != nil {
				title = captionTitle(*record.CaptionMsg)
			}
			if len(out) > 1 {
				out += ","
			}
			out += "{\"gate\":" + utoa(gate) + ",\"title\":" + jsonString(title) + ",\"art\":" + jsonString(artFor(gate)) + "}"
		}
		return out + "]"
	}
	return "{\"week\":" + itoa(week) + ",\"starts\":" + itoa(gme.GameWeekStart(week)) +
		",\"ends\":" + itoa(gme.GameWeekStart(week+1)) +
		",\"featured\":" + list(FeaturedGates(week)) + ",\"next\":" + list(FeaturedGates(week+1)) + "}"
}

// refSummonUnitsJSON is SummonUnitsJSON before batch W2 (word-for-word copy), all the units a
// player can summon, and where, for the /unit command of the Discord bot:
// {"week","gates":[{"gate","title","gems","honor","rotating","featured","until","next"}],
// "units":[{"id","name","rarity","in":[[gate, percent], ...]}]}. The gates are those of the
// static rail (without the tutorial one), then those of the pool.
func refSummonUnitsJSON(now int64) string {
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

	type gateShare struct {
		gate    uint32
		percent float64
	}
	type unitEntry struct {
		name string
		in   []gateShare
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

	gateJSON := "["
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
		if len(gateJSON) > 1 {
			gateJSON += ","
		}
		caption := mst.CaptionMsg
		if record.CaptionMsg != nil {
			caption = *record.CaptionMsg
		}
		var until int64
		if featured {
			until = gme.GameWeekStart(week + 1)
		}
		gateJSON += "{\"gate\":" + utoa(gate) + ",\"title\":" + jsonString(captionTitle(caption)) +
			",\"gems\":" + utoa(uint32(mst.Gems)) + ",\"honor\":" + utoa(uint32(mst.FriendPoints)) +
			",\"rotating\":" + strconv.FormatBool(IsRotatingGate(gate)) +
			",\"featured\":" + strconv.FormatBool(featured) +
			",\"until\":" + itoa(until) + ",\"next\":" + itoa(next) + "}"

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
			u.in = append(u.in, gateShare{gate, 100.0 * float64(weight) / float64(total)})
		}
	}
	gateJSON += "]"

	unitJSON := "["
	for id, unit := range units.All() {
		if len(unitJSON) > 1 {
			unitJSON += ","
		}
		r, ok := rarity[int32(id)]
		if !ok {
			r = 0
		}
		unitJSON += "{\"id\":" + utoa(id) + ",\"name\":" + jsonString(unit.name) + ",\"rarity\":" + itoa(r) + ",\"in\":["
		for i, share := range unit.in {
			if i > 0 {
				unitJSON += ","
			}
			unitJSON += "[" + utoa(share.gate) + "," + strconv.FormatFloat(share.percent, 'f', 2, 64) + "]"
		}
		unitJSON += "]}"
	}
	unitJSON += "]"

	return "{\"week\":" + itoa(week) + ",\"gates\":" + gateJSON + ",\"units\":" + unitJSON + "}"
}
