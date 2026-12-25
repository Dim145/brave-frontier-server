// Package contenus is the export and import of the admin contents that live in the database
// (docs/operations.md § 8), to carry those of one server over to another, for example
// those of the development server onto a new production database. Commands
// bfserver export-content and import-content (cmd/bfserver/content_export.go).
//
// The file is a versioned JSON document (Format, Version), read strictly:
//
//	{"format": "bf-content-admin", "version": 1, "exported_at": "…Z", "server_commit": "…",
//	 "web_content": [{"key", "lang", "title", "body", "updated_at"}],
//	 "web_bounties": [the bounties, in the format of internal/bounty],
//	 "gift_campaigns": [{"title", "description", "rewards", "target", "scheduled_at", "created_at",
//	                     "repeat", "title_fr", "description_fr" (these three only when set)}],
//	 "shop_categories": [{"ref", "title_en", "title_fr", "image", "sort_order", "state", "created_at", "updated_at"}],
//	 "shop_offers": [{"category" (ref or 0), "state", "channels", "title_en", …, "periods", "created_at", "updated_at"}]}
//
// Carry-over rules (justified in docs/operations.md § 8.3):
//   - no player or user data: no players, no accounts, no logs, no admin accounts; the
//     "created by" or "modified by" columns (an admin account) are not exported;
//   - what names a player is removed or rejected: the player list of a campaign is removed
//     (a campaign that only targeted them is not carried over); a file that names a player is
//     rejected; purchases are not exported;
//   - counters start again from zero: shop sales (the stock becomes whole again), version
//     of the offers, players served by a campaign;
//   - a campaign already sent (in progress, finished, failed) goes back to draft, without a
//     start time: a template to review; a scheduled campaign goes back to draft with its
//     time; a cancelled campaign is not carried over;
//   - ids are renumbered: the file carries none; a category has a number of its own in the
//     file (ref) that its offers cite, the database gives new ones;
//   - the import goes into a migrated database whose content tables are empty, in a single
//     transaction; it rejects an already filled database, a file of another version, and any
//     content the admin would reject.
//
// The SQL is in the SQLite dialect only: internal/db translates it for PostgreSQL.
package contentexport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/bounty"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/shop"
	"bfserver/internal/webadmin/news"
)

// Format and version of the document. LegacyFormat: the format written before 2026-12-06,
// read for good (operators keep their exports).
const (
	Format       = "bf-content-admin"
	LegacyFormat = "bf-contenus-admin"
	Version      = 1
	// MaxSize is the size of a file read.
	MaxSize = 16 << 20
	// ImportActor is the actor name of the import's writes (log, "created by").
	ImportActor = "import-content"
)

// Document is the export file.
type Document struct {
	Format       string `json:"format"`
	Version      int    `json:"version"`
	ExportedAt   string `json:"exported_at"`
	ServerCommit string `json:"server_commit"`
	// WebContent: the page texts and the public site settings (table web_content).
	WebContent []Text `json:"web_content"`
	// WebBounties: the bounties, in the format of internal/bounty (without date or id).
	WebBounties json.RawMessage `json:"web_bounties"`
	// GiftCampaigns: the gift campaigns, all in draft.
	GiftCampaigns []Campaign `json:"gift_campaigns"`
	// ShopCategories, ShopOffers: the shop.
	ShopCategories []Category `json:"shop_categories"`
	ShopOffers     []Offer    `json:"shop_offers"`
}

