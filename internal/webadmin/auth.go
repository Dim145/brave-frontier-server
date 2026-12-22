package webadmin

// Login, logout, password change (forced on first access) and re-authentication
// (sensitive mode of 10 minutes).

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/web"
)

// loginView is the login page.
type loginView struct {
	Login    string
	Next     string
	Error    string
	Insecure bool
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if c.Account != nil {
		if c.Account.MustChange {
			redirect(w, r, "/password")
			return
		}
		to := safeNext(r.URL.Query().Get("next"))
		if to == "" {
			to = "/"
		}
		redirect(w, r, to)
		return
	}
	s.renderLogin(w, r, c, http.StatusOK, loginView{Next: safeNext(r.URL.Query().Get("next"))})
}

func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, c *Ctx, status int, v loginView) {
	p := s.page(r, c, c.T("Sign in"))
	v.Insecure = !c.Secure()
	if v.Insecure {
		p.Banners = append(p.Banners, web.Banner{Kind: "err",
			Text: c.T("Unencrypted connection outside the local loopback: sign-in is refused. Go through an SSH tunnel (http://127.0.0.1:…) or through HTTPS.")})
	}
	p.Data = v
	s.render(w, r, status, "login", p)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := loginView{Login: r.PostFormValue("login"), Next: safeNext(r.PostFormValue("next"))}
	if len(v.Login) > 64 {
		v.Login = v.Login[:64]
	}
	v.Login = strings.ToValidUTF8(v.Login, "") // bytes that are no text: PostgreSQL refuses them
	if !c.Secure() {
		s.renderLogin(w, r, c, http.StatusForbidden, v)
		return
	}
	res, err := s.auth.Login(r.Context(), r.PostFormValue("login"), r.PostFormValue("password"), c.IP, r.UserAgent())
	var rate *adminauth.RateLimitError
	switch {
	case errors.As(err, &rate):
		w.Header().Set("Retry-After", strconv.Itoa(int((rate.RetryAfter+time.Second-1)/time.Second)))
		v.Error = c.Localize(rate)
		s.renderLogin(w, r, c, http.StatusTooManyRequests, v)
		return
	case errors.Is(err, adminauth.ErrBusy):
		w.Header().Set("Retry-After", "2")
		v.Error = c.Localize(err)
		s.renderLogin(w, r, c, http.StatusServiceUnavailable, v)
		return
	case errors.Is(err, adminauth.ErrBadCredentials):
		v.Error = c.Localize(err)
		s.renderLogin(w, r, c, http.StatusUnauthorized, v)
		return
	case err != nil:
		s.fail(w, r, c, err)
		return
	}
	if res.Ticket != "" {
		// Two-factor authentication: the password is accepted, no session is opened before the
		// code. The ticket (5 minutes, 5 attempts) is carried only by this form.
		s.renderLoginCode(w, r, c, http.StatusOK, loginCodeView{Ticket: res.Ticket, Next: v.Next})
		return
	}
	s.finishLogin(w, r, c, res, v.Next)
}

// finishLogin sets the cookie of the new session, then moves on (forced change, requested
// page, dashboard).
func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, c *Ctx, res *adminauth.LoginResult, next string) {
	// A session already open in this browser is replaced.
	if c.Session != nil {
		_ = s.auth.Logout(r.Context(), c.Account, c.Session, c.IP)
	}
	s.setSessionCookie(w, c, res.Token)
	switch {
	case res.Account.MustChange:
		redirect(w, r, "/password")
	case next != "":
		redirect(w, r, next)
	default:
		redirect(w, r, "/")
	}
}

// loginCodeView is the second step of the login (two-factor code).
type loginCodeView struct {
	Ticket string
	Next   string
	Error  string
}

func (s *Server) renderLoginCode(w http.ResponseWriter, r *http.Request, c *Ctx, status int, v loginCodeView) {
	p := s.page(r, c, c.T("Two-factor authentication"))
	p.Data = v
	s.render(w, r, status, "login-code", p)
}

// loginCodePost handles the two-factor code (or a recovery code) after the password.
func (s *Server) loginCodePost(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := loginCodeView{Ticket: r.PostFormValue("ticket"), Next: safeNext(r.PostFormValue("next"))}
	if !c.Secure() {
		s.renderLogin(w, r, c, http.StatusForbidden, loginView{Next: v.Next})
		return
	}
	res, err := s.auth.LoginCode(r.Context(), v.Ticket, r.PostFormValue("code"), c.IP, r.UserAgent())
	var rate *adminauth.RateLimitError
	switch {
	case errors.As(err, &rate):
		w.Header().Set("Retry-After", strconv.Itoa(int((rate.RetryAfter+time.Second-1)/time.Second)))
		s.renderLogin(w, r, c, http.StatusTooManyRequests, loginView{Next: v.Next, Error: c.Localize(rate)})
	case errors.Is(err, adminauth.ErrTicket):
		s.renderLogin(w, r, c, http.StatusUnauthorized, loginView{Next: v.Next, Error: c.Localize(err)})
	case errors.Is(err, adminauth.ErrBadCode):
		v.Error = c.Localize(err)
		s.renderLoginCode(w, r, c, http.StatusUnauthorized, v)
	case err != nil:
		s.fail(w, r, c, err)
	default:
		s.finishLogin(w, r, c, res, v.Next)
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if err := s.auth.Logout(r.Context(), c.Account, c.Session, c.IP); err != nil {
		s.fail(w, r, c, err)
		return
	}
	if c.Session != nil {
		s.kept.forget(c.Session.ID)
	}
	s.clearSessionCookie(w, c)
	redirect(w, r, "/login?ok=signed-out")
}

// passwordView is the password change.
type passwordView struct {
	Forced bool // temporary password: change required, page without menu
	Fresh  bool // password entered less than 10 minutes ago: the current one is not asked again
	TOTP   bool // two-factor account: the code is asked along with the current password
	Login  string
	Errors map[string]string
	MinLen int
}

func (s *Server) passwordView(c *Ctx) passwordView {
	return passwordView{Forced: c.Account.MustChange, Fresh: c.Session.Fresh(s.auth.Now()), TOTP: c.Account.HasTOTP(), Login: c.Account.Login,
		Errors: map[string]string{}, MinLen: adminauth.PasswordMinLen}
}

func (s *Server) passwordPage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.renderPassword(w, r, c, http.StatusOK, s.passwordView(c))
}

