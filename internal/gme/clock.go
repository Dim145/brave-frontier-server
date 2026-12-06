package gme

// C++ time sources, centralised here so that tests can replace them.
//
//   - SystemClock: std::chrono::system_clock::now() and std::time(nullptr). The C++
//     always takes Unix seconds (UTC): duration_cast<seconds>,
//     system_clock::to_time_t, time(). Only GameClock (freeze from the debug
//     console) and the functions below read them.
//   - LocalZone: the server's time zone, the one of std::localtime, localtime_r and
//     mktime. Identical to the C++: touchLoginStreak counts days at LOCAL midnight and
//     getClearedMissions formats the victory date in LOCAL time.
//
// Intended deviation E44 (server time, 2026-11-21): the server's time zone comes from the
// TZ variable, UTC if it is empty or absent (cmd/bfserver sets time.Local at
// startup, without reading /etc/localtime). The game day and game week (GameDayAt,
// GameWeekAt), the other day counts and the dates sent to the client follow it.

import (
	"time"

	"bfserver/internal/util"
)

var (
	// SystemClock is system_clock::now(). Tests can replace it.
	SystemClock = time.Now
	// LocalZone is the server's time zone (time.Local, set from TZ). Tests can replace
	// it.
	LocalZone = func() *time.Location { return time.Local }
)

// CppZone is the time zone that reproduces the C++ days (game day at 08:00 UTC, week on
// Monday 08:00 UTC), i.e. TZ=Etc/GMT+8: fixed UTC−8, abbreviated "-08". The tests taken from
// the C++ run in it.
var CppZone = time.FixedZone("-08", -8*3600)

// systemSeconds is duration_cast<seconds>(system_clock::now().time_since_epoch())
// .count(), also std::time(nullptr) and system_clock::to_time_t(now).
//
// Identical to the C++: duration_cast truncates toward zero; time.Unix rounds down. The
// two differ only before 1970.
func systemSeconds() int64 { return SystemClock().Unix() }

// localTime is *std::localtime(&t), the instant t (Unix seconds) in local time.
func localTime(t int64) time.Time { return time.Unix(t, 0).In(LocalZone()) }

// localMidnight is mktime(&tm) of a local tm reset to 00:00:00 (tm_isdst = -1).
//
// Identical to the C++: when midnight does not exist (clock change at midnight), mktime and
// time.Date both normalise to the next or previous valid time with no common
// guarantee; no current time zone is affected.
func localMidnight(t time.Time) int64 {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Unix()
}

// formatTm is std::strftime(buf, …, "%Y-%m-%d %H:%M:%S", &tm) on an already computed tm.
// %Y writes the year without padding beyond four digits, like Go's "2006".
func formatTm(t time.Time) string { return t.Format("2006-01-02 15:04:05") }

// ZoneAbbrev returns the abbreviation of the server's time zone at instant t ("CET", "CEST",
// "UTC", "-08") and its offset east of UTC, in seconds (util.ZoneAbbrev: 1 to 15
// characters among A-Z a-z 0-9 + -, otherwise "UTC+hhmm").
func ZoneAbbrev(t int64) (string, int) { return util.ZoneAbbrev(time.Unix(t, 0).In(LocalZone())) }

// OffsetLabel returns "UTC", "UTC+0530", "UTC-08" for an offset in seconds.
func OffsetLabel(off int) string { return util.OffsetLabel(off) }

// ZoneName returns the name of the server's time zone ("Europe/Paris", "UTC"), for logs
// and pages.
func ZoneName() string { return LocalZone().String() }