// Text is a page text (web_content), without its author.
type Text struct {
	Key       string `json:"key"`
	Lang      string `json:"lang"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	UpdatedAt int64  `json:"updated_at"`
}

// Campaign is a gift campaign, carried over as a draft (state draft, no player served).
// Its target names no player.
type Campaign struct {
	Title       string                     `json:"title"`
	Description string                     `json:"description"`
	Rewards     []admincore.CampaignReward `json:"rewards"`
	Target      admincore.CampaignTarget   `json:"target"`
	ScheduledAt int64                      `json:"scheduled_at"`
	Repeat      string                     `json:"repeat,omitempty"` // extension X28; absent: sent once
	TitleFR     string                     `json:"title_fr,omitempty"`
	TextFR      string                     `json:"description_fr,omitempty"`
	CreatedAt   int64                      `json:"created_at"`
}

// Category is a shop category. Ref: its number in the file (1, 2…), which its offers cite.
type Category struct {
	Ref       int64  `json:"ref"`
	TitleEN   string `json:"title_en"`
	TitleFR   string `json:"title_fr"`
	Image     string `json:"image"`
	SortOrder int64  `json:"sort_order"`
	State     string `json:"state"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// Offer is a shop offer, without its sales, its version or its author. Category: the ref of
// its category, 0: none. PlayerLimit, GlobalStock: 0, no limit and no stock.
type Offer struct {
	Category       int64         `json:"category"`
	State          string        `json:"state"`
	Channels       string        `json:"channels"`
	TitleEN        string        `json:"title_en"`
	TitleFR        string        `json:"title_fr"`
	TextEN         string        `json:"text_en"`
	TextFR         string        `json:"text_fr"`
	Image          string        `json:"image"`
	Icon           string        `json:"icon"`
	Rewards        []shop.Line   `json:"rewards"`
	Cost           []shop.Line   `json:"cost"`
	PlayerLimit    int64         `json:"player_limit"`
	LimitReset     string        `json:"limit_reset"`
	MaxPerPurchase int64         `json:"max_per_purchase"`
	GlobalStock    int64         `json:"global_stock"`
	MinLevel       int64         `json:"min_level"`
	Sandbox        bool          `json:"sandbox"`
	Always         bool          `json:"always_open"`
	SortOrder      int64         `json:"sort_order"`
	Periods        []shop.Period `json:"periods"`
	CreatedAt      int64         `json:"created_at"`
	UpdatedAt      int64         `json:"updated_at"`
}

// Options holds the clock and the server commit.
type Options struct {
	// Now: the time (exported_at, import date of the bounties); nil: time.Now.
	Now func() time.Time
	// Commit: the server commit, noted in the export.
	Commit string
}

func (o Options) now() time.Time {
	if o.Now == nil {
		return time.Now()
	}
	return o.Now()
}

// Report is the outcome of an export or an import.
type Report struct {
	Texts, Bounties, Campaigns, Categories, Offers, Periods int
	// Notes: what is not carried over, or carried over differently, and why (command-line
	// output, in English).
	Notes []string
}

func (r *Report) note(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

// Summary returns the numbers, in one sentence (command-line output, in English).
func (r *Report) Summary() string { return r.summary().String() }

// summary returns the numbers as a message (the audit log shows it in the reader's language).
func (r *Report) summary() i18n.Msg {
	return tr.M("%d page text(s), %d bounty(ies), %d gift campaign(s), %d shop category(ies) and %d shop offer(s) (%d period(s))",
		r.Texts, r.Bounties, r.Campaigns, r.Categories, r.Offers, r.Periods)
}

// Error is a rejection of the export or the import (command-line output, in English); nothing
// was written.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func refuse(format string, args ...any) error { return &Error{Msg: fmt.Sprintf(format, args...)} }

// requiredMigrations are the extension migrations that create the content tables.
var requiredMigrations = []string{"09112026_AdminWeb", "12112026_WebBounties", "14112026_Shop"}

// requireMigrations reports whether the database has the content tables.
func requireMigrations(ctx context.Context, d db.Database) error {
	res, err := d.Exec(ctx, "SELECT hash FROM go_migration_status;")
	if err != nil {
		return refuse("database not migrated (the tables of the Go server are missing): start the server on it once, which runs the migrations, then try again (%v)", err)
	}
	done := map[string]bool{}
	for _, row := range res.Rows() {
		done[row.String("hash")] = true
	}
	var missing []string
	for _, m := range requiredMigrations {
		if !done[m] {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 {
		return refuse("database not migrated: migration(s) %s missing; start this server on it once, then try again", strings.Join(missing, ", "))
	}
	return nil
}

// ---- Validation, shared by export and import ----------------------------------------

func checkText(t Text) error {
	k, ok := news.LookupText(t.Key)
	if !ok {
		return errors.New("key unknown to this server")
	}
	if t.Lang != "en" && t.Lang != "fr" {
		return fmt.Errorf("language %q (en or fr)", t.Lang)
	}
	if k.Kind != news.KindMarkdown && t.Title != "" {
		return fmt.Errorf("a %q text has no title", k.Kind)
	}
	if _, msg := news.CheckText(t.Key, t.Title, t.Body); !msg.IsZero() {
		return errors.New(msg.String())
	}
	if t.UpdatedAt < 0 {
		return errors.New("negative date")
	}
	return nil
}

// hasCriterion reports whether the target aims at "all" or carries a filter other than the list.
func hasCriterion(t admincore.CampaignTarget) bool {
	return t.All || t.MinLevel > 0 || t.MaxLevel > 0 || t.ActiveDays > 0 || t.RegisteredBefore > 0 ||
		t.RegisteredAfter > 0 || t.WithAccount
}

// checkCampaign returns the campaign normalised as by the admin, or the rejection.
func checkCampaign(c Campaign) (Campaign, error) {
	if len(c.Target.IDs) > 0 {
		return c, errors.New("its target names players")
	}
	in, problems := admincore.CheckCampaign(admincore.CampaignInput{Title: c.Title, Description: c.Description,
		Rewards: c.Rewards, Target: c.Target, ScheduledAt: c.ScheduledAt, Repeat: c.Repeat,
		TitleFR: c.TitleFR, DescriptionFR: c.TextFR})
	if len(problems) > 0 {
		return c, &i18n.Error{Msg: problems[0].Msg}
	}
	if c.CreatedAt < 0 {
		return c, errors.New("negative date")
	}
	out := Campaign{Title: in.Title, Description: in.Description, Rewards: in.Rewards, Target: in.Target,
		ScheduledAt: in.ScheduledAt, Repeat: in.Repeat, TitleFR: in.TitleFR, TextFR: in.DescriptionFR, CreatedAt: c.CreatedAt}
	if out.Rewards == nil {
		out.Rewards = []admincore.CampaignReward{}
	}
	return out, nil
}

var categoryStates = []string{shop.CategoryDraft, shop.CategoryActive, shop.CategoryArchived}

func checkCategory(c Category) (Category, error) {
	in, problems := shop.CheckCategory(shop.CategoryInput{TitleEN: c.TitleEN, TitleFR: c.TitleFR, Image: c.Image, SortOrder: c.SortOrder})
	if len(problems) > 0 {
		return c, &i18n.Error{Msg: problems[0].Msg}
	}
	if !slices.Contains(categoryStates, c.State) {
		return c, fmt.Errorf("state %q (draft, active or archived)", c.State)
	}
	if c.CreatedAt < 0 || c.UpdatedAt < 0 {
		return c, errors.New("negative date")
	}
	c.TitleEN, c.TitleFR, c.Image, c.SortOrder = in.TitleEN, in.TitleFR, in.Image, in.SortOrder
	return c, nil
}

var offerStates = []string{shop.StateDraft, shop.StateActive, shop.StatePaused, shop.StateArchived}

// checkOffer returns the offer normalised as by the admin (shop.CheckOfferInput: types,
// bounds, periods; the archive and item_mst are only validated if they are loaded, and they
// are again at each purchase), or the rejection. refs: the categories of the file.
func checkOffer(o Offer, refs map[int64]bool) (Offer, error) {
	if !slices.Contains(offerStates, o.State) {
		return o, fmt.Errorf("state %q (draft, active, paused or archived)", o.State)
	}
	in, problems := shop.CheckOfferInput(shop.OfferInput{CategoryID: o.Category, Channels: o.Channels,
		TitleEN: o.TitleEN, TitleFR: o.TitleFR, TextEN: o.TextEN, TextFR: o.TextFR, Image: o.Image, Icon: o.Icon,
		Rewards: o.Rewards, Cost: o.Cost, PlayerLimit: o.PlayerLimit, LimitReset: o.LimitReset,
		MaxPerPurchase: o.MaxPerPurchase, GlobalStock: o.GlobalStock, MinLevel: o.MinLevel, Sandbox: o.Sandbox,
		Always: o.Always, Periods: o.Periods, SortOrder: o.SortOrder})
	if len(problems) > 0 {
		return o, &i18n.Error{Msg: problems[0].Msg}
	}
	switch {
	case o.Category != 0 && !refs[o.Category]:
		return o, fmt.Errorf("category %d is not in the file", o.Category)
	case in.Channels != shop.ChannelPage && o.Category == 0:
		return o, errors.New("a native offer belongs in a category")
	case o.State == shop.StateActive && !in.Always && len(in.Periods) == 0:
		return o, errors.New("an active offer has a period, or \"always\"")
	case o.CreatedAt < 0 || o.UpdatedAt < 0:
		return o, errors.New("negative date")
	}
	out := Offer{Category: o.Category, State: o.State, Channels: in.Channels, TitleEN: in.TitleEN, TitleFR: in.TitleFR,
		TextEN: in.TextEN, TextFR: in.TextFR, Image: in.Image, Icon: in.Icon, Rewards: in.Rewards, Cost: in.Cost,
		PlayerLimit: in.PlayerLimit, LimitReset: in.LimitReset, MaxPerPurchase: in.MaxPerPurchase,
		GlobalStock: in.GlobalStock, MinLevel: in.MinLevel, Sandbox: in.Sandbox, Always: in.Always,
		SortOrder: in.SortOrder, Periods: in.Periods, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt}
	if out.Rewards == nil {
		out.Rewards = []shop.Line{}
	}
	if out.Cost == nil {
		out.Cost = []shop.Line{}
	}
	if out.Periods == nil {
		out.Periods = []shop.Period{}
	}
	return out, nil
}

// parseBounties returns the bounties of the section, validated by internal/bounty.
func parseBounties(raw json.RawMessage) ([]bounty.Notice, error) {
	doc, err := json.Marshal(struct {
		Format   string          `json:"format"`
		Version  int             `json:"version"`
		Bounties json.RawMessage `json:"bounties"`
	}{bounty.Format, bounty.Version, raw})
	if err != nil {
		return nil, err
	}
	return bounty.Parse(doc)
}

// ---- Export ---------------------------------------------------------------------------------

// Export reads the contents of database d, without writing anything to it, and applies the
// carry-over rules. A content the import would reject stops the export, with its reason: to be
// fixed in the admin of the source database.
func Export(ctx context.Context, d db.Database, o Options) (doc *Document, rep *Report, err error) {
	defer db.Recover(&err)
	if err := requireMigrations(ctx, d); err != nil {
		return nil, nil, err
	}
	rep = &Report{}
	doc = &Document{Format: Format, Version: Version, ExportedAt: o.now().UTC().Format(time.RFC3339),
		ServerCommit: o.Commit}

	// Page texts.
	res, err := d.Exec(ctx, "SELECT content_key, lang, title, body, updated_at FROM web_content;")
	if err != nil {
		return nil, nil, err
	}
	doc.WebContent = []Text{}
	for _, row := range res.Rows() {
		t := Text{Key: row.String("content_key"), Lang: row.String("lang"), Title: row.String("title"),
			Body: row.String("body"), UpdatedAt: row.Int64("updated_at")}
		if err := checkText(t); err != nil {
			return nil, nil, refuse("text %s (%s): %v", t.Key, t.Lang, err)
		}
		doc.WebContent = append(doc.WebContent, t)
	}
	sort.Slice(doc.WebContent, func(i, j int) bool {
		a, b := doc.WebContent[i], doc.WebContent[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		return a.Lang < b.Lang
	})
	rep.Texts = len(doc.WebContent)

	// Bounties, in the page order.
	raw, err := bounty.ExportRecords(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	notices, err := parseBounties(raw)
	if err != nil {
		return nil, nil, refuse("bounties: %v", err)
	}
	doc.WebBounties, rep.Bounties = raw, len(notices)

	if err := exportCampaigns(ctx, d, doc, rep); err != nil {
		return nil, nil, err
	}
	if err := exportShop(ctx, d, doc, rep); err != nil {
		return nil, nil, err
	}
	return doc, rep, nil
}

// exportCampaigns exports the campaigns, as drafts, without any named player.
func exportCampaigns(ctx context.Context, d db.Database, doc *Document, rep *Report) error {
	res, err := d.Exec(ctx, "SELECT id, title, description, rewards_json, target_json, scheduled_at, state, delivered, created_at,"+
		" repeat_every, title_fr, description_fr FROM admin_gift_campaigns ORDER BY id;")
	if err != nil {
		return err
	}
	doc.GiftCampaigns = []Campaign{}
	for _, row := range res.Rows() {
		id, state, title := row.Int64("id"), row.String("state"), row.String("title")
		c := Campaign{Title: title, Description: row.String("description"), ScheduledAt: row.Int64("scheduled_at"),
			Repeat: row.String("repeat_every"), TitleFR: row.String("title_fr"), TextFR: row.String("description_fr"), CreatedAt: row.Int64("created_at")}
		if err := json.Unmarshal([]byte(row.String("rewards_json")), &c.Rewards); err != nil {
			return refuse("campaign %d %q: unreadable gifts (%v)", id, title, err)
		}
		if err := json.Unmarshal([]byte(row.String("target_json")), &c.Target); err != nil {
			return refuse("campaign %d %q: unreadable target (%v)", id, title, err)
		}
		switch state {
		case admincore.CampaignCancelled:
			rep.note("campaign %d %q: cancelled, not carried over", id, title)
			continue
		case admincore.CampaignDraft:
		case admincore.CampaignScheduled:
			rep.note("campaign %d %q: scheduled, carried over as a draft with its time (to schedule again)", id, title)
		case admincore.CampaignRunning, admincore.CampaignDone, admincore.CampaignFailed:
			if c.Repeat != admincore.CampaignOnce && state == admincore.CampaignDone {
				rep.note("campaign %d %q: past occurrence of a recurring campaign, not carried over (its next occurrence is)", id, title)
				continue
			}
			c.ScheduledAt, c.Repeat = 0, admincore.CampaignOnce
			rep.note("campaign %d %q: sent (%s, %d player(s) served), carried over as a draft without a time: a template to review",
				id, title, admincore.CampaignStateLabel(state), row.Int64("delivered"))
		default:
			return refuse("campaign %d %q: unknown state %q", id, title, state)
		}
		if n := len(c.Target.IDs); n > 0 {
			c.Target.IDs = nil
			if !hasCriterion(c.Target) {
				rep.note("campaign %d %q: its target only named players (%d), not carried over", id, title, n)
				continue
			}
			rep.note("campaign %d %q: list of %d player(s) removed from the target, filters kept", id, title, n)
		}
		out, err := checkCampaign(c)
		if err != nil {
			return refuse("campaign %d %q: %v", id, title, err)
		}
		doc.GiftCampaigns = append(doc.GiftCampaigns, out)
	}
	rep.Campaigns = len(doc.GiftCampaigns)
	return nil
}

// exportShop exports categories and offers, sales at zero, without purchases.
func exportShop(ctx context.Context, d db.Database, doc *Document, rep *Report) error {
	res, err := d.Exec(ctx, "SELECT id, title_en, title_fr, image, sort_order, state, created_at, updated_at FROM shop_categories;")
	if err != nil {
		return err
	}
	type category struct {
		id int64
		Category
	}
	cats := make([]category, 0, res.Len())
	for _, row := range res.Rows() {
		cats = append(cats, category{row.Int64("id"), Category{TitleEN: row.String("title_en"), TitleFR: row.String("title_fr"),
			Image: row.String("image"), SortOrder: row.Int64("sort_order"), State: row.String("state"),
			CreatedAt: row.Int64("created_at"), UpdatedAt: row.Int64("updated_at")}})
	}
	// The shop order (order, then id): the import creates the categories in this order, their
	// new ids keep it.
	sort.Slice(cats, func(i, j int) bool {
		if cats[i].SortOrder != cats[j].SortOrder {
			return cats[i].SortOrder < cats[j].SortOrder
		}
		return cats[i].id < cats[j].id
	})
	refOf := map[int64]int64{}
	refs := map[int64]bool{}
	doc.ShopCategories = []Category{}
	for i, c := range cats {
		c.Ref = int64(i + 1)
		out, err := checkCategory(c.Category)
		if err != nil {
			return refuse("category %d %q: %v", c.id, c.TitleEN, err)
		}
		refOf[c.id], refs[out.Ref] = out.Ref, true
		doc.ShopCategories = append(doc.ShopCategories, out)
	}
	rep.Categories = len(doc.ShopCategories)

	res, err = d.Exec(ctx, "SELECT id, category_id, state, channels, title_en, title_fr, text_en, text_fr, image, icon,"+
		" rewards_json, cost_json, player_limit, limit_reset, max_per_purchase, global_stock, sold, min_level, sandbox,"+
		" always_open, sort_order, created_at, updated_at FROM shop_offers;")
	if err != nil {
		return err
	}
	periods, err := d.Exec(ctx, "SELECT offer_id, starts_at, ends_at FROM shop_offer_periods ORDER BY offer_id, starts_at;")
	if err != nil {
		return err
	}
	byOffer := map[int64][]shop.Period{}
	for _, p := range periods.Rows() {
		byOffer[p.Int64("offer_id")] = append(byOffer[p.Int64("offer_id")], shop.Period{Start: p.Int64("starts_at"), End: p.Int64("ends_at")})
	}
	type offer struct {
		id int64
		Offer
	}
	offers := make([]offer, 0, res.Len())
	var sold int64
	for _, row := range res.Rows() {
		id, title := row.Int64("id"), row.String("title_en")
		o := Offer{State: row.String("state"), Channels: row.String("channels"), TitleEN: title, TitleFR: row.String("title_fr"),
			TextEN: row.String("text_en"), TextFR: row.String("text_fr"), Image: row.String("image"), Icon: row.String("icon"),
			LimitReset: row.String("limit_reset"), MaxPerPurchase: row.Int64("max_per_purchase"), MinLevel: row.Int64("min_level"),
			Sandbox: row.Int64("sandbox") != 0, Always: row.Int64("always_open") != 0, SortOrder: row.Int64("sort_order"),
			Periods: byOffer[id], CreatedAt: row.Int64("created_at"), UpdatedAt: row.Int64("updated_at")}
		if !row.IsNull("player_limit") {
			o.PlayerLimit = row.Int64("player_limit")
		}
		if !row.IsNull("global_stock") {
			o.GlobalStock = row.Int64("global_stock")
		}
		if err := json.Unmarshal([]byte(row.String("rewards_json")), &o.Rewards); err != nil {
			return refuse("offer %d %q: unreadable content (%v)", id, title, err)
		}
		if err := json.Unmarshal([]byte(row.String("cost_json")), &o.Cost); err != nil {
			return refuse("offer %d %q: unreadable cost (%v)", id, title, err)
		}
		if cat := row.Int64("category_id"); cat != 0 {
			ref, ok := refOf[cat]
			if !ok {
				return refuse("offer %d %q: unknown category %d", id, title, cat)
			}
			o.Category = ref
		}
		out, err := checkOffer(o, refs)
		if err != nil {
			return refuse("offer %d %q: %v", id, title, err)
		}
		sold += row.Int64("sold")
		offers = append(offers, offer{id, out})
	}
	sort.Slice(offers, func(i, j int) bool {
		a, b := offers[i], offers[j]
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return a.id < b.id
	})
	doc.ShopOffers = make([]Offer, 0, len(offers))
	for _, o := range offers {
		doc.ShopOffers = append(doc.ShopOffers, o.Offer)
		rep.Periods += len(o.Periods)
	}
	rep.Offers = len(doc.ShopOffers)
	if sold > 0 {
		rep.note("shop: %d sale(s) reset to zero (the stock of each offer is whole again)", sold)
	}
	// What names players: counted, never exported.
	for _, q := range []struct{ sql, what string }{
		{"SELECT COUNT(*) AS n FROM shop_purchases;", "shop purchase(s)"},
		{"SELECT COUNT(*) AS n FROM shop_player_counts;", "player purchase counter(s)"},
		{"SELECT COUNT(*) AS n FROM admin_gift_deliveries;", "campaign delivery(ies) to players"},
	} {
		res, err := d.Exec(ctx, q.sql)
		if err != nil {
			return err
		}
		if n := res.At(0).Int64("n"); n > 0 {
			rep.note("%d %s: player data, not exported", n, q.what)
		}
	}
	return nil
}

// Encode returns the document as indented JSON, stable (same database, same time: same bytes).
func Encode(doc *Document) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ---- Import ---------------------------------------------------------------------------------

// Decode reads a document strictly: a single JSON object in UTF-8, 16 MiB at most, this format
// and this version, no unknown field, all sections present.
func Decode(data []byte) (*Document, error) {
	if len(data) > MaxSize {
		return nil, refuse("the file is %d bytes; %d at most", len(data), MaxSize)
	}
	if !utf8.Valid(data) {
		return nil, refuse("the file is not UTF-8 text")
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	// The header first: a file of another version says so, before its fields.
	var head struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&head); err != nil {
		return nil, refuse("unreadable JSON: %v", err)
	}
	if head.Format != Format && head.Format != LegacyFormat {
		return nil, refuse("this file is not an export of the admin contents (format %q, %q expected)", head.Format, Format)
	}
	if head.Version != Version {
		return nil, refuse("file of version %d of the format; this server reads version %d: export again with a server of the same version", head.Version, Version)
	}
	var doc Document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, refuse("invalid document (unknown or mistyped field): %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, refuse("text after the JSON object")
	}
	switch {
	case doc.WebContent == nil:
		return nil, refuse("section web_content missing")
	case len(bytes.TrimSpace(doc.WebBounties)) == 0 || string(bytes.TrimSpace(doc.WebBounties)) == "null":
		return nil, refuse("section web_bounties missing")
	case doc.GiftCampaigns == nil:
		return nil, refuse("section gift_campaigns missing")
	case doc.ShopCategories == nil:
		return nil, refuse("section shop_categories missing")
	case doc.ShopOffers == nil:
		return nil, refuse("section shop_offers missing")
	}
	return &doc, nil
}

// plan is a validated document, ready to write.
type plan struct {
	doc        *Document
	bounties   int
	campaigns  []Campaign
	categories []Category
	offers     []Offer
}

// check validates each content as the admin would.
func check(doc *Document) (*plan, error) {
	p := &plan{doc: doc}
	seen := map[string]bool{}
	for i, t := range doc.WebContent {
		if err := checkText(t); err != nil {
			return nil, refuse("web_content, entry %d (%s, %s): %v", i+1, t.Key, t.Lang, err)
		}
		if seen[t.Key+"/"+t.Lang] {
			return nil, refuse("web_content, entry %d: %s (%s) given twice", i+1, t.Key, t.Lang)
		}
		seen[t.Key+"/"+t.Lang] = true
	}
	notices, err := parseBounties(doc.WebBounties)
	if err != nil {
		return nil, refuse("web_bounties: %v", err)
	}
	p.bounties = len(notices)
	for i, c := range doc.GiftCampaigns {
		out, err := checkCampaign(c)
		if err != nil {
			return nil, refuse("gift_campaigns, campaign %d %q: %v", i+1, c.Title, err)
		}
		p.campaigns = append(p.campaigns, out)
	}
	refs := map[int64]bool{}
	for i, c := range doc.ShopCategories {
		if c.Ref <= 0 || refs[c.Ref] {
			return nil, refuse("shop_categories, category %d %q: ref %d missing or already taken", i+1, c.TitleEN, c.Ref)
		}
		out, err := checkCategory(c)
		if err != nil {
			return nil, refuse("shop_categories, category %d %q: %v", i+1, c.TitleEN, err)
		}
		refs[c.Ref] = true
		p.categories = append(p.categories, out)
	}
	for i, o := range doc.ShopOffers {
		out, err := checkOffer(o, refs)
		if err != nil {
			return nil, refuse("shop_offers, offer %d %q: %v", i+1, o.TitleEN, err)
		}
		p.offers = append(p.offers, out)
	}
	return p, nil
}

// contentTables are the tables the import writes, and those linked to them by an id
// (deliveries, purchases, counters): all must be empty.
var contentTables = []struct{ table, sql string }{
	{"web_content", "SELECT COUNT(*) AS n FROM web_content;"},
	{"web_bounties", "SELECT COUNT(*) AS n FROM web_bounties;"},
	{"admin_gift_campaigns", "SELECT COUNT(*) AS n FROM admin_gift_campaigns;"},
	{"admin_gift_deliveries", "SELECT COUNT(*) AS n FROM admin_gift_deliveries;"},
	{"shop_categories", "SELECT COUNT(*) AS n FROM shop_categories;"},
	{"shop_offers", "SELECT COUNT(*) AS n FROM shop_offers;"},
	{"shop_offer_periods", "SELECT COUNT(*) AS n FROM shop_offer_periods;"},
	{"shop_player_counts", "SELECT COUNT(*) AS n FROM shop_player_counts;"},
	{"shop_purchases", "SELECT COUNT(*) AS n FROM shop_purchases;"},
}

// requireEmpty reports whether the content tables are empty.
func requireEmpty(ctx context.Context, d db.Database) error {
	var filled []string
	for _, t := range contentTables {
		res, err := d.Exec(ctx, t.sql)
		if err != nil {
			return err
		}
		if n := res.At(0).Int64("n"); n > 0 {
			filled = append(filled, t.table+" ("+strconv.FormatInt(n, 10)+" row(s))")
		}
	}
	if len(filled) > 0 {
		return refuse("database already filled: %s. The import does not merge: it goes into a database whose contents are empty; nothing was written",
			strings.Join(filled, ", "))
	}
	return nil
}

// Import reads the document data and writes it to database d, in one transaction: all or
// nothing. The database must be migrated and its content tables empty.
func Import(ctx context.Context, d *db.DB, data []byte, o Options) (rep *Report, err error) {
	doc, err := Decode(data)
	if err != nil {
		return nil, err
	}
	p, err := check(doc)
	if err != nil {
		return nil, err
	}
	defer db.Recover(&err)
	if err := requireMigrations(ctx, d); err != nil {
		return nil, err
	}
	rep = &Report{Texts: len(doc.WebContent), Bounties: p.bounties, Campaigns: len(p.campaigns),
		Categories: len(p.categories), Offers: len(p.offers)}
	at := o.now().Unix()
	err = db.RunInTx(ctx, d, func(tx *db.Tx) error {
		if err := requireEmpty(ctx, tx); err != nil {
			return err
		}
		for _, t := range doc.WebContent {
			if _, err := tx.Exec(ctx, "INSERT INTO web_content(content_key, lang, title, body, updated_at, updated_by)"+
				" VALUES($1, $2, $3, $4, $5, 0);", t.Key, t.Lang, t.Title, t.Body, t.UpdatedAt); err != nil {
				return err
			}
		}
		// The bounties: the write of internal/bounty (new ids and ranks, one log line per
		// bounty, in the name of the whole import).
		if err := bounty.ApplyRecords(ctx, tx, doc.WebBounties, at); err != nil {
			return err
		}
		for _, c := range p.campaigns {
			rewards, _ := json.Marshal(c.Rewards)
			target, _ := json.Marshal(c.Target)
			if _, err := tx.Exec(ctx, "INSERT INTO admin_gift_campaigns (title, description, rewards_json, target_json, scheduled_at,"+
				" state, delivered, created_by, created_at, repeat_every, title_fr, description_fr)"+
				" VALUES ($1, $2, $3, $4, $5, 'draft', 0, 0, $6, $7, $8, $9);",
				c.Title, c.Description, string(rewards), string(target), c.ScheduledAt, c.CreatedAt, c.Repeat, c.TitleFR, c.TextFR); err != nil {
				return err
			}
		}
		idOf := map[int64]int64{}
		for _, c := range p.categories {
			if _, err := tx.Exec(ctx, "INSERT INTO shop_categories (title_en, title_fr, image, sort_order, state, created_at, updated_at)"+
				" VALUES ($1, $2, $3, $4, $5, $6, $7);", c.TitleEN, c.TitleFR, c.Image, c.SortOrder, c.State, c.CreatedAt, c.UpdatedAt); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_categories;")
			if err != nil {
				return err
			}
			idOf[c.Ref] = last.At(0).Int64("id")
		}
		for _, of := range p.offers {
			// Like the admin: an empty cost is written "null" (json.Marshal of a nil list).
			var cost []shop.Line
			if len(of.Cost) > 0 {
				cost = of.Cost
			}
			rewards, _ := json.Marshal(of.Rewards)
			costJSON, _ := json.Marshal(cost)
			if _, err := tx.Exec(ctx,
				"INSERT INTO shop_offers (category_id, state, channels, title_en, title_fr, text_en, text_fr, image, icon,"+
					" rewards_json, cost_json, player_limit, limit_reset, max_per_purchase, global_stock, sold, min_level,"+
					" sandbox, always_open, sort_order, version, created_by, created_at, updated_at)"+
					" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NULLIF($12, 0), $13, $14, NULLIF($15, 0), 0, $16,"+
					" $17, $18, $19, 1, $20, $21, $22);",
				idOf[of.Category], of.State, of.Channels, of.TitleEN, of.TitleFR, of.TextEN, of.TextFR, of.Image, of.Icon,
				string(rewards), string(costJSON), of.PlayerLimit, of.LimitReset, of.MaxPerPurchase, of.GlobalStock, of.MinLevel,
				b2i(of.Sandbox), b2i(of.Always), of.SortOrder, ImportActor, of.CreatedAt, of.UpdatedAt); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM shop_offers;")
			if err != nil {
				return err
			}
			id := last.At(0).Int64("id")
			for _, pr := range of.Periods {
				if _, err := tx.Exec(ctx, "INSERT INTO shop_offer_periods (offer_id, starts_at, ends_at) VALUES ($1, $2, $3);",
					id, pr.Start, pr.End); err != nil {
					return err
				}
				rep.Periods++
			}
		}
		_, err := audit.Write(ctx, tx, audit.Entry{ActorKind: audit.ActorCLI, ActorName: ImportActor, Action: "content.import",
			TargetKind: "content", TargetID: doc.ExportedAt, Summary: i18n.Encode(tr.M("import of the admin contents: %s", rep.summary())),
			After: map[string]any{"texts": rep.Texts, "bounties": rep.Bounties, "campaigns": rep.Campaigns, "categories": rep.Categories,
				"offers": rep.Offers, "periods": rep.Periods, "exported_at": doc.ExportedAt, "server_version": doc.ServerCommit}})
		return err
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
