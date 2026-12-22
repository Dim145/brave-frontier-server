package challenges

// Frontier Hunter event in service (extension X7, server/frontier_hunter.json, read at
// startup: docs/intended-deviations.md, docs/web/challenges.md). Without a file, the server serves the
// last row of challenge_mst, like the C++ server; the file names another one. The "In service"
// panel says what the game serves, from the tables loaded at startup; the list gives the
// events of the table as the next startup will read them, with what the server's reader would
// object to each. The page writes the file through the overlay: dry-run validation by this
// reader (forge.ValidateHunterEvent), version, audit. Going back to the original event
// deletes the file, even if it no longer reads.

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	hunterEventPath = "/challenges/frontier-hunter/event"
	// hunterEventsPerPage is the number of events per page (the image has 97). Ten: at 375 px
	// wide, the page stays below the tallest of the batch.
	hunterEventsPerPage = 10
)

type hunterEventQuest struct {
	MissionID int32
	Name      string
}

type hunterEventRowView struct {
	ID          int32
	Name        string // of its quests, "" without one
	Src         string // the main boss
	Description string
	DungeonID   int32
	Dungeon     string
	Quests      []hunterEventQuest
	RankRewards int
	Boards      int
	// Refusal says why the server would not put it in service ("": it can be chosen).
	Refusal string
	Served  bool // in service today
	Origin  bool // the last row of challenge_mst
	Next    bool // in service at the next startup
}

type hunterEventView struct {
	Tabs     []tab
	CanWrite bool
	Enabled  bool // the overlay is in service
	// Served is the event in service, as the tables loaded at startup describe it (ID 0:
	// the server serves none); ByFile: chosen at startup by the file; ServedGone: the
	// table of the next startup no longer has it.
	Served     hunterEventRowView
	ByFile     bool
	ServedGone bool
	// Origin is the last row of challenge_mst, the event served without a file.
	Origin int32
	// Present: the file exists; File is the event it names; Next is the one the next startup
	// will put in service.
	Present bool
	File    int32
	Next    int32
	// FileError: the file is there but does not read (permissions, a directory in its place).
	FileError string
	// WeekEnds is the end of the current investigation week (Monday at midnight, server time
	// zone).
	WeekEnds int64
	Rows     []hunterEventRowView // the page shown
	Total    int
	Pager    pager
	// Form is the id entered or proposed in the form.
	Form    string
	Base    string
	Files   []fileView
	Pending bool
	Errors  errList
	Report  *overlay.Report
	// Rotation: the events in turn (extension X30, hunter_rotation.go).
	Rotation rotationView
}

// dryRunRefused is the problem of a write that the dry-run validation rejected.
func dryRunRefused(c *webadmin.Ctx) string {
	return c.T("Rejected by the dry-run validation: nothing was written. The details are below.")
}

// noOverlay is a disabled overlay, to read the tables when the server has none.
var noOverlay = sync.OnceValue(func() *overlay.Service { return overlay.New(overlay.Config{}) })

// overlayOrOff returns the server's overlay, even disabled (the tables of the image can be
// read without it).
func (m *module) overlayOrOff() *overlay.Service {
	if m.cfg.Overlay != nil {
		if s := m.cfg.Overlay(); s != nil {
			return s
		}
	}
	return noOverlay()
}

func (m *module) hunterEventRow(r overlay.HunterEventRow) hunterEventRowView {
	cat := m.catalog()
	row := hunterEventRowView{ID: r.ID, Description: strings.TrimSpace(r.Description), DungeonID: r.DungeonID, RankRewards: r.RankRewards,
		Boards: r.Boards, Refusal: r.Refusal}
	card := m.eventCard(r)
	row.Name, row.Src = card.Name, card.Src
	if r.DungeonID != 0 {
		if d, ok := cat.Dungeon(r.DungeonID); ok {
			row.Dungeon = d.Name
		}
	}
	for _, id := range r.Quests {
		q := hunterEventQuest{MissionID: id}
		if mi, ok := cat.Mission(id); ok {
			q.Name = mi.Name
		}
		row.Quests = append(row.Quests, q)
	}
	return row
}

