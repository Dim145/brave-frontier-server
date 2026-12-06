package shop

// What a player sees (docs/web/shop.md § 3, availability) and the preparation of a
// purchase (confirmation page, § 6).

import (
	"context"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// PlayerState is what the shop reads about a player.
type PlayerState struct {
	UserID, GumiUserID, Name      string
	Level                         int64
	Sandbox                       bool // account in Sandbox mode
	Gems, Zel, Karma, GuildTokens int64
	UnitSlots                     int64  // purchased unit slots (max_unit_count, excluding the 400 base slots)
	ItemSlots                     int64  // max_warehouse_count
	FriendSlots                   int64  // purchased friend slots (max_friend_count)
	Language                      string // gme.PlayerLanguage (X14): "en" without a row
}

func (p PlayerState) identity() gme.UserIdentity {
	return gme.UserIdentity{GumiUserID: p.GumiUserID, UserID: p.UserID}
}

// loadPlayer returns the player; a RefusePlayer rejection if it does not exist.
func loadPlayer(ctx context.Context, d db.Database, userID string) (PlayerState, error) {
	rows, err := d.Exec(ctx, "SELECT gumi_user_id, username, level, sandbox_at, gems, zel, karma, guild_tokens,"+
		" max_unit_count, max_warehouse_count, max_friend_count FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return PlayerState{}, err
	}
	if rows.Empty() {
		return PlayerState{}, refuse(RefusePlayer, tr.M("player %s unknown", userID))
	}
	r := rows.At(0)
	p := PlayerState{UserID: userID, GumiUserID: r.String("gumi_user_id"), Name: r.String("username"),
		Level: r.Int64("level"), Sandbox: r.Int64("sandbox_at") > 0, Gems: r.Int64("gems"), Zel: r.Int64("zel"),
		Karma: r.Int64("karma"), GuildTokens: r.Int64("guild_tokens"), UnitSlots: r.Int64("max_unit_count"),
		ItemSlots: r.Int64("max_warehouse_count"), FriendSlots: r.Int64("max_friend_count")}
	if p.Language, err = gme.PlayerLanguage(ctx, d, userID); err != nil {
		return PlayerState{}, err
	}
	return p, nil
}

// Player returns a player's state (balances, level, language); a RefusePlayer rejection if
// it does not exist.
func (s *Service) Player(ctx context.Context, userID string) (p PlayerState, err error) {
	defer db.Recover(&err)
	return loadPlayer(ctx, s.db, userID)
}

// checkOpen reports whether the offer is on sale for this player, on this channel, at now.
// Checks, in order: state and category, channel, period, level, Sandbox mode.
func checkOpen(o *Offer, cat *Category, p PlayerState, channel string, now int64) *Refusal {
	switch {
	case o.State != StateActive:
		return refuse(RefuseClosed, tr.M("offer %d %s", o.ID, StateLabel(o.State)))
	case o.CategoryID != 0 && (cat == nil || cat.State != CategoryActive):
		return refuse(RefuseClosed, tr.M("category %d closed", o.CategoryID))
	case !o.HasChannel(channel):
		return refuse(RefuseChannel, tr.M("offer %d not sold on the channel %s", o.ID, channel))
	}
	if _, ok := o.OpenPeriod(now); !ok {
		return refuse(RefuseOutOfPeriod, tr.M("offer %d outside its periods", o.ID))
	}
	if p.Level < o.MinLevel {
		return &Refusal{Code: RefuseLevel, N: o.MinLevel, Detail: tr.M("level %d < %d", p.Level, o.MinLevel)}
	}
	if p.Sandbox && !o.Sandbox {
		return refuse(RefuseSandbox, tr.N("player in Sandbox mode"))
	}
	return nil
}

// OfferView is an offer as a player sees it.
type OfferView struct {
	Offer
	Period     Period   // the open period (zero: "always")
	Bought     int64    // the player's purchases in the current window (0 without a limit)
	PlayerLeft int64    // what the player has left; Unlimited without a limit
	StockLeft  int64    // what is left in stock; Unlimited without stock
	Left       int64    // the smaller of the two; Unlimited if neither
	RenewsAt   int64    // start of the next limit window (0: never)
	Blocked    *Refusal // sold out or limit reached; nil: buyable (subject to the cost)
}

// view returns the view of an open offer, from the player's purchases in its window.
func view(o Offer, bought int64, now int64) OfferView {
	v := OfferView{Offer: o, Bought: bought, PlayerLeft: Unlimited, StockLeft: Unlimited, Left: Unlimited}
	v.Period, _ = o.OpenPeriod(now)
	if o.PlayerLimit > 0 {
		v.PlayerLeft = max(o.PlayerLimit-bought, 0)
		v.RenewsAt = o.RenewsAt(now)
	}
	if o.GlobalStock > 0 {
		v.StockLeft = max(o.GlobalStock-o.Sold, 0)
	}
	v.Left = v.PlayerLeft
	if v.StockLeft != Unlimited && (v.Left == Unlimited || v.StockLeft < v.Left) {
		v.Left = v.StockLeft
	}
	switch {
	case v.StockLeft == 0:
		v.Blocked = refuse(RefuseSoldOut, tr.N("stock sold out"))
	case v.PlayerLeft == 0:
		v.Blocked = &Refusal{Code: RefuseLimit, RenewsAt: v.RenewsAt, Detail: tr.N("limit per player reached")}
	}
	return v
}

// Section is a category and its open offers (Category.ID 0: no category).
type Section struct {
	Category Category
	Offers   []OfferView
}

// Catalog is what a player sees on a channel.
type Catalog struct {
	Player   PlayerState
	Now      int64
	Sections []Section // categories by order then id; "no category" last (page only)
}

// Empty reports whether no offer is open.
func (c Catalog) Empty() bool { return len(c.Sections) == 0 }

// Catalog returns the open offers for this player on this channel (ChannelPage or
// ChannelNative): active, within a period, active category (or none, on the page), level
// reached, outside Sandbox mode (unless the offer allows it). A sold-out offer or one at its
// limit stays in it, with Blocked set. No open offer: empty Sections.
func (s *Service) Catalog(ctx context.Context, userID, channel string) (Catalog, error) {
	return s.catalog(ctx, userID, channel, false)
}

// PageCatalog returns the catalog of the player's page (batch B3): that of
// Catalog(…, ChannelPage), plus the offers they cannot buy yet, to tell them why:
//   - level too low: Blocked level_too_low (N: the level);
//   - upcoming sale: Blocked out_of_period; the view is the one at the opening of the
//     next period (Period: that period; remainders and renewal at that date).
//
// A sell-out or an already-reached limit takes precedence (Blocked sold_out, limit_reached).
// Offers from a past period, a closed category, another channel, or excluded from Sandbox
// mode for a player who is in it, are not in it. Added by batch B3: Catalog does not change.
func (s *Service) PageCatalog(ctx context.Context, userID string) (Catalog, error) {
	return s.catalog(ctx, userID, ChannelPage, true)
}

// catalog implements Catalog; locked: also the offers blocked by level or upcoming
// (PageCatalog).
func (s *Service) catalog(ctx context.Context, userID, channel string, locked bool) (out Catalog, err error) {
	defer db.Recover(&err)
	if channel != ChannelPage && channel != ChannelNative {
		return out, refuse(RefuseBadRequest, tr.M("channel %s", channel))
	}
	now := s.unixNow()
	out.Now = now
	if out.Player, err = loadPlayer(ctx, s.db, userID); err != nil {
		return out, err
	}
	offers, err := loadOffers(ctx, s.db, true)
	if err != nil || len(offers) == 0 {
		return out, err
	}
	cats, err := loadCategories(ctx, s.db)
	if err != nil {
		return out, err
	}
	byID := map[int64]*Category{}
	for i := range cats {
		byID[cats[i].ID] = &cats[i]
	}
	counts, err := playerCounts(ctx, s.db, userID)
	if err != nil {
		return out, err
	}
	bySection := map[int64][]OfferView{}
	for _, o := range offers {
		if channel == ChannelNative && o.CategoryID == 0 {
			continue
		}
		r := checkOpen(&o, byID[o.CategoryID], out.Player, channel, now)
		if r == nil {
			bySection[o.CategoryID] = append(bySection[o.CategoryID], view(o, counts[countKey{o.ID, o.WindowKey(now)}], now))
			continue
		}
		// PageCatalog: level too low (the period is open: checkOpen checks it before), or
		// upcoming sale; never an offer that Sandbox mode excludes for this player.
		if !locked || (out.Player.Sandbox && !o.Sandbox) {
			continue
		}
		var v OfferView
		switch r.Code {
		case RefuseLevel:
			v = view(o, counts[countKey{o.ID, o.WindowKey(now)}], now)
		case RefuseOutOfPeriod:
			next, ok := o.NextPeriod(now)
			if !ok {
				continue
			}
			v = view(o, counts[countKey{o.ID, o.WindowKey(next.Start)}], next.Start)
		default:
			continue
		}
		if v.Blocked == nil {
			v.Blocked = r
		}
		bySection[o.CategoryID] = append(bySection[o.CategoryID], v)
	}
	for _, c := range cats {
		if views := bySection[c.ID]; len(views) > 0 {
			out.Sections = append(out.Sections, Section{Category: c, Offers: views})
		}
	}
	if views := bySection[0]; len(views) > 0 {
		out.Sections = append(out.Sections, Section{Offers: views})
	}
	return out, nil
}

type countKey struct{ offer, window int64 }

func playerCounts(ctx context.Context, d db.Database, userID string) (map[countKey]int64, error) {
	rows, err := d.Exec(ctx, "SELECT offer_id, window_key, count FROM shop_player_counts WHERE user_id = $1;", userID)
	if err != nil {
		return nil, err
	}
	out := map[countKey]int64{}
	for _, r := range rows.Rows() {
		out[countKey{r.Int64("offer_id"), r.Int64("window_key")}] = r.Int64("count")
	}
	return out, nil
}

// boughtIn returns the player's purchases of this offer in this window.
func boughtIn(ctx context.Context, d db.Database, offerID int64, userID string, window int64) (int64, error) {
	rows, err := d.Exec(ctx, "SELECT count FROM shop_player_counts WHERE offer_id = $1 AND user_id = $2 AND window_key = $3;",
		offerID, userID, window)
	if err != nil || rows.Empty() {
		return 0, err
	}
	return rows.At(0).Int64("count"), nil
}

// ---- Preparation ---------------------------------------------------------------------------

// OwnedUnit is a player's unit that can pay a unit cost.
type OwnedUnit struct {
	UserUnitID int64
	UnitID     int64
	Level      int64
	Type       int64 // unit_type_id
	Omni       int64 // Omni+ level
	Rarity     int64 // unit_mst; 0 without tables
}

// UnitChoice is a unit-cost line and the player's units that can pay it (not in a squad or
// a saved team, not a favorite, not bound; the unit shown to friends is the leader of the
// active squad), weakest first.
type UnitChoice struct {
	Line  Line
	Units []OwnedUnit
}

// Quote is a prepared purchase, for the confirmation page.
type Quote struct {
	View     OfferView
	Player   PlayerState
	Quantity int64
	Cost     []Line // totals, quantity included
	Rewards  []Line // totals, quantity included
	Units    []UnitChoice
}

// scale returns the lines multiplied by q.
func scale(lines []Line, q int64) []Line {
	out := make([]Line, len(lines))
	for i, l := range lines {
		l.Count *= q
		out[i] = l
	}
	return out
}

// freeUnitsOf returns the free units of a species (guards of docs/web/shop.md § 3).
func freeUnitsOf(ctx context.Context, d db.Database, userID string, unitID int64) ([]OwnedUnit, error) {
	rows, err := d.Exec(ctx,
		"SELECT u.user_unit_id, u.unit_id, u.unit_lvl, u.unit_type_id, u.omni_level FROM user_units u"+
			" WHERE u.user_id = $1 AND u.unit_id = $2 AND u.favorite_flg = 0"+
			" AND NOT EXISTS (SELECT 1 FROM user_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
			" AND NOT EXISTS (SELECT 1 FROM user_trial_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
			" AND NOT EXISTS (SELECT 1 FROM user_campaign_decks d WHERE d.user_id = $1 AND d.user_unit_id = u.user_unit_id)"+
			" AND NOT EXISTS (SELECT 1 FROM user_unit_dbb b WHERE b.user_id = $1"+
			" AND (b.user_unit_id = u.user_unit_id OR b.bonded_user_unit_id = u.user_unit_id))"+
			" ORDER BY u.unit_lvl, u.user_unit_id;", userID, unitID)
	if err != nil {
		return nil, err
	}
	rarity := unitRarity(unitID)
	out := make([]OwnedUnit, 0, rows.Len())
	for _, r := range rows.Rows() {
		out = append(out, OwnedUnit{UserUnitID: r.Int64("user_unit_id"), UnitID: r.Int64("unit_id"), Level: r.Int64("unit_lvl"),
			Type: r.Int64("unit_type_id"), Omni: r.Int64("omni_level"), Rarity: rarity})
	}
	return out, nil
}

func unitRarity(unitID int64) int64 {
	c := cache.Instance()
	if c == nil {
		return 0
	}
	for _, m := range c.UnitMst() {
		if int64(int32(m.ID)) == unitID {
			return int64(int32(m.Rarity))
		}
	}
	return 0
}

// balance returns what the player has of a cost.
func balance(ctx context.Context, d db.Database, p PlayerState, l Line) (int64, error) {
	switch l.Type {
	case CostGems:
		return p.Gems, nil
	case CostZel:
		return p.Zel, nil
	case CostKarma:
		return p.Karma, nil
	case CostGuildTokens:
		return p.GuildTokens, nil
	case CostItem:
		id, _ := atoi(l.ID)
		rows, err := d.Exec(ctx, "SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", p.UserID, id)
		if err != nil || rows.Empty() {
			return 0, err
		}
		return rows.At(0).Int64("item_num"), nil
	case CostEventToken:
		rows, err := d.Exec(ctx, "SELECT count FROM user_event_tokens WHERE user_id = $1 AND token_id = $2;", p.UserID, l.ID)
		if err != nil || rows.Empty() {
			return 0, err
		}
		return rows.At(0).Int64("count"), nil
	}
	return 0, nil
}

// Prepare prepares the purchase of quantity (0: 1) copies of an offer by a player, on a
// channel: the offer's view (version to send back to Buy), the totals, and for a unit cost
// the units that can pay it. When the purchase cannot happen now (offer closed, sold out,
// limit, insufficient balance, too many gems, cap…), the error is a *Refusal and the Quote
// is filled as much as possible. Nothing is written.
func (s *Service) Prepare(ctx context.Context, userID string, offerID, quantity int64, channel string) (q Quote, err error) {
	defer db.Recover(&err)
	if channel != ChannelPage && channel != ChannelNative {
		return q, refuse(RefuseBadRequest, tr.M("channel %s", channel))
	}
	if quantity == 0 {
		quantity = 1
	}
	now := s.unixNow()
	if q.Player, err = loadPlayer(ctx, s.db, userID); err != nil {
		return q, err
	}
	o, err := loadOffer(ctx, s.db, offerID)
	if err == ErrNoOffer {
		return q, refuse(RefuseNoOffer, tr.M("offer %d unknown", offerID))
	}
	if err != nil {
		return q, err
	}
	var cat *Category
	if o.CategoryID != 0 {
		if c, err := loadCategory(ctx, s.db, o.CategoryID); err == nil {
			cat = &c
		}
	}
	bought, err := boughtIn(ctx, s.db, o.ID, userID, o.WindowKey(now))
	if err != nil {
		return q, err
	}
	q.View, q.Quantity = view(o, bought, now), quantity
	q.Cost, q.Rewards = scale(o.Cost, quantity), scale(o.Rewards, quantity)
	for _, l := range q.Cost {
		if l.Type != CostUnit {
			continue
		}
		id, _ := atoi(l.ID)
		units, err := freeUnitsOf(ctx, s.db, userID, id)
		if err != nil {
			return q, err
		}
		q.Units = append(q.Units, UnitChoice{Line: l, Units: units})
	}
	if r := checkOpen(&o, cat, q.Player, channel, now); r != nil {
		return q, r
	}
	if r := checkQuantity(&o, channel, quantity); r != nil {
		return q, r
	}
	if _, problems := CheckOfferInput(o.OfferInput); len(problems) > 0 {
		return q, refuse(RefuseInvalidOffer, problems[0].Msg)
	}
	switch {
	case q.View.StockLeft != Unlimited && q.View.StockLeft < quantity:
		return q, refuse(RefuseSoldOut, tr.M("stock: %d left", q.View.StockLeft))
	case q.View.PlayerLeft != Unlimited && q.View.PlayerLeft < quantity:
		return q, &Refusal{Code: RefuseLimit, RenewsAt: q.View.RenewsAt, Detail: tr.N("limit per player")}
	}
	for _, l := range q.Cost {
		if l.Type == CostUnit {
			continue
		}
		have, err := balance(ctx, s.db, q.Player, l)
		if err != nil {
			return q, err
		}
		if have < l.Count {
			return q, &Refusal{Code: RefuseNotEnough, What: l.Type, Detail: tr.M("%s %s: %d < %d", l.Type, l.ID, have, l.Count)}
		}
	}
	for _, u := range q.Units {
		if int64(len(u.Units)) < u.Line.Count {
			return q, &Refusal{Code: RefuseNotEnough, What: CostUnit, N: u.Line.Count,
				Detail: tr.M("free units %s: %d < %d", u.Line.ID, len(u.Units), u.Line.Count)}
		}
	}
	if r := checkExpansions(q.Player, q.Rewards); r != nil {
		return q, r
	}
	if g := gemsIn(q.Rewards); g > 0 {
		pending, err := pendingGems(ctx, s.db, userID)
		if err != nil {
			return q, err
		}
		if r := checkGemsCap(q.Player.Gems-gemsIn(q.Cost), pending, g); r != nil {
			return q, r
		}
	}
	return q, nil
}

// checkQuantity checks 1 to the offer's MaxPerPurchase on the page, 1 for native.
func checkQuantity(o *Offer, channel string, q int64) *Refusal {
	limit := max(o.MaxPerPurchase, 1)
	if channel == ChannelNative {
		limit = 1
	}
	if q < 1 || q > limit {
		return &Refusal{Code: RefuseQuantity, N: limit, Detail: tr.M("quantity %d outside 1…%d", q, limit)}
	}
	return nil
}

// pendingGems returns the gems waiting in the player's Presents box.
func pendingGems(ctx context.Context, d db.Database, userID string) (int64, error) {
	rows, err := d.Exec(ctx, "SELECT COALESCE(SUM(target_cnt), 0) AS n FROM user_presents"+
		" WHERE user_id = $1 AND present_type = 8 AND is_receipt = 0;", userID)
	if err != nil || rows.Empty() {
		return 0, err
	}
	return rows.At(0).Int64("n"), nil
}

// checkGemsCap implements decision 3 (§ 12): the balance, plus the gems pending in the box,
// plus those of the purchase, does not exceed admincore.MaxGems.
func checkGemsCap(gems, pending, given int64) *Refusal {
	if gems+pending+given > maxGems {
		return refuse(RefuseTooManyGems, tr.M("gems %d + pending %d + purchase %d > %d", gems, pending, given, maxGems))
	}
	return nil
}

// expansionCap returns the column of an expansion and its cap (those of ShopUse):
// max_unit_count up to Defines.max_unit_count minus the 400 base slots,
// max_warehouse_count up to Defines.max_warehouse_count, max_friend_count up to the
// level's add_friend_count. 0 without tables (nothing expands).
func expansionCap(kind string, level int64) int64 {
	switch kind {
	case ExpandUnitBox, ExpandItemBox:
		c := cache.Instance()
		if c == nil {
			return 0
		}
		defines := c.InitializeResp().Defines
		if kind == ExpandUnitBox {
			return max(int64(int32(defines.MaxUnitCount))-int64(gme.KBaseUnitBoxSlots), 0)
		}
		return max(int64(int32(defines.MaxWarehouseCount)), 0)
	case ExpandFriends:
		if level < 0 || level > 0xffffffff {
			return 0
		}
		mst, ok := gme.GetLevelMst(uint32(level))
		if !ok {
			return 0
		}
		return max(int64(int32(mst.AddFriendCount)), 0)
	}
	return 0
}

// checkExpansions checks that the purchase's expansions fit under their caps.
func checkExpansions(p PlayerState, rewards []Line) *Refusal {
	have := map[string]int64{ExpandUnitBox: p.UnitSlots, ExpandItemBox: p.ItemSlots, ExpandFriends: p.FriendSlots}
	add := map[string]int64{}
	for _, l := range rewards {
		if IsExpansion(l.Type) {
			add[l.Type] += l.Count
		}
	}
	for kind, n := range add {
		if have[kind]+n > expansionCap(kind, p.Level) {
			return &Refusal{Code: RefuseExpansionCap, What: kind,
				Detail: tr.M("%s: %d + %d > %d", kind, have[kind], n, expansionCap(kind, p.Level))}
		}
	}
	return nil
}
