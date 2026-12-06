package overlay

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// definesImage is a reduced image define_mst (the six prices and two caps).
const definesImage = `{"ouXxIY63":"4000","5pjoGBC4":"3200","C8KkHGa7":"1","I73XkAQi":"1","CA01vo2Q":"1","sy9G24Su":"1","3Ep5akHJ":"1","OjAiNSoh":"5"}`

// TestShopPrices checks the prices of the native expansions (shop, batch B2): reading the
// image, overriding only the changed keys, a real write validated then reloaded (and read as
// the cache will read it at startup), revert to the image, foreign keys kept, rejections.
func TestShopPrices(t *testing.T) {
	f := newFixture(t, nil)
	write(t, filepath.Join(filepath.Dir(f.root), "mst", "defines_mst.json"), definesImage)
	s := f.s
	st, err := s.ShopPrices()
	if err != nil || len(st.Prices) != 6 || st.SHA != "" || st.Overridden || !st.Problem.IsZero() {
		t.Fatalf("image: %+v %v", st, err)
	}
	for i, key := range []string{"I73XkAQi", "CA01vo2Q", "3Ep5akHJ", "C8KkHGa7", "sy9G24Su", "OjAiNSoh"} {
		if p := st.Prices[i]; p.Key != key || p.Value != p.Base || p.Label.IsZero() || p.Hint.IsZero() || p.Name == "" || p.Max < p.Min {
			t.Errorf("price %d: %+v", i, p)
		}
	}
	if st.Prices[0].Base != 1 || st.Prices[5].Base != 5 || st.Prices[0].Min != 1 || st.Prices[3].Min != 0 || st.Prices[5].Max != 99 {
		t.Errorf("image values or bounds: %+v", st.Prices)
	}

	// Unit+ at 5 and 10 tickets per gem; Item+ unchanged does not go into the override.
	ch, err := s.ShopPricesChange(map[string]int64{"I73XkAQi": 5, "OjAiNSoh": 10, "CA01vo2Q": 1}, st.SHA)
	text := string(ch.Content)
	if err != nil || ch.Delete || ch.Path != PathDefinesMst || !strings.Contains(text, `"I73XkAQi": "5"`) ||
		!strings.Contains(text, `"OjAiNSoh": "10"`) || strings.Contains(text, "CA01vo2Q") || !strings.Contains(text, `"table": "defines_mst.json"`) {
		t.Fatalf("change: %s %v", text, err)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK {
		t.Fatalf("validation: %+v %v", rep, err)
	}
	results, _, err := s.Write(ctx, f.actor, OriginAdmin, "shop: prices of the native expansions", []Change{ch})
	if err != nil || len(results) != 1 {
		t.Fatalf("write: %+v %v", results, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.write' AND summary LIKE 'shop%';"); n != 1 {
		t.Errorf("audit of the write: %d row(s)", n)
	}
	// What the cache will read at the next startup (the forge merge, then the typed read).
	over, ok := f.read(PathDefinesMst)
	if !ok {
		t.Fatal("override missing after the write")
	}
	status, merged := forge.ValidateMstOverlay("defines_mst.json", []byte(definesImage), nil, []byte(over), nil)
	dm, err := util.DecodeJSON[packets.DefineMst, *packets.DefineMst]([]byte(merged))
	if err != nil || !status.Applied || status.Mode != "object" || int32(dm.UnitBoxExtCount) != 5 || int32(dm.ColosseumShopTicket) != 10 ||
		int32(dm.ItemBoxExtCount) != 1 || int32(dm.MaxUnitCount) != 4000 {
		t.Fatalf("merged table: %+v %q %+v %v", status, merged, dm, err)
	}
	st, err = s.ShopPrices()
	if err != nil || !st.Overridden || st.SHA == "" || st.Prices[0].Value != 5 || st.Prices[0].Base != 1 || st.Prices[5].Value != 10 || st.Prices[1].Value != 1 {
		t.Fatalf("after writing: %+v %v", st, err)
	}

	// Everything back to the image: the override is deleted.
	base := map[string]int64{}
	for _, p := range st.Prices {
		base[p.Key] = p.Base
	}
	ch, err = s.ShopPricesChange(base, st.SHA)
	if err != nil || !ch.Delete {
		t.Fatalf("back to the image: %+v %v", ch, err)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "shop: image prices", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.read(PathDefinesMst); ok {
		t.Error("the override should have gone")
	}
	if st, _ = s.ShopPrices(); st.Overridden || st.SHA != "" || st.Prices[0].Value != 1 {
		t.Errorf("after the revert: %+v", st)
	}

	// Another key already overridden (outside the six) stays, even when the six return to the
	// image.
	write(t, filepath.Join(f.root, PathDefinesMst), `{"format": 1, "table": "defines_mst.json", "object": {"ouXxIY63": "5000", "I73XkAQi": "7"}}`)
	st, _ = s.ShopPrices()
	if !st.Overridden || st.Prices[0].Value != 7 {
		t.Fatalf("hand-written override: %+v", st)
	}
	ch, err = s.ShopPricesChange(base, st.SHA)
	if err != nil || ch.Delete || !strings.Contains(string(ch.Content), `"ouXxIY63": "5000"`) || strings.Contains(string(ch.Content), "I73XkAQi") {
		t.Errorf("foreign key: %s %v", ch.Content, err)
	}
	// A key of the six absent from values does not change.
	ch, _ = s.ShopPricesChange(map[string]int64{"OjAiNSoh": 20}, st.SHA)
	if !strings.Contains(string(ch.Content), `"I73XkAQi": "7"`) || !strings.Contains(string(ch.Content), `"OjAiNSoh": "20"`) {
		t.Errorf("key not given: %s", ch.Content)
	}

	// Rejection: key outside the six, bounds; 0 allowed for energy.
	for _, bad := range []map[string]int64{{"ouXxIY63": 4000}, {"I73XkAQi": 0}, {"3Ep5akHJ": 0}, {"OjAiNSoh": 100}, {"OjAiNSoh": 0}, {"C8KkHGa7": -1}, {"CA01vo2Q": 10000}} {
		if _, err := s.ShopPricesChange(bad, st.SHA); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := s.ShopPricesChange(map[string]int64{"C8KkHGa7": 0, "sy9G24Su": 0}, st.SHA); err != nil {
		t.Errorf("free refill refused: %v", err)
	}

	// An unreadable override: the values of the image, the problem stated; no change.
	write(t, filepath.Join(f.root, PathDefinesMst), `{"format": 1, "table": "defines_mst.json", "records": 3}`)
	if st, err = s.ShopPrices(); err != nil || st.Problem.IsZero() || st.Prices[0].Value != 1 || st.SHA == "" {
		t.Errorf("unreadable override: %+v %v", st, err)
	}
	if _, err := s.ShopPricesChange(map[string]int64{"I73XkAQi": 2}, st.SHA); !errors.As(err, new(*ErrForm)) {
		t.Errorf("unreadable override, change: %v", err)
	}
}
