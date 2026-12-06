package shop

import (
	"slices"
	"strings"
	"testing"
)

// The admin: draft, activation, modification (version), stock, suspension, archiving,
// duplication, categories; every write and every rejection in the log.
func TestOfferAdministration(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.Always = false
	o, err := s.SaveOffer(ctx, admin, 0, 0, in)
	if err != nil || o.State != StateDraft || o.Version != 1 || o.CreatedBy != "admin" {
		t.Fatalf("creation: %+v, %v", o, err)
	}
	// Without a period or "always", activation is rejected.
	_, err = s.SetOfferState(ctx, admin, o.ID, StateActive)
	wantAdmin(t, err, "bad_offer")
	// A period, then activation.
	in.Periods = []Period{{t0 - 10, t0 + 3600}}
	if o, err = s.SaveOffer(ctx, admin, o.ID, 1, in); err != nil || o.Version != 2 || len(o.Periods) != 1 {
		t.Fatalf("edit: %+v, %v", o, err)
	}
	_, err = s.SaveOffer(ctx, admin, o.ID, 1, in)
	wantAdmin(t, err, "stale_version")
	if o, err = s.SetOfferState(ctx, admin, o.ID, StateActive); err != nil || o.State != StateActive {
		t.Fatalf("activation: %+v, %v", o, err)
	}
	_, err = s.SetOfferState(ctx, admin, o.ID, StateActive)
	wantAdmin(t, err, "offer_state")
	// An active offer stays sellable.
	bad := in
	bad.Periods = nil
	_, err = s.SaveOffer(ctx, admin, o.ID, o.Version, bad)
	wantAdmin(t, err, "bad_offer")
	// The stock does not go below sales.
	in.GlobalStock = 5
	if o, err = s.SaveOffer(ctx, admin, o.ID, o.Version, in); err != nil || o.GlobalStock != 5 {
		t.Fatalf("stock: %+v, %v", o, err)
	}
	if _, err := buy(s, "P1", o, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := buy(s, "P2", o, 1); err != nil {
		t.Fatal(err)
	}
	in.GlobalStock = 1
	o, _ = s.Offer(ctx, o.ID)
	_, err = s.SaveOffer(ctx, admin, o.ID, o.Version, in)
	wantAdmin(t, err, "stock_below_sold")
	// Suspension, archiving; an archived offer can no longer be modified; the copy is a draft.
	if o, err = s.SetOfferState(ctx, admin, o.ID, StatePaused); err != nil || o.State != StatePaused {
		t.Fatalf("pause: %+v, %v", o, err)
	}
	if o, err = s.SetOfferState(ctx, admin, o.ID, StateArchived); err != nil || o.State != StateArchived {
		t.Fatalf("archiving: %+v, %v", o, err)
	}
	_, err = s.SaveOffer(ctx, admin, o.ID, o.Version, in)
	wantAdmin(t, err, "offer_state")
	_, err = s.SetOfferState(ctx, admin, o.ID, StateActive)
	wantAdmin(t, err, "offer_state")
	cp, err := s.DuplicateOffer(ctx, admin, o.ID)
	if err != nil || cp.State != StateDraft || cp.Sold != 0 || cp.Version != 1 || cp.TitleEN != o.TitleEN || len(cp.Periods) != 1 {
		t.Fatalf("duplication: %+v, %v", cp, err)
	}
	_, err = s.SetOfferState(ctx, admin, 999, StatePaused)
	wantAdmin(t, err, "offer_not_found")
	_, err = s.SetOfferState(ctx, admin, o.ID, "deleted")
	wantAdmin(t, err, "bad_state")
	all, _ := s.Offers(ctx)
	if len(all) != 2 {
		t.Errorf("offers: %d", len(all))
	}

	// Categories: a native offer requires a category with an image.
	native := basic()
	native.Channels, native.Image = ChannelNative, "banner.png"
	_, problems := s.CheckOffer(ctx, native)
	if len(problems) != 1 || problems[0].Field != "category" {
		t.Errorf("native without category: %v", problems)
	}
	cat, err := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: "Packs", TitleFR: "Packs"})
	if err != nil || cat.State != CategoryDraft {
		t.Fatalf("category: %+v, %v", cat, err)
	}
	native.CategoryID = cat.ID
	if _, problems = s.CheckOffer(ctx, native); len(problems) != 1 || problems[0].Field != "category" {
		t.Errorf("category without image: %v", problems)
	}
	if cat, err = s.SaveCategory(ctx, admin, cat.ID, CategoryInput{TitleEN: "Packs", Image: "cat_01.png", SortOrder: 2}); err != nil || cat.Image != "cat_01.png" {
		t.Fatalf("edited category: %+v, %v", cat, err)
	}
	if _, problems = s.CheckOffer(ctx, native); len(problems) != 0 {
		t.Errorf("valid native: %v", problems)
	}
	_, err = s.SaveCategory(ctx, admin, 0, CategoryInput{})
	wantAdmin(t, err, "bad_category")
	if cat, err = s.SetCategoryState(ctx, admin, cat.ID, CategoryArchived); err != nil || cat.State != CategoryArchived {
		t.Fatalf("archived category: %+v, %v", cat, err)
	}
	if _, problems = s.CheckOffer(ctx, native); len(problems) != 1 {
		t.Errorf("archived category: %v", problems)
	}

	want := []string{"shop.offer.create:ok", "shop.offer.activate:refused", "shop.offer.update:ok",
		"shop.offer.update:refused", "shop.offer.activate:ok", "shop.offer.activate:refused",
		"shop.offer.update:refused", "shop.offer.update:ok", "shop.offer.update:refused",
		"shop.offer.pause:ok", "shop.offer.archive:ok", "shop.offer.update:refused",
		"shop.offer.activate:refused", "shop.offer.duplicate:ok", "shop.offer.pause:refused",
		"shop.category.create:ok", "shop.category.update:ok", "shop.category.create:refused",
		"shop.category.state:ok"}
	if got := auditActions(t, d, "shop.offer"); !slices.Equal(got, want[:15]) {
		t.Errorf("audit of the offers:\n%v\nexpected\n%v", got, want[:15])
	}
	if got := auditActions(t, d, "shop.category"); !slices.Equal(got, want[15:]) {
		t.Errorf("audit of the categories:\n%v\nexpected\n%v", got, want[15:])
	}
}

