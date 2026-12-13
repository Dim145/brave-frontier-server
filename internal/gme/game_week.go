package gme

// Port of gme/common/GameWeek.hpp: the game week, from Monday to the next Monday, at
// midnight in the server's time zone (restock of the Merit shop).
//
// Intended deviation E44 (server time): the C++ server counted weeks from Monday
// 1970-01-05 08:00 UTC, in steps of 604,800 s; TZ=Etc/GMT+8 gives its weeks. A
// week that contains a clock change lasts one hour more or less.

import (
	"math"
	"time"

	"bfserver/internal/util"
)

// KGameWeekSeconds is kGameWeekSeconds, seven days with no clock change.
const KGameWeekSeconds int64 = 7 * KSecondsPerDay

// kFirstMonday is the game day of Monday 1970-01-05, which opens week 0.
const kFirstMonday int64 = 4

// GameWeekAt is gameWeekAt(unixSeconds), the whole weeks since Monday
// 1970-01-05 (midnight in the server's time zone).
func GameWeekAt(unixSeconds int64) int64 {
	return FloorDiv(GameDayAt(unixSeconds)-kFirstMonday, 7)
}

// GameWeekStart is gameWeekStart(week), the instant a week starts (its Monday at
// midnight, server's time zone).
func GameWeekStart(week int64) int64 {
	return GameDayStart(kFirstMonday + 7*week)
}

// GameWeekTerm returns a week as "Nov 02 - Nov 08 (CET)" (strftime %b %d of the "C" locale),
// in the server's time zone, followed by its abbreviation at the start of the week: the
// Frontier Hunter lobby's period, and the period text of its Vortex tile (E56).
//
// Intended deviation E44: the C++ server writes the dates in UTC and "(UTC)".
func GameWeekTerm(week int64) string {
	format := func(when int64) string { return GameTime(when).Format("Jan 02") }
	start := GameWeekStart(week)
	abbr, _ := ZoneAbbrev(start)
	return format(start) + " - " + format(GameWeekStart(week+1)-1) + " (" + abbr + ")"
}

// GameWeekOfDate is gameWeekOfDate(date), the week that starts on Monday "YYYY-MM-DD"
// (at midnight, server's time zone); false if the date is not valid or not a Monday.
//
// ISO C++: sscanf("%d-%u-%u") (leading whitespace skipped, sign accepted, trailing text
// ignored), then std::chrono::year{int} keeps a short, month{} and day{} an unsigned
// char: 2026-257-03 is therefore 3 January 2026.
func GameWeekOfDate(date string) (int64, bool) {
	y, m, d, ok := scanDate(date)
	if !ok {
		return 0, false
	}
	year, month, day := int16(y), uint8(m), uint8(d)
	if year == math.MinInt16 || month < 1 || month > 12 || day < 1 {
		return 0, false
	}
	t := time.Date(int(year), time.Month(month), int(day), 0, 0, 0, 0, time.UTC)
	// year_month_day::ok(): the day exists in this month.
	if t.Day() != int(day) || t.Month() != time.Month(month) {
		return 0, false
	}
	if t.Weekday() != time.Monday {
		return 0, false
	}
	return FloorDiv(FloorDiv(t.Unix(), KSecondsPerDay)-kFirstMonday, 7), true
}

// scanDate is glibc's sscanf(date, "%d-%u-%u", &y, &m, &d) == 3.
func scanDate(s string) (y int32, m, d uint32, ok bool) {
	i := 0
	u, neg, over, n := scanfDigits(s[i:])
	if n == 0 {
		return 0, 0, 0, false
	}
	// %d: strtol (bounded to LONG_MIN/LONG_MAX), then (int).
	var long int64
	switch {
	case !neg && (over || u > math.MaxInt64):
		long = math.MaxInt64
	case neg && (over || u > 1<<63):
		long = math.MinInt64
	case neg:
		long = -int64(u)
	default:
		long = int64(u)
	}
	y = int32(long)
	i += n
	if i >= len(s) || s[i] != '-' {
		return 0, 0, 0, false
	}
	i++
	if m, n = scanfUnsigned(s[i:]); n == 0 {
		return 0, 0, 0, false
	}
	i += n
	if i >= len(s) || s[i] != '-' {
		return 0, 0, 0, false
	}
	i++
	if d, n = scanfUnsigned(s[i:]); n == 0 {
		return 0, 0, 0, false
	}
	return y, m, d, true
}

// scanfUnsigned is a %u conversion: strtoul (ULONG_MAX on overflow, "-" negated
// modulo 2^64), then (unsigned int).
func scanfUnsigned(s string) (uint32, int) {
	u, neg, over, n := scanfDigits(s)
	if n == 0 {
		return 0, 0
	}
	switch {
	case over:
		u = math.MaxUint64 // ULONG_MAX, whatever the sign
	case neg:
		u = -u
	}
	return uint32(u), n
}

// scanfDigits: whitespace skipped, sign, decimal digits (over: beyond 2^64-1). n
// is the number of bytes read, 0 with no digit.
func scanfDigits(s string) (u uint64, neg, over bool, n int) {
	i := 0
	for i < len(s) && util.IsSpace(s[i]) {
		i++
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	for i < len(s) && util.IsDigit(s[i]) {
		dd := uint64(s[i] - '0')
		if !over && u > (math.MaxUint64-dd)/10 {
			over = true
		} else if !over {
			u = u*10 + dd
		}
		i++
	}
	if i == start {
		return 0, false, false, 0
	}
	return u, neg, over, i
}
