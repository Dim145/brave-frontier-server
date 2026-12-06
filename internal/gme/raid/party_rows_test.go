package raid

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/gme"
)

// Intended deviation (E23): raid squad rows keep six slots (0 to 5) and bounded HP. The
// C++ kept everything: thousands of rows sent back to each member of the run, and HP of
// 1.8e18 that made the camp healing divide by zero.
func TestReadPartyRowsBounds(t *testing.T) {
	var rows []string
	for _, place := range []int{-1, 0, 1, 2, 3, 4, 5, 6, 7, 99} {
		rows = append(rows, `{"edy7fq3L":"`+strconv.Itoa(100+place)+`","XuJL4pc5":"`+strconv.Itoa(place)+
			`","e7DK0FQT":"1844674407370955161","PWXu25cg":"-7"}`)
	}
	party := ReadPartyRows(gme.NewRaidRequest(`{"wc2DiMY1":[` + strings.Join(rows, ",") + `]}`))
	if len(party) != KRaidPartySlots {
		t.Fatalf("%d rows, %d expected", len(party), KRaidPartySlots)
	}
	for i, row := range party {
		if row.DispOrder != int32(i) || row.Hp != math.MaxInt32 || row.Hel != 0 {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
	// Bounded HP no longer overflow the camp healing.
	if got := healUnit(math.MaxInt32, 0, 1); got <= 0 || got > math.MaxInt32 {
		t.Fatalf("heal: %d", got)
	}
}
