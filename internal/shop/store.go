package shop

// Reading of offers and categories, and their writes by the admin (create, modify,
// activate, suspend, archive, duplicate), audited within their transaction
// (boutique.offre.*, boutique.categorie.*).

import (
	"context"
	"encoding/json"

	"bfserver/internal/admincore"
	"bfserver/internal/db"
)

const offerColumns = "id, category_id, state, channels, title_en, title_fr, text_en, text_fr, image, icon," +
	" rewards_json, cost_json, player_limit, limit_reset, max_per_purchase, global_stock, sold, min_level," +
	" sandbox, always_open, sort_order, version, created_by, created_at, updated_at"

func readOffer(row db.Row) Offer {
	o := Offer{ID: row.Int64("id"), State: row.String("state"), Sold: row.Int64("sold"), Version: row.Int64("version"),
		CreatedBy: row.String("created_by"), CreatedAt: row.Int64("created_at"), UpdatedAt: row.Int64("updated_at")}
	in := &o.OfferInput
	in.CategoryID, in.Channels = row.Int64("category_id"), row.String("channels")
	in.TitleEN, in.TitleFR, in.TextEN, in.TextFR = row.String("title_en"), row.String("title_fr"), row.String("text_en"), row.String("text_fr")
	in.Image, in.Icon = row.String("image"), row.String("icon")
	_ = json.Unmarshal([]byte(row.String("rewards_json")), &in.Rewards)
	_ = json.Unmarshal([]byte(row.String("cost_json")), &in.Cost)
	if !row.IsNull("player_limit") {
		in.PlayerLimit = row.Int64("player_limit")
	}
	if !row.IsNull("global_stock") {
		in.GlobalStock = row.Int64("global_stock")
	}
	in.LimitReset, in.MaxPerPurchase, in.MinLevel = row.String("limit_reset"), row.Int64("max_per_purchase"), row.Int64("min_level")
	in.Sandbox, in.Always, in.SortOrder = row.Int64("sandbox") != 0, row.Int64("always_open") != 0, row.Int64("sort_order")
	return o
}

// loadOffer returns an offer and its periods; ErrNoOffer if it does not exist.
func loadOffer(ctx context.Context, d db.Database, id int64) (Offer, error) {
	rows, err := d.Exec(ctx, "SELECT "+offerColumns+" FROM shop_offers WHERE id = $1;", id)
	if err != nil {
		return Offer{}, err
	}
	if rows.Empty() {
		return Offer{}, ErrNoOffer
	}
	o := readOffer(rows.At(0))
	periods, err := d.Exec(ctx, "SELECT starts_at, ends_at FROM shop_offer_periods WHERE offer_id = $1 ORDER BY starts_at;", id)
	if err != nil {
		return Offer{}, err
	}
	for _, p := range periods.Rows() {
		o.Periods = append(o.Periods, Period{p.Int64("starts_at"), p.Int64("ends_at")})
	}
	return o, nil
}

// loadOffers returns the offers (all, or only the active ones), sorted by category, order and
// id, with their periods.
func loadOffers(ctx context.Context, d db.Database, activeOnly bool) ([]Offer, error) {
	sql := "SELECT " + offerColumns + " FROM shop_offers ORDER BY category_id, sort_order, id;"
	if activeOnly {
		sql = "SELECT " + offerColumns + " FROM shop_offers WHERE state = 'active' ORDER BY category_id, sort_order, id;"
	}
	rows, err := d.Exec(ctx, sql)
	if err != nil {
		return nil, err
	}
	out := make([]Offer, 0, rows.Len())
	index := map[int64]int{}
	for _, r := range rows.Rows() {
		o := readOffer(r)
		index[o.ID] = len(out)
		out = append(out, o)
	}
	if len(out) == 0 {
		return out, nil
	}
	periods, err := d.Exec(ctx, "SELECT offer_id, starts_at, ends_at FROM shop_offer_periods ORDER BY offer_id, starts_at;")
	if err != nil {
		return nil, err
	}
	for _, p := range periods.Rows() {
		if i, ok := index[p.Int64("offer_id")]; ok {
			out[i].Periods = append(out[i].Periods, Period{p.Int64("starts_at"), p.Int64("ends_at")})
		}
	}
	return out, nil
}

// Offer returns an offer; ErrNoOffer if it does not exist.
func (s *Service) Offer(ctx context.Context, id int64) (o Offer, err error) {
	defer db.Recover(&err)
	return loadOffer(ctx, s.db, id)
}

