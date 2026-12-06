package summon

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// oracleGachaListAt is the time of the oracle GachaList dump used as reference (account
// wFbOgVUm, tutorial finished, deploy/log/http_log_Uo86DcRh_20261107_175543.log).
var oracleGachaListAt = time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC).Unix()

// The startup logs of the batch's loaders are those of the oracle (docker logs of 11-05,
// archive_root "./archive").
func TestLoadersMatchOracleBootLogs(t *testing.T) {
	useOracle(t)
	want := []string{
		"DailySpin: loaded 32 reward group(s) from ./archive/daily_login.json; day 29 is terminal and repeats from then on",
		"MysteryChest: loaded 3 chest definitions from ./archive/mystery_chest.json",
		"BraveSlots: loaded 54 payout rows from ./archive/brave_slots.json",
		"SelectorRotation: 360 6-star unit(s) in the pool, 36 week(s) to cycle",
		"Unit pick: 24 pickers, 2260 units, 50 gems once per account",
		"Level 999 Race: 12 pickers, 896 units (of 896 in race_pick.json)",
		"SummonRotation: 15 gates over 3 slots, first week 2026-10-26",
	}
	if !slices.Equal(bootLogs, want) {
		t.Errorf("logs:\n%s\nexpected:\n%s", strings.Join(bootLogs, "\n"), strings.Join(want, "\n"))
	}
}

// The week of the dump: the three featured gates of the oracle response (tiles 21, 22, 23)
// and the 6★ selector of the week (mt19937(0x6BF5EC7) + std::shuffle).
func TestRotationsOracleWeek(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	useOracle(t)
	freezeClock(t, oracleGachaListAt)

	week := gme.GameWeekAt(oracleGachaListAt)
	if got, want := FeaturedGates(week), []uint32{16920, 11300, 15800}; !slices.Equal(got, want) {
		t.Errorf("FeaturedGates(%d) = %v, expected %v", week, got, want)
	}
	if got, want := WeeklySelectorPoolNow(),
		[]int32{60595, 40495, 40665, 60785, 40775, 40515, 10685, 20455, 50605, 60975}; !slices.Equal(got, want) {
		t.Errorf("WeeklySelectorPoolNow() = %v, expected %v", got, want)
	}
	// Intended deviation E44: the time in the server's time zone and its abbreviation (the
	// C++ server writes "Mon 9 Nov, 08:00 UTC").
	if got := boundaryText(gme.GameWeekStart(week + 1)); got != "Mon 9 Nov, 00:00 -08" {
		t.Errorf("boundaryText = %q", got)
	}

	// Grace period (900 s): the past week stays pullable just after Monday 08:00.
	start := gme.GameWeekStart(week)
	last := FeaturedGates(week - 1)
	if len(last) == 0 || slices.Contains(FeaturedGates(week), last[0]) {
		t.Fatalf("past week %v", last)
	}
	if !IsFeaturedNow(last[0], start+899) || IsFeaturedNow(last[0], start+900) {
		t.Errorf("IsFeaturedNow(%d): 900 s grace not respected", last[0])
	}
	if !IsRotatingGate(16920) || IsRotatingGate(11960) {
		t.Error("IsRotatingGate")
	}
	if !IsOnSummonRail(16920, false) || IsOnSummonRail(last[0], false) || !IsOnSummonRail(last[0], true) {
		t.Error("IsOnSummonRail (pool)")
	}
	if !IsOnSummonRail(11960, false) || !IsOnSummonRail(1000, false) || IsOnSummonRail(17650, false) {
		t.Error("IsOnSummonRail (static tiles)")
	}

	// The week's rail: featured tiles after tile 3, order renumbered.
	cats := util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&cats, oracleGachaListAt, false)
	var ids []string
	for _, c := range cats {
		ids = append(ids, itoa(int32(c.ID))+":"+itoa(int32(c.DispOrder))+":"+c.GachaIDList)
	}
	want := []string{"1:1:11960", "2:2:1000", "3:3:2000", "21:4:16920", "22:5:11300", "23:6:15800",
		"4:7:99005,99006,99007,99008"}
	if !slices.Equal(ids, want) {
		t.Errorf("ApplyWeeklyRail = %v, expected %v", ids, want)
	}
	// The cache is not touched.
	if theCache().GachaListRsp().GachaCategories[2].DispOrder != 3 || len(theCache().GachaListRsp().GachaCategories) != 4 {
		t.Error("ApplyWeeklyRail modified the cache")
	}

	// Sandbox rail: each featured tile carries a share of the rest of the pool.
	cats = util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&cats, oracleGachaListAt, true)
	total := 0
	for _, c := range cats[3:6] {
		total += len(strings.Split(c.GachaIDList, ","))
	}
	if total != 15 || !strings.HasPrefix(cats[3].GachaIDList, "16920,") {
		t.Errorf("rail Sandbox: %d portails, %q", total, cats[3].GachaIDList)
	}

	// The {featured_until} marker of the pool gates.
	gates := []packets.GachaInfoMst{
		{ID: 16920, CaptionMsg: "[x]\n" + KFeaturedToken + "\nfin"},
		{ID: int32Of(last[0]), CaptionMsg: KFeaturedToken},
		{ID: 11960, CaptionMsg: KFeaturedToken},
	}
	ApplyFeaturedNotes(gates, oracleGachaListAt)
	if gates[0].CaptionMsg != "[x]\nFeatured until Mon 9 Nov, 00:00 -08\nfin" ||
		gates[1].CaptionMsg != "Weekly featured banner" || gates[2].CaptionMsg != KFeaturedToken {
		t.Errorf("ApplyFeaturedNotes: %q / %q / %q", gates[0].CaptionMsg, gates[1].CaptionMsg, gates[2].CaptionMsg)
	}
}

