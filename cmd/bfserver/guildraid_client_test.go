package main

import (
	"net/http/httptest"
	"testing"
)

// TestGuildRaidClientKey checks two addresses of one IPv6 /64 share the hub's per-address
// connection budget (review RT-1), and an IPv4 address keeps its own.
func TestGuildRaidClientKey(t *testing.T) {
	key := guildRaidClientKey(nil)
	at := func(remote string) string {
		r := httptest.NewRequest("GET", "/app/bfguildraid1", nil)
		r.RemoteAddr = remote
		return key(r)
	}
	a, b := at("[2001:db8:1:2::1]:4000"), at("[2001:db8:1:2:ffff::9]:4001")
	if a != b {
		t.Fatalf("same /64, different keys: %q, %q", a, b)
	}
	if c := at("[2001:db8:1:3::1]:4000"); c == a {
		t.Fatalf("another /64 shares the key %q", c)
	}
	if v4 := at("192.0.2.7:4000"); v4 != "192.0.2.7" {
		t.Fatalf("IPv4 key = %q", v4)
	}
}
