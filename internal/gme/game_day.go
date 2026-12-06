package gme

// Port of gme/common/GameDay.hpp and GameDay.cpp: the game day and the saved shifts
// of the daily clocks.
//
// Intended deviation E44 (server time, 2026-11-21): the game day starts at midnight in the
// server's time zone (TZ, UTC by default; LocalZone), daylight saving time included. The C++
// server started it at a fixed 08:00 UTC, i.e. midnight at UTC−8: TZ=Etc/GMT+8 gives its days.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"bfserver/internal/db"
)

// KSecondsPerDay is kSecondsPerDay (a calendar day with no clock change).
const KSecondsPerDay int64 = 86400

// kMaxZoneOffset is the largest offset of a time zone from UTC (UTC+14, UTC−12: 14 h at most).
const kMaxZoneOffset int64 = 14 * 3600

// UnixNow is unixNow(), the Unix seconds of the system clock.
func UnixNow() int64 { return systemSeconds() }

// FloorDiv is floorDiv(value, divisor), division rounded down.
//
// ISO C++: -value overflows for math.MinInt64 (undefined behaviour in C++, modular
// value here).
func FloorDiv(value, divisor int64) int64 {
	if value >= 0 {
		return value / divisor
	}
	return -((-value + divisor - 1) / divisor)
}

// GameDayAt is gameDayAt(unixSeconds), the game day of an instant: the number (days
// since 1970-01-01) of its calendar date in the server's time zone. Day N runs from the
// local midnight that opens this date to the next midnight (GameDayStart).
//
// Intended deviation E44: the C++ server returns FloorDiv(unixSeconds − 8 h, 86400), the same
// value with TZ=Etc/GMT+8.
func GameDayAt(unixSeconds int64) int64 {
	_, off := time.Unix(unixSeconds, 0).In(LocalZone()).Zone()
	return FloorDiv(unixSeconds+int64(off), KSecondsPerDay)
}

// GameDayStart returns the first instant of game day day, midnight in the server's time zone.
// When that midnight does not exist (switch to daylight saving time at midnight), the day
// starts at the clock change; when it exists twice, at the first one.
//
// Intended deviation E44: the C++ server returns day*86400 + 08:00 UTC, the same value with
// TZ=Etc/GMT+8.
func GameDayStart(day int64) int64 {
	date := time.Unix(day*KSecondsPerDay, 0).UTC()
	start := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, LocalZone()).Unix()
	if GameDayAt(start) == day && GameDayAt(start-1) < day {
		return start
	}
	// Clock change around midnight: the first instant whose day reaches day.
	// Local midnight falls less than 14 h from day*86400 (UTC); GameDayAt increases with
	// the instant.
	lo, hi := day*KSecondsPerDay-kMaxZoneOffset-1, day*KSecondsPerDay+kMaxZoneOffset
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if GameDayAt(mid) >= day {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi
}

// NextGameDayStart returns the start of the game day after that of the instant (the next
// daily rollover).
func NextGameDayStart(unixSeconds int64) int64 { return GameDayStart(GameDayAt(unixSeconds) + 1) }

// GameDayDate returns the game day of a calendar date (year, month, day), normalised as
// time.Date does.
func GameDayDate(year int, month time.Month, day int) int64 {
	return FloorDiv(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix(), KSecondsPerDay)
}

// GameTime returns the instant in the server's time zone (the game's wall clock: date of the
// game day, Colosseum month…). The C++ server took time.Unix(t − 8 h).UTC().
func GameTime(unixSeconds int64) time.Time { return time.Unix(unixSeconds, 0).In(LocalZone()) }

// UtcDayAt is utcDayAt(unixSeconds), the old day at midnight UTC.
func UtcDayAt(unixSeconds int64) int64 { return FloorDiv(unixSeconds, KSecondsPerDay) }

// GameDayShiftAt is gameDayShiftAt(unixSeconds), the offset between the UTC day and the
// game day (1 before 08:00 UTC, 0 from 08:00 with TZ=Etc/GMT+8; 0 with TZ=UTC; −1 from
// local midnight to UTC midnight in a time zone east of UTC).
func GameDayShiftAt(unixSeconds int64) int64 {
	return UtcDayAt(unixSeconds) - GameDayAt(unixSeconds)
}

// DayClock is enum class DayClock, the daily features whose day is stored.
type DayClock int

const (
	DayClockDailyTasks DayClock = iota // DayClock::DailyTasks (DailyTask.cpp)
	DayClockDailySpin                  // DayClock::DailySpin (DailySpin.cpp)
	DayClockGifts                      // DayClock::Gifts : giftToday()
)

