package shop

// The purchase log and the statistics (docs/web/shop.md § 11): per offer, and for the
// whole shop the gems created and spent per day (Paris time).

import (
	"context"
	"encoding/json"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// PurchaseFilter holds the criteria of a purchase log read. An empty field (or 0) does not
// filter.
type PurchaseFilter struct {
	OfferID int64
	UserID  string
	State   string // PurchaseDone, PurchaseRefunded
	From    int64  // created_at >= From
	To      int64  // created_at < To (0: unbounded)
	Limit   int    // 50 by default, 10,000 at most
	Offset  int
}

func (f PurchaseFilter) limit() int64 {
	switch {
	case f.Limit <= 0:
		return 50
	case f.Limit > 10000:
		return 10000
	}
	return int64(f.Limit)
}

// Purchases returns the purchases matching the filter, newest first.
func (s *Service) Purchases(ctx context.Context, f PurchaseFilter) (out []Purchase, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT "+purchaseColumns+" FROM shop_purchases"+
			" WHERE ($1 = 0 OR offer_id = $1) AND ($2 = '' OR user_id = $2) AND ($3 = '' OR state = $3)"+
			" AND created_at >= $4 AND ($5 = 0 OR created_at < $5)"+
			" ORDER BY id DESC LIMIT $6 OFFSET $7;",
		f.OfferID, f.UserID, f.State, f.From, f.To, f.limit(), int64(max(f.Offset, 0)))
	if err != nil {
		return nil, err
	}
	out = make([]Purchase, 0, rows.Len())
	for _, r := range rows.Rows() {
		out = append(out, readPurchase(r))
	}
	return out, nil
}

// CountPurchases returns the number of purchases matching the filter (Limit and Offset
// ignored).
func (s *Service) CountPurchases(ctx context.Context, f PurchaseFilter) (n int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT COUNT(*) AS n FROM shop_purchases"+
			" WHERE ($1 = 0 OR offer_id = $1) AND ($2 = '' OR user_id = $2) AND ($3 = '' OR state = $3)"+
			" AND created_at >= $4 AND ($5 = 0 OR created_at < $5);",
		f.OfferID, f.UserID, f.State, f.From, f.To)
	if err != nil || rows.Empty() {
		return 0, err
	}
	return rows.At(0).Int64("n"), nil
}

// OfferStats is the summary of an offer.
type OfferStats struct {
	Purchases int64 // purchases made, refunded ones excluded
	Quantity  int64 // quantity sold, refunded ones excluded
	Buyers    int64 // distinct buyers, refunded ones excluded
	Refunds   int64 // refunded purchases
	// Spent is the total debited, per cost ("gems", "zel", "karma", "guild_tokens",
	// "item:<id>", "event_token:<id>", "unit:<id>"), refunded ones excluded.
	Spent map[string]int64
	// Given is the total delivered, per content ("gems", "unit:<id>", "unit_box"…).
	Given           map[string]int64
	UnitsConsumed   int64
	PresentsClaimed int64 // purchase gifts claimed in game
	PresentsPending int64 // still in the box
	PresentsGone    int64 // removed (refund, removal by hand) or player deleted
	Sold            int64 // the offer's counter
	StockLeft       int64 // Unlimited without stock
}

func lineKey(l Line) string {
	if l.ID == "" {
		return l.Type
	}
	return l.Type + ":" + l.ID
}

// OfferStats returns the summary of an offer; ErrNoOffer if it does not exist.
func (s *Service) OfferStats(ctx context.Context, id int64) (st OfferStats, err error) {
	defer db.Recover(&err)
	o, err := loadOffer(ctx, s.db, id)
	if err != nil {
		return st, err
	}
	st.Sold, st.StockLeft = o.Sold, Unlimited
	if o.GlobalStock > 0 {
		st.StockLeft = max(o.GlobalStock-o.Sold, 0)
	}
	st.Spent, st.Given = map[string]int64{}, map[string]int64{}
	rows, err := s.db.Exec(ctx, "SELECT "+purchaseColumns+" FROM shop_purchases WHERE offer_id = $1 ORDER BY id;", id)
	if err != nil {
		return st, err
	}
	buyers := map[string]bool{}
	presents := map[string][]int64{} // per player
	for _, r := range rows.Rows() {
		p := readPurchase(r)
		if p.State == PurchaseRefunded {
			st.Refunds++
			continue
		}
		st.Purchases++
		st.Quantity += p.Quantity
		buyers[p.UserID] = true
		for _, l := range p.Cost {
			st.Spent[lineKey(l)] += l.Count
		}
		for _, l := range p.Rewards {
			st.Given[lineKey(l)] += l.Count
		}
		st.UnitsConsumed += int64(len(p.ConsumedUnits))
		presents[p.UserID] = append(presents[p.UserID], p.PresentIDs...)
	}
	st.Buyers = int64(len(buyers))
	for user, ids := range presents {
		if len(ids) == 0 {
			continue
		}
		first := ids[0]
		for _, x := range ids {
			first = min(first, x)
		}
		box, err := s.db.Exec(ctx, "SELECT present_id, is_receipt FROM user_presents WHERE user_id = $1 AND present_id >= $2;", user, first)
		if err != nil {
			return st, err
		}
		state := map[int64]bool{}
		for _, b := range box.Rows() {
			state[b.Int64("present_id")] = b.Int64("is_receipt") != 0
		}
		for _, x := range ids {
			claimed, ok := state[x]
			switch {
			case !ok:
				st.PresentsGone++
			case claimed:
				st.PresentsClaimed++
			default:
				st.PresentsPending++
			}
		}
	}
	return st, nil
}

// DayStats is the shop over one day (Paris time), refunded ones excluded.
type DayStats struct {
	Day       string // YYYY-MM-DD
	Purchases int64
	GemsSpent int64 // gems debited
	GemsGiven int64 // gems delivered (gifts)
}

// DailyStats returns the days of [from, to) that have purchases, in order, to monitor the
// economy (gems created and spent).
func (s *Service) DailyStats(ctx context.Context, from, to int64) (out []DayStats, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT created_at, cost_json, rewards_json FROM shop_purchases"+
		" WHERE state = 'done' AND created_at >= $1 AND created_at < $2 ORDER BY created_at;", from, to)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		var cost, rewards []Line
		_ = json.Unmarshal([]byte(r.String("cost_json")), &cost)
		_ = json.Unmarshal([]byte(r.String("rewards_json")), &rewards)
		day := gme.GameTime(r.Int64("created_at")).Format("2006-01-02")
		if len(out) == 0 || out[len(out)-1].Day != day {
			out = append(out, DayStats{Day: day})
		}
		d := &out[len(out)-1]
		d.Purchases++
		d.GemsSpent += gemsIn(cost)
		d.GemsGiven += gemsIn(rewards)
	}
	return out, nil
}
