package web

// Security headers per space (plan § 3.8). The content policy forbids any inline script and
// any external resource: default-src 'none', then 'self' for what each space needs. The
// in-game pages have no script.

import "net/http"

// CSP of each space.
const (
	CSPAdmin = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; form-action 'self'; frame-src 'self'; frame-ancestors 'none'; base-uri 'none'"
	CSPPublic = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	CSPGame = "default-src 'none'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"form-action 'self'; frame-ancestors 'none'; base-uri 'none'"
	// CSPPreview is for an in-game page shown in the admin preview (same-origin frame,
	// without scripts).
	CSPPreview = "default-src 'none'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"form-action 'none'; frame-ancestors 'self'; base-uri 'none'"
)

const permissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"

// HeaderOptions holds what varies within a space.
type HeaderOptions struct {
	HTTPS    bool // request over HTTPS (direct, or a trusted proxy that says so): HSTS
	Indexing bool // public site: indexing allowed (otherwise noindex)
	Static   bool // /static/ resource (its Cache-Control is set by Assets)
	NoStore  bool // page that must never be stored (Account page…)
	Preview  bool // in-game page rendered for the admin preview
}

// SetSecurityHeaders sets the security headers of a space.
func SetSecurityHeaders(h http.Header, space string, o HeaderOptions) {
	h.Set("X-Content-Type-Options", "nosniff")
	switch space {
	case SpaceAdmin:
		h.Set("Content-Security-Policy", CSPAdmin)
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("X-Robots-Tag", "noindex, nofollow")
		if !o.Static {
			h.Set("Cache-Control", "no-store")
		}
		if o.HTTPS {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if o.Preview {
			h.Set("Content-Security-Policy", CSPPreview)
			h.Set("X-Frame-Options", "SAMEORIGIN")
		}
	case SpacePublic:
		h.Set("Content-Security-Policy", CSPPublic)
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-site")
		h.Set("Permissions-Policy", permissionsPolicy)
		if !o.Indexing {
			h.Set("X-Robots-Tag", "noindex")
		}
		if !o.Static {
			h.Set("Cache-Control", "public, max-age=60")
		}
		if o.HTTPS {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
	case SpaceGame:
		// Never HSTS: the WebView must be able to stay on HTTP (APK --accounts).
		h.Set("Content-Security-Policy", CSPGame)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Robots-Tag", "noindex")
		if !o.Static {
			if o.NoStore {
				h.Set("Cache-Control", "no-store")
			} else {
				h.Set("Cache-Control", "no-cache")
			}
		}
	}
}
