package summon

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestDailySpinTable(t *testing.T) {
	useOracle(t)
	if DailySpinTerminalDay() != 29 || DailySpinTableDay(35) != 29 || DailySpinTableDay(7) != 7 || DailySpinTableDay(0) != 0 {
		t.Fatalf("final day %d", DailySpinTerminalDay())
	}
	if DailySpinAnchor(1) != 1 || DailySpinAnchor(2) != 7 || DailySpinAnchor(40) != 169 || DailySpinAnchorForGroup(32) != 187 {
		t.Error("ancres")
	}
	// Day 1: the next guaranteed Gem is on day 7; none at all after day 28.
	if l := GetDailySpinGemLabel(1); l.Counter != "6" || l.Message != " day(s) more to guaranteed Gem!" {
		t.Errorf("label day 1: %+v", l)
	}
	if l := GetDailySpinGemLabel(7); l.Counter != "0" {
		t.Errorf("label day 7: %+v", l)
	}
	if l := GetDailySpinGemLabel(29); l.Counter != "" || l.Message != "" {
		t.Errorf("label day 29: %+v", l)
	}
	// Wheel: a new save (id 0) takes the anchor; a guaranteed Gem day shows group 32.
	if w := GetDailySpinWheel(DailySpinState{SpinDay: 1}); w.ID != 1 || w.NextRewardID != 1 {
		t.Errorf("wheel day 1: %+v", w)
	}
	if w := GetDailySpinWheel(DailySpinState{SpinDay: 7, LastRewardID: 33}); w.ID != 33 || w.NextRewardID != 187 {
		t.Errorf("wheel day 7: %+v", w)
	}
	if w := GetDailySpinWheel(DailySpinState{SpinDay: 7, SpinsUsed: 1, LastRewardID: 999}); w.ID != 37 || w.NextRewardID != 37 {
		t.Errorf("wheel day 7 spun: %+v", w)
	}
}

