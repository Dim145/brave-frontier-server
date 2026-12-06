package push

// Registrations: the string the patched client adds to Initialize (key dzhBs92A), its parsing
// (the address comes from the client: it is hostile, § 3.6 of the study) and the push_endpoints
// table (one row per player).
//
// Format of the string: "upN|<address>|<p256dh>|<auth>|<mask>", or "upN|-" to unregister, where
// N is the contract the client speaks (1 or 2, contract.go). A "gcm_" prefix (the one the native
// code adds to a device token) is removed.

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"bfserver/internal/db"
)

// takeWriteLock is gme::kTakeWriteLock, the first query of a write transaction.
const takeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// MaxEndpoint is the maximum length of a send address (UnifiedPush definitions).
const MaxEndpoint = 1000

var topicPath = regexp.MustCompile(`^/up[A-Za-z0-9_-]{8,64}$`)

// Registration is a parsed registration.
type Registration struct {
	Unregister bool   // "upN|-": no more distributor, or notifications disabled
	Contract   int    // contract of the client: 1 ("up1|…") or 2 ("up2|…")
	Endpoint   string // public address, as given by the distributor
	Target     string // path and query only, rebuilt on the internal origin when sending
	P256dh     string // base64url
	Auth       string // base64url
	Categories int    // mask of the allowed categories
}

// Parse errors.
var (
	ErrFormat   = errors.New("push: unreadable registration")
	ErrEndpoint = errors.New("push: send address rejected")
	ErrKeys     = errors.New("push: encryption keys rejected")
)

// sameOrigin reports whether scheme, host (lowercased) and port are identical, default ports
// included.
func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

// ParseToken parses the client's string against the public origin of ntfy.
func ParseToken(raw string, public *url.URL) (Registration, error) {
	raw = strings.TrimPrefix(raw, "gcm_")
	f := strings.Split(raw, "|")
	contract := contractOf(f[0])
	if len(f) == 2 && contract != 0 && f[1] == "-" {
		return Registration{Unregister: true, Contract: contract}, nil
	}
	if len(f) != 5 || contract == 0 {
		return Registration{}, ErrFormat
	}
	ep := f[1]
	if len(ep) > MaxEndpoint {
		return Registration{}, fmt.Errorf("%w: more than %d bytes", ErrEndpoint, MaxEndpoint)
	}
	u, err := url.Parse(ep)
	if err != nil || u.Opaque != "" || u.User != nil || u.Fragment != "" || strings.Contains(ep, "#") {
		return Registration{}, fmt.Errorf("%w: shape", ErrEndpoint)
	}
	if public == nil || !sameOrigin(u, public) {
		return Registration{}, fmt.Errorf("%w: host outside the ntfy server", ErrEndpoint)
	}
	if !topicPath.MatchString(u.EscapedPath()) {
		return Registration{}, fmt.Errorf("%w: path", ErrEndpoint)
	}
	if u.RawQuery != "" && u.RawQuery != "up=1" {
		return Registration{}, fmt.Errorf("%w: request", ErrEndpoint)
	}
	pub, err := decodeB64(f[2])
	if err != nil || len(pub) != 65 {
		return Registration{}, fmt.Errorf("%w: p256dh", ErrKeys)
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return Registration{}, fmt.Errorf("%w: p256dh not on the curve", ErrKeys)
	}
	auth, err := decodeB64(f[3])
	if err != nil || len(auth) != 16 {
		return Registration{}, fmt.Errorf("%w: auth", ErrKeys)
	}
	mask, err := strconv.Atoi(f[4])
	if err != nil || mask < 0 || mask > AllCategories {
		return Registration{}, fmt.Errorf("%w: mask", ErrFormat)
	}
	// ntfy requires up=1 for a binary body: always sent (docs/push-notifications.md § 2.4).
	return Registration{Contract: contract, Endpoint: ep, Target: u.EscapedPath() + "?up=1",
		P256dh: b64.EncodeToString(pub), Auth: b64.EncodeToString(auth), Categories: mask}, nil
}

// TokenFromInitialize returns the dzhBs92A string of the login block of an Initialize request
// (IKqx1Cn9, a one-element array on the wire), empty if it is missing. The key is not in the
// package's schema (KDL of the C++): it is read separately, without changing how it is read.
func TokenFromInitialize(body string) string {
	var top map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &top) != nil {
		return ""
	}
	raw := top["IKqx1Cn9"]
	var block map[string]json.RawMessage
	var arr []map[string]json.RawMessage
	if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
		block = arr[0]
	} else if json.Unmarshal(raw, &block) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(block["dzhBs92A"], &s) != nil {
		return ""
	}
	return s
}

