package workshop

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// altTradeRow returns a row of achievement_trade_mst (the columns of the game's).
func altTradeRow(id, name, price, reward string) map[string]string {
	return map[string]string{"Mdgsh04u": id, "hQ1SJZU9": name, "qp37xTDh": "", "3EWLm0sA": price, "np4K1xtq": "", "HSRhkf70": "",
		"sqL73JYw": "0", "a0d2suLZ": "999", "qBAb07rh": reward, "9Hau45Jj": "1", "S8rdp9zk": "1", "qA7M9EjP": "2020-01-01 00:00:00",
		"SzV0Nps7": "2037-12-31 23:59:59"}
}

// altFixture is unitFixture plus the Merit Shop table (a sphere offer, then the game's first
// alternate-artwork offer, whose shape the workshop's offers take).
func altFixture(t *testing.T) *fixture {
	t.Helper()
	f := unitFixture(t)
	writeTable(t, f.dir, "achievement_trade_mst.json", "82CcMZhp", altTradeRow("819", "Sphere", "300", "4:30000:1:0:0"),
		altTradeRow("99700001", "Alternate Art: Shion", "5000", "15:61097:1:0:0"))
	return f
}

// tradeRows returns the rows of server/mst/achievement_trade_mst.json as the pending contents
// would publish it (nil: the file does not change).
func tradeRows(t *testing.T, f *fixture) map[string]map[string]string {
	t.Helper()
	env := f.s.env(ctx)
	drafts, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending := map[int64]bool{}
	for _, d := range drafts {
		pending[d.ID] = d.Pending()
	}
	changes, err := f.s.changes(env, drafts, pending)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Path != "server/mst/"+tradeTable {
			continue
		}
		var doc struct {
			Rows []map[string]string `json:"rows"`
		}
		if err := json.Unmarshal(c.Content, &doc); err != nil {
			t.Fatal(err)
		}
		out := map[string]map[string]string{}
		for _, r := range doc.Rows {
			out[r[colTradeID]] = r
		}
		return out
	}
	return nil
}

// altSlotStates returns the state of the alternate slots of content id.
func altSlotStates(t *testing.T, f *fixture, id int64) map[string]string {
	t.Helper()
	d, err := f.s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, st := range j.Files {
		if strings.HasPrefix(st.Slot.Name, "alt-") {
			out[st.Slot.Name] = st.State
		}
	}
	return out
}

