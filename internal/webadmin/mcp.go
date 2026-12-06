package webadmin

// Path /mcp: the admin MCP server (batch 131, docs/web/mcp.md), on this listener and under
// the prefix, but outside the session chain: no cookie, no CSRF, no re-authentication;
// only the bearer token, checked by internal/mcpadmin.
//
// Kept here: the request id and the log (ServeHTTP), the security headers, the same
// transport rule as the admin (HTTPS, or local loopback, or BF_WEB_ADMIN_ALLOW_HTTP: the
// key never travels in clear over a network), and the check of the Origin header that the
// specification requires against DNS rebinding (403). The body bound and the rate limits
// are in internal/mcpadmin.

import (
	"context"
	"net"
	"net/http"
	"strings"

	"bfserver/internal/web"
)

type clientIPKey struct{}

// ClientIP returns the client address of a /mcp request (trusted proxies included), set by
// the /mcp chain; failing that, the peer's address.
func ClientIP(r *http.Request) string {
	if ip, ok := r.Context().Value(clientIPKey{}).(string); ok && ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// mcpRefusal writes a transport or origin rejection, as a JSON-RPC error without an id.
func mcpRefusal(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32600,"message":` + quoteJSON(msg) + `}}`))
}

func quoteJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range s {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		case c < 0x20:
			b.WriteString(" ")
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// mcpOriginOK reports whether the Origin header, if present, designates the admin itself.
// A non-browser MCP client does not send one. Allowed: BF_WEB_ADMIN_ORIGIN; without it,
// the request's origin when the requested host is the local loopback (SSH tunnel). A page
// from another site, even served at the admin's address through DNS rebinding, carries its
// own host name: rejected.
func (s *Server) mcpOriginOK(r *http.Request, https, loopback bool) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if s.origin != nil {
		return origin == s.origin.Scheme+"://"+s.origin.Host
	}
	scheme := "http://"
	if https {
		scheme = "https://"
	}
	return loopback && strings.EqualFold(origin, scheme+r.Host)
}

// serveMCP is the /mcp chain; 404 when the MCP server is disabled (BF_MCP=false).
func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	rid, _ := r.Context().Value(ridKey{}).(string)
	ip, https, loopback := s.clientInfo(r)
	web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: https})
	if s.cfg.MCP == nil {
		web.WriteMinimalError(w, http.StatusNotFound, s.requestLang(r, https), rid)
		return
	}
	if !https && !loopback && !s.cfg.AllowHTTP {
		mcpRefusal(w, http.StatusForbidden, "the MCP server refuses HTTP outside the local loopback: go through HTTPS or an SSH tunnel")
		return
	}
	if !s.mcpOriginOK(r, https, loopback) {
		s.log.Warn("mcp: origin rejected", "request", rid, "ip", ip, "origin", r.Header.Get("Origin"))
		mcpRefusal(w, http.StatusForbidden, "origin rejected")
		return
	}
	s.cfg.MCP.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey{}, ip)))
}
