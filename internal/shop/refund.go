package shop

// The refund of a purchase (docs/web/shop.md § 12, decision 6): only if nothing has
// been claimed. The purchase's gifts are removed, the costs returned as gifts, the
// consumed units are not returned (they would come back at level 1). The stock and the
// player's limit are given back. One transaction, audited (shop.purchase.refund).

import (
	"context"

	"bfserver/internal/admincore"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// loadPurchase returns a purchase; ErrNoPurchase if it does not exist.
func loadPurchase(ctx context.Context, d db.Database, id int64) (Purchase, error) {
	rows, err := d.Exec(ctx, "SELECT "+purchaseColumns+" FROM shop_purchases WHERE id = $1;", id)
	if err != nil {
		return Purchase{}, err
	}
	if rows.Empty() {
		return Purchase{}, ErrNoPurchase
	}
	return readPurchase(rows.At(0)), nil
}

// Purchase returns a purchase; ErrNoPurchase if it does not exist.
func (s *Service) Purchase(ctx context.Context, id int64) (p Purchase, err error) {
	defer db.Recover(&err)
	return loadPurchase(ctx, s.db, id)
}

// refundKind returns the gift that gives back a cost line (present_type, target_id); 0 for
// a unit, which is not given back.
func refundKind(l Line) (code int32, id string) {
	switch l.Type {
	case CostGems:
		return 8, ""
	case CostZel:
		return 3, ""
	case CostKarma:
		return 11, ""
	case CostGuildTokens:
		return 8002, ""
	case CostEventToken:
		return 8004, l.ID
	case CostItem:
		return itemPresentType(l.ID), l.ID
	}
	return 0, ""
}

// itemPresentType returns an item's gift type from item_mst.item_type: material (2) 5,
// sphere (3, 6) 7, otherwise item 4. All three are claimed the same way (AddUserItem).
func itemPresentType(id string) int32 {
	n, _ := atoi(id)
	if c := cache.Instance(); c != nil {
		for _, it := range c.ItemMst() {
			if int64(int32(it.ID)) != n {
				continue
			}
			switch int32(it.ItemType) {
			case 2:
				return 5
			case 3, 6:
				return 7
			}
			return 4
		}
	}
	return 4
}

// MaxRefundReason is the length of the reason of a refund, in characters: what the page announces
// and what the audit entry keeps.
const MaxRefundReason = 500

// Refund refunds a purchase (admin, players.write, sensitive mode). Rejections:
// ErrNoPurchase, ErrRefunded (already refunded), ErrApplied (expansion applied),
// ErrClaimed (a gift already claimed), admincore.ErrNoPlayer (player deleted). It returns
// the purchase after refund. Audited: shop.purchase.refund (target: the player).
func (s *Service) Refund(ctx context.Context, actor admincore.Actor, purchaseID int64, reason string) (Purchase, error) {
	reason = truncate(cleanText(reason, false), MaxRefundReason)
	c := &change{actor: actor, action: "shop.purchase.refund", kind: "player",
		summary: tr.M("refund of the purchase %d", purchaseID), after: map[string]any{"purchase": purchaseID, "reason": reason}}
	err := s.write(ctx, c, func(tx *db.Tx) error {
		p, err := loadPurchase(ctx, tx, purchaseID)
		if err != nil {
			return err
		}
		c.target = p.UserID
		c.before = purchaseAudit(p)
		switch {
		case p.State != PurchaseDone:
			return ErrRefunded
		case len(p.Applied()) > 0:
			return ErrApplied
		}
		for _, pid := range p.PresentIDs {
			rows, err := tx.Exec(ctx, "SELECT is_receipt FROM user_presents WHERE present_id = $1 AND user_id = $2;", pid, p.UserID)
			if err != nil {
				return err
			}
			if !rows.Empty() && rows.At(0).Int64("is_receipt") != 0 {
				return ErrClaimed
			}
		}
		info, err := tx.Exec(ctx, "SELECT gumi_user_id FROM user_info WHERE id = $1;", p.UserID)
		if err != nil {
			return err
		}
		if info.Empty() {
			return admincore.ErrNoPlayer
		}
		identity := gme.UserIdentity{GumiUserID: info.At(0).String("gumi_user_id"), UserID: p.UserID}
		var removed int64
		for _, pid := range p.PresentIDs {
			res, err := tx.Exec(ctx, "DELETE FROM user_presents WHERE present_id = $1 AND user_id = $2 AND is_receipt = 0;", pid, p.UserID)
			if err != nil {
				return err
			}
			removed += res.AffectedRows()
		}
		offer, err := loadOffer(ctx, tx, p.OfferID)
		if err != nil {
			return err
		}
		lang, err := gme.PlayerLanguage(ctx, tx, p.UserID)
		if err != nil {
			return err
		}
		text := RefundText(&offer, lang)
		var gifts []int64
		for _, l := range p.Cost {
			code, id := refundKind(l)
			if code == 0 {
				continue
			}
			size := int64(9999)
			if k, ok := admincore.FindGiftKind(admincore.GiftKindName(code)); ok {
				size = k.Max
			}
			for left := l.Count; left > 0; left -= size {
				if err := gme.AddUserPresent(ctx, tx, identity, code, id, int32(min(left, size)), 0, text, 0); err != nil {
					return err
				}
				last, err := tx.Exec(ctx, "SELECT MAX(present_id) AS id FROM user_presents WHERE user_id = $1;", p.UserID)
				if err != nil {
					return err
				}
				gifts = append(gifts, last.At(0).Int64("id"))
			}
		}
		// The stock and the player's limit are given back.
		if _, err := tx.Exec(ctx, "UPDATE shop_offers SET sold = sold - $1 WHERE id = $2 AND sold >= $1;", p.Quantity, p.OfferID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE shop_player_counts SET count = count - $1"+
			" WHERE offer_id = $2 AND user_id = $3 AND window_key = $4 AND count >= $1;",
			p.Quantity, p.OfferID, p.UserID, p.WindowKey); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, "UPDATE shop_purchases SET state = 'refunded', refunded_at = $1, refunded_by = $2,"+
			" refund_present_ids = $3 WHERE id = $4 AND state = 'done';", s.unixNow(), actorLabel(actor), joinIDs(gifts), p.ID)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return ErrRefunded
		}
		c.summary = tr.M("refund of the purchase %d (offer %d \"%s\" ×%d): %d gift(s) removed, %d refund gift(s)",
			p.ID, p.OfferID, offer.TitleEN, p.Quantity, removed, len(gifts))
		c.after = map[string]any{"purchase": p.ID, "gifts_withdrawn": removed, "gifts_returned": gifts, "cost_returned": p.Cost,
			"units_not_returned": p.ConsumedUnits, "reason": reason}
		return nil
	})
	if err != nil {
		return Purchase{}, err
	}
	return s.Purchase(ctx, purchaseID)
}
