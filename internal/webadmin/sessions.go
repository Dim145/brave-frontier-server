package webadmin

// Open sessions: everyone sees and closes their own; an owner, everyone's.
// "Sign out everywhere" closes all the account's sessions, this one included.

import (
	"errors"
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// sessionsView is the list of sessions.
type sessionsView struct {
	Sessions  []sessionRow
	CurrentID int64
	All       bool // owner: all sessions
	Now       int64
}

// sessionRow is a session, with its device and its place in words.
type sessionRow struct {
	*adminauth.Session
	Device, Place i18n.Msg
}

func sessionRows(list []*adminauth.Session) []sessionRow {
	out := make([]sessionRow, 0, len(list))
	for _, x := range list {
		out = append(out, sessionRow{x, device(x.UserAgent), sessionPlace(x.IP)})
	}
	return out
}

func (s *Server) sessions(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := sessionsView{CurrentID: c.Session.ID, All: c.Account.Can(adminauth.PermAccounts), Now: s.auth.Now().Unix()}
	var err error
	var list []*adminauth.Session
	if v.All {
		list, err = adminauth.AllSessions(r.Context(), s.auth.DB())
	} else {
		list, err = adminauth.SessionsOf(r.Context(), s.auth.DB(), c.Account.ID)
	}
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	v.Sessions = sessionRows(list)
	p := s.page(r, c, c.T("Sessions"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Sessions")})
	p.Lead = c.T("The browsers signed in to the admin. Close the one you do not recognise.")
	Guide(p, c.T("You see a device that is not yours? Close it, then change your password."), web.MoodNeutral)
	p.Data = v
	s.render(w, r, http.StatusOK, "sessions", p)
}

func (s *Server) sessionClose(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, ok := idParam(r, "id")
	if !ok {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Session not found"), c.T("This session does not exist."))
		return
	}
	err := s.auth.RevokeSession(r.Context(), c.Account, id, c.IP)
	switch {
	case errors.Is(err, adminauth.ErrNoSession):
		s.renderError(w, r, c, http.StatusNotFound, c.T("Session not found"), c.T("This session no longer exists."))
	case errors.Is(err, adminauth.ErrForbidden):
		s.renderError(w, r, c, http.StatusForbidden, c.T("Access denied"), c.T("You can only close your own sessions."))
	case err != nil:
		s.fail(w, r, c, err)
	case id == c.Session.ID:
		s.clearSessionCookie(w, c)
		redirect(w, r, "/login?ok=signed-out")
	default:
		redirect(w, r, "/sessions?ok=session-closed")
	}
}

func (s *Server) sessionsCloseAll(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if _, err := s.auth.RevokeAllSessions(r.Context(), c.Account, c.Account.ID, c.IP); err != nil {
		s.fail(w, r, c, err)
		return
	}
	s.clearSessionCookie(w, c)
	redirect(w, r, "/login?ok=sessions-closed")
}