// Offers returns all offers (admin), by category, order and id.
func (s *Service) Offers(ctx context.Context) (out []Offer, err error) {
	defer db.Recover(&err)
	return loadOffers(ctx, s.db, false)
}

const categoryColumns = "id, title_en, title_fr, image, sort_order, state, created_at, updated_at"

func readCategory(r db.Row) Category {
	return Category{ID: r.Int64("id"), TitleEN: r.String("title_en"), TitleFR: r.String("title_fr"), Image: r.String("image"),
		SortOrder: r.Int64("sort_order"), State: r.String("state"), CreatedAt: r.Int64("created_at"), UpdatedAt: r.Int64("updated_at")}
}

func loadCategory(ctx context.Context, d db.Database, id int64) (Category, error) {
	rows, err := d.Exec(ctx, "SELECT "+categoryColumns+" FROM shop_categories WHERE id = $1;", id)
	if err != nil {
		return Category{}, err
	}
	if rows.Empty() {
		return Category{}, ErrNoCategory
	}
	return readCategory(rows.At(0)), nil
}

func loadCategories(ctx context.Context, d db.Database) ([]Category, error) {
	rows, err := d.Exec(ctx, "SELECT "+categoryColumns+" FROM shop_categories ORDER BY sort_order, id;")
	if err != nil {
		return nil, err
	}
	out := make([]Category, 0, rows.Len())
	for _, r := range rows.Rows() {
		out = append(out, readCategory(r))
	}
	return out, nil
}

// Category returns a category; ErrNoCategory if it does not exist.
func (s *Service) Category(ctx context.Context, id int64) (c Category, err error) {
	defer db.Recover(&err)
	return loadCategory(ctx, s.db, id)
}

// Categories returns all categories, by order then id.
func (s *Service) Categories(ctx context.Context) (out []Category, err error) {
	defer db.Recover(&err)
	return loadCategories(ctx, s.db)
}

// ---- Validation against the database ----------------------------------------------------

// CheckOffer is CheckOfferInput, plus the category: it exists, and a native offer has one,
// with an image. For the "validate as a dry run" preview and before SaveOffer.
func (s *Service) CheckOffer(ctx context.Context, in OfferInput) (OfferInput, []FieldProblem) {
	out, problems := CheckOfferInput(in)
	return out, append(problems, checkCategory(ctx, s.db, out)...)
}

func checkCategory(ctx context.Context, d db.Database, in OfferInput) (problems []FieldProblem) {
	defer func() {
		// A panic from an internal/db getter (unreadable row): the category is rejected.
		if p := recover(); p != nil {
			switch p.(type) {
			case *db.ConvError, *db.Error:
				problems = []FieldProblem{{"category", tr.N("Unreadable category.")}}
			default:
				panic(p)
			}
		}
	}()
	native := in.Channels == ChannelNative || in.Channels == ChannelBoth
	if in.CategoryID == 0 {
		if native {
			return []FieldProblem{{"category", tr.N("A native offer is filed in a category (image of the Shop menu).")}}
		}
		return nil
	}
	c, err := loadCategory(ctx, d, in.CategoryID)
	switch {
	case err != nil:
		return []FieldProblem{{"category", tr.M("Unknown category %d.", in.CategoryID)}}
	case c.State == CategoryArchived:
		return []FieldProblem{{"category", tr.M("The category \"%s\" is archived.", c.TitleEN)}}
	case native && c.Image == "":
		return []FieldProblem{{"category", tr.M("The category \"%s\" has no image: a native offer needs one.", c.TitleEN)}}
	}
	return nil
}

// firstProblem turns the first problem into an admin rejection.
func firstProblem(problems []FieldProblem) error {
	if len(problems) == 0 {
		return nil
	}
	return invalid("bad_offer", problems[0].Msg)
}

// offerAudit returns the offer for the audit log.
func offerAudit(in OfferInput, state string, version int64) map[string]any {
	return map[string]any{"title": in.TitleEN, "title_fr": in.TitleFR, "state": state, "channels": in.Channels,
		"category": in.CategoryID, "rewards": in.Rewards, "cost": in.Cost, "limit": in.PlayerLimit,
		"limit_reset": in.LimitReset, "per_purchase": in.MaxPerPurchase, "stock": in.GlobalStock,
		"min_level": in.MinLevel, "sandbox": in.Sandbox, "always_open": in.Always, "periods": in.Periods,
		"order": in.SortOrder, "version": version}
}

