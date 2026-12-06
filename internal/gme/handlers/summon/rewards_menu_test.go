package summon

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/util"
)

func TestDailyLogin(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	// Tuesday 2026-11-10 12:00 UTC.
	freezeClock(t, time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).Unix())
	util.SeedRandomEngine(11)
	p := insertPlayer(t, d, "U0000300", "G0000300", 10)
	body := `{` + p.login() + `,"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}`

	out := success(t, DailyLogin, body)
	wheel := out["Drudr2w5"].(map[string]any)
	id := wheel["XIvaD6Jp"].(string)
	if id < "1" || id > "6" || len(id) != 1 || wheel["35JXN4Ay"] != "1" || wheel["5xStG99s"] != "1" ||
		wheel["ad6i23pO"] != "1" || wheel["outas79f"] != "7" || wheel["u8iD6ka7"] != "6" ||
		wheel["ZC0msu2L"] != " day(s) more to guaranteed Gem!" {
		t.Errorf("first spin: %v", wheel)
	}
	if _, ok := out["fEi17cnx"]; !ok {
		t.Error("team_info missing")
	}

	// Second spin the same day: nothing taken, the last prize id stays; the day shown is
	// the next one.
	out = success(t, DailyLogin, body)
	wheel = out["Drudr2w5"].(map[string]any)
	if wheel["XIvaD6Jp"] != id || wheel["35JXN4Ay"] != "1" || wheel["ad6i23pO"] != "2" || wheel["outas79f"] != "13" {
		t.Errorf("second spin: %v", wheel)
	}
	for _, key := range []string{"qC2tJs4E", "9wjrh74P"} {
		if _, ok := out[key]; ok {
			t.Errorf("%s without a reward", key)
		}
	}
}

func TestSlotAction(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	util.SeedRandomEngine(5)
	p := insertPlayer(t, d, "U0000400", "G0000400", 10)

	out := success(t, SlotAction, `{`+p.login()+`,"kLz5ujP2":[{"zS45RFGb":"1","d04gRmkE":"10"}]}`)
	results := out["s8r5M6wI"].([]any)
	medals := first(t, out, "6C0kzwM5")
	if len(results) != 10 || medals["8ZSQ5F2V"] != "1" || medals["KI42FwRt"] != "0" {
		t.Fatalf("results %d, medals %v", len(results), medals)
	}
	for _, r := range results {
		if r.(map[string]any)["A0P7psui"] != medals["wgV86x1q"] {
			t.Errorf("balance of the result %v, medals %v", r, medals["wgV86x1q"])
		}
	}

	// Without medals: no result, but the balance and the header.
	exec(t, d, "UPDATE user_brave_medals SET possession = 1 WHERE user_id = $1;", p.userID)
	out = success(t, SlotAction, `{`+p.login()+`,"kLz5ujP2":[{"zS45RFGb":"1","d04gRmkE":"1"}]}`)
	if len(out["s8r5M6wI"].([]any)) != 0 || first(t, out, "6C0kzwM5")["wgV86x1q"] != "1" {
		t.Errorf("without medals: %s", head(asJSON(out)))
	}
	refused(t, SlotAction, `{`+p.login()+`,"kLz5ujP2":[{"zS45RFGb":1}]}`, "Deserialization error", false)
}

func TestMysteryBoxes(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).Unix())
	p := insertPlayer(t, d, "U0000500", "G0000500", 10)

	out := success(t, MysteryBoxList, `{`+p.login()+`}`)
	if boxes := out["d0ajLeRi"].([]any); len(boxes) != 3 {
		t.Fatalf("boxes: %d", len(boxes))
	}

	refused(t, MysteryBoxClaim, `{`+p.login()+`}`, "MysteryBoxClaim: no chest in request", false)
	res, err := call(t, MysteryBoxClaim, `{`+p.login()+`,"d0ajLeRi":[{"rEFRefr8":"welcome_gold"}]}`)
	if err != nil || res.IsError() {
		t.Fatalf("opening: %v %+v", err, res)
	}
	// Prizes (CoAp2aph), remaining chests, header, then units and items won.
	for _, key := range []string{`"CoAp2aph":[{`, `"d0ajLeRi":[{`, `"fEi17cnx":[{`, `"qC2tJs4E":[{`, `"GV81ctzR":[{`, `"9wjrh74P":[`, `"bd5Rj6pN":[`} {
		if !strings.Contains(res.SuccessJSON, key) {
			t.Errorf("%s absent: %s", key, head(res.SuccessJSON))
		}
	}
	if strings.Index(res.SuccessJSON, `"CoAp2aph"`) > strings.Index(res.SuccessJSON, `"d0ajLeRi"`) {
		t.Error("order of the members")
	}

	// Already opened: the list and the header anyway, without a prize.
	out = success(t, MysteryBoxClaim, `{`+p.login()+`,"d0ajLeRi":[{"rEFRefr8":"welcome_gold"}]}`)
	if len(out["CoAp2aph"].([]any)) != 0 || len(out["d0ajLeRi"].([]any)) != 2 {
		t.Errorf("already opened: %s", head(asJSON(out)))
	}
}
