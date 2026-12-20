package news

import (
	"testing"

	"bfserver/internal/web"
)

// The French default texts follow French typography: no breakable space before ":", ";",
// "?", "!", "»" nor after "«" (web.BreakableFrenchSpace).
func TestDefaultTextsFrenchSpacing(t *testing.T) {
	for key, langs := range defaults {
		for i, s := range langs["fr"] {
			if bad := web.BreakableFrenchSpace(s); bad != "" {
				t.Errorf("%s (fr, part %d): breakable space around %q", key, i, bad)
			}
		}
	}
}

// The party setting: the admin's check and the public site split a list the same way, a
// no-break space and a semicolon included.
func TestCheckUnitsSeparators(t *testing.T) {
	for body, ok := range map[string]bool{"10017\u00a020017": true, "10017;20017, 30017": true, "10017 x": false,
		"1 2 3 4 5 6": true, "1 2 3 4 5 6 7": false, "1 1": false, "": true} {
		if got := checkUnits(body).IsZero(); got != ok {
			t.Errorf("checkUnits(%q) valid = %v", body, got)
		}
	}
	if _, msg := CheckText("site.name", "", "A name far too long for the header of a phone, really"); msg.IsZero() {
		t.Error("a server name of 53 characters accepted")
	}
}
