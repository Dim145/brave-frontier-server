package playeraccount

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/server/account"
)

// The "Account" page and its tokens. The patched client sends a TransferCodeIssue with an
// empty password; the response carries the page address, with a token that authenticates
// the player of the game session (the WebView passes on no identity). Only the digest of
// the token is kept.
const (
	// PagePath is the page path, under the base of its address.
	PagePath = "/bf/web/account"
	// PageTokenSeconds is the lifetime of a token (it serves for several changes).
	PageTokenSeconds int64 = 900
	// MaxPageTokens is the number of live tokens kept per player (the most recent).
	MaxPageTokens = 5
	// pageTokenBytes is the number of random bytes of a token (64 hexadecimal characters).
	pageTokenBytes = 32
)

// pageTokenHash returns the database key of a token.
func pageTokenHash(token string) string { return account.Sha256Hex("page:" + token) }

// wellFormedToken checks for 64 lowercase hexadecimal characters, the form of
// SecureRandomHex(32).
func wellFormedToken(token string) bool {
	return len(token) == 2*pageTokenBytes && strings.Trim(token, "0123456789abcdef") == ""
}

// NewPageToken returns a new page token for player userID, valid for PageTokenSeconds.
// Expired tokens (of all players) are deleted, and the player keeps their
// MaxPageTokens most recent tokens: opening the page repeatedly does not fill the table.
func NewPageToken(ctx context.Context, d db.Database, userID string, now int64) (string, error) {
	token := account.SecureRandomHex(pageTokenBytes)
	err := inTx(ctx, d, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM account_page_tokens WHERE expires_at<=$1;", now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO account_page_tokens(token_hash, user_id, created_at, expires_at) VALUES($1,$2,$3,$4);",
			pageTokenHash(token), userID, now, now+PageTokenSeconds); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			"DELETE FROM account_page_tokens WHERE user_id=$1 AND id NOT IN"+
				" (SELECT id FROM account_page_tokens WHERE user_id=$1 ORDER BY id DESC LIMIT 5);", userID)
		return err
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// PageUser returns the player of a still valid page token, "" otherwise (malformed,
// unknown, expired or revoked token).
func PageUser(ctx context.Context, d db.Database, token string, now int64) (userID string, err error) {
	defer db.Recover(&err)
	if !wellFormedToken(token) {
		return "", nil
	}
	res, err := d.Exec(ctx,
		"SELECT user_id FROM account_page_tokens WHERE token_hash=$1 AND expires_at>$2;", pageTokenHash(token), now)
	if err != nil || res.Empty() {
		return "", err
	}
	return res.At(0).String("user_id"), nil
}

// RevokePageTokens makes the page tokens of player userID unusable (their account moves
// to another device).
func RevokePageTokens(ctx context.Context, d db.Database, userID string) error {
	_, err := d.Exec(ctx, "DELETE FROM account_page_tokens WHERE user_id=$1;", userID)
	return err
}

// The page address: set at startup (SetPageBase).
var pageBase struct {
	mu         sync.RWMutex
	webBaseURL string // BF_WEB_BASE_URL normalised (ParseWebBaseURL), "": none
	publicHost string // BF_PUBLIC_HOST, "": the host of each request
}

// SetPageBase sets BF_WEB_BASE_URL (already passed through ParseWebBaseURL) and
// BF_PUBLIC_HOST.
func SetPageBase(webBaseURL, publicHost string) {
	pageBase.mu.Lock()
	defer pageBase.mu.Unlock()
	pageBase.webBaseURL, pageBase.publicHost = webBaseURL, publicHost
}

// ErrNoPageBase: no usable base for the page address.
var ErrNoPageBase = errors.New("playeraccount: Account page address unknown " +
	"(BF_WEB_BASE_URL, BF_PUBLIC_HOST, or Host header of the request unusable)")

// PageBase returns the base of the page address. BF_WEB_BASE_URL if it is given;
// otherwise "http://" followed by the host that /dls announces to the client:
// BF_PUBLIC_HOST, or failing that the host of its game request (requestHost, the Host
// header).
func PageBase(requestHost string) (string, error) {
	pageBase.mu.RLock()
	web, public := pageBase.webBaseURL, pageBase.publicHost
	pageBase.mu.RUnlock()
	if web != "" {
		return web, nil
	}
	host := public
	if host == "" {
		host = requestHost
	}
	if !usableHost(host) {
		return "", ErrNoPageBase
	}
	return "http://" + host, nil
}

// PageURL returns the absolute page address for a token, <base>/bf/web/account?t=<token>.
func PageURL(base, token string) string { return base + PagePath + "?t=" + token }

// usableHost reports whether a host[:port] is made only of a name, an address and a port
// (the rule for the host announced by /dls, internal/server).
func usableHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		ok := c == '.' || c == '-' || c == ':' || c == '[' || c == ']' ||
			c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !ok {
			return false
		}
	}
	return true
}

// ParseWebBaseURL validates BF_WEB_BASE_URL: http or https, a host, an optional path, no
// credentials, no query, no fragment. It returns the base without a trailing "/"; ""
// stays "" (no base: see PageBase).
func ParseWebBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("BF_WEB_BASE_URL: unreadable address %q: %v", raw, err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "", fmt.Errorf("BF_WEB_BASE_URL: http:// or https:// expected, not %q", raw)
	case u.Host == "" || !usableHost(u.Host):
		return "", fmt.Errorf("BF_WEB_BASE_URL: missing or invalid host in %q", raw)
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "":
		return "", fmt.Errorf("BF_WEB_BASE_URL: no credentials, no '?', no '#': %q", raw)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/"), nil
}
