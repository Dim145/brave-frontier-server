package webadmin

// Admin accounts (owners only): list, creation, role, deactivation, reset, lock, sessions. Every
// write requires re-authentication (sensitive mode) and goes through the audit. "Only an admin
// creates an admin": no other route creates an account.

import (
	"errors"
	"net/http"
	"strconv"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// accountRow is a row of the account list.
type accountRow struct {
	A         *adminauth.Account
	Locked    bool
	CreatedBy string
	Self      bool
}

// accountsView is the list of accounts, with the steps that retire the initial one.
type accountsView struct {
	Rows  []accountRow
	Roles []roleWords
	// Steps replace the initial "admin" account, nil once it is disabled; InitialID is its id.
	Steps     []web.Check
	InitialID int64
	Disable   bool // the last step can be done from this session
}

// roleWords is what a role can and cannot do, in words (adminauth.Role; the matrix of rights is
// in docs/web/security.md).
type roleWords struct {
	Role     adminauth.Role
	Can, Not []i18n.Msg
}

var roles = []roleWords{
	{adminauth.RoleOwner, []i18n.Msg{tr.N("everything an editor does"), tr.N("restart the server and set the backups"), tr.N("create accounts and MCP keys, delete a player")}, nil},
	{adminauth.RoleEditor, []i18n.Msg{tr.N("give gifts, edit players, gates, missions and the shop"), tr.N("write announcements and create content"), tr.N("read the log")},
		[]i18n.Msg{tr.N("restart the server: they ask an owner"), tr.N("manage accounts, keys and backups")}},
	{adminauth.RoleViewer, []i18n.Msg{tr.N("read everything: players, content, settings")}, []i18n.Msg{tr.N("change anything")}},
}

// initialSteps returns the steps that replace the initial account.
func initialSteps(c *Ctx, rows []accountRow) (steps []web.Check, id int64) {
	other, mine := false, false
	for _, r := range rows {
		switch {
		case r.A.Disabled || r.A.Role != adminauth.RoleOwner:
		case r.A.Login == adminauth.DefaultLogin:
			id = r.A.ID
		default:
			other = true
			mine = mine || r.Self
		}
	}
	if id == 0 {
		return nil, 0
	}
	return []web.Check{
		{Label: c.T("Create your own owner account"), Note: c.T("With a name that is yours: the log then says who did what."), Href: "/accounts/new?role=owner", OK: other},
		{Label: c.T("Sign in with it"), Note: c.T("Sign out, then use the temporary password: you choose yours at once."), OK: mine},
		{Label: c.T("Disable the account \"%s\"", adminauth.DefaultLogin), Note: c.T("Its name is the first one an attacker tries. It stays in the log."), Href: "/accounts/" + strconv.FormatInt(id, 10)},
	}, id
}

func (s *Server) accounts(w http.ResponseWriter, r *http.Request, c *Ctx) {
	accs, err := adminauth.Accounts(r.Context(), s.auth.DB())
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	names := map[int64]string{}
	for _, a := range accs {
		names[a.ID] = a.Login
	}
	now := s.auth.Now().Unix()
	rows := make([]accountRow, 0, len(accs))
	for _, a := range accs {
		by := c.T("startup or command")
		if a.CreatedBy != 0 {
			by = names[a.CreatedBy]
		}
		rows = append(rows, accountRow{A: a, Locked: a.Locked(now), CreatedBy: by, Self: a.ID == c.Account.ID})
	}
	p := s.page(r, c, c.T("Admin accounts"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Admin accounts")})
	v := accountsView{Rows: rows, Roles: roles}
	v.Steps, v.InitialID = initialSteps(c, rows)
	v.Disable = len(v.Steps) > 0 && v.Steps[1].OK
	p.Lead = c.T("The people who run this server with you. Only an owner creates an account: there is no sign-up.")
	if len(v.Steps) > 0 {
		Guide(p, c.T("The initial account is still in use. Three steps replace it with yours."), web.MoodWorried)
	}
	p.Data = v
	s.render(w, r, http.StatusOK, "accounts", p)
}

// newAccountView is the creation form.
type newAccountView struct {
	Login       string
	DisplayName string
	Role        string
	Roles       []adminauth.Role
	Errors      map[string]string
}

func (s *Server) accountNew(w http.ResponseWriter, r *http.Request, c *Ctx) {
	role := string(adminauth.RoleEditor)
	if r.URL.Query().Get("role") == string(adminauth.RoleOwner) { // first step of initialSteps
		role = string(adminauth.RoleOwner)
	}
	s.renderNewAccount(w, r, c, http.StatusOK, newAccountView{Role: role, Errors: map[string]string{}})
}

func (s *Server) renderNewAccount(w http.ResponseWriter, r *http.Request, c *Ctx, status int, v newAccountView) {
	v.Roles = adminauth.Roles
	p := s.page(r, c, c.T("New account"), web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Admin accounts"), Href: "/accounts"}, web.Crumb{Label: c.T("New account")})
	p.Lead = c.T("The account receives a temporary password of 20 characters, shown only once. Its holder will have to change it at the first sign-in.")
	p.Data = v
	s.render(w, r, status, "account-new", p)
}

// createdView is the temporary password, shown only once.
type createdView struct {
	Account  *adminauth.Account
	Password string
	Reset    bool
}

func (s *Server) accountCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := newAccountView{Login: r.PostFormValue("login"), DisplayName: r.PostFormValue("display_name"),
		Role: r.PostFormValue("role"), Errors: map[string]string{}}
	acc, temp, err := s.auth.CreateAccount(r.Context(), c.Account, adminauth.NewAccount{Login: v.Login,
		DisplayName: v.DisplayName, Role: adminauth.Role(v.Role)}, c.IP)
	var fe *adminauth.FieldError
	switch {
	case errors.As(err, &fe):
		v.Errors[fe.Field] = c.Localize(fe)
		s.renderNewAccount(w, r, c, http.StatusUnprocessableEntity, v)
		return
	case errors.Is(err, adminauth.ErrForbidden):
		s.renderError(w, r, c, http.StatusForbidden, c.T("Access denied"), c.Localize(err))
		return
	case errors.Is(err, adminauth.ErrBusy):
		v.Errors["login"] = c.Localize(err)
		s.renderNewAccount(w, r, c, http.StatusServiceUnavailable, v)
		return
	case err != nil:
		s.fail(w, r, c, err)
		return
	}
	p := s.page(r, c, c.T("Account created"), web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Admin accounts"), Href: "/accounts"}, web.Crumb{Label: acc.Login})
	p.Data = createdView{Account: acc, Password: temp}
	s.render(w, r, http.StatusOK, "account-password", p)
}

// accountView is the page of an account.
type accountView struct {
	A         *adminauth.Account
	Self      bool
	Locked    bool
	CreatedBy string
	Sessions  []sessionRow
	Roles     []adminauth.Role
	Now       int64
}

func (s *Server) loadAccount(w http.ResponseWriter, r *http.Request, c *Ctx) (*adminauth.Account, bool) {
	id, ok := idParam(r, "id")
	if !ok {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Account not found"), c.T("This account does not exist."))
		return nil, false
	}
	acc, err := adminauth.AccountByID(r.Context(), s.auth.DB(), id)
	if err != nil {
		s.fail(w, r, c, err)
		return nil, false
	}
	if acc == nil {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Account not found"), c.T("This account does not exist."))
		return nil, false
	}
	return acc, true
}

func (s *Server) accountShow(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	s.renderAccount(w, r, c, http.StatusOK, acc, "")
}

func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, c *Ctx, status int, acc *adminauth.Account, problem string) {
	ctx := r.Context()
	sessions, err := adminauth.SessionsOf(ctx, s.auth.DB(), acc.ID)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	by := c.T("startup or command")
	if acc.CreatedBy != 0 {
		if creator, err := adminauth.AccountByID(ctx, s.auth.DB(), acc.CreatedBy); err == nil && creator != nil {
			by = creator.Login
		}
	}
	now := s.auth.Now().Unix()
	p := s.page(r, c, acc.Login, web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Admin accounts"), Href: "/accounts"}, web.Crumb{Label: acc.Login})
	p.Lead = c.T("What this account may do, where it is signed in, and how to help its holder back in.")
	p.Problem = problem
	p.Data = accountView{A: acc, Self: acc.ID == c.Account.ID, Locked: acc.Locked(now), CreatedBy: by,
		Sessions: sessionRows(sessions), Roles: adminauth.Roles, Now: now}
	s.render(w, r, status, "account", p)
}

// accountResult is what follows an action on an account (back to its page, or the page with
// the rejection).
func (s *Server) accountResult(w http.ResponseWriter, r *http.Request, c *Ctx, acc *adminauth.Account, err error, ok string) {
	switch {
	case err == nil:
		redirect(w, r, "/accounts/"+strconv.FormatInt(acc.ID, 10)+"?ok="+ok)
	case errors.Is(err, adminauth.ErrLastOwner), errors.Is(err, adminauth.ErrSelf), errors.Is(err, adminauth.ErrSelfReset),
		errors.Is(err, adminauth.ErrRoleInvalid), errors.Is(err, adminauth.ErrForbidden), errors.Is(err, adminauth.ErrBusy):
		if fresh, ferr := adminauth.AccountByID(r.Context(), s.auth.DB(), acc.ID); ferr == nil && fresh != nil {
			acc = fresh
		}
		s.renderAccount(w, r, c, http.StatusUnprocessableEntity, acc, c.Localize(err))
	case errors.Is(err, adminauth.ErrNoAccount):
		s.renderError(w, r, c, http.StatusNotFound, c.T("Account not found"), c.T("This account does not exist."))
	default:
		s.fail(w, r, c, err)
	}
}

func (s *Server) accountRole(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	err := s.auth.SetRole(r.Context(), c.Account, acc.ID, adminauth.Role(r.PostFormValue("role")), c.IP)
	s.accountResult(w, r, c, acc, err, "role")
}

func (s *Server) accountDisable(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	s.accountResult(w, r, c, acc, s.auth.SetDisabled(r.Context(), c.Account, acc.ID, true, c.IP), "deactivated")
}

func (s *Server) accountEnable(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	s.accountResult(w, r, c, acc, s.auth.SetDisabled(r.Context(), c.Account, acc.ID, false, c.IP), "reactive")
}

func (s *Server) accountUnlock(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	s.accountResult(w, r, c, acc, s.auth.Unlock(r.Context(), c.Account, acc.ID, c.IP), "unlocked")
}

func (s *Server) accountSessionsClose(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	_, err := s.auth.RevokeAllSessions(r.Context(), c.Account, acc.ID, c.IP)
	if err == nil && acc.ID == c.Account.ID {
		s.clearSessionCookie(w, c)
		redirect(w, r, "/login?ok=sessions-closed")
		return
	}
	s.accountResult(w, r, c, acc, err, "sessions-closed")
}

// accountTOTPDisable lets an owner remove two-factor authentication from an account (lost
// device).
func (s *Server) accountTOTPDisable(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	err := s.auth.DisableTOTP(r.Context(), c.Account, acc.ID, c.IP)
	if errors.Is(err, adminauth.ErrNoTOTP) {
		s.renderAccount(w, r, c, http.StatusUnprocessableEntity, acc, c.Localize(err))
		return
	}
	s.accountResult(w, r, c, acc, err, "two-factor")
}

func (s *Server) accountReset(w http.ResponseWriter, r *http.Request, c *Ctx) {
	acc, ok := s.loadAccount(w, r, c)
	if !ok {
		return
	}
	temp, err := s.auth.ResetPassword(r.Context(), c.Account, acc.ID, c.IP)
	if err != nil {
		s.accountResult(w, r, c, acc, err, "")
		return
	}
	p := s.page(r, c, c.T("Temporary password"), web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Admin accounts"), Href: "/accounts"}, web.Crumb{Label: acc.Login})
	p.Data = createdView{Account: acc, Password: temp, Reset: true}
	s.render(w, r, http.StatusOK, "account-password", p)
}
