package web

// Admin path prefix (BF_WEB_ADMIN_PREFIX, docs/web.md "On a single domain, behind a proxy"):
// the admin served under https://domain/admin/…, on the same domain as the public site.
//
// The admin strips the prefix once, at the head of its chain (internal/webadmin): routing,
// Ctx.Path, the module registry and the active menu stay without a prefix. It is added only
// on output, by a single helper (Prefixed):
//   - in the templates, by the url function (funcs.go). The engine parses the pages twice:
//     url returns the path there as is, or prefixed. Render takes the second set for a
//     request marked by UnderAdminPrefix, that is, served by the admin under its prefix: its
//     pages, and the in-game pages it shows in preview. The game port never marks its
//     requests: the public site and the in-game pages do not change by a single byte;
//   - in the Location headers (redirects), by the admin;
//   - in the style sheets: under the prefix, Assets serves a variant whose /static/…
//     addresses are relative (assets.go), valid under any prefix.
//
// Without a prefix, nothing changes: url returns the path as is, no second set.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// maxPrefix is the maximum length of a prefix.
const maxPrefix = 64

// CleanPrefix returns the prefix in its normal form ("/admin", without a trailing "/"), "" for
// an empty value or "/". Each segment is made of letters, digits and ". _ ~ -" (never "." or
// ".."), 64 characters at most.
func CleanPrefix(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || v == "/" {
		return "", nil
	}
	p := strings.TrimSuffix(v, "/")
	ok := strings.HasPrefix(p, "/") && len(p) <= maxPrefix
	if ok {
		for _, seg := range strings.Split(p[1:], "/") {
			if seg == "" || seg == "." || seg == ".." || strings.ContainsFunc(seg, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~-", r))
			}) {
				ok = false
				break
			}
		}
	}
	if !ok {
		return "", fmt.Errorf("BF_WEB_ADMIN_PREFIX: a path expected (/admin), segments of letters, digits and \". _ ~ -\" "+
			"(neither \".\" nor \"..\"), at most %d characters, not %q", maxPrefix, v)
	}
	return p, nil
}

// Prefixed returns path p as it leaves the admin, under prefix. Only an absolute path of the
// site ("/players?x=1") gets it; a full address, "//host", "#anchor", "?query" or "" stay as
// they are.
func Prefixed(prefix, p string) string {
	if prefix == "" || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") {
		return p
	}
	return prefix + p
}

// prefixedKey marks a request served by the admin under its prefix.
type prefixedKey struct{}

// UnderAdminPrefix returns r, marked as served by the admin under its prefix. Render then
// takes the pages whose url function adds the prefix, and Assets serves its style sheets with
// relative addresses.
func UnderAdminPrefix(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), prefixedKey{}, true))
}

// underAdminPrefix reports whether r is marked by UnderAdminPrefix.
func underAdminPrefix(r *http.Request) bool {
	if r == nil {
		return false
	}
	v, _ := r.Context().Value(prefixedKey{}).(bool)
	return v
}
