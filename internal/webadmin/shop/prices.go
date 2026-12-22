package shop

// The prices of the native expansions (Unit+, Item+, Friend+, energy, arena orbs, Colosseum
// tickets): six keys of define_mst, written by the overlay (server/mst/defines_mst.json, object
// mode; overlay.ShopPrices). The client reads these prices at Initialize and ShopUse recomputes
// them from the same table: they change together, at the next server startup. No limit or
// period for them (the client has no notion of it): a limited sale goes through an offer that
// gives an expansion.

import (
	"errors"
	"net/http"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type priceField struct {
	overlay.ShopPrice
	Input string // the entered (or current) value
	Err   string
	Title i18n.Msg // what the price is for
	Help  i18n.Msg
}

// priceWords says each price in a player's words, by its column of define_mst; the server's own
// words (overlay.ShopPrice) stay in the technical details.
var priceWords = map[string]struct{ title, help i18n.Msg }{
	"unit_box_ext_count":      {tr.N("More room for units"), tr.N("Gems for one step. The game announces 5 slots, the server gives 20. At least 1.")},
	"item_box_ext_count":      {tr.N("More room for items"), tr.N("Gems for one step. The game announces 5 slots, the server gives 20. At least 1.")},
	"friend_ext_count":        {tr.N("More room for friends"), tr.N("Gems for 5 friend slots. At least 1.")},
	"action_point_heal_count": {tr.N("Energy refill"), tr.N("Gems for a full refill. 0: free.")},
	"fight_point_heal_count":  {tr.N("Arena orb refill"), tr.N("Gems for a full refill. 0: free.")},
	"colosseum_shop_ticket":   {tr.N("Colosseum tickets"), tr.N("How many tickets one gem buys. A player holds 99 at most.")},
}

type pricesView struct {
	Tabs       []tab
	Fields     []priceField
	SHA        string
	Overridden bool
	Problem    string
	CanWrite   bool
	Report     *overlay.Report
	Errors     errList
	Receipt    string
	Undo       bool
}

func (m *module) overlay() *overlay.Service {
	if m.cfg.Overlay == nil {
		return nil
	}
	return m.cfg.Overlay()
}

func (m *module) pricesOff(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusServiceUnavailable, messageView{Icon: "layers", Title: c.T("These prices cannot be changed here"),
		Text: c.T("The server keeps these prices in its balance folder, and none is set. Set BF_BALANCE_ROOT and restart the server to change them here."),
		Href: section, Link: c.T("The shop")})
}

func (m *module) renderPrices(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v pricesView, problem string) {
	v.Tabs, v.CanWrite = tabs("/shop/expansions"), c.Account.Can(adminauth.PermContentWrite)
	p := m.page(r, c, c.T("Slots and energy"), web.Crumb{Label: c.T("Slots and energy")})
	p.Lead = c.T("What players pay in the game itself for more room, energy, orbs and Colosseum tickets.")
	webadmin.Guide(p, c.T("These prices have no dates and no limit. For a sale that ends, put an offer in the shop."), web.MoodNeutral)
	switch {
	case problem != "":
		p.Problem = problem
	case len(v.Errors) > 0:
		p.Problem = c.T("Nothing is saved: %d error(s) to fix.", len(v.Errors))
	}
	p.Data = v
	m.render(w, r, status, "expansions", p)
}

func pricesViewOf(c *webadmin.Ctx, st overlay.ShopPricesState) pricesView {
	v := pricesView{SHA: st.SHA, Overridden: st.Overridden, Problem: c.Text(st.Problem)}
	for _, pr := range st.Prices {
		f := priceField{ShopPrice: pr, Input: itoa(pr.Value), Title: pr.Label, Help: pr.Hint}
		if w, ok := priceWords[pr.Name]; ok {
			f.Title, f.Help = w.title, w.help
		}
		v.Fields = append(v.Fields, f)
	}
	return v
}

func (m *module) prices(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.overlay()
	if s == nil {
		m.pricesOff(w, r, c)
		return
	}
	st, err := s.ShopPrices()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := pricesViewOf(c, st)
	code := r.URL.Query().Get("done")
	if msg, ok := priceReceipts[code]; ok {
		v.Receipt, v.Undo = c.Text(msg), code != "undone" && c.Account.Can(adminauth.PermContentWrite)
	}
	m.renderPrices(w, r, c, http.StatusOK, v, "")
}