func TestDailySpinFlow(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U0000010", "G0000010", 10)
	// Tuesday 2026-11-10 12:00 UTC: spin day (08:00 UTC) stable within the hour.
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)
	util.SeedRandomEngine(42)

	state, err := LoadDailySpin(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	today := gme.CurrentDay(gme.DayClockDailySpin)
	if state.SpinDay != 1 || state.SpinsUsed != 0 || state.LastSpinUtcDay != today || state.Today != today {
		t.Fatalf("first read: %+v", state)
	}

	var granted gme.GrantedRewards
	label, err := AwardDailySpin(ctx, d, id, &state, &granted)
	if err != nil {
		t.Fatal(err)
	}
	if state.LastRewardID < 1 || state.LastRewardID > 6 || !strings.Contains(label, "(day 1, space ") {
		t.Errorf("reward of day 1: %d %q", state.LastRewardID, label)
	}
	if spun, err := ConsumeDailySpin(ctx, d, id, &state); err != nil || !spun {
		t.Fatalf("spin: %v %v", spun, err)
	}
	if state.SpinDay != 2 || state.SpinsUsed != 1 {
		t.Errorf("after the spin: %+v", state)
	}
	if spun, err := ConsumeDailySpin(ctx, d, id, &state); err != nil || spun {
		t.Fatalf("second spin: %v %v", spun, err)
	}

	// Reread the same day: spin taken; the next day: reset without a write.
	again, err := LoadDailySpin(ctx, d, id)
	if err != nil || again.SpinsUsed != 1 || again.SpinDay != 2 || again.LastRewardID != state.LastRewardID {
		t.Fatalf("read back: %+v %v", again, err)
	}
	freezeClock(t, now+86400)
	next, err := LoadDailySpin(ctx, d, id)
	if err != nil || next.SpinsUsed != 0 || next.LastSpinUtcDay != today {
		t.Fatalf("next day: %+v %v", next, err)
	}

	// Day 7: the guaranteed Gem, drawn from group 32 (ids 187-192).
	exec(t, d, "UPDATE user_daily_spin SET spin_day = 7 WHERE user_id = $1;", id.UserID)
	day7, err := LoadDailySpin(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	gemsBefore := exec(t, d, "SELECT gems FROM user_info WHERE id = $1;", id.UserID).At(0).Int64("gems")
	if _, err := AwardDailySpin(ctx, d, id, &day7, &granted); err != nil {
		t.Fatal(err)
	}
	gemsAfter := exec(t, d, "SELECT gems FROM user_info WHERE id = $1;", id.UserID).At(0).Int64("gems")
	if day7.LastRewardID < 187 || day7.LastRewardID > 192 || gemsAfter <= gemsBefore {
		t.Errorf("day 7: id %d, gems %d -> %d", day7.LastRewardID, gemsBefore, gemsAfter)
	}
}

func TestBraveSlots(t *testing.T) {
	useOracle(t)
	if got := splitIds(" 1,x,,7, 9"); len(got) != 3 || got[0] != 1 || got[1] != 7 || got[2] != 9 {
		t.Errorf("splitIds = %v", got)
	}
	if popupPrizeType(6) != "1" || popupPrizeType(5) != "2" || popupPrizeType(12) != "5" || popupPrizeType(3) != "0" {
		t.Error("popupPrizeType")
	}
	// Every row of the prize table is drawable (the others are discarded at load time).
	for _, p := range gPrizes {
		if strings.Contains(joinSymbols(p.Reels), ",0") || strings.HasPrefix(joinSymbols(p.Reels), "0") {
			t.Errorf("%s: symbol replaced by 0 (%s)", p.Key, joinSymbols(p.Reels))
		}
	}

	d := newTestDB(t)
	id := insertUser(t, d, "U0000020", "G0000020", 10)
	util.SeedRandomEngine(7)

	medals, err := LoadBraveMedals(ctx, d, id)
	if err != nil || len(medals) != 1 || medals[0].Possession != 100 || medals[0].MedalID != 1 {
		t.Fatalf("starting stock: %+v %v", medals, err)
	}

	var granted gme.GrantedRewards
	results, err := PlayBraveSlot(ctx, d, id, 50, &granted)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 10 {
		t.Fatalf("%d pulls, expected 10 (bound)", len(results))
	}
	balance := exec(t, d, "SELECT possession FROM user_brave_medals WHERE user_id = $1;", id.UserID).At(0).String("possession")
	for _, r := range results {
		if r.MedalNum != balance || r.EffectType != "0" || r.PrizeType == "0" ||
			!strings.Contains(r.PrizeData, "@") || r.PicturePattern != r.ReelStopNum {
			t.Errorf("result %+v (balance %s)", r, balance)
		}
	}

	// Not enough medals left: nothing is played or spent.
	exec(t, d, "UPDATE user_brave_medals SET possession = 2 WHERE user_id = $1;", id.UserID)
	results, err = PlayBraveSlot(ctx, d, id, 1, &granted)
	if err != nil || len(results) != 0 {
		t.Fatalf("without medals: %v %v", results, err)
	}
	if got := exec(t, d, "SELECT possession FROM user_brave_medals WHERE user_id = $1;", id.UserID).At(0).Int32("possession"); got != 2 {
		t.Errorf("balance %d", got)
	}
}

func TestGrantDailyBraveMedals(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U0000021", "G0000021", 10)
	now := time.Date(2026, 11, 10, 23, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)
	if got, err := GrantDailyBraveMedals(ctx, d, id); err != nil || !got {
		t.Fatalf("first: %v %v", got, err)
	}
	if got, err := GrantDailyBraveMedals(ctx, d, id); err != nil || got {
		t.Fatalf("second on the same day: %v %v", got, err)
	}
	freezeClock(t, now+3600) // past midnight UTC
	if got, err := GrantDailyBraveMedals(ctx, d, id); err != nil || !got {
		t.Fatalf("next day: %v %v", got, err)
	}
	rows := exec(t, d, "SELECT present_type, target_id, target_cnt, receipt_type, description FROM user_presents WHERE user_id = $1;", id.UserID)
	if rows.Len() != 2 || rows.At(0).Int32("present_type") != 12 || rows.At(0).Int32("target_cnt") != 120 ||
		rows.At(0).Int32("receipt_type") != 2 || rows.At(0).String("description") != "Daily Raid Medals" {
		t.Errorf("gifts: %d", rows.Len())
	}
}

func TestMysteryChests(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U0000030", "G0000030", 10)
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).Unix()
	freezeClock(t, now)

	if err := ProvisionMysteryChests(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	if err := ProvisionMysteryChests(ctx, d, id); err != nil { // only once
		t.Fatal(err)
	}
	boxes, err := ListMysteryChests(ctx, d, id)
	if err != nil || len(boxes) != 3 {
		t.Fatalf("chests: %v %v", boxes, err)
	}
	got := string(packets.Marshal(&packets.MysteryBoxListResp{Boxes: boxes[:1]}))
	want := `{"d0ajLeRi":[{"rEFRefr8":"welcome_bronze","6HEchexu":"1794312000","guHur3dr":"1796904000",` +
		`"peV7drec":"2026/11/10 12:00","PUgeth6p":"2026/12/10 12:00","swUtH8de":"1","PUFr8swe":"chest_bronze_thum.png",` +
		`"4rUdradr":"1","mejaw5Ca":"A modest chest left for new Summoners. Open it to see what Grand Gaia has spared you.",` +
		`"s35idar9":"Bronze Mystery Chest"}]}`
	if got != want {
		t.Errorf("list:\n%s\nexpected:\n%s", got, want)
	}

	var rewards []packets.MysteryBoxRewardInfo
	var granted gme.GrantedRewards
	zelBefore := exec(t, d, "SELECT zel FROM user_info WHERE id = $1;", id.UserID).At(0).Int64("zel")
	if ok, err := ClaimMysteryChest(ctx, d, id, "welcome_bronze", &rewards, &granted); err != nil || !ok {
		t.Fatalf("opening: %v %v", ok, err)
	}
	if len(rewards) != 2 || rewards[0].PresentType != 3 || rewards[0].TargetCnt != 50000 || !granted.Items {
		t.Errorf("prizes: %+v %+v", rewards, granted)
	}
	if zel := exec(t, d, "SELECT zel FROM user_info WHERE id = $1;", id.UserID).At(0).Int64("zel"); zel != zelBefore+50000 {
		t.Errorf("zel %d -> %d", zelBefore, zel)
	}
	rewards = nil
	if ok, err := ClaimMysteryChest(ctx, d, id, "welcome_bronze", &rewards, &granted); err != nil || ok || len(rewards) != 0 {
		t.Errorf("already opened: %v %v %v", ok, err, rewards)
	}
	if ok, err := ClaimMysteryChest(ctx, d, id, "nope", &rewards, &granted); err != nil || ok {
		t.Errorf("unknown: %v %v", ok, err)
	}
	if boxes, _ = ListMysteryChests(ctx, d, id); len(boxes) != 2 {
		t.Errorf("after opening: %d chests", len(boxes))
	}
	// Expired (30 days): no longer listed or openable.
	freezeClock(t, now+30*86400)
	if boxes, _ = ListMysteryChests(ctx, d, id); len(boxes) != 0 {
		t.Errorf("expired: %d chests", len(boxes))
	}
	if ok, _ := ClaimMysteryChest(ctx, d, id, "welcome_gold", &rewards, &granted); ok {
		t.Error("expired chest opened")
	}
}
