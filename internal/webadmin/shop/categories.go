package shop

// Categories: the section of the player's page and, natively, the category of the Shop menu
// (image, order). Created as drafts; only an active category shows its offers.

import (
	"errors"
	"net/http"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type categoryRow struct {
	shopsvc.Category
	Offers int
	Pill   string
	Label  string
}

type categoryForm struct {
	ID                      int64
	TitleEN, TitleFR, Image string
	SortOrder               string
	Errors                  errList
}

// NativeImages returns the banners offered for a category's image (batch B4, V1: files the
// client already has).
func (categoryForm) NativeImages() []string { return shopsvc.NativeCategoryImages }

type categoriesView struct {
	Tabs     []tab
	Rows     []categoryRow
	Form     categoryForm
	CanWrite bool
}

type categoryView struct {
	Tabs     []tab
	Row      categoryRow
	Form     categoryForm
	Offers   []offerRow
	CanWrite bool
}

func categoryPill(lang, state string) (pill, label string) {
	switch state {
	case shopsvc.CategoryActive:
		return "ok", tr.T(lang, "active")
	case shopsvc.CategoryArchived:
		return "off", tr.T(lang, "archived##fem")
	}
	return "draft", tr.T(lang, "draft")
}

func (m *module) categoryRows(r *http.Request, lang string) ([]categoryRow, []shopsvc.Offer, error) {
	cats, err := m.shop.Categories(r.Context())
	if err != nil {
		return nil, nil, err
	}
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		return nil, nil, err
	}
	count := map[int64]int{}
	for _, o := range offers {
		if o.State != shopsvc.StateArchived {
			count[o.CategoryID]++
		}
	}
	out := make([]categoryRow, 0, len(cats))
	for _, cat := range cats {
		pill, label := categoryPill(lang, cat.State)
		out = append(out, categoryRow{Category: cat, Offers: count[cat.ID], Pill: pill, Label: label})
	}
	return out, offers, nil
}

func (m *module) categories(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.renderCategories(w, r, c, http.StatusOK, categoryForm{})
}

func (m *module) renderCategories(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f categoryForm) {
	rowsOf, _, err := m.categoryRows(r, c.Lang)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Shop categories"), web.Crumb{Label: c.T("Categories")})
	if len(f.Errors) > 0 {
		p.Problem = c.T("The category is not saved: correct the form.")
	}
	p.Data = categoriesView{Tabs: tabs("/shop/categories"), Rows: rowsOf, Form: f, CanWrite: c.Account.Can(adminauth.PermContentWrite)}
	m.render(w, r, status, "categories", p)
}

func (m *module) category(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "category")
	if !ok {
		return
	}
	m.renderCategory(w, r, c, id, http.StatusOK, nil, "")
}

func (m *module) renderCategory(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, status int, f *categoryForm, problem string) {
	rowsOf, offers, err := m.categoryRows(r, c.Lang)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var row *categoryRow
	for i := range rowsOf {
		if rowsOf[i].ID == id {
			row = &rowsOf[i]
		}
	}
	if row == nil {
		m.notFound(w, r, c, "category")
		return
	}
	v := categoryView{Tabs: tabs("/shop/categories"), Row: *row, CanWrite: c.Account.Can(adminauth.PermContentWrite)}
	if f != nil {
		v.Form = *f
	} else {
		v.Form = categoryForm{ID: id, TitleEN: row.TitleEN, TitleFR: row.TitleFR, Image: row.Image, SortOrder: show(row.SortOrder)}
	}
	now := m.now().Unix()
	for _, o := range offers {
		if o.CategoryID != id {
			continue
		}
		key, label, pill := offerStatus(c.Lang, &o, now)
		v.Offers = append(v.Offers, offerRow{Offer: o, Status: key, Label: label, Pill: pill, Period: periodText(c.Lang, &o, now),
			Cost: m.costSummary(c.Lang, o.Cost), Stock: stockText(c.Lang, o.Sold, o.GlobalStock), Channel: channelLabel(c.Lang, o.Channels)})
	}
	p := m.page(r, c, c.T("Category \"%s\"", row.TitleEN), web.Crumb{Label: c.T("Categories"), Href: "/shop/categories"}, web.Crumb{Label: row.TitleEN})
	switch {
	case problem != "":
		p.Problem = problem
	case len(v.Form.Errors) > 0:
		p.Problem = c.T("The category is not saved: correct the form.")
	}
	p.Data = v
	m.render(w, r, status, "category", p)
}

// saveCategory handles creation (POST /shop/categories) or modification (POST
// /shop/categories/{id}).
func (m *module) saveCategory(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var id int64
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = m.pathID(w, r, c, "category"); !ok {
			return
		}
	}
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	f := categoryForm{ID: id, TitleEN: get("title_en"), TitleFR: get("title_fr"), Image: get("image"), SortOrder: get("sort_order")}
	in := shopsvc.CategoryInput{TitleEN: f.TitleEN, TitleFR: f.TitleFR, Image: f.Image}
	if n, ok := signedNumber(f.SortOrder); ok {
		in.SortOrder = n
	} else {
		f.Errors.add("sort_order", c.T("Order: a whole number."))
	}
	_, problems := shopsvc.CheckCategory(in)
	for _, p := range problems {
		if f.Errors.For(p.Field) == "" {
			f.Errors.add(p.Field, c.Text(p.Msg))
		}
	}
	rerender := func(status int, problem string) {
		if id == 0 {
			m.renderCategories(w, r, c, status, f)
			return
		}
		m.renderCategory(w, r, c, id, status, &f, problem)
	}
	if len(f.Errors) > 0 {
		rerender(http.StatusUnprocessableEntity, "")
		return
	}
	cat, err := m.shop.SaveCategory(r.Context(), actorOf(c), id, in)
	if err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoCategory):
			m.notFound(w, r, c, "category")
		default:
			f.Errors.add("title_en", c.Localize(err))
			rerender(http.StatusUnprocessableEntity, "")
		}
		return
	}
	http.Redirect(w, r, "/shop/categories/"+itoa(cat.ID)+"?done=category", http.StatusSeeOther)
}

// categoryState activates, drafts or archives a category.
func (m *module) categoryState(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "category")
	if !ok {
		return
	}
	state := map[string]string{"activate": shopsvc.CategoryActive, "draft": shopsvc.CategoryDraft, "archive": shopsvc.CategoryArchived}[r.PathValue("state")]
	if state == "" {
		m.notFound(w, r, c, "page")
		return
	}
	if _, err := m.shop.SetCategoryState(r.Context(), actorOf(c), id, state); err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoCategory):
			m.notFound(w, r, c, "category")
		default:
			m.renderCategory(w, r, c, id, http.StatusUnprocessableEntity, nil, c.T("Rejected: %s", c.Localize(err)))
		}
		return
	}
	http.Redirect(w, r, "/shop/categories/"+itoa(id)+"?done=cat-state", http.StatusSeeOther)
}
