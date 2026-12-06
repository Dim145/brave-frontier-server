package web

// Regression tests for review 127 (5-04 and 2-05).

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

// 5-04: a trusted proxy that adds its own X-Forwarded-For line (HAProxy "option forwardfor",
// for example) instead of completing the client's: all lines count, and the line forged by
// the client no longer wins. Likewise, the last value of X-Forwarded-Proto, the proxy's,
// decides the transport.
func TestClientAddrSeveralLines(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:4242"                  // the trusted proxy
	r.Header.Add("X-Forwarded-For", "203.0.113.66") // line forged by the client
	r.Header.Add("X-Forwarded-For", "198.51.100.7") // line added by the proxy: the real address
	r.Header.Add("X-Forwarded-Proto", "https")      // forged by the client
	r.Header.Add("X-Forwarded-Proto", "http")       // the proxy: HTTP
	ip, https := ClientAddr(r, trusted)
	if ip != "198.51.100.7" {
		t.Errorf("kept address %q: the line forged by the client wins over the proxy's (want 198.51.100.7)", ip)
	}
	if https {
		t.Error("X-Forwarded-Proto forged by the client (https) kept instead of the proxy's (http)")
	}
	// A single line, a list: unchanged.
	r = httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:4242"
	r.Header.Set("X-Forwarded-For", "203.0.113.66, 198.51.100.7")
	r.Header.Set("X-Forwarded-Proto", "https")
	if ip, https := ClientAddr(r, trusted); ip != "198.51.100.7" || !https {
		t.Errorf("one line: %s %v", ip, https)
	}
}

// 2-05: does a request carry a proxy header?
func TestRelayed(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if Relayed(r) {
		t.Error("direct request seen as relayed")
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Proto", "Forwarded"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set(h, "x")
		if !Relayed(r) {
			t.Errorf("%s: not relayed", h)
		}
	}
}
