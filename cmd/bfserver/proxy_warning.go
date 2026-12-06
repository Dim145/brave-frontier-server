package main

import (
	"log/slog"
	"strings"

	"bfserver/internal/i18n"
)

// proxyWarning is a startup warning about a reverse proxy missing from
// BF_WEB_TRUSTED_PROXIES (findings ACC-4, MCP-5, ADMAUTH-1).
type proxyWarning struct {
	Listener string // the listener concerned: "game" or "admin"
	Msg      i18n.Msg
}

// proxyWarnings returns one warning per listener that the settings say is served through
// a reverse proxy while BF_WEB_TRUSTED_PROXIES declares none. The server never terminates
// TLS itself (docs/tls.md § 3), so a public address in https means a proxy in front; so does
// an admin path prefix, which only a proxy can add (docs/web.md). Without a declared proxy,
// every client is seen under the proxy's address and all share one budget of the
// per-address limits. It only warns: nothing in how addresses are counted changes.
func proxyWarnings(cfg settings) []proxyWarning {
	if len(cfg.Web.TrustedProxies) > 0 {
		return nil
	}
	var out []proxyWarning
	if strings.HasPrefix(cfg.WebBaseURL, "https://") {
		out = append(out, proxyWarning{"game", tr.N("BF_WEB_BASE_URL is https, so the game port is behind a reverse proxy, but BF_WEB_TRUSTED_PROXIES is empty: every player is seen under the proxy's address and all share one budget of Account page, transfer and login attempts.")})
	}
	if cfg.Web.AdminListen != "" && (strings.HasPrefix(cfg.Web.AdminOrigin, "https://") || cfg.Web.AdminPrefix != "") {
		out = append(out, proxyWarning{"admin", tr.N("BF_WEB_ADMIN_ORIGIN in https or BF_WEB_ADMIN_PREFIX puts the admin behind a reverse proxy, but BF_WEB_TRUSTED_PROXIES is empty: every client is seen under the proxy's address, so a few failed sign-ins or MCP keys block the admin for everyone.")})
	}
	return out
}

// logProxyWarnings writes the warnings of proxyWarnings to the log, in English.
func logProxyWarnings(log *slog.Logger, cfg settings) {
	for _, w := range proxyWarnings(cfg) {
		log.Warn(w.Msg.String(), "listener", w.Listener)
	}
}