func int32Of(v uint32) packets.I32Str { return packets.I32Str(int32(v)) }

// The rotation for the Discord bot: valid JSON, week and featured gates of the week.
func TestSummonRotationJSON(t *testing.T) {
	useOracle(t)
	var rot struct {
		Week     int64 `json:"week"`
		Starts   int64 `json:"starts"`
		Ends     int64 `json:"ends"`
		Featured []struct {
			Gate  uint32 `json:"gate"`
			Title string `json:"title"`
			Art   string `json:"art"`
		} `json:"featured"`
		Next []struct {
			Gate uint32 `json:"gate"`
		} `json:"next"`
	}
	if err := json.Unmarshal([]byte(SummonRotationJSON(oracleGachaListAt)), &rot); err != nil {
		t.Fatal(err)
	}
	week := gme.GameWeekAt(oracleGachaListAt)
	if rot.Week != week || rot.Starts != gme.GameWeekStart(week) || rot.Ends != gme.GameWeekStart(week+1) ||
		len(rot.Featured) != 3 || rot.Featured[0].Gate != 16920 || rot.Featured[0].Art != "top_banner_TG_2_trimmed.png" ||
		len(rot.Next) != 3 {
		t.Errorf("SummonRotationJSON = %+v", rot)
	}

	var units struct {
		Week  int64 `json:"week"`
		Gates []struct {
			Gate     uint32 `json:"gate"`
			Rotating bool   `json:"rotating"`
			Featured bool   `json:"featured"`
			Until    int64  `json:"until"`
			Next     int64  `json:"next"`
		} `json:"gates"`
		Units []struct {
			ID     uint32      `json:"id"`
			Rarity int32       `json:"rarity"`
			In     [][]float64 `json:"in"`
		} `json:"units"`
	}
	out := SummonUnitsJSON(oracleGachaListAt)
	if err := json.Unmarshal([]byte(out), &units); err != nil {
		t.Fatal(err)
	}
	if units.Week != week || len(units.Gates) == 0 || units.Gates[0].Gate != 11960 || len(units.Units) == 0 {
		t.Fatalf("SummonUnitsJSON: week %d, %d gates, %d units", units.Week, len(units.Gates), len(units.Units))
	}
	for _, g := range units.Gates {
		if g.Gate == KTutorialGachaID {
			t.Error("the tutorial gate must not be there")
		}
		if g.Gate == 16920 && (!g.Rotating || !g.Featured || g.Until != gme.GameWeekStart(week+1)) {
			t.Errorf("portail 16920: %+v", g)
		}
	}
	for i := 1; i < len(units.Units); i++ {
		if units.Units[i-1].ID >= units.Units[i].ID {
			t.Fatal("units not sorted by id (std::map)")
		}
	}
}

func TestSelectorWeekIndex(t *testing.T) {
	// 1970-01-01 was a Thursday: the week rolls over on Friday at 00:00 UTC.
	friday := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC).Unix()
	if SelectorWeekIndex(friday)-SelectorWeekIndex(friday-1) != 1 {
		t.Error("the selector week does not turn over on Friday at midnight")
	}
	if SelectorWeekIndex(friday+6*86400+86399) != SelectorWeekIndex(friday) {
		t.Error("a week lasts seven days")
	}
	if SelectorWeekIndex(0) != 0 || SelectorWeekIndex(86400) != 1 {
		t.Errorf("epoch: %d, %d", SelectorWeekIndex(0), SelectorWeekIndex(86400))
	}
}

