package account

import "context"

// clientAddrKey is the context key of WithClientAddr.
type clientAddrKey struct{}

// WithClientAddr returns the context of a game request with the address of its client, in
// the form of its rate-limit key (web.RateKey: the IPv4 address, or the /64 network of an
// IPv6 address). The server sets it (internal/server, handleGame) from web.ClientAddr: the
// peer, or X-Forwarded-For behind a trusted proxy (BF_WEB_TRUSTED_PROXIES).
//
// Go extension (review 127, 2-01 and 2-04): the transfer handlers bound per address the
// Transfer ID and username attempts, and the PBKDF2 derivations in flight, which a client
// that changed its device id on every request used to get around.
func WithClientAddr(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, clientAddrKey{}, key)
}

// ClientAddr returns the client address key set by WithClientAddr; "" without an address
// (outside HTTP, tests): the per-address limits do not apply.
func ClientAddr(ctx context.Context) string {
	key, _ := ctx.Value(clientAddrKey{}).(string)
	return key
}
