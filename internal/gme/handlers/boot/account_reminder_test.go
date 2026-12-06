package boot

// Go extension (accounts, step 3, docs/accounts.md § 2.5): the signal for the "Secure your
// account?" reminder in the login block of Initialize and UserInfo.

import (
	"path/filepath"
	"testing"

	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/playeraccount"
)

func TestAccountReminder(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	t.Cleanup(func() { playeraccount.SetReminder(true) })
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-reminder")

	// Device without a player: the Initialize of the C++ (tutorial), without a signal.
	if v := first(t, success(t, Initialize, "{"+p.login()+"}"), "IKqx1Cn9")["iyJH5k6p"]; v == "1" {
		t.Fatalf("device without player: iyJH5k6p = %v", v)
	}
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`
	if res, err := call(t, CreateUser, create); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")

	expect := func(want, why string) {
		t.Helper()
		for _, c := range []struct {
			name string
			fn   handlers.Func
		}{{"Initialize", Initialize}, {"UserInfo", UserInfo}} {
			info := first(t, success(t, c.fn, "{"+p.login()+"}"), "IKqx1Cn9")
			if info["h7eY3sAK"] != p.userID {
				t.Fatalf("%s: player %v", c.name, info["h7eY3sAK"])
			}
			if got := info["iyJH5k6p"]; got != want {
				t.Errorf("%s, %s: iyJH5k6p = %v, %q expected", why, c.name, got, want)
			}
		}
	}

	// Reminder active (default), player without a username: "1".
	if !playeraccount.ReminderEnabled() {
		t.Fatal("reminder disabled by default")
	}
	expect("1", "without a username")

	// BF_ACCOUNT_REMINDER=false: the "0" of the C++.
	playeraccount.SetReminder(false)
	expect("0", "reminder disabled")
	playeraccount.SetReminder(true)

	// A username created: no more signal.
	hash, ok := playeraccount.HashPassword("password1", 1000)
	if !ok {
		t.Fatal("hashing")
	}
	if err := playeraccount.Create(ctx, d, p.userID, "Hero_1", "hero_1", hash, 1_793_907_150); err != nil {
		t.Fatal(err)
	}
	expect("0", "with username")

	// Username deleted (admin): the signal comes back.
	if gone, err := playeraccount.Delete(ctx, d, p.userID); err != nil || !gone {
		t.Fatalf("suppression: %v %v", gone, err)
	}
	expect("1", "username deleted")
}
