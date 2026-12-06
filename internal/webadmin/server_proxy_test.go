package webadmin

// Regression test for review 127 (2-05): "loopback" is no longer judged on the Host
// header alone when the request is relayed by a proxy.

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

// A proxy that rewrites Host to the upstream address (nginx without "proxy_set_header Host
// $host", a proxy_pass to http://127.0.0.1:9091) and serves the public over HTTP no longer
// passes its requests off as loopback: the cleartext sign-in is rejected (403 "Connexion non
// chiffrée"), whether the proxy is trusted or not. Without a proxy header (SSH tunnel),
// loopback stays allowed over HTTP.
func TestLoopbackBehindHTTPProxy(t *testing.T) {
	login := func(e *env, headers map[string]string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login",
			strings.NewReader(url.Values{"login": {"admin"}, "password": {e.pw}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Host = "127.0.0.1:9091" // Host rewritten by the proxy, or typed in the tunnel
		res, err := e.browser().c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Set-Cookie")
	}
	relayed := map[string]string{"X-Forwarded-Proto": "http", "X-Forwarded-For": "203.0.113.9"}

	trusted := newEnv(t, func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	if code, ck := login(trusted, relayed); code != http.StatusForbidden {
		t.Errorf("trusted proxy over HTTP for 203.0.113.9: %d (cookie %q), want 403", code, ck)
	}
	untrusted := newEnv(t, nil)
	if code, ck := login(untrusted, map[string]string{"X-Forwarded-For": "203.0.113.9"}); code != http.StatusForbidden {
		t.Errorf("proxy outside BF_WEB_TRUSTED_PROXIES over HTTP: %d (cookie %q), want 403", code, ck)
	}
	tunnel := newEnv(t, nil)
	if code, ck := login(tunnel, nil); code != http.StatusSeeOther || strings.Contains(ck, "Secure") {
		t.Errorf("SSH tunnel (local loopback, HTTP): %d (cookie %q), want 303 without Secure", code, ck)
	}
}

// ADMAUTH-1: a proxy with a bare proxy_pass rewrites Host to 127.0.0.1 and adds no
// forwarding header. The browser's own Origin (or Referer) still names the public host, so
// the request is not loopback and the cleartext sign-in is rejected. A tunnel, whose browser
// origin is loopback, keeps working.
func TestLoopbackBareProxyBrowserOrigin(t *testing.T) {
	login := func(headers map[string]string) (int, string) {
		t.Helper()
		e := newEnv(t, nil)
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login",
			strings.NewReader(url.Values{"login": {"admin"}, "password": {e.pw}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Host = "127.0.0.1:9091"
		res, err := e.browser().c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Set-Cookie")
	}
	for _, h := range []map[string]string{
		{"Origin": "https://admin.example.com"},
		{"Referer": "https://admin.example.com/login"},
	} {
		if code, ck := login(h); code != http.StatusForbidden {
			t.Errorf("bare proxy, %v: %d (cookie %q), want 403", h, code, ck)
		}
	}
	for _, h := range []map[string]string{
		{"Origin": "http://localhost:9091"},
		{"Origin": "null"},
		{"Referer": "http://127.0.0.1:9091/login"},
	} {
		if code, ck := login(h); code != http.StatusSeeOther {
			t.Errorf("tunnel, %v: %d (cookie %q), want 303", h, code, ck)
		}
	}
}
