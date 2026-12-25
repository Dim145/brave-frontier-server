package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/server/account"
)

// testDB returns a database migrated as at startup (empty MST tables: fresh database).
func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return time.Now().Unix() },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	return d
}

type guestLogin struct {
	Status string `json:"status"`
	Token  string `json:"token"`
	ID     string `json:"game_user_id"`
	No     string `json:"status_no"`
}

func login(t *testing.T, s *Server, params map[string]string) (guestLogin, string) {
	t.Helper()
	return loginAt(t, s, "/accounts/guest/login/", params)
}

func loginAt(t *testing.T, s *Server, path string, params map[string]string) (guestLogin, string) {
	t.Helper()
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	r := do(s, http.MethodGet, path+"?"+q.Encode(), "")
	var out guestLogin
	if err := json.Unmarshal(r.body, &out); err != nil || r.status != 200 || r.header.Get("Content-Type") != ctJSON {
		t.Fatalf("login: %d %s %v", r.status, r.body, err)
	}
	return out, string(r.body)
}

func TestGuestLogin(t *testing.T) {
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	ctx := context.Background()
	device := map[string]string{
		"dn": "SM-F946B", "vid": "00000000-0000-0000-0000-000000000000", "device_id": "",
		"altvid": "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", "identifiers": `{"android_id":"0123456789abcdef"}`,
	}
	first, _ := login(t, s, device)
	if first.Status != "successful" || first.No != "0" || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(first.Token) ||
		!regexp.MustCompile(`^[0-9A-Za-z]{8}$`).MatchString(first.ID) {
		t.Fatalf("first login: %+v", first)
	}
	row, err := d.Exec(ctx, "SELECT * FROM gumi_live_users WHERE id = $1;", first.ID)
	if err != nil || row.Len() != 1 {
		t.Fatalf("row: %v", err)
	}
	r := row.Front()
	if r.String("device_key") != account.Sha256Hex("android_id:0123456789abcdef") ||
		r.String("token_hash") != account.Sha256Hex(first.Token) || !r.IsNull("device_hint") ||
		r.String("device_hint_key") != r.String("device_key") || r.Int64("created_at") == 0 {
		t.Errorf("row: key %s token %s hint %v", r.String("device_key"), r.String("token_hash"), r.IsNull("device_hint"))
	}

	// Same device: same account, new token.
	second, _ := login(t, s, device)
	if second.ID != first.ID || second.Token == first.Token {
		t.Errorf("second login: %+v", second)
	}

	// Without a usable id: error, response recorded on the oracle.
	for _, p := range []map[string]string{
		{},
		{"vid": "00000000-0000-0000-0000-000000000000", "altvid": "0000-0000", "device_id": "1234567"},
		{"identifiers": `{"android_id":{"x":1}}`, "altvid": "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}, // Json::LogicError
	} {
		if _, raw := login(t, s, p); raw != `{"status":"error","token":"","game_user_id":"","status_no":"1"}` {
			t.Errorf("%v: %s", p, raw)
		}
	}

	// device_id, then altvid, when android_id is missing.
	other, _ := login(t, s, map[string]string{"device_id": "abcdef0123", "altvid": "0a1b2c3d-0000"})
	key, _ := d.Exec(ctx, "SELECT device_key FROM gumi_live_users WHERE id = $1;", other.ID)
	if key.Front().String("device_key") != account.Sha256Hex("device_id:abcdef0123") {
		t.Error("device_id key")
	}
}

func TestGuestLoginLegacyAndHint(t *testing.T) {
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	ctx := context.Background()

	// A single row without a device key (backup from before): adopted.
	if _, err := d.Exec(ctx, "INSERT INTO gumi_live_users (id) VALUES ($1);", "LEGACY01"); err != nil {
		t.Fatal(err)
	}
	got, _ := login(t, s, map[string]string{"altvid": "11111111-aaaa", "vid": "22222222-bbbb"})
	if got.ID != "LEGACY01" {
		t.Fatalf("adoption: %+v", got)
	}

	// New device key, same vid+altvid, account with a player: rebound.
	if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ($1, $2, $3);",
		"U1", "LEGACY01", "d"); err != nil {
		t.Fatal(err)
	}
	again, _ := login(t, s, map[string]string{"identifiers": `{"android_id":"aaaa0000bbbb"}`,
		"altvid": "11111111-aaaa", "vid": "22222222-bbbb"})
	if again.ID != "LEGACY01" {
		t.Errorf("device hint: %+v", again)
	}
	key, _ := d.Exec(ctx, "SELECT device_key FROM gumi_live_users WHERE id = $1;", "LEGACY01")
	if key.Front().String("device_key") != account.Sha256Hex("android_id:aaaa0000bbbb") {
		t.Error("key moved")
	}

	// Sessionless transfer reservation: the device without a player is bound to the target.
	fresh, _ := login(t, s, map[string]string{"device_id": "freshdev01"})
	now := time.Now().Unix()
	if _, err := d.Exec(ctx, "INSERT INTO transfer_device_claims (vid_hash, to_gumi_user_id, created_at, expires_at) VALUES ($1, $2, $3, $4);",
		account.Sha256Hex("vid:33333333-cccc"), "LEGACY01", now, now+3600); err != nil {
		t.Fatal(err)
	}
	claimed, _ := login(t, s, map[string]string{"device_id": "freshdev01", "vid": "33333333-cccc"})
	if claimed.ID != "LEGACY01" {
		t.Errorf("reservation: %+v (before: %s)", claimed, fresh.ID)
	}
	left, _ := d.Exec(ctx, "SELECT device_key, token_hash, unbound_at FROM gumi_live_users WHERE id = $1;", fresh.ID)
	if !left.Front().IsNull("device_key") || !left.Front().IsNull("token_hash") || left.Front().Int64("unbound_at") == 0 {
		t.Error("old device row not detached")
	}
	claims, _ := d.Exec(ctx, "SELECT * FROM transfer_device_claims;")
	if !claims.Empty() {
		t.Error("reservation not consumed")
	}
}

