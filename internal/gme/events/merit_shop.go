package events

// Port of gme/common/MeritShop.hpp (namespace gme::merit_shop): EVOLUTION MATERIALS
// RESTOCK EVERY WEEK (ticket #75). The purchase limit of the Merit shop (limit_count,
// S8rdp9zk) is a total per player; for offers that pay an evolution material, it counts
// per WEEK (Monday at midnight, server time zone), and user_achievement_trades.period
// keeps a row's week. The other offers keep period 0 and their lifetime limit.

import (
	"fmt"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// MeritShopEvolutionUnitKind is merit_shop::kEvolutionUnitKind, the UnitMst.kind of
// evolution materials (Nymph, Spirit, Idol, Totem, Pot, Bulb, Mecha God, Mimics).
const MeritShopEvolutionUnitKind int32 = 2

// MeritShopEvolutionItemType is merit_shop::kEvolutionItemType, the ItemMst.item_type of
// MST_EVOITEM (Legend Stone, elemental shards, Elementum Tome).
const MeritShopEvolutionItemType int32 = 4

// MeritShopRainbowCrystalUnitID is merit_shop::kRainbowCrystalUnitId, added by hand
// (2026-10-21).
const MeritShopRainbowCrystalUnitID int32 = 750006

// MeritShop holds the functions of the namespace gme::merit_shop.
var MeritShop meritShopNS

type meritShopNS struct{}

var weeklyOfferIDsMemo cacheMemo[*util.SortedSet[int32]]

// WeekAt is merit_shop::weekAt(unixSeconds), the shop week of an instant: the game
// week (Monday at midnight, server time zone).
//
// Intended deviation E44: the C++ counts from Monday 1970-01-05 08:00 UTC
// (kWeekStartSeconds), the same week with TZ=Etc/GMT+8.
func (meritShopNS) WeekAt(unixSeconds int64) int64 { return gme.GameWeekAt(unixSeconds) }

// SecondsToNextWeek is merit_shop::secondsToNextWeek(unixSeconds), the seconds until
// the next Monday at midnight (server time zone), 1..604800 (one hour more or less in
// the week of a clock change).
func (meritShopNS) SecondsToNextWeek(unixSeconds int64) int64 {
	return gme.GameWeekStart(MeritShop.WeekAt(unixSeconds)+1) - unixSeconds
}

// WeeklyOfferIDs is merit_shop::weeklyOfferIds(), the offers that restock every week,
// computed once from the cache. Do not modify.
func (meritShopNS) WeeklyOfferIDs() *util.SortedSet[int32] {
	return weeklyOfferIDsMemo.get(func(c *cache.ServerCache) *util.SortedSet[int32] {
		evoUnits, evoItems := map[int32]bool{}, map[int32]bool{}
		for _, unit := range c.UnitMst() {
			if int32(unit.Kind) == MeritShopEvolutionUnitKind || int32(unit.ID) == MeritShopRainbowCrystalUnitID {
				evoUnits[int32(unit.ID)] = true
			}
		}
		for _, item := range c.ItemMst() {
			if int32(item.ItemType) == MeritShopEvolutionItemType {
				evoItems[int32(item.ID)] = true
			}
		}

		weekly := &util.SortedSet[int32]{}
		for _, offer := range c.AchievementTradeMst() {
			typ, target, ok := scanTypeTarget(offer.RewardInfo)
			if !ok {
				continue
			}
			var evo bool
			if typ == 9 {
				// Intended deviation E51: a dungeon key offer restocks every week, as in
				// the original shop (its rows were weekly). The C++ data has none.
				evo = true
			} else if typ == 6 {
				evo = evoUnits[target]
			} else {
				evo = (typ == 4 || typ == 5 || typ == 7) && evoItems[target]
			}
			if evo {
				weekly.Insert(int32(offer.ID))
			}
		}
		logInfo(fmt.Sprintf("Merit Shop: %d evolution offer(s) restock weekly", weekly.Len()))
		return weekly
	})
}

// scanTypeTarget is std::sscanf(text, "%d:%d", &type, &target) == 2.
func scanTypeTarget(text string) (int32, int32, bool) {
	typ, n := scanfInt(text)
	if n == 0 {
		return 0, 0, false
	}
	rest := text[n:]
	if rest == "" || rest[0] != ':' {
		return 0, 0, false
	}
	target, m := scanfInt(rest[1:])
	if m == 0 {
		return 0, 0, false
	}
	return typ, target, true
}

// scanfInt is a glibc %d conversion (whitespace skipped, sign, digits; bounded strtol,
// then (int)). n is the number of bytes read, 0 with no digit.
func scanfInt(s string) (int32, int) {
	i := 0
	for i < len(s) && util.IsSpace(s[i]) {
		i++
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	start := i
	for i < len(s) && util.IsDigit(s[i]) {
		i++
	}
	if i == start {
		return 0, 0
	}
	v, err := util.Stol(s[:i])
	if err != nil {
		// Overflow: strtol returns LONG_MIN or LONG_MAX.
		if start > 0 && s[start-1] == '-' {
			v = -1 << 63
		} else {
			v = 1<<63 - 1
		}
	}
	return int32(v), i
}

// RestocksWeekly is merit_shop::restocksWeekly(offer).
func (meritShopNS) RestocksWeekly(offer *packets.AchievementTradeMst) bool {
	return MeritShop.WeeklyOfferIDs().Contains(int32(offer.ID))
}

// PeriodOf is merit_shop::periodOf(offer, unixSeconds), the period a purchase of the
// offer made at that instant counts in.
func (meritShopNS) PeriodOf(offer *packets.AchievementTradeMst, unixSeconds int64) int64 {
	if MeritShop.RestocksWeekly(offer) {
		return MeritShop.WeekAt(unixSeconds)
	}
	return 0
}
