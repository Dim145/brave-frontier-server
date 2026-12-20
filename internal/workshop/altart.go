package workshop

// Alternate artworks made in the workshop (a private study § 6, lots AA4 and
// AA5; docs/web/workshop.md § "Alternate artwork"). An alternate artwork is three images and five
// frames: unit_ills_full_<id>_2.png, unit_ills_battle_<id>_2.png and unit_ills_thum_<id>_2.png
// (plus unit_ills_thum_<id>_2_100.png for a unit that has a "_100" thumbnail), placed by the five
// "Ext" columns of its unit_mst row; the battle sprites do not change. A player unlocks it (a row
// of user_unit_alt_art: the Merit Shop's reward type 15, the X2 achievement, the admin), then
// switches each unit of the species to it in the game.
//
// The workshop unit (AA4) has it as an optional part of its form; the "alternate artwork" kind
// (AA5) adds one to a game unit that has none. Both share this file: the fields, the files (the
// portrait and the thumbnail taken from the artwork by a square, like batch UN2), the frames
// (computed from the artwork by the batch 109 rule, from the unit's own frames), the Merit Shop
// offer (server/mst/achievement_trade_mst.json, published to the client by X37), and the
// deletion, which takes the artwork from its holders at publication (refund and gift optional).

import (
	"strconv"
	"strings"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// The five alternate frames of unit_mst (internal/packets: ExtHomeImgPos, ExtDetailImgPos,
// ExtConfirmImgPos, ExtSummonImgPos, ExtSkillCutinImgPos), each the counterpart of an ordinary
// frame, with its format.
const (
	colExtHome    = "jyj6bl9P"
	colExtDetail  = "QHhOLCuk"
	colExtConfirm = "S0BjxW1F"
	colExtSummon  = "psOjpTAv"
	colExtCutin   = "9y1vaEJk"
)

// The Merit Shop table (achievement_trade_mst) and the columns an offer sets.
const (
	tradeTable     = "achievement_trade_mst.json"
	colTradeID     = "Mdgsh04u"
	colTradeName   = "hQ1SJZU9"
	colTradePrice  = "3EWLm0sA"
	colTradeReward = "qBAb07rh"
	colTradeFrom   = "qA7M9EjP"
	colTradeUntil  = "SzV0Nps7"
	tradeTimeFmt   = "2006-01-02 15:04:05"
)

// altOfferBase gives the id of a workshop offer: "998" followed by the unit id on six digits
// (998010017 for unit 10017). Neither the server's table nor the client's one (32,500 offers,
// the highest 99700025; the AA3 overlay stops at 99700059) has an offer from 100,000,000 on
// (checked on 2026-12-19); an id stays an int32.
const altOfferBase = 998000000

// altPriceMax is the highest price of an offer (Merit points are capped at 999,999).
const altPriceMax = 999999

// Values of the fields.
const (
	altOn             = "1"
	altOff            = "0"
	altWithdrawDelete = "delete"
)

// altFrameFields holds the alternate frames: their field, their column, the ordinary frame they
// derive from (its format and its flag), their label.
var altFrameFields = []struct {
	field, col, base string
	label            i18n.Msg
}{
	{"alt_frame_sheet", colExtDetail, colFrameDetail, tr.N("Unit sheet (alternate)")},
	{"alt_frame_cutin", colExtCutin, colFrameCut, tr.N("Brave Burst cut-in (alternate)")},
	{"alt_frame_summon", colExtSummon, colFrameSummon, tr.N("Summon (alternate)")},
	{"alt_frame_confirm", colExtConfirm, colFrameConfirm, tr.N("Confirmation (alternate)")},
	{"alt_frame_squad", colExtHome, colFrameHome, tr.N("Squad crop (alternate)")},
}

// altHidden holds the fields of the deletion, set by the page's "Withdraw" dialog (or by the MCP
// tool), kept from one save to the next until the artwork is on again.
var altHidden = []string{"alt_withdraw", "alt_refund", "alt_gift_type", "alt_gift_count"}

// altGiftKinds holds the gifts of a deletion (present_type, maximum per gift, like the admin's
// gifts: internal/admincore GiftKinds).
var altGiftKinds = []struct {
	name  string
	label i18n.Msg
	code  int32
	max   int64
}{
	{"gems", tr.N("Gems"), 8, 9999},
	{"zel", tr.N("Zel"), 3, 99999999},
	{"karma", tr.N("Karma"), 11, 99999999},
}

// AltGiftOptions returns the gifts a deletion may give (name, label), for the page.
func AltGiftOptions() []Option {
	out := make([]Option, 0, len(altGiftKinds))
	for _, g := range altGiftKinds {
		out = append(out, Option{g.name, g.label})
	}
	return out
}

// altSectionID is the section of the alternate artwork in the form.
const altSectionID = "altart"

// altFields returns the fields of the alternate artwork (section altSectionID); toggle: the
// "alternate artwork: none / one" choice (the unit; the AA5 kind has it too, for the deletion).
func altFields(toggleHint i18n.Msg) []Field {
	sources := []Option{{SourceGenerated, tr.N("Generated from the alternate artwork")}, {SourceSent, tr.N("Sent or copied")}}
	fields := []Field{
		{Name: "alt_art", Label: tr.N("Alternate artwork"), Type: FieldChoice, Max: 1, Required: true, Section: altSectionID,
			Options: []Option{{altOff, tr.N("None")}, {altOn, tr.N("An alternate artwork")}}, Hint: toggleHint},
	}
	for _, fr := range altFrameFields {
		fields = append(fields, Field{Name: fr.field, Label: fr.label, Type: FieldText, Max: 60, Section: altSectionID,
			Hint: tr.M("%s; computed from the alternate artwork when it is uploaded, editable.", frameFormat(fr.base))})
	}
	return append(fields,
		Field{Name: "alt_portrait", Label: tr.N("Alternate battle portrait"), Type: FieldChoice, Max: 10, Section: altSectionID, Options: sources},
		Field{Name: "alt_thumbnail", Label: tr.N("Alternate thumbnail"), Type: FieldChoice, Max: 10, Section: altSectionID, Options: sources},
		Field{Name: "alt_square", Label: tr.N("Square of the alternate portrait and thumbnail"), Type: FieldText, Max: 40, Section: altSectionID,
			Hint: tr.N("x,y,side in pixels of the alternate artwork (integers); empty: the rule's proposal, on the face.")},
		Field{Name: "alt_offer", Label: tr.N("Merit Shop"), Type: FieldChoice, Max: 1, Section: altSectionID,
			Options: []Option{{altOff, tr.N("Not sold")}, {altOn, tr.N("Sold in the Merit Shop (\"Other\" tab)")}},
			Hint:    tr.N("An offer of server/mst/achievement_trade_mst.json, named \"Alternate Art: <name>\", published to the client by X37; its id: \"998\" followed by the unit's on six digits.")},
		Field{Name: "alt_offer_price", Label: tr.N("Price (Merit points)"), Type: FieldInt, Max: 6, Section: altSectionID,
			Hint: tr.N("From 1 to 999999. The game sells a 7★ form or an Omni rated below 55 for 5000, an Omni rated 55 or more for 10000.")},
		Field{Name: "alt_offer_from", Label: tr.N("On sale from"), Type: FieldText, Max: 19, Section: altSectionID,
			Hint: tr.N("YYYY-MM-DD HH:MM:SS, the server's time; empty: like the game's offers (2020-01-01 00:00:00).")},
		Field{Name: "alt_offer_until", Label: tr.N("On sale until"), Type: FieldText, Max: 19, Section: altSectionID,
			Hint: tr.N("YYYY-MM-DD HH:MM:SS; empty: like the game's offers (2037-12-31 23:59:59). \"Unpublish\" sets it to now.")},
		Field{Name: "alt_withdraw", Label: tr.N("Deletion"), Type: FieldChoice, Max: 10, Hidden: true, Section: altSectionID,
			Options: []Option{{altWithdrawDelete, tr.N("Delete it from the players")}}},
		Field{Name: "alt_refund", Label: tr.N("Refund"), Type: FieldChoice, Max: 1, Hidden: true, Section: altSectionID,
			Options: []Option{{altOff, tr.N("No")}, {altOn, tr.N("Yes")}}},
		Field{Name: "alt_gift_type", Label: tr.N("Gift"), Type: FieldChoice, Max: 10, Hidden: true, Section: altSectionID, Options: AltGiftOptions()},
		Field{Name: "alt_gift_count", Label: tr.N("Gift amount"), Type: FieldInt, Max: 8, Hidden: true, Section: altSectionID},
	)
}

// altSection returns the section of the alternate artwork.
func altSection(hint i18n.Msg) Section {
	return Section{ID: altSectionID, Title: tr.N("Alternate artwork (optional)"), Hint: hint, Collapsed: true, OpenWhen: "alt_art=" + altOn}
}

// altIsOn reports whether form f has an alternate artwork.
func altIsOn(f Form) bool { return f != nil && f.Get("alt_art") == altOn }

// altOfferOn reports whether form f sells its alternate artwork.
func altOfferOn(f Form) bool { return altIsOn(f) && f.Get("alt_offer") == altOn }

// AltOfferID returns the id of the Merit Shop offer of unit unit's alternate artwork.
func AltOfferID(unit int64) int64 { return altOfferBase + unit }

// altPrepare completes the alternate fields of f (prev: the saved form, nil for a new content):
// the hidden fields of the deletion stay those of the draft (the page does not send them), and
// go as soon as the artwork is on; the choices take their default; an empty alternate frame
// takes the unit's ordinary one (base: column -> value), until the alternate artwork's upload
// computes it (the files of the artwork are requested only once it is on).
func altPrepare(f, prev Form, defaultOn bool, base map[string]string) {
	if f.Get("alt_art") == "" {
		f["alt_art"] = altOff
		if prev != nil && prev.Get("alt_art") != "" {
			f["alt_art"] = prev.Get("alt_art")
		} else if defaultOn {
			f["alt_art"] = altOn
		}
	}
	for _, name := range altHidden {
		if f.Get(name) == "" && prev != nil {
			f[name] = prev.Get(name)
		}
	}
	if altIsOn(f) {
		for _, name := range altHidden {
			f[name] = ""
		}
		for _, fr := range altFrameFields {
			if strings.TrimSpace(f.Get(fr.field)) == "" {
				f[fr.field] = base[fr.base]
			}
		}
	}
	for _, name := range []string{"alt_portrait", "alt_thumbnail"} {
		if f.Get(name) == "" {
			f[name] = SourceGenerated
			if prev != nil && prev.Get(name) != "" {
				f[name] = prev.Get(name)
			}
		}
	}
	if f.Get("alt_offer") == "" {
		f["alt_offer"] = altOff
	}
}

// AltUnpublish closes the offer of form f now (the page's "Unpublish": the players keep the
// artwork, the Merit Shop no longer sells it).
func AltUnpublish(f Form, now time.Time) {
	f["alt_offer_until"] = now.Format(tradeTimeFmt)
}

// AltDelete turns the alternate artwork of form f off, with the deletion's choices: refund,
// gift (type among AltGiftOptions, amount).
func AltDelete(f Form, refund bool, giftType, giftCount string) {
	f["alt_art"], f["alt_withdraw"] = altOff, altWithdrawDelete
	f["alt_refund"] = altOff
	if refund {
		f["alt_refund"] = altOn
	}
	f["alt_gift_type"], f["alt_gift_count"] = strings.TrimSpace(giftType), strings.TrimSpace(giftCount)
	if f["alt_gift_type"] == "" {
		f["alt_gift_count"] = ""
	}
}

// altCheck returns the errors of the alternate fields of f.
func altCheck(f Form) []FieldError {
	var errs []FieldError
	if f.Get("alt_offer") == altOn && !altIsOn(f) && f.Get("alt_withdraw") == "" {
		errs = append(errs, FieldError{"alt_offer", tr.N("Merit Shop: only an alternate artwork is sold (choose \"An alternate artwork\").")})
	}
	if altIsOn(f) {
		for _, fr := range altFrameFields {
			v := f.Get(fr.field)
			switch {
			case strings.TrimSpace(v) == "":
				errs = append(errs, FieldError{fr.field, tr.M("%s: required (upload the alternate artwork: its frames are computed).", fr.label)})
			case forge.ImageFrameProblem(fr.base, v) != "":
				errs = append(errs, FieldError{fr.field, tr.M("%s: %s, separated by commas; positive width and height.", fr.label, frameFormat(fr.base))})
			}
		}
		if v := f.Get("alt_square"); v != "" {
			if _, ok := ParseSquare(v); !ok {
				errs = append(errs, FieldError{"alt_square", tr.M("Square of the alternate portrait and thumbnail: x, y and side in pixels of the alternate artwork, integers (the side from 1 to %d).", maxCropSide)})
			}
		}
	}
	if altOfferOn(f) {
		if fe := boundedInt(f, "alt_offer_price", tr.N("Price (Merit points)"), 1, altPriceMax); fe != nil {
			errs = append(errs, *fe)
		} else if f.Get("alt_offer_price") == "" {
			errs = append(errs, FieldError{"alt_offer_price", tr.N("Price (Merit points): required for an offer.")})
		}
		var from, until time.Time
		for _, x := range []struct {
			field string
			at    *time.Time
		}{{"alt_offer_from", &from}, {"alt_offer_until", &until}} {
			v := f.Get(x.field)
			if v == "" {
				continue
			}
			t, err := time.Parse(tradeTimeFmt, v)
			if err != nil {
				errs = append(errs, FieldError{x.field, tr.N("A date and time written YYYY-MM-DD HH:MM:SS (2026-12-24 00:00:00).")})
				continue
			}
			*x.at = t
		}
		if !from.IsZero() && !until.IsZero() && !until.After(from) {
			errs = append(errs, FieldError{"alt_offer_until", tr.N("On sale until: after the start of the sale.")})
		}
	}
	if f.Get("alt_withdraw") == altWithdrawDelete {
		if r := f.Get("alt_refund"); r != "" && r != altOn && r != altOff {
			errs = append(errs, FieldError{"alt_refund", tr.N("Refund: 0 or 1.")})
		}
		if g := f.Get("alt_gift_type"); g != "" {
			kind, ok := altGiftKind(g)
			switch {
			case !ok:
				errs = append(errs, FieldError{"alt_gift_type", tr.M("Gift: gems, zel or karma, not %q.", g)})
			default:
				if fe := boundedInt(f, "alt_gift_count", tr.N("Gift amount"), 1, kind.max); fe != nil {
					errs = append(errs, *fe)
				} else if f.Get("alt_gift_count") == "" {
					errs = append(errs, FieldError{"alt_gift_count", tr.N("Gift amount: required with a gift.")})
				}
			}
		}
	}
	return errs
}

// altGiftKind returns the gift named name.
func altGiftKind(name string) (struct {
	name  string
	label i18n.Msg
	code  int32
	max   int64
}, bool) {
	for _, g := range altGiftKinds {
		if g.name == name {
			return g, true
		}
	}
	return altGiftKinds[0], false
}

// altCheckChange returns the errors of the change of a published alternate artwork: turned off
// only through the deletion (it takes the artwork from its holders), its published portrait,
// thumbnail and square never replaced (the phone has kept them).
func altCheckChange(f, published Form) []FieldError {
	if !altIsOn(published) {
		return nil
	}
	var errs []FieldError
	if !altIsOn(f) && f.Get("alt_withdraw") != altWithdrawDelete {
		errs = append(errs, FieldError{"alt_art", tr.N("The alternate artwork is published: players may hold it. Withdraw it with \"Withdraw the alternate artwork\": delete it from the players (refund and gift optional), or unpublish it (its offer closes, the players keep it).")})
	}
	if !altIsOn(f) {
		return errs
	}
	if illusSource(f, "alt_portrait") != illusSource(published, "alt_portrait") {
		errs = append(errs, FieldError{"alt_portrait", tr.N("The alternate battle portrait is published: it is never replaced (the phone has kept it); \"generated\" or \"sent\" no longer changes.")})
	}
	if illusSource(f, "alt_thumbnail") != illusSource(published, "alt_thumbnail") {
		errs = append(errs, FieldError{"alt_thumbnail", tr.N("The alternate thumbnail is published: it is never replaced (the phone has kept it); \"generated\" or \"sent\" no longer changes.")})
	}
	generated := illusSource(published, "alt_portrait") == SourceGenerated || illusSource(published, "alt_thumbnail") == SourceGenerated
	if generated && published.Get("alt_square") != "" && f.Get("alt_square") != published.Get("alt_square") {
		errs = append(errs, FieldError{"alt_square", tr.M("The alternate portrait and thumbnail taken from this square are published: they are never replaced; the square no longer changes (%s).",
			published.Get("alt_square"))})
	}
	return errs
}

// Groups and slots of the alternate artwork.
var unitGroupAlt = tr.N("Alternate artwork")

// altSlots returns the files of the alternate artwork of unit id (none when f has none): the
// artwork, the battle portrait and the thumbnail, plus the "_100" thumbnail when with100.
func altSlots(id string, f Form, with100 bool) []Slot {
	if !altIsOn(f) {
		return nil
	}
	img := func(name, prefix string, label i18n.Msg, generated bool) Slot {
		return Slot{Name: name, Label: label, Path: "unit/img/" + prefix + id + "_2.png", Type: SlotPNG, Required: true, Group: unitGroupAlt, Generated: generated}
	}
	out := []Slot{
		img("alt-full", "unit_ills_full_", tr.N("Alternate artwork"), false),
		img("alt-battle", "unit_ills_battle_", tr.N("Alternate battle portrait"), f.Get("alt_portrait") == SourceGenerated),
		img("alt-thum", "unit_ills_thum_", tr.N("Alternate thumbnail"), f.Get("alt_thumbnail") == SourceGenerated),
	}
	if with100 {
		out = append(out, Slot{Name: "alt-thum100", Label: tr.N("Alternate thumbnail (_100)"), Path: "unit/img/unit_ills_thum_" + id + "_2_100.png",
			Type: SlotPNG, Required: true, Group: unitGroupAlt, Generated: f.Get("alt_thumbnail") == SourceGenerated})
	}
	return out
}

// altFormForFile returns f changed by an uploaded file of the alternate artwork (nil: nothing):
// the artwork recomputes the five alternate frames from the unit's ordinary ones (base: column ->
// value; batch 109 rule) and proposes the square on the face; an uploaded portrait or thumbnail
// replaces the generated one.
func altFormForFile(f Form, slot Slot, data []byte, base map[string]string) Form {
	switch slot.Name {
	case "alt-battle", "alt-thum", "alt-thum100":
		field := "alt_portrait"
		if slot.Name != "alt-battle" {
			field = "alt_thumbnail"
		}
		if f.Get(field) != SourceGenerated {
			return nil
		}
		out := f.Clone()
		out[field] = SourceSent
		return out
	case "alt-full":
	default:
		return nil
	}
	out := f.Clone()
	if computed, ok, err := illustrationFrames(data, base); err == nil && ok {
		for _, fr := range altFrameFields {
			if v := computed[fr.base]; v != "" {
				out[fr.field] = v
			}
		}
	}
	if img, err := decodeNRGBA(data); err == nil {
		if p, ok := proposeOn(img); ok {
			out["alt_square"] = p.Square.SquareText()
		}
	}
	if out.Equal(f) {
		return nil
	}
	return out
}

// altGenerate returns the alternate portrait and thumbnails taken from the alternate artwork by
// the square of f (the rule's proposal without one, kept in f), for those "generated"; frame,
// frame100: the element frames laid on the thumbnails (nil: none).
func altGenerate(f Form, data func(string) ([]byte, bool), frame, frame100 *thumbFrame, with100 bool) map[string][]byte {
	if !altIsOn(f) {
		return nil
	}
	portrait, thumb := f.Get("alt_portrait") == SourceGenerated, f.Get("alt_thumbnail") == SourceGenerated
	if !portrait && !thumb {
		return nil
	}
	full, ok := data("alt-full")
	if !ok {
		return nil
	}
	img, err := decodeNRGBA(full)
	if err != nil {
		return nil
	}
	sq, ok := ParseSquare(f.Get("alt_square"))
	if !ok {
		p, found := proposeOn(img)
		if !found {
			return nil
		}
		sq = p.Square
		f["alt_square"] = sq.SquareText()
	}
	out := map[string][]byte{}
	if portrait {
		out["alt-battle"] = encodePNG(cropScaled(img, sq, PortraitSide))
	}
	if thumb {
		th := cropScaled(img, sq, ThumbSide)
		overFrame(th, frame)
		out["alt-thum"] = encodePNG(th)
		if with100 {
			th100 := cropScaled(img, sq, ThumbSide)
			overFrame(th100, frame100)
			out["alt-thum100"] = encodePNG(th100)
		}
	}
	return out
}

// setAltColumns sets the five alternate frame columns of the unit row out of f: the form's with
// an alternate artwork, empty without (a workshop unit no longer inherits those of its template,
// whose files it does not have). A column the table lacks stays absent without an artwork (the
// row keeps the table's columns: X9 reads it strictly).
func setAltColumns(out map[string]string, f Form) {
	for _, fr := range altFrameFields {
		_, has := out[fr.col]
		switch {
		case altIsOn(f):
			out[fr.col] = f.Get(fr.field)
		case has:
			out[fr.col] = ""
		}
	}
}

// formFrames returns the ordinary frames of a workshop unit's form (column -> value).
func formFrames(f Form) map[string]string {
	out := map[string]string{}
	for _, fr := range frameFields {
		out[fr.col] = f.Get(fr.field)
	}
	return out
}

// altOfferTemplate returns the alternate-artwork offer of the Merit Shop table whose columns a
// workshop offer copies (the first whose reward is a type 15).
func altOfferTemplate(env *Env) (overlay.Row, error) {
	t, err := env.Table(tradeTable, colTradeID)
	if err != nil {
		return nil, err
	}
	for _, r := range t.Rows {
		if strings.HasPrefix(r.Text(colTradeReward), "15:") {
			return r, nil
		}
	}
	return nil, tr.Errorf("%s has no alternate-artwork offer (reward type 15) whose shape an offer could take", tradeTable)
}

// altContributeOffer adds (or removes) the Merit Shop offer of unit id named name.
func altContributeOffer(env *Env, f Form, id int64, name string, b *Build) error {
	oid := strconv.FormatInt(AltOfferID(id), 10)
	if !altOfferOn(f) {
		b.RemoveRow(tradeTable, colTradeID, oid)
		return nil
	}
	tmpl, err := altOfferTemplate(env)
	if err != nil {
		return err
	}
	set := map[string]string{colTradeID: oid, colTradeName: "Alternate Art: " + name, colTradePrice: f.Get("alt_offer_price"),
		colTradeReward: "15:" + strconv.FormatInt(id, 10) + ":1:0:0"}
	if v := f.Get("alt_offer_from"); v != "" {
		set[colTradeFrom] = v
	}
	if v := f.Get("alt_offer_until"); v != "" {
		set[colTradeUntil] = v
	}
	b.UpsertRow(tradeTable, colTradeID, stringRow(textRow(tmpl, set)))
	return nil
}

// PlayerChange is what a publication does to the players (lots AA4 and AA5: the deletion of a
// published alternate artwork takes it from its holders, in the publication's transaction).
type PlayerChange struct {
	Unit      int32
	Offer     int32
	Price     int64 // the published offer's price: what a purchase refunds
	Refund    bool
	GiftType  string
	GiftCount int64
}

// PlayerChanger is a kind whose publication may change the players (PlayerChange); nil: nothing.
type PlayerChanger interface {
	PlayerChange(env *Env, f, published Form) *PlayerChange
}

// altPlayerChange returns the deletion of the alternate artwork of unit id when f turns off the
// one that published had (nil otherwise).
func altPlayerChange(id string, f, published Form) *PlayerChange {
	if !altIsOn(published) || altIsOn(f) || f.Get("alt_withdraw") != altWithdrawDelete {
		return nil
	}
	n, err := strconv.ParseInt(id, 10, 32)
	if err != nil || n <= 0 {
		return nil
	}
	pc := &PlayerChange{Unit: int32(n), Refund: f.Get("alt_refund") == altOn}
	if published.Get("alt_offer") == altOn {
		pc.Offer = int32(AltOfferID(n))
		pc.Price, _ = strconv.ParseInt(published.Get("alt_offer_price"), 10, 64)
	}
	if g := f.Get("alt_gift_type"); g != "" {
		pc.GiftType = g
		pc.GiftCount, _ = strconv.ParseInt(f.Get("alt_gift_count"), 10, 64)
	}
	return pc
}

// giftCode returns the present_type of the change's gift (0: none).
func (pc *PlayerChange) giftCode() int32 {
	if pc.GiftType == "" || pc.GiftCount <= 0 {
		return 0
	}
	g, ok := altGiftKind(pc.GiftType)
	if !ok {
		return 0
	}
	return g.code
}

// giftLabel returns the gift's label (zero: none).
func (pc *PlayerChange) giftLabel() i18n.Msg {
	if pc.giftCode() == 0 {
		return i18n.Msg{}
	}
	g, _ := altGiftKind(pc.GiftType)
	return g.label
}
