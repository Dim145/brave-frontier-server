package social

import (
	"strings"
	"testing"

	"bfserver/internal/gme"
)

// fixDevice replaces std::random_device for the duration of the test.
func fixDevice(t *testing.T, v uint32) {
	t.Helper()
	prev := gme.RandomDevice
	gme.RandomDevice = func() uint32 { return v }
	t.Cleanup(func() { gme.RandomDevice = prev })
}

func TestShownName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Bob", "Bob"},
		{"<b>Bob</b>\x01\x7f\t", "bBob/b"},
		{strings.Repeat("é", 20), strings.Repeat("é", 16)}, // 40 bytes cut to 32
		{"a" + strings.Repeat("é", 20), "a" + strings.Repeat("é", 15) + "\xc3"}, // Identical to the C++: cut in the middle
		{"", ""},
	}
	for _, c := range cases {
		if got := shownName(c.in); got != c.want {
			t.Errorf("shownName(%q) = %q, expected %q", c.in, got, c.want)
		}
	}
}

func TestDrawCode(t *testing.T) {
	for _, c := range []struct {
		dev  uint32
		want string
	}{{0, "100000"}, {123, "100123"}, {899999, "999999"}, {900000, "100000"}, {4294967295, "267295"}} {
		fixDevice(t, c.dev)
		if got := drawCode(); got != c.want {
			t.Errorf("drawCode(%d) = %s, expected %s", c.dev, got, c.want)
		}
	}
}

func TestAccountResetFlow(t *testing.T) {
	useCache(t, nil)
	d := newTestDB(t)
	freezeGameClock(t, 1_800_000_000)
	fixDevice(t, 123)
	a := insertUser(t, d, "RA", "GRA", 12)
	exec(t, d, "UPDATE user_info SET username = '<Al>' WHERE id = 'RA';")

	search := func(id gme.UserIdentity, digits string) (string, bool) {
		t.Helper()
		popup, ok, err := AccountResetSearch(ctx, d, id, digits)
		if err != nil {
			t.Fatal(err)
		}
		return popup, ok
	}

	// An ordinary search, with no pending code: nothing.
	if _, ok := search(a, "123456789"); ok {
		t.Fatal("ordinary search taken for a reset")
	}

	popup, ok := search(a, "000000")
	want := "Reset Al (Lv 12, ID 1000RA)? Everything on this account is deleted for good: units, items, Gems and progress. " +
		"You start again at the tutorial. To confirm, search 100123 within 10 minutes."
	if !ok || popup != want {
		t.Fatalf("popup = %q, %v", popup, ok)
	}
	if popup, ok = search(a, "999999"); !ok || popup != "That is not your reset code. To get a new one, search 000000." {
		t.Fatalf("wrong code = %q, %v", popup, ok)
	}
	// Not six digits: an ordinary search; the code stays pending.
	if _, ok = search(a, "12345"); ok {
		t.Fatal("five digits taken for a code")
	}
	if popup, ok = search(a, "100123"); !ok || popup != "Reset confirmed. Close the game now. In about 2 minutes, start it again: you begin at the tutorial." {
		t.Fatalf("confirmation = %q, %v", popup, ok)
	}
	row := exec(t, d, "SELECT user_id, gumi_user_id, requested_at, state FROM account_reset_queue;")
	if row.Len() != 1 || row.At(0).String("gumi_user_id") != "GRA" || row.At(0).Int64("requested_at") != 1_800_000_000 ||
		row.At(0).String("state") != "queued" {
		t.Fatalf("queue = %d rows", row.Len())
	}
	// The code is consumed; a queued reset answers "on its way".
	if _, ok = search(a, "100123"); ok {
		t.Error("code reused")
	}
	if popup, _ = search(a, "000000"); popup != kOnItsWay {
		t.Errorf("queued = %q", popup)
	}

	// An expired code: 600 s later, six digits say "expired", then nothing more.
	b := insertUser(t, d, "RB", "GRB", 3)
	exec(t, d, "UPDATE user_info SET username = '' WHERE id = 'RB';")
	fixDevice(t, 7)
	if popup, _ = search(b, "000000"); !strings.HasPrefix(popup, "Reset your account (Lv 3, ID 1000RB)?") ||
		!strings.Contains(popup, "search 100007 within") {
		t.Fatalf("popup without a name = %q", popup)
	}
	gme.GameClock.Freeze(1_800_000_600)
	if popup, ok = search(b, "100007"); !ok || popup != "That reset code has run out. To get a new one, search 000000." {
		t.Fatalf("expired = %q, %v", popup, ok)
	}
	if _, ok = search(b, "100007"); ok {
		t.Error("the expired code is forgotten")
	}
	// Expired and not six digits: forgotten without a message.
	if _, ok = search(b, "000000"); !ok {
		t.Fatal("new code")
	}
	gme.GameClock.Freeze(1_800_001_300)
	if _, ok = search(b, "1234"); ok {
		t.Error("four digits on an expired code")
	}
	if _, has := resetPending["RB"]; has {
		t.Error("expired code kept")
	}

	// No unit, no card: the search is an ordinary one.
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username) VALUES ('RC', 'GRC', '', 'c');")
	if _, ok = search(gme.UserIdentity{GumiUserID: "GRC", UserID: "RC"}, "000000"); ok {
		t.Error("account without a unit")
	}
}
