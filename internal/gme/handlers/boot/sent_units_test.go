package boot

import (
	"context"
	"fmt"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// forgetSentUnits empties the memory of the lists sent, before and after a test.
func forgetSentUnits(t *testing.T) {
	t.Helper()
	reset := func() {
		sentUnitLists.mu.Lock()
		sentUnitLists.rows = map[string]sentUnits{}
		sentUnitLists.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// homeUnits sends a HomeInfo with a request tag; it returns the number of units of the
// response, -1 without the list.
func homeUnits(t *testing.T, tag, device string, p player) int {
	t.Helper()
	body := `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`","Ma5GnU0H":"` + device + `"}]}`
	home := success(t, func(c context.Context, s *handlers.Session, json string) (handlers.HandleResult, error) {
		return HomeInfo(handlers.WithRequestTag(c, tag), s, json)
	}, body)
	if first(t, home, "fEi17cnx") == nil || home["VkoZ5t3K"] == nil {
		t.Fatalf("HomeInfo without its header: %v", home)
	}
	list, ok := home["4ceMWH6k"]
	if !ok {
		return -1
	}
	return len(list.([]any))
}

// Intended deviation (E62): HomeInfo leaves the list of units out when the phone holds it.
func TestHomeInfoKeepsUnitChoicesE62(t *testing.T) {
	useEmptyCache(t)
	d := newTestDB(t)
	forgetSentUnits(t)
	p := insertPlayer(t, d, "u-e62", "g-e62")
	for id := 1; id <= 3; id++ {
		exec(t, d, "INSERT INTO user_units (user_id, user_unit_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec)"+
			" VALUES ($1, $2, '850328', 1, 1, 100, 100, 100, 100);", p.userID, id)
	}
	check := func(what string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d unit(s), expected %d", what, got, want)
		}
	}

	check("first answer", homeUnits(t, "1", "phone", p), 3)
	check("back from a unit page", homeUnits(t, "2", "phone", p), -1)
	check("again", homeUnits(t, "3", "phone", p), -1)

	// The choice is saved at the next change of menu: the phone already shows it.
	exec(t, d, "UPDATE user_units SET favorite_flg = 1, unit_img_type = 2 WHERE user_id = $1 AND user_unit_id = 2;", p.userID)
	check("favorite and artwork saved", homeUnits(t, "4", "phone", p), -1)

	// A fusion shows without starting the game again, as before.
	exec(t, d, "UPDATE user_units SET unit_lvl = 2 WHERE user_id = $1 AND user_unit_id = 1;", p.userID)
	check("unit changed", homeUnits(t, "5", "phone", p), 3)
	check("answer lost, request sent again", homeUnits(t, "5", "phone", p), 3)
	check("next request", homeUnits(t, "6", "phone", p), -1)
	exec(t, d, "DELETE FROM user_units WHERE user_id = $1 AND user_unit_id = 3;", p.userID)
	check("unit gone", homeUnits(t, "7", "phone", p), 2)

	// Another phone of the same account, then the first one again.
	check("other phone", homeUnits(t, "8", "tablet", p), 2)
	check("first phone again", homeUnits(t, "9", "phone", p), 2)

	// BF_KEEP_UNIT_CHOICES=false: the C++ response, each time.
	gme.SetKeepUnitChoices(false)
	t.Cleanup(func() { gme.SetKeepUnitChoices(true) })
	check("switch off", homeUnits(t, "10", "phone", p), 2)
	check("switch off, again", homeUnits(t, "11", "phone", p), 2)
}

func TestDigestUnitsE62(t *testing.T) {
	a, b := packets.UserUnitInfo{UserUnitID: 1, UnitLvl: 5}, packets.UserUnitInfo{UserUnitID: 2, UnitLvl: 7}
	want := digestUnits([]packets.UserUnitInfo{a, b})
	if digestUnits([]packets.UserUnitInfo{b, a}) != want {
		t.Error("the order of the rows changes the digest")
	}
	art := b
	art.UnitImgType = 2
	list := []packets.UserUnitInfo{a, art}
	if digestUnits(list) != want {
		t.Error("the artwork changes the digest")
	}
	if list[1].UnitImgType != 2 {
		t.Error("the list itself was changed")
	}
	b.EquipitemID = 20000
	if digestUnits([]packets.UserUnitInfo{a, b}) == want || digestUnits([]packets.UserUnitInfo{a}) == want {
		t.Error("a changed list keeps its digest")
	}
}

func TestSentUnitsBoundE62(t *testing.T) {
	table := sentUnitsTable{rows: map[string]sentUnits{}}
	for i := 0; i < kMaxSentUnits+10; i++ {
		table.record(ctx, fmt.Sprint("u", i), packets.LoginInfoReq{}, unitsDigest{})
	}
	if len(table.rows) != kMaxSentUnits {
		t.Errorf("%d players remembered, expected %d", len(table.rows), kMaxSentUnits)
	}
}
