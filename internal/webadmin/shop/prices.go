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
}

func (m *module) overlay() *overlay.Service {
	if m.cfg.Overlay == nil {
		return nil
	}
	return m.cfg.Overlay()
}

func (m *module) pricesOff(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusServiceUnavailable, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("The prices of the native expansions are written through the overlay (BF_BALANCE_ROOT), which is disabled on this server."),
		Href: section, Link: c.T("The shop")})
}

func (m *module) renderPrices(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v pricesView, problem string) {
	v.Tabs, v.CanWrite = tabs("/shop/expansions"), c.Account.Can(adminauth.PermContentWrite)
	p := m.page(r, c, c.T("Native expansions"), web.Crumb{Label: c.T("Native expansions")})
	switch {
	case problem != "":
		p.Problem = problem
	case len(v.Errors) > 0:
		p.Problem = c.T("Nothing is written: %d error(s) to fix.", len(v.Errors))
	}
	p.Data = v
	m.render(w, r, status, "expansions", p)
}

func pricesViewOf(c *webadmin.Ctx, st overlay.ShopPricesState) pricesView {
	v := pricesView{SHA: st.SHA, Overridden: st.Overridden, Problem: c.Text(st.Problem)}
	for _, pr := range st.Prices {
		v.Fields = append(v.Fields, priceField{ShopPrice: pr, Input: itoa(pr.Value)})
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
	m.renderPrices(w, r, c, http.StatusOK, pricesViewOf(c, st), "")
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
		return c.T("Conflict: the price override has changed since this page was opened (another tab, another account, an external tool). Nothing is written: reload the page.")
	case errors.As(err, &refused):
		return c.T("Rejected by the dry-run validation of the overlay: nothing is written. The details are below.")
	}
	return ""
}

// savePrices handles "Check" (dry-run validation), "Write" or "Revert to the image".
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
		m.renderPrices(w, r, c, http.StatusConflict, v, c.T("The price override has changed since this page was opened: the page shows the current prices, nothing is written."))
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
	} else {
		values := map[string]int64{}
		for i := range v.Fields {
			f := &v.Fields[i]
			f.Input = strings.TrimSpace(r.PostFormValue(f.Key))
			n, ok := wholeNumber(f.Input)
			if !ok || f.Input == "" || n < f.Min || n > f.Max {
				f.Err = c.T("%s: a whole number from %d to %d.", c.Text(f.Label), f.Min, f.Max)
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
	if op != "write" && op != "image" {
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
	}
	http.Redirect(w, r, "/shop/expansions?done="+code, http.StatusSeeOther)
}
