package shop

// The periods of an offer and the windows of the per-player limit (docs/web/shop.md
// § 4: window_key). The day and week windows follow the server time zone (TZ; game day and
// game week, intended deviation E44) since 2026-11-21; they used to follow Paris time.
//
// Paris time remains for the date of native bundles (nativeDate: the client reads it back
// with mktime, in the phone's time, assumed to be Paris). It is computed by the European
// Union rule (summer time from the last Sunday of March to the last Sunday of October, at
// 01:00 UTC; UTC+2 in summer, UTC+1 in winter). TestParisRule compares it with Europe/Paris
// from the time zone database.

import (
	"time"

	"bfserver/internal/gme"
)

// lastSunday returns the last Sunday of month m of year y, at 01:00 UTC.
func lastSunday(y int, m time.Month) int64 {
	last := time.Date(y, m+1, 0, 1, 0, 0, 0, time.UTC) // last day of the month
	return last.AddDate(0, 0, -int(last.Weekday())).Unix()
}

// ParisOffset returns the offset of Paris from UTC at instant unix, in seconds.
func ParisOffset(unix int64) int64 {
	y := time.Unix(unix, 0).UTC().Year()
	if unix >= lastSunday(y, time.March) && unix < lastSunday(y, time.October) {
		return 7200
	}
	return 3600
}

// ParisTime returns instant unix in Paris time (the fixed zone of that instant: CET or CEST).
func ParisTime(unix int64) time.Time {
	off := ParisOffset(unix)
	name := "CET"
	if off == 7200 {
		name = "CEST"
	}
	return time.Unix(unix, 0).In(time.FixedZone(name, int(off)))
}

// DayStart returns 00:00 (server time zone) of now's day: the start of the game day.
func DayStart(now int64) int64 { return gme.GameDayStart(gme.GameDayAt(now)) }

// WeekStart returns Monday 00:00 (server time zone) of now's week: the game week.
func WeekStart(now int64) int64 { return gme.GameWeekStart(gme.GameWeekAt(now)) }

// nextDay and nextWeek return the start of the next window.
func nextDay(now int64) int64 { return gme.NextGameDayStart(now) }

func nextWeek(now int64) int64 { return gme.GameWeekStart(gme.GameWeekAt(now) + 1) }

// OpenPeriod returns the period open at now, and true; with "always", Period{} and true.
func (o *OfferInput) OpenPeriod(now int64) (Period, bool) {
	if o.Always {
		return Period{}, true
	}
	for _, p := range o.Periods {
		if p.Contains(now) {
			return p, true
		}
	}
	return Period{}, false
}

// NextPeriod returns the first period that starts after now, and true.
func (o *OfferInput) NextPeriod(now int64) (Period, bool) {
	var best Period
	found := false
	for _, p := range o.Periods {
		if p.Start > now && (!found || p.Start < best.Start) {
			best, found = p, true
		}
	}
	return best, found
}

// WindowKey returns the window of the per-player limit at now: the start of the open period
// ("each period"), of the day or of the week (server time zone), 0 for "never" (and for
// "each period" of an "always" offer).
func (o *OfferInput) WindowKey(now int64) int64 {
	switch o.LimitReset {
	case ResetDaily:
		return DayStart(now)
	case ResetWeekly:
		return WeekStart(now)
	case ResetPeriod, "":
		if p, ok := o.OpenPeriod(now); ok && !o.Always {
			return p.Start
		}
	}
	return 0
}

// RenewsAt returns when the per-player limit renews after now (the start of the next
// window); 0: never.
func (o *OfferInput) RenewsAt(now int64) int64 {
	switch o.LimitReset {
	case ResetDaily:
		return nextDay(now)
	case ResetWeekly:
		return nextWeek(now)
	case ResetPeriod, "":
		if o.Always {
			return 0
		}
		if p, ok := o.NextPeriod(now); ok {
			return p.Start
		}
	}
	return 0
}