// Availability: state, periods, category, channel, minimum level, Sandbox mode.
func TestAvailability(t *testing.T) {
	s, _, c := newShop(t)
	in := basic()
	in.Always, in.Periods, in.MinLevel = false, []Period{{t0 + 100, t0 + 200}, {t0 + 1000, t0 + 2000}}, 10
	o := sell(t, s, in)
	visible := func(user, channel string) bool {
		cat, err := s.Catalog(ctx, user, channel)
		if err != nil {
			t.Fatal(err)
		}
		for _, sec := range cat.Sections {
			for _, v := range sec.Offers {
				if v.ID == o.ID {
					return true
				}
			}
		}
		return false
	}
	prepare := func(user string) error {
		_, err := s.Prepare(ctx, user, o.ID, 1, ChannelPage)
		return err
	}
	// Before the first period.
	if visible("P1", ChannelPage) {
		t.Error("visible before its period")
	}
	wantRefusal(t, prepare("P1"), RefuseOutOfPeriod)
	// Within the period.
	c.set(t0 + 150)
	if !visible("P1", ChannelPage) || prepare("P1") != nil {
		t.Errorf("invisible in its period: %v", prepare("P1"))
	}
	// Channel: not sold for native.
	if visible("P1", ChannelNative) {
		t.Error("visible in native")
	}
	_, err := s.Prepare(ctx, "P1", o.ID, 1, ChannelNative)
	wantRefusal(t, err, RefuseChannel)
	// Minimum level.
	if visible("P2", ChannelPage) {
		t.Error("visible below the minimum level")
	}
	if r := wantRefusal(t, prepare("P2"), RefuseLevel); r.N != 10 {
		t.Errorf("level: %+v", r)
	}
	// Sandbox mode: excluded, unless the offer allows it.
	if visible("P3", ChannelPage) {
		t.Error("visible in Sandbox mode")
	}
	wantRefusal(t, prepare("P3"), RefuseSandbox)
	cur, _ := s.Offer(ctx, o.ID)
	in.Sandbox = true
	if _, err := s.SaveOffer(ctx, admin, o.ID, cur.Version, in); err != nil {
		t.Fatal(err)
	}
	if !visible("P3", ChannelPage) {
		t.Error("invisible in Sandbox mode, for an offer that allows it")
	}
	// Between two periods, then within the second, then after.
	c.set(t0 + 500)
	if visible("P1", ChannelPage) {
		t.Error("visible between two periods")
	}
	c.set(t0 + 1999)
	if !visible("P1", ChannelPage) {
		t.Error("invisible in the second period")
	}
	c.set(t0 + 2000)
	if visible("P1", ChannelPage) {
		t.Error("visible after the end")
	}
	// Category: draft (closed), then active.
	c.set(t0 + 150)
	cat, _ := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: "Packs"})
	cur, _ = s.Offer(ctx, o.ID)
	in.CategoryID = cat.ID
	if _, err := s.SaveOffer(ctx, admin, o.ID, cur.Version, in); err != nil {
		t.Fatal(err)
	}
	if visible("P1", ChannelPage) {
		t.Error("visible in a draft category")
	}
	wantRefusal(t, prepare("P1"), RefuseClosed)
	if _, err := s.SetCategoryState(ctx, admin, cat.ID, CategoryActive); err != nil {
		t.Fatal(err)
	}
	full, _ := s.Catalog(ctx, "P1", ChannelPage)
	if len(full.Sections) != 1 || full.Sections[0].Category.ID != cat.ID || full.Sections[0].Offers[0].Period.Start != t0+100 {
		t.Errorf("catalog: %+v", full.Sections)
	}
	// Paused: closed.
	if _, err := s.SetOfferState(ctx, admin, o.ID, StatePaused); err != nil {
		t.Fatal(err)
	}
	if visible("P1", ChannelPage) {
		t.Error("visible while paused")
	}
	wantRefusal(t, prepare("P1"), RefuseClosed)
	// With no active offer: an empty catalog.
	if empty, _ := s.Catalog(ctx, "P1", ChannelPage); !empty.Empty() {
		t.Errorf("catalog without an active offer: %+v", empty)
	}
	_, err = s.Catalog(ctx, "nobody", ChannelPage)
	wantRefusal(t, err, RefusePlayer)
}

