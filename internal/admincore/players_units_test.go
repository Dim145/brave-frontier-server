package admincore

// Batch W5: player units (gift, editing, deletion), on the tables and the archive of the
// oracle; skips without data.

import (
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

var oracleArchive sync.Once

// withOracle returns the tables and the unit archive of the oracle, as at startup.
func withOracle(t *testing.T) *cache.ServerCache {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	oracleArchive.Do(func() {
		archive.UnitArchiverInstance().Setup(l.File.Server(), archive.Options{BaseDir: l.File.Dir, Log: quiet})
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
	})
	return l.Cache
}

// pickUnits returns an ordinary unit with BB and no SBB, and an Omni unit with BB and SBB
// that has Omni+ rows, both in the archive, with an EXP pattern and imp caps.
func pickUnits(t *testing.T, c *cache.ServerCache) (plain, omni int64) {
	t.Helper()
	all := archive.UnitArchiverInstance().All()
	pats := c.InitializeResp().ExpPattern
	for _, m := range c.UnitMst() {
		rec, ok := all[uint32(int32(m.ID))]
		if !ok || len(rec.Stats) == 0 || int32(m.MaxLv) < 10 || len(m.ParamMax) < 4 || m.ParamMax[0] <= 0 ||
			!slices.ContainsFunc(pats, func(e packets.UnitExpPatternMst) bool { return int32(e.ID) == int32(m.ExpPatternID) }) {
			continue
		}
		switch {
		case plain == 0 && int32(m.Rarity) <= 5 && rec.BbID != "" && rec.SbbID == "":
			plain = int64(int32(m.ID))
		case omni == 0 && int32(m.Rarity) == 8 && rec.BbID != "" && rec.SbbID != "" &&
			slices.ContainsFunc(c.UnitEvoOmniMst(), func(o packets.UnitEvoOmniMst) bool { return o.Cost == m.Cost && o.OmniLevel == 1 }):
			omni = int64(int32(m.ID))
		}
	}
	if plain == 0 || omni == 0 {
		t.Skipf("units not found in the oracle (plain %d, Omni %d)", plain, omni)
	}
	return plain, omni
}

func give(t *testing.T, s *Service, id string, g UnitGift) int64 {
	t.Helper()
	g.Direct, g.Count = true, 1
	got, err := s.GiveUnit(ctx, admin, id, g)
	if err != nil || len(got.UserUnitIDs) != 1 {
		t.Fatalf("GiveUnit(%+v): %v %+v", g, err, got)
	}
	return got.UserUnitIDs[0]
}

func unit(t *testing.T, s *Service, id string, uid int64) PlayerUnit {
	t.Helper()
	u, err := s.PlayerUnit(ctx, id, uid)
	if err != nil {
		t.Fatalf("PlayerUnit(%d): %v", uid, err)
	}
	return u
}

// refusedEdit checks that the edit is rejected with code, without writing anything, and
// audited.
func refusedEdit(t *testing.T, s *Service, d *db.DB, uid int64, e UnitEdit, code string) {
	t.Helper()
	before := unit(t, s, "P1", uid)
	if _, _, err := s.EditUnit(ctx, admin, "P1", uid, e); AsError(err) == nil || AsError(err).Code != code {
		t.Errorf("EditUnit(%+v): %v, want %s", e, err, code)
	}
	if after := unit(t, s, "P1", uid); !reflect.DeepEqual(after.Uses, before.Uses) || after.Level != before.Level ||
		after.TotalExp != before.TotalExp || after.Base != before.Base || after.Imps != before.Imps ||
		after.BbLvl != before.BbLvl || after.SbbLvl != before.SbbLvl || after.Omni != before.Omni ||
		after.SphereExt != before.SphereExt || after.FeSp != before.FeSp || after.Locked != before.Locked {
		t.Errorf("a refusal wrote: %+v → %+v", before, after)
	}
	if r := lastAudit(t, d, "players.unit.update"); r.Result != audit.ResultRefused {
		t.Errorf("refusal not audited: %+v", r)
	}
}

func TestUnitGiveAndEdit(t *testing.T) {
	s, d := newService(t)
	c := withOracle(t)
	plain, omni := pickUnits(t, c)

	// The Presents box, by default: one unit per present.
	got, err := s.GiveUnit(ctx, admin, "P1", UnitGift{UnitID: plain, Count: 2, Text: "Bienvenue"})
	if err != nil || len(got.PresentIDs) != 2 || len(got.UserUnitIDs) != 0 {
		t.Fatalf("gifts: %v %+v", err, got)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1' AND present_type = 6 AND target_cnt = 1"+
		" AND target_id = $1 AND description = 'Bienvenue';", strconv.FormatInt(plain, 10)).Int64("n"); n != 2 {
		t.Fatalf("gifts in the database: %d", n)
	}
	// Rejected without effect: count, unknown unit, settings outside a direct gift, Elgif of
	// another unit.
	for _, g := range []UnitGift{{UnitID: plain}, {UnitID: plain, Count: MaxUnitGift + 1}, {UnitID: 999999999, Count: 1},
		{UnitID: plain, Count: 1, Type: 2}, {UnitID: plain, Count: 1, ElgifSkill: int64(gme.KElgifDropSkills[0])}} {
		if _, err := s.GiveUnit(ctx, admin, "P1", g); AsError(err) == nil {
			t.Errorf("GiveUnit(%+v) accepted", g)
		}
		if r := lastAudit(t, d, "players.unit.give"); r.Result != audit.ResultRefused {
			t.Errorf("refusal not audited: %+v", r)
		}
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = 'P1';").Int64("n"); n != 0 {
		t.Fatalf("a refusal created %d unit(s)", n)
	}

	// Direct: level 5, type 2; total_exp and stats through the fusion functions.
	lv := int64(5)
	uid := give(t, s, "P1", UnitGift{UnitID: plain, Type: 2, Edit: UnitEdit{Level: &lv}})
	u := unit(t, s, "P1", uid)
	r := UnitRulesFor(&u, 0)
	rec := archive.UnitArchiverInstance().All()[uint32(plain)]
	stats0 := [4]int64{int64(rec.Stats[0].Hp), int64(rec.Stats[0].Atk), int64(rec.Stats[0].Def), int64(rec.Stats[0].Rec)}
	growth := func(i int) int64 { return stats0[i] - r.statAt(i, 1) }
	if uid < 1000 || u.Level != 5 || u.Exp != 0 || u.TotalExp != r.ExpFor(5) || u.Type != 2 || u.BbLvl != 1 || u.SbbLvl != 0 {
		t.Fatalf("unit given: %+v", u)
	}
	for i := range 4 {
		if u.Base[i] != r.statAt(i, 5)+growth(i) {
			t.Errorf("stat %d at level 5: %d, want %d", i, u.Base[i], r.statAt(i, 5)+growth(i))
		}
	}
	if u.Frame2 != int64(gme.KNoSecondSphereSlot) {
		t.Errorf("second frame: %d", u.Frame2)
	}
	if n := one(t, d, "SELECT unit_sum_cnt AS n FROM user_team_archive WHERE user_id = 'P1';").Int64("n"); n != 1 {
		t.Errorf("unit_sum_cnt: %d", n)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = 'P1' AND unit_id = $1;", plain).Int64("n"); n != 1 {
		t.Errorf("unit guide: %d", n)
	}
	if rec := lastAudit(t, d, "players.unit.give"); rec.Result != audit.ResultOK {
		t.Errorf("gift not audited: %+v", rec)
	}

	// Maximum level: total_exp and stats follow, the type growth is kept.
	top := r.MaxLevel
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{Level: &top}); err != nil || after.Level != top ||
		after.TotalExp != r.ExpFor(top) || after.Exp != 0 || after.Base[0] != r.statAt(0, top)+growth(0) {
		t.Fatalf("max level: %v %+v", err, after)
	}
	if rec := lastAudit(t, d, "players.unit.update"); rec.Result != audit.ResultOK || rec.Summary == "" {
		t.Errorf("edit not audited: %+v", rec)
	}
	// Back to level 3 with EXP within the tier; the growth removed on request.
	three, exp := int64(3), r.LevelSpan(3)-1
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{Level: &three, Exp: &exp, ResetGrowth: true}); err != nil ||
		after.TotalExp != r.ExpFor(3)+exp || after.Base[1] != r.statAt(1, 3) {
		t.Fatalf("level 3: %v %+v", err, after)
	}
	zero, over, bad := int64(0), r.LevelSpan(3), top+1
	refusedEdit(t, s, d, uid, UnitEdit{Exp: &over}, "out_of_bounds")
	refusedEdit(t, s, d, uid, UnitEdit{Level: &zero}, "out_of_bounds")
	refusedEdit(t, s, d, uid, UnitEdit{Level: &bad}, "out_of_bounds")

	// BB: from 1 to the last step; no SBB.
	bbOver, bbMax, one1 := r.BbMax+1, r.BbMax, int64(1)
	refusedEdit(t, s, d, uid, UnitEdit{BbLvl: &bbOver}, "out_of_bounds")
	refusedEdit(t, s, d, uid, UnitEdit{BbLvl: &zero}, "out_of_bounds")
	refusedEdit(t, s, d, uid, UnitEdit{SbbLvl: &one1}, "out_of_bounds")
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{BbLvl: &bbMax}); err != nil || after.BbLvl != bbMax {
		t.Fatalf("BB max: %v %+v", err, after)
	}

	// Imps: up to ParamMax; Omni+ rejected outside an Omni unit.
	capHp, overHp := r.ImpCaps[0], r.ImpCaps[0]+1
	refusedEdit(t, s, d, uid, UnitEdit{Imps: [4]*int64{&overHp}}, "out_of_bounds")
	refusedEdit(t, s, d, uid, UnitEdit{Omni: &one1}, "not_omni")
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{Imps: [4]*int64{&capHp}}); err != nil || after.Imps[0] != capHp {
		t.Fatalf("imps at the cap: %v %+v", err, after)
	}

	// Second slot: opened (frame 0), then closed; rejected if it holds a sphere.
	yes, no := true, false
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{SphereExt: &yes}); err != nil || !after.SphereExt || after.Frame2 != 0 {
		t.Fatalf("second slot: %v %+v", err, after)
	}
	exec(t, d, "UPDATE user_units SET eqip_item_id2 = 1 WHERE user_unit_id = $1;", uid)
	refusedEdit(t, s, d, uid, UnitEdit{SphereExt: &no}, "sphere_equipped")
	exec(t, d, "UPDATE user_units SET eqip_item_id2 = 0 WHERE user_unit_id = $1;", uid)
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{SphereExt: &no, Locked: &yes}); err != nil || after.SphereExt ||
		after.Frame2 != int64(gme.KNoSecondSphereSlot) || !after.Locked {
		t.Fatalf("closed slot, lock: %v %+v", err, after)
	}

	// Elgif skill: 0 or a row of ExtraPassiveSkillMst.
	skill, unknown := int64(gme.KElgifDropSkills[0]), int64(2147480000)
	if gme.IsExtraPassiveSkill(int32(skill)) {
		if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{ElgifSkill: &skill}); err != nil || after.ElgifSkill != skill {
			t.Fatalf("Elgif skill: %v %+v", err, after)
		}
	}
	refusedEdit(t, s, d, uid, UnitEdit{ElgifSkill: &unknown}, "out_of_bounds")

	// SP: fe_sp + fe_used_sp ≤ fe_max_sp.
	exec(t, d, "UPDATE user_units SET fe_used_sp = 30, fe_max_sp = 100, fe_sp = 10 WHERE user_unit_id = $1;", uid)
	seventy, seventyOne := int64(70), int64(71)
	refusedEdit(t, s, d, uid, UnitEdit{FeSp: &seventyOne}, "out_of_bounds")
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{FeSp: &seventy}); err != nil || after.FeSp != 70 {
		t.Fatalf("SP: %v %+v", err, after)
	}

	// Omni unit: SBB at 0 while the BB is not at maximum; Omni+ raises the caps.
	ouid := give(t, s, "P1", UnitGift{UnitID: omni})
	o := unit(t, s, "P1", ouid)
	or0 := UnitRulesFor(&o, 0)
	bbLow := or0.BbMax - 1
	refusedEdit(t, s, d, ouid, UnitEdit{BbLvl: &bbLow, SbbLvl: &one1}, "out_of_bounds")
	sbbMax, obb := or0.SbbMax, or0.BbMax
	if _, after, err := s.EditUnit(ctx, admin, "P1", ouid, UnitEdit{BbLvl: &obb, SbbLvl: &sbbMax, Omni: &one1}); err != nil ||
		after.SbbLvl != sbbMax || after.Omni != 1 {
		t.Fatalf("Omni: %v %+v", err, after)
	}
	or1 := UnitRulesFor(&o, 1)
	bonus := ginventory.OmniImpBonus(int32(or0.Cost), 1)
	if or1.ImpCaps[0] != or0.ImpCaps[0]+int64(bonus[0]) {
		t.Errorf("imp cap Omni+1: %d, want %d + %d", or1.ImpCaps[0], or0.ImpCaps[0], bonus[0])
	}
	// Omni+ goes back down: the imps above the new cap follow it.
	impTop := or1.ImpCaps[0]
	if _, _, err := s.EditUnit(ctx, admin, "P1", ouid, UnitEdit{Imps: [4]*int64{&impTop}}); err != nil {
		t.Fatal(err)
	}
	if _, after, err := s.EditUnit(ctx, admin, "P1", ouid, UnitEdit{Omni: &zero}); err != nil || after.Imps[0] != or0.ImpCaps[0] {
		t.Fatalf("Omni+ lowered: %v %+v", err, after)
	}
	// Nothing to edit, unknown unit: rejected.
	if _, _, err := s.EditUnit(ctx, admin, "P1", ouid, UnitEdit{}); AsError(err) == nil {
		t.Error("empty edit accepted")
	}
	if _, _, err := s.EditUnit(ctx, admin, "P1", 99999, UnitEdit{Locked: &yes}); AsError(err) != ErrNoUnit {
		t.Errorf("unknown unit: %v", err)
	}
}

