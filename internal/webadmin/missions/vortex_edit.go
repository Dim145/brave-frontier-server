package missions

// Editable Vortex days (extension X6, server/vortex.json, read at startup): the days of a
// dungeon, a dungeon always open, the weekend effect. A form edits one request of the file;
// the others stay as they are. The proposed file is validated by the server's reader
// (forge.ValidateVortex) before any write, and a file that no longer asks anything is
// deleted.

import (
	"net/http"
	"slices"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type dayOpt struct {
	Token string
	Label string
	On    bool
}

type vortexEditView struct {
	Tabs     []tab
	CanWrite bool
	// Dungeon is the edited dungeon; nil: the weekend effect.
	Dungeon *catalog.VortexDungeon
	// Service is its days in service ("Mon Wed", "every day"), in the language of the request.
	Service string
	// Mode is image, jours or toujours for a dungeon; config, oui or non for the weekend.
	Mode        string
	Days        []dayOpt
	WeekendLive bool
	Base        string
	Files       []overlay.FileState
	Pending     bool
	Errors      []fieldErr
	Report      *overlay.Report
}

func (v vortexEditView) ErrFor(field string) string { return errFor(v.Errors, field) }

// vortexDungeon returns the Vortex dungeon of the address or the form (nil, true: no
// dungeon named, it is the weekend effect; false: unknown dungeon, the page is rendered).
func (m *module) vortexDungeon(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, raw string) (*catalog.VortexDungeon, *catalog.VortexTable, bool) {
	t := m.catalog().MissionEval(m.live, m.now()).Vortex()
	if raw == "" {
		return nil, t, true
	}
	id, ok := parseInt32(raw)
	d, found := t.Dungeon(id)
	if !ok || !found {
		m.notFound(w, r, c, c.T("This dungeon is not a Vortex dungeon that the server offers."))
		return nil, t, false
	}
	return &d, t, true
}

// vortexEditView returns the page of a request; mode and days fill the form.
func (m *module) vortexEditView(r *http.Request, c *webadmin.Ctx, d *catalog.VortexDungeon, t *catalog.VortexTable, mode string, days []string, base string) vortexEditView {
	v := vortexEditView{Tabs: m.tabs("/missions/vortex"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(),
		Dungeon: d, Mode: mode, Base: base, WeekendLive: t.WeekendAll, Files: m.fileStates(r, overlay.PathVortex)}
	for _, f := range v.Files {
		v.Pending = v.Pending || f.Pending
	}
	if d != nil {
		v.Service = vortexDays(c.Lang, *d)
	}
	for i, tok := range forge.VortexDayTokens {
		v.Days = append(v.Days, dayOpt{Token: tok, Label: dayShort[i].In(c.Lang), On: slices.Contains(days, tok)})
	}
	return v
}

func (m *module) renderVortexEdit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v vortexEditView, problem string) {
	title := c.T("Weekend effect")
	if v.Dungeon != nil {
		title = c.T("Days of \"%s\"", v.Dungeon.Name)
	}
	p := m.page(r, c, title, web.Crumb{Label: c.T("Vortex"), Href: "/missions/vortex"}, web.Crumb{Label: title})
	p.Lead = c.T("Choose the days on which players find it in the Vortex.")
	webadmin.Guide(p, c.T("The change waits for the next restart of the server."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "vortex-edit", p)
}

func (m *module) vortexEdit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, t, ok := m.vortexDungeon(w, r, c, r.URL.Query().Get("dungeon"))
	if !ok {
		return
	}
	file, sha, err := m.s.Vortex()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var mode string
	var days []string
	switch {
	case d == nil && file.WeekendOpensAll == nil:
		mode = "config"
	case d == nil && *file.WeekendOpensAll:
		mode = "yes"
	case d == nil:
		mode = "no"
	case len(file.DaysOf(d.ID)) > 0:
		mode, days = "days", file.DaysOf(d.ID)
	case file.Always(d.ID):
		mode = "always"
	default:
		// Without a request: the boxes start from the days in service.
		mode = "image"
		for i, tok := range forge.VortexDayTokens {
			if d.Days[i] && !d.Weekend[i] {
				days = append(days, tok)
			}
		}
	}
	m.renderVortexEdit(w, r, c, http.StatusOK, m.vortexEditView(r, c, d, t, mode, days, sha), "")
}

func (m *module) saveVortex(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, t, ok := m.vortexDungeon(w, r, c, r.PostFormValue("dungeon"))
	if !ok {
		return
	}
	file, _, err := m.s.Vortex()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	mode, base := r.PostFormValue("mode"), r.PostFormValue("base")
	// The checked days, in week order.
	var days []string
	for _, tok := range forge.VortexDayTokens {
		if slices.Contains(r.PostForm["days"], tok) {
			days = append(days, tok)
		}
	}
	v := m.vortexEditView(r, c, d, t, mode, days, base)
	next := file.Clone()
	what := tr.M("weekend effect")
	if d != nil {
		what = tr.M("dungeon %d", d.ID)
		switch mode {
		case "image":
			next.Clear(d.ID)
		case "always":
			next.SetAlways(d.ID)
		case "days":
			if len(days) == 0 {
				v.Errors = append(v.Errors, fieldErr{Field: "vortex-days", Msg: c.T("Tick at least one day, or choose \"every day\".")})
			}
			next.SetDays(d.ID, days)
		default:
			v.Errors = append(v.Errors, fieldErr{Field: "vortex-mode", Msg: c.T("Choose what the dungeon must follow.")})
		}
	} else {
		yes, no := true, false
		switch mode {
		case "config":
			next.WeekendOpensAll = nil
		case "yes":
			next.WeekendOpensAll = &yes
		case "no":
			next.WeekendOpensAll = &no
		default:
			v.Errors = append(v.Errors, fieldErr{Field: "vortex-mode", Msg: c.T("Choose the weekend effect.")})
		}
	}
	if len(v.Errors) > 0 {
		m.renderVortexEdit(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	change, err := m.s.VortexChange(next, base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	for _, f := range rep.Files {
		if f.Changed && f.Blocking {
			v.Errors = append(v.Errors, fieldErr{Field: "vortex-mode", Msg: f.After.Error, Forge: true})
		}
	}
	if len(v.Errors) > 0 {
		m.renderVortexEdit(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if r.PostFormValue("op") != "save" {
		m.renderVortexEdit(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("Vortex days: %s", what)), []overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderVortexEdit(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "vortex"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/missions/vortex?done="+code, http.StatusSeeOther)
}