// hunterEventView builds the page. "In service" comes from the tables the server loaded;
// the list, from those of the next startup (a pending override may have removed or changed
// the served event there).
func (m *module) hunterEventView(r *http.Request, c *webadmin.Ctx) (hunterEventView, overlay.HunterEventTable, error) {
	s := m.overlay()
	v := hunterEventView{Tabs: tabs(sectionChallenges, "/challenges/frontier-hunter"), Enabled: s != nil,
		CanWrite: s != nil && c.Account.Can(adminauth.PermContentWrite), WeekEnds: admincore.HunterCycleStart(admincore.HunterCycleNow() + 1)}
	table, err := m.overlayOrOff().HunterEvents()
	if err != nil {
		return v, table, err
	}
	served := int32(admincore.HunterEventNow().ID)
	boot := forge.GetHunterEventStatus()
	v.ByFile = boot.Applied && (boot.Event == served || boot.Rotation)
	v.Rotation = hunterRotationView(table) // extension X30
	v.Origin, v.Present, v.File, v.Next, v.Base, v.FileError = table.Last, table.Present, table.File, table.Next, table.SHA, table.FileError
	if row, ok := overlay.HunterEventServed(served); ok {
		v.Served = m.hunterEventRow(row)
		v.Served.Served, v.Served.Origin, v.Served.Next = true, served == table.Last, served == table.Next
		_, kept := table.Row(served)
		v.ServedGone = !kept
	}
	for _, row := range table.Rows {
		rv := m.hunterEventRow(row)
		rv.Served, rv.Origin, rv.Next = row.ID == served, row.ID == table.Last, row.ID == table.Next
		v.Rows = append(v.Rows, rv)
	}
	if s != nil {
		v.Files, v.Pending = m.fileViews(r, s, overlay.PathHunterEvent)
	}
	return v, table, nil
}

func (m *module) renderHunterEvent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v hunterEventView, problem string) {
	p := m.page(r, c, sectionChallenges, c.T("Frontier Hunter event in service"),
		web.Crumb{Label: "Frontier Hunter", Href: "/challenges/frontier-hunter"}, web.Crumb{Label: c.T("Event in service")})
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = hunterEventConflict(c)
	}
	// The list in pages; without a requested page, the one of the form's event, otherwise
	// the one of the event the next startup will put in service.
	v.Total = len(v.Rows)
	page := pageParam(r)
	if _, asked := r.URL.Query()["page"]; !asked {
		shown := v.Next
		if id, err := strconv.ParseInt(v.Form, 10, 32); err == nil && v.Form != "" {
			shown = int32(id)
		}
		for i, row := range v.Rows {
			if row.ID == shown {
				page = i/hunterEventsPerPage + 1
			}
		}
	}
	var from, to int
	v.Pager, from, to = paginate(len(v.Rows), hunterEventsPerPage, page, func(page int) string {
		return hunterEventPath + "?page=" + strconv.Itoa(page) + "#title-events"
	})
	v.Rows = v.Rows[from:to]
	p.Data = v
	m.render(w, r, status, "hunter-event", p)
}

// hunterEventConflict is the problem of a page whose file changed since it was opened.
func hunterEventConflict(c *webadmin.Ctx) string {
	return c.T("Conflict: the file has changed since this page was opened (another tab, another account, an external tool). Nothing was written: review the differences with the current content, then reload the page.")
}

func (m *module) hunterEvent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, table, err := m.hunterEventView(r, c)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	// The form starts from the event requested by the address (a row's "Choose" link),
	// otherwise from the one the file names.
	if raw := strings.TrimSpace(r.URL.Query().Get("event")); raw != "" {
		if id, ok := wholeNumber(raw); ok {
			if _, found := table.Row(int32(id)); found {
				v.Form = itoa(id)
			}
		}
	} else if table.File != 0 {
		v.Form = itoa(int64(table.File))
	}
	m.renderHunterEvent(w, r, c, http.StatusOK, v, "")
}

