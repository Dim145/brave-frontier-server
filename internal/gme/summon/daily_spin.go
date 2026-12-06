package summon

// Port of gme/common/DailySpin.hpp and DailySpin.cpp: the daily spin (Rewards >
// task_dailyloginspin, and the home screen that opens it automatically). Prize table:
// archive_root/daily_login.json; state: user_daily_spin. The spin day turns at 08:00 UTC
// (DayClockDailySpin).

import (
	"context"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// DailySpinState is struct DailySpinState, a player's spin state.
//
// ⚠ SpinsUsed is not just a displayed counter: below 1, the HOME SCREEN opens the spin
// automatically (DailyLoginRewardsUserInfo::isDailyLoginAvailable).
type DailySpinState struct {
	// SpinDay is spinDay, the cycle day the NEXT spin draws from, starting at 1.
	SpinDay int32
	// SpinsUsed is spinsUsed, spins already taken TODAY (35JXN4Ay).
	SpinsUsed int32
	// LastSpinUtcDay is lastSpinUtcDay, the spin day SpinsUsed refers to
	// (user_daily_spin.last_spin_utc_day: day of DayClockDailySpin).
	LastSpinUtcDay int64
	// Today is today, the spin day of this request, read once by LoadDailySpin. Not stored.
	Today int64
	// LastRewardID is lastRewardId, the space of the last spin, returned in XIvaD6Jp.
	LastRewardID int32
}

// NewDailySpinState is DailySpinState{}, the C++ defaults (spinDay = 1).
func NewDailySpinState() DailySpinState { return DailySpinState{SpinDay: 1} }

// KDailySpinLimit is kDailySpinLimit, spins per day. Raising it does not offer more usable
// spins (the client rejects the "ad" spin): it stays at one.
const KDailySpinLimit int32 = 1

// KDailySpinSpaces is kDailySpinSpaces, the spaces of the wheel (six, fixed by the image).
const KDailySpinSpaces int32 = 6

// KDailySpinGemGroup is kDailySpinGemGroup, the group whose six spaces are Gems, shown on
// guaranteed Gem days.
const KDailySpinGemGroup int32 = 32

// Display bounds, those of CampaignReceipt (handbook §10).
const (
	kMaxZelKarma int64 = 99_999_999
	kMaxGems     int64 = 9_999
	kMaxTickets  int64 = 99
)

// gDays is g_days, the table loaded at startup.
var gDays []packets.DailySpinDay

// rowForGroup is rowForGroup(group), the row of a GROUP, unbounded; nil if missing.
func rowForGroup(group int32) *packets.DailySpinDay {
	for i := range gDays {
		if int32(uint32(gDays[i].Day)) == group {
			return &gDays[i]
		}
	}
	return nil
}

// rowForDay is rowForDay(day), the row of a spin day, bounded to the terminal day; the last
// row if the day has none of its own, nil without a table.
func rowForDay(day int32) *packets.DailySpinDay {
	if len(gDays) == 0 {
		return nil
	}
	if row := rowForGroup(DailySpinTableDay(day)); row != nil {
		return row
	}
	return &gDays[len(gDays)-1]
}

// DailySpinTerminalDay is dailySpinTerminalDay(), the last written day, the one repeated
// afterwards; 0 without a table. ⚠ NOT the number of rows: the table has 32 groups but 29
// DAYS (29 to 31 identical, 32 the all-Gem wheel).
func DailySpinTerminalDay() int32 {
	const kLastDay int32 = 29
	rows := int32(len(gDays))
	if rows < kLastDay {
		return rows
	}
	return kLastDay
}

// DailySpinTableDay is dailySpinTableDay(day), the row a stored day (which grows without end)
// plays: BOUNDED to the terminal day, not wrapped around.
func DailySpinTableDay(day int32) int32 {
	last := DailySpinTerminalDay()
	if last <= 0 || day <= 0 {
		return day
	}
	if day < last {
		return day
	}
	return last
}

// DailySpinWheel is struct DailySpinWheel, the two ids that decide which wheel the client
// DRAWS.
type DailySpinWheel struct {
	// ID is id (XIvaD6Jp), the last prize won; must exist in the client's table.
	ID int32
	// NextRewardID is nextRewardId (outas79f), the anchor of the group to draw now.
	NextRewardID int32
}

// GetDailySpinWheel is dailySpinWheel(state), the wheel to show a player who has not spun yet
// in this session (renamed: the type DailySpinWheel already has that name). A guaranteed Gem
// day shows the all-Gem group; an id outside the table (0 from a new save) is replaced by the
// anchor.
func GetDailySpinWheel(state DailySpinState) DailySpinWheel {
	today := rowForDay(state.SpinDay)
	guaranteed := today != nil && today.GuaranteedGemOnFirstSpin && state.SpinsUsed == 0 &&
		rowForGroup(KDailySpinGemGroup) != nil

	var wheel DailySpinWheel
	if guaranteed {
		wheel.NextRewardID = DailySpinAnchorForGroup(KDailySpinGemGroup)
	} else {
		wheel.NextRewardID = DailySpinAnchor(state.SpinDay)
	}

	rows := int32(len(gDays)) * KDailySpinSpaces
	if state.LastRewardID >= 1 && state.LastRewardID <= rows {
		wheel.ID = state.LastRewardID
	} else {
		wheel.ID = wheel.NextRewardID
	}
	return wheel
}

// DailySpinGemLabel is struct DailySpinGemLabel, the label "N day(s) more to guaranteed Gem!"
// in its two halves.
type DailySpinGemLabel struct {
	// Counter is counter (u8iD6ka7); empty shows nothing.
	Counter string
	// Message is message (ZC0msu2L); empty shows nothing.
	Message string
}

// GetDailySpinGemLabel is dailySpinGemLabel(day), the label of the next guaranteed Gem, read
// from the table; empty when none remains (renamed: the type DailySpinGemLabel already has
// that name).
func GetDailySpinGemLabel(day int32) DailySpinGemLabel {
	last := DailySpinTerminalDay()
	if last <= 0 || day <= 0 {
		return DailySpinGemLabel{}
	}
	// After the terminal row the player no longer advances.
	for ahead := max(day, 1); ahead <= last; ahead++ {
		if row := rowForDay(ahead); row != nil && row.GuaranteedGemOnFirstSpin {
			return DailySpinGemLabel{Counter: itoa(ahead - day), Message: " day(s) more to guaranteed Gem!"}
		}
	}
	return DailySpinGemLabel{}
}

// DailySpinAnchor is dailySpinAnchor(day), the first prize id of the day (the anchor by which
// the client groups the wheel). The day is mapped to its row here; ids start at 1.
func DailySpinAnchor(day int32) int32 {
	return (DailySpinTableDay(day)-1)*KDailySpinSpaces + 1
}

// DailySpinAnchorForGroup is dailySpinAnchorForGroup(group), the same computation by GROUP,
// unbounded (group 32 is after the last day).
func DailySpinAnchorForGroup(group int32) int32 {
	return (group-1)*KDailySpinSpaces + 1
}

// formatPercent is (total / 100.0) written by a std::ostream (precision 6, %g).
func formatPercent(v float64) string {
	return strconv.FormatFloat(v, 'g', 6, 64)
}

// LoadDailySpinArchive is loadDailySpinArchive(archiveRoot); it loads the prize table
// archive_root/daily_login.json, once at startup.
func LoadDailySpinArchive(archiveRoot string) {
	if archiveRoot == "" {
		logger().Warn("DailySpin: archive_root is empty, reward table not loaded")
		return
	}

	days, err := util.LoadJSONSlice[packets.DailySpinDay](util.JoinRoot(archiveRoot, "daily_login.json"))
	if err != nil {
		logger().Error("DailySpin: failed to load daily_login.json: " + err.Error())
		return
	}
	gDays = days

	// The last row is TERMINAL: the player climbs to the last written day and stays
	// there.
	logger().Info("DailySpin: loaded " + itoa(len(gDays)) +
		" reward group(s) from " + archiveRoot + "/daily_login.json" +
		"; day " + itoa(DailySpinTerminalDay()) + " is terminal and repeats from then on")

	// The six rates of a group must add up to 100 %, otherwise the draw is skewed.
	for _, day := range gDays {
		var total uint32
		for _, space := range day.Spaces {
			total += uint32(space.RateX100)
		}
		if total != 10000 {
			logger().Warn("DailySpin: day " + utoa(uint32(day.Day)) + "'s rates sum to " +
				formatPercent(float64(total)/100.0) + "%, not 100 — the draw will be skewed")
		}
	}

	// Every row up to the terminal one must be present and in order.
	for i := range gDays {
		if int32(uint32(gDays[i].Day)) != int32(i)+1 {
			logger().Warn("DailySpin: row " + itoa(i) + " is day " + utoa(uint32(gDays[i].Day)) +
				", expected " + itoa(i+1) +
				" — the table must be a dense 1..N run or days resolve wrongly")
			break
		}
	}
}

// AwardDailySpin is awardDailySpin(database, identity, state, granted); it draws the space
// where the wheel stops (weighted by rate_x100), pays it and records its id in
// state.LastRewardID. On guaranteed Gem days, the first spin pays from the all-Gem group.
// Returns a description of the prize, for the log.
func AwardDailySpin(ctx context.Context, database db.Database, identity gme.UserIdentity,
	state *DailySpinState, granted *gme.GrantedRewards) (string, error) {
	row := rowForDay(state.SpinDay)
	if row == nil {
		logger().Warn("DailySpin: no reward table loaded, nothing awarded")
		return "nothing (reward table not loaded)", nil
	}

	// Days 7/14/21/28: the guaranteed Gem on the first spin, drawn from the ALL-GEM GROUP so
	// that the wheel shown and the prize paid describe the same thing.
	guaranteed := row.GuaranteedGemOnFirstSpin && state.SpinsUsed == 0
	drawFrom := row
	fromGemGroup := false
	if guaranteed {
		if gems := rowForGroup(KDailySpinGemGroup); gems != nil {
			drawFrom = gems
			fromGemGroup = true
		} else {
			logger().Warn("DailySpin: group " + itoa(KDailySpinGemGroup) +
				" is missing, paying day " + itoa(state.SpinDay) + "'s own row")
		}
	}

	// ⚠ THE DRAW IS WEIGHTED (rates in hundredths of a percent, six adding up to 10000);
	// uniform only if all the rates of a group are zero.
	var space uint32
	{
		var total uint32
		for _, candidate := range drawFrom.Spaces {
			total += uint32(candidate.RateX100)
		}
		if total == 0 {
			// Faithful port: size() - 1 as uint32_t (0xFFFFFFFF for a group without spaces).
			space = util.RandomUInt(0, uint32(len(drawFrom.Spaces))-1)
		} else {
			roll := util.RandomUInt(0, total-1)
			for i := range drawFrom.Spaces {
				space = uint32(i)
				if roll < uint32(drawFrom.Spaces[i].RateX100) {
					break
				}
				roll -= uint32(drawFrom.Spaces[i].RateX100)
			}
		}
	}
	row = drawFrom

	// XIvaD6Jp picks the prize: id = (group - 1) * 6 + space + 1.
	if fromGemGroup {
		state.LastRewardID = DailySpinAnchorForGroup(KDailySpinGemGroup) + int32(space)
	} else {
		state.LastRewardID = DailySpinAnchor(state.SpinDay) + int32(space)
	}

	if uint64(space) >= uint64(len(row.Spaces)) {
		logger().Warn("DailySpin: day " + itoa(state.SpinDay) + " has only " +
			itoa(len(row.Spaces)) + " spaces, nothing awarded")
		return "nothing (malformed reward row)", nil
	}

	prize := &row.Spaces[space]
	label := prize.Name + " x" + utoa(uint32(prize.Count)) +
		" (day " + itoa(state.SpinDay) + ", space " + utoa(space) + ")"

	if !prize.Available {
		logger().Warn("DailySpin: " + label + " has no id in our MST tables — displayed but NOT awarded")
		return label + " — not awarded, absent from our MSTs", nil
	}

	switch prize.Kind {
	case "item":
		if _, err := gme.AddUserItem(ctx, database, identity, uint32(prize.ID), uint32(prize.Count)); err != nil {
			return "", err
		}
		granted.Items = true
	case "unit":
		unitMst := theCache().UnitMst()
		found := -1
		for i := range unitMst {
			if uint32(int32(unitMst[i].ID)) == uint32(prize.ID) {
				found = i
				break
			}
		}
		if found < 0 {
			logger().Warn("DailySpin: unit " + utoa(uint32(prize.ID)) + " not in unit_mst — skipped")
			return label + " — not awarded, unit missing from unit_mst", nil
		}
		for i := uint32(0); i < uint32(prize.Count); i++ {
			userUnitID, err := gme.AddUserUnitMst(ctx, database, identity, &unitMst[found])
			if err != nil {
				return "", err
			}
			granted.UserUnitIDs = append(granted.UserUnitIDs, userUnitID)
		}
	default:
		// The currencies are columns of user_info, each bounded to its display width
		// (beyond it, the client shows zero).
		var column string
		var limit int64
		switch prize.Kind {
		case "gem":
			column, limit = "gems", kMaxGems
		case "karma":
			column, limit = "karma", kMaxZelKarma
		case "zel":
			column, limit = "zel", kMaxZelKarma
		case "ticket":
			column, limit = "summon_tickets", kMaxTickets
		default:
			logger().Warn("DailySpin: unknown reward kind '" + prize.Kind + "' — skipped")
			return label + " — not awarded, unknown kind", nil
		}
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET "+column+" = MAX("+column+", MIN("+column+" + $1, $2)) WHERE id = $3;",
			int64(uint32(prize.Count)), limit, identity.UserID); err != nil {
			return "", err
		}
	}
	return label, nil
}

