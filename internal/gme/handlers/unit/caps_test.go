package unit

import (
	"testing"

	"bfserver/internal/packets"
)

// Review 127, finding 3-7 (test ported from l127_c_unit_sell_test.go): UnitSell credited zel
// without the 99,999,999 cap that every other gain applies (ItemSell, automatic selling,
// PresentReceipt, MissionEnd E7). Before: 100,000,499 zel. A balance already above the cap
// does not go down.
func TestUnitSellZelCap(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 10012, Rarity: 3, Cost: 4, MaxLv: 40, Element: 1, SellPrice: 1000},
	})
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	sell := func(zel int64) int64 {
		t.Helper()
		exec(t, d, "UPDATE user_info SET zel = $1 WHERE id = 'u1';", zel)
		id := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
			" exp, total_exp) VALUES ('u1', 10012, 1, 1, 1000, 500, 400, 300, 0, 0) RETURNING user_unit_id;").At(0).String("user_unit_id")
		if res := call(t, UnitSell, `{`+login("u1")+`,"Km35HAXv":[{"edy7fq3L":"`+id+`"}]}`); res.IsError() {
			t.Fatalf("UnitSell: %+v", res)
		}
		return exec(t, d, "SELECT zel FROM user_info WHERE id = 'u1';").At(0).Int64("zel")
	}
	if zel := sell(99999499); zel != 99999999 {
		t.Fatalf("zel = %d after the sale; expected the cap 99 999 999", zel)
	}
	if zel := sell(5000); zel != 6000 {
		t.Fatalf("zel = %d after the sale; expected 6000", zel)
	}
	if zel := sell(120000000); zel != 120000000 {
		t.Fatalf("zel = %d after the sale; a balance above the cap does not go down (120 000 000)", zel)
	}
}
