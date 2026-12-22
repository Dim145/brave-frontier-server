package overlay

// The gates domain (batch W7): the changes the forms prepare (a row or a record replaced by
// its key, the rest of the file kept), validated as a dry run then written, are taken as they
// are by the real startup: GachaList, the rotation and summonUnits.php take them into account.

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
)

// bootOracle runs the server startup on the layout dir, in the order of cmd/bfserver (cache,
// archives, rotation, forge reports).
func bootOracle(t *testing.T, dir string, f *config.File) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	cache.SetInstance(c)
	opts := archive.Options{BaseDir: dir, Forge: forge.ArchiveHooks(), Log: quiet}
	archive.UnitArchiverInstance().Setup(f.Server(), opts)
	archive.UnitArchiverInstance().ApplyBalanceStats(c.BalanceTunedUnits())
	mctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	archive.MissionArchiverInstance().Setup(mctx, f.Server(), c, opts)
	archive.GachaArchiverInstance().Setup(f.Server(), c, opts)
	summon.LoadSummonRotation(filepath.Join(dir, "archive"))
	forge.FinishMstLoads()
	forge.ReportUnusedMstOverlays()
	forge.ReportUnusedArchiveOverlays()
	// Extension X8: server/raids.json, after the archives (without a file: nothing).
	forge.LoadRaidsAtBoot(gmeraid.OriginSource())
	return c
}