// Each cost is debited, and each shortfall rejected without debiting anything.
func TestBuyCosts(t *testing.T) {
	s, d, _ := newShop(t)
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P1', 20000, 7);")
	exec(t, d, "INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ('P1', '3', 40);")
	in := basic()
	in.MaxPerPurchase = 2
	in.Cost = []Line{{Type: CostGems, Count: 10}, {Type: CostZel, Count: 300}, {Type: CostKarma, Count: 20},
		{Type: CostItem, ID: "20000", Count: 3}, {Type: CostGuildTokens, Count: 5}, {Type: CostEventToken, ID: "3", Count: 15}}
	o := sell(t, s, in)
	p, err := buy(s, "P1", o, 2)
	if err != nil {
		t.Fatal(err)
	}
	balances := func() string {
		r := exec(t, d, "SELECT gems, zel, karma, guild_tokens FROM user_info WHERE id = 'P1';").At(0)
		return itoa(r.Int64("gems")) + " " + itoa(r.Int64("zel")) + " " + itoa(r.Int64("karma")) + " " + itoa(r.Int64("guild_tokens")) +
			" " + itoa(one(t, d, "SELECT item_num AS n FROM user_items WHERE user_id = 'P1' AND item_id = 20000;")) +
			" " + itoa(one(t, d, "SELECT count AS n FROM user_event_tokens WHERE user_id = 'P1' AND token_id = '3';"))
	}
	if got := balances(); got != "480 99400 4960 90 1 10" {
		t.Errorf("balances after purchase ×2: %s", got)
	}
	if p.Quantity != 2 || p.Cost[0].Count != 20 || p.Rewards[0].Count != 2000 || len(p.PresentIDs) != 1 {
		t.Errorf("purchase: %+v", p)
	}
	if got := presents(t, d, "P1"); !slices.Equal(got, []string{"3::2000:Shop: Starter pack"}) {
		t.Errorf("gifts: %v", got)
	}
	// Each shortfall: nothing is debited (quantity 1 lacks items: 1 of 3 is left).
	_, err = buy(s, "P1", o, 1)
	if r := wantRefusal(t, err, RefuseNotEnough); r.What != CostItem {
		t.Errorf("shortfall: %+v", r)
	}
	if got := balances(); got != "480 99400 4960 90 1 10" {
		t.Errorf("balances after rejection: %s", got)
	}
	for _, c := range []struct {
		line Line
		what string
	}{
		{Line{Type: CostGems, Count: 9999}, CostGems},
		{Line{Type: CostZel, Count: 200000}, CostZel},
		{Line{Type: CostKarma, Count: 6000}, CostKarma},
		{Line{Type: CostGuildTokens, Count: 1000}, CostGuildTokens},
		{Line{Type: CostItem, ID: "20001", Count: 1}, CostItem},
		{Line{Type: CostEventToken, ID: "4", Count: 1}, CostEventToken},
	} {
		in := basic()
		in.Cost = []Line{c.line}
		o := sell(t, s, in)
		_, err := buy(s, "P1", o, 1)
		if r := wantRefusal(t, err, RefuseNotEnough); r.What != c.what {
			t.Errorf("%s: %+v", c.what, r)
		}
		if _, err := s.Prepare(ctx, "P1", o.ID, 1, ChannelPage); AsRefusal(err) == nil || AsRefusal(err).What != c.what {
			t.Errorf("Prepare %s: %v", c.what, err)
		}
	}
	if got := balances(); got != "480 99400 4960 90 1 10" {
		t.Errorf("balances after the rejections: %s", got)
	}
	// Quantity out of bounds.
	_, err = buy(s, "P1", o, 3)
	if r := wantRefusal(t, err, RefuseQuantity); r.N != 2 {
		t.Errorf("quantity: %+v", r)
	}
	// Free: nothing is debited.
	free := sell(t, s, basic())
	if _, err := buy(s, "P2", free, 1); err != nil {
		t.Fatal(err)
	}
	if gems(t, d, "P2") != 50 {
		t.Error("free: gems debited")
	}
}

