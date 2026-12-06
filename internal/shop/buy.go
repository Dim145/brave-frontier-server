package shop

// The purchase (docs/web/shop.md § 5): a single transaction, opened by gme.NewTransaction
// (game write lock first). Replay, reload of the offer, stock, per-player limit, debit of
// each cost, expansions, gem cap, delivery through the Presents box, record and audit. A
// rejection or an error at any step cancels everything.

import (
	"context"
	"encoding/json"
	"slices"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
)

const maxGems = admincore.MaxGems

// BuyRequest is a requested purchase.
type BuyRequest struct {
	UserID     string
	OfferID    int64
	Version    int64   // the version shown to the player (Quote.View.Version); another one: RefuseChanged
	Quantity   int64   // 0: 1; always 1 for native
	Channel    string  // ChannelPage or ChannelNative
	RequestKey string  // replay token: the page, a single-use token (NewRequestKey); native, NativeRequestKey(RequestTag)
	Units      []int64 // user_unit_id chosen for unit costs (page only), exactly the requested number
}

// ConsumedUnit is a unit given as payment.
type ConsumedUnit struct {
	UserUnitID int64 `json:"user_unit_id"`
	UnitID     int64 `json:"unit_id"`
	Level      int64 `json:"level"`
	Omni       int64 `json:"omni,omitempty"`
}

// Purchase is a completed purchase (shop_purchases).
type Purchase struct {
	ID               int64
	OfferID          int64
	OfferVersion     int64
	UserID           string
	Quantity         int64
	WindowKey        int64
	Channel          string
	RequestKey       string
	Cost             []Line // debited totals, quantity included
	Rewards          []Line // delivered totals (gifts) or applied totals (expansions)
	ConsumedUnits    []ConsumedUnit
	PresentIDs       []int64 // gifts created
	State            string  // PurchaseDone, PurchaseRefunded
	CreatedAt        int64
	RefundedAt       int64
	RefundedBy       string
	RefundPresentIDs []int64 // gifts of the refund
	// Replayed is true when Buy recognized an already-served token: the original purchase is
	// returned as is, nothing was debited or delivered this time.
	Replayed bool
}

// Applied returns the expansions applied directly.
func (p *Purchase) Applied() []Line {
	var out []Line
	for _, l := range p.Rewards {
		if IsExpansion(l.Type) {
			out = append(out, l)
		}
	}
	return out
}

const purchaseColumns = "id, offer_id, offer_version, user_id, quantity, window_key, channel, request_key, cost_json," +
	" rewards_json, consumed_units, present_ids, state, created_at, refunded_at, refunded_by, refund_present_ids"

func readPurchase(r db.Row) Purchase {
	p := Purchase{ID: r.Int64("id"), OfferID: r.Int64("offer_id"), OfferVersion: r.Int64("offer_version"),
		UserID: r.String("user_id"), Quantity: r.Int64("quantity"), WindowKey: r.Int64("window_key"),
		Channel: r.String("channel"), RequestKey: r.String("request_key"), State: r.String("state"),
		CreatedAt: r.Int64("created_at"), RefundedAt: r.Int64("refunded_at"), RefundedBy: r.String("refunded_by"),
		PresentIDs: splitIDs(r.String("present_ids")), RefundPresentIDs: splitIDs(r.String("refund_present_ids"))}
	_ = json.Unmarshal([]byte(r.String("cost_json")), &p.Cost)
	_ = json.Unmarshal([]byte(r.String("rewards_json")), &p.Rewards)
	if text := r.String("consumed_units"); text != "" {
		_ = json.Unmarshal([]byte(text), &p.ConsumedUnits)
	}
	return p
}

func purchaseByKey(ctx context.Context, d db.Database, userID, key string) (Purchase, bool, error) {
	rows, err := d.Exec(ctx, "SELECT "+purchaseColumns+" FROM shop_purchases WHERE user_id = $1 AND request_key = $2;", userID, key)
	if err != nil || rows.Empty() {
		return Purchase{}, false, err
	}
	return readPurchase(rows.At(0)), true, nil
}

