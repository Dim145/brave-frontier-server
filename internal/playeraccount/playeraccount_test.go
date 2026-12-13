package playeraccount

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/db"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

// testDB returns a new, migrated database (C++ then extension migrations), with two
// players.
func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"u1", "u2"} {
		mustExec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ($1, $2, '', $3);",
			id, "g-"+id, "name-"+id)
	}
	return d
}

func mustExec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func TestNormalizeUsername(t *testing.T) {
	for _, c := range []struct{ in, display, key string }{
		{"Alice", "Alice", "alice"},
		{"  Bob_42\t", "Bob_42", "bob_42"},
		{"x-1", "x-1", "x-1"},
		{"ABCDEFGHIJKLMNOP", "ABCDEFGHIJKLMNOP", "abcdefghijklmnop"},
		{"_a_", "_a_", "_a_"},
	} {
		display, key, ok := NormalizeUsername(c.in)
		if !ok || display != c.display || key != c.key {
			t.Errorf("%q: %q %q %v", c.in, display, key, ok)
		}
	}
	for _, in := range []string{"", "ab", "ABCDEFGHIJKLMNOPQ", "123456", "12_34", "a b", "é-man", "alice@x",
		"<b>bob</b>", "al\x00ce", "---", "a.b"} {
		if _, _, ok := NormalizeUsername(in); ok {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestValidPassword(t *testing.T) {
	for _, p := range []string{"lunarmoth", "Pa$$w0rd!", strings.Repeat("x", 32), "~!@$%^&()_+{}|:?"} {
		if !ValidPassword(p) {
			t.Errorf("%q refused", p)
		}
	}
	for _, p := range []string{"", "short1!", strings.Repeat("x", 33), "with space", "tab\tinside", "accentué1", "\x7fdelete1", "~!@#$%^&*()_+{}|:\"<>?"} {
		if ValidPassword(p) {
			t.Errorf("%q accepted", p)
		}
	}
}

// Common passwords of 8 to 32 characters (SecLists' 10k-most-common.txt, through
// adminauth.IsCommonPassword) are refused with ErrPasswordCommon, whatever their case; a
// password outside the rule keeps ErrPasswordRule.
func TestCheckNewPasswordCommon(t *testing.T) {
	for _, p := range []string{"password", "PassWord", "ILOVEYOU", "12345678", "trustno1", "password1234"} {
		if err := CheckNewPassword(p); !errors.Is(err, ErrPasswordCommon) {
			t.Errorf("CheckNewPassword(%q) = %v, want ErrPasswordCommon", p, err)
		}
	}
	for _, p := range []string{"Kx7-quartz-Moon", "lunarmoth", "zebra-kite"} {
		if err := CheckNewPassword(p); err != nil {
			t.Errorf("CheckNewPassword(%q) = %v, want accepted", p, err)
		}
	}
	for _, p := range []string{"pass word", "pass#word", "passwor"} {
		if err := CheckNewPassword(p); !errors.Is(err, ErrPasswordRule) {
			t.Errorf("CheckNewPassword(%q) = %v, want ErrPasswordRule", p, err)
		}
	}
}

// An all-digit (or empty) Transfer ID follows the transfer code path, unchanged;
// everything else is a username.
func TestIsTransferCodeInput(t *testing.T) {
	for _, in := range []string{"", "12", "1234567890", " 1234567890 ", "\t0000000000\n", "99999999999999"} {
		if !IsTransferCodeInput(in) {
			t.Errorf("%q: not a code", in)
		}
	}
	for _, in := range []string{"Alice", "123a", "12 34", "a", "-1", "1,000"} {
		if IsTransferCodeInput(in) {
			t.Errorf("%q: taken for a code", in)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	hash, ok := HashPassword("correct horse", 1000)
	if !ok || !strings.HasPrefix(hash, "pbkdf2-sha256$1000$") {
		t.Fatalf("hash: %q %v", hash, ok)
	}
	again, _ := HashPassword("correct horse", 1000)
	if again == hash {
		t.Error("same salt twice")
	}
	if ok, ran := VerifyPassword("correct horse", hash); !ok || !ran {
		t.Error("right password refused")
	}
	if ok, _ := VerifyPassword("Correct horse", hash); ok {
		t.Error("wrong password accepted")
	}
}

func TestCreateAndUniqueness(t *testing.T) {
	d := testDB(t)
	hash, _ := HashPassword("password1", 1000)
	if err := Create(ctx, d, "u1", "Alice", "alice", hash, 100); err != nil {
		t.Fatal(err)
	}
	if err := Create(ctx, d, "u1", "Other", "other", hash, 100); !errors.Is(err, ErrHasAccount) {
		t.Errorf("second account: %v", err)
	}
	if err := Create(ctx, d, "u2", "ALICE", "alice", hash, 100); !errors.Is(err, ErrUsernameTaken) {
		t.Errorf("username taken regardless of case: %v", err)
	}
	if err := Create(ctx, d, "absent", "Ghost", "ghost", hash, 100); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("unknown player: %v", err)
	}
	acc, err := FindByUsername(ctx, d, "alice")
	if err != nil || acc == nil || acc.UserID != "u1" || acc.Username != "Alice" || acc.CreatedAt != 100 || acc.UpdatedAt != 100 {
		t.Fatalf("read: %+v %v", acc, err)
	}
	if acc, err := Get(ctx, d, "u2"); acc != nil || err != nil {
		t.Errorf("u2 without an account: %+v %v", acc, err)
	}

	// Rename: case only (allowed), username taken, new username.
	if err := Rename(ctx, d, "u1", "ALICE", "alice", hash, 200); err != nil {
		t.Fatalf("case: %v", err)
	}
	if err := Create(ctx, d, "u2", "Bob", "bob", hash, 100); err != nil {
		t.Fatal(err)
	}
	if err := Rename(ctx, d, "u1", "bob", "bob", hash, 200); !errors.Is(err, ErrUsernameTaken) {
		t.Errorf("someone else's username: %v", err)
	}
	if err := Rename(ctx, d, "u1", "Zed", "zed", "autre", 200); !errors.Is(err, ErrChanged) {
		t.Errorf("password changed in the meantime: %v", err)
	}
	if err := Rename(ctx, d, "u1", "Zed", "zed", hash, 300); err != nil {
		t.Fatal(err)
	}
	if acc, _ := FindByUsername(ctx, d, "alice"); acc != nil {
		t.Error("old username still taken")
	}
	if acc, _ := Get(ctx, d, "u1"); acc.Username != "Zed" || acc.UpdatedAt != 300 {
		t.Errorf("renamed: %+v", acc)
	}
	if err := Rename(ctx, d, "absent", "Ghost", "ghost", "", 1); !errors.Is(err, ErrNoAccount) {
		t.Errorf("without an account: %v", err)
	}

	// Deletion: the player stays.
	if ok, err := Delete(ctx, d, "u1"); !ok || err != nil {
		t.Fatalf("deletion: %v %v", ok, err)
	}
	if ok, err := Delete(ctx, d, "u1"); ok || err != nil {
		t.Errorf("second deletion: %v %v", ok, err)
	}
	if mustExec(t, d, "SELECT 1 FROM user_info WHERE id = 'u1';").Empty() {
		t.Error("player deleted with their account")
	}
	if err := Create(ctx, d, "u3", "Zed", "zed", hash, 1); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("u3: %v", err)
	}
}

// Ten wrong passwords lock the account for LockSeconds; a locked account is rejected
// without derivation (unless forgiven); SetPassword lifts the lock.
func TestVerifyAndLock(t *testing.T) {
	d := testDB(t)
	hash, _ := HashPassword("password1", 1000)
	if err := Create(ctx, d, "u1", "Alice", "alice", hash, 1); err != nil {
		t.Fatal(err)
	}
	const now = 1_000_000
	acc, _ := Get(ctx, d, "u1")
	if v, err := Verify(ctx, d, acc, "password1", now, false); v != Accepted || err != nil {
		t.Fatalf("right password: %v %v", v, err)
	}
	for i := int64(1); i <= MaxFailedPasswords; i++ {
		acc, _ = Get(ctx, d, "u1")
		if v, err := Verify(ctx, d, acc, "wrong", now, false); v != WrongPassword || err != nil {
			t.Fatalf("failure %d: %v %v", i, v, err)
		}
	}
	acc, _ = Get(ctx, d, "u1")
	if acc.FailedAttempts != MaxFailedPasswords || acc.LockedUntil != now+LockSeconds {
		t.Fatalf("lock: %+v", acc)
	}
	if v, _ := Verify(ctx, d, acc, "password1", now+10, false); v != Locked {
		t.Errorf("locked: %v", v)
	}
	// Review 127 (2-02): the forgiveness does not cover the failures counted since the
	// Check (which resets them); below MaxFailedPasswords, it lifts the lock.
	if v, _ := Verify(ctx, d, acc, "password1", now+10, true); v != Locked {
		t.Errorf("lock forgiven after %d failures: %v", acc.FailedAttempts, v)
	}
	forgiven := *acc
	forgiven.FailedAttempts = MaxFailedPasswords - 1
	if v, _ := Verify(ctx, d, &forgiven, "password1", now+10, true); v != Accepted {
		t.Errorf("lock forgiven: %v", v)
	}
	if v, _ := Verify(ctx, d, acc, "password1", now+LockSeconds, false); v != Accepted {
		t.Errorf("lock expired: %v", v)
	}
	if err := CheckSucceeded(ctx, d, "u1", now+LockSeconds); err != nil {
		t.Fatal(err)
	}
	if acc, _ = Get(ctx, d, "u1"); acc.FailedAttempts != 0 || acc.LastCheckOkAt != now+LockSeconds {
		t.Errorf("after a Check: %+v", acc)
	}

	// The admin (without an old digest) lifts a lock.
	if err := RecordFailure(ctx, d, "u1", now); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, "UPDATE player_accounts SET locked_until = 9999999999 WHERE user_id = 'u1';")
	newHash, _ := HashPassword("newpassword", 1000)
	if err := SetPassword(ctx, d, "u1", "", newHash, now); err != nil {
		t.Fatal(err)
	}
	if acc, _ = Get(ctx, d, "u1"); acc.LockedUntil != 0 || acc.FailedAttempts != 0 || acc.PasswordHash != newHash {
		t.Errorf("reset: %+v", acc)
	}
	if err := SetPassword(ctx, d, "u1", hash, newHash, now); !errors.Is(err, ErrChanged) {
		t.Errorf("stale old hash: %v", err)
	}
	if err := SetPassword(ctx, d, "u2", "", newHash, now); !errors.Is(err, ErrNoAccount) {
		t.Errorf("without an account: %v", err)
	}
}

// Page tokens: tied to the player, 15 minutes, only the digest in the database, at most
// five live per player, revoked all at once.
func TestPageTokens(t *testing.T) {
	d := testDB(t)
	const now = 2_000_000
	tok, err := NewPageToken(ctx, d, "u1", now)
	if err != nil || !wellFormedToken(tok) {
		t.Fatalf("token: %q %v", tok, err)
	}
	if stored := mustExec(t, d, "SELECT token_hash, user_id, expires_at FROM account_page_tokens;"); stored.Len() != 1 ||
		stored.At(0).String("token_hash") != pageTokenHash(tok) || stored.At(0).Int64("expires_at") != now+PageTokenSeconds {
		t.Fatalf("storage: %v", stored.Rows())
	}
	if strings.Contains(mustExec(t, d, "SELECT token_hash FROM account_page_tokens;").At(0).String("token_hash"), tok) {
		t.Error("token stored in clear in the database")
	}
	for _, c := range []struct {
		token string
		at    int64
		want  string
	}{
		{tok, now, "u1"},
		{tok, now + PageTokenSeconds - 1, "u1"},
		{tok, now + PageTokenSeconds, ""},
		{strings.ToUpper(tok), now, ""},
		{tok[:63], now, ""},
		{strings.Repeat("0", 64), now, ""},
		{"", now, ""},
	} {
		if got, err := PageUser(ctx, d, c.token, c.at); got != c.want || err != nil {
			t.Errorf("%.12s… at %d: %q %v", c.token, c.at, got, err)
		}
	}

	// Another player has their own token.
	other, _ := NewPageToken(ctx, d, "u2", now)
	if got, _ := PageUser(ctx, d, other, now); got != "u2" {
		t.Errorf("u2: %q", got)
	}

	// At most five live tokens: the oldest goes.
	toks := []string{tok}
	for i := 0; i < MaxPageTokens; i++ {
		x, err := NewPageToken(ctx, d, "u1", now+int64(i))
		if err != nil {
			t.Fatal(err)
		}
		toks = append(toks, x)
	}
	if n := mustExec(t, d, "SELECT count(*) AS n FROM account_page_tokens WHERE user_id = 'u1';").At(0).Int64("n"); n != MaxPageTokens {
		t.Errorf("%d live tokens", n)
	}
	if got, _ := PageUser(ctx, d, toks[0], now); got != "" {
		t.Error("the oldest token remains")
	}
	if got, _ := PageUser(ctx, d, toks[len(toks)-1], now); got != "u1" {
		t.Error("the newest is lost")
	}

	// Expired tokens are deleted at the next creation.
	if _, err := NewPageToken(ctx, d, "u2", now+PageTokenSeconds+10); err != nil {
		t.Fatal(err)
	}
	if n := mustExec(t, d, "SELECT count(*) AS n FROM account_page_tokens;").At(0).Int64("n"); n != 1 {
		t.Errorf("%d tokens after expiry", n)
	}

	// Revocation.
	again, _ := NewPageToken(ctx, d, "u1", now)
	if err := RevokePageTokens(ctx, d, "u1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := PageUser(ctx, d, again, now); got != "" {
		t.Error("revoked token still valid")
	}
}

func TestPageBase(t *testing.T) {
	t.Cleanup(func() { SetPageBase("", "") })
	SetPageBase("", "")
	if base, err := PageBase("10.0.2.2:9960"); err != nil || base != "http://10.0.2.2:9960" {
		t.Errorf("request host: %q %v", base, err)
	}
	for _, bad := range []string{"", "evil.com/path", "a b", "x\r\nSet-Cookie: y", strings.Repeat("a", 254)} {
		if _, err := PageBase(bad); !errors.Is(err, ErrNoPageBase) {
			t.Errorf("host %q accepted", bad)
		}
	}
	SetPageBase("", "192.0.2.23:9960")
	if base, _ := PageBase("10.0.2.2:9960"); base != "http://192.0.2.23:9960" {
		t.Errorf("BF_PUBLIC_HOST: %q", base)
	}
	SetPageBase("https://bf.example.com", "192.0.2.23:9960")
	if base, _ := PageBase(""); base != "https://bf.example.com" {
		t.Errorf("BF_WEB_BASE_URL: %q", base)
	}
	if got := PageURL("https://bf.example.com", "ab"); got != "https://bf.example.com/bf/web/account?t=ab" {
		t.Errorf("URL: %q", got)
	}
}

func TestParseWebBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"https://bf.example.com":       "https://bf.example.com",
		"https://bf.example.com/":      "https://bf.example.com",
		" http://10.0.0.5:9960/ ":      "http://10.0.0.5:9960",
		"https://bf.example.com/jeu/":  "https://bf.example.com/jeu",
		"HTTPS://bf.example.com:8443/": "https://bf.example.com:8443",
	} {
		if got, err := ParseWebBaseURL(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"bf.example.com", "ftp://bf.example.com", "https://", "https://u:p@bf.example.com",
		"https://bf.example.com/?x=1", "https://bf.example.com/#a", "javascript:alert(1)", "https://bad host/"} {
		if got, err := ParseWebBaseURL(in); err == nil {
			t.Errorf("%q accepted: %q", in, got)
		}
	}
}

// Step 3: the "Secure your account?" reminder, for a player without a username and if
// enabled.
func TestNeedsReminder(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { SetReminder(true) })
	if !ReminderEnabled() {
		t.Fatal("reminder off by default")
	}
	if need, err := NeedsReminder(ctx, d, "u1"); err != nil || !need {
		t.Fatalf("without a username: %v %v", need, err)
	}
	if need, err := NeedsReminder(ctx, d, ""); err != nil || need {
		t.Errorf("without a player: %v %v", need, err)
	}
	hash, _ := HashPassword("password1", 1000)
	if err := Create(ctx, d, "u1", "Alice", "alice", hash, 100); err != nil {
		t.Fatal(err)
	}
	if need, err := NeedsReminder(ctx, d, "u1"); err != nil || need {
		t.Errorf("with a username: %v %v", need, err)
	}
	SetReminder(false)
	if need, err := NeedsReminder(ctx, d, "u2"); err != nil || need {
		t.Errorf("reminder off: %v %v", need, err)
	}
}
