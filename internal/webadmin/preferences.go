package webadmin

// Display preferences of a browser: the menu by task or "Advanced", the guide folded or not. A
// cookie each, like the language (lang.go): they work without a script and outlive the session.

import (
	"net/http"
)

// Preference cookies and their values; the first value is the default.
var preferences = map[string][2]string{
	"menu":  {"tasks", "advanced"},
	"guide": {"open", "folded"},
	"setup": {"shown", "hidden"}, // the first steps, once they are all done (setup.go)
}

func preferenceCookie(name string, https bool) string {
	if https {
		return "__Host-bfadmin-" + name
	}
	return "bfadmin-" + name
}

// prefers reports whether the browser chose the second value of a preference.
func prefers(r *http.Request, https bool, name string) bool {
	ck, err := r.Cookie(preferenceCookie(name, https))
	return err == nil && ck.Value == preferences[name][1]
}

// setPreferences handles POST /preferences (menu or guide, next): sets the cookie, then goes
// back to the page. An unknown value changes nothing.
func (s *Server) setPreferences(w http.ResponseWriter, r *http.Request, c *Ctx) {
	for name, values := range preferences {
		if v := r.PostFormValue(name); v == values[0] || v == values[1] {
			http.SetCookie(w, &http.Cookie{Name: preferenceCookie(name, c.HTTPS), Value: v, Path: "/", MaxAge: langCookieAge,
				HttpOnly: true, Secure: c.HTTPS, SameSite: http.SameSiteStrictMode})
		}
	}
	to := safeNext(r.PostFormValue("next"))
	if to == "" {
		to = "/"
	}
	redirect(w, r, to)
}