func (m *module) saveHunterEvent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.overlay()
	if s == nil {
		m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
			Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the admin writes no file. The server serves the last row of challenge_mst."),
			Href: hunterEventPath, Link: c.T("The event in service")})
		return
	}
	if r.PostFormValue("mode") == "rotation" {
		m.saveHunterRotation(w, r, c, s) // extension X30, hunter_rotation.go
		return
	}
	op := r.PostFormValue("op")
	base := r.PostFormValue("base")
	form := strings.TrimSpace(r.PostFormValue("event"))
	var errs errList
	var report *overlay.Report
	// The view (the list and its rejections) is built only for a page to render: a
	// successful save redirects without it.
	render := func(status int, problem string) {
		v, _, err := m.hunterEventView(r, c)
		if err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Base, v.Form, v.Errors, v.Report = base, form, errs, report
		m.renderHunterEvent(w, r, c, status, v, problem)
	}
	actor := overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
	_, present, readErr := s.ReadFile(overlay.PathHunterEvent)
	var event int32
	summary := i18n.Encode(tr.M("Frontier Hunter event in service: back to the last row of challenge_mst"))
	if op == "origin" {
		form = ""
		if readErr != nil {
			// A file that does not read (permissions, a directory in its place): the ordinary
			// write would keep no version of it and would stop there; it is removed as is.
			removed := i18n.Encode(tr.M("Frontier Hunter event in service: back to the last row of challenge_mst (unreadable file deleted)"))
			if err := s.RemoveUnreadable(r.Context(), actor, removed, overlay.PathHunterEvent); err != nil {
				render(http.StatusConflict, c.T("The file could not be deleted (%s): remove it from the server's disk.", c.Localize(err)))
				return
			}
			seeOther(w, r, hunterEventPath+"?"+url.Values{"done": {"origin"}}.Encode())
			return
		}
		if !present {
			render(http.StatusUnprocessableEntity,
				c.T("No file chooses the event: the server already serves the last row of challenge_mst, or will serve it at the next startup."))
			return
		}
	} else {
		id, ok := wholeNumber(form)
		if !ok || id <= 0 {
			errs.add("event", c.T("The event is its id in challenge_mst, a whole number: the Id column of the list."))
			render(http.StatusUnprocessableEntity, "")
			return
		}
		event, form = int32(id), itoa(id)
		summary = i18n.Encode(tr.M("Frontier Hunter event in service: %d", id))
		if readErr != nil {
			render(http.StatusConflict, c.T("The file server/frontier_hunter.json does not read: nothing can be written to it. Delete it first with \"Back to the original event\"."))
			return
		}
	}
	change, err := s.HunterEventChange(event, base)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, err := s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	report = rep
	if rep.Blocked {
		for _, f := range rep.Files {
			if f.Blocking {
				errs = append(errs, fieldErr{Field: "event", Msg: f.After.Error})
			}
		}
		render(http.StatusUnprocessableEntity, "")
		return
	}
	if op != "save" && op != "origin" {
		render(http.StatusOK, "")
		return
	}
	results, rep, err := s.Write(r.Context(), actor, overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		if rep != nil {
			report = rep
		}
		var conflict *overlay.ConflictError
		var refused *overlay.RefusedError
		switch {
		case errors.As(err, &conflict):
			render(http.StatusConflict, hunterEventConflict(c))
		case errors.As(err, &refused):
			render(http.StatusUnprocessableEntity, dryRunRefused(c))
		default:
			m.fail(w, r, c, sectionChallenges, err)
		}
		return
	}
	code := "event"
	switch {
	case len(results) == 0:
		code = "unchanged"
	case op == "origin":
		code = "origin"
	}
	seeOther(w, r, hunterEventPath+"?"+url.Values{"done": {code}}.Encode())
}
