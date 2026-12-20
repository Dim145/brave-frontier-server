package workshop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/content"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// TestAltArtKindLikeBoot (lot AA5): on the oracle's data, an alternate artwork for game unit
// 720237 (an Omni with a "_100" thumbnail and no alternate artwork), sold in the Merit Shop: its
// artwork uploaded (portrait and both thumbnails generated), validated, published. Then a real
// startup: the cache's unit_mst and the client's F_UNIT_MST carry its alternate frames (X38: the
// client's own row, its other columns kept), the offer is sold and published to the client (X37),
// its four "_2" files are served. Then deleted without a refund: the holder loses it, the next
// startup gives the unit back its game row on both sides. Skips without the data.
func TestAltArtKindLikeBoot(t *testing.T) {
	const unit = "720237"
	o := newOracleWorkshop(t, nil)
	s := o.s
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		cache.SetInstance(prev)
		archive.UnitArchiverInstance().Setup(o.cf.Server(), archive.Options{BaseDir: o.dir, Log: quiet})
	})
	forge.SetClientArchiveRoot(filepath.Join(o.dir, "archive"))
	startup := func() *cache.ServerCache {
		t.Helper()
		forge.ResetClientUnitsForTest()
		c := cache.New()
		if err := c.Setup(o.cf.Server(), cache.Options{BaseDir: o.dir, Log: quiet, Forge: forge.CacheHooks(),
			Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
			t.Fatal(err)
		}
		forge.FinishMstLoads()
		return c
	}
	if tb := forge.ClientUnitTables(); len(tb) != 0 {
		t.Fatalf("nothing published before: %+v", tb)
	}
	game := (altArtKind{}).gameRow(s.env(ctx), unit)
	if game == nil || game.Text(colExtDetail) != "" {
		t.Fatalf("game row: %v", game)
	}

	form, err := s.NewForm(ctx, altArtKindID, unit)
	if err != nil || form.Get("id") != unit || form.Get("name") != "Undefeated Apex Utheria" || !altIsOn(form) {
		t.Fatalf("new form: %v %v", form, err)
	}
	form["alt_offer"], form["alt_offer_price"] = altOn, "10000"
	d, err := s.Create(ctx, o.actor, altArtKindID, form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if _, err := s.Deposit(ctx, o.actor, d.ID, "alt-full", figurePNG(t, 1450, 1024, 400, 60, 1050, 1010), "upload"); err != nil {
		t.Fatal(err)
	}
	if d, err = s.Get(ctx, d.ID); err != nil || d.Verdict != VerdictReady {
		t.Fatalf("judged: %s %s (%v)", d.Verdict, d.VerdictText, err)
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 4 || len(plan.Players) != 0 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if len(plan.Tables) != 1 || plan.Tables[0].ID != "F_UNIT_MST" || !plan.Tables[0].NewlyPublished || plan.Tables[0].Reverted {
		t.Fatalf("tables of the publication: %+v", plan.Tables)
	}
	base := plan.Tables[0].Before // the client's own version
	for _, f := range plan.Report.Files {
		if f.Spec.Path == overlay.PathClientUnitsWorkshop && (f.After.Refused() || !strings.Contains(f.After.Summary.String(), "(0 more row(s)), 1 game unit given an alternate artwork")) {
			t.Fatalf("the overlay's verdict of the workshop file: %s", f.After.Summary.String())
		}
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup: alternate frames in both unit tables, the offer sold and shown.
	c := startup()
	published, _ := s.Get(ctx, d.ID)
	var row bool
	for _, u := range c.UnitMst() {
		if int32(u.ID) == 720237 {
			row = u.ExtDetailImgPos == published.Form.Get("alt_frame_sheet") && u.ExtSkillCutinImgPos == published.Form.Get("alt_frame_cutin")
		}
	}
	if !row {
		t.Fatal("unit 720237 without its alternate frames in the cache's unit_mst")
	}
	after := clientRow(t, "F_UNIT_MST", "7nL1WTUb", "pn16CNah", unit)
	if after == nil || after[colExtDetail] != published.Form.Get("alt_frame_sheet") || after[colExtSummon] != published.Form.Get("alt_frame_summon") {
		t.Fatalf("F_UNIT_MST: %v", after)
	}
	for _, col := range []string{colUnitName, colUnitRarity, colUnitElement, colFrameDetail, colFrameSummon, colFrameHome} {
		if after[col] != game.Text(col) {
			t.Fatalf("F_UNIT_MST: %s is %q, the game's %q", col, after[col], game.Text(col))
		}
	}
	if st := forge.GetClientUnitsStatus(); !st.Applied || !slices.Contains(st.AltFrames, unit) || len(st.Units) != 0 {
		t.Fatalf("X9 status: %+v", st)
	}
	var offer bool
	for _, tr := range c.AchievementTradeMst() {
		offer = offer || (int32(tr.ID) == 998720237 && tr.Name == "Alternate Art: Undefeated Apex Utheria")
	}
	if st := forge.GetClientTradesStatus(); !offer || !st.Applied || !slices.Contains(st.Offers, "998720237") {
		t.Fatalf("offer: in the server table %v, X37 %+v", offer, st)
	}
	roots, _ := ContentRoots([]string{o.gameRoot}, o.balance)
	cs, err := content.New(roots, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"unit_ills_full_720237_2.png", "unit_ills_battle_720237_2.png", "unit_ills_thum_720237_2.png", "unit_ills_thum_720237_2_100.png"} {
		rec := httptest.NewRecorder()
		cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/content/unit/img/"+p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}

	// A holder; deleted without a refund.
	gd := s.cfg.DB
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := gd.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, karma, gems, achieve_point)" +
		" VALUES ('b1', 'g-b1', '', 'x', 1, 1, 0, 0, 500);")
	exec("INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ('b1', 720237);")
	exec("INSERT INTO user_achievement_trades (user_id, trade_id, count) VALUES ('b1', '998720237', 1);")
	gone := published.Form.Clone()
	AltDelete(gone, false, "", "")
	if _, err := s.Save(ctx, o.actor, d.ID, published.Revision, gone); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	plan, err = s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.Players) != 1 || plan.Players[0].Holders != 1 || plan.Players[0].Points != 0 {
		t.Fatalf("plan of the deletion: %+v %v", plan, err)
	}
	// F_UNIT_MST goes back to the client's own table: each player downloads it again.
	if len(plan.Tables) != 1 || plan.Tables[0].ID != "F_UNIT_MST" || !plan.Tables[0].Reverted ||
		plan.Tables[0].After != base || plan.Tables[0].Before == plan.Tables[0].After || plan.Tables[0].Bytes < 1e6 {
		t.Fatalf("tables of the deletion: %+v", plan.Tables)
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}
	count := func(sql string) int64 {
		t.Helper()
		res, err := gd.Exec(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		return res.At(0).Int64("n")
	}
	if n := count("SELECT COUNT(*) AS n FROM user_unit_alt_art;"); n != 0 {
		t.Fatalf("unlocks left: %d", n)
	}
	if n := count("SELECT achieve_point AS n FROM user_info WHERE id = 'b1';"); n != 500 {
		t.Fatalf("Merit points without a refund: %d", n)
	}

	// The next startup: the game's rows again, no offer.
	c = startup()
	for _, u := range c.UnitMst() {
		if int32(u.ID) == 720237 && u.ExtDetailImgPos != "" {
			t.Fatalf("alternate frames left on the server: %q", u.ExtDetailImgPos)
		}
	}
	if r := clientRow(t, "F_UNIT_MST", "7nL1WTUb", "pn16CNah", unit); r != nil {
		t.Fatalf("F_UNIT_MST still republished: %v", r)
	}
	for _, tr := range c.AchievementTradeMst() {
		if int32(tr.ID) == 998720237 {
			t.Fatal("the offer is still sold")
		}
	}
}
