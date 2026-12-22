package players

// "Shop" tab of a player's sheet (shop, batch B2, docs/web/shop.md § 8): their latest
// purchases (internal/shop), with their cost, their content, their state and what became of
// their gifts (claimed, pending, removed). The refund is done on the purchase page, in the
// "Shop" module (/shop/purchases/{id}).

import (
	"errors"
	"net/http"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/shop"
)

const (
	shopTabPurchases = 100  // purchases shown
	shopTabGifts     = 1000 // gifts read back for the state of the purchases' gifts
)

// shopRow is a purchase as the tab shows it.
type shopRow struct {
	shop.Purchase
	Title         string // title of the offer, in the language of the admin; "": offer not found
	CostLabel     string
	RewardsLabel  string
	PresentsLabel string // "2 picked up · 1 waiting in the Presents box"…
}

// expansionLabels holds the expansions, which are not gifts.
var expansionLabels = map[string]i18n.Msg{shop.ExpandUnitBox: tr.N("unit slots"), shop.ExpandItemBox: tr.N("item slots"),
	shop.ExpandFriends: tr.N("friend slots")}

// lineWords writes a line of a purchase in words: "50 gems", "2 × Cure", "20 unit slots".
func (m *module) lineWords(l shop.Line) i18n.Msg {
	if e, ok := expansionLabels[l.Type]; ok {
		return tr.M("%s %s", i18n.Num(l.Count), e)
	}
	if k, ok := shop.FindCostKind(l.Type); ok && l.ID == "" && l.Type != "gems" && l.Type != "zel" && l.Type != "karma" {
		return tr.M("%s × %s", i18n.Num(l.Count), k.Label)
	}
	return m.giftWords(l.Type, l.ID, l.Count)
}

// linesWords writes the lines of a purchase, "" for none.
func (m *module) linesWords(text func(i18n.Msg) string, lines []shop.Line) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, text(m.lineWords(l)))
	}
	return strings.Join(out, ", ")
}

// loadShop loads the player's purchases, for the Shop tab.
func (m *module) loadShop(r *http.Request, v *sheetView) error {
	ctx, id := r.Context(), v.P.ID
	purchases, err := m.cfg.Shop.Purchases(ctx, shop.PurchaseFilter{UserID: id, Limit: shopTabPurchases})
	if err != nil || len(purchases) == 0 {
		return err
	}
	// The state of the gifts: claimed, pending, or absent from the box (removed). Beyond the
	// player's last shopTabGifts gifts, the state of an older gift is unknown.
	gifts, err := m.svc.ListGifts(ctx, id, shopTabGifts)
	if err != nil {
		return err
	}
	claimed := make(map[int64]bool, len(gifts))
	oldest := int64(0)
	for _, g := range gifts {
		claimed[g.PresentID] = g.Claimed
		if oldest == 0 || g.PresentID < oldest {
			oldest = g.PresentID
		}
	}
	full := len(gifts) == shopTabGifts
	titles := map[int64]string{}
	for _, p := range purchases {
		title, seen := titles[p.OfferID]
		if !seen {
			o, err := m.cfg.Shop.Offer(ctx, p.OfferID)
			switch {
			case err == nil:
				title = o.Title(v.lang)
			case errors.Is(err, shop.ErrNoOffer):
				title = ""
			default:
				return err
			}
			titles[p.OfferID] = title
		}
		row := shopRow{Purchase: p, Title: title, CostLabel: m.linesWords(v.text, p.Cost), RewardsLabel: m.linesWords(v.text, p.Rewards)}
		if row.CostLabel == "" {
			row.CostLabel = v.text(tr.N("free##cost"))
		}
		var nClaimed, nPending, nGone, nUnknown int
		for _, pid := range p.PresentIDs {
			c, ok := claimed[pid]
			switch {
			case ok && c:
				nClaimed++
			case ok:
				nPending++
			case full && pid < oldest:
				nUnknown++
			default:
				nGone++
			}
		}
		var parts []string
		for _, part := range []struct {
			n    int
			text i18n.Msg
		}{{nClaimed, tr.M("%d picked up", nClaimed)}, {nPending, tr.M("%d waiting in the Presents box", nPending)}, {nGone, tr.M("%d taken back", nGone)},
			{nUnknown, tr.M("%d too old for the box read back", nUnknown)}} {
			if part.n > 0 {
				parts = append(parts, v.text(part.text))
			}
		}
		row.PresentsLabel = strings.Join(parts, " · ")
		if len(p.PresentIDs) == 0 {
			row.PresentsLabel = v.text(tr.N("none: applied at once"))
		}
		v.ShopRows = append(v.ShopRows, row)
	}
	return nil
}
