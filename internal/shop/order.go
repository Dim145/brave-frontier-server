package shop

// The order of the shop: an offer moves within its category, a category among the others. The
// ranks (sort_order) are written again from 1, only where they change; the version of an offer
// does not change, so a purchase being confirmed is not rejected. Audited: shop.offer.order,
// shop.category.order.

import (
	"context"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/db"
)

// MoveOffer moves an offer one place up or down among the offers of its category that are not
// archived. false: it was already at that end, nothing is written.
func (s *Service) MoveOffer(ctx context.Context, actor admincore.Actor, id int64, up bool) (moved bool, err error) {
	c := offerChange(actor, "shop.offer.order", id)
	return s.move(ctx, c, "shop_offers", id, up, func(tx *db.Tx) (db.Result, error) {
		o, err := loadOffer(ctx, tx, id)
		if err != nil {
			return db.Result{}, err
		}
		c.summary = tr.M("offer \"%s\": order", o.TitleEN)
		if o.State == StateArchived {
			return db.Result{}, ErrOfferState
		}
		return tx.Exec(ctx, "SELECT id, sort_order FROM shop_offers WHERE category_id = $1 AND state <> 'archived' ORDER BY sort_order, id;", o.CategoryID)
	})
}

// MoveCategory moves a category one place up or down among those that are not archived. false:
// it was already at that end, nothing is written.
func (s *Service) MoveCategory(ctx context.Context, actor admincore.Actor, id int64, up bool) (moved bool, err error) {
	c := &change{actor: actor, action: "shop.category.order", kind: "category", target: itoa(id)}
	return s.move(ctx, c, "shop_categories", id, up, func(tx *db.Tx) (db.Result, error) {
		cat, err := loadCategory(ctx, tx, id)
		if err != nil {
			return db.Result{}, err
		}
		c.summary = tr.M("category \"%s\": order", cat.TitleEN)
		if cat.State == CategoryArchived {
			return db.Result{}, ErrOfferState
		}
		return tx.Exec(ctx, "SELECT id, sort_order FROM shop_categories WHERE state <> 'archived' ORDER BY sort_order, id;")
	})
}

// move swaps id with its neighbour among the rows siblings returns (in order) and writes the
// ranks of table that change, with the audit line, in one transaction.
func (s *Service) move(ctx context.Context, c *change, table string, id int64, up bool, siblings func(*db.Tx) (db.Result, error)) (moved bool, err error) {
	err = s.gameTx(ctx, func(tx *db.Tx) error {
		res, err := siblings(tx)
		if err != nil {
			return err
		}
		ids, ranks, at := []int64{}, map[int64]int64{}, -1
		for i, r := range res.Rows() {
			n := r.Int64("id")
			ids, ranks[n] = append(ids, n), r.Int64("sort_order")
			if n == id {
				at = i
			}
		}
		to := at + 1
		if up {
			to = at - 1
		}
		if at < 0 || to < 0 || to >= len(ids) {
			return nil
		}
		ids[at], ids[to] = ids[to], ids[at]
		for i, n := range ids {
			if ranks[n] == int64(i+1) {
				continue
			}
			if _, err := tx.Exec(ctx, "UPDATE "+table+" SET sort_order = $1, updated_at = $2 WHERE id = $3;", int64(i+1), s.unixNow(), n); err != nil {
				return err
			}
		}
		moved = true
		c.before, c.after = map[string]any{"rank": at + 1}, map[string]any{"rank": to + 1, "order": ids}
		_, err = audit.Write(ctx, tx, c.entry(audit.ResultOK, ""))
		return err
	})
	if err != nil {
		s.refused(ctx, c, err)
		return false, err
	}
	return moved, nil
}
