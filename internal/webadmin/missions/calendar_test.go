package missions

// Batch V5: the "Vortex calendar" page (calendar.go), on the oracle data. testNow is Friday
// 2027-01-15: the grid starts on Monday 2027-01-11.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/catalog"
)

func TestVortexCalendar(t *testing.T) {
	e := newEnv(t)
	b := e.viewer()
	checkPage(t, "calendar, no rules", b.get("/missions/vortex/calendar"), 200, "Vortex calendar",
		"No Vortex dungeon in rules.json", "No rotation in rules.json.", "From the week of 11 Jan 2027")

	// Three dungeons of different areas, known to the missions tree.
	var first, second, third catalog.Dungeon
	for _, ms := range e.cat.Missions() {
		d, ok := e.cat.Dungeon(ms.Dungeon)
		if !ok || d.Area == 0 {
			continue
		}
		if _, ok := e.cat.Area(d.Area); !ok {
			continue
		}
		switch {
		case first.ID == 0:
			first = d
		case second.ID == 0 && d.Area != first.Area:
			second = d
		case third.ID == 0 && second.ID != 0 && d.Area != first.Area && d.Area != second.Area:
			third = d
		}
	}
	if third.ID == 0 {
		t.Skip("no three dungeons in the data")
	}
	rules := `{"format": 1,
	  "schedules": [{"id": "winter", "areas": [` + strconv.Itoa(int(first.Area)) + `], "yearly": [{"from": "12-01 00:00", "to": "01-07 00:00"}]}],
	  "rotations": [{"id": "duo", "every": "1w", "anchor": "2027-01-11 00:00", "slots": 1,
	    "pool": [{"label": "First pick", "dungeons": [` + strconv.Itoa(int(second.ID)) + `]}, {"label": "Second pick", "dungeons": [` + strconv.Itoa(int(third.ID)) + `]}]}]}`
	if err := os.MkdirAll(filepath.Join(e.root, "server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "server", "rules.json"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	page := b.get("/missions/vortex/calendar")
	checkPage(t, "calendar", page, 200, "Vortex dungeons (", "<tr class=\"group\">", "Summon gates (0)", "Rotations (1)",
		e.cat.DungeonName(first.ID), e.cat.DungeonName(second.ID), "season", "rotation",
		"opens on <time", ">1 Dec 2027, 00:00", "every 1 week(s), 1 open out of 2", "First pick", "Second pick")
	// The season fills the weeks of December 2027 (week 47 starts on 6 Dec 2027), the
	// rotation every other week from this one.
	if n := strings.Count(page.body, `<td class="full`); n == 0 {
		t.Error("no week open all week")
	}
	if !strings.Contains(page.body, `class="full now"`) {
		t.Error("the rotation's dungeon is not open this week")
	}

	// Navigation: 13 weeks later, and a simulated date.
	checkPage(t, "calendar, later", b.get("/missions/vortex/calendar?from=2027-04-14"), 200, "From the week of 12 Apr 2027")
	checkPage(t, "calendar, simulated", b.get("/missions/vortex/calendar?at=2027-12-02T10:00"), 200, "simulation",
		"From the week of 29 Nov 2027", "open, until <time", ">7 Jan 2028, 00:00")
}
