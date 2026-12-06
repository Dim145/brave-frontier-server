package contentexport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/bounty"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/shop"
	"bfserver/internal/webadmin/news"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	// t0: the time of the tests (2026-11-14 12:00 UTC).
	t0   = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	opts = Options{Now: func() time.Time { return t0 }, Commit: "abc1234"}
	// The administrator of the source database: their id must never come out.
	admin = admincore.AdminActor(7, "sam-admin", "203.0.113.9")
)

func init() {
	gme.SetLogger(quiet)
	audit.SetLogger(quiet)
}

// open: a new database; migrated: migrated as at server startup.
func open(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func migrated(t *testing.T) *db.DB {
	t.Helper()
	d := open(t)
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	cache.New().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func count(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	return exec(t, d, sql, args...).At(0).Int64("n")
}

// campaign: a row of admin_gift_campaigns set as by the admin.
func campaign(t *testing.T, d db.Database, title, state string, target admincore.CampaignTarget, scheduled, delivered int64) {
	t.Helper()
	rewards, _ := json.Marshal([]admincore.CampaignReward{{Type: "gems", Count: 3}, {Type: "zel", Count: 50000}})
	tg, _ := json.Marshal(target)
	started := int64(0)
	if delivered > 0 || state == admincore.CampaignRunning {
		started = 1_794_000_000
	}
	exec(t, d, "INSERT INTO admin_gift_campaigns (title, description, rewards_json, target_json, scheduled_at, state, delivered,"+
		" created_by, created_at, started_at, finished_at, error) VALUES ($1, $2, $3, $4, $5, $6, $7, 7, $8, $9, $10, $11);",
		title, "A gift <3 & thanks", string(rewards), string(tg), scheduled, state, delivered, 1_793_000_000, started, started, "")
}

// seed: a source database with contents of each kind, and player data that must never come
// out (players P1 "Alice" and P2 "Bob", their purchases, their deliveries, the administrator
// sam-admin).
func seed(t *testing.T) *db.DB {
	t.Helper()
	d := migrated(t)
	for _, p := range []struct{ id, gumi, name string }{{"P1", "G1", "Alice"}, {"P2", "G2", "Bob"}} {
		exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", p.gumi)
		exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 20);", p.id, p.gumi, p.name)
	}
	exec(t, d, "INSERT INTO admin_accounts (login, login_key, role, password_hash, created_at, updated_at)"+
		" VALUES ('sam-admin', 'sam-admin', 'owner', 'x', 1, 1);")

	// Texts: a page, a site setting (yes-no), a line, a free page.
	texts := news.NewTexts(d, func() time.Time { return time.Unix(1_793_500_000, 0) })
	who := overlay.Actor{ID: 7, Login: "sam-admin", IP: "203.0.113.9"}
	for _, x := range [][4]string{
		{"page.terms", "fr", "Conditions", "Jouez **loyalement** <3 & bien."},
		{"site.indexing", "en", "", "true"},
		{"site.name", "fr", "", "Mon serveur"},
		{"page.events", "en", "Events", "1. One\n2. Two"},
	} {
		if err := texts.Set(ctx, who, x[0], x[1], x[2], x[3]); err != nil {
			t.Fatalf("text %s: %v", x[0], err)
		}
	}

	// Bounties: two, the second one moved to the top of its section.
	store := bounty.NewStore(d, func() time.Time { return time.Unix(1_793_600_000, 0) })
	bActor := bounty.Actor{ID: 7, Login: "sam-admin", IP: "203.0.113.9"}
	for _, n := range []bounty.Notice{
		{Code: "COMBAT-1", Category: "battles", State: bounty.StateWanted, Priority: bounty.PriorityHigh,
			EN: bounty.Text{Title: "Battle one", What: "The <first> battle"}, FR: bounty.Text{Title: "Combat un"},
			List: "a.json\nb.json", Links: []bounty.Link{{Label: "Wiki", URL: "https://example.org/w"}}},
		{Code: "COMBAT-2", Category: "battles", State: bounty.StatePartial, Priority: bounty.PriorityLow,
			EN: bounty.Text{Title: "Battle two"}},
	} {
		if _, err := store.Create(ctx, bActor, n); err != nil {
			t.Fatalf("notice %s: %v", n.Code, err)
		}
	}

	// Campaigns, in each state; the targets that name P1 and P2.
	campaign(t, d, "Draft for all", admincore.CampaignDraft, admincore.CampaignTarget{All: true}, 1_900_000_000, 0)
	campaign(t, d, "Scheduled level 10", admincore.CampaignScheduled, admincore.CampaignTarget{MinLevel: 10}, 1_900_000_100, 0)
	campaign(t, d, "Done for all", admincore.CampaignDone, admincore.CampaignTarget{All: true, Sandbox: true}, 1_794_000_000, 2)
	campaign(t, d, "Cancelled", admincore.CampaignCancelled, admincore.CampaignTarget{All: true}, 0, 0)
	campaign(t, d, "For Alice and Bob", admincore.CampaignDone, admincore.CampaignTarget{IDs: []string{"P1", "P2"}}, 0, 2)
	campaign(t, d, "Failed list and active", admincore.CampaignFailed, admincore.CampaignTarget{IDs: []string{"P1"}, ActiveDays: 30}, 0, 1)
	campaign(t, d, "Running", admincore.CampaignRunning, admincore.CampaignTarget{All: true}, 0, 0)
	exec(t, d, "INSERT INTO admin_gift_deliveries (campaign_id, user_id, present_ids, delivered_at) VALUES (3, 'P1', '1,2', 1), (3, 'P2', '3,4', 1);")

	// Shop: category A created first but sorted after B; four offers.
	s := shop.New(shop.Options{DB: d, Now: func() time.Time { return time.Unix(1_794_100_000, 0) }, Log: quiet})
	catA, err := s.SaveCategory(ctx, admin, 0, shop.CategoryInput{TitleEN: "Packs A", TitleFR: "Packs A", Image: "shop/a.png", SortOrder: 5})
	if err != nil {
		t.Fatal(err)
	}
	catB, err := s.SaveCategory(ctx, admin, 0, shop.CategoryInput{TitleEN: "Bundles B", SortOrder: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCategoryState(ctx, admin, catA.ID, shop.CategoryActive); err != nil {
		t.Fatal(err)
	}
	mk := func(in shop.OfferInput, states ...string) shop.Offer {
		t.Helper()
		o, err := s.SaveOffer(ctx, admin, 0, 0, in)
		if err != nil {
			t.Fatalf("offer %s: %v", in.TitleEN, err)
		}
		for _, st := range states {
			if o, err = s.SetOfferState(ctx, admin, o.ID, st); err != nil {
				t.Fatalf("offer %s, %s: %v", in.TitleEN, st, err)
			}
		}
		return o
	}
	gold := mk(shop.OfferInput{CategoryID: catA.ID, TitleEN: "Gold pack", TitleFR: "Pack d'or", TextEN: "Lots of <zel> & more",
		Rewards: []shop.Line{{Type: "zel", Count: 1000}}, Cost: []shop.Line{{Type: "gems", Count: 5}},
		PlayerLimit: 2, LimitReset: shop.ResetDaily, GlobalStock: 100, Always: true, SortOrder: 2}, shop.StateActive)
	mk(shop.OfferInput{CategoryID: catA.ID, TitleEN: "Free karma", Rewards: []shop.Line{{Type: "karma", Count: 500}},
		Periods: []shop.Period{{Start: 1_900_000_000, End: 1_900_086_400}, {Start: 1_800_000_000, End: 1_800_086_400}}, SortOrder: 1})
	mk(shop.OfferInput{CategoryID: catB.ID, TitleEN: "Paused", Rewards: []shop.Line{{Type: "gems", Count: 1}},
		Cost: []shop.Line{{Type: "zel", Count: 10}, {Type: "item", ID: "20000", Count: 3}}, PlayerLimit: 1, Always: true}, shop.StateActive, shop.StatePaused)
	mk(shop.OfferInput{TitleEN: "Old offer", Rewards: []shop.Line{{Type: "zel", Count: 1}}, Always: true}, shop.StateArchived)
	exec(t, d, "UPDATE shop_offers SET sold = 7 WHERE id = $1;", gold.ID)
	exec(t, d, "INSERT INTO shop_player_counts (offer_id, user_id, window_key, count) VALUES ($1, 'P1', 0, 2);", gold.ID)
	exec(t, d, "INSERT INTO shop_purchases (offer_id, offer_version, user_id, quantity, window_key, channel, request_key, cost_json,"+
		" rewards_json, created_at) VALUES ($1, 1, 'P1', 1, 0, 'page', 'k1', '[]', '[]', 1);", gold.ID)
	return d
}

// export returns the encoded document of database d.
func export(t *testing.T, d db.Database) ([]byte, *Document, *Report) {
	t.Helper()
	doc, rep, err := Export(ctx, d, opts)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	b, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b, doc, rep
}

func TestRoundTrip(t *testing.T) {
	src := seed(t)
	b1, doc, rep := export(t, src)
	if got := rep.Summary(); got != "4 page text(s), 2 bounty(ies), 5 gift campaign(s), 2 shop category(ies) and 4 shop offer(s) (2 period(s))" {
		t.Errorf("export summary: %s", got)
	}
	// Nothing that names a player or an admin account.
	for _, s := range []string{`"P1"`, `"P2"`, "Alice", "Bob", `"G1"`, "sam-admin", "203.0.113.9", `"k1"`} {
		if bytes.Contains(b1, []byte(s)) {
			t.Errorf("the export contains %s", s)
		}
	}
	if bytes.Contains(b1, []byte(`"sold"`)) || bytes.Contains(b1, []byte(`"created_by"`)) || bytes.Contains(b1, []byte(`"ids"`)) {
		t.Error("the export carries sales, an author or a player list")
	}

	dst := migrated(t)
	got, err := Import(ctx, dst, b1, opts)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if got.Summary() != rep.Summary() {
		t.Errorf("import summary: %s; export: %s", got.Summary(), rep.Summary())
	}
	b2, _, _ := export(t, dst)
	if !bytes.Equal(b1, b2) {
		t.Errorf("different re-export:\n%s\n---\n%s", b1, b2)
	}
	// A document written before 2026-12-06 carries the former format: still read.
	old := bytes.Replace(b1, []byte(`"`+Format+`"`), []byte(`"`+LegacyFormat+`"`), 1)
	if bytes.Equal(old, b1) {
		t.Fatal("the export does not name its format")
	}
	if got, err := Import(ctx, migrated(t), old, opts); err != nil || got.Summary() != rep.Summary() {
		t.Errorf("import of the former format: %v", err)
	}

	// The imported database: counters at zero, authors erased, new ids, no player data.
	for sql, want := range map[string]int64{
		"SELECT COUNT(*) AS n FROM shop_offers WHERE sold <> 0 OR version <> 1 OR created_by <> 'import-content';": 0,
		"SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE state <> 'draft' OR delivered <> 0 OR created_by <> 0" +
			" OR started_at <> 0 OR finished_at <> 0 OR error <> '';": 0,
		"SELECT COUNT(*) AS n FROM web_content WHERE updated_by <> 0;":                               0,
		"SELECT COUNT(*) AS n FROM web_bounties WHERE updated_by <> 0;":                              0,
		"SELECT COUNT(*) AS n FROM admin_gift_deliveries;":                                           0,
		"SELECT COUNT(*) AS n FROM shop_purchases;":                                                  0,
		"SELECT COUNT(*) AS n FROM shop_player_counts;":                                              0,
		"SELECT COUNT(*) AS n FROM user_info;":                                                       0,
		"SELECT COUNT(*) AS n FROM admin_accounts;":                                                  0,
		"SELECT COUNT(*) AS n FROM shop_offers WHERE global_stock = 100 AND player_limit = 2;":       1,
		"SELECT COUNT(*) AS n FROM shop_offers WHERE player_limit IS NULL AND global_stock IS NULL;": 2,
		"SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'content.import' AND actor_kind = 'cli'" +
			" AND actor_name = 'import-content';": 1,
	} {
		if n := count(t, dst, sql); n != want {
			t.Errorf("%s: %d, want %d", sql, n, want)
		}
	}
	// Renumbered: B (sorted first) has id 1; the offers of A follow their category.
	if n := count(t, dst, "SELECT id AS n FROM shop_categories WHERE title_en = 'Bundles B';"); n != 1 {
		t.Errorf("Bundles B: id %d, want 1", n)
	}
	if n := count(t, dst, "SELECT COUNT(*) AS n FROM shop_offers o JOIN shop_categories c ON c.id = o.category_id"+
		" WHERE c.title_en = 'Packs A';"); n != 2 {
		t.Errorf("offers of Packs A: %d, want 2", n)
	}
	// The bounties keep their order; the offers, their periods and their state.
	notices, err := bounty.NewStore(dst, nil).List(ctx)
	if err != nil || len(notices) != 2 || notices[0].Code != "COMBAT-1" || notices[0].Links[0].URL != "https://example.org/w" {
		t.Errorf("imported notices: %+v, %v", notices, err)
	}
	offers, err := shop.New(shop.Options{DB: dst, Log: quiet}).Offers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, o := range offers {
		states[o.TitleEN] = o.State
		if o.TitleEN == "Free karma" && len(o.Periods) != 2 {
			t.Errorf("Free karma: %d period(s)", len(o.Periods))
		}
	}
	if want := map[string]string{"Gold pack": "active", "Free karma": "draft", "Paused": "paused", "Old offer": "archived"}; !equalMaps(states, want) {
		t.Errorf("offer states: %v", states)
	}
	_ = doc
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestCampaignRules checks draft, scheduled, sent, cancelled, and a target that names players.
func TestCampaignRules(t *testing.T) {
	_, doc, rep := export(t, seed(t))
	got := map[string]Campaign{}
	for _, c := range doc.GiftCampaigns {
		got[c.Title] = c
	}
	type want struct {
		scheduled int64
		target    admincore.CampaignTarget
	}
	for title, w := range map[string]want{
		"Draft for all":          {1_900_000_000, admincore.CampaignTarget{All: true}},
		"Scheduled level 10":     {1_900_000_100, admincore.CampaignTarget{MinLevel: 10}},
		"Done for all":           {0, admincore.CampaignTarget{All: true, Sandbox: true}},
		"Failed list and active": {0, admincore.CampaignTarget{ActiveDays: 30}},
		"Running":                {0, admincore.CampaignTarget{All: true}},
	} {
		c, ok := got[title]
		switch {
		case !ok:
			t.Errorf("%s: missing from the export", title)
		case c.ScheduledAt != w.scheduled:
			t.Errorf("%s: start %d, want %d", title, c.ScheduledAt, w.scheduled)
		case c.Target.All != w.target.All || c.Target.MinLevel != w.target.MinLevel || c.Target.ActiveDays != w.target.ActiveDays ||
			c.Target.Sandbox != w.target.Sandbox || len(c.Target.IDs) != 0:
			t.Errorf("%s: target %+v", title, c.Target)
		case c.Description != "A gift <3 & thanks" || len(c.Rewards) != 2 || c.CreatedAt != 1_793_000_000:
			t.Errorf("%s: %+v", title, c)
		}
	}
	for _, title := range []string{"Cancelled", "For Alice and Bob"} {
		if _, ok := got[title]; ok {
			t.Errorf("%s: exported", title)
		}
	}
	notes := strings.Join(rep.Notes, "\n")
	for _, s := range []string{`"Cancelled": cancelled, not carried over`, `"For Alice and Bob": its target only named players (2), not carried over`,
		"list of 1 player(s) removed", "7 sale(s) reset to zero", "1 shop purchase(s)", "2 campaign delivery(ies)"} {
		if !strings.Contains(notes, s) {
			t.Errorf("notes: %q missing from\n%s", s, notes)
		}
	}
}

// readOnly is a database that rejects any query other than a read.
type readOnly struct{ d *db.DB }

func (r readOnly) Exec(ctx context.Context, query string, args ...any) (db.Result, error) {
	if !strings.HasPrefix(strings.TrimSpace(query), "SELECT") {
		return db.Result{}, errors.New("write during the export: " + query)
	}
	return r.d.Exec(ctx, query, args...)
}

func (r readOnly) Begin(context.Context) (*db.Tx, error) {
	return nil, errors.New("transaction during the export")
}

func TestExportReadsOnly(t *testing.T) {
	src := seed(t)
	before := count(t, src, "SELECT COUNT(*) AS n FROM admin_audit_log;")
	if _, _, err := Export(ctx, readOnly{src}, opts); err != nil {
		t.Fatalf("read-only Export: %v", err)
	}
	if after := count(t, src, "SELECT COUNT(*) AS n FROM admin_audit_log;"); after != before {
		t.Errorf("audit log: %d rows before, %d after", before, after)
	}
}

// empty reports whether the content tables of a database are empty.
func empty(t *testing.T, d db.Database) bool {
	t.Helper()
	for _, c := range contentTables {
		if count(t, d, c.sql) != 0 {
			return false
		}
	}
	return true
}

// mutate returns the base document, modified by fn, encoded.
func mutate(t *testing.T, base []byte, fn func(m map[string]any)) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(base, &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func section(m map[string]any, name string) []any { return m[name].([]any) }

func item(m map[string]any, name string, i int) map[string]any {
	return section(m, name)[i].(map[string]any)
}

func TestRefusals(t *testing.T) {
	base, _, _ := export(t, seed(t))
	cases := []struct {
		name, want string
		data       []byte
	}{
		{"not JSON", "unreadable JSON", []byte("{")},
		{"a list", "unreadable JSON", []byte("[]")},
		{"invalid UTF-8", "UTF-8", []byte("{\"format\": \"\xff\"}")},
		{"too big", "bytes", bytes.Repeat([]byte(" "), MaxSize+1)},
		{"other format", "not an export of the admin contents", mutate(t, base, func(m map[string]any) { m["format"] = "bf-web-export" })},
		{"other version", "version 2 of the format", mutate(t, base, func(m map[string]any) { m["version"] = 2; m["new"] = true })},
		{"unknown field", "unknown or mistyped field", mutate(t, base, func(m map[string]any) { m["players"] = []any{} })},
		{"unknown field of an offer", "unknown or mistyped field", mutate(t, base, func(m map[string]any) { item(m, "shop_offers", 0)["sold"] = 3 })},
		{"text after the object", "after the JSON object", append(append([]byte{}, base...), []byte("{}")...)},
		{"missing section", "web_content missing", mutate(t, base, func(m map[string]any) { delete(m, "web_content") })},
		{"null section", "shop_offers missing", mutate(t, base, func(m map[string]any) { m["shop_offers"] = nil })},
		{"missing notices", "web_bounties missing", mutate(t, base, func(m map[string]any) { delete(m, "web_bounties") })},
		{"unknown text", "key unknown", mutate(t, base, func(m map[string]any) { item(m, "web_content", 0)["key"] = "page.Unknown!" })},
		{"language", "language", mutate(t, base, func(m map[string]any) { item(m, "web_content", 0)["lang"] = "de" })},
		{"duplicate text", "twice", mutate(t, base, func(m map[string]any) {
			m["web_content"] = append(section(m, "web_content"), section(m, "web_content")[0])
		})},
		{"title of a setting", "has no title", mutate(t, base, func(m map[string]any) {
			for _, x := range section(m, "web_content") {
				if x.(map[string]any)["key"] == "site.indexing" {
					x.(map[string]any)["title"] = "Title"
				}
			}
		})},
		{"yes-no setting", "true", mutate(t, base, func(m map[string]any) {
			for _, x := range section(m, "web_content") {
				if x.(map[string]any)["key"] == "site.indexing" {
					x.(map[string]any)["body"] = "maybe"
				}
			}
		})},
		{"invalid notice", "web_bounties", mutate(t, base, func(m map[string]any) { item(m, "web_bounties", 0)["category"] = "unknown" })},
		{"campaign that names a player", "names players", mutate(t, base, func(m map[string]any) {
			item(m, "gift_campaigns", 0)["target"] = map[string]any{"all": true, "ids": []any{"P1"}}
		})},
		{"campaign without a target", "filter", mutate(t, base, func(m map[string]any) { item(m, "gift_campaigns", 0)["target"] = map[string]any{} })},
		{"unknown gift", "unknown gift type", mutate(t, base, func(m map[string]any) {
			item(m, "gift_campaigns", 0)["rewards"] = []any{map[string]any{"type": "or", "id": "", "count": 1}}
		})},
		{"category without ref", "ref 0", mutate(t, base, func(m map[string]any) { item(m, "shop_categories", 0)["ref"] = 0 })},
		{"duplicate ref", "already taken", mutate(t, base, func(m map[string]any) { item(m, "shop_categories", 1)["ref"] = 1 })},
		{"category state", "state", mutate(t, base, func(m map[string]any) { item(m, "shop_categories", 0)["state"] = "paused" })},
		{"missing category", "not in the file", mutate(t, base, func(m map[string]any) { item(m, "shop_offers", 0)["category"] = 9 })},
		{"offer state", "state", mutate(t, base, func(m map[string]any) { item(m, "shop_offers", 0)["state"] = "sold" })},
		{"offer without content", "at least one content", mutate(t, base, func(m map[string]any) { item(m, "shop_offers", 0)["rewards"] = []any{} })},
		{"active without a period", "period", mutate(t, base, func(m map[string]any) {
			for _, x := range section(m, "shop_offers") {
				if o := x.(map[string]any); o["state"] == "active" {
					o["always_open"], o["periods"] = false, []any{}
				}
			}
		})},
		{"native without a category", "category", mutate(t, base, func(m map[string]any) {
			o := item(m, "shop_offers", 0)
			o["category"], o["channels"], o["image"], o["cost"] = 0, "native", "shop/x.png", []any{}
		})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := migrated(t)
			_, err := Import(ctx, d, c.data, opts)
			var refused *Error
			if !errors.As(err, &refused) {
				t.Fatalf("error %v, want a refusal", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("refusal %q; want %q", err, c.want)
			}
			if !empty(t, d) {
				t.Error("contents were written")
			}
		})
	}
}

// TestRefuseFilledBase checks a database one of whose content (or purchase) tables is not
// empty.
func TestRefuseFilledBase(t *testing.T) {
	data, _, _ := export(t, seed(t))
	for _, fill := range []struct{ table, sql string }{
		{"web_content", "INSERT INTO web_content(content_key, lang, title, body, updated_at, updated_by) VALUES('site.name', 'en', '', 'X', 1, 1);"},
		{"shop_purchases", "INSERT INTO shop_purchases (offer_id, offer_version, user_id, quantity, window_key, channel, request_key," +
			" cost_json, rewards_json, created_at) VALUES (1, 1, 'P9', 1, 0, 'page', 'k', '[]', '[]', 1);"},
		{"admin_gift_deliveries", "INSERT INTO admin_gift_deliveries (campaign_id, user_id, present_ids, delivered_at) VALUES (1, 'P9', '', 1);"},
	} {
		t.Run(fill.table, func(t *testing.T) {
			d := migrated(t)
			exec(t, d, fill.sql)
			_, err := Import(ctx, d, data, opts)
			if err == nil || !strings.Contains(err.Error(), "database already filled: "+fill.table+" (1 row(s))") {
				t.Fatalf("error %v", err)
			}
			total := int64(0)
			for _, c := range contentTables {
				total += count(t, d, c.sql)
			}
			if total != 1 {
				t.Errorf("%d content rows after the refusal, want 1", total)
			}
			if n := count(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;"); n != 0 {
				t.Errorf("%d audit log row(s) after the refusal", n)
			}
		})
	}
}

// TestRefuseUnmigrated checks a database the server has never started.
func TestRefuseUnmigrated(t *testing.T) {
	data, _, _ := export(t, seed(t))
	d := open(t)
	if _, err := Import(ctx, d, data, opts); err == nil || !strings.Contains(err.Error(), "database not migrated") {
		t.Errorf("import: %v", err)
	}
	if _, _, err := Export(ctx, d, opts); err == nil || !strings.Contains(err.Error(), "database not migrated") {
		t.Errorf("export: %v", err)
	}
}

// TestAllOrNothing checks that an error in the middle of the write cancels everything (here,
// the log is missing: the write of the bounties fails after the one of the texts).
func TestAllOrNothing(t *testing.T) {
	data, _, _ := export(t, seed(t))
	d := migrated(t)
	exec(t, d, "DROP TABLE admin_audit_log;")
	if _, err := Import(ctx, d, data, opts); err == nil {
		t.Fatal("import succeeded without an audit log")
	}
	if !empty(t, d) {
		t.Error("contents remained after the failure")
	}
}

// TestEmptyBase checks that a database without content gives an empty document, which imports.
func TestEmptyBase(t *testing.T) {
	b, doc, rep := export(t, migrated(t))
	if rep.Summary() != "0 page text(s), 0 bounty(ies), 0 gift campaign(s), 0 shop category(ies) and 0 shop offer(s) (0 period(s))" ||
		len(rep.Notes) != 0 || string(doc.WebBounties) != "[]" {
		t.Errorf("empty export: %s %v %s", rep.Summary(), rep.Notes, doc.WebBounties)
	}
	d := migrated(t)
	if _, err := Import(ctx, d, b, opts); err != nil {
		t.Fatal(err)
	}
	if b2, _, _ := export(t, d); !bytes.Equal(b, b2) {
		t.Errorf("different re-export:\n%s\n%s", b, b2)
	}
}

// TestEveryTableClassified checks that each table of a migrated database is classified, and
// that each content table is checked empty before an import.
func TestEveryTableClassified(t *testing.T) {
	d := migrated(t)
	res, err := d.Exec(ctx, "SELECT name FROM sqlite_master WHERE type = 'table';")
	if err != nil {
		t.Skipf("list of tables of SQLite only: %v", err)
	}
	var names []string
	for _, row := range res.Rows() {
		names = append(names, row.String("name"))
	}
	sort.Strings(names)
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
		if _, ok := Tables[n]; !ok {
			t.Errorf("table %s not classified (internal/contentexport/tables.go)", n)
		}
	}
	checked := map[string]bool{}
	for _, c := range contentTables {
		checked[c.table] = true
	}
	for n, class := range Tables {
		if !seen[n] {
			t.Errorf("table %s classified but missing from the migrated database", n)
		}
		if class == ClassContent && !checked[n] {
			t.Errorf("content table %s not checked before the import", n)
		}
	}
	if len(names) != len(Tables) {
		t.Errorf("%d tables, %d classified", len(names), len(Tables))
	}
}