// Go extension (accounts, X5): after "Confirm OK" on a fresh install, the patched client
// logs in through /accounts/facebook/login/ (404 in the C++ server, game stuck). The route
// answers like the guest login, and honours the reservation of a sessionless transfer, by
// the advertising id or, when it is zero, by altvid.
func TestFacebookLogin(t *testing.T) {
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	ctx := context.Background()
	const zero = "00000000-0000-0000-0000-000000000000"
	device := map[string]string{
		"dn": "SM-F946B", "vid": zero, "device_id": "", "daid": zero,
		"altvid": "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", "identifiers": `{"android_id":"0123456789abcdef"}`,
	}
	facebook := func(p map[string]string) (guestLogin, string) {
		t.Helper()
		q := map[string]string{"facebook_access_info": "|"}
		for k, v := range p {
			q[k] = v
		}
		return loginAt(t, s, "/accounts/facebook/login/", q)
	}

	// Same device: the same account as the guest login, a fresh token, the only valid one.
	guest, _ := login(t, s, device)
	fb, _ := facebook(device)
	if fb.Status != "successful" || fb.No != "0" || fb.ID != guest.ID || fb.Token == guest.Token {
		t.Fatalf("Facebook login: %+v (guest %+v)", fb, guest)
	}
	if h := exec(t, d, "SELECT token_hash FROM gumi_live_users WHERE id = $1;", fb.ID).Front().String("token_hash"); h != account.Sha256Hex(fb.Token) {
		t.Error("Facebook login token not saved")
	}
	// Without a device id: the same error as the guest login.
	if _, raw := facebook(map[string]string{"vid": zero}); raw != `{"status":"error","token":"","game_user_id":"","status_no":"1"}` {
		t.Errorf("without device: %s", raw)
	}

	// The target account of a sessionless transfer, played by another device.
	target, _ := login(t, s, map[string]string{"identifiers": `{"android_id":"aaaa0000bbbb1111"}`})
	if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ($1, $2, $3);", "U1", target.ID, "d"); err != nil {
		t.Fatal(err)
	}
	claim := func(id string) {
		t.Helper()
		now := time.Now().Unix()
		if _, err := d.Exec(ctx, "INSERT INTO transfer_device_claims (vid_hash, to_gumi_user_id, created_at, expires_at) VALUES ($1, $2, $3, $4);",
			account.Sha256Hex("vid:"+id), target.ID, now, now+3600); err != nil {
			t.Fatal(err)
		}
	}

	// Advertising id at zero: the reservation by altvid (Ma5GnU0H of the patched
	// client) binds the fresh device, without a player, to the target.
	fresh := map[string]string{"identifiers": `{"android_id":"cccc2222dddd3333"}`, "vid": zero,
		"altvid": "5f0e1d2c-3b4a-4958-8776-655443322110"}
	before, _ := facebook(fresh)
	claim(fresh["altvid"])
	moved, _ := facebook(fresh)
	if moved.ID != target.ID {
		t.Fatalf("reservation by altvid: %+v (before: %s, target: %s)", moved, before.ID, target.ID)
	}
	if k := exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = $1;", target.ID).Front().String("device_key"); k != account.Sha256Hex("android_id:cccc2222dddd3333") {
		t.Error("device key not moved to the target")
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims;").Front().Int64("n"); n != 0 {
		t.Errorf("%d reservation(s) left", n)
	}

	// The phone case: the device already plays the target. The reservation is consumed, the
	// account stays the same; through the guest login too, and through the advertising id.
	same := map[string]string{"identifiers": fresh["identifiers"], "vid": "77777777-8888-4999-aaaa-bbbbbbbbbbbb",
		"altvid": "11111111-2222-4333-8444-555555555555"}
	claim(same["vid"])
	if again, _ := login(t, s, same); again.ID != target.ID {
		t.Errorf("same device: %+v", again)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims;").Front().Int64("n"); n != 0 {
		t.Errorf("%d reservation(s) left (same device)", n)
	}
}

