package catalog

// Rates of a pool being edited and rates text (batch W7, docs/web/gates.md).
//
// PoolRates computes the chances of a proposed pool exactly like those of a gate in service
// (fillPool: the uniform pull of SummonFrom). RatesText regenerates the detail_msg text
// from the weights, as info_text of scripts/gate_info.py writes it for the image's gates:
// the text of gacha.json is frozen and can lie after a weight change, this one is
// recomputed.

import (
	"strconv"
	"strings"

	"bfserver/internal/packets"
)

// PoolRates returns the chances of a pool (gacha.json): Pool, ByRarity and TotalWeight
// filled as for a catalog gate. Zero-weight rows do not count.
func (s *Snapshot) PoolRates(pool []packets.GachaPull) Gate {
	var g Gate
	s.fillPool(&g, GateSource{Record: packets.GachaRecord{Pool: pool}})
	return g
}

// ratesHeader is the header of the rates text (gate_info.py).
const ratesHeader = "<center>[<color=255:255:0>Rates</color>]<br>"

// IsRatesText reports whether the text is a rates text (the one RatesText writes).
func IsRatesText(detail string) bool { return strings.HasPrefix(detail, ratesHeader) }

// pyPct is _pct of gate_info.py, "4.7%"; two decimals below 1 %.
func pyPct(x float64, digits int) string {
	if x < 1 {
		digits = 2
	}
	return strconv.FormatFloat(x, 'f', digits, 64) + "%"
}

// RatesText returns the rates text of detail_msg (info_text of gate_info.py): for each
// rarity, from highest to lowest, its chance, and its number of units (beyond three
// rarities) or the chance of one of its units. False if the pool has no positive weight
// or names a unit missing from unit_mst (the script would fail too).
func (s *Snapshot) RatesText(pool []packets.GachaPull) (string, bool) {
	type group struct {
		rarity int32
		shares []uint32 // weights, in pool order
	}
	var groups []*group
	byRarity := map[int32]*group{}
	var total uint64
	for _, p := range pool {
		if p.Weight == 0 {
			continue
		}
		u, ok := s.Unit(int32(uint32(p.UnitID)))
		if !ok {
			return "", false
		}
		g := byRarity[u.Rarity]
		if g == nil {
			g = &group{rarity: u.Rarity}
			byRarity[u.Rarity] = g
			groups = append(groups, g)
		}
		g.shares = append(g.shares, uint32(p.Weight))
		total += uint64(p.Weight)
	}
	if total == 0 {
		return "", false
	}
	// dict(sorted(groups.items(), reverse=True)): descending rarity.
	for i := 1; i < len(groups); i++ {
		for j := i; j > 0 && groups[j].rarity > groups[j-1].rarity; j-- {
			groups[j], groups[j-1] = groups[j-1], groups[j]
		}
	}
	rates := make([]string, 0, len(groups))
	for _, g := range groups {
		share := make([]float64, len(g.shares))
		sum, lo, hi := 0.0, 0.0, 0.0
		for i, w := range g.shares {
			share[i] = 100.0 * float64(w) / float64(total)
			sum += share[i]
			if i == 0 || share[i] < lo {
				lo = share[i]
			}
			if i == 0 || share[i] > hi {
				hi = share[i]
			}
		}
		each := pyPct(share[0], 2)
		if lo != hi {
			each = pyPct(lo, 2) + "-" + pyPct(hi, 2)
		}
		rate := "<color=255:0:0>" + strconv.Itoa(int(g.rarity)) + "★</color> " + pyPct(sum, 1)
		switch {
		case len(groups) > 3:
			rate += " (" + strconv.Itoa(len(g.shares)) + ")"
		case len(g.shares) == 1:
			rate += ": 1 unit, " + each
		default:
			rate += ": " + strconv.Itoa(len(g.shares)) + " units, " + each + " each"
		}
		rates = append(rates, rate)
	}
	perLine := 1
	if len(rates) > 3 {
		perLine = 2
	}
	var lines []string
	for i := 0; i < len(rates); i += perLine {
		end := min(i+perLine, len(rates))
		lines = append(lines, strings.Join(rates[i:end], "  "))
	}
	return ratesHeader + strings.Join(lines, "<br>") + "<center>", true
}
