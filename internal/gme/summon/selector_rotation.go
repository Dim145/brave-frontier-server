package summon

// Port of gme/common/SelectorRotation.hpp and SelectorRotation.cpp: the 6★ selector of the
// week. Ten 6★ units to choose from each week, THE SAME FOR EVERYONE. No stored state: the
// rotation is a pure function of the week number. All the 6★ units of the archive are put in
// ONE fixed order (a single shuffle, fixed seed), and each week takes the next ten, wrapping
// around: a unit comes back exactly every ceil(n/10) weeks.

import (
	"context"
	"slices"
	"sync"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// KWeeklySelectorSize is kWeeklySelectorSize, units offered each week.
const KWeeklySelectorSize int32 = 10

// KWeeklySelectorRarity is kWeeklySelectorRarity, the rarity the rotation draws from.
const KWeeklySelectorRarity int32 = 6

// KWeeklySelectorID is kWeeklySelectorId, the selector this rotation drives (its row of
// unit_selector_gacha_ticket_mst.json carries a placeholder pool, rewritten in every response
// by ApplyWeeklySelector).
const KWeeklySelectorID int32 = 17

// KWeeklySelectorGate is kWeeklySelectorGate, the gate this selector opens.
const KWeeklySelectorGate int32 = 19000

// KStarterSelectorLevel is kStarterSelectorLevel, the player level at which a new account
// receives its first selector.
const KStarterSelectorLevel int32 = 50

// gSelectorPool is g_pool, every unit the rotation can offer, sorted.
var gSelectorPool []int32

// rotationOrderState is the local static of rotationOrder(), computed on the first call.
var rotationOrderState struct {
	sync.Mutex
	built bool
	order []int32
}

// rotationOrder is rotationOrder(), the fixed order the rotation walks forever: g_pool
// shuffled once by std::shuffle with std::mt19937(0x6BF5EC7).
//
// Faithful port: a local static, computed on the first call then never redone (the C++
// server does not reload the pool after startup).
func rotationOrder() []int32 {
	rotationOrderState.Lock()
	defer rotationOrderState.Unlock()
	if !rotationOrderState.built {
		shuffled := slices.Clone(gSelectorPool)
		util.Shuffle(shuffled, util.NewMT19937(0x6BF5EC7))
		rotationOrderState.order = shuffled
		rotationOrderState.built = true
	}
	return rotationOrderState.order
}

// LoadSelectorRotation is loadSelectorRotation(); it indexes the 6★ pool once, after the
// unit archive is set up.
func LoadSelectorRotation() {
	gSelectorPool = gSelectorPool[:0:0]
	for id, unit := range archive.UnitArchiverInstance().All() {
		if int32(uint32(unit.Rarity)) == KWeeklySelectorRarity {
			gSelectorPool = append(gSelectorPool, int32(id))
		}
	}
	// Sorted: the iteration order of a std::unordered_map is not reproducible, and the
	// shuffle indexes this vector.
	slices.Sort(gSelectorPool)

	weeks := 0
	if len(gSelectorPool) > 0 {
		weeks = (len(gSelectorPool) + int(KWeeklySelectorSize) - 1) / int(KWeeklySelectorSize)
	}
	logger().Info("SelectorRotation: " + itoa(len(gSelectorPool)) + " " + itoa(KWeeklySelectorRarity) +
		"-star unit(s) in the pool, " + itoa(weeks) + " week(s) to cycle")
}

// SelectorPoolSize is selectorPoolSize(), the number of units in the rotation (0 before
// LoadSelectorRotation).
func SelectorPoolSize() int { return len(gSelectorPool) }

// SelectorWeekIndex is selectorWeekIndex(now), the whole weeks since the rotation epoch, a
// FRIDAY at midnight (1970-01-01 was a Thursday: +6 moves the boundary to Friday 00:00). Week
// w runs from game days 7w−6 to 7w. The C++ default (std::time(nullptr)) is passed
// explicitly.
//
// Faithful port: integer divisions truncated toward zero, as in C++.
// Intended deviation E44: midnight in the server's time zone (game day); the C++ server
// counts UTC days (now / 86400).
func SelectorWeekIndex(now int64) int64 {
	days := gme.GameDayAt(now)
	return (days + 6) / 7
}

// WeeklySelectorPool is weeklySelectorPool(week), the ten units of a week, identical for
// everyone; empty without a pool.
func WeeklySelectorPool(week int64) []int32 {
	var out []int32
	if len(gSelectorPool) == 0 {
		return out
	}
	order := rotationOrder()
	n := int64(len(order))
	// Ten at a time in the fixed order, wrapping around.
	start := (week * int64(KWeeklySelectorSize)) % n
	for i := int64(0); i < int64(KWeeklySelectorSize); i++ {
		out = append(out, order[(start+i)%n])
	}
	return out
}

// WeeklySelectorPoolNow is weeklySelectorPool(), this week's ten (std::time(nullptr)).
func WeeklySelectorPoolNow() []int32 {
	return WeeklySelectorPool(SelectorWeekIndex(gme.UnixNow()))
}

// ApplyWeeklySelector is applyWeeklySelector(catalogue); it points the rotating selector at
// the week's ten before the catalogue is sent (UserInfo and the summon screen). catalogue
// must be a copy of the cache's.
func ApplyWeeklySelector(catalogue []packets.UnitSelectorGachaMst) {
	pool := WeeklySelectorPoolNow()
	if len(pool) == 0 {
		return
	}
	for i := range catalogue {
		if int32(catalogue[i].SelectorID) != KWeeklySelectorID {
			continue
		}
		catalogue[i].UnitPool = packets.I32CommaList(slices.Clone(pool))
		return
	}
}

// GrantStarterSelectorIfDue is grantStarterSelectorIfDue(database, identity); it gives an
// account that reached level 50 its first selector, through the Presents box, only once
// (user_info.starter_selector_granted). True if this call gave it.
func GrantStarterSelectorIfDue(ctx context.Context, database db.Database, identity gme.UserIdentity) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT level, starter_selector_granted FROM user_info WHERE id = $1;",
		identity.UserID)
	if err != nil {
		return false, err
	}
	if rows.Empty() {
		return false, nil
	}

	if rows.At(0).Int32("starter_selector_granted") != 0 {
		return false, nil
	}
	if rows.At(0).Int32("level") < KStarterSelectorLevel {
		return false, nil
	}

	// Marked first, and THE CLAIM IS THIS UPDATE: only the request whose UPDATE turns 0
	// into 1 pays (concurrent copies, ticket #166).
	marked, err := database.Exec(ctx,
		"UPDATE user_info SET starter_selector_granted = 1"+
			" WHERE id = $1 AND starter_selector_granted = 0;",
		identity.UserID)
	if err != nil {
		return false, err
	}
	if marked.AffectedRows() == 0 {
		return false, nil
	}

	if err := gme.AddUserPresent(ctx, database, identity, 8005,
		itoa(KWeeklySelectorID), 1, 0,
		"This ticket can be used to select from a weekly refreshing"+
			" (Friday at 0:00 Server Time) list of 10 heroes", 0); err != nil {
		return false, err
	}

	logger().Info("SelectorRotation: granted the first selector to " + identity.UserID +
		" at level " + itoa(KStarterSelectorLevel))
	return true, nil
}