func (s *Server) renderPassword(w http.ResponseWriter, r *http.Request, c *Ctx, status int, v passwordView) {
	p := s.page(r, c, c.T("Password"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Password")})
	p.Lead = c.T("Changing your password closes your other sessions.")
	p.Data = v
	s.render(w, r, status, "password", p)
}

func (s *Server) passwordPost(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := s.passwordView(c)
	token, err := s.auth.ChangePassword(r.Context(), c.Account, c.Session, adminauth.PasswordChange{
		Current: r.PostFormValue("current"), Code: r.PostFormValue("code"), New: r.PostFormValue("new"),
		Confirm: r.PostFormValue("confirm")}, c.IP)
	var fe *adminauth.FieldError
	var rate *adminauth.RateLimitError
	switch {
	case errors.As(err, &fe):
		v.Errors[fe.Field] = c.Localize(fe)
		s.renderPassword(w, r, c, http.StatusUnprocessableEntity, v)
		return
	case errors.As(err, &rate):
		w.Header().Set("Retry-After", strconv.Itoa(int(rate.RetryAfter.Seconds())+1))
		v.Errors["current"] = c.Localize(rate)
		s.renderPassword(w, r, c, http.StatusTooManyRequests, v)
		return
	case errors.Is(err, adminauth.ErrBusy):
		v.Errors["new"] = c.Localize(err)
		s.renderPassword(w, r, c, http.StatusServiceUnavailable, v)
		return
	case err != nil:
		s.fail(w, r, c, err)
		return
	}
	s.setSessionCookie(w, c, token)
	redirect(w, r, "/?ok=password")
}

// reauthView is the re-authentication.
type reauthView struct {
	Next   string
	Posted bool   // a form was sent, and not carried out
	KeptID string // the form this request for the password keeps (kept_post.go); "": none
	Kept   bool   // it still waits: it is shown again after the password
	Error  string
	Login  string
	TOTP   bool // two-factor account: the code is asked too
}

// Cancel is where Cancel leads: the page of the form, or home. A sensitive page opened by a
// link (not Posted) would ask for the password again.
func (v reauthView) Cancel() string {
	if v.Posted && v.Next != "" {
		return v.Next
	}
	return "/"
}

func (s *Server) reauthPage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	p := s.page(r, c, c.T("Confirm your identity"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Confirm your identity")})
	p.Lead = c.T("This action is sensitive: re-enter your password. You will not have to do it again for 10 minutes.")
	v := reauthView{Next: safeNext(r.URL.Query().Get("next")), Posted: r.URL.Query().Get("posted") == "1", KeptID: r.URL.Query().Get("kept"),
		Login: c.Account.Login, TOTP: c.Account.HasTOTP()}
	v.Kept = s.kept.find(c, v.KeptID, s.auth.Now(), false) != nil
	p.Data = v
	s.render(w, r, http.StatusOK, "reauth", p)
}

func (s *Server) reauthPost(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := reauthView{Next: safeNext(r.PostFormValue("next")), Posted: r.PostFormValue("posted") == "1", KeptID: r.PostFormValue("kept"),
		Login: c.Account.Login, TOTP: c.Account.HasTOTP()}
	v.Kept = s.kept.find(c, v.KeptID, s.auth.Now(), false) != nil
	token, err := s.auth.Reauthenticate(r.Context(), c.Account, c.Session, r.PostFormValue("password"), r.PostFormValue("code"), c.IP)
	var rate *adminauth.RateLimitError
	status := http.StatusUnauthorized
	switch {
	case errors.As(err, &rate):
		w.Header().Set("Retry-After", strconv.Itoa(int(rate.RetryAfter.Seconds())+1))
		status = http.StatusTooManyRequests
		v.Error = c.Localize(rate)
	case errors.Is(err, adminauth.ErrWrongPassword), errors.Is(err, adminauth.ErrWrongPasswordOrCode),
		errors.Is(err, adminauth.ErrLocked), errors.Is(err, adminauth.ErrBusy):
		v.Error = c.Localize(err)
		if errors.Is(err, adminauth.ErrBusy) {
			status = http.StatusServiceUnavailable
		}
	case err != nil:
		s.fail(w, r, c, err)
		return
	default:
		s.setSessionCookie(w, c, token)
		to := v.Next
		if to == "" {
			to = "/"
		}
		if v.KeptID != "" { // gone since: that page says so
			to = "/reauth/resume?kept=" + url.QueryEscape(v.KeptID)
		}
		redirect(w, r, to)
		return
	}
	p := s.page(r, c, c.T("Confirm your identity"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Confirm your identity")})
	p.Lead = c.T("This action is sensitive: re-enter your password. You will not have to do it again for 10 minutes.")
	p.Data = v
	s.render(w, r, status, "reauth", p)
}