// priceReceipts holds what the page says after a write (?done=<code>).
var priceReceipts = map[string]i18n.Msg{
	"saved":  tr.N("The prices are saved. Players will pay them after the server restarts."),
	"image":  tr.N("The original prices come back after the server restarts."),
	"undone": tr.N("The previous prices are back. Players will pay them after the server restarts."),
}

// overlayActor returns the logged-in account, for the overlay.
func overlayActor(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// writeError returns the message of a write rejected by the overlay ("": internal error).
func writeError(c *webadmin.Ctx, err error) string {
	var conflict *overlay.ConflictError
	var refused *overlay.RefusedError
	switch {
	case errors.As(err, &conflict):
		return c.T("The prices changed since this page was opened (another tab, another account). Nothing is saved: reload the page.")
	case errors.As(err, &refused):
		return c.T("The server would refuse these prices: nothing is saved. The details are below.")
	}
	return ""
}

// savePrices handles "Check" (dry-run validation), "Save", "Back to the original prices" and the
// undo of the last change.
func (m *module) savePrices(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.overlay()
	if s == nil {
		m.pricesOff(w, r, c)
		return
	}
	st, err := s.ShopPrices()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := pricesViewOf(c, st)
	if r.PostFormValue("base") != st.SHA {
		m.renderPrices(w, r, c, http.StatusConflict, v, c.T("The prices changed since this page was opened: the page shows the current ones, nothing is saved."))
		return
	}
	op := r.PostFormValue("op")
	var ch overlay.Change
	summary := i18n.Encode(tr.N("boutique.agrandissements: prices of the native expansions"))
	if op == "image" {
		if st.SHA == "" {
			http.Redirect(w, r, "/shop/expansions?done=unchanged", http.StatusSeeOther)
			return
		}
		ch = overlay.Change{Path: overlay.PathDefinesMst, Delete: true, BaseSHA: st.SHA}
		summary = i18n.Encode(tr.N("boutique.agrandissements: back to the prices of the image"))
	} else if op == "undo" {
		if ch, err = s.UndoChange(r.Context(), overlay.PathDefinesMst, st.SHA); err != nil {
			if msg := writeError(c, err); msg != "" {
				m.renderPrices(w, r, c, http.StatusConflict, v, msg)
				return
			}
			m.fail(w, r, c, err)
			return
		}
		summary = i18n.Encode(tr.N("boutique.agrandissements: last change undone"))
	} else {
		values := map[string]int64{}
		for i := range v.Fields {
			f := &v.Fields[i]
			f.Input = strings.TrimSpace(r.PostFormValue(f.Key))
			n, ok := wholeNumber(f.Input)
			if !ok || f.Input == "" || n < f.Min || n > f.Max {
				f.Err = c.T("%s: a whole number from %d to %d.", c.Text(f.Title), f.Min, f.Max)
				v.Errors.add(f.Key, f.Err)
				continue
			}
			values[f.Key] = n
		}
		if len(v.Errors) > 0 {
			m.renderPrices(w, r, c, http.StatusUnprocessableEntity, v, "")
			return
		}
		if ch, err = s.ShopPricesChange(values, st.SHA); err != nil {
			var form *overlay.ErrForm
			if errors.As(err, &form) {
				m.renderPrices(w, r, c, http.StatusConflict, v, c.T("The define_mst override cannot be read by this form: correct it in the expert mode of the overlay (%s).", form.Path))
				return
			}
			m.fail(w, r, c, err)
			return
		}
	}
	if op != "write" && op != "image" && op != "undo" {
		rep, err := s.Validate(r.Context(), []overlay.Change{ch})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		m.renderPrices(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := s.Write(r.Context(), overlayActor(c), overlay.OriginAdmin, summary, []overlay.Change{ch})
	if err != nil {
		if msg := writeError(c, err); msg != "" {
			v.Report = rep
			m.renderPrices(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	switch {
	case len(results) == 0:
		code = "unchanged"
	case op == "image":
		code = "image"
	case op == "undo":
		code = "undone"
	}
	http.Redirect(w, r, "/shop/expansions?done="+code, http.StatusSeeOther)
}