// Fix (accounts, X5): a Transfer reserves both ids it received, and the login that follows may
// bring a different advertising id (the client falls back to android_id when Google Play
// services do not answer). The reservation is found by any id the login sends, android_id
// included, and serves once: the ids of the same transfer go with it.
func TestTransferClaimAfterAdvertisingIDChange(t *testing.T) {
	const (
		zero    = "00000000-0000-0000-0000-000000000000"
		adid    = "22222222-3333-4444-8555-666666666666"
		altvid  = "77777777-6666-4555-8444-333333333333"
		android = "cccc2222dddd3333"
	)
	fresh := map[string]string{"vid": adid, "altvid": altvid, "identifiers": `{"android_id":"` + android + `"}`}
	cases := []struct {
		name   string
		claims []string // the ids the Transfer reserved
		login  map[string]string
	}{
		{"android_id at the transfer, advertising id at the login", []string{android, altvid}, fresh},
		{"the same, original client (android_id sent twice)", []string{android}, fresh},
		{"advertising id at the transfer, android_id at the login", []string{adid, altvid},
			map[string]string{"vid": android, "altvid": altvid, "identifiers": fresh["identifiers"]}},
		{"advertising id not read yet at the login", []string{adid, altvid},
			map[string]string{"vid": "", "altvid": altvid, "identifiers": fresh["identifiers"]}},
		{"advertising id deleted in between", []string{adid, altvid},
			map[string]string{"vid": zero, "altvid": altvid, "identifiers": fresh["identifiers"]}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := testServer(t, nil)
			d := testDB(t)
			s.d.DB = d
			ctx := context.Background()
			player := func(android, userID string) string {
				t.Helper()
				got, _ := login(t, s, map[string]string{"identifiers": `{"android_id":"` + android + `"}`})
				if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ($1, $2, $3);", userID, got.ID, "d"); err != nil {
					t.Fatal(err)
				}
				return got.ID
			}
			claim := func(id, target string, at int64) {
				t.Helper()
				if _, err := d.Exec(ctx, "INSERT INTO transfer_device_claims (vid_hash, to_gumi_user_id, created_at, expires_at) VALUES ($1, $2, $3, $4);",
					account.Sha256Hex("vid:"+id), target, at, at+86400); err != nil {
					t.Fatal(err)
				}
			}
			target, other := player("aaaa0000bbbb1111", "U1"), player("eeee4444ffff5555", "U2")
			now := time.Now().Unix()
			for _, id := range c.claims {
				claim(id, target, now-60)
			}
			// Another phone's reservation, for another account: never touched.
			claim("99999999-8888-4777-8666-555555555555", other, now-60)

			moved, _ := login(t, s, c.login)
			if moved.ID != target {
				t.Fatalf("login: %s, want the target %s", moved.ID, target)
			}
			if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims WHERE to_gumi_user_id = $1;", target).Front().Int64("n"); n != 0 {
				t.Errorf("%d reservation(s) of the transfer left", n)
			}
			if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims;").Front().Int64("n"); n != 1 {
				t.Errorf("%d reservation(s), want the other phone's one", n)
			}

			// A device that plays another account keeps it, and the whole reservation is dropped.
			for _, id := range c.claims {
				claim(id, other, now-30)
			}
			if kept, _ := login(t, s, c.login); kept.ID != target {
				t.Errorf("the device lost its account: %s, want %s", kept.ID, target)
			}
			if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims;").Front().Int64("n"); n != 1 {
				t.Errorf("%d reservation(s) after the refusal, want the other phone's one", n)
			}
		})
	}
}

