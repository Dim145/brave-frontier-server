package workshop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/content"
	"bfserver/internal/forge"
)

// TestUnitAltArtLikeBoot (lot AA4): on the oracle's data, a workshop unit (a variant of 10017)
// with an alternate artwork sold in the Merit Shop: its template's files copied, its artwork
// uploaded (portrait and thumbnail generated), validated, published. Then a real startup: the
// cache's unit_mst and the client's F_UNIT_MST carry its alternate frames, the offer is in the
// server's Merit table and published to the client (X37), its three "_2" files are served. Then
// the artwork deleted with a refund and a gift: the plan names the holder and the buyer, the
// publication takes the artwork back, turns the unit to its ordinary artwork, refunds the price
// in Merit points, deletes the purchase, sends the gift; the offer leaves the override and the
// row's alternate frames are emptied. Skips without the data.
func TestUnitAltArtLikeBoot(t *testing.T) {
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

	form, err := s.NewForm(ctx, "unit", "10017")
	if err != nil || form.Get("id") != "910011" || form.Get("alt_art") != altOff {
		t.Fatalf("new unit: %v %v", form, err)
	}
	form["name"], form["alt_art"] = "Atelier Vargas", altOn
	form["alt_offer"], form["alt_offer_price"] = altOn, "10000"
	d, err := s.Create(ctx, o.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if n, err := s.CopyModelFiles(ctx, o.actor, d.ID); err != nil || n != 6 {
		t.Fatalf("copy of the template files: %d %v", n, err)
	}
	if _, err := s.Deposit(ctx, o.actor, d.ID, "alt-full", figurePNG(t, 640, 800, 120, 80, 520, 790), "upload"); err != nil {
		t.Fatal(err)
	}
	if d, err = s.Get(ctx, d.ID); err != nil || d.Verdict != VerdictReady {
		t.Fatalf("judged: %s %s (%v)", d.Verdict, d.VerdictText, err)
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 11 || len(plan.Players) != 0 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup: alternate frames in both unit tables, the offer sold and shown.
	c := startup()
	published, _ := s.Get(ctx, d.ID)
	var row bool
	for _, u := range c.UnitMst() {
		if int32(u.ID) == 910011 {
			row = u.ExtDetailImgPos == published.Form.Get("alt_frame_sheet") && u.ExtSummonImgPos == published.Form.Get("alt_frame_summon")
		}
	}
	if !row {
		t.Fatal("unit 910011 without its alternate frames in the cache's unit_mst")
	}
	if r := clientRow(t, "F_UNIT_MST", "7nL1WTUb", "pn16CNah", "910011"); r == nil || r[colExtDetail] != published.Form.Get("alt_frame_sheet") ||
		r[colExtCutin] != published.Form.Get("alt_frame_cutin") {
		t.Fatalf("F_UNIT_MST: %v", r)
	}
	var offer bool
	for _, tr := range c.AchievementTradeMst() {
		offer = offer || (int32(tr.ID) == 998910011 && tr.Name == "Alternate Art: Atelier Vargas")
	}
	if st := forge.GetClientTradesStatus(); !offer || !st.Applied || !slices.Contains(st.Offers, "998910011") {
		t.Fatalf("offer: in the server table %v, X37 %+v", offer, st)
	}
	roots, _ := ContentRoots([]string{o.gameRoot}, o.balance)
	cs, err := content.New(roots, quiet)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"unit/img/unit_ills_full_910011_2.png", "unit/img/unit_ills_battle_910011_2.png", "unit/img/unit_ills_thum_910011_2.png"} {
		rec := httptest.NewRecorder()
		cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/content/"+p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}

	// A player who bought it (and shows it on a unit), another who was given it.
	gd := s.cfg.DB
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := gd.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, p := range []string{"b1", "g1"} {
		exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, karma, gems, achieve_point)"+
			" VALUES ($1, $2, '', 'x', 1, 1, 0, 0, 500);", p, "g-"+p)
		exec("INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES ($1, 910011);", p)
	}
	exec("INSERT INTO user_achievement_trades (user_id, trade_id, count) VALUES ('b1', '998910011', 1);")
	exec("INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec, unit_img_type)" +
		" VALUES ('b1', 910011, 1, 1, 1, 1, 1, 2);")

	// Deleted, refunded, with 50 gems on top.
	gone := published.Form.Clone()
	AltDelete(gone, true, "gems", "50")
	if _, err := s.Save(ctx, o.actor, d.ID, published.Revision, gone); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	plan, err = s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.Players) != 1 {
		t.Fatalf("plan of the deletion: %+v %v", plan, err)
	}
	if n := plan.Players[0]; n.Holders != 2 || n.Buyers != 1 || n.Points != 10000 || !n.Change.Refund || n.Change.GiftCount != 50 {
		t.Fatalf("player note: %+v", n)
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
	if n := count("SELECT COUNT(*) AS n FROM user_units WHERE unit_img_type <> 0;"); n != 0 {
		t.Fatalf("units still showing it: %d", n)
	}
	if n := count("SELECT achieve_point AS n FROM user_info WHERE id = 'b1';"); n != 10500 {
		t.Fatalf("buyer's Merit points: %d", n)
	}
	if n := count("SELECT achieve_point AS n FROM user_info WHERE id = 'g1';"); n != 500 {
		t.Fatalf("given player's Merit points: %d", n)
	}
	if n := count("SELECT COUNT(*) AS n FROM user_achievement_trades;"); n != 0 {
		t.Fatalf("purchase left: %d", n)
	}
	if n := count("SELECT COUNT(*) AS n FROM user_presents WHERE present_type = 8 AND target_cnt = 50;"); n != 2 {
		t.Fatalf("gifts: %d", n)
	}

	// The next startup: no offer, no alternate frames.
	c = startup()
	for _, tr := range c.AchievementTradeMst() {
		if int32(tr.ID) == 998910011 {
			t.Fatal("the offer is still sold")
		}
	}
	for _, u := range c.UnitMst() {
		if int32(u.ID) == 910011 && u.ExtDetailImgPos != "" {
			t.Fatalf("alternate frames left: %q", u.ExtDetailImgPos)
		}
	}
}
