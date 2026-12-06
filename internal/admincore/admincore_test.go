package admincore

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/server/account"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	gme.SetLogger(quiet)
	audit.SetLogger(quiet)
}

// newService returns a fresh, migrated database; players P1 "Alice" (Friend ID 271828182,
// username Hero), P2 "Bob", P3 "Alicia"; the time is fixed.
func newService(t *testing.T) (*Service, *db.DB) {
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
	for _, p := range []struct{ id, gumi, name, friend string }{
		{"P1", "GUMI-A1", "Alice", "271828182"}, {"P2", "GUMI-B2", "Bob", ""}, {"P3", "GUMI-C3", "Alicia", "123456789"},
	} {
		exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", p.gumi)
		exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"+
			" VALUES ($1, $2, '', $3, 12, 100, 5000, 40);", p.id, p.gumi, p.name)
		if p.friend != "" {
			exec(t, d, "UPDATE user_info SET friend_id = $1 WHERE id = $2;", p.friend, p.id)
		}
	}
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, d, "P1", "Hero", "hero", hash, 1000); err != nil {
		t.Fatal(err)
	}
	s := New(Options{DB: d, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		PasswordIterations: func() uint32 { return 1000 }, Log: quiet})
	return s, d
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func ids(hits []PlayerHit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.ID+":"+h.Match)
	}
	return out
}

