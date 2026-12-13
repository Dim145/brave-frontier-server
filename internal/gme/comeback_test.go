package gme

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bfserver/internal/forge"
)

// writeComebackGift puts server/comeback_gift.json in a temporary overlay; the file is removed
// (and seen removed) at the end of the test.
func writeComebackGift(t *testing.T, text string) func(string) {
	t.Helper()
	prev := forge.BalanceRoot()
	root := t.TempDir()
	path := filepath.Join(root, "server", "comeback_gift.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		// A new date for each write: liveFile sees the change even within the same second.
		at := time.Now().Add(time.Duration(len(text)) * time.Second)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(text)
	forge.SetBalanceRoot(root)
	t.Cleanup(func() {
		_ = os.Remove(path)
		forge.GetComebackGift() // the file is gone: the next test starts without it
		forge.SetBalanceRoot(prev)
	})
	return write
}

// TestComebackGiftAtLogin (extension X29): the gift at the first login of a day at least
// absent_days after the last one, once, with the login streak counted as without it.
func TestComebackGiftAtLogin(t *testing.T) {
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	zone := time.FixedZone("UTC+10", 10*3600)
	useZone(t, zone)
	at := func(day int) int64 { return time.Date(2026, 11, day, 12, 0, 0, 0, zone).Unix() }
	login := func(day int) {
		t.Helper()
		freezeClock(t, at(day))
		if err := TouchLoginStreak(ctx, d, id); err != nil {
			t.Fatal(err)
		}
	}
	gifts := func() int64 {
		return exec(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'U1';").At(0).Int64("n")
	}
	streak := func() (int32, int32) {
		r := exec(t, d, "SELECT login_cnt, serial_login_day FROM user_team_archive WHERE user_id = 'U1';").At(0)
		return r.Int32("login_cnt"), r.Int32("serial_login_day")
	}

	// Without the file: nothing.
	login(1)
	login(12)
	if n := gifts(); n != 0 {
		t.Fatalf("without the file: %d gift(s)", n)
	}

	write := writeComebackGift(t, `{"format": 1, "enabled": true, "absent_days": 7, "text": "Welcome back!",
		"gifts": [{"type": "gems", "count": 5}, {"type": "unit", "id": "60143", "count": 1}]}`)
	login(15) // 3 days after the 12th: no gift
	if n := gifts(); n != 0 {
		t.Fatalf("3 days: %d gift(s)", n)
	}
	login(22) // 7 days: the gift
	rows := exec(t, d, "SELECT present_type, target_id, target_cnt, description, is_receipt FROM user_presents"+
		" WHERE user_id = 'U1' ORDER BY present_id;")
	if rows.Len() != 2 {
		t.Fatalf("7 days: %d gift(s)", rows.Len())
	}
	for i, want := range []struct {
		kind   int32
		target string
		count  int32
	}{{8, "", 5}, {6, "60143", 1}} {
		r := rows.At(i)
		if r.Int32("present_type") != want.kind || r.String("target_id") != want.target || r.Int32("target_cnt") != want.count ||
			r.String("description") != "Welcome back!" || r.Int32("is_receipt") != 0 {
			t.Errorf("gift %d: type %d, id %q, count %d, %q", i, r.Int32("present_type"), r.String("target_id"),
				r.Int32("target_cnt"), r.String("description"))
		}
	}
	login(22) // the same day again: nothing more
	if n := gifts(); n != 2 {
		t.Fatalf("second login of the day: %d gift(s)", n)
	}
	if c, s := streak(); c != 4 || s != 1 {
		t.Errorf("streak: %d logins, %d in a row", c, s)
	}
	login(23)
	if c, s := streak(); c != 5 || s != 2 {
		t.Errorf("streak the next day: %d logins, %d in a row", c, s)
	}

	// Two logins at the same moment after an absence: one gift.
	freezeClock(t, at(30)+86400*10)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- TouchLoginStreak(ctx, d, id)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := gifts(); n != 4 {
		t.Fatalf("two logins at once: %d gift(s), want 4", n)
	}

	// Disabled: nothing, and the day is still counted.
	write(`{"format": 1, "enabled": false, "gifts": [{"type": "gems", "count": 5}]}`)
	freezeClock(t, at(30)+86400*40)
	if err := TouchLoginStreak(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	if n := gifts(); n != 4 {
		t.Fatalf("disabled: %d gift(s)", n)
	}
	if c, _ := streak(); c != 7 {
		t.Errorf("disabled, logins: %d", c)
	}
}
