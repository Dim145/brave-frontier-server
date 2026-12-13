package forge

import (
	"slices"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// TestParseHunterRotation reads format 2 of frontier_hunter.json (extension X30) strictly.
func TestParseHunterRotation(t *testing.T) {
	p := ParseHunterEvent([]byte(`{"format": 2, "rotation": [60, 61, 62], "weeks": 2, "first_week": 2919}`))
	if p.Error != "" || p.Event != 60 || !slices.Equal(p.Rotation, []int32{60, 61, 62}) || p.Weeks != 2 || p.FirstWeek != 2919 {
		t.Fatalf("rotation: %+v", p)
	}
	if p := ParseHunterEvent([]byte(`{"format": 2, "rotation": [7, 5], "first_week": 0}`)); p.Error != "" || p.Weeks != 1 {
		t.Fatalf("default period: %+v", p)
	}
	ids := make([]string, 53)
	for i := range ids {
		ids[i] = itoaTest(i + 1)
	}
	for _, c := range []struct{ file, want string }{
		{`{"format": 2, "first_week": 1}`, "rotation is missing"},
		{`{"format": 2, "rotation": 60, "first_week": 1}`, "rotation must be a list"},
		{`{"format": 2, "rotation": [60], "first_week": 1}`, "for a single one, use format 1"},
		{`{"format": 2, "rotation": [` + strings.Join(ids, ",") + `], "first_week": 1}`, "rotation holds 2 to 52 events"},
		{`{"format": 2, "rotation": [60, 0], "first_week": 1}`, "rotation must be a list"},
		{`{"format": 2, "rotation": [60, "61"], "first_week": 1}`, "rotation must be a list"},
		{`{"format": 2, "rotation": [60, 61.5], "first_week": 1}`, "rotation must be a list"},
		{`{"format": 2, "rotation": [60, 61, 60], "first_week": 1}`, "event 60 is listed twice"},
		{`{"format": 2, "rotation": [60, 61], "weeks": 0, "first_week": 1}`, "weeks must be a whole number from 1 to 4"},
		{`{"format": 2, "rotation": [60, 61], "weeks": 5, "first_week": 1}`, "weeks must be"},
		{`{"format": 2, "rotation": [60, 61], "weeks": "1", "first_week": 1}`, "weeks must be"},
		{`{"format": 2, "rotation": [60, 61]}`, "first_week is missing"},
		{`{"format": 2, "rotation": [60, 61], "first_week": -1}`, "first_week must be a game week number"},
		{`{"format": 2, "rotation": [60, 61], "first_week": 1.5}`, "first_week must be"},
		{`{"format": 2, "rotation": [60, 61], "first_week": 1, "colour": 1}`, `unknown field "colour"`},
		{`{"format": 2, "rotation": [60, 61], "rotation": [62, 63], "first_week": 1}`, "rotation is given twice"},
	} {
		if p := ParseHunterEvent([]byte(c.file)); p.Event != 0 || !strings.Contains(p.Error, c.want) {
			t.Errorf("%s: %+v, want %q", c.file, p, c.want)
		}
	}
}

// TestValidateHunterRotation checks each event of a rotation against the tables, and keeps the
// rotation the last startup took.
func TestValidateHunterRotation(t *testing.T) {
	src := HunterEventSource{Events: []packets.ChallengeMst{{ID: 60, DungeonID: 900}, {ID: 61, DungeonID: 901}, {ID: 62}}}
	if p := ValidateHunterEvent([]byte(`{"format": 2, "rotation": [61, 60], "first_week": 4}`), src); p.Error != "" || p.Event != 61 {
		t.Fatalf("rotation of known events: %+v", p)
	}
	for _, bad := range []string{"99", "62"} {
		p := ValidateHunterEvent([]byte(`{"format": 2, "rotation": [60, `+bad+`], "first_week": 4}`), src)
		if p.Event != 0 || p.Error != HunterEventRefusal(src, int32(mustAtoi(t, bad))) {
			t.Errorf("rotation with event %s: %+v", bad, p)
		}
	}
}
