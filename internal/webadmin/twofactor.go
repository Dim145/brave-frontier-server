package webadmin

// Two-factor authentication of the signed-in account (batch W14, docs/web/security.md): state,
// enrollment (secret shown as a QR code, in Base32 and as an otpauth:// address, confirmed by a
// code), recovery codes (shown once, regenerable), disabling. Every write is in sensitive mode:
// a stolen session can neither enroll its own device nor remove the holder's. With
// BF_WEB_ADMIN_REQUIRE_TOTP, these pages are the only ones served as long as the account has no
// two-factor authentication.

import (
	"errors"
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/web"
)

// totpIssuer is the name shown by the authenticator app.
const totpIssuer = "Brave Frontier admin"

// twoFactorView is the "Two-factor authentication" page.
type twoFactorView struct {
	Login     string
	Enabled   bool
	Required  bool     // BF_WEB_ADMIN_REQUIRE_TOTP: to enable before any other page
	Pending   bool     // an enrollment has started
	Secret    string   // enrollment in progress: the proposed secret, in groups of four
	URI       string   // enrollment in progress: the otpauth:// address
	QR        *qrCode  // enrollment in progress: the QR code of URI (nil: key and address only)
	CodesLeft int64    // recovery codes still usable
	Codes     []string // recovery codes, shown only once
	Error     string
}

func (s *Server) twoFactorView(r *http.Request, c *Ctx) (twoFactorView, error) {
	v := twoFactorView{Login: c.Account.Login, Enabled: c.Account.HasTOTP(),
		Required: s.cfg.RequireTOTP && !c.Account.HasTOTP()}
	if v.Enabled {
		left, err := adminauth.RecoveryCodesLeft(r.Context(), s.auth.DB(), c.Account.ID)
		if err != nil {
			return v, err
		}
		v.CodesLeft = left
		return v, nil
	}
	if secret := s.auth.PendingTOTP(c.Account); secret != "" {
		v.Pending = true
		// The secret is only shown in sensitive mode (password re-entered less than 10 minutes
		// ago); otherwise the enrollment starts over, with a new secret.
		if c.Session.Fresh(s.auth.Now()) {
			v.Secret = adminauth.GroupSecret(secret)
			v.URI = adminauth.TOTPURI(totpIssuer, c.Account.Login, secret)
			v.QR, _ = newQRCode(v.URI)
		}
	}
	return v, nil
}

func (s *Server) renderTwoFactor(w http.ResponseWriter, r *http.Request, c *Ctx, status int, v twoFactorView) {
	p := s.page(r, c, c.T("Two-factor authentication"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Two-factor authentication")})
	p.Lead = c.T("A second step at sign-in, on your phone: a stolen password is no longer enough.")
	p.Data = v
	s.render(w, r, status, "two-factor", p)
}

func (s *Server) twoFactorPage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v, err := s.twoFactorView(r, c)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	s.renderTwoFactor(w, r, c, http.StatusOK, v)
}

// twoFactorProblem renders the page with a rejection.
func (s *Server) twoFactorProblem(w http.ResponseWriter, r *http.Request, c *Ctx, err error) {
	v, verr := s.twoFactorView(r, c)
	if verr != nil {
		s.fail(w, r, c, verr)
		return
	}
	v.Error = c.Localize(err)
	s.renderTwoFactor(w, r, c, http.StatusUnprocessableEntity, v)
}

func isTwoFactorRefusal(err error) bool {
	for _, r := range []error{adminauth.ErrBadCode, adminauth.ErrNoPending, adminauth.ErrTOTPActive, adminauth.ErrNoTOTP} {
		if errors.Is(err, r) {
			return true
		}
	}
	return false
}

// twoFactorBegin proposes a new secret; the page shows it.
func (s *Server) twoFactorBegin(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, err := s.auth.BeginTOTP(r.Context(), c.Account, c.IP)
	switch {
	case isTwoFactorRefusal(err):
		s.twoFactorProblem(w, r, c, err)
	case err != nil:
		s.fail(w, r, c, err)
	default:
		redirect(w, r, "/two-factor")
	}
}

// twoFactorConfirm: the code confirms the secret; the recovery codes are shown once.
func (s *Server) twoFactorConfirm(w http.ResponseWriter, r *http.Request, c *Ctx) {
	codes, err := s.auth.ConfirmTOTP(r.Context(), c.Account, r.PostFormValue("code"), c.IP)
	switch {
	case isTwoFactorRefusal(err):
		s.twoFactorProblem(w, r, c, err)
	case err != nil:
		s.fail(w, r, c, err)
	default:
		s.renderTwoFactor(w, r, c, http.StatusOK, twoFactorView{Login: c.Account.Login, Enabled: true,
			CodesLeft: int64(len(codes)), Codes: codes})
	}
}

// twoFactorCodes issues new recovery codes; the old ones are no longer valid.
func (s *Server) twoFactorCodes(w http.ResponseWriter, r *http.Request, c *Ctx) {
	codes, err := s.auth.RegenerateRecoveryCodes(r.Context(), c.Account, c.IP)
	switch {
	case isTwoFactorRefusal(err):
		s.twoFactorProblem(w, r, c, err)
	case err != nil:
		s.fail(w, r, c, err)
	default:
		s.renderTwoFactor(w, r, c, http.StatusOK, twoFactorView{Login: c.Account.Login, Enabled: true,
			CodesLeft: int64(len(codes)), Codes: codes})
	}
}

// twoFactorDisable: the holder removes their two-factor authentication.
func (s *Server) twoFactorDisable(w http.ResponseWriter, r *http.Request, c *Ctx) {
	err := s.auth.DisableTOTP(r.Context(), c.Account, c.Account.ID, c.IP)
	switch {
	case isTwoFactorRefusal(err):
		s.twoFactorProblem(w, r, c, err)
	case err != nil:
		s.fail(w, r, c, err)
	default:
		redirect(w, r, "/two-factor?ok=two-factor")
	}
}