// debitSQL is the guarded debit of a user_info currency; one row returned if the balance
// was sufficient.
var debitSQL = map[string]string{
	CostGems:        "UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $1 RETURNING gems;",
	CostZel:         "UPDATE user_info SET zel = zel - $1 WHERE id = $2 AND zel >= $1 RETURNING zel;",
	CostKarma:       "UPDATE user_info SET karma = karma - $1 WHERE id = $2 AND karma >= $1 RETURNING karma;",
	CostGuildTokens: "UPDATE user_info SET guild_tokens = guild_tokens - $1 WHERE id = $2 AND guild_tokens >= $1 RETURNING guild_tokens;",
}

// expandSQL is an expansion guarded by its cap ($3).
var expandSQL = map[string]string{
	ExpandUnitBox: "UPDATE user_info SET max_unit_count = max_unit_count + $1 WHERE id = $2 AND max_unit_count + $1 <= $3 RETURNING max_unit_count;",
	ExpandItemBox: "UPDATE user_info SET max_warehouse_count = max_warehouse_count + $1 WHERE id = $2 AND max_warehouse_count + $1 <= $3 RETURNING max_warehouse_count;",
	ExpandFriends: "UPDATE user_info SET max_friend_count = max_friend_count + $1 WHERE id = $2 AND max_friend_count + $1 <= $3 RETURNING max_friend_count;",
}

// Buy buys. It returns the completed purchase, the original purchase for an already-served
// token (Replayed), or a *Refusal (nothing is debited). See docs/web/shop.md, "Service API".
func (s *Service) Buy(ctx context.Context, req BuyRequest) (p Purchase, err error) {
	q := req.Quantity
	if q == 0 {
		q = 1
	}
	switch {
	case !ValidRequestKey(req.RequestKey):
		err = refuse(RefuseBadRequest, tr.N("invalid replay token"))
	case !admincore.ValidPlayerID(req.UserID):
		err = refuse(RefusePlayer, tr.N("invalid player id"))
	case req.Channel != ChannelPage && req.Channel != ChannelNative:
		err = refuse(RefuseBadRequest, tr.M("channel %s", req.Channel))
	case req.Channel == ChannelNative && len(req.Units) > 0:
		err = refuse(RefuseBadRequest, tr.N("no units as payment on the native channel"))
	case q < 1:
		err = &Refusal{Code: RefuseQuantity, N: 1, Detail: tr.M("quantity %d", q)}
	}
	if err != nil {
		s.log.Info("Shop: user "+req.UserID+" refused for offer "+itoa(req.OfferID), "rejection", err.Error())
		return Purchase{}, err
	}
	now := s.unixNow()
	err = s.gameTx(ctx, func(tx *db.Tx) error {
		var err error
		p, err = s.buyIn(ctx, tx, req, q, now)
		return err
	})
	switch {
	case err != nil && AsRefusal(err) != nil:
		s.log.Info("Shop: user "+req.UserID+" refused for offer "+itoa(req.OfferID), "rejection", err.Error())
		return Purchase{}, err
	case err != nil:
		s.log.Error("Shop: purchase failed", "player", req.UserID, "offer", req.OfferID, "error", err)
		return Purchase{}, err
	case p.Replayed:
		s.log.Info("Shop: user " + req.UserID + " replayed purchase " + itoa(p.ID) + " (offer " + itoa(p.OfferID) + ")")
	default:
		s.log.Info("Shop: user "+req.UserID+" bought offer "+itoa(p.OfferID)+" x"+itoa(p.Quantity)+" ("+p.Channel+")",
			"purchase", p.ID, "gifts", len(p.PresentIDs), "units", len(p.ConsumedUnits))
	}
	return p, nil
}