func offerChange(actor admincore.Actor, action string, id int64) *change {
	return &change{actor: actor, action: action, kind: "offer", target: itoa(id)}
}

func actorLabel(a admincore.Actor) string {
	if a.Name != "" {
		return a.Name
	}
	return a.Kind + ":" + a.ID
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func writePeriods(ctx context.Context, tx *db.Tx, id int64, periods []Period) error {
	if _, err := tx.Exec(ctx, "DELETE FROM shop_offer_periods WHERE offer_id = $1;", id); err != nil {
		return err
	}
	for _, p := range periods {
		if _, err := tx.Exec(ctx, "INSERT INTO shop_offer_periods (offer_id, starts_at, ends_at) VALUES ($1, $2, $3);",
			id, p.Start, p.End); err != nil {
			return err
		}
	}
	return nil
}

// ---- Offers ---------------------------------------------------------------------------------

// SaveOffer creates a draft (id 0; version ignored) or modifies an offer that is not
// archived (version: the one the administrator modified, otherwise ErrStaleVersion; the
// version increases by 1). An active offer stays sellable (a period or "always"). The stock
// does not go below the sales. Audited: shop.offer.create, .modification.
func (s *Service) SaveOffer(ctx context.Context, actor admincore.Actor, id, version int64, in OfferInput) (Offer, error) {
	c := offerChange(actor, "shop.offer.create", id)
	if id != 0 {
		c.action = "shop.offer.update"
	}
	in, problems := s.CheckOffer(ctx, in)
	c.summary = tr.M("offer \"%s\"", in.TitleEN)
	if err := firstProblem(problems); err != nil {
		s.refused(ctx, c, err)
		return Offer{}, err
	}
	rewards, _ := json.Marshal(in.Rewards)
	cost, _ := json.Marshal(in.Cost)
	now := s.unixNow()
	err := s.write(ctx, c, func(tx *db.Tx) error {
		if id == 0 {
			if _, err := tx.Exec(ctx,
				"INSERT INTO shop_offers (category_id, state, channels, title_en, title_fr, text_en, text_fr, image, icon,"+
					" rewards_json, cost_json, player_limit, limit_reset, max_per_purchase, global_stock, sold, min_level,"+
					" sandbox, always_open, sort_order, version, created_by, created_at, updated_at)"+
					" VALUES ($1, 'draft', $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, 0), $12, $13, NULLIF($14, 0), 0, $15,"+
					" $16, $17, $18, 1, $19, $20, $20);",
				in.CategoryID, in.Channels, in.TitleEN, in.TitleFR, in.TextEN, in.TextFR, in.Image, in.Icon,
				string(rewards), string(cost), in.PlayerLimit, in.LimitReset, in.MaxPerPurchase, in.GlobalStock, in.MinLevel,
				b2i(in.Sandbox), b2i(in.Always), in.SortOrder, actorLabel(actor), now); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_offers;")
			if err != nil {
				return err
			}
			id = last.At(0).Int64("id")
			c.target = itoa(id)
			c.after = offerAudit(in, StateDraft, 1)
			return writePeriods(ctx, tx, id, in.Periods)
		}
		old, err := loadOffer(ctx, tx, id)
		if err != nil {
			return err
		}
		c.before = offerAudit(old.OfferInput, old.State, old.Version)
		switch {
		case old.State == StateArchived:
			return ErrOfferState
		case old.Version != version:
			return ErrStaleVersion
		case in.GlobalStock > 0 && in.GlobalStock < old.Sold:
			return ErrStockBelowSold
		case old.State == StateActive && len(sellable(in)) > 0:
			return invalid("bad_offer", sellable(in)[0].Msg)
		}
		res, err := tx.Exec(ctx,
			"UPDATE shop_offers SET category_id = $1, channels = $2, title_en = $3, title_fr = $4, text_en = $5, text_fr = $6,"+
				" image = $7, icon = $8, rewards_json = $9, cost_json = $10, player_limit = NULLIF($11, 0), limit_reset = $12,"+
				" max_per_purchase = $13, global_stock = NULLIF($14, 0), min_level = $15, sandbox = $16, always_open = $17,"+
				" sort_order = $18, version = version + 1, updated_at = $19 WHERE id = $20 AND version = $21 AND state <> 'archived';",
			in.CategoryID, in.Channels, in.TitleEN, in.TitleFR, in.TextEN, in.TextFR, in.Image, in.Icon,
			string(rewards), string(cost), in.PlayerLimit, in.LimitReset, in.MaxPerPurchase, in.GlobalStock, in.MinLevel,
			b2i(in.Sandbox), b2i(in.Always), in.SortOrder, now, id, version)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return ErrStaleVersion
		}
		c.after = offerAudit(in, old.State, version+1)
		return writePeriods(ctx, tx, id, in.Periods)
	})
	if err != nil {
		return Offer{}, err
	}
	return s.Offer(ctx, id)
}

