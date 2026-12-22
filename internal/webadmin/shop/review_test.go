package shop

// Defects found by the review of the admin redesign.

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/admincore"
	shopsvc "bfserver/internal/shop"
)

// dated returns offerForm between dates: start and end of each sale, in the order of the rows.
func dated(op string, dates ...string) url.Values {
	f := offerForm("Dated")
	f.Set("op", op)
	f.Set("always", "0")
	for i, d := range dates {
		f.Set("p"+itoa(int64(i/2))+[]string{"_start", "_end"}[i%2], d)
	}
	return f
}

// TestSaleRows: the dates typed stay in their row, and an error shows in the row it is about.
func TestSaleRows(t *testing.T) {
	b := newEnv(t).owner()
	r := b.post("/shop/new", "/shop/new", dated("check", "2026-12-10T10:00", "", "2026-12-20T10:00", "2026-12-21T10:00"))
	checkPage(t, "no end", r, 422, `href="#p0_start"`, `name="p0_start" value="2026-12-10T10:00"`, `name="p1_start" value="2026-12-20T10:00"`)
	r = b.post("/shop/new", "/shop/new", dated("read", "2026-12-10T10:00", ""))
	checkPage(t, "being typed", r, 200, `name="p0_start" value="2026-12-10T10:00"`)
	// The second row comes first in time, and ends before it starts.
	r = b.post("/shop/new", "/shop/new", dated("check", "2026-12-10T10:00", "2026-12-12T10:00", "2026-12-02T10:00", "2026-12-01T10:00"))
	checkPage(t, "reversed", r, 422, `href="#p1_start"`)
	if strings.Contains(r.body, `href="#p0_start"`) {
		t.Error("the error shows on the wrong sale")
	}
}

// TestLastRank: a new offer can follow one that has the largest rank.
func TestLastRank(t *testing.T) {
	b := newEnv(t).owner()
	f := offerForm("Last")
	f.Set("sort_order", "1000000")
	for _, form := range []url.Values{f, offerForm("Next")} {
		if r := b.post("/shop/new", "/shop/new", form); r.code != http.StatusSeeOther {
			t.Fatalf("%s: %d\n%s", form.Get("title_en"), r.code, r.body)
		}
	}
}

var fieldRe = regexp.MustCompile(`<input[^>]* name="([a-z0-9_]+)"[^>]*? value="([^"]*)"`)

// opened returns the fields of a page's form that the test forms leave out.
func opened(body string, names ...string) url.Values {
	out := url.Values{}
	for _, m := range fieldRe.FindAllStringSubmatch(body, -1) {
		for _, n := range names {
			if m[1] == n {
				out.Set(n, m[2])
			}
		}
	}
	return out
}

// TestMovedMeanwhile: a form opened before a move, and saved after it, does not undo the move.
func TestMovedMeanwhile(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	for _, title := range []string{"One", "Two"} {
		if r := b.post("/shop/new", "/shop/new", offerForm(title)); r.code != http.StatusSeeOther {
			t.Fatal(r.code)
		}
	}
	names := []string{"version", "sort_order", "sort_order_was"}
	edit := offerForm("One, renamed")
	for k, v := range opened(b.get("/shop/offers/1/edit").body, names...) {
		edit[k] = v
	}
	if r := b.post("/shop", "/shop/offers/1/order", url.Values{"direction": {"down"}}); r.code != http.StatusSeeOther {
		t.Fatal(r.code)
	}
	moved, _ := e.shop.Offer(ctx, 1)
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", edit); r.code != http.StatusSeeOther {
		t.Fatalf("%d\n%s", r.code, r.body)
	}
	if o, _ := e.shop.Offer(ctx, 1); o.SortOrder != moved.SortOrder || o.TitleEN != "One, renamed" {
		t.Errorf("rank %d after the edit, %d after the move", o.SortOrder, moved.SortOrder)
	}
	// A rank typed in the form still counts.
	edit = offerForm("One")
	for k, v := range opened(b.get("/shop/offers/1/edit").body, names...) {
		edit[k] = v
	}
	edit.Set("sort_order", "7")
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", edit); r.code != http.StatusSeeOther {
		t.Fatal(r.code)
	}
	if o, _ := e.shop.Offer(ctx, 1); o.SortOrder != 7 {
		t.Errorf("rank typed: %d", o.SortOrder)
	}

	actor := admincore.AdminActor(1, "admin", "")
	for i, title := range []string{"A", "B"} {
		if _, err := e.shop.SaveCategory(ctx, actor, 0, shopsvc.CategoryInput{TitleEN: title, SortOrder: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	form := opened(b.get("/shop/categories/1").body, "sort_order", "sort_order_was")
	form.Set("title_en", "A, renamed")
	if _, err := e.shop.MoveCategory(ctx, actor, 1, false); err != nil {
		t.Fatal(err)
	}
	if r := b.post("/shop/categories/1", "/shop/categories/1", form); r.code != http.StatusSeeOther {
		t.Fatal(r.code)
	}
	if cat, _ := e.shop.Category(ctx, 1); cat.SortOrder != 2 {
		t.Errorf("rank of the section: %d", cat.SortOrder)
	}
}

// TestSaleSeconds: a sale that starts at a given second (MCP) keeps it when the offer is edited:
// its start is the window of the limit per player.
func TestSaleSeconds(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	p := shopsvc.Period{Start: testNow.Unix() - 3600 + 37, End: testNow.Unix() + 86400 + 12}
	o, err := e.shop.SaveOffer(ctx, admincore.AdminActor(1, "admin", ""), 0, 0, shopsvc.OfferInput{TitleEN: "MCP", Channels: "page", PlayerLimit: 1,
		Rewards: []shopsvc.Line{{Type: "gems", Count: 5}}, Cost: []shopsvc.Line{{Type: "zel", Count: 1000}}, MaxPerPurchase: 1, Periods: []shopsvc.Period{p}})
	if err != nil {
		t.Fatal(err)
	}
	f := offerForm("Renamed")
	f.Set("always", "0")
	for k, v := range opened(b.get("/shop/offers/1/edit").body, "version", "p0_start", "p0_end") {
		f[k] = v
	}
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", f); r.code != http.StatusSeeOther {
		t.Fatalf("%d\n%s", r.code, r.body)
	}
	if o, err = e.shop.Offer(ctx, o.ID); err != nil || len(o.Periods) != 1 || o.Periods[0] != p {
		t.Errorf("sale: %+v, was %+v (%v)", o.Periods, p, err)
	}
}