func TestSummonFormsLikeBoot(t *testing.T) {
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	bootOracle(t, dir, f)
	t.Cleanup(func() { summon.LoadSummonRotation(filepath.Join(dir, "archive")) })
	now := cachetest.OracleBoot
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: testDB(t), Log: quiet, Now: func() time.Time { return now }})

	gates, err := s.SummonGates()
	if err != nil {
		t.Fatal(err)
	}
	week := gme.GameWeekAt(now.Unix())
	featured := summon.FeaturedGates(week)
	if len(featured) == 0 {
		t.Skip("no featured gate in the data")
	}
	// 1. A featured gate: name, price, and the weight of its first unit doubled.
	id := featured[0]
	g, ok := gates.Gate(id)
	model, ok2 := gates.Gate(2000)
	if !ok || !ok2 || g.Row == nil || model.Row == nil || len(model.Record.Pool) < 3 {
		t.Skip("expected gates missing")
	}
	row := g.Row.Clone()
	_ = row.Set(ColGachaName, "W7 edited")
	_ = row.Set(ColGachaGems, "3")
	rec := g.Record
	rec.Pool = slices.Clone(rec.Pool)
	rec.Pool[0].Weight *= 2
	// 2. A new gate (template 2000) on a new tile.
	nrow := model.Row.Clone()
	_ = nrow.Set(ColGachaID, "39990")
	_ = nrow.Set(ColGachaName, "Forge W7")
	_ = nrow.Set(ColGachaGems, "4")
	nrec := model.Record
	nrec.ID, nrec.Pool = 39990, slices.Clone(model.Record.Pool[:3])
	tiles, err := s.SummonTable("gacha_category_mst.json")
	if err != nil || len(tiles.Rows) == 0 {
		t.Fatal(err)
	}
	trow := tiles.Rows[0].Clone()
	_ = trow.Set(ColTileID, "300")
	_ = trow.Set(ColTileGates, "39990")
	_ = trow.Set(ColTileOrder, "99")
	// 3. The rotation: two gates outside the current week swapped.
	rot, err := s.SummonRotation()
	if err != nil {
		t.Fatal(err)
	}
	r := rot.Rotation
	r.Pool = slices.Clone(r.Pool)
	var swap []int
	for i, e := range r.Pool {
		if !slices.Contains(featured, e.Gate) && len(swap) < 2 {
			swap = append(swap, i)
		}
	}
	if len(swap) < 2 {
		t.Skip("pool too short")
	}
	r.Pool[swap[0]], r.Pool[swap[1]] = r.Pool[swap[1]], r.Pool[swap[0]]

	ch1, err1 := s.MstChange("gacha_mst.json", MstEdit{Upsert: []Row{row, nrow}}, gates.MstSHA)
	ch2, err2 := s.GachaChange([]GachaRecord{rec, nrec}, nil, gates.SHA)
	ch3, err3 := s.MstChange("gacha_category_mst.json", MstEdit{Upsert: []Row{trow}}, tiles.SHA)
	ch4, err4 := s.RotationChange(r, rot.SHA)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		t.Fatal(err)
	}
	changes := []Change{ch1, ch2, ch3, ch4}
	rep, err := s.Validate(ctx, changes)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocked || rep.Conflict {
		for _, fr := range rep.Files {
			t.Logf("%s: %+v", fr.Spec.Path, fr.After)
		}
		t.Fatal("change blocked")
	}
	var effects []string
	for _, fr := range rep.Files {
		effects = append(effects, inENs(fr.Effects)...)
	}
	all := strings.Join(effects, "\n")
	for _, want := range []string{"name \"", "→ \"W7 edited\"", "Gate 39990 added", "Joining this week's rail: 39990",
		"Week of Monday", "rates "} {
		if !strings.Contains(all, want) {
			t.Errorf("effect %q missing:\n%s", want, all)
		}
	}
	if strings.Count(all, "this week's rail") != 1 {
		t.Errorf("the rail must be mentioned once:\n%s", all)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "portails", changes); err != nil {
		t.Fatal(err)
	}
	// The same forms, prepared before this write: conflict, nothing written.
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "portails", changes); !errors.As(err, new(*ConflictError)) {
		t.Errorf("conflict expected: %v", err)
	}

	// The next startup takes everything.
	c := bootOracle(t, dir, f)
	for _, p := range []string{PathGachaMst, PathGachaCategory, PathGacha, PathRotation} {
		if v := s.VerdictNow(p); v.Status != VerdictOK {
			t.Errorf("%s: dry run %+v", p, v)
		}
		spec, _ := Lookup(p)
		if spec.Kind.ID == KindMst {
			if st, ok := forge.GetMstStatus(spec.Table); !ok || !st.Applied {
				t.Errorf("%s: startup %+v", p, st)
			}
		} else if st, ok := forge.GetArchiveStatus(spec.Archive); !ok || !st.Applied || len(st.Rejected) > 0 {
			t.Errorf("%s: startup %+v", p, st)
		}
	}
	// GachaList: name and price from gacha_mst, record from gacha.json.
	infos := archive.GachaArchiverInstance().PopulateAllPackets()
	found := 0
	for _, info := range infos {
		switch uint32(int32(info.ID)) {
		case id:
			if info.Name != "W7 edited" || uint32(info.Gems) != 3 {
				t.Errorf("GachaList %d: %q %d", id, info.Name, info.Gems)
			}
			found++
		case 39990:
			if info.Name != "Forge W7" || uint32(info.Gems) != 4 {
				t.Errorf("GachaList 39990: %q %d", info.Name, info.Gems)
			}
			found++
		}
	}
	if found != 2 {
		t.Errorf("GachaList: %d gate(s) found out of 2", found)
	}
	cats := slices.Clone(c.GachaListRsp().GachaCategories)
	summon.ApplyWeeklyRail(&cats, now.Unix(), false)
	if !railHas(cats, 300, "39990") {
		t.Errorf("tile 300 missing from the rail: %+v", cats)
	}
	// summonRotation.php and summonUnits.php: the week does not change, the featured gate has
	// its new price and its new chances (weight ÷ total).
	if got := summon.FeaturedGates(week); !slices.Equal(got, featured) {
		t.Errorf("featured %v, want %v", got, featured)
	}
	units := summon.SummonUnitsAt(now.Unix())
	var total uint64
	for _, p := range rec.Pool {
		total += uint64(p.Weight)
	}
	gateOK, unitOK := false, false
	for _, sg := range units.Gates {
		if sg.Gate == id && sg.Gems == 3 && sg.Featured {
			gateOK = true
		}
	}
	for _, u := range units.Units {
		if u.ID != rec.Pool[0].UnitID {
			continue
		}
		for _, share := range u.In {
			var w uint64
			for _, p := range rec.Pool {
				if p.UnitID == u.ID {
					w += uint64(p.Weight)
				}
			}
			if share.Gate == id && abs(share.Percent-100*float64(w)/float64(total)) < 1e-9 {
				unitOK = true
			}
		}
	}
	if !gateOK || !unitOK {
		t.Errorf("summonUnits.php: gate %v, unit %v", gateOK, unitOK)
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func railHas(cats []packets.GachaCategory, tile int32, gate string) bool {
	for _, c := range cats {
		if int32(c.ID) == tile && c.GachaIDList == gate {
			return true
		}
	}
	return false
}

// The changes of a table, without the oracle's data.
func TestSummonMstChange(t *testing.T) {
	f := newFixture(t, nil)
	mst := filepath.Join(filepath.Dir(f.root), "mst")
	write(t, filepath.Join(mst, "gacha_mst.json"), `{"5Y4GJeo3":[{"7Ffmi96v":"1000","4N27mkt1":"Honor","03UGMHxF":"0"},`+
		`{"7Ffmi96v":"2000","4N27mkt1":"Rare","03UGMHxF":"5"}]}`)
	s := f.s
	tab, err := s.SummonTable("gacha_mst.json")
	if err != nil || len(tab.Rows) != 2 || tab.SHA != "" {
		t.Fatalf("%+v %v", tab, err)
	}
	row, _ := tab.Row("2000")
	row = row.Clone()
	num := Row{"n": json.Number("1")}
	if err := num.Set("n", "x"); err == nil {
		t.Error("a number expected")
	}
	if _ = num.Set("n", "7"); num.Text("n") != "7" || num["n"] != json.Number("7") {
		t.Errorf("number: %#v", num)
	}
	_ = row.Set(ColGachaGems, "6")
	_ = row.Set(ColGachaName, "Rare <W7> & co")
	ch, err := s.MstChange("gacha_mst.json", MstEdit{Upsert: []Row{row}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ch.Content), `"03UGMHxF": "6"`) || !strings.Contains(string(ch.Content), `Rare <W7> & co`) {
		t.Errorf("content:\n%s", ch.Content)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	tab, _ = s.SummonTable("gacha_mst.json")
	if r, _ := tab.Row("2000"); r.Text(ColGachaName) != "Rare <W7> & co" || !tab.Overlay["2000"] || tab.SHA == "" {
		t.Errorf("after writing: %+v", tab)
	}
	// Removing a protected row of the image: delete, and validation rejects it.
	ch, _ = s.MstChange("gacha_mst.json", MstEdit{Remove: []string{"1000"}}, tab.SHA)
	if !strings.Contains(string(ch.Content), `"delete": [`) {
		t.Errorf("delete absent:\n%s", ch.Content)
	}
	if rep, _ := s.Validate(ctx, []Change{ch}); !rep.Blocked {
		t.Error("removal of the protected row 1000 accepted")
	}
	// Returning 2000 to the image: the file has nothing left, it is deleted.
	ch, _ = s.MstChange("gacha_mst.json", MstEdit{Revert: []string{"2000"}}, tab.SHA)
	if !ch.Delete {
		t.Errorf("deletion expected: %+v", ch)
	}
	// A file in groups mode cannot be modified through a form.
	write(t, filepath.Join(f.root, PathGachaMst), `{"format":1,"table":"gacha_mst.json","groups":[]}`)
	if _, err := s.MstChange("gacha_mst.json", MstEdit{Upsert: []Row{row}}, ""); !errors.As(err, new(*ErrForm)) {
		t.Errorf("mode groups: %v", err)
	}
	// gacha.json: a record added then reverted; the others kept as they are.
	write(t, filepath.Join(f.root, PathGacha), `{"format":1,"file":"gacha.json","records":[{"id":7,"priority":1,"pool":[],"x":1}]}`)
	ch, err = s.GachaChange([]GachaRecord{{ID: 9, Priority: 2, Pool: []GachaPull{{UnitID: 10, Weight: 5, Name: "A"}}}}, nil, "")
	if err != nil || !strings.Contains(string(ch.Content), `"x": 1`) || !strings.Contains(string(ch.Content), `"unit_id": 10`) {
		t.Fatalf("%s %v", ch.Content, err)
	}
	ch, _ = s.GachaChange(nil, []uint32{7}, "")
	if !ch.Delete {
		t.Errorf("deletion expected: %s", ch.Content)
	}
}

// A gate added to a rotation that has already gone round, or taken out of it, moves no week before
// its own: the players keep the gates of this week.
func TestRotationKeepsTheWeeksBefore(t *testing.T) {
	r := Rotation{FirstWeek: "2026-10-26", SlotTiles: []int32{21, 22, 23}}
	for id := uint32(1); id <= 16; id++ {
		r.Pool = append(r.Pool, RotationGate{Gate: id, Art: "t.png"})
	}
	first, _ := gme.GameWeekOfDate(r.FirstWeek)
	for _, week := range []int64{first, first + 1, first + 8, first + 40} {
		before, ok := RotationWeeks(r, week-1, 12)
		if !ok {
			t.Fatal("the rotation cannot run")
		}
		with := RotationWith(r, RotationGate{Gate: 99}, week)
		after, ok := RotationWeeks(with, week-1, 12)
		if !ok {
			t.Fatalf("week %d: the rotation with one more gate cannot run", week)
		}
		at := slices.IndexFunc(after, func(w summon.OverlayRotationWeek) bool { return slices.Contains(w.Gates, 99) })
		if at < 5 {
			t.Fatalf("week %d: the new gate comes at week %d, want the end of the list", week, at)
		}
		for i := range at {
			if !slices.Equal(before[i].Gates, after[i].Gates) {
				t.Errorf("week %d: %d weeks later, %v instead of %v", week, i, after[i].Gates, before[i].Gates)
			}
		}
		back, _ := RotationWeeks(RotationWithout(with, 99, week), week-1, 12)
		for i := range back {
			if !slices.Equal(before[i].Gates, back[i].Gates) {
				t.Errorf("week %d: taken out again, %v instead of %v", week, back[i].Gates, before[i].Gates)
			}
		}
	}
	if r.Pool[0].Gate != 1 || len(r.Pool) != 16 || r.FirstWeek != "2026-10-26" {
		t.Error("the rotation given was changed")
	}
}
