package overlayui

// Scheduled changes (extension X31, docs/web/overlay.md § "Scheduled changes"):
//
//	GET  /overlay/schedule/{token}         give a date to a change checked as a dry run
//	POST /overlay/schedule/{token}         schedule it (content.write; the restart: owner)
//	GET  /overlay/scheduled                the changes waiting, the last ones done
//	POST /overlay/scheduled/{id}/cancel    cancel a change still waiting (content.write)
//
// The preview of every form links to the first page when its change can be written (the
// shared component c-schedule, on overlay.Report.Token).

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// localLayout is the value of a datetime-local field, in server time.
const localLayout = "2006-01-02T15:04"

// scheduleFile is a file of the change to schedule.
type scheduleFile struct {
	Path   string
	Delete bool
	Boot   bool // read at startup
}

type scheduleView struct {
	Tabs  []tab
	Token string
	Files []scheduleFile
	// Others: the changes already waiting on these files.
	Others []overlay.ScheduledChange
	// Gone: the dry run is no longer kept.
	Gone bool
	// Boot: a file is read at startup; CanRestart: the restart can be asked (BF_WEB_RESTART and
	// an owner).
	Boot       bool
	CanRestart bool
	// The form.
	Label, At, Until string
	Restart          bool
}

type scheduledView struct {
	Tabs     []tab
	Pending  []overlay.ScheduledChange
	Past     []overlay.ScheduledChange
	CanWrite bool
}

func (m *module) mountSchedule(mux *webadmin.Mux) {
	mux.Page("/overlay/schedule/{token}", adminauth.PermContentWrite, m.schedulePage)
	mux.Action("/overlay/schedule/{token}", adminauth.PermContentWrite, m.schedule)
	mux.Page("/overlay/scheduled", adminauth.PermView, m.scheduledPage)
	mux.Action("/overlay/scheduled/{id}/cancel", adminauth.PermContentWrite, m.cancelScheduled)
}

// scheduleData builds the page of a dry run.
func (m *module) scheduleData(r *http.Request, c *webadmin.Ctx, token string) (scheduleView, error) {
	now := m.now()
	v := scheduleView{Tabs: m.tabs(c, "/overlay/scheduled"), Token: token,
		At: now.In(gme.LocalZone()).Add(24 * time.Hour).Truncate(time.Hour).Format(localLayout)}
	changes, ok := m.s.Draft(token)
	if !ok {
		v.Gone = true
		return v, nil
	}
	var paths []string
	for _, ch := range changes {
		spec, _ := overlay.Lookup(ch.Path)
		f := scheduleFile{Path: ch.Path, Delete: ch.Delete, Boot: spec.Kind.Apply == overlay.ApplyBoot}
		v.Files = append(v.Files, f)
		v.Boot = v.Boot || f.Boot
		paths = append(paths, ch.Path)
	}
	v.CanRestart = v.Boot && m.s.RestartEnabled() && c.Account.Can(adminauth.PermRestart)
	pending, _, err := m.s.ScheduledChanges(r.Context())
	if err != nil {
		return v, err
	}
	for _, p := range pending {
		if slices.ContainsFunc(p.Paths, func(x string) bool { return slices.Contains(paths, x) }) {
			v.Others = append(v.Others, p)
		}
	}
	return v, nil
}

func (m *module) now() time.Time {
	if m.cfg.Now != nil {
		return m.cfg.Now()
	}
	return time.Now()
}

func (m *module) schedulePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v, err := m.scheduleData(r, c, r.PathValue("token"))
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderSchedule(w, r, c, v, http.StatusOK, "")
}

func (m *module) renderSchedule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v scheduleView, status int, problem string) {
	p := m.page(r, c, c.T("Schedule a change"), web.Crumb{Label: c.T("Scheduled changes"), Href: "/overlay/scheduled"},
		web.Crumb{Label: c.T("Schedule a change")})
	p.Lead = c.T("The server writes this change at the date you give, on your behalf: version, line in the log and verdict, as for a write by hand. If a file changed in the meantime, or if the server would then reject the change, nothing is written and the change shows as failed in \"Coming up\" on the dashboard.")
	if v.Gone && problem == "" {
		problem = c.Localize(overlay.ErrDraftGone)
		if status == http.StatusOK {
			status = http.StatusGone
		}
	}
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "schedule", p)
}

// parseLocal reads a datetime-local field in server time; "" gives the zero time.
func parseLocal(text string) (time.Time, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return time.Time{}, true
	}
	at, err := time.ParseInLocation(localLayout, text, gme.LocalZone())
	return at, err == nil
}