// Two transfers in a row from the same fresh install, to two accounts, under two advertising
// ids: the later one wins, whatever id finds the earlier one.
func TestTransferClaimLatestWins(t *testing.T) {
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	ctx := context.Background()
	const adid, altvid, android = "22222222-3333-4444-8555-666666666666", "77777777-6666-4555-8444-333333333333", "cccc2222dddd3333"
	targets := map[string]string{}
	for user, device := range map[string]string{"U1": "aaaa0000bbbb1111", "U2": "eeee4444ffff5555"} {
		got, _ := login(t, s, map[string]string{"identifiers": `{"android_id":"` + device + `"}`})
		if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ($1, $2, $3);", user, got.ID, "d"); err != nil {
			t.Fatal(err)
		}
		targets[user] = got.ID
	}
	now := time.Now().Unix()
	for _, c := range []struct {
		id, user string
		at       int64
	}{{adid, "U1", now - 120}, {android, "U2", now - 60}, {altvid, "U2", now - 60}} {
		if _, err := d.Exec(ctx, "INSERT INTO transfer_device_claims (vid_hash, to_gumi_user_id, created_at, expires_at) VALUES ($1, $2, $3, $4);",
			account.Sha256Hex("vid:"+c.id), targets[c.user], c.at, now+3600); err != nil {
			t.Fatal(err)
		}
	}
	params := map[string]string{"vid": adid, "altvid": altvid, "identifiers": `{"android_id":"` + android + `"}`}
	for i := 0; i < 2; i++ { // the second login meets the earlier reservation, and drops it
		if got, _ := login(t, s, params); got.ID != targets["U2"] {
			t.Fatalf("login %d: %s, want the later transfer's account %s", i+1, got.ID, targets["U2"])
		}
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM transfer_device_claims;").Front().Int64("n"); n != 0 {
		t.Errorf("%d reservation(s) left", n)
	}
}

func exec(t *testing.T, d *db.DB, sql string, args ...any) db.Result {
	t.Helper()
	rows, err := d.Exec(context.Background(), sql, args...)
	if err != nil || rows.Empty() {
		t.Fatalf("%s: %v", sql, err)
	}
	return rows
}

func TestJSONAndroidID(t *testing.T) {
	cases := map[string]string{
		`{"android_id":"abc"}`:                "abc",
		`{"android_id":"abc"} trailing`:       "abc",
		`{"android_id":12345678901}`:          "12345678901",
		`{"android_id":-5}`:                   "-5",
		`{"android_id":3.0}`:                  "3.0",
		`{"android_id":1e3}`:                  "1000.0",
		`{"android_id":true}`:                 "true",
		`{"android_id":null}`:                 "",
		`{"x":1}`:                             "",
		`[1]`:                                 "",
		`not json`:                            "",
		`{"android_id":"a","android_id":"b"}`: "b",
	}
	for in, want := range cases {
		if got, err := jsonAndroidID(in); err != nil || got != want {
			t.Errorf("jsonAndroidID(%s) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := jsonAndroidID(`{"android_id":[1]}`); err == nil {
		t.Error("array accepted")
	}
}

// O1: the search for a backup from before per-device accounts now reads only two rows;
// adoption stays reserved for a table of exactly one row without a key.
func TestGuestLoginLegacyNeedsSingleRow(t *testing.T) {
	s, _ := testServer(t, nil)
	d := testDB(t)
	s.d.DB = d
	ctx := context.Background()
	for _, id := range []string{"LEGACY01", "LEGACY02"} {
		if _, err := d.Exec(ctx, "INSERT INTO gumi_live_users (id) VALUES ($1);", id); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := login(t, s, map[string]string{"device_id": "abcdef0123"})
	if got.ID == "" || got.ID == "LEGACY01" || got.ID == "LEGACY02" {
		t.Fatalf("two rows without a key: %+v (no adoption expected)", got)
	}
	again, _ := login(t, s, map[string]string{"device_id": "abcdef0123"})
	if again.ID != got.ID {
		t.Fatalf("same device: %s then %s", got.ID, again.ID)
	}
}

// Intended deviation (E21): the guest login dump no longer contains the device ids, which
// are enough to log into the account.
func TestGuestLoginDumpMasksDeviceIDs(t *testing.T) {
	s, _ := testServer(t, nil)
	s.d.DB = testDB(t)
	dir := filepath.Join(t.TempDir(), "log")
	handlers.ConfigureDumpLogs(handlers.DumpLogConfig{Enable: true, Directory: dir, HTTPLogPrefix: "http_log",
		HTTPLogSuffix: ".log", DlcErrorLogName: "dlc_404.log"}, quiet)
	t.Cleanup(func() { handlers.ConfigureDumpLogs(handlers.DumpLogConfig{}, quiet) })

	got, _ := login(t, s, map[string]string{"identifiers": `{"android_id":"secret-android-0001"}`,
		"device_id": "secret-device-0001", "vid": "secret-vid-0001", "altvid": "secret-altvid-0001", "dn": "SM-F946B"})
	if got.ID == "" {
		t.Fatalf("login: %+v", got)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "http_log_guestLogin_*.log"))
	if len(files) != 1 {
		t.Fatalf("dumps: %v", files)
	}
	dump, _ := os.ReadFile(files[0])
	if strings.Contains(string(dump), "secret-") {
		t.Fatalf("device id in clear text:\n%s", dump)
	}
	if !strings.Contains(string(dump), "key=device_id,value=<redacted>") || !strings.Contains(string(dump), "key=dn,value=SM-F946B") {
		t.Fatalf("dump:\n%s", dump)
	}
}
