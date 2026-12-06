package events

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Monday 2026-10-26 08:00 UTC: the first_week of the test pool.
var firstWeekStart = unixAt(2026, time.October, 26, 8, 0, 0)

// eventCache: tokens 8, 13, 48, 50, 61; items 21000 and 21010; missions 1001, 1002
// (dungeon 100) and 2001 (dungeon 200); gate 1 (dungeon 777) pays token 8.
func eventCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "eventTokenMst", []packets.EventTokenInfo{
		{TokenID: 8, Name: "Rift Token"}, {TokenID: 13, Name: "Brave Insignia"},
		{TokenID: 48, Name: "God Token"}, {TokenID: 50, Name: "Beach Ball"}, {TokenID: 61, Name: "Burst Token"},
	})
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 21000, Rarity: 1}, {ID: 21010, Rarity: 2}})
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(100, []int32{1001, 1002})
	byDungeon.Set(200, []int32{2001})
	setCacheField(t, c, "missionsByDungeon", byDungeon)
	setCacheField(t, c, "frontierGateMst", []packets.FrontierGateMst{{ID: 1, DungeonID: 777}, {ID: 2, DungeonID: 0}})
	setCacheField(t, c, "frontierGateRewardMst", []packets.FrontierGateRewardMst{
		{FrogateID: 1, PresentType: 8004, TargetID: "8"}, {FrogateID: 1, PresentType: 8004, TargetID: "8"},
		{FrogateID: 2, PresentType: 8004, TargetID: "13"}, {FrogateID: 1, PresentType: 3, TargetID: "13"},
		{FrogateID: 1, PresentType: 8004, TargetID: "x"},
	})
	setCacheField(t, c, "dungeonMst", []packets.DungeonMst{{DungeonID: 100, Name: "Temple"}, {DungeonID: 300, Name: "Cave"},
		{DungeonID: 301, Name: "Cave"}, {DungeonID: 100, Name: "Duplicate"}})
	var days [7]cache.TopologyPermits
	days[0].Dungeons = util.NewSortedSet[int32](300, 301, 999)
	setCacheField(t, c, "vortexDayPermits", days)
	c.ServerConfig().VortexAlwaysOpenDungeons = util.NewSortedSet[int32](100)
	return c
}

const testRotation = `{
 "about": "test",
 "first_week": "2026-10-26",
 "grace_seconds": 900,
 "pool": [
  {"name": "Gods", "token": 48,
   "payouts": [{"mission": 1001, "amount": 10, "mode": "each"}, {"mission": 1002, "amount": 400, "mode": "run"}],
   "offers": [{"id": "48-4-21000", "name": "Potion", "price": 5, "limit": 3, "reward_type": 4, "target_id": 21000, "quantity": 1}]},
  {"name": "Summer \"20\"", "token": 50,
   "payouts": [{"mission": 2001, "amount": 700, "mode": "daily"}],
   "offers": [{"id": "50-4-21010", "token_id": 99, "name": "Tonic", "price": 10, "limit": 15, "reward_type": 4, "target_id": 21010, "quantity": 2}]}
 ]
}`

const testExchange = `[
 {"id": "61-4-21000", "token_id": 61, "name": "Fujin Potion", "price": 1, "limit": 20, "reward_type": 4, "target_id": 21000, "quantity": 1, "source": "wiki"},
 {"id": "61-5-21010", "token_id": 61, "name": "Tonic", "price": 2, "limit": 15, "reward_type": 5, "target_id": 21010},
 {"id": "13-4-21000", "token_id": 13, "name": "Potion", "price": 40, "limit": 10, "reward_type": 4, "target_id": 21000, "quantity": 1}
]`

func loadEvents(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeArchive(t, dir, "event_rotation.json", testRotation)
	writeArchive(t, dir, "event_exchange.json", testExchange)
	if err := LoadEventRotation(dir); err != nil {
		t.Fatal(err)
	}
	if err := LoadExchangeArchive(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resetRotation(); eventOffers = nil })
}

