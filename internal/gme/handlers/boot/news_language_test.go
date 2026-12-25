package boot

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
)

// TestNoticeInThePlayersLanguage (extension X40): Initialize gives the news in the language its
// request announces, UserInfo in the one the server keeps for the player.
func TestNoticeInThePlayersLanguage(t *testing.T) {
	l := useOracle(t)
	base := t.TempDir()
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), base)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	if err := os.MkdirAll(filepath.Join(base, "balance", "news"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "balance", "news", "posts.json"),
		[]byte(`{"posts":[{"id":1,"title":"Winter gate","start":"2026-01-01","title_fr":"Portail hivernal"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	conf := theCache().ServerConfig()
	old := conf.BalanceRoot
	conf.BalanceRoot = "./balance"
	t.Cleanup(func() { conf.BalanceRoot = old })
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-news")
	if res, err := call(t, CreateUser, `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"`+p.gumiID+`","iN7buP1i":"`+p.token+`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")
	const en, fr = "Winter gate", "Portail hivernal"
	check := func(name, h7, want string, f func(string) (handlers.HandleResult, error)) {
		t.Helper()
		res, err := f(`{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `","h7LYasNK":"` + h7 + `","hceYTcAK":"FR"}]}`)
		if err != nil || res.IsError() {
			t.Fatalf("%s in %q: %v %+v", name, h7, err, res)
		}
		no := en
		if want == en {
			no = fr
		}
		if s := res.SuccessJSON; !strings.Contains(s, url.PathEscape(want)) || strings.Contains(s, url.PathEscape(no)) {
			t.Errorf("%s in %q does not give %q", name, h7, want)
		}
	}
	initialize := func(b string) (handlers.HandleResult, error) { return call(t, Initialize, b) }
	userInfo := func(b string) (handlers.HandleResult, error) { return call(t, UserInfo, b) }
	check("Initialize", "en", en, initialize)
	check("UserInfo", "en", en, userInfo)
	check("Initialize", "fr", fr, initialize)
	check("UserInfo", "", fr, userInfo) // the language kept, not one announced again
	check("Initialize", "es", en, initialize)
	check("UserInfo", "", en, userInfo)
}
