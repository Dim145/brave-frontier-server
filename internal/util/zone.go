package util

// The abbreviation of a time zone for the client and the pages (server time, intended deviation
// E44; a private study § 2).

import (
	"strconv"
	"time"
)

// ZoneAbbrev: the abbreviation of t's time zone ("CET", "CEST", "UTC", "-08") and its offset
// east of UTC, in seconds. The abbreviation keeps only 1 to 15 characters among A-Z a-z 0-9 + -
// (contract of getServerTimeZone.php); otherwise "UTC+hhmm".
func ZoneAbbrev(t time.Time) (string, int) {
	name, off := t.Zone()
	if validZoneAbbrev(name) {
		return name, off
	}
	return OffsetLabel(off), off
}

// OffsetLabel: "UTC", "UTC+0530", "UTC-08" for an offset in seconds.
func OffsetLabel(off int) string {
	if off == 0 {
		return "UTC"
	}
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	label := "UTC" + sign + pad2(off/3600)
	if m := off % 3600 / 60; m != 0 {
		label += pad2(m)
	}
	return label
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// validZoneAbbrev: 1 to 15 characters among A-Z a-z 0-9 + -.
func validZoneAbbrev(s string) bool {
	if len(s) == 0 || len(s) > 15 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '-') {
			return false
		}
	}
	return true
}
