package overlayui

// "Going live" (GET /restart): the changes that wait for a restart, in words, what the restart
// does to the players, then one button. An account that may not restart asks an owner instead;
// the request shows here and in the "To do" list (docs/web/overlay.md § "Going live").

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// changesView is a difference in words, for the block "ov-changes".
type changesView struct {
	overlay.Changes
	Text    string // "2 changed, 1 added"
	Unknown bool   // the content before is not kept
}

func changesOf(c *webadmin.Ctx, ch overlay.Changes, unknown bool) changesView {
	var parts []string
	for _, p := range []struct {
		n    int
		text i18n.Msg
	}{{ch.Changed, tr.M("%d changed", ch.Changed)}, {ch.Added, tr.M("%d added", ch.Added)}, {ch.Removed, tr.M("%d removed", ch.Removed)}} {
		if p.n > 0 {
			parts = append(parts, c.Text(p.text))
		}
	}
	return changesView{Changes: ch, Text: strings.Join(parts, ", "), Unknown: unknown || ch.Opaque}
}

// change is a file that waits for a restart.
type change struct {
	diag.LiveChange
	Label   i18n.Msg
	Why     string
	URL     string
	At      int64
	Key     string // notch of the effect scale
	Verdict overlay.Verdict
	Outside bool // written outside the admin
	Diff    changesView
	// Back is the version that undoes the change, 0 without one.
	Back int64
}

type request struct {
	overlay.RestartRequest
	Mine bool
}

type restartView struct {
	Tabs       []tab
	Enabled    bool
	CanRestart bool
	CanAsk     bool
	Changes    []change
	// Shown are the changes named one by one, Texts the files of server/client_texts/ that wait,
	// folded when there are many.
	Shown, Texts []change
	Sessions     int
	Requests     []request
	// Mine is the request of this account that waits, Answer the last one answered.
	Mine, Answer *overlay.RestartRequest
	NoteMax      int
	Note         string // a refused request keeps its text
	// Blocked: the server would not start with a waiting file. Rejected: it would ignore one.
	Blocked, Rejected []change
	// MoreRejected counts the refused files of server/client_texts/ past the first ones.
	MoreRejected int
	Done         bool
}

func (m *module) restartData(r *http.Request, c *webadmin.Ctx) (restartView, error) {
	v := restartView{Tabs: m.tabs(c, "/restart"), Enabled: m.s.RestartEnabled(), NoteMax: overlay.RequestNoteMax,
		CanRestart: c.Account.Can(adminauth.PermRestart), Sessions: m.s.GameSessions()}
	if !m.s.Enabled() {
		return v, nil
	}
	ctx := r.Context()
	live, err := m.cfg.Diag.GoingLive(ctx, m.now())
	if err != nil {
		return v, err
	}
	texts := 0 // refused files of server/client_texts/
	for _, l := range live.Changes {
		p := l.Pending
		x := change{LiveChange: l, Label: p.State.Spec.Label, URL: fileURL(l.Path), Verdict: p.State.Verdict, Outside: p.State.External, At: p.At,
			Key:  notch(l.Effect.Effect),
			Diff: changesOf(c, p.Changes, !p.BeforeKnown)}
		if p.Why != "" {
			x.Why = c.Text(overlay.Version{}.ReasonOr(p.Why))
		}
		if n := len(p.Writes); n > 0 && !p.State.External {
			versions, err := m.s.Versions(ctx, l.Path, 0)
			if err != nil {
				return v, err
			}
			for _, old := range versions {
				if old.SHA == p.State.BootSHA && !old.Deleted() {
					x.Back = old.ID
					break
				}
			}
		}
		switch {
		case x.Verdict.BootError != "":
			v.Blocked = append(v.Blocked, x)
		case x.Verdict.Refused():
			if overlay.IsClientTextsDict(l.Path) {
				if texts++; texts > overlay.FoldClientTexts {
					v.MoreRejected++
					break
				}
			}
			v.Rejected = append(v.Rejected, x)
		}
		v.Changes = append(v.Changes, x)
	}
	for _, x := range v.Changes {
		if overlay.IsClientTextsDict(x.Path) {
			v.Texts = append(v.Texts, x)
		} else {
			v.Shown = append(v.Shown, x)
		}
	}
	if len(v.Texts) <= overlay.FoldClientTexts {
		v.Shown, v.Texts = v.Changes, nil
	}
	list, err := m.s.RestartRequests(ctx)
	if err != nil {
		return v, err
	}
	for i, q := range list {
		mine := q.CreatedBy == c.Account.ID
		if mine {
			v.Mine = &list[i]
		}
		v.Requests = append(v.Requests, request{q, mine})
	}
	if v.Answer, err = m.s.AnsweredRequest(ctx, c.Account.ID); err != nil {
		return v, err
	}
	v.CanAsk = !v.CanRestart && c.Account.Can(adminauth.PermContentWrite) && v.Mine == nil && len(v.Changes) > 0
	return v, nil
}

