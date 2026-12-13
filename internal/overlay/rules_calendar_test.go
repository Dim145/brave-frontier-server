package overlay

import (
	"strings"
	"testing"
)

// TestRulesFileCalendarAndRotations checks that the forms keep the calendar spans of a
// window (extension X33) and the rotations (X34) when they reload and rewrite rules.json,
// and that the preview names a rotation added.
func TestRulesFileCalendarAndRotations(t *testing.T) {
	text := `{"format":1,
 "schedules":[{"id":"winter","areas":[100],"daily":[{"from":"19:00","to":"21:00"}],
   "monthly":[{"from":1,"to":7},{"nth":-1,"weekday":"sat","days":2}],"yearly":[{"from":"12-01 00:00","to":"01-07 00:00"}]}],
 "rotations":[{"id":"travellers","every":"2w","anchor":"2026-12-14 00:00","slots":2,
   "pool":[{"label":"Six Heroes","areas":[801000]},{"areas":[802000]},{"dungeons":[5],"gates":[3000]}],"message":"Back on {next_opening}."}]}`
	f, err := ParseRulesFile([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	w := f.Schedules[0]
	if len(w.Daily) != 1 || len(w.Monthly) != 2 || *w.Monthly[1].Nth != -1 || w.Monthly[1].Weekday != "sat" || w.Monthly[0].Nth != nil || len(w.Yearly) != 1 {
		t.Fatalf("calendar: %+v", w)
	}
	if len(f.Rotations) != 1 || f.Rotations[0].Every != "2w" || *f.Rotations[0].Slots != 2 || len(f.Rotations[0].Pool) != 3 || f.Rotations[0].Pool[2].Gates[0] != 3000 {
		t.Fatalf("rotations: %+v", f.Rotations)
	}
	if f.Empty() || (&RulesFile{Rotations: f.Rotations}).Empty() {
		t.Error("Empty")
	}
	b, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	g, err := ParseRulesFile(b)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := g.Marshal()
	if string(b) != string(b2) || !strings.Contains(string(b), `"nth": -1`) || strings.Contains(string(b), "null") {
		t.Fatalf("unstable or lossy rewrite:\n%s\n%s", b, b2)
	}
	if _, err := ParseRulesFile([]byte(`{"format":1,"rotations":[{"id":"r","every":"1w","anchor":"x","pool":[{"area":[1]}]}]}`)); err == nil {
		t.Error("unknown key in a pool item accepted")
	}
	joined := strings.Join(inENs(rulesEffects(0, []byte(`{"format":1}`), []byte(text))), "\n")
	if !strings.Contains(joined, `Rotation "travellers" added`) || !strings.Contains(joined, `Window "winter" added`) {
		t.Errorf("effects:\n%s", joined)
	}
}
