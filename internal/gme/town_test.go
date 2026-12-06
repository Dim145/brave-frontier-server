package gme

import (
	"strings"
	"testing"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func TestTownBaseLevelsAndProvision(t *testing.T) {
	useOracle(t)
	// Facilities 1 and 2 from level 1, 3 to 6 only at level 0.
	for id, want := range map[int32]int32{1: 1, 2: 1, 3: 0, 6: 0, 99999: 1} {
		if got := Town.FacilityBaseLevel(id); got != want {
			t.Errorf("FacilityBaseLevel(%d) = %d, expected %d", id, got, want)
		}
	}
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	for range 2 { // idempotent
		if err := ProvisionTown(ctx, d, id); err != nil {
			t.Fatal(err)
		}
	}
	ini := theCache().InitializeResp()
	facilities := 0
	for _, f := range ini.TownFacility {
		if f.ID < 1000 {
			facilities++
		}
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_town_facilities WHERE user_id = 'U1';").At(0).Int32("n"); int(n) != facilities {
		t.Errorf("%d facilities, expected %d", n, facilities)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_town_locations WHERE user_id = 'U1';").At(0).Int32("n"); int(n) != len(ini.TownLocation) {
		t.Errorf("%d locations, expected %d", n, len(ini.TownLocation))
	}

	// A level missing from the master is repaired to the base level.
	exec(t, d, "UPDATE user_town_facilities SET lv = 77 WHERE user_id = 'U1' AND facility_id = 3;")
	logs := captureLogs(t)
	state, err := Town.FacilityState(ctx, d, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range state {
		if f.FacilityID == 3 && f.Lv != 0 {
			t.Errorf("facility 3 at level %d", f.Lv)
		}
	}
	if lv := exec(t, d, "SELECT lv FROM user_town_facilities WHERE facility_id = 3;").At(0).Int32("lv"); lv != 0 {
		t.Errorf("repair not saved: %d", lv)
	}
	if msgs := logs.Messages(); len(msgs) != 1 || msgs[0] != "Town: facility 3 stored at lv 77 which has no TownFacilityLvMst row; repairing to lv 0" {
		t.Errorf("log = %q", msgs)
	}
}

func TestTownLocationStateAndTaps(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	if err := ProvisionTown(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	const now = 1_800_000_000
	freezeClock(t, now)

	// Nothing is cleared: only the tiles without a required mission roll a period.
	util.SeedRandomEngine(99)
	var info []packets.UserTownLocationInfo
	var detail []packets.UserTownLocationDetail
	if err := Town.LocationState(ctx, d, id, util.SortedSet[int32]{}, &info, &detail); err != nil {
		t.Fatal(err)
	}
	locations := theCache().InitializeResp().TownLocation
	if len(info) != len(locations) || len(detail) != len(locations) {
		t.Fatalf("%d/%d rows for %d locations", len(info), len(detail), len(locations))
	}
	open := map[int32]bool{}
	for _, l := range locations {
		open[int32(l.ID)] = l.NeedMissionID == 0
	}
	var rolled *packets.UserTownLocationDetail
	for i := range detail {
		row := &detail[i]
		entries := 0
		if row.DropItemInfo != "" {
			entries = len(strings.Split(row.DropItemInfo, ","))
		}
		if entries != int(row.TapCnt) {
			t.Errorf("location %d: %d taps for %d entries", row.LocationID, row.TapCnt, entries)
		}
		if !open[int32(row.LocationID)] && row.TapCnt != 0 {
			t.Errorf("locked location %d drawn", row.LocationID)
		}
		if open[int32(row.LocationID)] && row.TapCnt > 0 {
			if row.StartDate != packets.Datetime(now*1000) {
				t.Errorf("location %d: start %d", row.LocationID, row.StartDate)
			}
			rolled = row
		}
	}
	if rolled == nil {
		t.Fatal("no open tile was drawn")
	}

	// The taps replay the entries [count - tap_cnt, …): we take 2 of them.
	entries := strings.Split(rolled.DropItemInfo, ",")
	var wantZel, wantKarma int64
	items := map[int32]int32{}
	for _, e := range entries[:2] {
		parts := strings.Split(e, ":")
		item, zel, karma := townToInt(parts[0], 0), townToInt(parts[1], 0), townToInt(parts[2], 0)
		if item > 0 {
			items[item]++
		}
		wantZel += int64(zel)
		wantKarma += int64(karma)
	}
	taps, err := Town.ApplyTaps(ctx, d, id, itoa(int32(rolled.LocationID))+":2,abc,0:5")
	if err != nil || taps != 2 {
		t.Fatalf("ApplyTaps = %d, %v", taps, err)
	}
	r := exec(t, d, "SELECT zel, karma FROM user_info WHERE id = 'U1';").At(0)
	if r.Int64("zel") != wantZel || r.Int64("karma") != wantKarma {
		t.Errorf("zel %d karma %d, expected %d %d", r.Int64("zel"), r.Int64("karma"), wantZel, wantKarma)
	}
	for item, n := range items {
		if got := exec(t, d, "SELECT item_num FROM user_items WHERE item_id = $1;", item).At(0).Int32("item_num"); got != n {
			t.Errorf("item %d: %d, expected %d", item, got, n)
		}
	}
	left := exec(t, d, "SELECT tap_cnt FROM user_town_locations WHERE location_id = $1;", int32(rolled.LocationID)).At(0).Int32("tap_cnt")
	if left != int32(rolled.TapCnt)-2 {
		t.Errorf("remaining taps %d", left)
	}

	// A new read within the period removes nothing.
	info, detail = nil, nil
	if err := Town.LocationState(ctx, d, id, util.SortedSet[int32]{}, &info, &detail); err != nil {
		t.Fatal(err)
	}
	for _, row := range detail {
		if row.LocationID == rolled.LocationID && (row.TapCnt != packets.I32Str(left) || row.DropItemInfo != rolled.DropItemInfo) {
			t.Errorf("the period was removed: %+v", row)
		}
	}
	if taps, _ := Town.ApplyTaps(ctx, d, id, ""); taps != 0 {
		t.Error("empty readout")
	}
}

func TestTownPermittedRecipesEmpty(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	id := insertUser(t, d, "U1", "G1", 1)
	recipes, err := Town.PermittedRecipes(ctx, d, id, util.SortedSet[int32]{})
	if err != nil || recipes == nil || len(recipes) != 0 {
		t.Errorf("without a facility: %+v, %v", recipes, err)
	}
	if !Town.IsUnlocked(0, &util.SortedSet[int32]{}) || Town.IsUnlocked(5, &util.SortedSet[int32]{}) {
		t.Error("IsUnlocked")
	}
}