// stateActions maps each target state to its audit action and the allowed starting states.
var stateActions = map[string]struct {
	action string
	from   []string
}{
	StateActive:   {"shop.offer.activate", []string{StateDraft, StatePaused}},
	StatePaused:   {"shop.offer.pause", []string{StateActive}},
	StateArchived: {"shop.offer.archive", []string{StateDraft, StateActive, StatePaused}},
}

// SetOfferState activates (from draft or suspended: the offer must be valid and sellable),
// suspends (from active) or archives (final) an offer. Audited: shop.offer.activate,
// .suspension, .archivage.
func (s *Service) SetOfferState(ctx context.Context, actor admincore.Actor, id int64, state string) (Offer, error) {
	sa, ok := stateActions[state]
	if !ok {
		return Offer{}, invalid("bad_state", tr.N("requested state: active, paused or archived"))
	}
	c := offerChange(actor, sa.action, id)
	err := s.write(ctx, c, func(tx *db.Tx) error {
		old, err := loadOffer(ctx, tx, id)
		if err != nil {
			return err
		}
		c.summary = tr.M("offer \"%s\": %s → %s", old.TitleEN, StateLabel(old.State), StateLabel(state))
		c.before = map[string]any{"state": old.State, "version": old.Version}
		valid := false
		for _, f := range sa.from {
			valid = valid || f == old.State
		}
		if !valid {
			return ErrOfferState
		}
		if state == StateActive {
			_, problems := CheckOfferInput(old.OfferInput)
			problems = append(problems, checkCategory(ctx, tx, old.OfferInput)...)
			if err := firstProblem(append(problems, sellable(old.OfferInput)...)); err != nil {
				return err
			}
		}
		res, err := tx.Exec(ctx, "UPDATE shop_offers SET state = $1, updated_at = $2 WHERE id = $3 AND state = $4;",
			state, s.unixNow(), id, old.State)
		if err != nil {
			return err
		}
		if res.AffectedRows() != 1 {
			return ErrOfferState
		}
		c.after = map[string]any{"state": state, "version": old.Version}
		return nil
	})
	if err != nil {
		return Offer{}, err
	}
	return s.Offer(ctx, id)
}

// DuplicateOffer creates a new draft, a copy of an offer's content (sales at 0, version 1).
// Audited: shop.offer.duplicate.
func (s *Service) DuplicateOffer(ctx context.Context, actor admincore.Actor, id int64) (Offer, error) {
	c := offerChange(actor, "shop.offer.duplicate", id)
	var copyID int64
	err := s.write(ctx, c, func(tx *db.Tx) error {
		old, err := loadOffer(ctx, tx, id)
		if err != nil {
			return err
		}
		in := old.OfferInput
		rewards, _ := json.Marshal(in.Rewards)
		cost, _ := json.Marshal(in.Cost)
		now := s.unixNow()
		if _, err := tx.Exec(ctx,
			"INSERT INTO shop_offers (category_id, state, channels, title_en, title_fr, text_en, text_fr, image, icon,"+
				" rewards_json, cost_json, player_limit, limit_reset, max_per_purchase, global_stock, sold, min_level,"+
				" sandbox, always_open, sort_order, version, created_by, created_at, updated_at)"+
				" VALUES ($1, 'draft', $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, 0), $12, $13, NULLIF($14, 0), 0, $15,"+
				" $16, $17, $18, 1, $19, $20, $20);",
			in.CategoryID, in.Channels, in.TitleEN, in.TitleFR, in.TextEN, in.TextFR, in.Image, in.Icon,
			string(rewards), string(cost), in.PlayerLimit, in.LimitReset, in.MaxPerPurchase, in.GlobalStock, in.MinLevel,
			b2i(in.Sandbox), b2i(in.Always), in.SortOrder, actorLabel(actor), now); err != nil {
			return err
		}
		last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_offers;")
		if err != nil {
			return err
		}
		copyID = last.At(0).Int64("id")
		c.summary = tr.M("offer \"%s\" duplicated: draft %d", in.TitleEN, copyID)
		c.after = map[string]any{"copy": copyID, "source": id}
		return writePeriods(ctx, tx, copyID, in.Periods)
	})
	if err != nil {
		return Offer{}, err
	}
	return s.Offer(ctx, copyID)
}