// LoadDailySpin is loadDailySpin(database, identity), the player's spin state, reset (without
// a write) if the spin day has moved on; the row is created on the first read. A row dated a
// LATER day than today keeps its spins taken.
func LoadDailySpin(ctx context.Context, database db.Database, identity gme.UserIdentity) (DailySpinState, error) {
	state := NewDailySpinState()
	state.Today = gme.CurrentDay(gme.DayClockDailySpin)

	read, err := db.DatabaseInterface.Read(ctx, database, "user_daily_spin",
		db.Data("spin_day"),
		db.Data("spins_used"),
		db.Data("last_spin_utc_day"),
		db.Data("last_reward_id"),
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return state, err
	}
	rows := read.Data

	if rows.Empty() {
		// First visit: spins_used stays 0, which makes the home screen offer the spin.
		if _, err := db.DatabaseInterface.Insert(ctx, database, "user_daily_spin",
			db.Data("user_id", identity.UserID),
			db.Data("spin_day", "1"),
			db.Data("spins_used", "0"),
			db.Data("last_spin_utc_day", itoa(state.Today)),
			db.Data("last_reward_id", "0")); err != nil {
			return state, err
		}
		state.LastSpinUtcDay = state.Today
		return state, nil
	}

	row := rows.Front()
	state.SpinDay = row.Int32("spin_day")
	state.SpinsUsed = row.Int32("spins_used")
	state.LastSpinUtcDay = row.Int64("last_spin_utc_day")
	state.LastRewardID = row.Int32("last_reward_id")

	// Reset without a write, AND ONLY FORWARD.
	if state.LastSpinUtcDay < state.Today {
		state.SpinsUsed = 0
	}
	return state, nil
}