func TestEventRotation(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	useCache(t, eventCache(t))
	loadEvents(t)

	if n := len(EventExchangeCatalog()); n != 5 {
		t.Fatalf("catalogue: %d offres", n)
	}
	// The token of a pool offer is always the event's; a missing quantity is
	// 1.
	if o := RotationOffers()[1]; o.TokenID != 50 || o.Quantity != 2 {
		t.Fatalf("pool offer: %+v", o)
	}
	if o := EventExchangeCatalog()[1]; o.Quantity != 1 || o.Source != "" {
		t.Fatalf("defaults: %+v", o)
	}
	if !IsRotatingToken(48) || IsRotatingToken(61) || !IsDailyPayoutMission(2001) || IsDailyPayoutMission(1001) {
		t.Fatal("pool index")
	}
	if RotationTokenDungeons(48) != "100" || RotationTokenDungeons(50) != "200" {
		t.Fatal("pool dungeons")
	}

	week0 := gme.GameWeekAt(firstWeekStart)
	for _, tc := range []struct {
		name     string
		now      int64
		token    int32
		run      int64
		ok       bool
		left     int64
		shop     string
		shopOpen bool
	}{
		{"before first_week", firstWeekStart - 1, 48, 0, false, 0, "", false},
		{"week 0", firstWeekStart, 48, week0, true, 7 * 86400, "event@" + itoa(week0), true},
		{"week 0, other token", firstWeekStart + 3600, 50, 0, false, 0, "", false},
		{"week 1, grace", firstWeekStart + 7*86400 + 899, 48, week0, true, 0, "event@" + itoa(week0), true},
		{"week 1, end of grace", firstWeekStart + 7*86400 + 900, 48, 0, false, 0, "", false},
		{"week 1", firstWeekStart + 7*86400 + 10, 50, week0 + 1, true, 7*86400 - 10, "event@" + itoa(week0+1), true},
		{"week 2, the pool starts over", firstWeekStart + 14*86400, 48, week0 + 2, true, 7 * 86400, "event@" + itoa(week0+2), true},
		{"outside the pool", firstWeekStart, 61, 0, false, 0, "event", true},
	} {
		run, ok := FeaturedRunWeek(tc.token, tc.now)
		left := FeaturedSecondsLeft(tc.token, tc.now)
		shop, open := EventShopFor(tc.token, tc.now)
		if run != tc.run || ok != tc.ok || left != tc.left || shop != tc.shop || open != tc.shopOpen {
			t.Errorf("%s: run %d %v, left %d, shop %q %v", tc.name, run, ok, left, shop, open)
		}
	}
}

func TestEventScheduleJSON(t *testing.T) {
	useCache(t, eventCache(t))
	loadEvents(t)
	prev := gme.LocalZone
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.LocalZone = prev })

	now := firstWeekStart + 7*86400 + 3600 // Monday 2026-11-02 09:00 UTC
	week := gme.GameWeekAt(now)
	ends := gme.GameWeekStart(week + 1)
	want := `{"week":` + itoa(week) + `,"starts":` + itoa(gme.GameWeekStart(week)) + `,"ends":` + itoa(ends) +
		`,"event":{"name":"Summer \"20\"","token":50,"at":` + itoa(ends) + `}` +
		`,"next_event":{"name":"Gods","token":48,"at":` + itoa(ends) + `}` +
		`,"every_day":["Temple"],"vortex":[["Cave"],[],[],[],[],[],[]],"today":0,"next_day":` +
		itoa(unixAt(2026, time.November, 3, 0, 0, 0)) + `}`
	if got := EventScheduleJSON(now); got != want {
		t.Fatalf("\n%s\n%s", got, want)
	}
	// Before the pool: neither event nor next one.
	if got := EventScheduleJSON(firstWeekStart - 8*86400); strings.Contains(got, `"event"`) {
		t.Fatalf("before the pool: %s", got)
	}
}