func TestWithoutPoolGatesAndCaption(t *testing.T) {
	prev := gPoolGates
	gPoolGates = map[uint32]bool{16920: true, 11300: true}
	t.Cleanup(func() { gPoolGates = prev })
	for _, c := range []struct{ in, want string }{
		{"16920", ""},
		{"11960,16920,1000", "11960,1000"},
		{"16920,11300", ""},
		{"1,,2", "1,,2"},      // empty piece kept
		{",1", "1"},           // empty at the start: kept, with no comma before it
		{"1,2,", "1,2"},       // the piece after the trailing comma is not read
		{"16920x,abc", "abc"}, // from_chars reads the numeric prefix: 16920 removed
	} {
		if got := withoutPoolGates(c.in); got != c.want {
			t.Errorf("withoutPoolGates(%q) = %q, expected %q", c.in, got, c.want)
		}
	}
	if got := captionTitle("<center>[<color=255:255:0>Trigun</color>] Week 1"); got != "Trigun" {
		t.Errorf("captionTitle = %q", got)
	}
	if captionTitle("no title") != "" || captionTitle("]x[") != "" {
		t.Error("captionTitle without brackets")
	}
	if got := jsonString("a\"b\\c\n\x01é"); got != "\"a\\\"b\\\\c\\u000a\\u0001é\"" {
		t.Errorf("jsonString = %s", got)
	}
}