func (m *module) restartPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.renderRestart(w, r, c, http.StatusOK, "", "")
}

// renderRestart shows the page; note: the text of a refused request.
func (m *module) renderRestart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, problem, note string) {
	v, err := m.restartData(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Note = note
	p := m.livePage(r, c, v)
	if problem != "" {
		p.Problem = problem
	}
	m.render(w, r, status, "restart", p)
}

func (m *module) livePage(r *http.Request, c *webadmin.Ctx, v restartView) *web.Page {
	p := m.page(r, c, c.T("Going live"))
	p.Path = "/restart"
	p.Crumbs = []web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Going live")}}
	p.Lead = c.T("Some changes reach the players only when the server starts again. Here are those that wait, and what a restart does.")
	switch {
	case v.Done:
		webadmin.NoGuide(p)
	case len(v.Blocked) > 0:
		webadmin.Guide(p, c.T("Do not restart yet: the server would not start again with one of these files. Fix it first."), web.MoodWorried)
	case len(v.Changes) == 0:
		webadmin.Guide(p, c.T("Nothing waits: the players already have everything you saved."), web.MoodHappy)
	case v.Sessions > 0:
		webadmin.Guide(p, c.T("Someone is playing right now. Read what they would lose before you restart."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("Nobody is in the game: it is a good moment to restart."), web.MoodHappy)
	}
	p.Data = v
	return p
}

func (m *module) restart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if !m.s.RestartEnabled() {
		m.renderRestart(w, r, c, http.StatusForbidden, c.T("Restart from the admin is disabled: BF_WEB_RESTART=true enables it."), "")
		return
	}
	v, err := m.restartData(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var pending []string
	for _, f := range v.Changes {
		pending = append(pending, f.Path)
	}
	slices.Sort(pending)
	if err := m.s.Restart(r.Context(), actorOf(c), pending); err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Done = true
	p := m.livePage(r, c, v)
	p.Notice = c.T("Restart requested: the server shuts down cleanly, then Docker starts it again. Reload the page in a few seconds.")
	m.render(w, r, http.StatusOK, "restart", p)
}

// askRestart records the request of an account that may not restart.
func (m *module) askRestart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	note := r.PostFormValue("note")
	_, err := m.s.RequestRestart(r.Context(), actorOf(c), note)
	m.requestDone(w, r, c, err, note, "asked")
}

func (m *module) declineRestart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, _ := idParam(r, "id")
	m.requestDone(w, r, c, m.s.DeclineRestart(r.Context(), actorOf(c), id, r.PostFormValue("reason")), "", "declined")
}

func (m *module) withdrawRestart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, _ := idParam(r, "id")
	m.requestDone(w, r, c, m.s.WithdrawRestart(r.Context(), actorOf(c), id), "", "withdrawn")
}

func (m *module) requestDone(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error, note, code string) {
	var known *i18n.Error
	switch {
	case err == nil:
		http.Redirect(w, r, "/restart?done="+code, http.StatusSeeOther)
	case errors.As(err, &known):
		m.renderRestart(w, r, c, http.StatusConflict, c.Localize(err), note)
	default:
		m.fail(w, r, c, err)
	}
}
