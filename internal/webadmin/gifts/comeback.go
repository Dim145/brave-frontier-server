package gifts

// The comeback gift (Go extension X29, docs/web/gifts.md): /gifts/comeback writes
// server/comeback_gift.json, the gifts of a player who logs in again after an absence. Its
// fields go through the reader of the server (forge.ParseComebackGift) and each gift through
// the check of a gift to a player (admincore.CheckGift: type, id the game knows, count).

import (
	"net/http"
	"strconv"

	"bfserver/internal/admincore"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

var comebackEditor = editor{Href: "/gifts/comeback", Tab: tr.N("Comeback gift"), Icon: "house", Path: overlay.PathComebackGift, Hot: true,
	Title:   tr.N("Comeback gift"),
	Lead:    tr.N("server/comeback_gift.json: what a player finds in the Presents box when they log in again after an absence, at the first login of a day at least the chosen number of days after their last one. Once per return; a new player gets nothing. Reloaded as soon as the file changes."),
	Default: tr.N("no comeback gift: the file leaves the overlay"),
	load: func(m *module) (settingForm, string, bool, error) {
		st, err := m.svc().ComebackGift()
		if err != nil {
			return nil, st.SHA, st.Present, err
		}
		return comebackOf(st.Gift), st.SHA, st.Present, nil
	},
	parse: parseComeback}

type comebackLine struct{ kind, id, count string }

type comebackForm struct {
	enabled, days, text string
	gifts               [forge.ComebackGiftsMax]comebackLine
}

func comebackOf(g forge.ComebackGift) *comebackForm {
	f := &comebackForm{enabled: "off", days: itoa(g.AbsentDays), text: g.Text}
	if g.Enabled {
		f.enabled = "on"
	}
	for i, line := range g.Gifts {
		if i < len(f.gifts) {
			f.gifts[i] = comebackLine{line.Type, line.ID, itoa(line.Count)}
		}
	}
	return f
}

func parseComeback(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error) {
	f := &comebackForm{enabled: field(r, "enabled"), days: field(r, "days"), text: field(r, "text")}
	var errs errList
	if f.enabled != "on" && f.enabled != "off" {
		errs.add("enabled", c.T("Choose on or off."))
	}
	if _, ok := bounded(f.days, forge.ComebackDaysMin, forge.ComebackDaysMax); !ok {
		errs.add("days", c.T("%s: a whole number from %d to %d.", c.T("Absence"), forge.ComebackDaysMin, forge.ComebackDaysMax))
	}
	if why := forge.ComebackTextProblem(f.text); why != "" {
		errs.add("text", c.T("Gift text: from 1 to %d characters, without a line break or a tab.", forge.ComebackTextRunes))
	}
	gifts := 0
	for i := range f.gifts {
		p := "gift" + strconv.Itoa(i)
		f.gifts[i] = comebackLine{field(r, p+"_type"), field(r, p+"_id"), field(r, p+"_n")}
		line := f.gifts[i]
		if line.kind == "" && line.id == "" && line.count == "" {
			continue
		}
		gifts++
		n, ok := wholeNumber(line.count)
		if !ok || line.count == "" {
			errs.add(p+"_n", c.T("Gift %d: a whole number of copies.", i+1))
			continue
		}
		if _, err := admincore.CheckGift(admincore.GiftRequest{Type: line.kind, ID: line.id, Count: &n}); err != nil {
			id := p + "_id"
			if _, known := admincore.FindGiftKind(line.kind); !known {
				id = p + "_type"
			}
			errs.add(id, c.T("Gift %d: %s.", i+1, c.Localize(err)))
		}
	}
	if gifts == 0 {
		errs.add("gift0_type", c.T("Add at least one gift. To give nothing, turn the gift off or reset the file to defaults."))
	}
	return f, errs, nil
}

func (f *comebackForm) groups(m *module, c *webadmin.Ctx, errs errList) []sGroup {
	enabled := sField{ID: "enabled", Label: c.T("Comeback gift"), Value: f.enabled, Kind: "select",
		Options: []sOption{{"on", c.T("on: given at the next return")}, {"off", c.T("off: nothing is given")}}}
	days := sField{ID: "days", Label: c.T("Absence"), Value: f.days, Kind: "number", Min: itoa(forge.ComebackDaysMin),
		Max: itoa(forge.ComebackDaysMax), Step: "1",
		Hint: c.T("Days between the last login and the return, from %d to %d. 7: a player of Monday who comes back the next Monday.",
			forge.ComebackDaysMin, forge.ComebackDaysMax)}
	text := sField{ID: "text", Label: c.T("Gift text"), Value: f.text, Kind: "text",
		Hint: c.T("Shown in the Presents box, %d characters at most.", forge.ComebackTextRunes)}
	for _, x := range []*sField{&enabled, &days, &text} {
		errOf(errs, x)
	}
	kinds := []sOption{{"", c.T("(none)")}}
	for _, k := range admincore.GiftKinds {
		kinds = append(kinds, sOption{k.Name, c.Text(k.Label)})
	}
	var rows []sRow
	rowErr := false
	for i, line := range f.gifts {
		p := "gift" + strconv.Itoa(i)
		kind := sField{ID: p + "_type", Label: c.T("Type"), Value: line.kind, Kind: "select", Options: kinds}
		id := sField{ID: p + "_id", Label: c.T("Id"), Value: line.id, Kind: "text",
			Hint: c.T("For a unit, an item, a material, a sphere, a key, a medal, a weapon or a ticket; empty otherwise.")}
		named := ""
		switch line.kind {
		case "unit":
			named = m.nameOf("unit", line.id)
		case "item", "material", "sphere":
			named = m.nameOf("item", line.id)
		}
		if named != "" {
			id.Hint = named + ". " + id.Hint
		}
		qty := sField{ID: p + "_n", Label: c.T("Quantity"), Value: line.count, Kind: "number", Min: "1", Step: "1"}
		errOf(errs, &kind)
		errOf(errs, &id)
		errOf(errs, &qty)
		rowErr = rowErr || kind.Err != "" || id.Err != "" || qty.Err != ""
		rows = append(rows, sRow{Legend: c.T("Gift %d", i+1), Fields: []sField{kind, id, qty}})
	}
	g := sGroup{ID: "gifts", Title: c.T("Gifts"), Icon: "gift",
		Help: []string{c.T("%d gifts at most, checked as a gift to a player: the type, an id the game knows, a count within the type's bounds.", forge.ComebackGiftsMax)}}
	if rowErr {
		g.Rows = rows // an error does not stay hidden in a fold
	} else {
		g.Rows, g.More = fold(rows, func(i int) bool { return f.gifts[i] != comebackLine{} })
	}
	return []sGroup{{ID: "comeback", Title: c.T("Return"), Icon: "house", Fields: []sField{enabled, days, text}}, g}
}

func (f *comebackForm) change(svc *overlay.Service, base string) (overlay.Change, error) {
	g := forge.ComebackGift{Enabled: f.enabled == "on", Text: f.text}
	g.AbsentDays, _ = wholeNumber(f.days)
	for _, line := range f.gifts {
		if line.kind == "" && line.id == "" && line.count == "" {
			continue
		}
		n, _ := wholeNumber(line.count)
		g.Gifts = append(g.Gifts, forge.ComebackGiftLine{Type: line.kind, ID: line.id, Count: n})
	}
	return svc.ComebackGiftChange(g, false, base), nil
}
