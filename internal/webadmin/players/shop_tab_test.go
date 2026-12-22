package players

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/db"
	"bfserver/internal/shop"
)

// TestShopTab checks the "Shop" tab of the sheet (batch B2): absent without the service (and
// its route a 404), present with it; a purchase made through internal/shop appears in it with
// its pending gifts, then refunded, its gifts removed; the viewer sees it too.
func TestShopTab(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if code, body := b.get("/players/P1"); code != http.StatusOK || strings.Contains(body, "/players/P1/shop") {
		t.Errorf("without a shop, tab shown: %d", code)
	}
	if code, body := b.get("/players/P1/shop"); code != http.StatusNotFound || !strings.Contains(body, "This tab does not exist") {
		t.Errorf("without a shop, tab served: %d", code)
	}

	var svc *shop.Service
	e = newEnv(t, func(d *db.DB, cfg *Config) {
		svc = shop.New(shop.Options{DB: d, Now: clock, Log: quiet})
		cfg.Shop = svc
	})
	b = e.owner()
	if _, body := b.get("/players/P1"); !strings.Contains(body, `href="/players/P1/shop"`) {
		t.Error("Shop tab missing from the detail")
	}
	code, body := b.get("/players/P1/shop")
	if code != http.StatusOK || !strings.Contains(body, "No purchases") || !strings.Contains(body, `href="/shop/purchases?player=P1"`) {
		t.Fatalf("empty tab: %d\n%s", code, body)
	}

	admin := admincore.AdminActor(1, "admin", "127.0.0.1")
	o, err := svc.SaveOffer(ctx, admin, 0, 0, shop.OfferInput{TitleEN: "Gem pack", TitleFR: "Paquet de gemmes",
		Rewards: []shop.Line{{Type: "gems", Count: 5}, {Type: "zel", Count: 1000}}, Always: true})
	if err != nil {
		t.Fatal(err)
	}
	if o, err = svc.SetOfferState(ctx, admin, o.ID, shop.StateActive); err != nil {
		t.Fatal(err)
	}
	p, err := svc.Buy(ctx, shop.BuyRequest{UserID: "P1", OfferID: o.ID, Version: o.Version, Channel: shop.ChannelPage,
		RequestKey: shop.NewRequestKey()})
	if err != nil || len(p.PresentIDs) != 2 {
		t.Fatalf("purchase: %+v %v", p, err)
	}
	id := strconv.FormatInt(p.ID, 10)
	code, body = b.get("/players/P1/shop")
	for _, want := range []string{`href="/shop/purchases/` + id + `"`, "Gem pack", "free", "5 gems", "1,000 zel",
		"Their last purchase in the shop", "2 waiting in the Presents box", ">done<"} {
		if !strings.Contains(body, want) {
			t.Errorf("purchase: \"%s\" missing", want)
		}
	}
	if code != http.StatusOK || strings.Contains(body, "No purchases") {
		t.Errorf("purchase: %d", code)
	}
	if m := inlineRe.FindString(body); m != "" {
		t.Errorf("inline style or script: %q", m)
	}

	// Refunded: the unclaimed gifts leave the box.
	if _, err := svc.Refund(ctx, admin, p.ID, "tab test"); err != nil {
		t.Fatal(err)
	}
	_, body = b.get("/players/P1/shop")
	if !strings.Contains(body, ">refunded<") || !strings.Contains(body, "2 taken back") || strings.Contains(body, "waiting in the Presents box") {
		t.Errorf("refund missing from the tab:\n%s", body)
	}

	// Another player: nothing; the viewer sees the tab.
	if _, body := b.get("/players/P2/shop"); !strings.Contains(body, "No purchases") {
		t.Error("P2: purchases that are not theirs")
	}
	v := e.as("viewer", adminauth.RoleViewer)
	if code, body := v.get("/players/P1/shop"); code != http.StatusOK || !strings.Contains(body, "Gem pack") {
		t.Errorf("viewer: %d", code)
	}
}
