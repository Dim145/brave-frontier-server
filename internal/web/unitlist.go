package web

import (
	"strings"
	"unicode"
)

// The party of the public site's home page (the editable setting home.party): a list of unit
// ids that the admin checks (internal/webadmin/news) and the site reads
// (internal/webpublic), with one rule for both.
const (
	// MaxParty is the most units in the party.
	MaxParty = 6
	// DefaultParty is the party when the setting is missing.
	DefaultParty = "10017 20017 30017 40017 50017 60017"
)

// SplitUnitList returns the items of a unit list: separated by commas, semicolons or any
// Unicode space (a no-break space pasted from a chat or a document included).
func SplitUnitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) })
}

// UnitID parses a unit id of a list: 1 to 9 digits, without a leading zero.
func UnitID(s string) (int32, bool) {
	if s == "" || len(s) > 9 || s[0] == '0' {
		return 0, false
	}
	n := int32(0)
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int32(s[i]-'0')
	}
	return n, true
}
