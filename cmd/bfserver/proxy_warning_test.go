package main

import (
	"bytes"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
)

// TestProxyWarnings checks the startup warning about an undeclared reverse proxy (ACC-4,
// MCP-5, ADMAUTH-1): one per listener served through a proxy, none when a proxy is declared
// or when nothing says there is one.
func TestProxyWarnings(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("172.18.0.1/32")}
	cases := []struct {
		name string
		cfg  settings
		want []string // listeners warned about, in order
	}{
		{"nothing set", settings{}, nil},
		{"http base URL", settings{WebBaseURL: "http://192.0.2.23:9960"}, nil},
		{"https base URL", settings{WebBaseURL: "https://bf.example.org"}, []string{"game"}},
		{"https base URL, proxy declared", settings{WebBaseURL: "https://bf.example.org", Web: webSettings{TrustedProxies: proxies}}, nil},
		{"admin on loopback only", settings{Web: webSettings{AdminListen: "127.0.0.1:9091"}}, nil},
		{"admin http origin", settings{Web: webSettings{AdminListen: ":9091", AdminOrigin: "http://192.0.2.23:9091"}}, nil},
		{"admin https origin", settings{Web: webSettings{AdminListen: ":9091", AdminOrigin: "https://admin.example.org"}}, []string{"admin"}},
		{"admin prefix", settings{Web: webSettings{AdminListen: ":9091", AdminPrefix: "/admin"}}, []string{"admin"}},
		{"admin origin without the admin listener", settings{Web: webSettings{AdminOrigin: "https://admin.example.org"}}, nil},
		{"both", settings{WebBaseURL: "https://bf.example.org", Web: webSettings{AdminListen: ":9091", AdminOrigin: "https://bf.example.org", AdminPrefix: "/admin"}}, []string{"game", "admin"}},
		{"both, proxy declared", settings{WebBaseURL: "https://bf.example.org", Web: webSettings{AdminListen: ":9091", AdminOrigin: "https://bf.example.org", TrustedProxies: proxies}}, nil},
	}
	for _, c := range cases {
		got := proxyWarnings(c.cfg)
		var names []string
		for _, w := range got {
			names = append(names, w.Listener)
			if s := w.Msg.String(); !strings.Contains(s, "BF_WEB_TRUSTED_PROXIES") {
				t.Errorf("%s: the warning does not name BF_WEB_TRUSTED_PROXIES: %q", c.name, s)
			}
		}
		if strings.Join(names, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: warnings for %v, want %v", c.name, names, c.want)
		}
	}

	// The log gets one Warn line per listener.
	var buf bytes.Buffer
	logProxyWarnings(slog.New(slog.NewTextHandler(&buf, nil)), cases[9].cfg)
	if n := strings.Count(buf.String(), "level=WARN"); n != 2 {
		t.Errorf("%d warning lines logged, want 2:\n%s", n, buf.String())
	}
}