func TestSearchPlayers(t *testing.T) {
	s, _ := newService(t)
	for _, c := range []struct {
		q    string
		want string
	}{
		{"P2", "P2:id"},
		{"p2", "P2:id"},                 // case-insensitive
		{"271828182", "P1:friend_id"},   // Friend ID
		{"271 828 182", "P1:friend_id"}, // with spaces
		{"HERO", "P1:username"},         // username, case-insensitive
		{"gumi-b2", "P2:gumi"},          // gumi id
		{"bob", "P2:name"},              // exact name
		{"ali", "P1:name P3:name"},      // start of the name, in id order
		{"alicia", "P3:name"},           // exact name first…
		{"lic", "P1:name P3:name"},      // …then the name that contains it
		{"her", "P1:username"},          // start of the username
		{"271", "P1:friend_id"},         // start of a Friend ID (at least 3 digits)
		{"30", ""},                      // too short for a Friend ID
		{"P", "P1:id P2:id P3:id"},      // start of an id
		{"zzz", ""},                     // nothing
		{"", ""},                        // empty
		{"   ", ""},                     // whitespace
		{strings.Repeat("x", 200), ""},  // too long, truncated
		{"Alice", "P1:name"},            // exact
	} {
		hits, err := s.SearchPlayers(ctx, c.q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(ids(hits), " "); got != c.want {
			t.Errorf("SearchPlayers(%q) = %q, want %q", c.q, got, c.want)
		}
	}
	// The fields of a result.
	hits, _ := s.SearchPlayers(ctx, "271828182", 1)
	if h := hits[0]; h.Username != "Alice" || h.AccountName != "Hero" || h.GumiUserID != "GUMI-A1" || h.Level != 12 || !h.Exact ||
		h.MatchLabel().In("en") != "Friend ID" {
		t.Errorf("result: %+v", h)
	}
	if hits, _ := s.SearchPlayers(ctx, "a", 1); len(hits) != 1 {
		t.Errorf("limit: %d", len(hits))
	}

	// FindPlayer: only an exact and unique designation (not the name).
	for ref, want := range map[string]string{"P3": "P3", "hero": "P1", "271 828 182": "P1", "GUMI-B2": "P2"} {
		if h, err := s.FindPlayer(ctx, ref); err != nil || h.ID != want {
			t.Errorf("FindPlayer(%q) = %+v, %v", ref, h, err)
		}
	}
	for _, ref := range []string{"Bob", "ali", "", "P9"} {
		if _, err := s.FindPlayer(ctx, ref); err != ErrNoPlayer {
			t.Errorf("FindPlayer(%q): %v", ref, err)
		}
	}
}

// MCP-2: a reference that designates two players at the same rank (one's username is
// another's gumi id) designates none.
func TestFindPlayerAmbiguous(t *testing.T) {
	s, d := newService(t)
	hash, _ := playeraccount.HashPassword("password1", 1000)
	if err := playeraccount.Create(ctx, d, "P3", "gumi-b2", "gumi-b2", hash, 1000); err != nil {
		t.Fatal(err)
	}
	if h, err := s.FindPlayer(ctx, "GUMI-B2"); err != ErrNoPlayer {
		t.Errorf("FindPlayer(ambiguous) = %+v, %v", h, err)
	}
	if h, err := s.FindPlayer(ctx, "P2"); err != nil || h.ID != "P2" {
		t.Errorf("FindPlayer(P2) = %+v, %v", h, err)
	}
}

func TestPlayersReadAndList(t *testing.T) {
	s, d := newService(t)
	total, list, err := s.ListPlayers(ctx, "ALI", 1, 0)
	if err != nil || total != 2 || len(list) != 1 || list[0].ID != "P1" {
		t.Errorf("list: %d %+v %v", total, list, err)
	}
	p, err := s.GetPlayer(ctx, "P1")
	if err != nil || p.Username != "Alice" || p.Gems != 100 || p.EnergyKnown || p.UnitsOwned != 0 {
		t.Errorf("sheet: %+v %v", p, err)
	}
	if _, err := s.GetPlayer(ctx, "P9"); err != ErrNoPlayer {
		t.Errorf("unknown: %v", err)
	}
	exec(t, d, "INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, description, present_date, is_receipt)"+
		" VALUES ('P1', 8, '', 5, 'x', 1, 0);")
	if p, _ := s.GetPlayer(ctx, "P1"); p.GiftsUnclaimed != 1 {
		t.Errorf("gifts: %d", p.GiftsUnclaimed)
	}
	if !ValidPlayerID("P1") || ValidPlayerID("") || ValidPlayerID("a b") || ValidPlayerID(strings.Repeat("x", 65)) {
		t.Error("ValidPlayerID")
	}
}

func TestActivity(t *testing.T) {
	s, d := newService(t)
	gme.ResetActivity()
	t.Cleanup(gme.ResetActivity)
	now := s.Now().Unix()
	// P1: guest login an hour ago; P2: game request seen 30 s ago; P3: nothing for two
	// days.
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = $1 WHERE id = 'GUMI-A1';", now-3600)
	exec(t, d, "UPDATE gumi_live_users SET last_login_at = $1 WHERE id = 'GUMI-C3';", now-2*86400)
	exec(t, d, "UPDATE gumi_live_users SET token_hash = $1 WHERE id = 'GUMI-B2';", account.Sha256Hex("tok"))
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(now-30, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
	if _, err := gme.GetUserIdentity(ctx, d, packets.LoginInfoReq{GumiLiveUserid: "GUMI-B2", GumiLiveToken: "tok", UserID: "P2"}, false, false); err != nil {
		t.Fatal(err)
	}
	n, err := s.ActivePlayers(ctx, now-86400)
	if err != nil || n != 2 {
		t.Errorf("active in 24 h: %d %v", n, err)
	}
	if n, _ := s.ActivePlayers(ctx, now-3*86400); n != 3 {
		t.Errorf("active in 3 days: %d", n)
	}
	a, err := s.PlayerActivity(ctx, "P2")
	if err != nil || !a.Online || a.LastSeen != now-30 || a.Requests != 1 || a.Last() != now-30 {
		t.Errorf("P2: %+v %v", a, err)
	}
	if a, _ := s.PlayerActivity(ctx, "P1"); a.Online || a.LastLogin != now-3600 || a.Last() != now-3600 {
		t.Errorf("P1: %+v", a)
	}
	exec(t, d, "UPDATE user_info SET open_mission_id = 1001 WHERE id = 'P1';")
	if a, _ := s.PlayerActivity(ctx, "P1"); a.OpenMission != 1001 {
		t.Errorf("open battle: %+v", a)
	}
	if _, err := s.PlayerActivity(ctx, "P9"); err != ErrNoPlayer {
		t.Errorf("unknown: %v", err)
	}
	if on := s.OnlinePlayers(10); len(on) != 1 || on[0].UserID != "P2" {
		t.Errorf("online: %+v", on)
	}
}

// Web writes (admin actor): same audit as the API, with the account.
func TestWritesAuditedForAdmin(t *testing.T) {
	s, d := newService(t)
	actor := AdminActor(7, "sam", "127.0.0.1")
	delta := int64(25)
	before, after, err := s.ChangeCurrency(ctx, actor, "P2", CurrencyChange{Zel: &Change{Delta: &delta}, Reason: "test run"})
	if err != nil || before["zel"] != 5000 || after["zel"] != 5025 {
		t.Fatalf("currencies: %v %v %v", before, after, err)
	}
	recs, err := audit.List(ctx, d, audit.Filter{TargetID: "P2"})
	if err != nil || len(recs) != 1 {
		t.Fatalf("audit: %+v %v", recs, err)
	}
	if r := recs[0]; r.ActorKind != audit.ActorAdmin || r.ActorID != "7" || r.ActorName != "sam" || r.Action != "players.currencies.update" ||
		i18n.Decode("en", r.Summary) != "zel 5000 → 5025" {
		t.Errorf("row: %+v", r)
	}
	// A rejection before the transaction (nothing requested) is audited too.
	if _, _, err := s.ChangeCurrency(ctx, actor, "P2", CurrencyChange{}); AsError(err) == nil || AsError(err).Code != "empty" {
		t.Errorf("nothing requested: %v", err)
	}
	if recs, _ := audit.List(ctx, d, audit.Filter{TargetID: "P2", Result: audit.ResultRefused}); len(recs) != 1 {
		t.Errorf("audited refusal: %+v", recs)
	}
	// Rename taken, then successful.
	if _, _, err := s.RenameAccount(ctx, actor, "P1", "Hero", ""); err != nil {
		t.Errorf("same username: %v", err)
	}
	if _, _, err := s.RenameAccount(ctx, actor, "P2", "Bobby", ""); err != ErrNoAccount {
		t.Errorf("without an account: %v", err)
	}
	if _, err := s.DeleteAccount(ctx, actor, "P1", "request"); err != nil {
		t.Errorf("deletion: %v", err)
	}
	recs, _ = audit.List(ctx, d, audit.Filter{Action: "players.account"})
	if len(recs) != 3 || recs[0].Action != "players.account.delete" || !strings.Contains(recs[0].BeforeJSON, "Hero") ||
		recs[1].Result != audit.ResultRefused {
		t.Errorf("accounts: %+v", recs)
	}
	if SystemActor().Kind != audit.ActorSystem {
		t.Error("SystemActor")
	}
}
