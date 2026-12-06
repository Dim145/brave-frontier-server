package summon

// The summon tickets (summon_ticket_v2_mst: the gate a ticket opens, its name and its icon),
// read and written through the overlay; the selectors (unit_selector_gacha_ticket_mst) and the
// week's 6★ selector, read only.

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

type ticketLine struct {
	ID, Gate, GateTitle, Name, Image string
	Overlay                          bool
}

type selectorLine struct {
	ID, Gate, GateTitle, Name string
	Units                     int
}

type ticketsView struct {
	Tabs      []tab
	CanWrite  bool
	Files     []overlay.FileState
	Pending   bool
	Tickets   []ticketLine
	Edit      *ticketLine
	EditNew   bool
	Base      string
	Problem   string
	Report    *overlay.Report
	Errors    []fieldErr
	Selectors []selectorLine
	Week      []catalog.UnitRef
	WeekNext  int64
}

// ErrFor returns the error of field field ("": none).
func (v ticketsView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

func (m *module) ticketsPage(r *http.Request, c *webadmin.Ctx, t *overlay.MstTable, v ticketsView) ticketsView {
	v.Tabs, v.CanWrite = m.tabs(c, "/gates/tickets"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files = m.fileStates(r, overlay.PathSummonTickets)
	v.Pending = anyPending(v.Files)
	v.Problem = c.Text(t.Problem)
	if v.Base == "" {
		v.Base = t.SHA
	}
	gates, _ := m.s.SummonGates()
	title := func(id string) string {
		if n, ok := parseUint(id); ok && gates != nil {
			if g, ok := gates.Gate(n); ok {
				return gateTitle(g)
			}
		}
		return ""
	}
	for _, row := range t.Rows {
		k := row.Text(overlay.ColTicketID)
		v.Tickets = append(v.Tickets, ticketLine{ID: k, Gate: row.Text(overlay.ColTicketGate), GateTitle: title(row.Text(overlay.ColTicketGate)),
			Name: row.Text(overlay.ColTicketName), Image: row.Text(overlay.ColTicketImg), Overlay: t.Overlay[k]})
	}
	if c := cache.Instance(); c != nil {
		for _, s := range c.UnitSelectorGacha() {
			gate := strconv.Itoa(int(int32(s.GachaID)))
			v.Selectors = append(v.Selectors, selectorLine{ID: strconv.Itoa(int(int32(s.SelectorID))), Gate: gate, GateTitle: title(gate),
				Name: s.Name, Units: len(s.UnitPool)})
		}
	}
	week := m.catalog().Week(m.now())
	v.Week, v.WeekNext = week.Selector.Units, week.Selector.Next
	return v
}

func (m *module) tickets(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	t, err := m.s.SummonTable("summon_ticket_v2_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var v ticketsView
	switch id := r.URL.Query().Get("id"); {
	case id == "new":
		v.EditNew, v.Edit = true, &ticketLine{ID: nextTicketID(t)}
	case id != "":
		if row, ok := t.Row(id); ok {
			v.Edit = &ticketLine{ID: id, Gate: row.Text(overlay.ColTicketGate), Name: row.Text(overlay.ColTicketName), Image: row.Text(overlay.ColTicketImg)}
		}
	}
	m.renderTickets(w, r, c, http.StatusOK, m.ticketsPage(r, c, t, v), "")
}

func nextTicketID(t *overlay.MstTable) string {
	max := -1
	for _, row := range t.Rows {
		if n, err := strconv.Atoi(row.Text(overlay.ColTicketID)); err == nil && n > max {
			max = n
		}
	}
	return strconv.Itoa(max + 1)
}

func (m *module) renderTickets(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v ticketsView, problem string) {
	p := m.page(r, c, c.T("Summon tickets"), webCrumb(c.T("Tickets")))
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "tickets", p)
}

func (m *module) saveTicket(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	t, err := m.s.SummonTable("summon_ticket_v2_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	f := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	gate := f("chosen_target") // the entity selector (script); otherwise the typed id
	if gate == "" {
		gate = f("target_id")
	}
	edit := &ticketLine{ID: f("id"), Gate: gate, Name: f("name"), Image: f("image")}
	v := ticketsView{Base: r.PostFormValue("base"), Edit: edit, EditNew: r.PostFormValue("new") == "1"}
	row, exists := t.Row(edit.ID)
	switch {
	case v.EditNew && exists:
		v.Errors = append(v.Errors, fieldErr{"ticket-id", c.T("Ticket %s already exists: choose a free id.", edit.ID)})
	case v.EditNew:
		if n, err := strconv.Atoi(edit.ID); err != nil || n < 0 {
			v.Errors = append(v.Errors, fieldErr{"ticket-id", c.T("The ticket id is a positive whole number.")})
		} else if len(t.Rows) > 0 {
			row = t.Rows[len(t.Rows)-1].Clone()
			_ = row.Set(overlay.ColTicketID, edit.ID)
		}
	case !exists:
		m.notFound(w, r, c, c.T("This ticket does not exist."))
		return
	default:
		row = row.Clone()
	}
	if edit.Gate != "" {
		if id, ok := parseUint(edit.Gate); !ok || id == 0 {
			v.Errors = append(v.Errors, fieldErr{"ticket-target", c.T("The gate is a numeric id (empty: all gates).")})
		}
	}
	if len([]rune(edit.Name)) > 100 {
		v.Errors = append(v.Errors, fieldErr{"ticket-name", c.T("100 characters at most.")})
	}
	// The new or changed icon must exist in the content (like the gates' visuals); an unchanged
	// value stays accepted.
	oldImage := ""
	if !v.EditNew && row != nil {
		oldImage = row.Text(overlay.ColTicketImg)
	}
	if edit.Image != "" && edit.Image != oldImage && !m.ticketIcon(edit.Image) {
		v.Errors = append(v.Errors, fieldErr{"ticket-image", c.T("\"%s\" is not an image of content/summon_ticket_v2/: choose an existing file, or create the ticket in the workshop (uploaded icon).", edit.Image)})
	}
	if len(v.Errors) > 0 || row == nil {
		m.renderTickets(w, r, c, http.StatusUnprocessableEntity, m.ticketsPage(r, c, t, v), "")
		return
	}
	before := row.Clone()
	_ = row.Set(overlay.ColTicketGate, edit.Gate)
	for _, s := range []struct{ col, value string }{{overlay.ColTicketName, edit.Name}, {overlay.ColTicketImg, edit.Image}} {
		if s.value == "" && before[s.col] == nil {
			continue // null in the table: it stays null
		}
		_ = row.Set(s.col, s.value)
	}
	if !v.EditNew && rowEqual(before, row) {
		http.Redirect(w, r, "/gates/tickets?done=unchanged", http.StatusSeeOther)
		return
	}
	change, err := m.s.MstChange("summon_ticket_v2_mst.json", overlay.MstEdit{Upsert: []overlay.Row{row}}, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if r.PostFormValue("op") != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		m.renderTickets(w, r, c, http.StatusOK, m.ticketsPage(r, c, t, v), "")
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("summon ticket %s", edit.ID)), []overlay.Change{change})
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderTickets(w, r, c, http.StatusConflict, m.ticketsPage(r, c, t, v), msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/gates/tickets?done="+code, http.StatusSeeOther)
}

// ticketIcon reports whether content/summon_ticket_v2/<name> exists, in the served content or
// published by the workshop (served at the next startup, when the overlay is reloaded too).
func (m *module) ticketIcon(name string) bool {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	rel := "summon_ticket_v2/" + name
	return m.has(rel) || (m.cfg.Published != nil && m.cfg.Published(rel))
}