// Endpoint is a row of push_endpoints.
type Endpoint struct {
	UserID     string
	Endpoint   string
	P256dh     string
	Auth       string
	Categories int
	Contract   int // contract it registered with (1: the payloads of the clients built before 2026-12-06)
	CreatedAt  int64
	UpdatedAt  int64
	LastOKAt   int64
	LastError  string
	Failures   int64
}

// Target returns the path and query of the send (the row's host is never contacted).
func (e Endpoint) Target() string {
	u, err := url.Parse(e.Endpoint)
	if err != nil {
		return ""
	}
	return u.EscapedPath() + "?up=1"
}

// ShortHash returns the short fingerprint of an address, the only thing written to the log (the
// up… topic grants the right to write to the phone).
func ShortHash(endpoint string) string {
	h := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(h[:4])
}

func tokenHash(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

const endpointColumns = "user_id, endpoint, p256dh, auth, categories, contract, created_at, updated_at, last_ok_at, last_error, failures"

func readEndpoints(res db.Result) (out []Endpoint, err error) {
	defer db.Recover(&err)
	for _, row := range res.Rows() {
		out = append(out, Endpoint{
			UserID: row.String("user_id"), Endpoint: row.String("endpoint"), P256dh: row.String("p256dh"),
			Auth: row.String("auth"), Categories: int(row.Int64("categories")), Contract: int(row.Int64("contract")), CreatedAt: row.Int64("created_at"),
			UpdatedAt: row.Int64("updated_at"), LastOKAt: row.Int64("last_ok_at"), LastError: row.String("last_error"),
			Failures: row.Int64("failures"),
		})
	}
	return out, nil
}

// Get returns the player's registration, nil without a registration.
func Get(ctx context.Context, d db.Database, userID string) (*Endpoint, error) {
	res, err := d.Exec(ctx, "SELECT "+endpointColumns+" FROM push_endpoints WHERE user_id=$1;", userID)
	if err != nil {
		return nil, err
	}
	rows, err := readEndpoints(res)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// List returns all the registrations, by player.
func List(ctx context.Context, d db.Database) ([]Endpoint, error) {
	res, err := d.Exec(ctx, "SELECT "+endpointColumns+" FROM push_endpoints ORDER BY user_id;")
	if err != nil {
		return nil, err
	}
	return readEndpoints(res)
}

// Count returns the number of registered players.
func Count(ctx context.Context, d db.Database) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM push_endpoints;")
	if err != nil {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// Outcome is what Register did.
type Outcome int

// Register outcomes.
const (
	Unchanged    Outcome = iota // same string as last time: nothing is written
	Registered                  // row created or replaced
	Unregistered                // "upN|-": row erased
)

// Register registers (or unregisters) the player userID with the client's string raw. The
// string is parsed and written only if it differs from the last one received.
func Register(ctx context.Context, d db.Database, userID, raw string, public *url.URL, now int64) (Outcome, error) {
	hash := tokenHash(raw)
	res, err := d.Exec(ctx, "SELECT token_hash FROM push_endpoints WHERE user_id=$1;", userID)
	if err != nil {
		return Unchanged, err
	}
	if !res.Empty() && res.At(0).String("token_hash") == hash {
		return Unchanged, nil
	}
	reg, err := ParseToken(raw, public)
	if err != nil {
		return Unchanged, err
	}
	if reg.Unregister {
		if err := Forget(ctx, d, userID); err != nil {
			return Unchanged, err
		}
		return Unregistered, nil
	}
	err = db.RunInTx(ctx, d, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, takeWriteLock); err != nil {
			return err
		}
		// A device that changes account moves its row.
		if _, err := tx.Exec(ctx, "DELETE FROM push_endpoints WHERE endpoint=$1 AND user_id<>$2;", reg.Endpoint, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			"INSERT INTO push_endpoints(user_id, endpoint, p256dh, auth, categories, contract, token_hash, created_at, updated_at,"+
				" last_ok_at, last_error, failures) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$8,0,'',0)"+
				" ON CONFLICT(user_id) DO UPDATE SET endpoint=excluded.endpoint, p256dh=excluded.p256dh,"+
				" auth=excluded.auth, categories=excluded.categories, contract=excluded.contract, token_hash=excluded.token_hash,"+
				" updated_at=excluded.updated_at, last_error='', failures=0;",
			userID, reg.Endpoint, reg.P256dh, reg.Auth, reg.Categories, reg.Contract, hash, now)
		return err
	})
	if err != nil {
		return Unchanged, err
	}
	return Registered, nil
}

// Forget erases the player's registration (unregistration, account transfer, admin).
func Forget(ctx context.Context, d db.Database, userID string) error {
	_, err := d.Exec(ctx, "DELETE FROM push_endpoints WHERE user_id=$1;", userID)
	return err
}