// Deliveries: one gift per content (one unit per gift), the text "Shop: <title>" in the
// player's language, the gem cap (pending gifts included).
func TestBuyDeliveries(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.Rewards = []Line{{Type: "gems", Count: 100}, {Type: "unit", ID: "10011", Count: 2, Param: 7},
		{Type: "item", ID: "20000", Count: 5}, {Type: "karma", Count: 50}, {Type: "summon_ticket", Count: 3}}
	o := sell(t, s, in)
	exec(t, d, "INSERT INTO player_languages (user_id, lang, updated_at) VALUES ('P2', 'fr', 0);")
	if _, err := buy(s, "P1", o, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := buy(s, "P2", o, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{"8::100:Shop: Starter pack", "6:10011:1:Shop: Starter pack", "6:10011:1:Shop: Starter pack",
		"4:20000:5:Shop: Starter pack", "11::50:Shop: Starter pack", "8000::3:Shop: Starter pack"}
	if got := presents(t, d, "P1"); !slices.Equal(got, want) {
		t.Errorf("gifts:\n%v\nexpected\n%v", got, want)
	}
	if got := presents(t, d, "P2"); len(got) != 6 || got[0] != "8::100:Shop: Pack de départ" {
		t.Errorf("gifts in French: %v", got)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1' AND present_type = 6 AND unit_extra_skill = 7;"); n != 2 {
		t.Errorf("skill carried: %d", n)
	}
	// Cap: 500 gems + 100 + 9,400 pending + 100 > 9,999.
	exec(t, d, "INSERT INTO user_presents (user_id, present_type, target_cnt) VALUES ('P1', 8, 9400);")
	_, err := s.Prepare(ctx, "P1", o.ID, 1, ChannelPage)
	wantRefusal(t, err, RefuseTooManyGems)
	_, err = buy(s, "P1", o, 1)
	wantRefusal(t, err, RefuseTooManyGems)
	// A claimed gem gift no longer counts as pending.
	exec(t, d, "UPDATE user_presents SET is_receipt = 1 WHERE user_id = 'P1' AND target_cnt = 9400;")
	if _, err := buy(s, "P1", o, 1); err != nil {
		t.Fatalf("after claim: %v", err)
	}
	// A gem cost counts before the cap: 9,950 gems, cost 100, received 120: 9,970.
	exec(t, d, "UPDATE user_info SET gems = 9950 WHERE id = 'P2';")
	exec(t, d, "UPDATE user_presents SET is_receipt = 1 WHERE user_id = 'P2';")
	swap := basic()
	swap.Rewards, swap.Cost = []Line{{Type: "gems", Count: 120}}, []Line{{Type: CostGems, Count: 100}}
	if _, err := buy(s, "P2", sell(t, s, swap), 1); err != nil {
		t.Fatalf("gems for gems: %v", err)
	}
	// The audit log: one purchase per player, actor "player".
	rows := exec(t, d, "SELECT actor_kind, actor_id, target_id FROM admin_audit_log WHERE action = 'shop.purchase.buy' ORDER BY id;")
	if rows.Len() != 4 || rows.At(0).String("actor_kind") != "player" || rows.At(0).String("actor_id") != "P1" || rows.At(1).String("target_id") != "P2" {
		t.Errorf("audit of the purchases: %d lines", rows.Len())
	}
}

// Expansions apply directly, within the ShopUse caps.
func TestBuyExpansions(t *testing.T) {
	c := withOracle(t)
	s, d, _ := newShop(t)
	defines := c.InitializeResp().Defines
	unitCap := int64(int32(defines.MaxUnitCount)) - 400
	// Level 100: 50 friend slots to buy (add_friend_count; 0 at level 50).
	exec(t, d, "UPDATE user_info SET level = 100 WHERE id = 'P1';")
	in := basic()
	in.Rewards = []Line{{Type: ExpandUnitBox, Count: 20}, {Type: ExpandItemBox, Count: 30}, {Type: ExpandFriends, Count: 5}}
	o := sell(t, s, in)
	p, err := buy(s, "P1", o, 1)
	if err != nil {
		t.Fatal(err)
	}
	r := exec(t, d, "SELECT max_unit_count, max_warehouse_count, max_friend_count FROM user_info WHERE id = 'P1';").At(0)
	if r.Int64("max_unit_count") != 20 || r.Int64("max_warehouse_count") != 30 || r.Int64("max_friend_count") != 5 || len(p.PresentIDs) != 0 || len(p.Applied()) != 3 {
		t.Errorf("expansions: %d %d %d, purchase %+v", r.Int64("max_unit_count"), r.Int64("max_warehouse_count"), r.Int64("max_friend_count"), p)
	}
	// At the unit cap: rejected, nothing is applied.
	exec(t, d, "UPDATE user_info SET max_unit_count = $1 WHERE id = 'P1';", unitCap-10)
	_, err = buy(s, "P1", o, 1)
	if r := wantRefusal(t, err, RefuseExpansionCap); r.What != ExpandUnitBox {
		t.Errorf("cap: %+v", r)
	}
	if n := one(t, d, "SELECT max_warehouse_count AS n FROM user_info WHERE id = 'P1';"); n != 30 {
		t.Errorf("cancellation: %d item slots", n)
	}
	// Friend slots: bounded by the level (P2, level 5).
	friends := basic()
	friends.Rewards = []Line{{Type: ExpandFriends, Count: 100}}
	_, err = buy(s, "P2", sell(t, s, friends), 1)
	wantRefusal(t, err, RefuseExpansionCap)
}

// Unit cost: guards (squad, trial, Grand Quest, favorite, bond), exact number and species,
// spheres returned to item storage, units deleted and not given back on refund.
func TestBuyWithUnits(t *testing.T) {
	s, d, _ := newShop(t)
	free1, free2 := addUnit(t, d, "P1", 10011, false), addUnit(t, d, "P1", 10011, false)
	inDeck, favorite := addUnit(t, d, "P1", 10011, false), addUnit(t, d, "P1", 10011, true)
	bonded, trial, other := addUnit(t, d, "P1", 10011, false), addUnit(t, d, "P1", 10011, false), addUnit(t, d, "P1", 20011, false)
	stranger := addUnit(t, d, "P1", 20011, false)
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('P1', $1, 1, 0, 0, 0);", inDeck)
	exec(t, d, "INSERT INTO user_unit_dbb (user_id, user_unit_id, bonded_user_unit_id, dbb_id) VALUES ('P1', $1, $2, 'x');", other, bonded)
	exec(t, d, "INSERT INTO user_trial_decks (user_id, user_unit_id, deck_num, member_type, disp_order) VALUES ('P1', $1, 0, 1, 1);", trial)
	exec(t, d, "UPDATE user_units SET eqip_item_id = 30001, eqip_item_frame_id = 1 WHERE user_unit_id = $1;", free1)
	in := basic()
	in.Cost = []Line{{Type: CostUnit, ID: "10011", Count: 2}}
	o := sell(t, s, in)
	q, err := s.Prepare(ctx, "P1", o.ID, 1, ChannelPage)
	if err != nil || len(q.Units) != 1 || len(q.Units[0].Units) != 2 || q.Units[0].Units[0].UserUnitID != free1 {
		t.Fatalf("units offered: %+v, %v", q.Units, err)
	}
	for _, c := range []struct {
		units []int64
		code  string
	}{
		{[]int64{free1}, RefuseUnitChoice},
		{[]int64{free1, free1}, RefuseUnitChoice},
		{[]int64{free1, stranger}, RefuseUnitChoice},
		{[]int64{free1, other}, RefuseUnitProtected},
		{[]int64{free1, inDeck}, RefuseUnitProtected},
		{[]int64{free1, favorite}, RefuseUnitProtected},
		{[]int64{free1, bonded}, RefuseUnitProtected},
		{[]int64{free1, trial}, RefuseUnitProtected},
		{[]int64{free1, 99999}, RefuseUnitProtected},
	} {
		_, err := buy(s, "P1", o, 1, c.units...)
		wantRefusal(t, err, c.code)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = 'P1';"); n != 8 {
		t.Fatalf("units after the rejections: %d", n)
	}
	p, err := buy(s, "P1", o, 1, free1, free2)
	if err != nil {
		t.Fatal(err)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_unit_id IN ($1, $2);", free1, free2); n != 0 {
		t.Errorf("consumed units still there: %d", n)
	}
	if n := one(t, d, "SELECT item_num AS n FROM user_items WHERE user_id = 'P1' AND item_id = 30001;"); n != 1 {
		t.Errorf("sphere given back: %d", n)
	}
	if len(p.ConsumedUnits) != 2 || p.ConsumedUnits[0].UserUnitID != free1 || p.ConsumedUnits[0].UnitID != 10011 {
		t.Errorf("consumed units: %+v", p.ConsumedUnits)
	}
	// Not enough free units anymore.
	_, err = s.Prepare(ctx, "P1", o.ID, 1, ChannelPage)
	if r := wantRefusal(t, err, RefuseNotEnough); r.What != CostUnit {
		t.Errorf("Prepare: %+v", r)
	}
	// Native does not accept units.
	_, err = s.Buy(ctx, BuyRequest{UserID: "P1", OfferID: o.ID, Version: o.Version, Channel: ChannelNative, RequestKey: key(), Units: []int64{free1}})
	wantRefusal(t, err, RefuseBadRequest)
	// Refund: the units do not come back.
	if _, err := s.Refund(ctx, admin, p.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = 'P1';"); n != 6 {
		t.Errorf("units after refund: %d", n)
	}
}

// The per-player limit and its renewals; the global stock.
func TestLimitsAndStock(t *testing.T) {
	s, d, c := newShop(t)
	for _, reset := range []string{ResetNever, ResetPeriod, ResetDaily, ResetWeekly} {
		c.set(t0)
		in := basic()
		in.PlayerLimit, in.LimitReset, in.MaxPerPurchase = 2, reset, 2
		in.Always, in.Periods = false, []Period{{t0 - 10, t0 + 30*86400}, {t0 + 40*86400, t0 + 50*86400}}
		o := sell(t, s, in)
		if _, err := buy(s, "P1", o, 2); err != nil {
			t.Fatalf("%s: %v", reset, err)
		}
		_, err := buy(s, "P1", o, 1)
		r := wantRefusal(t, err, RefuseLimit)
		q, _ := s.Prepare(ctx, "P1", o.ID, 1, ChannelPage)
		if q.View.PlayerLeft != 0 || q.View.Blocked == nil || q.View.Blocked.Code != RefuseLimit {
			t.Errorf("%s: view %+v", reset, q.View)
		}
		// Another player is not affected.
		if _, err := buy(s, "P2", o, 1); err != nil {
			t.Errorf("%s: other player: %v", reset, err)
		}
		next := map[string]int64{ResetNever: 0, ResetPeriod: t0 + 40*86400, ResetDaily: nextDay(t0), ResetWeekly: nextWeek(t0)}[reset]
		if r.RenewsAt != next {
			t.Errorf("%s: renewal %d, expected %d", reset, r.RenewsAt, next)
		}
		// The next day, then the next week, then the next period.
		for _, step := range []struct {
			at int64
			ok bool
		}{
			{nextDay(t0), reset == ResetDaily},
			{nextWeek(t0), reset == ResetDaily || reset == ResetWeekly},
			{t0 + 40*86400, reset != ResetNever},
		} {
			c.set(step.at)
			_, err := buy(s, "P1", o, 1)
			if (err == nil) != step.ok {
				t.Errorf("%s at %d: %v (purchase expected: %v)", reset, step.at, err, step.ok)
			}
			if err == nil {
				// Reset: the window is emptied for the next step.
				exec(t, d, "DELETE FROM shop_player_counts WHERE offer_id = $1 AND user_id = 'P1' AND window_key = $2;", o.ID, o.WindowKey(step.at))
			}
		}
	}
	// Global stock: 3, quantity included; "N left in total".
	c.set(t0)
	in := basic()
	in.GlobalStock, in.MaxPerPurchase = 3, 2
	o := sell(t, s, in)
	if _, err := buy(s, "P1", o, 2); err != nil {
		t.Fatal(err)
	}
	_, err := buy(s, "P2", o, 2)
	wantRefusal(t, err, RefuseSoldOut)
	q, err := s.Prepare(ctx, "P2", o.ID, 1, ChannelPage)
	if err != nil || q.View.StockLeft != 1 || q.View.Left != 1 || q.View.PlayerLeft != Unlimited {
		t.Errorf("stock left: %+v, %v", q.View, err)
	}
	if _, err := buy(s, "P2", o, 1); err != nil {
		t.Fatal(err)
	}
	_, err = buy(s, "P1", o, 1)
	wantRefusal(t, err, RefuseSoldOut)
	cur, _ := s.Offer(ctx, o.ID)
	if cur.Sold != 3 {
		t.Errorf("sales: %d", cur.Sold)
	}
	cat, _ := s.Catalog(ctx, "P1", ChannelPage)
	for _, sec := range cat.Sections {
		for _, v := range sec.Offers {
			if v.ID == o.ID && (v.Blocked == nil || v.Blocked.Code != RefuseSoldOut || v.StockLeft != 0) {
				t.Errorf("sold out in the catalog: %+v", v)
			}
		}
	}
}

// The version: a purchase prepared on a stale version is rejected.
func TestStaleVersion(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.Cost = []Line{{Type: CostGems, Count: 10}}
	o := sell(t, s, in)
	q, err := s.Prepare(ctx, "P1", o.ID, 1, ChannelPage)
	if err != nil {
		t.Fatal(err)
	}
	in.Cost = []Line{{Type: CostGems, Count: 400}}
	if _, err := s.SaveOffer(ctx, admin, o.ID, q.View.Version, in); err != nil {
		t.Fatal(err)
	}
	_, err = s.Buy(ctx, BuyRequest{UserID: "P1", OfferID: o.ID, Version: q.View.Version, Channel: ChannelPage, RequestKey: key()})
	wantRefusal(t, err, RefuseChanged)
	if gems(t, d, "P1") != 500 {
		t.Error("gems debited despite the stale version")
	}
	// Malformed requests.
	for _, req := range []BuyRequest{
		{UserID: "P1", OfferID: o.ID, Version: 2, Channel: ChannelPage, RequestKey: ""},
		{UserID: "P1", OfferID: o.ID, Version: 2, Channel: ChannelPage, RequestKey: "a b"},
		{UserID: "P1", OfferID: o.ID, Version: 2, Channel: "mail", RequestKey: key()},
	} {
		_, err := s.Buy(ctx, req)
		wantRefusal(t, err, RefuseBadRequest)
	}
	_, err = s.Buy(ctx, BuyRequest{UserID: "nobody", OfferID: o.ID, Version: 2, Channel: ChannelPage, RequestKey: key()})
	wantRefusal(t, err, RefusePlayer)
	_, err = s.Buy(ctx, BuyRequest{UserID: "P1", OfferID: 999, Version: 1, Channel: ChannelPage, RequestKey: key()})
	wantRefusal(t, err, RefuseNoOffer)
}

// Replay: the same token debits and delivers only once, and returns the original purchase.
func TestReplay(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.Cost = []Line{{Type: CostGems, Count: 10}}
	o := sell(t, s, in)
	req := BuyRequest{UserID: "P1", OfferID: o.ID, Version: o.Version, Channel: ChannelPage, RequestKey: NewRequestKey()}
	first, err := s.Buy(ctx, req)
	if err != nil || first.Replayed {
		t.Fatalf("first purchase: %+v, %v", first, err)
	}
	again, err := s.Buy(ctx, req)
	if err != nil || !again.Replayed || again.ID != first.ID || !slices.Equal(again.PresentIDs, first.PresentIDs) {
		t.Fatalf("replay: %+v, %v", again, err)
	}
	// Same token for another offer: the original purchase, nothing more.
	other := sell(t, s, in)
	req.OfferID, req.Version = other.ID, other.Version
	if p, err := s.Buy(ctx, req); err != nil || !p.Replayed || p.OfferID != o.ID {
		t.Fatalf("replay on another offer: %+v, %v", p, err)
	}
	// The same token for another player is another purchase.
	req.UserID = "P2"
	if p, err := s.Buy(ctx, req); err != nil || p.Replayed {
		t.Fatalf("other player: %+v, %v", p, err)
	}
	if g := gems(t, d, "P1"); g != 490 {
		t.Errorf("gems: %d, 490 expected", g)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1';"); n != 1 {
		t.Errorf("gifts: %d", n)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM shop_purchases;"); n != 2 {
		t.Errorf("purchases: %d", n)
	}
	// Native: "native:" + RequestTag.
	if NativeRequestKey("abc") != "native:abc" || !ValidRequestKey(NativeRequestKey("abc")) || len(NewRequestKey()) != 32 {
		t.Error("tokens")
	}
}

// Refund: only if nothing is claimed; gifts removed, costs returned as gifts, stock and
// limit given back; rejections audited.
func TestRefund(t *testing.T) {
	s, d, _ := newShop(t)
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P1', 20000, 5);")
	in := basic()
	in.PlayerLimit, in.GlobalStock = 1, 10
	in.Cost = []Line{{Type: CostGems, Count: 30}, {Type: CostZel, Count: 500}, {Type: CostItem, ID: "20000", Count: 2}}
	o := sell(t, s, in)
	p, err := buy(s, "P1", o, 1)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Refund(ctx, admin, p.ID, "typing error")
	if err != nil || r.State != PurchaseRefunded || r.RefundedBy != "admin" || len(r.RefundPresentIDs) != 3 {
		t.Fatalf("refund: %+v, %v", r, err)
	}
	want := []string{"8::30:Shop refund: Starter pack", "3::500:Shop refund: Starter pack", "4:20000:2:Shop refund: Starter pack"}
	if got := presents(t, d, "P1"); !slices.Equal(got, want) {
		t.Errorf("gifts after refund:\n%v\nexpected\n%v", got, want)
	}
	cur, _ := s.Offer(ctx, o.ID)
	if cur.Sold != 0 || one(t, d, "SELECT count AS n FROM shop_player_counts WHERE offer_id = $1 AND user_id = 'P1';", o.ID) != 0 {
		t.Errorf("stock or limit not given back: %d sales", cur.Sold)
	}
	// Limit given back: the player can buy again.
	p2, err := buy(s, "P1", o, 1)
	if err != nil {
		t.Fatalf("purchase again: %v", err)
	}
	_, err = s.Refund(ctx, admin, p.ID, "")
	wantAdmin(t, err, "already_refunded")
	// A claimed gift: no more refund.
	exec(t, d, "UPDATE user_presents SET is_receipt = 1 WHERE present_id = $1;", p2.PresentIDs[0])
	_, err = s.Refund(ctx, admin, p2.ID, "")
	wantAdmin(t, err, "already_claimed")
	_, err = s.Refund(ctx, admin, 999, "")
	wantAdmin(t, err, "purchase_not_found")
	// A gift removed by hand does not block the refund.
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P2', 20000, 2);")
	p3, err := buy(s, "P2", o, 1)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "DELETE FROM user_presents WHERE present_id = $1;", p3.PresentIDs[0])
	if _, err := s.Refund(ctx, admin, p3.ID, ""); err != nil {
		t.Errorf("gift already removed: %v", err)
	}
	got := auditActions(t, d, "shop.purchase.refund")
	if len(got) < 4 || got[0] != "shop.purchase.refund:ok" || got[1] != "shop.purchase.refund:refused" {
		t.Errorf("audit of the refunds: %v", got)
	}
	rows := exec(t, d, "SELECT target_kind, target_id FROM admin_audit_log WHERE action = 'shop.purchase.refund' ORDER BY id;")
	if rows.At(0).String("target_kind") != "player" || rows.At(0).String("target_id") != "P1" {
		t.Errorf("target of the refund: %s %s", rows.At(0).String("target_kind"), rows.At(0).String("target_id"))
	}
	if !strings.Contains(exec(t, d, "SELECT after_json FROM admin_audit_log WHERE action = 'shop.purchase.refund' ORDER BY id;").At(0).String("after_json"), "typing error") {
		t.Error("reason missing from the audit")
	}
}

// The statistics and the purchase log.
func TestStats(t *testing.T) {
	s, d, c := newShop(t)
	in := basic()
	in.MaxPerPurchase = 3
	in.Rewards = []Line{{Type: "gems", Count: 5}, {Type: "zel", Count: 100}}
	in.Cost = []Line{{Type: CostZel, Count: 10}}
	in.PlayerLimit = 10
	o := sell(t, s, in)
	p1, _ := buy(s, "P1", o, 2)
	c.add(86400)
	p2, _ := buy(s, "P2", o, 1)
	_, _ = buy(s, "P1", o, 1)
	exec(t, d, "UPDATE user_presents SET is_receipt = 1 WHERE present_id = $1;", p1.PresentIDs[0])
	if _, err := s.Refund(ctx, admin, p2.ID, ""); err != nil {
		t.Fatal(err)
	}
	st, err := s.OfferStats(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Purchases != 2 || st.Quantity != 3 || st.Buyers != 1 || st.Refunds != 1 || st.Spent["zel"] != 30 ||
		st.Given["gems"] != 15 || st.PresentsClaimed != 1 || st.PresentsPending != 3 || st.StockLeft != Unlimited || st.Sold != 3 {
		t.Errorf("statistics: %+v", st)
	}
	days, err := s.DailyStats(ctx, t0-86400, t0+10*86400)
	if err != nil || len(days) != 2 || days[0].GemsGiven != 10 || days[1].Purchases != 1 || days[1].GemsGiven != 5 {
		t.Errorf("per day: %+v, %v", days, err)
	}
	list, err := s.Purchases(ctx, PurchaseFilter{UserID: "P1"})
	if err != nil || len(list) != 2 || list[0].ID < list[1].ID {
		t.Errorf("player's log: %+v, %v", list, err)
	}
	if n, _ := s.CountPurchases(ctx, PurchaseFilter{State: PurchaseRefunded}); n != 1 {
		t.Errorf("refunded: %d", n)
	}
	if list, _ := s.Purchases(ctx, PurchaseFilter{OfferID: o.ID, From: t0 + 3600}); len(list) != 2 {
		t.Errorf("since: %d", len(list))
	}
}
