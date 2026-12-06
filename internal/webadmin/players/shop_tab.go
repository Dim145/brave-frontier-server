package players

// "Shop" tab of a player's sheet (shop, batch B2, docs/web/shop.md § 8): their latest
// purchases (internal/shop), with their cost, their content, their state and what became of
// their gifts (claimed, pending, removed). The refund is done on the purchase page, in the
// "Shop" module (/shop/purchases/{id}).

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/shop"
	"bfserver/internal/web"
)

const (
	shopTabPurchases = 100  // purchases shown
	shopTabGifts     = 1000 // gifts read back for the state of the purchases' gifts
)

// shopRow is a purchase as the tab shows it.
type shopRow struct {
	shop.Purchase
	Title         string // English title of the offer; "": offer not found
	ChannelLabel  string
	CostLabel     string
	RewardsLabel  string
	PresentsLabel string // "2 claimed · 1 pending"…
}

// expansionLabels holds the expansions, which are not gifts.
var expansionLabels = map[string]i18n.Msg{shop.ExpandUnitBox: tr.N("unit slots"), shop.ExpandItemBox: tr.N("item slots"),
	shop.ExpandFriends: tr.N("friend slots")}

// lineName returns the name of a unit or an item of the catalog ("": unknown).
func lineName(snap *catalog.Snapshot, kind, id string) string {
	n, err := strconv.ParseInt(id, 10, 32)
	if err != nil || snap == nil {
		return ""
	}
	switch kind {
	case "unit":
		if u, ok := snap.Unit(int32(n)); ok {
			return u.Name
		}
	case "item", "material", "sphere":
		if it, ok := snap.Item(int32(n)); ok {
			return it.Name
		}
	}
	return ""
}

// lineLabel returns "50 gems", "2 × item Cure (20000)", "20 unit slots".
func lineLabel(lang string, snap *catalog.Snapshot, label string, l shop.Line) string {
	if l.ID == "" {
		return web.Number(lang, l.Count) + " " + label
	}
	id := l.ID
	if name := lineName(snap, l.Type, l.ID); name != "" {
		id = name + " (" + l.ID + ")"
	}
	return web.Number(lang, l.Count) + " × " + label + " " + id
}

func costLabel(lang string, text func(i18n.Msg) string, snap *catalog.Snapshot, lines []shop.Line) string {
	if len(lines) == 0 {
		return text(tr.N("free##cost"))
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		label := l.Type
		if k, ok := shop.FindCostKind(l.Type); ok {
			label = text(k.Label)
		}
		out = append(out, lineLabel(lang, snap, label, l))
	}
	return strings.Join(out, ", ")
}

func rewardsLabel(lang string, text func(i18n.Msg) string, snap *catalog.Snapshot, lines []shop.Line) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		label := l.Type
		if k, ok := admincore.FindGiftKind(l.Type); ok {
			label = text(k.Label)
		} else if e, ok := expansionLabels[l.Type]; ok {
			label = text(e)
		}
		out = append(out, lineLabel(lang, snap, label, l))
	}
	return strings.Join(out, ", ")
}

func channelLabel(text func(i18n.Msg) string, ch string) string {
	switch ch {
	case shop.ChannelPage:
		return text(tr.N("page"))
	case shop.ChannelNative:
		return text(tr.N("native"))
	}
	return ch
}

// loadShop loads the player's purchases, for the Shop tab.
func (m *module) loadShop(r *http.Request, v *sheetView) error {
	ctx, id, snap := r.Context(), v.P.ID, m.snapshot()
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
				title = o.TitleEN
			case errors.Is(err, shop.ErrNoOffer):
				title = ""
			default:
				return err
			}
			titles[p.OfferID] = title
		}
		row := shopRow{Purchase: p, Title: title, ChannelLabel: channelLabel(v.text, p.Channel),
			CostLabel: costLabel(v.lang, v.text, snap, p.Cost), RewardsLabel: rewardsLabel(v.lang, v.text, snap, p.Rewards)}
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
		}{{nClaimed, tr.M("%d claimed", nClaimed)}, {nPending, tr.M("%d pending", nPending)}, {nGone, tr.M("%d removed", nGone)},
			{nUnknown, tr.M("%d too old for the box read back", nUnknown)}} {
			if part.n > 0 {
				parts = append(parts, v.text(part.text))
			}
		}
		row.PresentsLabel = strings.Join(parts, " · ")
		if len(p.PresentIDs) == 0 {
			row.PresentsLabel = v.text(tr.N("none (expansion applied)"))
		}
		v.ShopRows = append(v.ShopRows, row)
	}
	return nil
}