// buyIn is the purchase, inside Buy's transaction.
func (s *Service) buyIn(ctx context.Context, tx *db.Tx, req BuyRequest, q, now int64) (Purchase, error) {
	// 1. Replay: an already-served token returns the original purchase, without debiting anything.
	if prev, ok, err := purchaseByKey(ctx, tx, req.UserID, req.RequestKey); err != nil || ok {
		prev.Replayed = ok
		return prev, err
	}

	// 2. The player and the offer, reloaded under the lock.
	player, err := loadPlayer(ctx, tx, req.UserID)
	if err != nil {
		return Purchase{}, err
	}
	offer, err := loadOffer(ctx, tx, req.OfferID)
	if err == ErrNoOffer {
		return Purchase{}, refuse(RefuseNoOffer, tr.M("offer %d unknown", req.OfferID))
	}
	if err != nil {
		return Purchase{}, err
	}
	var cat *Category
	if offer.CategoryID != 0 {
		if c, err := loadCategory(ctx, tx, offer.CategoryID); err == nil {
			cat = &c
		} else if err != ErrNoCategory {
			return Purchase{}, err
		}
	}
	if r := checkOpen(&offer, cat, player, req.Channel, now); r != nil {
		return Purchase{}, r
	}
	if offer.Version != req.Version {
		return Purchase{}, refuse(RefuseChanged, tr.M("version %d requested, %d on sale", req.Version, offer.Version))
	}
	if r := checkQuantity(&offer, req.Channel, q); r != nil {
		return Purchase{}, r
	}
	if _, problems := CheckOfferInput(offer.OfferInput); len(problems) > 0 {
		return Purchase{}, refuse(RefuseInvalidOffer, problems[0].Msg)
	}
	cost, rewards := scale(offer.Cost, q), scale(offer.Rewards, q)

	// 3. Global stock, guarded.
	sold, err := tx.Exec(ctx,
		"UPDATE shop_offers SET sold = sold + $1 WHERE id = $2 AND state = 'active' AND version = $3"+
			" AND (global_stock IS NULL OR sold + $1 <= global_stock) RETURNING sold;",
		q, offer.ID, offer.Version)
	if err != nil {
		return Purchase{}, err
	}
	if sold.Empty() {
		return Purchase{}, refuse(RefuseSoldOut, tr.M("stock %d, sold %d", offer.GlobalStock, offer.Sold))
	}

	// 4. Per-player limit, guarded (the Bazaar's scheme, PurchaseExchange).
	window := offer.WindowKey(now)
	if offer.PlayerLimit > 0 {
		limited := &Refusal{Code: RefuseLimit, RenewsAt: offer.RenewsAt(now), Detail: tr.M("limit %d", offer.PlayerLimit)}
		if q > offer.PlayerLimit {
			return Purchase{}, limited
		}
		counted, err := tx.Exec(ctx,
			"INSERT INTO shop_player_counts (offer_id, user_id, window_key, count) VALUES ($1, $2, $3, $4)"+
				" ON CONFLICT(offer_id, user_id, window_key) DO UPDATE SET count = count + $4"+
				" WHERE count + $4 <= $5 RETURNING count;",
			offer.ID, req.UserID, window, q, offer.PlayerLimit)
		if err != nil {
			return Purchase{}, err
		}
		if counted.Empty() {
			return Purchase{}, limited
		}
	}

	// 5. Debit of each cost.
	identity := player.identity()
	for _, l := range cost {
		var res db.Result
		switch l.Type {
		case CostUnit:
			continue
		case CostItem:
			id, _ := atoi(l.ID)
			res, err = tx.Exec(ctx, "UPDATE user_items SET item_num = item_num - $1 WHERE user_id = $2 AND item_id = $3"+
				" AND item_num >= $1 RETURNING item_num;", l.Count, req.UserID, id)
		case CostEventToken:
			res, err = tx.Exec(ctx, "UPDATE user_event_tokens SET count = count - $1 WHERE user_id = $2 AND token_id = $3"+
				" AND count >= $1 RETURNING count;", l.Count, req.UserID, l.ID)
		default:
			sql, ok := debitSQL[l.Type]
			if !ok {
				return Purchase{}, refuse(RefuseInvalidOffer, tr.M("cost %s", l.Type))
			}
			res, err = tx.Exec(ctx, sql, l.Count, req.UserID)
		}
		if err != nil {
			return Purchase{}, err
		}
		if res.Empty() {
			return Purchase{}, &Refusal{Code: RefuseNotEnough, What: l.Type, Detail: tr.M("%s %s ×%d", l.Type, l.ID, l.Count)}
		}
	}
	consumed, err := consumeUnits(ctx, tx, identity, cost, req.Units)
	if err != nil {
		return Purchase{}, err
	}

	// 6. Expansions, applied directly within the ShopUse caps.
	for _, l := range rewards {
		if !IsExpansion(l.Type) {
			continue
		}
		res, err := tx.Exec(ctx, expandSQL[l.Type], l.Count, req.UserID, expansionCap(l.Type, player.Level))
		if err != nil {
			return Purchase{}, err
		}
		if res.Empty() {
			return Purchase{}, &Refusal{Code: RefuseExpansionCap, What: l.Type, Detail: tr.M("%s +%d", l.Type, l.Count)}
		}
	}

	// 7. Gem cap: the balance after debit, the pending gems and those of the purchase.
	if g := gemsIn(rewards); g > 0 {
		gems, err := tx.Exec(ctx, "SELECT gems FROM user_info WHERE id = $1;", req.UserID)
		if err != nil {
			return Purchase{}, err
		}
		pending, err := pendingGems(ctx, tx, req.UserID)
		if err != nil {
			return Purchase{}, err
		}
		if r := checkGemsCap(gems.At(0).Int64("gems"), pending, g); r != nil {
			return Purchase{}, r
		}
	}

	// 8. Delivery through the Presents box.
	text := GiftText(&offer, player.Language)
	presents, err := deliver(ctx, tx, identity, rewards, text)
	if err != nil {
		return Purchase{}, err
	}

	// 9. Record: the purchase, with cost and content frozen, then the audit.
	costJSON, _ := json.Marshal(cost)
	rewardsJSON, _ := json.Marshal(rewards)
	unitsJSON := ""
	if len(consumed) > 0 {
		b, _ := json.Marshal(consumed)
		unitsJSON = string(b)
	}
	if _, err := tx.Exec(ctx,
		"INSERT INTO shop_purchases (offer_id, offer_version, user_id, quantity, window_key, channel, request_key,"+
			" cost_json, rewards_json, consumed_units, present_ids, state, created_at)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'done', $12);",
		offer.ID, offer.Version, req.UserID, q, window, req.Channel, req.RequestKey,
		string(costJSON), string(rewardsJSON), unitsJSON, joinIDs(presents), now); err != nil {
		return Purchase{}, err
	}
	last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_purchases;")
	if err != nil {
		return Purchase{}, err
	}
	p := Purchase{ID: last.At(0).Int64("id"), OfferID: offer.ID, OfferVersion: offer.Version, UserID: req.UserID,
		Quantity: q, WindowKey: window, Channel: req.Channel, RequestKey: req.RequestKey, Cost: cost, Rewards: rewards,
		ConsumedUnits: consumed, PresentIDs: presents, State: PurchaseDone, CreatedAt: now}
	_, err = audit.Write(ctx, tx, audit.Entry{ActorKind: audit.ActorPlayer, ActorID: req.UserID, ActorName: player.Name,
		Action: "shop.purchase.buy", TargetKind: "player", TargetID: req.UserID,
		Summary: i18n.Encode(tr.M("purchase of the offer %d \"%s\" ×%d (%s)", offer.ID, offer.TitleEN, q, req.Channel)),
		After:   purchaseAudit(p)})
	return p, err
}