// kClocks are the clocks, in the order of GameDay.cpp.
var kClocks = [...]DayClock{DayClockDailyTasks, DayClockDailySpin, DayClockGifts}

// DayClockKey is dayClockKey(clock), the server_state row that holds the shift.
func DayClockKey(clock DayClock) string {
	switch clock {
	case DayClockDailyTasks:
		return "daily_task_day_shift"
	case DayClockDailySpin:
		return "daily_spin_day_shift"
	case DayClockGifts:
		return "gift_day_shift"
	}
	return ""
}

// kUnloaded is the value of a clock before LoadDayShifts (a real shift is 0 or 1).
const kUnloaded = math.MinInt64

var (
	gShifts         = [len(kClocks)]atomic.Int64{}
	gWarnedUnloaded atomic.Bool
)

func init() {
	for i := range gShifts {
		gShifts[i].Store(kUnloaded)
	}
}

// LoadDayShifts is loadDayShifts(db): reads the saved shift of each clock.
// To be called once at startup, after Migrate and before serving.
//
// A missing row or a failed read returns an error (the C++ server throws and does not
// start: "refusing to start"). ISO C++: an unreadable value
// (std::invalid_argument from as<int64_t>, which is not a DrogonDbException) comes out
// as is, without the log line.
func LoadDayShifts(ctx context.Context, database db.Database) (err error) {
	for _, clock := range kClocks {
		var why string
		rows, qerr := database.Exec(ctx, "SELECT value FROM server_state WHERE name = $1;", DayClockKey(clock))
		var dbErr *db.Error
		switch {
		case qerr == nil && !rows.Empty():
			shift, cerr := readInt64(rows.At(0), "value")
			if cerr == nil {
				gShifts[clock].Store(shift)
				Logger().Info(fmt.Sprintf("GameDay: %s = %d", DayClockKey(clock), shift))
				continue
			}
			// RangeError is a DrogonDbException (caught); std::invalid_argument
			// from as<int64_t> is not.
			if !errors.As(cerr, &dbErr) {
				return cerr
			}
			why = dbErr.Msg
		case qerr == nil:
			why = "no row in server_state"
		case errors.As(qerr, &dbErr):
			why = dbErr.Msg
		default:
			return qerr
		}
		Logger().Error("GameDay: cannot read " + DayClockKey(clock) + " (" + why + "); refusing to start")
		return &gameDayError{"GameDay: cannot read " + DayClockKey(clock) + ": " + why}
	}
	return nil
}

// gameDayError is the std::runtime_error of loadDayShifts.
type gameDayError struct{ what string }

func (e *gameDayError) Error() string { return e.what }

// readInt64 is row[col].as<int64_t>(), with the conversion panic turned into an error.
func readInt64(row db.Row, col string) (v int64, err error) {
	defer db.Recover(&err)
	return row.Int64(col), nil
}

// DayShift is dayShift(clock), the saved shift (0 or 1); 0, with an error in the log
// the first time, before LoadDayShifts.
func DayShift(clock DayClock) int64 {
	shift := gShifts[clock].Load()
	if shift != kUnloaded {
		return shift
	}
	if !gWarnedUnloaded.Swap(true) {
		Logger().Error("GameDay: a day was asked for before loadDayShifts ran; using shift 0")
	}
	return 0
}

// DayOf is dayOf(clock, unixSeconds), the day of a clock at an instant.
func DayOf(clock DayClock, unixSeconds int64) int64 {
	return GameDayAt(unixSeconds) + DayShift(clock)
}

// CurrentDay is currentDay(clock), the day of a clock now.
func CurrentDay(clock DayClock) int64 { return DayOf(clock, UnixNow()) }

// DayKey is dayKey(day), the day number as "YYYY-MM-DD" (the calendar date it numbers).
//
// ISO C++: snprintf("%04d-%02u-%02u"); a negative year is written "-005", as here.
// libstdc++ converts days in 32 bits (Neri's algorithm): beyond ±2^31
// days, the dates differ; the server produces none.
func DayKey(day int64) string {
	t := time.Unix(day*KSecondsPerDay, 0).UTC()
	return fmt.Sprintf("%04d-%02d-%02d", t.Year(), int(t.Month()), t.Day())
}

// UtcDateToday is utcDateToday(), today's date (archive dates, not daily
// limits).
//
// Intended deviation E44: the date in the server's time zone; the C++ server took the UTC date.
func UtcDateToday() string { return DayKey(GameDayAt(UnixNow())) }
