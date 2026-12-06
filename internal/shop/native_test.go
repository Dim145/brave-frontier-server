package shop

import (
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// A bundle id carries the offer and its version (modulo 1,000), in an int32.
func TestNativeBundleID(t *testing.T) {
	for _, c := range []struct{ offer, version, want int64 }{
		{1, 1, 1001}, {12, 3, 12003}, {7, 1000, 7000}, {7, 1001, 7001}, {MaxNativeOfferID, 999, MaxNativeOfferID*1000 + 999},
		{0, 1, 0}, {-1, 1, 0}, {MaxNativeOfferID + 1, 1, 0},
	} {
		if got := NativeBundleID(c.offer, c.version); got != c.want {
			t.Errorf("NativeBundleID(%d, %d) = %d, expected %d", c.offer, c.version, got, c.want)
		}
		if c.want == 0 {
			continue
		}
		if o, v, ok := ParseNativeBundleID(c.want); !ok || o != c.offer || v != c.version%1000 {
			t.Errorf("ParseNativeBundleID(%d) = %d, %d, %v", c.want, o, v, ok)
		}
	}
	if MaxNativeOfferID*1000+999 > 1<<31-1 {
		t.Errorf("MaxNativeOfferID overflows: %d", MaxNativeOfferID)
	}
	for _, id := range []int64{0, 999, -5, 1 << 31} {
		if _, _, ok := ParseNativeBundleID(id); ok {
			t.Errorf("ParseNativeBundleID(%d) accepted", id)
		}
	}
	if NativeImageName("bundleshop/banner_EvoMat.png") != "banner_EvoMat.png" || NativeImageName("/a/b.png") != "b.png" || NativeImageName("") != "" || NativeImageName("x.png") != "x.png" {
		t.Error("NativeImageName")
	}
	if NativeIcon("") != DefaultNativeIcon || NativeIcon("bundle/chest_thum_target.png") != "chest_thum_target.png" || NativeIcon("x.png") != "x.png" {
		t.Error("NativeIcon")
	}
}

// nativeCategory returns an active category with an image.
func nativeCategory(t *testing.T, s *Service, image string, order int64) Category {
	t.Helper()
	c, err := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: "Packs", TitleFR: "Lots", Image: image, SortOrder: order})
	if err != nil {
		t.Fatal(err)
	}
	if c, err = s.SetCategoryState(ctx, admin, c.ID, CategoryActive); err != nil {
		t.Fatal(err)
	}
	return c
}

// nativeOffer returns a native offer of the category, 5,000 zel and 2 summon tickets for
// gems gems (0: free), limit limit per player.
func nativeOffer(cat int64, gems, limit int64) OfferInput {
	in := OfferInput{CategoryID: cat, Channels: ChannelNative, TitleEN: "Zel bag", TitleFR: "Sac de zel",
		TextEN: "Lots of zel", TextFR: "Beaucoup de zel", Image: "bundle/bundle_homecoming.png",
		Rewards: []Line{{Type: "zel", Count: 5000}, {Type: "summon_ticket", Count: 2}}, PlayerLimit: limit, Always: true}
	if gems > 0 {
		in.Cost = []Line{{Type: CostGems, Count: gems}}
	}
	return in
}

func packByID(b packets.BundleBlocks, id int64) *packets.BundlePack {
	for i := range b.Packs {
		if b.Packs[i].ID == id {
			return &b.Packs[i]
		}
	}
	return nil
}

