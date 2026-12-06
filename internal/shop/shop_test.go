package shop

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	admin = admincore.AdminActor(1, "admin", "127.0.0.1")
)

func init() {
	gme.SetLogger(quiet)
	audit.SetLogger(quiet)
}

// t0 is Friday 15 January 2027, 09:00 in Paris (08:00 UTC).
const t0 int64 = 1_800_000_000

// clock is the service time, adjustable.
type clock struct{ now atomic.Int64 }

func (c *clock) set(t int64) { c.now.Store(t) }

func (c *clock) add(d int64) { c.now.Add(d) }

func (c *clock) time() time.Time { return time.Unix(c.now.Load(), 0) }

func (c *clock) fn() func() time.Time { return c.time }

// newShop returns a fresh migrated database; players P1 (level 50, 500 gems, 100,000 zel,
// 5,000 karma, 100 guild tokens), P2 (level 5), P3 (Sandbox mode); the time is t0.
func newShop(t *testing.T) (*Service, *db.DB, *clock) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	cache.New().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for _, p := range []struct {
		id, gumi, name string
		level, gems    int64
		sandbox        int64
	}{{"P1", "G1", "Alice", 50, 500, 0}, {"P2", "G2", "Bob", 5, 50, 0}, {"P3", "G3", "Sandy", 50, 500, 1_700_000_000}} {
		exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", p.gumi)
		exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma, guild_tokens, sandbox_at)"+
			" VALUES ($1, $2, '', $3, $4, $5, 100000, 5000, 100, $6);", p.id, p.gumi, p.name, p.level, p.gems, p.sandbox)
	}
	c := &clock{}
	c.set(t0)
	return New(Options{DB: d, Now: c.fn(), Log: quiet}), d, c
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func one(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		return 0
	}
	return res.At(0).Int64("n")
}

func gems(t *testing.T, d db.Database, id string) int64 {
	return one(t, d, "SELECT gems AS n FROM user_info WHERE id = $1;", id)
}

// basic returns a free offer, always open, on the page, that gives 1,000 zel.
func basic() OfferInput {
	return OfferInput{TitleEN: "Starter pack", TitleFR: "Pack de départ", Rewards: []Line{{Type: "zel", Count: 1000}}, Always: true}
}

// sell creates and activates an offer.
func sell(t *testing.T, s *Service, in OfferInput) Offer {
	t.Helper()
	o, err := s.SaveOffer(ctx, admin, 0, 0, in)
	if err != nil {
		t.Fatalf("SaveOffer: %v", err)
	}
	if o, err = s.SetOfferState(ctx, admin, o.ID, StateActive); err != nil {
		t.Fatalf("activation: %v", err)
	}
	return o
}

var keys atomic.Int64

func key() string { return "k" + itoa(keys.Add(1)) }

// buy makes a purchase on the page, of the version on sale.
func buy(s *Service, user string, o Offer, q int64, units ...int64) (Purchase, error) {
	cur, err := s.Offer(ctx, o.ID)
	if err != nil {
		return Purchase{}, err
	}
	return s.Buy(ctx, BuyRequest{UserID: user, OfferID: o.ID, Version: cur.Version, Quantity: q, Channel: ChannelPage,
		RequestKey: key(), Units: units})
}

func wantRefusal(t *testing.T, err error, code string) *Refusal {
	t.Helper()
	r := AsRefusal(err)
	if r == nil || r.Code != code {
		t.Fatalf("rejection %q expected, got %v", code, err)
	}
	return r
}

func wantAdmin(t *testing.T, err error, code string) {
	t.Helper()
	if e := admincore.AsError(err); e == nil || e.Code != code {
		t.Fatalf("admin rejection %q expected, got %v", code, err)
	}
}

// presents returns a player's unclaimed gifts, "type:target:count:text".
func presents(t *testing.T, d db.Database, id string) []string {
	t.Helper()
	var out []string
	for _, r := range exec(t, d, "SELECT present_type, target_id, target_cnt, description FROM user_presents"+
		" WHERE user_id = $1 AND is_receipt = 0 ORDER BY present_id;", id).Rows() {
		out = append(out, itoa(r.Int64("present_type"))+":"+r.String("target_id")+":"+itoa(r.Int64("target_cnt"))+":"+r.String("description"))
	}
	return out
}

// addUnit adds a unit to the player (species unitID), favorite or not; returns its
// user_unit_id.
func addUnit(t *testing.T, d db.Database, user string, unitID int64, favorite bool) int64 {
	t.Helper()
	fav := int64(0)
	if favorite {
		fav = 1
	}
	exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec, favorite_flg)"+
		" VALUES ($1, $2, 1, 10, 100, 100, 100, 100, $3);", user, unitID, fav)
	return one(t, d, "SELECT MAX(user_unit_id) AS n FROM user_units WHERE user_id = $1;", user)
}

// auditActions returns the audit log actions, in order, "action:result".
func auditActions(t *testing.T, d db.Database, prefix string) []string {
	t.Helper()
	var out []string
	for _, r := range exec(t, d, "SELECT action, result FROM admin_audit_log ORDER BY id;").Rows() {
		if strings.HasPrefix(r.String("action"), prefix) {
			out = append(out, r.String("action")+":"+r.String("result"))
		}
	}
	return out
}

var oracleArchive sync.Once

// withOracle loads the oracle's tables and unit archive (skips without data).
func withOracle(t *testing.T) *cache.ServerCache {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	oracleArchive.Do(func() {
		archive.UnitArchiverInstance().Setup(l.File.Server(), archive.Options{BaseDir: l.File.Dir, Log: quiet})
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
	})
	return l.Cache
}