func TestEventTokensAndPurchases(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	useCache(t, eventCache(t))
	loadEvents(t)
	now := firstWeekStart + 7*86400 + 3600 // week 1: event 50 is featured
	freezeClock(t, now)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ('u1', '8', -5), ('u1', '48', 7), ('u1', '50', 100);")

	tokens := noErr(LoadEventTokens(ctx, d, id))
	var ids []string
	for _, tk := range tokens {
		ids = append(ids, itoa(int32(tk.TokenID))+":"+itoa(int32(tk.Amount))+":"+itoa(int64(tk.Timeleft))+":"+tk.DungeonIds+":"+tk.UnitIds)
	}
	// Order of the ids AS TEXT; 13 and 61 have a Bazaar (zero row), 48 keeps its row
	// but has 0 time (not featured); 8 is paid by gate 1.
	want := []string{"13:0:-1::", "48:7:0::", "50:100:" + itoa(7*86400-3600) + ":200:", "61:0:-1::", "8:0:-1:777:"}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Fatalf("balances:\n%v\n%v", ids, want)
	}
	if tokens[0].Name != "Brave Insignia" {
		t.Fatalf("name: %+v", tokens[0])
	}

	// Purchases at the Bazaar of token 50 (shop event@<week>).
	offer := EventExchangeCatalog()[4]
	err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
		var granted gme.GrantedRewards
		why := noErr(PurchaseExchange(ctx, tx, id, offer, 3, false, &granted))
		if why != "" || !granted.Items {
			t.Fatalf("achat: %q %+v", why, granted)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	shop, _ := EventShopFor(50, now)
	if n := queryInt(t, d, "SELECT count FROM user_exchange_purchases WHERE user_id = 'u1' AND shop = $1 AND offer_id = '50-4-21010';", shop); n != 3 {
		t.Fatalf("register: %d", n)
	}
	if n := queryInt(t, d, "SELECT count FROM user_event_tokens WHERE user_id = 'u1' AND token_id = '50';"); n != 70 {
		t.Fatalf("tokens: %d", n)
	}
	if n := queryInt(t, d, "SELECT item_num FROM user_items WHERE user_id = 'u1' AND item_id = 21010;"); n != 6 {
		t.Fatalf("items: %d", n)
	}
	offers := noErr(LoadEventExchangeOffers(ctx, d, id, 50))
	if len(offers) != 1 || offers[0].Remaining != 12 || offers[0].Reward != "4:21010:2:0:0" || offers[0].Order != 1 {
		t.Fatalf("Bazar: %+v", offers)
	}
	if closed := noErr(LoadEventExchangeOffers(ctx, d, id, 48)); len(closed) != 0 {
		t.Fatal("closed Bazaar listed")
	}

	refusals := []struct {
		offer ExchangeOffer
		count int32
		want  string
	}{
		{offer, 13, "Purchase limit reached"},
		{offer, 0, "Invalid purchase quantity or reward"},
		{offer, 16, "Invalid purchase quantity or reward"},
		{EventExchangeCatalog()[2], 1, "Not enough event tokens"},
		{RotationOffers()[0], 1, "This Bazaar has closed for the week"},
		{ExchangeOffer{ID: "big", TokenID: 61, Price: 1, Limit: 100, RewardType: 4, TargetID: 21000, Quantity: 2000}, 51, "Purchase quantity too large"},
	}
	for _, r := range refusals {
		tx := noErr(gme.NewTransaction(ctx, d))
		var granted gme.GrantedRewards
		why := noErr(PurchaseExchange(ctx, tx, id, r.offer, r.count, false, &granted))
		_ = tx.Rollback()
		if why != r.want {
			t.Errorf("%s x%d: %q, expected %q", r.offer.ID, r.count, why, r.want)
		}
	}

	// Payouts of the featured event: daily once per game day, run once per week (48 is
	// not featured this week), each on every run.
	pay := func(mission uint32, when int64) bool {
		return noErr(PayFeaturedEventTokens(ctx, d, id, mission, when))
	}
	if !pay(2001, now) || pay(2001, now+60) || !pay(2001, now+86400) || pay(1001, now) || pay(9999, now) {
		t.Fatal("gains of the day")
	}
	if n := queryInt(t, d, "SELECT count FROM user_event_tokens WHERE user_id = 'u1' AND token_id = '50';"); n != 70+1400 {
		t.Fatalf("tokens after the gains: %d", n)
	}
	week2 := firstWeekStart + 14*86400 + 60
	if !pay(1002, week2) || pay(1002, week2+86400) || !pay(1001, week2) || !pay(1001, week2) {
		t.Fatal("gains of week 2")
	}
	if n := queryInt(t, d, "SELECT count FROM user_event_tokens WHERE user_id = 'u1' AND token_id = '48';"); n != 7+400+20 {
		t.Fatalf("tokens 48: %d", n)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_exchange_purchases WHERE shop = 'event-claim';"); n != 3 {
		t.Fatalf("event-claim rows: %d", n)
	}

	// grantEventToken: at least 1; IsKnownEventToken.
	if err := GrantEventToken(ctx, d, id, "61", -3); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, d, "SELECT count FROM user_event_tokens WHERE user_id = 'u1' AND token_id = '61';"); n != 1 {
		t.Fatalf("grantEventToken: %d", n)
	}
	if !IsKnownEventToken("61") || !IsKnownEventToken("0061") || IsKnownEventToken("62") || IsKnownEventToken("x") {
		t.Fatal("IsKnownEventToken")
	}
}

