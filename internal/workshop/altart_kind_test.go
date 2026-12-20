package workshop

import (
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// altKindFixture is altFixture with a "_100" thumbnail for 10017, a "_2" artwork of the game for
// 20011, and alternate frames of the game in the row of 10012.
func altKindFixture(t *testing.T) *fixture {
	t.Helper()
	f := altFixture(t)
	withExt := unitRowFix("10012", "Blaze Vargas", "3", "1", "10011", "0", "0", "100", "0")
	withExt[colExtDetail], withExt[colExtHome] = "-34,146,808,630", "311,-39,174,475"
	writeTable(t, f.dir, "unit_mst.json", "2r9cNSdt",
		unitRowFix("10011", "Fencer Vargas", "2", "1", "10011", "0", "0", "100", "0"), withExt,
		unitRowFix("10017", "Ignis Halcyon Vargas", "8", "1", "10017", "110017", "210017", "160", "110"),
		unitRowFix("20011", "Aqua Selena", "2", "2", "20011", "0", "0", "100", "0"),
		unitRowFix("20000", "Sam Unit", "2", "2", "20011", "0", "0", "100", "0"),
		unitRowFix("910011", "Taken", "2", "1", "10011", "0", "0", "100", "0"))
	img := filepath.Join(f.game, "content", "unit", "img")
	writeFile(t, filepath.Join(img, "unit_ills_thum_10017_100.png"), pngOf(t, 102, 102, 90))
	writeFile(t, filepath.Join(img, "unit_ills_full_20011_2.png"), pngOf(t, 64, 64, 90))
	return f
}

// TestAltArtKind (lot AA5) checks the alternate artwork of a game unit: the new form (the first
// unit that can take one, or the chosen one; the id is the unit's; on, the frames those of the
// unit), the units refused (not in unit_mst, a game alternate artwork in the row or in the files,
// outside the range, taken by another content), the files (four with the "_100" thumbnail,
// generated from the artwork), what it publishes (the game row with the five "Ext" frames in the
// workshop file, no unit listed; the offer named after the unit), the deletion (no row any more,
// the player change), and the rules of a published artwork.
func TestAltArtKind(t *testing.T) {
	f := altKindFixture(t)
	k := altArtKind{}
	form, err := f.s.NewForm(ctx, altArtKindID, "")
	if err != nil || form.Get("id") != "10011" || form.Get("template") != "10011" || form.Get("name") != "Fencer Vargas" || !altIsOn(form) ||
		form.Get("alt_frame_summon") != "128,356,337,263.5,0" || form.Get("alt_offer") != altOff || form.Get("alt_offer_price") != "5000" {
		t.Fatalf("new form: %v %v", form, err)
	}
	form, err = f.s.NewForm(ctx, altArtKindID, "10017")
	if err != nil || form.Get("id") != "10017" || form.Get("name") != "Ignis Halcyon Vargas" {
		t.Fatalf("new form for 10017: %v %v", form, err)
	}

	// The units refused.
	for _, c := range []struct{ unit, want string }{
		{"99999", "template: Unit 99999 is not in the server's unit_mst"},
		{"10012", "template: Unit 10012 already has an alternate artwork of the game (its QHhOLCuk frame)"},
		{"20011", "template: The game already has unit/img/unit_ills_full_20011_2.png"},
		{"910011", "id: The alternate artwork id ranges from 1 to 909999"},
	} {
		in, _ := f.s.NewForm(ctx, altArtKindID, c.unit)
		_, err := f.s.Create(ctx, f.actor, altArtKindID, in)
		if got := fieldErrors(err); !strings.Contains(got, c.want) {
			t.Fatalf("%s: %q, want %q", c.unit, got, c.want)
		}
	}

	d, err := f.s.Create(ctx, f.actor, altArtKindID, form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if _, err := f.s.Create(ctx, f.actor, altArtKindID, form.Clone()); !strings.Contains(fieldErrors(err), "id: The id 10017 is already that of another workshop content") {
		t.Fatalf("a second content for 10017: %v", fieldErrors(err))
	}
	for _, c := range []struct {
		edit map[string]string
		want string
	}{
		{map[string]string{"alt_art": altOff}, "alt_art: This content is an alternate artwork"},
		{map[string]string{"template": "10011"}, "template: The game unit is the content's id (10017)"},
	} {
		in := d.Form.Clone()
		for key, v := range c.edit {
			in[key] = v
		}
		if _, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, in); !strings.Contains(fieldErrors(err), c.want) {
			t.Fatalf("%v: %q, want %q", c.edit, fieldErrors(err), c.want)
		}
	}

	// The files: four, the portrait and the thumbnails generated from the artwork.
	slots := k.Slots(f.s.env(ctx), d.Form)
	if len(slots) != 4 || slots[0].Path != "unit/img/unit_ills_full_10017_2.png" || slots[3].Path != "unit/img/unit_ills_thum_10017_2_100.png" || !slots[3].Generated {
		t.Fatalf("slots: %+v", slots)
	}
	if st := altSlotStates(t, f, d.ID); st["alt-full"] != FileMissing || len(st) != 4 {
		t.Fatalf("the artwork is required: %v", st)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "alt-full", figurePNG(t, 600, 800, 150, 100, 450, 780), "upload"); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if d.Form.Get("alt_frame_sheet") == "-5,-165,1377,1377" || d.Form.Get("alt_square") == "" {
		t.Fatalf("frames and square of the artwork: %v", d.Form)
	}
	for _, slot := range []string{"alt-battle", "alt-thum", "alt-thum100"} {
		if fl, ok := d.File(slot); !ok || fl.Source != SourceGenerated {
			t.Fatalf("%s generated: %+v", slot, fl)
		}
	}
	if st := altSlotStates(t, f, d.ID); st["alt-thum100"] != FileToWrite || st["alt-full"] != FileToWrite {
		t.Fatalf("ready: %v", st)
	}

	// What it publishes: the game row with the alternate frames, without listing the unit; the
	// offer named after the unit.
	sell := d.Form.Clone()
	sell["alt_offer"], sell["alt_offer_price"] = altOn, "10000"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, sell); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	file := workshopFile(t, f)
	u := rowsOf(t, file, "unit_mst.json")
	if file["units"] != nil || len(u) != 1 || u[0][colUnitID] != "10017" || u[0][colUnitName] != "Ignis Halcyon Vargas" ||
		u[0][colExtDetail] != d.Form.Get("alt_frame_sheet") || u[0][colExtSummon] != d.Form.Get("alt_frame_summon") ||
		u[0][colExtHome] != d.Form.Get("alt_frame_squad") || u[0][colFrameDetail] != unitRowFix("10017", "", "8", "1", "", "", "", "", "")[colFrameDetail] {
		t.Fatalf("workshop file: %s / %v", file["units"], u)
	}
	offer := tradeRows(t, f)["998010017"]
	if offer == nil || offer[colTradeName] != "Alternate Art: Ignis Halcyon Vargas" || offer[colTradeReward] != "15:10017:1:0:0" || offer[colTradePrice] != "10000" {
		t.Fatalf("offer: %v", offer)
	}

	// A published artwork: the deletion only, with its player change; frozen portrait.
	published := d.Form.Clone()
	gone := published.Clone()
	AltDelete(gone, false, "zel", "100000")
	if errs := k.CheckChange(nil, gone, published); len(errs) != 0 {
		t.Fatalf("the deletion: %v", errs)
	}
	off := published.Clone()
	off["alt_art"] = altOff
	if got := fieldErrors(&InputError{Errors: k.CheckChange(nil, off, published)}); !strings.Contains(got, "alt_art: The alternate artwork is published") {
		t.Fatalf("turned off without the deletion: %s", got)
	}
	if pc := k.PlayerChange(nil, gone, published); pc == nil || pc.Unit != 10017 || pc.Offer != 998010017 || pc.Price != 10000 || pc.Refund || pc.giftCode() != 3 {
		t.Fatalf("player change: %+v", pc)
	}

	// Deleted: valid, no row and no offer any more, no file requested.
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, gone); err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	env := f.s.env(ctx)
	drafts, _ := f.s.List(ctx)
	changes, err := f.s.changes(env, drafts, map[int64]bool{d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Path == overlay.PathClientUnitsWorkshop {
			t.Fatalf("no workshop file once deleted (never published): %+v", c)
		}
	}
	if rows := tradeRows(t, f); rows != nil {
		t.Fatalf("no offer once deleted (never published): %v", rows)
	}
	if sl := k.Slots(f.s.env(ctx), d.Form); len(sl) != 0 {
		t.Fatalf("slots once deleted: %+v", sl)
	}
}
