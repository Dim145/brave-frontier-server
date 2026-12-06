package boot

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	gmeboot "bfserver/internal/gme/boot"
	shophandlers "bfserver/internal/gme/handlers/shop"
	shopsvc "bfserver/internal/shop"
)

// X15, batch B4: UserInfo (oracle's cache) stays byte-identical, native channel closed or
// open without a native offer; with an open native offer, the same response followed by the
// three bundle blocks.
func TestUserInfoNativeBundlesISO(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	d := newTestDB(t)
	const now = 1_793_907_150
	freezeClock(t, now)
	t.Cleanup(func() { shophandlers.Enable(nil) })
	p := insertGumi(t, d, "g-b4")
	success(t, Initialize, "{"+p.login()+"}")
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`
	if res, err := call(t, CreateUser, create); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")
	body := "{" + p.login() + "}"
	userInfo := func() string {
		t.Helper()
		res, err := call(t, UserInfo, body)
		if err != nil || res.IsError() {
			t.Fatalf("UserInfo: %+v %v", res, err)
		}
		return res.SuccessJSON
	}

	userInfo() // the first pass of the day (calendar, daily gift) writes to the database
	before := userInfo()
	if strings.Contains(before, "7itHlDro") {
		t.Fatal("blocks without shop")
	}
	s := shopsvc.New(shopsvc.Options{DB: d, Now: func() time.Time { return time.Unix(now, 0) }, Log: quiet})
	shophandlers.Enable(s)
	if got := userInfo(); got != before {
		t.Fatalf("channel open without native offer: the response changes (%d → %d bytes)", len(before), len(got))
	}

	admin := admincore.AdminActor(1, "admin", "127.0.0.1")
	c, err := s.SaveCategory(ctx, admin, 0, shopsvc.CategoryInput{TitleEN: "Packs", Image: "bundleshop/banner_EvoMat.png"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCategoryState(ctx, admin, c.ID, shopsvc.CategoryActive); err != nil {
		t.Fatal(err)
	}
	o, err := s.SaveOffer(ctx, admin, 0, 0, shopsvc.OfferInput{CategoryID: c.ID, Channels: shopsvc.ChannelNative,
		TitleEN: "Zel bag", Image: "bundle/chest_thum.png", Rewards: []shopsvc.Line{{Type: "zel", Count: 5000}}, Always: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOfferState(ctx, admin, o.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	with := userInfo()
	prefix := before[:len(before)-1] + `,"7itHlDro":[{"T2bifltU":"` + itoa(c.ID) + `","In7lGGLn":"banner_EvoMat.png"`
	if !strings.HasPrefix(with, prefix) || !strings.Contains(with, `"23L78yG5":"Zel bag"`) || !strings.HasSuffix(with, `"b63Hk2lT":"0"}]}`) {
		t.Errorf("with a native offer:\n…%s", with[max(len(before)-200, 0):])
	}
	// Closed: the previous response.
	shophandlers.Enable(nil)
	if got := userInfo(); got != before {
		t.Errorf("channel closed: the response changes (%d → %d bytes)", len(before), len(got))
	}
}
