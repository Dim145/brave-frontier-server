package shop

// Batch 128 (review 127, 3-9): the request tag (client_id) went from Handle to the handler
// through the SESSION, which all requests with the same cookie share. Another request of the
// same session, served at the same time, rewrote it between Handle storing it and
// BundlePurchase reading it: the purchase was recorded under the other request's tag, and its
// resend (same client_id, lost response) was no longer recognised as a replay: charged and
// delivered a second time. The tag now goes through the request context.

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"bfserver/internal/crypto"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	shopsvc "bfserver/internal/shop"
)

// tagEnvelope builds an encrypted GME request, with the chosen client_id (aV6cLn3v).
func tagEnvelope(id, key, clientID, plain string) *packets.GmeAction {
	return &packets.GmeAction{Header: packets.GmeHeader{ID: id, ClientID: clientID},
		Body: &packets.GmeBody{Body: crypto.EncryptECB(key, []byte(plain))}}
}

// TestBundlePurchaseTagNotSwapped serves 300 BundlePurchase through the real handlers.Handle,
// each while another request of the same session loops through Handle (a stub: Handle does
// for it what it does for BadgeInfo or HomeInfo, then returns at once). Each purchase must be
// recorded under ITS tag.
func TestBundlePurchaseTagNotSwapped(t *testing.T) {
	f := newFixture(t)
	Enable(f.s)
	mustExec(t, f.d, "UPDATE user_info SET gems = 5000 WHERE id = 'P1';")

	// A native offer at 1 gem, with no per-player limit.
	c, err := f.s.SaveCategory(ctx, admin, 0, shopsvc.CategoryInput{TitleEN: "Packs", Image: "bundleshop/banner_EvoMat.png"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetCategoryState(ctx, admin, c.ID, shopsvc.CategoryActive); err != nil {
		t.Fatal(err)
	}
	o, err := f.s.SaveOffer(ctx, admin, 0, 0, shopsvc.OfferInput{CategoryID: c.ID, Channels: shopsvc.ChannelNative,
		TitleEN: "Zel bag", TitleFR: "Sac de zel", Image: "bundle/bundle_homecoming.png",
		Cost: []shopsvc.Line{{Type: shopsvc.CostGems, Count: 1}}, Rewards: []shopsvc.Line{{Type: "zel", Count: 1}}, Always: true})
	if err != nil {
		t.Fatal(err)
	}
	if o, err = f.s.SetOfferState(ctx, admin, o.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	purchase := "{" + f.login + `,"K72eC4nz":[{"j10diyl9":"` + itoa(shopsvc.NativeBundleID(o.ID, o.Version)) + `"}]}`

	// A request served by a stub in this binary.
	var other handlers.Entry
	stubs := handlers.Stubs()
	if len(stubs) == 0 {
		t.Skip("no stub in this binary")
	}
	for _, e := range handlers.Entries() {
		if e.Name == stubs[0] {
			other = e
			break
		}
	}

	session := handlers.NewSession("shared") // the same JSESSIONID for both requests
	const trials = 300
	swapped := 0
	firstSwapped := ""
	for i := 0; i < trials; i++ {
		tag := "buy-" + strconv.Itoa(i)
		var stop atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; !stop.Load(); n++ {
				handlers.Handle(ctx, session, tagEnvelope(other.ID, other.Key, "poll-"+strconv.Itoa(i)+"-"+strconv.Itoa(n), "{"+f.login+"}"))
			}
		}()
		resp := handlers.Handle(ctx, session, tagEnvelope("D3gyT3b3", "a8pE3x39", tag, purchase))
		stop.Store(true)
		wg.Wait()
		if resp.Error != nil {
			t.Fatalf("test %d: purchase rejected: %+v", i, resp.Error)
		}
		n := mustExec(t, f.d, "SELECT COUNT(*) AS n FROM shop_purchases WHERE user_id = 'P1' AND request_key = $1;",
			"native:"+tag).At(0).Int64("n")
		if n == 0 {
			swapped++
			if firstSwapped == "" {
				firstSwapped = tag
			}
		}
	}
	t.Logf("%d purchases out of %d recorded under the tag of another request of the same session", swapped, trials)
	if swapped > 0 {
		t.Errorf("tag swapped %d times out of %d (first: %s)", swapped, trials, firstSwapped)
	}

	// The resend of a purchase, alone this time (lost response, same client_id): recognised,
	// nothing is charged.
	before := mustExec(t, f.d, "SELECT gems FROM user_info WHERE id = 'P1';").At(0).Int64("gems")
	resp := handlers.Handle(ctx, handlers.NewSession("resend"), tagEnvelope("D3gyT3b3", "a8pE3x39", "buy-3", purchase))
	after := mustExec(t, f.d, "SELECT gems FROM user_info WHERE id = 'P1';").At(0).Int64("gems")
	if resp.Error != nil || after != before {
		t.Errorf("resend of buy-3: error %+v, gems %d -> %d", resp.Error, before, after)
	}
}