// ---- Categories ------------------------------------------------------------------------------

// CheckCategory returns the normalised input and its errors.
func CheckCategory(in CategoryInput) (CategoryInput, []FieldProblem) {
	var problems []FieldProblem
	out := in
	out.TitleEN, out.TitleFR, out.Image = cleanText(in.TitleEN, false), cleanText(in.TitleFR, false), cleanText(in.Image, false)
	switch n := len([]rune(out.TitleEN)); {
	case n == 0:
		problems = append(problems, FieldProblem{"title_en", errNoTitle})
	case n > MaxTitle:
		problems = append(problems, FieldProblem{"title_en", errTitleLength()})
	}
	if len([]rune(out.TitleFR)) > MaxTitle {
		problems = append(problems, FieldProblem{"title_fr", errTitleLength()})
	}
	if out.Image != "" && !validFileName(out.Image) {
		problems = append(problems, FieldProblem{"image", tr.M("Image: a simple file name, %d characters at most.", MaxImage)})
	}
	if in.SortOrder < -MaxSortOrder || in.SortOrder > MaxSortOrder {
		problems = append(problems, FieldProblem{"sort_order", errSortOrder()})
	}
	return out, problems
}

// SaveCategory creates a category (id 0, as a draft) or modifies it. Audited:
// shop.category.create, .modification.
func (s *Service) SaveCategory(ctx context.Context, actor admincore.Actor, id int64, in CategoryInput) (Category, error) {
	c := &change{actor: actor, action: "shop.category.create", kind: "category", target: itoa(id)}
	if id != 0 {
		c.action = "shop.category.update"
	}
	in, problems := CheckCategory(in)
	c.summary = tr.M("category \"%s\"", in.TitleEN)
	if len(problems) > 0 {
		err := invalid("bad_category", problems[0].Msg)
		s.refused(ctx, c, err)
		return Category{}, err
	}
	c.after = map[string]any{"title": in.TitleEN, "title_fr": in.TitleFR, "image": in.Image, "order": in.SortOrder}
	now := s.unixNow()
	err := s.write(ctx, c, func(tx *db.Tx) error {
		if id == 0 {
			if _, err := tx.Exec(ctx, "INSERT INTO shop_categories (title_en, title_fr, image, sort_order, state, created_at, updated_at)"+
				" VALUES ($1, $2, $3, $4, 'draft', $5, $5);", in.TitleEN, in.TitleFR, in.Image, in.SortOrder, now); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_categories;")
			if err != nil {
				return err
			}
			id = last.At(0).Int64("id")
			c.target = itoa(id)
			return nil
		}
		old, err := loadCategory(ctx, tx, id)
		if err != nil {
			return err
		}
		c.before = map[string]any{"title": old.TitleEN, "title_fr": old.TitleFR, "image": old.Image, "order": old.SortOrder}
		_, err = tx.Exec(ctx, "UPDATE shop_categories SET title_en = $1, title_fr = $2, image = $3, sort_order = $4, updated_at = $5"+
			" WHERE id = $6;", in.TitleEN, in.TitleFR, in.Image, in.SortOrder, now, id)
		return err
	})
	if err != nil {
		return Category{}, err
	}
	return s.Category(ctx, id)
}

// SetCategoryState activates or archives a category (or puts it back to draft). Only an
// active category shows its offers. Audited: shop.category.state.
func (s *Service) SetCategoryState(ctx context.Context, actor admincore.Actor, id int64, state string) (Category, error) {
	if state != CategoryDraft && state != CategoryActive && state != CategoryArchived {
		return Category{}, invalid("bad_state", tr.N("requested state: draft, active or archived"))
	}
	c := &change{actor: actor, action: "shop.category.state", kind: "category", target: itoa(id)}
	err := s.write(ctx, c, func(tx *db.Tx) error {
		old, err := loadCategory(ctx, tx, id)
		if err != nil {
			return err
		}
		c.summary = tr.M("category \"%s\": %s → %s", old.TitleEN, old.State, state)
		c.before, c.after = map[string]any{"state": old.State}, map[string]any{"state": state}
		_, err = tx.Exec(ctx, "UPDATE shop_categories SET state = $1, updated_at = $2 WHERE id = $3;", state, s.unixNow(), id)
		return err
	})
	if err != nil {
		return Category{}, err
	}
	return s.Category(ctx, id)
}