// purchaseAudit returns the purchase for the audit log (without the replay token).
func purchaseAudit(p Purchase) map[string]any {
	out := map[string]any{"purchase": p.ID, "offer": p.OfferID, "version": p.OfferVersion, "quantity": p.Quantity,
		"channel": p.Channel, "window": p.WindowKey, "cost": p.Cost, "rewards": p.Rewards, "gifts": p.PresentIDs,
		"state": p.State}
	if len(p.ConsumedUnits) > 0 {
		out["units_consumed"] = p.ConsumedUnits
	}
	return out
}

// consumeUnits takes the chosen units, checked then deleted (equipped spheres returned to
// item storage first, like UnitSell). Exactly the requested number of each species is
// required, and each unit must be free: not in a squad or a saved team (including the leader
// of the active squad, the unit shown to friends), not a trial or Grand Quest unit, not a
// favorite, not bound (DBB). The guards are repeated in the DELETE.
func consumeUnits(ctx context.Context, tx *db.Tx, identity gme.UserIdentity, cost []Line, chosen []int64) ([]ConsumedUnit, error) {
	need := map[int64]int64{}
	var total int64
	for _, l := range cost {
		if l.Type == CostUnit {
			id, _ := atoi(l.ID)
			need[id] += l.Count
			total += l.Count
		}
	}
	if int64(len(chosen)) != total {
		return nil, &Refusal{Code: RefuseUnitChoice, N: total, Detail: tr.M("%d unit(s) chosen, %d expected", len(chosen), total)}
	}
	if total == 0 {
		return nil, nil
	}
	sorted := slices.Clone(chosen)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(chosen) {
		return nil, &Refusal{Code: RefuseUnitChoice, N: total, Detail: tr.N("unit chosen twice")}
	}
	got := map[int64]int64{}
	var out []ConsumedUnit
	for _, uid := range chosen {
		rows, err := tx.Exec(ctx,
			"SELECT u.user_unit_id, u.unit_id, u.unit_lvl, u.omni_level FROM user_units u"+
				" WHERE u.user_id = $1 AND u.user_unit_id = $2 AND u.favorite_flg = 0"+
				" AND NOT EXISTS (SELECT 1 FROM user_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
				" AND NOT EXISTS (SELECT 1 FROM user_trial_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
				" AND NOT EXISTS (SELECT 1 FROM user_campaign_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
				" AND NOT EXISTS (SELECT 1 FROM user_unit_dbb b WHERE b.user_id = $1"+
				" AND (b.user_unit_id = u.user_unit_id OR b.bonded_user_unit_id = u.user_unit_id));",
			identity.UserID, uid)
		if err != nil {
			return nil, err
		}
		if rows.Empty() {
			return nil, refuse(RefuseUnitProtected, tr.M("unit %d protected or missing", uid))
		}
		r := rows.At(0)
		unitID := r.Int64("unit_id")
		got[unitID]++
		if got[unitID] > need[unitID] {
			return nil, &Refusal{Code: RefuseUnitChoice, N: total, Detail: tr.M("unit %d (%d): species not requested or in excess", uid, unitID)}
		}
		out = append(out, ConsumedUnit{UserUnitID: uid, UnitID: unitID, Level: r.Int64("unit_lvl"), Omni: r.Int64("omni_level")})
	}
	if _, err := gme.ReturnEquippedSpheres(ctx, tx, identity, joinIDs(chosen)); err != nil {
		return nil, err
	}
	for _, uid := range chosen {
		res, err := tx.Exec(ctx,
			"DELETE FROM user_units WHERE user_id = $1 AND user_unit_id = $2 AND favorite_flg = 0"+
				" AND NOT EXISTS (SELECT 1 FROM user_decks d WHERE d.user_id = $1 AND d.user_unit_id = $2)"+
				" AND NOT EXISTS (SELECT 1 FROM user_trial_decks d WHERE d.user_id = $1 AND d.user_unit_id = $2)"+
				" AND NOT EXISTS (SELECT 1 FROM user_campaign_decks d WHERE d.user_id = $1 AND d.user_unit_id = $2)"+
				" AND NOT EXISTS (SELECT 1 FROM user_unit_dbb b WHERE b.user_id = $1"+
				" AND (b.user_unit_id = $2 OR b.bonded_user_unit_id = $2));",
			identity.UserID, uid)
		if err != nil {
			return nil, err
		}
		if res.AffectedRows() != 1 {
			return nil, refuse(RefuseUnitProtected, tr.M("unit %d protected or missing", uid))
		}
	}
	return out, nil
}

// deliver creates one gift per content line (one unit per gift; the other types in bundles
// capped at their bound), with text text; expansions are skipped (applied directly). It
// returns the created present_id values.
func deliver(ctx context.Context, tx *db.Tx, identity gme.UserIdentity, rewards []Line, text string) ([]int64, error) {
	var ids []int64
	for _, l := range rewards {
		if IsExpansion(l.Type) {
			continue
		}
		k, ok := admincore.FindGiftKind(l.Type)
		if !ok {
			return nil, refuse(RefuseInvalidOffer, tr.M("content %s", l.Type))
		}
		size := chunkSize(k)
		for left := l.Count; left > 0; left -= size {
			n := min(left, size)
			if err := gme.AddUserPresent(ctx, tx, identity, k.Code, l.ID, int32(n), 0, text, l.Param); err != nil {
				return nil, err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(present_id) AS id FROM user_presents WHERE user_id = $1;", identity.UserID)
			if err != nil {
				return nil, err
			}
			ids = append(ids, last.At(0).Int64("id"))
		}
	}
	return ids, nil
}
