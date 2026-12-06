package gme

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

func TestWantedGiftIDs(t *testing.T) {
	catalogue := []packets.GiftItemMst{{ID: 100}, {ID: 200}, {ID: 300}, {ID: 400}}
	for _, c := range []struct {
		want string
		ids  []int32
	}{
		{"", nil},
		{"100,200,300", []int32{100, 200, 300}},
		{" 200, 100", []int32{200, 100}},                    // leading whitespace skipped
		{"0,0,300,400", []int32{300}},                       // two empty slots, then 300; 400 has no room left
		{"999,100,999,200,300,400", []int32{100, 200, 300}}, // outside the catalogue: dropped, the next one moves up
		{"100,100,200,300", []int32{100, 200}},              // a gift in two slots counts once
		{"100abc,x,300", []int32{100, 300}},                 // StrToInt: digits up to the first non-digit; "x" empty
		{"99999999999,200", []int32{200}},                   // outside int32: dropped without taking a slot
		{"+200,300", []int32{300}},                          // "+": empty slot
	} {
		if got := wantedGiftIDs(catalogue, c.want); !reflect.DeepEqual(got, c.ids) {
			t.Errorf("wantedGiftIDs(%q) = %v, want %v", c.want, got, c.ids)
		}
	}
}

func TestParseGiftSends(t *testing.T) {
	got := ParseGiftSends(" A:100 ,B:x,:5,C:,D:0,A:200,E:F:300,G:-1, H:7")
	want := []GiftSend{{"A", 100}, {"E:F", 300}, {"H", 7}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseGiftSends = %+v", got)
	}
	long := ""
	for range 250 {
		long += "u" + itoa(len(long)) + ":1,"
	}
	if n := len(ParseGiftSends(long)); n != KMaxGiftSendsPerRequest {
		t.Errorf("%d pairs read, at most %d", n, KMaxGiftSendsPerRequest)
	}
}

func TestGiftInboxSendClaim(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	a := insertUser(t, d, "A", "GA", 1)
	b := insertUser(t, d, "B", "GB", 1)
	exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec) VALUES ('A', 10011, 1, 5, 1, 1, 1, 1);")
	exec(t, d, "UPDATE server_state SET value = 0;") // shift independent of the test's time
	if err := LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	freezeClock(t, utc(2026, 11, 7, 12, 0, 0))
	catalogue := theCache().UserInfoResp().Gift

	// The simulated gift of the day, created once.
	inbox, err := LoadGiftInbox(ctx, d, b)
	if err != nil || len(inbox) != 1 {
		t.Fatalf("inbox = %+v, %v", inbox, err)
	}
	g := inbox[0]
	if g.UserIDFrom != KGiftSenderID || g.HandleName != KGiftSenderName || g.GiftDate != "2026-11-07 00:00:00" ||
		int32(g.GiftID) != rollGift(catalogue, "", "B", "2026-11-07") || g.RecieveFlg != 0 {
		t.Errorf("simulated gift = %+v", g)
	}
	if again, _ := LoadGiftInbox(ctx, d, b); len(again) != 1 {
		t.Error("the daily gift must be created only once")
	}

	// A sends to B: only between real friends.
	sends := []GiftSend{{"B", int32(catalogue[0].ID)}, {"A", int32(catalogue[0].ID)}, {"nobody", 100}}
	if n, err := SendGifts(ctx, d, a, sends); err != nil || n != 0 {
		t.Errorf("without friendship: %d, %v", n, err)
	}
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, created_at) VALUES ('A', 'B', 1, 0), ('B', 'A', 1, 0);")
	if n, err := SendGifts(ctx, d, a, sends); err != nil || n != 1 {
		t.Errorf("between friends: %d, %v", n, err)
	}
	if n, _ := SendGifts(ctx, d, a, sends); n != 0 {
		t.Error("once per day")
	}
	inbox, _ = LoadGiftInbox(ctx, d, b)
	if len(inbox) != 2 || inbox[1].UserIDFrom != "A" || inbox[1].HandleName != "name-A" || inbox[1].UnitID != 10011 {
		t.Errorf("B's inbox = %+v", inbox)
	}
	sent, _ := LoadGiftInbox(ctx, d, a)
	last := sent[len(sent)-1]
	if last.UserIDTo != "B" || last.RecieveFlg != 1 || last.UnitID != 10011 {
		t.Errorf("sent by A = %+v", last)
	}

	// B claims both: each type pays in the right place, only once.
	ids := itoa(int32(inbox[0].GiftIdentifyID)) + ", " + itoa(int32(inbox[1].GiftIdentifyID)) + ",x,," + itoa(int32(inbox[0].GiftIdentifyID))
	before := exec(t, d, "SELECT zel, karma, friend_points FROM user_info WHERE id = 'B';").At(0)
	paid, err := ClaimGifts(ctx, d, b, ids)
	if err != nil || paid != 2 {
		t.Fatalf("ClaimGifts = %d, %v", paid, err)
	}
	after := exec(t, d, "SELECT zel, karma, friend_points FROM user_info WHERE id = 'B';").At(0)
	var zel, karma, honor int64
	for _, gift := range inbox {
		item := giftItem(catalogue, int32(gift.GiftID))
		switch item.Type {
		case 1:
			zel += int64(item.Possession)
		case 2:
			honor += int64(item.Possession)
		case 4:
			karma += int64(item.Possession)
		case 3:
			if n := exec(t, d, "SELECT item_num FROM user_items WHERE user_id = 'B' AND item_id = $1;", int32(item.ItemID)).At(0).Int32("item_num"); n < int32(item.Possession) {
				t.Errorf("item %d: %d", item.ItemID, n)
			}
		}
	}
	if after.Int64("zel")-before.Int64("zel") != zel || after.Int64("karma")-before.Int64("karma") != karma ||
		after.Int64("friend_points")-before.Int64("friend_points") != honor {
		t.Error("gift payout")
	}
	if paid, _ := ClaimGifts(ctx, d, b, ids); paid != 0 {
		t.Error("idempotent claim")
	}
	if inbox, _ := LoadGiftInbox(ctx, d, b); len(inbox) != 0 {
		t.Errorf("empty inbox expected: %+v", inbox)
	}
	if !slices.ContainsFunc(catalogue, func(g packets.GiftItemMst) bool { return g.Type >= 1 && g.Type <= 4 }) {
		t.Error("catalog with no known type")
	}
}