func TestUnitDelete(t *testing.T) {
	s, d := newService(t)
	c := withOracle(t)
	plain, _ := pickUnits(t, c)
	sphere := int64(0)
	for _, it := range c.ItemMst() {
		if int32(it.ItemType) == 3 {
			sphere = int64(int32(it.ID))
			break
		}
	}
	if sphere == 0 {
		t.Skip("no sphere in the oracle")
	}
	a, b, cc := give(t, s, "P1", UnitGift{UnitID: plain}), give(t, s, "P1", UnitGift{UnitID: plain}), give(t, s, "P1", UnitGift{UnitID: plain})
	free := give(t, s, "P1", UnitGift{UnitID: plain})
	only := give(t, s, "P2", UnitGift{UnitID: plain})
	exec(t, d, "UPDATE user_info SET active_deck = 0 WHERE id = 'P1';")
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ('P1', $1, 1, 0, 0, 2), ('P1', $2, 1, 0, 1, 1), ('P1', $2, 1, 3, 0, 2);", a, b)
	exec(t, d, "INSERT INTO user_unit_dbb (user_id, user_unit_id, bonded_user_unit_id, dbb_id) VALUES ('P1', $1, $2, 'x'), ('P1', $2, $1, 'x');", a, b)
	exec(t, d, "INSERT INTO user_trial_decks (user_id, deck_num, disp_order, member_type, user_unit_id) VALUES ('P1', 0, 1, 1, $1);", cc)
	exec(t, d, "UPDATE user_units SET favorite_flg = 1, eqip_item_id = $1 WHERE user_unit_id = $2;", sphere, cc)
	exec(t, d, "UPDATE gumi_live_users SET token_hash = 'jeton' WHERE id = 'GUMI-A1';")

	refused := func(id string, uid int64, o UnitDelete, code string) {
		t.Helper()
		if _, err := s.DeleteUnit(ctx, admin, id, uid, o); AsError(err) == nil || AsError(err).Code != code {
			t.Errorf("DeleteUnit(%s, %d, %+v): %v, want %s", id, uid, o, err, code)
		}
		if one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_unit_id = $1;", uid).Int64("n") != 1 {
			t.Errorf("a refusal deleted unit %d", uid)
		}
		if r := lastAudit(t, d, "players.unit.delete"); r.Result != audit.ResultRefused {
			t.Errorf("refusal not audited: %+v", r)
		}
	}
	refused("P2", only, UnitDelete{FromSquads: true}, "last_unit")
	refused("P1", a, UnitDelete{FromSquads: true}, "unit_leader") // leader of the active squad: the friends' helper
	refused("P1", b, UnitDelete{FromSquads: true}, "unit_leader") // leader of squad 4
	exec(t, d, "DELETE FROM user_decks WHERE user_id = 'P1' AND deck_num = 3;")
	refused("P1", b, UnitDelete{}, "unit_in_squad")
	refused("P1", cc, UnitDelete{FromSquads: true}, "confirm_required")

	out, err := s.DeleteUnit(ctx, admin, "P1", b, UnitDelete{FromSquads: true, Reason: "test run"})
	if err != nil || out.Squads != 1 || out.Dbb != 2 || out.SessionEnded {
		t.Fatalf("deletion of b: %v %+v", err, out)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_decks WHERE user_id = 'P1' AND user_unit_id = $1;", b).Int64("n"); n != 0 {
		t.Errorf("squad: %d row(s) left", n)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_unit_dbb WHERE user_id = 'P1';").Int64("n"); n != 0 {
		t.Errorf("DBB links left: %d", n)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_decks WHERE user_id = 'P1' AND user_unit_id = $1 AND member_type = 0;", a).Int64("n"); n != 1 {
		t.Errorf("the leader moved: %d", n)
	}

	out, err = s.DeleteUnit(ctx, admin, "P1", cc, UnitDelete{FromSquads: true, Confirm: strconv.FormatInt(cc, 10), EndSession: true})
	if err != nil || out.Spheres != 1 || out.Squads != 1 || !out.SessionEnded {
		t.Fatalf("deletion of cc: %v %+v", err, out)
	}
	if n := one(t, d, "SELECT COALESCE(SUM(item_num), 0) AS n FROM user_items WHERE user_id = 'P1' AND item_id = $1;", sphere).Int64("n"); n != 1 {
		t.Errorf("sphere given back: %d", n)
	}
	if !one(t, d, "SELECT token_hash FROM gumi_live_users WHERE id = 'GUMI-A1';").IsNull("token_hash") {
		t.Error("session not ended")
	}
	if r := lastAudit(t, d, "players.unit.delete"); r.Result != audit.ResultOK {
		t.Errorf("deletion not audited: %+v", r)
	}
	// Remaining: a (leader) and free for P1, the only unit of P2.
	for id, want := range map[string]int64{"P1": 2, "P2": 1} {
		if n := one(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1;", id).Int64("n"); n != want {
			t.Errorf("%s: %d unit(s), want %d", id, n, want)
		}
	}
	list, err := s.PlayerUnitList(ctx, "P1")
	if err != nil || len(list) != 2 || !list[0].Helper() || list[1].UserUnitID != free || list[1].InSquad() {
		t.Fatalf("list: %v %+v", err, list)
	}
}