func (m *module) schedule(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	token := r.PathValue("token")
	v, err := m.scheduleData(r, c, token)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Label, v.At, v.Until = r.PostFormValue("label"), r.PostFormValue("at"), r.PostFormValue("until")
	v.Restart = r.PostFormValue("restart") == "1"
	if v.Gone {
		m.renderSchedule(w, r, c, v, http.StatusGone, "")
		return
	}
	at, okAt := parseLocal(v.At)
	until, okUntil := parseLocal(v.Until)
	switch {
	case !okAt || at.IsZero():
		m.renderSchedule(w, r, c, v, http.StatusUnprocessableEntity, c.T("The date of the change is a date and a time, in server time."))
		return
	case !okUntil:
		m.renderSchedule(w, r, c, v, http.StatusUnprocessableEntity, c.T("The date of the return is a date and a time, in server time, or nothing."))
		return
	case v.Restart && !v.CanRestart:
		m.renderSchedule(w, r, c, v, http.StatusForbidden, c.T("Only an owner can ask for a restart, when BF_WEB_RESTART=true."))
		return
	}
	// A restart asks for the password again, as on the "Restart" page (the dry run stays kept).
	if v.Restart && !m.mux.Reauth(w, r, c) {
		return
	}
	if _, _, err := m.s.Schedule(r.Context(), actorOf(c), token, at, until, v.Label, v.Restart); err != nil {
		if errors.Is(err, overlay.ErrDraftGone) {
			v.Gone = true
		}
		m.renderSchedule(w, r, c, v, http.StatusUnprocessableEntity, c.Localize(err))
		return
	}
	http.Redirect(w, r, "/overlay/scheduled?done=scheduled", http.StatusSeeOther)
}

func (m *module) scheduledPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	pending, past, err := m.s.ScheduledChanges(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Scheduled changes"), web.Crumb{Label: c.T("Scheduled changes")})
	p.Lead = c.T("A change checked in any form of the admin can wait for its date. The server writes it then, on behalf of whoever scheduled it.")
	p.Data = scheduledView{Tabs: m.tabs(c, "/overlay/scheduled"), Pending: pending, Past: past,
		CanWrite: c.Account.Can(adminauth.PermContentWrite)}
	m.render(w, r, http.StatusOK, "scheduled", p)
}

func (m *module) cancelScheduled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		m.notFound(w, r, c, c.T("No scheduled change has this number."))
		return
	}
	if err := m.s.CancelScheduled(r.Context(), actorOf(c), id); err != nil {
		if errors.Is(err, overlay.ErrScheduleState) {
			pending, past, lerr := m.s.ScheduledChanges(r.Context())
			if lerr != nil {
				m.fail(w, r, c, lerr)
				return
			}
			p := m.page(r, c, c.T("Scheduled changes"), web.Crumb{Label: c.T("Scheduled changes")})
			p.Problem = c.Localize(err)
			p.Data = scheduledView{Tabs: m.tabs(c, "/overlay/scheduled"), Pending: pending, Past: past,
				CanWrite: c.Account.Can(adminauth.PermContentWrite)}
			m.render(w, r, http.StatusConflict, "scheduled", p)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/overlay/scheduled?done=cancelled", http.StatusSeeOther)
}

// upcoming gives the dashboard's "Coming up" lines: the changes waiting, and those that failed
// in the last 14 days.
func (m *module) upcoming(ctx context.Context, now time.Time) []webadmin.Upcoming {
	if !m.s.Enabled() {
		return nil
	}
	list, err := m.s.ScheduledUpcoming(ctx, now.Add(webadmin.UpcomingDays*24*time.Hour))
	if err != nil {
		m.log.Warn("overlay: scheduled changes for the dashboard", "error", err)
		return nil
	}
	var out []webadmin.Upcoming
	for _, c := range list {
		if c.State == overlay.ScheduleFailed {
			out = append(out, webadmin.Upcoming{Warn: true, Href: "/overlay/scheduled",
				Text: tr.M("The scheduled change \"%s\" was not written: %s", c.Title(), c.ErrorMsg())})
			continue
		}
		text := tr.M("Scheduled change \"%s\" (%s)", c.Title(), strings.Join(c.Paths, ", "))
		if c.UndoOf != 0 {
			text = tr.M("Back to the content before \"%s\" (%s)", c.Title(), strings.Join(c.Paths, ", "))
		}
		out = append(out, webadmin.Upcoming{At: c.At, Icon: "timer", Href: "/overlay/scheduled", Text: text})
	}
	return out
}