// TestUnitAltArt (lot AA4) checks the alternate artwork of a workshop unit: off by default (the
// template's frames are not inherited, the row has no "Ext" column the table lacks), turned on
// (frames taken from the unit's ordinary ones, three files requested), its artwork uploaded
// (frames recomputed by the batch 109 rule, square proposed, portrait and thumbnail generated with
// the element frame), the rejections, the Merit Shop offer (id "998" + unit, shape of the game's
// first alternate-artwork offer, removed with the artwork), what a publication would change, and
// the rules of a published artwork (turned off only by the deletion, portrait and square frozen),
// with the deletion's player change.
func TestUnitAltArt(t *testing.T) {
	f := altFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil || form.Get("alt_art") != altOff || form.Get("alt_offer") != altOff || form.Get("alt_portrait") != SourceGenerated {
		t.Fatalf("new unit: %v %v", form, err)
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if sl := (unitKind{}).Slots(f.s.env(ctx), d.Form); len(sl) != 8 {
		t.Fatalf("slots without an alternate artwork: %d", len(sl))
	}
	if u := rowsOf(t, workshopFile(t, f), "unit_mst.json"); len(u) != 1 || u[0][colExtDetail] != "" {
		t.Fatalf("unit row without an alternate artwork: %v", u)
	}
	if rows := tradeRows(t, f); rows != nil {
		t.Fatalf("no offer, no change of the Merit Shop: %v", rows)
	}

	// Turned on: the frames take the unit's, the three files are requested.
	on := d.Form.Clone()
	on["alt_art"] = altOn
	d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, on)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if d.Form.Get("alt_frame_sheet") != d.Form.Get("frame_sheet") || d.Form.Get("alt_frame_summon") != "128,356,337,263.5,0" {
		t.Fatalf("frames taken from the unit's: %v", d.Form)
	}
	slots := (unitKind{}).Slots(f.s.env(ctx), d.Form)
	if len(slots) != 11 || slots[8].Path != "unit/img/unit_ills_full_910031_2.png" || slots[8].Generated || !slots[9].Generated ||
		slots[10].Path != "unit/img/unit_ills_thum_910031_2.png" || slots[10].Group.IsZero() {
		t.Fatalf("alternate slots: %+v", slots[8:])
	}
	if st := altSlotStates(t, f, d.ID); st["alt-full"] != FileMissing || st["alt-battle"] != FileMissing {
		t.Fatalf("the alternate artwork is required: %v", st)
	}

	// The artwork uploaded: frames recomputed, square proposed, portrait and thumbnail generated.
	art := figurePNG(t, 600, 800, 150, 100, 450, 780)
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "alt-full", art, "upload"); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if d.Form.Get("alt_frame_sheet") == d.Form.Get("frame_sheet") || d.Form.Get("alt_square") == "" ||
		!strings.HasSuffix(d.Form.Get("alt_frame_confirm"), ",0") {
		t.Fatalf("frames and square of the alternate artwork: %v", d.Form)
	}
	battle, okB := d.File("alt-battle")
	thumb, okT := d.File("alt-thum")
	if !okB || !okT || battle.Source != SourceGenerated || battle.Width != PortraitSide || thumb.Width != ThumbSide {
		t.Fatalf("generated portrait and thumbnail: %+v %+v", battle, thumb)
	}
	if st := altSlotStates(t, f, d.ID); st["alt-full"] != FileToWrite || st["alt-battle"] != FileToWrite || st["alt-thum"] != FileToWrite {
		t.Fatalf("ready: %v", st)
	}

	// The rejections.
	for _, c := range []struct {
		edit map[string]string
		want string
	}{
		{map[string]string{"alt_frame_sheet": "1,2,3"}, "alt_frame_sheet: Unit sheet (alternate): x,y,width,height (integers)"},
		{map[string]string{"alt_frame_summon": "1,2,0,4,0"}, "alt_frame_summon: Summon (alternate): x,y,width,height,flag"},
		{map[string]string{"alt_square": "1,2"}, "alt_square: Square of the alternate portrait and thumbnail"},
		{map[string]string{"alt_offer": "1"}, "alt_offer_price: Price (Merit points): required for an offer"},
		{map[string]string{"alt_offer": "1", "alt_offer_price": "0"}, "alt_offer_price: Price (Merit points): an integer from 1 to 999999"},
		{map[string]string{"alt_offer": "1", "alt_offer_price": "5000", "alt_offer_from": "2026-13-01 00:00:00"}, "alt_offer_from: A date and time"},
		{map[string]string{"alt_offer": "1", "alt_offer_price": "5000", "alt_offer_from": "2027-01-01 00:00:00", "alt_offer_until": "2026-01-01 00:00:00"},
			"alt_offer_until: On sale until: after the start"},
		{map[string]string{"alt_art": "0", "alt_offer": "1", "alt_offer_price": "5000"}, "alt_offer: Merit Shop: only an alternate artwork is sold"},
		{map[string]string{"alt_art": "0", "alt_withdraw": "delete", "alt_gift_type": "pizza"}, "alt_gift_type: Gift: gems, zel or karma"},
		{map[string]string{"alt_art": "0", "alt_withdraw": "delete", "alt_gift_type": "gems", "alt_gift_count": "10000"}, "alt_gift_count: Gift amount: an integer from 1 to 9999"},
	} {
		in := d.Form.Clone()
		for k, v := range c.edit {
			in[k] = v
		}
		_, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, in)
		if got := fieldErrors(err); !strings.Contains(got, c.want) {
			t.Fatalf("%v: %q, want %q", c.edit, got, c.want)
		}
	}

	// The offer, and what the publication would write (merged into the override, whose rows
	// stay: here an offer of the AA3 layer).
	kept, _ := json.Marshal(map[string]any{"format": 1, "table": tradeTable, "key": []string{colTradeID},
		"rows": []map[string]string{altTradeRow("99700026", "Alternate Art: Michele", "5000", "15:10256:1:0:0")}})
	writeFile(t, filepath.Join(f.root, "server", "mst", tradeTable), kept)
	sell := d.Form.Clone()
	sell["alt_offer"], sell["alt_offer_price"], sell["alt_offer_until"] = altOn, "10000", "2027-01-31 23:59:59"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, sell); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	u := rowsOf(t, workshopFile(t, f), "unit_mst.json")
	if len(u) != 1 || u[0][colExtDetail] != d.Form.Get("alt_frame_sheet") || u[0][colExtHome] != d.Form.Get("alt_frame_squad") ||
		u[0][colExtSummon] != d.Form.Get("alt_frame_summon") || u[0][colExtConfirm] != d.Form.Get("alt_frame_confirm") || u[0][colExtCutin] != d.Form.Get("alt_frame_cutin") {
		t.Fatalf("unit row with the alternate frames: %v", u)
	}
	rows := tradeRows(t, f)
	offer := rows["998910031"]
	if len(rows) != 2 || offer == nil || offer[colTradeName] != "Alternate Art: Fencer Vargas" || offer[colTradePrice] != "10000" ||
		offer[colTradeReward] != "15:910031:1:0:0" || offer[colTradeFrom] != "2020-01-01 00:00:00" || offer[colTradeUntil] != "2027-01-31 23:59:59" ||
		offer["a0d2suLZ"] != "999" || len(offer) != 13 || rows["99700026"] == nil {
		t.Fatalf("offer: %v", rows)
	}

	// "Unpublish" closes the offer; "Delete" turns the artwork off with its choices.
	closed := d.Form.Clone()
	AltUnpublish(closed, time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC))
	if closed.Get("alt_offer_until") != "2026-12-19 10:30:00" || !altIsOn(closed) {
		t.Fatalf("unpublish: %v", closed)
	}
	gone := d.Form.Clone()
	AltDelete(gone, true, "gems", "50")
	if altIsOn(gone) || gone.Get("alt_withdraw") != altWithdrawDelete || gone.Get("alt_refund") != altOn || gone.Get("alt_gift_count") != "50" {
		t.Fatalf("delete: %v", gone)
	}

	// A published artwork: turned off only by the deletion; its portrait, thumbnail and square
	// frozen; the deletion's player change (offer, published price, refund, gift).
	published := d.Form.Clone()
	off := published.Clone()
	off["alt_art"] = altOff
	if errs := (unitKind{}).CheckChange(nil, off, published); !strings.Contains(fieldErrors(&InputError{Errors: errs}), "alt_art: The alternate artwork is published") {
		t.Fatalf("turned off without the deletion: %v", errs)
	}
	if errs := (unitKind{}).CheckChange(nil, gone, published); len(errs) != 0 {
		t.Fatalf("the deletion: %v", errs)
	}
	moved := published.Clone()
	moved["alt_square"], moved["alt_thumbnail"] = "1,1,50", SourceSent
	if got := fieldErrors(&InputError{Errors: (unitKind{}).CheckChange(nil, moved, published)}); !strings.Contains(got, "alt_square:") ||
		!strings.Contains(got, "alt_thumbnail:") {
		t.Fatalf("frozen portrait and square: %s", got)
	}
	pc := (unitKind{}).PlayerChange(nil, gone, published)
	if pc == nil || pc.Unit != 910031 || pc.Offer != 998910031 || pc.Price != 10000 || !pc.Refund || pc.giftCode() != 8 || pc.GiftCount != 50 {
		t.Fatalf("player change: %+v", pc)
	}
	if (unitKind{}).PlayerChange(nil, published, published) != nil || (unitKind{}).PlayerChange(nil, off, Form{"alt_art": altOff}) != nil {
		t.Fatal("no player change without a deletion")
	}

	// Turned off before any publication: the offer row goes (it was never published: nothing to
	// remove from the file) and the row's Ext columns stay absent.
	plain := d.Form.Clone()
	plain["alt_art"], plain["alt_offer"] = altOff, altOff
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, plain); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if rows := tradeRows(t, f); rows != nil {
		t.Fatalf("offer removed (never published, nothing changes): %v", rows)
	}
	if sl := (unitKind{}).Slots(f.s.env(ctx), d.Form); len(sl) != 8 {
		t.Fatalf("slots once off: %d", len(sl))
	}
}