func TestExchangeLoadErrors(t *testing.T) {
	useCache(t, eventCache(t))
	t.Cleanup(func() { resetRotation(); eventOffers = nil })
	dir := t.TempDir()
	// An invalid offer in the image's files stops startup.
	writeArchive(t, dir, "event_exchange.json", `[{"id": "x", "token_id": 61, "price": 1, "limit": 1, "reward_type": 4, "target_id": 404, "quantity": 1}]`)
	if err := LoadEventRotation(dir); err != nil { // file missing: no event
		t.Fatal(err)
	}
	if err := LoadExchangeArchive(dir); err == nil || !strings.Contains(err.Error(), "Invalid event exchange offer: x") {
		t.Fatalf("invalid offer: %v", err)
	}
	// Ids duplicated with the pool.
	writeArchive(t, dir, "event_rotation.json", testRotation)
	writeArchive(t, dir, "event_exchange.json", `[{"id": "48-4-21000", "token_id": 61, "price": 1, "limit": 1, "reward_type": 4, "target_id": 21000}]`)
	if err := LoadEventRotation(dir); err != nil {
		t.Fatal(err)
	}
	if err := LoadExchangeArchive(dir); err == nil {
		t.Fatal("duplicate id accepted")
	}
	// Rotation data errors: startup rejected.
	for _, bad := range []string{
		`{"first_week": "2026-10-27", "grace_seconds": 0, "pool": []}`,
		`{"first_week": "2026-10-26", "grace_seconds": 0, "pool": [{"name": "a", "token": 5, "payouts": [], "offers": []}]}`,
		`{"first_week": "2026-10-26", "grace_seconds": 0, "pool": [{"name": "a", "token": 48, "payouts": [{"mission": 4242, "amount": 1, "mode": "each"}], "offers": []}]}`,
		`{"first_week": "2026-10-26", "grace_seconds": 0, "pool": [{"name": "a", "token": 48, "payouts": [{"mission": 1001, "amount": 1, "mode": "weekly"}], "offers": []}]}`,
		`{"first_week": "2026-10-26", "grace_seconds": 0, "pool": [{"name": "a", "token": 48, "payouts": [], "offers": []}, {"name": "b", "token": 48, "payouts": [], "offers": []}]}`,
	} {
		writeArchive(t, dir, "event_rotation.json", bad)
		if err := LoadEventRotation(dir); err == nil || !strings.HasPrefix(exceptionWhat(err), "event_rotation.json: ") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// Unreadable: logged, no featured event.
	writeArchive(t, dir, "event_rotation.json", `{"first_week": 1}`)
	if err := LoadEventRotation(dir); err != nil || len(gRotation.pool) != 0 {
		t.Fatalf("unreadable: %v", err)
	}
}

func TestGuildExchange(t *testing.T) {
	c := eventCache(t)
	setCacheField(t, c, "guildPointExchangeMst", []packets.GuildPointExchangeMst{
		{ID: 1, Name: "Potion", Price: 10, LimitCount: 5, RewardInfo: packets.StrColonList{"4", "21000", "3"}},
		{ID: 2, Name: "Short", Price: 10, LimitCount: 5, RewardInfo: packets.StrColonList{"4", "21000"}},
		{ID: 3, Name: "Bad", Price: 10, LimitCount: 5, RewardInfo: packets.StrColonList{"4", "x", "1"}},
		{ID: 4, Name: "Absent", Price: 10, LimitCount: 5, RewardInfo: packets.StrColonList{"4", "404", "1"}},
	})
	useCache(t, c)
	freezeClock(t, firstWeekStart)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	offer, ok := GuildExchangeOffer(1)
	if !ok || offer.ID != "1" || offer.Quantity != 3 || offer.Limit != 5 {
		t.Fatalf("offre: %+v %v", offer, ok)
	}
	for _, bad := range []int32{2, 3, 4, 9} {
		if _, ok := GuildExchangeOffer(bad); ok {
			t.Errorf("offer %d accepted", bad)
		}
	}
	exec(t, d, "UPDATE user_info SET guild_tokens = 25 WHERE id = 'u1';")
	tx := noErr(gme.NewTransaction(ctx, d))
	var granted gme.GrantedRewards
	if why := noErr(PurchaseExchange(ctx, tx, id, offer, 2, true, &granted)); why != "" {
		t.Fatal(why)
	}
	if why := noErr(PurchaseExchange(ctx, tx, id, offer, 1, true, &granted)); why != "Not enough Guild Tokens" {
		t.Fatal(why)
	}
	_ = tx.Rollback()
	tx = noErr(gme.NewTransaction(ctx, d))
	_ = noErr(PurchaseExchange(ctx, tx, id, offer, 2, true, &granted))
	tx.Release()
	stock := noErr(LoadGuildExchangeStock(ctx, d, id))
	if len(stock) != 1 || stock[0].ID != 1 || stock[0].Count != 2 || stock[0].TimeLeft != -1 {
		t.Fatalf("stock: %+v", stock)
	}
}
