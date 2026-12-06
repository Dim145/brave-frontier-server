package shop

import (
	"testing"
	"time"
)

// The races (same method as E15 to E19, docs/intended-deviations.md): the single connection is
// held while two purchases wait, then released; several tries.

// race launches two purchases together, connection held then released; returns their
// results.
func race(t *testing.T, s *Service, a, b BuyRequest) (Purchase, error, Purchase, error) {
	t.Helper()
	hold, err := s.DB().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		p   Purchase
		err error
	}
	ra, rb := make(chan result, 1), make(chan result, 1)
	go func() { p, err := s.Buy(ctx, a); ra <- result{p, err} }()
	go func() { p, err := s.Buy(ctx, b); rb <- result{p, err} }()
	time.Sleep(30 * time.Millisecond)
	_ = hold.Rollback()
	x, y := <-ra, <-rb
	return x.p, x.err, y.p, y.err
}

// Two players buy the last offer in stock at the same time: only one gets it, the other
// receives "sold out" and pays nothing.
func TestRaceLastStock(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.GlobalStock = 1
	in.Cost = []Line{{Type: CostGems, Count: 10}}
	o := sell(t, s, in)
	exec(t, d, "UPDATE user_info SET gems = 1000 WHERE id IN ('P1', 'P2');")
	const trials = 30
	for trial := 0; trial < trials; trial++ {
		exec(t, d, "UPDATE shop_offers SET sold = 0 WHERE id = $1;", o.ID)
		req := func(user string) BuyRequest {
			return BuyRequest{UserID: user, OfferID: o.ID, Version: o.Version, Channel: ChannelPage, RequestKey: key()}
		}
		_, errA, _, errB := race(t, s, req("P1"), req("P2"))
		if (errA == nil) == (errB == nil) {
			t.Fatalf("trial %d: %v and %v (a single purchase expected)", trial, errA, errB)
		}
		for _, err := range []error{errA, errB} {
			if err != nil {
				wantRefusal(t, err, RefuseSoldOut)
			}
		}
		if sold := one(t, d, "SELECT sold AS n FROM shop_offers WHERE id = $1;", o.ID); sold != 1 {
			t.Fatalf("trial %d: %d sold", trial, sold)
		}
	}
	paid := 2000 - gems(t, d, "P1") - gems(t, d, "P2")
	if n := one(t, d, "SELECT COUNT(*) AS n FROM shop_purchases;"); n != trials || paid != 10*trials {
		t.Errorf("%d purchases, %d gems paid; %d and %d expected", n, paid, trials, 10*trials)
	}
}

// Two devices of the same player buy at the same time, one unit away from their limit:
// only one purchase goes through, the other receives "limit reached" and pays nothing.
func TestRaceTwoDevices(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.PlayerLimit, in.LimitReset = 1, ResetNever
	in.Cost = []Line{{Type: CostGems, Count: 10}}
	o := sell(t, s, in)
	const trials = 30
	for trial := 0; trial < trials; trial++ {
		exec(t, d, "DELETE FROM shop_player_counts WHERE offer_id = $1;", o.ID)
		req := BuyRequest{UserID: "P1", OfferID: o.ID, Version: o.Version, Channel: ChannelPage}
		a, b := req, req
		a.RequestKey, b.RequestKey = key(), key()
		_, errA, _, errB := race(t, s, a, b)
		if (errA == nil) == (errB == nil) {
			t.Fatalf("trial %d: %v and %v (a single purchase expected)", trial, errA, errB)
		}
		for _, err := range []error{errA, errB} {
			if err != nil {
				wantRefusal(t, err, RefuseLimit)
			}
		}
	}
	if g := gems(t, d, "P1"); g != 500-10*trials {
		t.Errorf("gems: %d, %d expected", g, 500-10*trials)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM shop_purchases WHERE user_id = 'P1';"); n != trials {
		t.Errorf("purchases: %d", n)
	}
}

// The same token sent twice at the same time (client resend): one purchase, the other is
// its replay; a single debit.
func TestRaceSameKey(t *testing.T) {
	s, d, _ := newShop(t)
	in := basic()
	in.Cost = []Line{{Type: CostGems, Count: 10}}
	o := sell(t, s, in)
	const trials = 30
	for trial := 0; trial < trials; trial++ {
		req := BuyRequest{UserID: "P1", OfferID: o.ID, Version: o.Version, Channel: ChannelPage, RequestKey: NewRequestKey()}
		pa, errA, pb, errB := race(t, s, req, req)
		if errA != nil || errB != nil || pa.ID != pb.ID || pa.Replayed == pb.Replayed {
			t.Fatalf("trial %d: %+v (%v) and %+v (%v)", trial, pa, errA, pb, errB)
		}
	}
	if g := gems(t, d, "P1"); g != 500-10*trials {
		t.Errorf("gems: %d, %d expected", g, 500-10*trials)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM shop_purchases;"); n != trials {
		t.Errorf("purchases: %d", n)
	}
}
