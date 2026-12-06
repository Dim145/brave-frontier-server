//go:build bfe2e

package shop

// End-to-end test purchase (docs/web/shop.md § 11, flow docker/e2e/b2.py): players buy
// through the service's API (internal/shop, as the player's page of batch B3 will), on the
// SQLite database of a test stack, server stopped. Outside the regular suite (bfe2e tag):
//
//	docker compose -p bf-b2 … stop bfserver
//	BF_GO_COPY=1 GO_DOCKER_ARGS="-v bf-b2_bfdb:/data/db -e BF_E2E_DB=/data/db/gme.sqlite -e BF_E2E_BUYS=TB2A:1,TB2B:1" \
//	    scripts/go.sh test -tags bfe2e -run TestE2EBuy -v ./internal/webadmin/shop/
//	docker run --rm -v bf-b2_bfdb:/data/db alpine:3.23 chown -R 65532:65532 /data/db
//	docker compose -p bf-b2 … start bfserver

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/db"
	shopsvc "bfserver/internal/shop"
)

func TestE2EBuy(t *testing.T) {
	path, buys := os.Getenv("BF_E2E_DB"), os.Getenv("BF_E2E_BUYS")
	if path == "" || buys == "" {
		t.Skip("BF_E2E_DB and BF_E2E_BUYS (player:offer,…): test purchase on the database of a stack")
	}
	d, err := db.Open(path, db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := shopsvc.New(shopsvc.Options{DB: d, Log: quiet})
	for _, buy := range strings.Split(buys, ",") {
		user, offer, _ := strings.Cut(strings.TrimSpace(buy), ":")
		id, err := strconv.ParseInt(offer, 10, 64)
		if err != nil {
			t.Fatalf("%q: player:offer", buy)
		}
		o, err := s.Offer(ctx, id)
		if err != nil {
			t.Fatalf("offer %d: %v", id, err)
		}
		q, err := s.Prepare(ctx, user, id, 1, shopsvc.ChannelPage)
		if err != nil {
			t.Fatalf("%s, offer %d: preparation rejected: %v", user, id, err)
		}
		p, err := s.Buy(ctx, shopsvc.BuyRequest{UserID: user, OfferID: id, Version: q.View.Version, Quantity: 1,
			Channel: shopsvc.ChannelPage, RequestKey: shopsvc.NewRequestKey()})
		if err != nil {
			t.Fatalf("%s, offer %d: purchase rejected: %v", user, id, err)
		}
		t.Logf("purchase no. %d: %s, offer %d \"%s\" v%d, gifts %v", p.ID, user, id, o.TitleEN, p.OfferVersion, p.PresentIDs)
	}
}
