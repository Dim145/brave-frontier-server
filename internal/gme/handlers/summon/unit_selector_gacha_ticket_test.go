package summon

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/util"
)

func pickBody(p player, gate, ticket, unit, unitType string) string {
	return `{` + p.login() + `,"CGHaOZda":[{"7Ffmi96v":"` + gate + `","XIvaD6Jp":"` + ticket +
		`","pn16CNah":"` + unit + `","H6k1LIxC":"1","C5QbG2DM":"` + unitType + `"}]}`
}

// tickets returns the CGHaOZda inventory of a response, ticket -> count.
func tickets(t *testing.T, resp map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, row := range resp["CGHaOZda"].([]any) {
		m := row.(map[string]any)
		out[m["XIvaD6Jp"].(string)] = m["H6k1LIxC"].(string)
	}
	return out
}

func TestUnitSelectorGachaTicket(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC).Unix())
	util.SeedRandomEngine(3)
	p := insertPlayer(t, d, "U0000200", "G0000200", 10)

	refused(t, UnitSelectorGachaTicket, `{`+p.login()+`,"CGHaOZda":[]}`, "UnitSelectorGachaTicket: empty request", false)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "17650", "x", "810658", "1"), "UnitSelectorGachaTicket: non-numeric ids", false)
	refused(t, UnitSelectorGachaTicket, `{`+p.login()+`,"CGHaOZda":[{"7Ffmi96v":17650}]}`, "Deserialization error", false)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "17650", "999", "810658", "1"), "UnitSelectorGachaTicket: unknown selector ticket", false)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "17650", "1", "10017", "1"), "UnitSelectorGachaTicket: picked unit not in pool", false)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "17650", "1", "810658", "1"), "UnitSelectorGachaTicket: no selector ticket", false)

	// One ticket of selector 1: the chosen unit, of the chosen type; the ticket at 0.
	exec(t, d, "INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ($1, '1', 1);", p.userID)
	out := success(t, UnitSelectorGachaTicket, pickBody(p, "17650", "1", "810658", "3"))
	unit := first(t, out, "qC2tJs4E")
	if unit["pn16CNah"] != "810658" || unit["nBTx56W9"] != "3" || len(out["GV81ctzR"].([]any)) == 0 {
		t.Errorf("unit: %v", unit)
	}
	held := tickets(t, out)
	if held["1"] != "0" || held["9001"] != "1" || held["9024"] != "1" || held["9031"] != "0" {
		t.Errorf("inventaire: %v", held)
	}
	if _, ok := out["a3d5d12i"]; ok {
		t.Error("a3d5d12i inattendu")
	}

	// The week's selector (17): the pool rewritten by the rotation.
	exec(t, d, "INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ($1, '17', 1);", p.userID)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "19000", "17", "10016", "1"), "UnitSelectorGachaTicket: picked unit not in pool", false)
	out = success(t, UnitSelectorGachaTicket, pickBody(p, "19000", "17", "60595", "9")) // off-screen type: drawn
	if ty := first(t, out, "qC2tJs4E")["nBTx56W9"].(string); ty < "1" || ty > "5" || len(ty) != 1 {
		t.Errorf("pulled type: %s", ty)
	}

	// The 50-gem pick: rejected without the gems, nothing is written.
	refused(t, UnitSelectorGachaTicket, pickBody(p, "20187", "9001", "10017", "2"),
		"The Unit Pick costs 50 gems. Nothing was spent; come back when you have them.", true)
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_unit_pick;").At(0).Int32("n"); n != 0 {
		t.Fatalf("user_unit_pick: %d rows", n)
	}
	exec(t, d, "UPDATE user_info SET gems = 60 WHERE id = $1;", p.userID)
	refused(t, UnitSelectorGachaTicket, pickBody(p, "20187", "9001", "20017", "2"), "UnitSelectorGachaTicket: picked unit not in pool", false)
	body := pickBody(p, "20187", "9001", "10017", "2")
	res, err := call(t, UnitSelectorGachaTicket, body)
	if err != nil || res.IsError() {
		t.Fatalf("choice: %v %+v", err, res)
	}
	if !strings.Contains(res.SuccessJSON, `"pn16CNah":"10017"`) || !strings.Contains(res.SuccessJSON, `{"XIvaD6Jp":"9001","H6k1LIxC":"0"}`) {
		t.Errorf("response to the choice: %s", head(res.SuccessJSON))
	}
	if gems := exec(t, d, "SELECT gems FROM user_info WHERE id = $1;", p.userID).At(0).Int32("gems"); gems != 10 {
		t.Errorf("gems: %d", gems)
	}
	// Resent: the same response, nothing debited; another pick: rejected.
	again, err := call(t, UnitSelectorGachaTicket, body)
	if err != nil || again.SuccessJSON != res.SuccessJSON {
		t.Errorf("resend: %v, identical response %v", err, again.SuccessJSON == res.SuccessJSON)
	}
	refused(t, UnitSelectorGachaTicket, pickBody(p, "20187", "9001", "10127", "2"),
		"You have already used your Unit Pick. It is once per account.", true)
	if units := exec(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1;", p.userID).At(0).Int32("n"); units != 3 {
		t.Errorf("units: %d", units)
	}

	// The level 999 race: only with an operator row, free.
	refused(t, UnitSelectorGachaTicket, pickBody(p, "20186", "9031", "10017", "1"),
		"This pick is the reward for the first ten players to reach level 999.", true)
	exec(t, d, "INSERT INTO user_race_pick (user_id, place, granted_at) VALUES ($1, 1, 0);", p.userID)
	race := pickBody(p, "20186", "9031", "10017", "1")
	res, err = call(t, UnitSelectorGachaTicket, race)
	if err != nil || res.IsError() || !strings.Contains(res.SuccessJSON, `{"XIvaD6Jp":"9031","H6k1LIxC":"0"}`) {
		t.Fatalf("race: %v %+v", err, res)
	}
	if again, _ := call(t, UnitSelectorGachaTicket, race); again.SuccessJSON != res.SuccessJSON {
		t.Error("resend of the race: different response")
	}
	refused(t, UnitSelectorGachaTicket, pickBody(p, "20186", "9031", "10127", "1"),
		"You have already used your level 999 race pick.", true)
}
