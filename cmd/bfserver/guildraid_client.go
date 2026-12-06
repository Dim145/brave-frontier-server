package main

import (
	"net/http"
	"net/netip"

	"bfserver/internal/web"
)

// guildRaidClientKey returns the address key under which the guild-raid hub counts a
// client's WebSocket connections (32 per key): the client address (behind a trusted proxy,
// the one it announces), reduced by web.RateKey to its /64 network for IPv6.
//
// Review RT-1: the full IPv6 address was the key, and a host owns a whole /64 of them,
// so one client could open 32 connections per address until the global cap (2,000) was
// reached and every player got "Over capacity".
func guildRaidClientKey(trusted []netip.Prefix) func(*http.Request) string {
	return func(r *http.Request) string {
		ip, _ := web.ClientAddr(r, trusted)
		return web.RateKey(ip)
	}
}