// ConsumeDailySpin is consumeDailySpin(database, identity, state); it takes a spin and saves
// it; nothing when the day's spins are taken. The cycle advances once the day's spins are
// used up. LoadDailySpin, AwardDailySpin and ConsumeDailySpin must share ONE transaction
// (ticket #166). True if a spin was taken.
func ConsumeDailySpin(ctx context.Context, database db.Database, identity gme.UserIdentity, state *DailySpinState) (bool, error) {
	if state.SpinsUsed >= KDailySpinLimit {
		return false, nil
	}

	state.SpinsUsed++
	// The day read by LoadDailySpin, never earlier than the row's.
	state.LastSpinUtcDay = max(state.LastSpinUtcDay, state.Today)

	if state.SpinsUsed >= KDailySpinLimit {
		state.SpinDay++
	}

	if _, err := db.DatabaseInterface.Update(ctx, database, "user_daily_spin",
		db.Data("spin_day", itoa(state.SpinDay)),
		db.Data("spins_used", itoa(state.SpinsUsed)),
		db.Data("last_spin_utc_day", itoa(state.LastSpinUtcDay)),
		db.Data("last_reward_id", itoa(state.LastRewardID)),
		db.Lookup("user_id", identity.UserID)); err != nil {
		return false, err
	}
	return true, nil
}
