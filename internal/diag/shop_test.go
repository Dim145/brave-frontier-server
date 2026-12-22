package diag

import (
	"slices"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
	"bfserver/internal/shop"
)

// An offer read next to the others, the reasons to look twice, and the shop in the queue.
func TestShopReview(t *testing.T) {
	e := newFixture(t)
	snap := catalog.Build(catalog.Sources{Items: []packets.ItemMst{{ID: 20000, Name: "Cure", SellPrice: 500}}})
	e.cfg.Catalog = func() *catalog.Snapshot { return snap }
	e.s = New(e.cfg)
	sh := shop.New(shop.Options{DB: e.d, Log: quiet})
	gems := func(n int64) []shop.Line { return []shop.Line{{Type: "gems", Count: n}} }
	zel := func(n int64) []shop.Line { return []shop.Line{{Type: "zel", Count: n}} }
	save := func(in shop.OfferInput, state string) shop.Offer {
		t.Helper()
		o, err := sh.SaveOffer(ctx, actor, 0, 0, in)
		if err == nil && state != shop.StateDraft {
			o, err = sh.SetOfferState(ctx, actor, o.ID, state)
		}
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	points := func(in shop.OfferInput) OfferReview {
		t.Helper()
		r, err := e.s.OfferReview(ctx, shop.Offer{OfferInput: in}, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	base := shop.OfferInput{TitleEN: "Pack", Rewards: gems(5), Cost: zel(10000), PlayerLimit: 1, Always: true}
	if r := points(base); len(r.Points) != 0 || r.Value.Compared != 0 {
		t.Errorf("alone in the shop: %v %+v", codes(r.Points), r.Value)
	}
	save(base, shop.StateActive)
	if r := points(base); len(r.Points) != 0 || r.Value.Factor != 1 || r.Value.Compared != 1 {
		t.Errorf("same price: %v %+v", codes(r.Points), r.Value)
	}
	with := func(change func(*shop.OfferInput)) shop.OfferInput {
		in := base
		change(&in)
		return in
	}
	for _, c := range []struct {
		name string
		in   shop.OfferInput
		want []string
	}{
		{"three times more", with(func(o *shop.OfferInput) { o.Rewards = gems(15) }), []string{"offer.generous"}},
		{"a fifth", with(func(o *shop.OfferInput) { o.Rewards = gems(1) }), []string{"offer.stingy"}},
		{"free for all", with(func(o *shop.OfferInput) { o.Cost, o.PlayerLimit = nil, 0 }), []string{"offer.free_unlimited"}},
		{"free once", with(func(o *shop.OfferInput) { o.Cost = nil }), []string{"offer.free"}},
		{"gems for fewer gems", with(func(o *shop.OfferInput) { o.Cost, o.PlayerLimit = gems(3), 0 }), []string{"offer.profit"}},
		{"resold in the game", with(func(o *shop.OfferInput) {
			o.Rewards, o.Cost = []shop.Line{{Type: "item", ID: "20000", Count: 10}}, zel(4000)
		}), []string{"offer.profit"}},
		{"no date", with(func(o *shop.OfferInput) { o.Always = false }), []string{"offer.no_period"}},
		{"over", with(func(o *shop.OfferInput) {
			o.Always, o.Periods = false, []shop.Period{{Start: now.Unix() - 2*day, End: now.Unix() - day}}
		}), []string{"offer.over"}},
	} {
		if got := codes(points(c.in).Points); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, expected %v", c.name, got, c.want)
		}
	}
	if r := points(with(func(o *shop.OfferInput) { o.Rewards = gems(15) })); r.Value.Factor != 3 || r.Value.Reward.ID != "gems" || r.Value.Cost != "zel" {
		t.Errorf("value: %+v", r.Value)
	}

	// The queue: a healthy shop says nothing; then a free offer, a forgotten draft and a closed
	// category.
	if got := e.todo(); len(got.Unchecked) != 0 || slices.ContainsFunc(got.Items, func(f Finding) bool { return f.Module == "shop" }) {
		t.Errorf("healthy shop: %v %v", codes(got.Items), got.Unchecked)
	}
	save(with(func(o *shop.OfferInput) { o.Cost, o.PlayerLimit = nil, 0 }), shop.StateActive)
	save(with(func(o *shop.OfferInput) {
		o.TitleEN, o.Always, o.Periods = "Forgotten", false, []shop.Period{{Start: now.Unix() - day, End: now.Unix() + day}}
	}), shop.StateDraft)
	cat, err := sh.SaveCategory(ctx, actor, 0, shop.CategoryInput{TitleEN: "Bundles", Image: "banner.png"})
	if err != nil {
		t.Fatal(err)
	}
	save(with(func(o *shop.OfferInput) { o.CategoryID = cat.ID }), shop.StateActive)
	save(with(func(o *shop.OfferInput) {
		o.CategoryID, o.Channels, o.Image, o.Cost = cat.ID, shop.ChannelNative, "nowhere.png", gems(50)
	}), shop.StateActive)
	list := e.todo().Items
	if f := find(t, list, "shop.offer_free"); f.Severity != Urgent || f.Facts.ID != "2" || f.Action.Path != "/shop/offers/2/edit" {
		t.Errorf("free: %+v", f)
	}
	if f := find(t, list, "shop.draft_not_on_sale"); f.Facts.Name != "Forgotten" || f.Action.Path != "/shop/offers/3" {
		t.Errorf("draft: %+v", f)
	}
	if f := find(t, list, "shop.offer_hidden"); f.Action.Path != "/shop/categories/1" || f.Facts.Items[0].Name != "Bundles" {
		t.Errorf("hidden: %+v", f)
	}
	if f := find(t, list, "shop.offer_no_image"); f.Facts.ID != "5" || !slices.Equal(f.Facts.Paths, []string{"nowhere.png"}) {
		t.Errorf("image: %+v", f)
	}
	if all, err := e.s.ShopReview(ctx, now); err != nil || len(all) != 5 {
		t.Errorf("review of the shop: %d %v", len(all), err)
	}
	if _, err := e.s.OfferReviewByID(ctx, 99, now); err != ErrNotFound {
		t.Errorf("unknown offer: %v", err)
	}
}
