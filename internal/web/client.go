package web

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// RateKey returns the rate-limiting key of an address (limit on admin attempts, token bucket
// of the public site). An IPv4 address is its own key; an IPv6 address counts for its /64
// network, the smallest share a hosting provider gives a customer: otherwise, changing address
// within one's own /64 on each request would bypass the limit.
func RateKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return a.String()
	}
	return p.String()
}

// ClientAddr returns the client address and its transport. The address is that of the peer
// (RemoteAddr); X-Forwarded-For and X-Forwarded-Proto are read only if the peer is a trusted
// proxy (trusted, BF_WEB_TRUSTED_PROXIES): the address kept is then the rightmost one that is
// not itself a trusted proxy. These headers can be forged: without a trusted proxy, they are
// ignored.
//
// Review 127 (5-04): every line of a header counts (RFC 9110 § 5.3: several lines of a field
// are equivalent to their list joined by commas). A proxy that adds its own X-Forwarded-For
// line instead of completing the client's (HAProxy "option forwardfor") no longer lets the
// line forged by the client win; for X-Forwarded-Proto, the last value, the proxy's, counts.
func ClientAddr(r *http.Request, trusted []netip.Prefix) (ip string, https bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip = host
	https = r.TLS != nil
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !isTrusted(addr.Unmap()) {
		return ip, https
	}
	if fwd := strings.Join(r.Header.Values("X-Forwarded-For"), ","); fwd != "" {
		parts := strings.Split(fwd, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if err != nil {
				break
			}
			ip = a.Unmap().String()
			if !isTrusted(a.Unmap()) {
				break
			}
		}
	}
	if protos := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ","); strings.EqualFold(strings.TrimSpace(protos[len(protos)-1]), "https") {
		https = true
	}
	return ip, https
}

// Relayed reports whether the request says it went through a proxy (X-Forwarded-For,
// X-Forwarded-Proto or Forwarded). A browser or an SSH tunnel does not set these headers; a
// proxy does. Review 127 (2-05): such a request does not come from the loopback, even if the
// proxy rewrote the Host header to 127.0.0.1.
func Relayed(r *http.Request) bool {
	for _, h := range [...]string{"X-Forwarded-For", "X-Forwarded-Proto", "Forwarded"} {
		if len(r.Header.Values(h)) > 0 {
			return true
		}
	}
	return false
}
