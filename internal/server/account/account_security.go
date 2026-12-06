// Package account ports utils/AccountSecurity.hpp: ids and tokens drawn from the system's
// random generator (never from the game's mt19937), SHA-256 digests of tokens and device ids
// (the only ones stored), transfer codes and passwords.
//
// Leaf package (standard library only): the account controller, the transfer handlers and
// getUserIdentity (internal/gme) import it without a cycle. It also holds the KDF queue
// (OffLoop), shared with the username and password accounts (Go extension).
package account

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// randomByte is rng.GenerateByte() of AutoSeededRandomPool.
func randomByte() byte {
	var b [1]byte
	_, _ = rand.Read(b[:]) // crypto/rand cannot fail
	return b[0]
}

// SecureRandomHex is SecureRandomHex(byteCount), byteCount random bytes in lowercase
// hexadecimal (twice as many characters).
func SecureRandomHex(byteCount int) string {
	b := make([]byte, byteCount)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SecureRandomID is SecureRandomId(length), an alphanumeric id; rejection sampling, each
// character uniform.
func SecureRandomID(length int) string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	// Largest multiple of the alphabet size that fits in a byte.
	const limit = 256 - (256 % len(alphabet))
	out := make([]byte, 0, length)
	for len(out) < length {
		if b := randomByte(); int(b) < limit {
			out = append(out, alphabet[int(b)%len(alphabet)])
		}
	}
	return string(out)
}

// Sha256Hex is Sha256Hex(input), the SHA-256 in lowercase hexadecimal.
func Sha256Hex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeEquals is a comparison whose duration does not depend on where the strings
// differ (the length, however, shows).
func ConstantTimeEquals(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// NewTransferCode is NewTransferCode(), 10 digits, the first never '0' (the client's
// numeric field would lose it). Rejection sampling: 252 and 250 are the largest multiples of
// 9 and 10 that fit in a byte.
func NewTransferCode() string {
	code := make([]byte, 0, 10)
	for len(code) == 0 {
		if b := randomByte(); b < 252 {
			code = append(code, '1'+b%9)
		}
	}
	for len(code) < 10 {
		if b := randomByte(); b < 250 {
			code = append(code, '0'+b%10)
		}
	}
	return string(code)
}

// NormalizeTransferCode is NormalizeTransferCode(input), the typed code without the ASCII
// blanks around it, or false if it is not exactly 10 digits.
func NormalizeTransferCode(input string) (string, bool) {
	trimmed := strings.Trim(input, " \t\r\n\f\v")
	if len(trimmed) != 10 {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return "", false
		}
	}
	return trimmed, true
}

// TransferCodeHash is TransferCodeHash(code), the database key of a transfer code.
func TransferCodeHash(code string) string {
	return Sha256Hex("code:" + code)
}

// ValidTransferPassword is the client's rule for a new transfer password, 4 to 12 bytes
// [A-Za-z0-9].
func ValidTransferPassword(password string) bool {
	if len(password) < 4 || len(password) > 12 {
		return false
	}
	for i := 0; i < len(password); i++ {
		c := password[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

const (
	pbkdf2Scheme    = "pbkdf2-sha256"
	pbkdf2SaltBytes = 16
	pbkdf2KeyBytes  = 32
)

// derivePbkdf2 is detail::DerivePbkdf2, PBKDF2-HMAC-SHA256 over 32 bytes, in hexadecimal.
func derivePbkdf2(password, salt string, iterations uint32) string {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), int(iterations), pbkdf2KeyBytes)
	if err != nil {
		// crypto/pbkdf2 rejects a key that is too long or, in FIPS mode, a short
		// password: impossible here outside FIPS.
		panic("account: PBKDF2: " + err.Error())
	}
	return hex.EncodeToString(key)
}

// fromHex is detail::FromHex, the decoding of exactly expected bytes in lowercase
// hexadecimal.
func fromHex(s string, expected int) (string, bool) {
	if len(s) != expected*2 || strings.Trim(s, "0123456789abcdef") != "" {
		return "", false
	}
	b, err := hex.DecodeString(s)
	return string(b), err == nil
}

// HashTransferPassword is HashTransferPassword(password, iterations), PBKDF2-HMAC-SHA256
// with a fresh 16-byte salt, in the form
// "pbkdf2-sha256$<iterations>$<salt hex>$<key hex>". Slow on purpose.
func HashTransferPassword(password string, iterations uint32) string {
	salt := make([]byte, pbkdf2SaltBytes)
	_, _ = rand.Read(salt)
	return pbkdf2Scheme + "$" + strconv.FormatUint(uint64(iterations), 10) + "$" +
		hex.EncodeToString(salt) + "$" + derivePbkdf2(password, string(salt), iterations)
}

// The queue of PBKDF2 derivations: the single KDF thread of the C++ server (kdfLoop and
// g_kdfJobs of Transfer.cpp). Each derivation takes a fraction of a second on purpose; kdfJobs
// bounds the queue. It lives here, and not in the transfer handlers, so that account
// passwords (Go extension: internal/playeraccount, Account page, admin) go through the same
// queue as the transfer codes.
var (
	kdfMu   sync.Mutex
	kdfJobs atomic.Int32
)

// MaxKdfJobs is kMaxKdfJobs, the most derivations queued or running.
const MaxKdfJobs int32 = 8

// OffLoop is offLoop<T>(work): it runs work on the KDF thread; false (nothing run) when
// MaxKdfJobs derivations are already queued or running.
func OffLoop[T any](work func() T) (T, bool) {
	var zero T
	if kdfJobs.Add(1)-1 >= MaxKdfJobs {
		kdfJobs.Add(-1)
		return zero, false
	}
	defer kdfJobs.Add(-1)
	kdfMu.Lock()
	defer kdfMu.Unlock()
	return work(), true
}

// VerifyTransferPassword is VerifyTransferPassword(password, encoded): true if the password
// gives back the stored key, with the stored iteration count. A malformed encoding never
// verifies.
func VerifyTransferPassword(password, encoded string) bool {
	var parts [4]string
	for i := 0; i < 4; i++ {
		dollar := strings.IndexByte(encoded, '$')
		if (i < 3) == (dollar < 0) {
			return false
		}
		if i < 3 {
			parts[i], encoded = encoded[:dollar], encoded[dollar+1:]
		} else {
			parts[i] = encoded
		}
	}
	// std::from_chars on uint32_t: digits only, all consumed; an overflow leaves
	// the value at 0.
	it := parts[1]
	if parts[0] != pbkdf2Scheme || strings.Trim(it, "0123456789") != "" {
		return false
	}
	iterations, err := strconv.ParseUint(it, 10, 32)
	if err != nil || iterations == 0 {
		return false
	}
	salt, ok := fromHex(parts[2], pbkdf2SaltBytes)
	if !ok || len(parts[3]) != pbkdf2KeyBytes*2 {
		return false
	}
	return ConstantTimeEquals(derivePbkdf2(password, salt, uint32(iterations)), parts[3])
}