func TestPadWantGift(t *testing.T) {
	useOracle(t)
	for _, c := range []struct{ in, want string }{
		{"", "100,200,300"},
		{"300", "300,100,200"},
		{"450, 300 ,999,450", "450,300,100"},
		{"abc", "100,200,300"},
	} {
		if got := PadWantGift(c.in); got != c.want {
			t.Errorf("PadWantGift(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	useCache(t, nil)
	if PadWantGift("x") != "x" {
		t.Error("without catalog: the value as is")
	}
}

// countingDB counts the queries sent to a database.
type countingDB struct {
	db.Database
	n int
}

func (c *countingDB) Exec(ctx context.Context, query string, args ...any) (db.Result, error) {
	c.n++
	return c.Database.Exec(ctx, query, args...)
}

// Intended deviation (E5): ClaimGifts touches only the player's pending gifts, once
// each. The C++ server made one UPDATE per piece of the list (500,000 for 1 MiB), inside the
// FixGiftInfo transaction.
func TestClaimGiftsPendingOnly(t *testing.T) {
	c := cache.New()
	useCache(t, c)
	c.UserInfoResp().Gift = []packets.GiftItemMst{{ID: 1, Type: 1, Possession: 300}}
	d := newTestDB(t)
	b := insertUser(t, d, "B", "GB", 1)
	insertUser(t, d, "A", "GA", 1)
	gift := func(user string, received int) string {
		return itoa(exec(t, d, "INSERT INTO user_gifts (user_id, from_user_id, gift_id, day, received)"+
			" VALUES ($1, 'X', 1, '2026-11-08', $2) RETURNING id;", user, received).At(0).Int64("id"))
	}
	mine := []string{gift("B", 0), gift("B", 0), gift("B", 0)}
	other, done := gift("A", 0), gift("B", 1)

	ids := strings.Repeat(strings.Join(mine, ",")+",", 20000) + other + "," + done + ",0,-4,x," +
		strings.Repeat("999999,", 10000)
	counted := &countingDB{Database: d}
	paid, err := ClaimGifts(ctx, counted, b, ids)
	if err != nil || paid != 3 {
		t.Fatalf("ClaimGifts = %d, %v", paid, err)
	}
	if zel := exec(t, d, "SELECT zel FROM user_info WHERE id = 'B';").At(0).Int64("zel"); zel != 900 {
		t.Fatalf("zel of B: %d", zel)
	}
	if exec(t, d, "SELECT received FROM user_gifts WHERE id = $1;", other).At(0).Int32("received") != 0 {
		t.Fatal("A's gift was claimed by B")
	}
	// One read of the pending gifts, then three queries per paid gift (the C++ server
	// sent one UPDATE per piece: more than 70,000 queries).
	if counted.n != 1+3*3 {
		t.Fatalf("%d queries, 10 expected", counted.n)
	}
	if paid, _ := ClaimGifts(ctx, d, b, ids); paid != 0 {
		t.Error("idempotent claim")
	}
}

// PadWantGift stops at the first three valid wishes: same result as the full
// scan of the C++ server (E6).
func TestPadWantGiftStopsAtThree(t *testing.T) {
	c := cache.New()
	useCache(t, c)
	c.UserInfoResp().Gift = []packets.GiftItemMst{{ID: 100}, {ID: 200}, {ID: 300}, {ID: 400}}
	for _, tc := range []struct{ in, want string }{
		{"400,300,200," + strings.Repeat("abc,", 300000), "400,300,200"},
		{"x,400,y,300,400,z,200,100", "400,300,200"},
		{"400", "400,100,200"},
		{strings.Repeat("abc,", 1000) + "300", "300,100,200"},
	} {
		if got := PadWantGift(tc.in); got != tc.want {
			t.Errorf("PadWantGift(%.30q…) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
