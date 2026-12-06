package workshop

import (
	"reflect"
	"testing"
)

// TestParseVictoryMonsterSyntax: "monster:<id>:<n>" is the syntax; "monstre:<id>:<n>", which
// drafts saved before 2026-12-06 hold, still reads the same.
func TestParseVictoryMonsterSyntax(t *testing.T) {
	want := []string{"1:p1:0,2:0:3"}
	for _, text := range []string{"boss:1,monster:0:3", "boss:1,monstre:0:3"} {
		got, msg := parseVictory(text, []string{"p1"})
		if !msg.IsZero() || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v %v", text, got, msg)
		}
	}
	if _, msg := parseVictory("monstres:0:3", []string{"p1"}); msg.IsZero() {
		t.Error("an unknown target is accepted")
	}
}