func TestSummonTicketsV2(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U0000001", "G0000001", 10)

	// 11960: type 8 (Brave Summon Ticket, one per pull).
	if got := SummonTicketTypesForGate(11960); len(got) != 1 || got["8"] != 1 {
		t.Fatalf("SummonTicketTypesForGate(11960) = %v", got)
	}
	if len(SummonTicketTypesForGate(1000)) != 0 || len(SummonTicketTypesForGate(0)) != 0 {
		t.Error("types for a gate without a ticket")
	}

	if tickets, err := LoadSummonTicketsV2(ctx, d, id); err != nil || len(tickets) != 0 {
		t.Fatalf("empty inventory: %v %v", tickets, err)
	}
	if paid, err := SpendSummonTicketsV2(ctx, d, id, 11960, 1); err != nil || paid {
		t.Fatalf("spending without a ticket: %v %v", paid, err)
	}
	if err := GrantSummonTicketV2(ctx, d, id, "8", 2); err != nil {
		t.Fatal(err)
	}
	if err := GrantSummonTicketV2(ctx, d, id, "8", 0); err != nil { // at least one
		t.Fatal(err)
	}
	if paid, err := SpendSummonTicketsV2(ctx, d, id, 11960, 4); err != nil || paid {
		t.Fatalf("spending 4 with 3: %v %v", paid, err)
	}
	if paid, err := SpendSummonTicketsV2(ctx, d, id, 11960, 3); err != nil || !paid {
		t.Fatalf("spending 3: %v %v", paid, err)
	}
	tickets, err := LoadSummonTicketsV2(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	// The exhausted type stays, at 0.
	if got := string(packets.Marshal(&packets.GachaActionResp{SummonTicketV2User: &tickets})); !strings.Contains(got,
		`"a3d5d12i":[{"b0D2iq2d":"8","Rs7bCE3t":"0"}]`) {
		t.Errorf("inventaire: %s", got)
	}
}

func TestSelectorBannersAndUnitPick(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U0000002", "G0000002", 10)

	cats, err := SelectorGachaCategories(ctx, d, id)
	if err != nil || len(cats) != 0 {
		t.Fatalf("without a ticket: %v %v", cats, err)
	}
	exec(t, d, "INSERT INTO user_selector_tickets (user_id, ticket_id, count) VALUES ($1, '17', 1), ($1, '2', 3), ($1, '1', 0);", id.UserID)
	if cats, err = SelectorGachaCategories(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	got := string(packets.Marshal(&packets.GachaListResp{GachaCategories: cats}))
	if !strings.Contains(got, `"IBs49NiH":[{"vx9uyQVQ":"102","In7lGGLn":"`) ||
		!strings.Contains(got, `"2r4EoNt4":5,"3rCmq58M":"17790","qA7M9EjP":0,"SzV0Nps7":2147483647},{"vx9uyQVQ":"117"`) ||
		!strings.Contains(got, `"2r4EoNt4":6,"3rCmq58M":"19000"`) {
		t.Errorf("selector tiles: %s", got)
	}

	// The 50-gem pick: 24 gates (reversed), 36 selectors with the race, tiles as long as
	// it is not used.
	var tiles []packets.GachaCategory
	var gates []packets.GachaInfoMst
	var selectors []packets.UnitSelectorGachaMst
	if err := AddUnitPick(ctx, d, id, &tiles, &gates, &selectors); err != nil {
		t.Fatal(err)
	}
	if len(gates) != 36 || int32(gates[0].ID) != 20161 || int32(gates[12].ID) != 20213 || int32(gates[35].ID) != 20187 ||
		len(selectors) != 36 || int32(selectors[0].SelectorID) != 9031 || int32(selectors[12].SelectorID) != 9001 {
		t.Fatalf("AddUnitPick: %d gates, %d selectors", len(gates), len(selectors))
	}
	if len(tiles) != 4 || int32(tiles[0].ID) != 9101 || int32(tiles[0].DispOrder) != 40 ||
		tiles[0].GachaIDList != "20187,20188,20189,20193,20194,20195" {
		t.Errorf("pick tiles: %+v", tiles)
	}
	if gates[35].Name != "Unit Pick: Fire Omni" || uint32(gates[35].Gems) != 50 ||
		selectors[12].Name != "Unit Pick: Fire Omni (50 gems)" || gates[0].Name != "Level 999 Race: Dark 7★" {
		t.Errorf("names: %q %d %q %q", gates[35].Name, gates[35].Gems, selectors[12].Name, gates[0].Name)
	}

	var tickets []packets.UnitSelectorGachaUserInfo
	if err := AddUnitPickTickets(ctx, d, id, &tickets); err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 36 || tickets[0].TicketID != "9001" || tickets[0].Count != 1 ||
		tickets[24].TicketID != "9031" || tickets[24].Count != 0 {
		t.Errorf("tickets: %+v", tickets)
	}

	// Race granted, pick used.
	exec(t, d, "INSERT INTO user_race_pick (user_id, place, granted_at) VALUES ($1, 1, 0);", id.UserID)
	exec(t, d, "INSERT INTO user_unit_pick (user_id, unit_id, unit_type, ticket_id, picked_at) VALUES ($1, 10017, 1, '9001', 1);", id.UserID)
	tiles, gates, selectors, tickets = nil, nil, nil, nil
	if err := AddUnitPick(ctx, d, id, &tiles, &gates, &selectors); err != nil {
		t.Fatal(err)
	}
	if err := AddUnitPickTickets(ctx, d, id, &tickets); err != nil {
		t.Fatal(err)
	}
	if len(tiles) != 2 || int32(tiles[0].ID) != 9111 || int32(tiles[1].DispOrder) != 39 ||
		tickets[0].Count != 0 || tickets[24].Count != 1 {
		t.Errorf("race open, pick used: %+v / %+v", tiles, tickets)
	}
	if GetUnitPickOffer(9001) == nil || GetUnitPickOffer(9031) != nil || RacePickOffer(9042) == nil ||
		GetUnitPickOffer(9001).Label != "Fire Omni" || len(GetUnitPickOffer(9024).Pool) == 0 {
		t.Error("offres")
	}
}

func TestGrantStarterSelectorIfDue(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	low := insertUser(t, d, "U0000003", "G0000003", 49)
	high := insertUser(t, d, "U0000004", "G0000004", 50)

	if got, err := GrantStarterSelectorIfDue(ctx, d, low); err != nil || got {
		t.Fatalf("niveau 49: %v %v", got, err)
	}
	if got, err := GrantStarterSelectorIfDue(ctx, d, high); err != nil || !got {
		t.Fatalf("niveau 50: %v %v", got, err)
	}
	if got, err := GrantStarterSelectorIfDue(ctx, d, high); err != nil || got {
		t.Fatalf("only once: %v %v", got, err)
	}
	rows := exec(t, d, "SELECT present_type, target_id, target_cnt, receipt_type, description FROM user_presents WHERE user_id = $1;", high.UserID)
	if rows.Len() != 1 || rows.At(0).Int32("present_type") != 8005 || rows.At(0).String("target_id") != "17" ||
		!strings.HasPrefix(rows.At(0).String("description"), "This ticket can be used to select") {
		t.Errorf("gift: %d rows", rows.Len())
	}
}