// The three blocks: nothing without an open native offer; then category, bundles and
// contents, per player (level, limit), language, periods; a page-only offer is never in
// them.
func TestNativeBlocks(t *testing.T) {
	s, _, c := newShop(t)
	blocks, err := s.NativeBlocks(ctx, "P1", "")
	if err != nil || !blocks.Empty() {
		t.Fatalf("empty shop: %+v, %v", blocks, err)
	}
	// A page-only offer, a draft category: still nothing.
	sell(t, s, basic())
	draft, _ := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: "Draft", Image: "bundleshop/banner_EvoMat.png"})
	if _, err := s.SaveOffer(ctx, admin, 0, 0, nativeOffer(draft.ID, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if blocks, _ = s.NativeBlocks(ctx, "P1", ""); !blocks.Empty() {
		t.Fatalf("no native offer open: %+v", blocks)
	}

	cat := nativeCategory(t, s, "bundleshop/banner_EvoMat.png", 3)
	paid := sell(t, s, nativeOffer(cat.ID, 10, 1))
	freeIn := nativeOffer(cat.ID, 0, 0)
	freeIn.TitleEN, freeIn.TitleFR, freeIn.Icon, freeIn.SortOrder = "Gift", "Cadeau", "bundle/chest_thum_target.png", 5
	freeIn.Always, freeIn.Periods = false, []Period{{t0 - 3600, t0 + 7200}}
	free := sell(t, s, freeIn)
	highIn := nativeOffer(cat.ID, 0, 0)
	highIn.MinLevel, highIn.Channels = 40, ChannelBoth
	high := sell(t, s, highIn)

	blocks, err = s.NativeBlocks(ctx, "P1", "en")
	if err != nil || len(blocks.Categories) != 1 || len(blocks.Packs) != 3 || len(blocks.Items) != 6 {
		t.Fatalf("blocks: %+v, %v", blocks, err)
	}
	cb := blocks.Categories[0]
	paidID, freeID, highID := NativeBundleID(paid.ID, 1), NativeBundleID(free.ID, 1), NativeBundleID(high.ID, 1)
	if cb.ID != itoa(cat.ID) || cb.Image != "banner_EvoMat.png" || cb.Order != 3 ||
		cb.BundleIDs != itoa(paidID)+","+itoa(highID)+","+itoa(freeID) || cb.End != t0+NativeHorizon || cb.Start != t0-3600 {
		t.Errorf("category: %+v (bundles %d %d %d)", cb, paidID, highID, freeID)
	}
	p := packByID(blocks, paidID)
	if p == nil || p.Name != "Zel bag" || p.Desc != "Lots of zel" || p.Cost != 10 || p.Remaining != 1 || p.Icon != DefaultNativeIcon ||
		p.Image != "bundle_homecoming.png" || p.IapProduct != "" || p.TimeLeft != NativeHorizon ||
		// Up-to-date client clock: time + server offset (CET, +1 h); the date is sent in Paris
		// time, one hour later (intended deviation E44).
		p.Start != "2027-01-15 10:00:00" || p.End != "2028-01-15 10:00:00" {
		t.Errorf("paid bundle: %+v", p)
	}
	f := packByID(blocks, freeID)
	if f == nil || f.Cost != 0 || f.Remaining != UnlimitedNativeRemaining || f.Icon != "chest_thum_target.png" || f.Order != 5 ||
		f.TimeLeft != 7200 || f.Start != "2027-01-15 09:00:00" || f.End != "2027-01-15 12:00:00" {
		t.Errorf("free bundle: %+v", f)
	}
	items := map[int64][]packets.BundlePackItem{}
	for _, it := range blocks.Items {
		items[it.BundleID] = append(items[it.BundleID], it)
	}
	if got := items[paidID]; len(got) != 2 || got[0] != (packets.BundlePackItem{BundleID: paidID, Type: 3, Qty: 5000}) ||
		got[1] != (packets.BundlePackItem{BundleID: paidID, Type: 8000, Qty: 2}) {
		t.Errorf("contents: %+v", got)
	}

	// In French; the level 5 player does not see the level 40 offer.
	fr, _ := s.NativeBlocks(ctx, "P1", "fr")
	if p := packByID(fr, paidID); p == nil || p.Name != "Sac de zel" || p.Desc != "Beaucoup de zel" {
		t.Errorf("French: %+v", p)
	}
	low, _ := s.NativeBlocks(ctx, "P2", "")
	if len(low.Packs) != 2 || packByID(low, highID) != nil {
		t.Errorf("level 5: %+v", low.Packs)
	}
	// Unknown player: nothing, without error.
	if none, err := s.NativeBlocks(ctx, "P9", ""); err != nil || !none.Empty() {
		t.Errorf("unknown player: %+v, %v", none, err)
	}

	// After the purchase (limit 1): 0 left, the client shows "sold out".
	if _, err := s.BuyNative(ctx, "P1", paidID, "300"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.NativeBlocks(ctx, "P1", "")
	if p := packByID(after, paidID); p == nil || p.Remaining != 0 {
		t.Errorf("after the purchase: %+v", p)
	}
	// End of the free offer's period: it disappears; the version changes with the offer.
	c.set(t0 + 7200)
	later, _ := s.NativeBlocks(ctx, "P1", "")
	if packByID(later, freeID) != nil || len(later.Packs) != 2 {
		t.Errorf("period over: %+v", later.Packs)
	}
	in := nativeOffer(cat.ID, 20, 1)
	if _, err := s.SaveOffer(ctx, admin, paid.ID, 1, in); err != nil {
		t.Fatal(err)
	}
	moved, _ := s.NativeBlocks(ctx, "P1", "")
	if packByID(moved, paidID) != nil || packByID(moved, NativeBundleID(paid.ID, 2)) == nil {
		t.Errorf("new version: %+v", moved.Packs)
	}
	// Archived category: nothing anymore.
	if _, err := s.SetCategoryState(ctx, admin, cat.ID, CategoryArchived); err != nil {
		t.Fatal(err)
	}
	if gone, _ := s.NativeBlocks(ctx, "P1", ""); !gone.Empty() {
		t.Errorf("archived category: %+v", gone)
	}
}

// The native purchase: gems debited, gifts, replay by client_id (even after a change of
// the offer), version from the id, rejections.
func TestBuyNative(t *testing.T) {
	s, d, c := newShop(t)
	cat := nativeCategory(t, s, "bundleshop/banner_EvoMat.png", 0)
	paid := sell(t, s, nativeOffer(cat.ID, 100, 1))
	id := NativeBundleID(paid.ID, paid.Version)

	p, err := s.BuyNative(ctx, "P1", id, "2165147")
	if err != nil || p.Replayed || p.Channel != ChannelNative || p.RequestKey != "native:2165147" || p.Quantity != 1 || len(p.PresentIDs) != 2 {
		t.Fatalf("purchase: %+v, %v", p, err)
	}
	if g := gems(t, d, "P1"); g != 400 {
		t.Errorf("gems: %d", g)
	}
	if got := presents(t, d, "P1"); len(got) != 2 || !strings.HasSuffix(got[0], ":Shop: Zel bag") {
		t.Errorf("gifts: %v", got)
	}
	// The resend (same client_id): the original purchase, nothing debited.
	again, err := s.BuyNative(ctx, "P1", id, "2165147")
	if err != nil || !again.Replayed || again.ID != p.ID || gems(t, d, "P1") != 400 {
		t.Fatalf("replay: %+v, %v", again, err)
	}
	// A new request: the limit.
	_, err = s.BuyNative(ctx, "P1", id, "2165200")
	wantRefusal(t, err, RefuseLimit)
	// Without client_id: rejected.
	_, err = s.BuyNative(ctx, "P2", id, "")
	wantRefusal(t, err, RefuseBadRequest)
	// Insufficient gems (P2 has 50).
	_, err = s.BuyNative(ctx, "P2", id, "1")
	wantRefusal(t, err, RefuseNotEnough)
	// Unknown bundle, unreadable id.
	_, err = s.BuyNative(ctx, "P2", NativeBundleID(999, 1), "2")
	wantRefusal(t, err, RefuseNoOffer)
	_, err = s.BuyNative(ctx, "P2", 12, "3")
	wantRefusal(t, err, RefuseNoOffer)

	// The offer changes (version 2): the old id is rejected, the new one passes; the resend of
	// the original purchase is still recognized.
	in := nativeOffer(cat.ID, 30, 1)
	if _, err := s.SaveOffer(ctx, admin, paid.ID, paid.Version, in); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE user_info SET gems = 500 WHERE id = 'P2';")
	_, err = s.BuyNative(ctx, "P2", id, "4")
	wantRefusal(t, err, RefuseChanged)
	if again, err := s.BuyNative(ctx, "P1", id, "2165147"); err != nil || !again.Replayed {
		t.Fatalf("replay after a change: %+v, %v", again, err)
	}
	if p2, err := s.BuyNative(ctx, "P2", NativeBundleID(paid.ID, 2), "5"); err != nil || p2.OfferVersion != 2 || gems(t, d, "P2") != 470 {
		t.Fatalf("new version: %+v, %v", p2, err)
	}

	// A page-only offer: not on this channel; outside the period: rejected.
	page := sell(t, s, basic())
	_, err = s.BuyNative(ctx, "P2", NativeBundleID(page.ID, 1), "6")
	wantRefusal(t, err, RefuseChannel)
	timed := nativeOffer(cat.ID, 0, 0)
	timed.Always, timed.Periods = false, []Period{{t0, t0 + 60}}
	o := sell(t, s, timed)
	c.set(t0 + 60)
	_, err = s.BuyNative(ctx, "P2", NativeBundleID(o.ID, 1), "7")
	wantRefusal(t, err, RefuseOutOfPeriod)
	// Record: two native purchases (P1, P2), nothing more.
	if n := one(t, d, "SELECT COUNT(*) AS n FROM shop_purchases WHERE channel = 'native';"); n != 2 {
		t.Errorf("native purchases: %d", n)
	}
}

// NativeOpen: a native offer on sale for someone, otherwise the channel follows the C++.
func TestNativeOpen(t *testing.T) {
	s, _, c := newShop(t)
	open := func(step string, want bool) {
		t.Helper()
		if got, err := s.NativeOpen(ctx); err != nil || got != want {
			t.Errorf("%s: %v, %v; expected %v", step, got, err, want)
		}
	}
	open("empty shop", false)
	sell(t, s, basic())
	open("offer of the page", false)
	draft, _ := s.SaveCategory(ctx, admin, 0, CategoryInput{TitleEN: "Draft", Image: "bundleshop/banner_EvoMat.png"})
	sell(t, s, nativeOffer(draft.ID, 0, 0))
	open("draft category", false)
	cat := nativeCategory(t, s, "bundleshop/banner_EvoMat.png", 0)
	timed := nativeOffer(cat.ID, 10, 0)
	timed.Always, timed.Periods, timed.MinLevel = false, []Period{{t0 - 60, t0 + 60}}, 999
	o := sell(t, s, timed)
	open("native offer on sale (level 999: nobody buys it, it is on sale)", true)
	c.set(t0 + 60)
	open("period over", false)
	c.set(t0)
	if _, err := s.SetOfferState(ctx, admin, o.ID, StatePaused); err != nil {
		t.Fatal(err)
	}
	open("paused", false)
}
