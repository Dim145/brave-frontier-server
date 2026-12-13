package adminauth

// Passwords of admin accounts: policy (NIST 800-63B), PBKDF2 derivation in the format of
// transfer codes (account.HashTransferPassword) on a queue of its own.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"bfserver/internal/server/account"
)

// Bounds of a password, in Unicode characters (after NFC normalisation).
const (
	PasswordMinLen = 12
	PasswordMaxLen = 128
)

// TempPasswordLen is the length of a generated password (creation, reset, initial admin):
// letters and digits, about 119 bits.
const TempPasswordLen = 20

// Policy rejections (shown to the admin in their language: Ctx.Localize).
var (
	ErrPasswordTooShort = tr.Errorf("The password must be at least 12 characters long.")
	ErrPasswordTooLong  = tr.Errorf("The password must be at most 128 characters long.")
	ErrPasswordIsLogin  = tr.Errorf("The password must not repeat the username.")
	ErrPasswordCommon   = tr.Errorf("This password is among the most common ones: choose another one.")
	ErrPasswordInvalid  = tr.Errorf("The password contains invalid characters.")
)

// NormalizePassword returns the password in NFC, the form that is derived and compared (the
// same password typed on two systems can arrive composed or decomposed).
func NormalizePassword(p string) string { return norm.NFC.String(p) }

// The common passwords (common-passwords.NOTICE): commonGz holds those of 12 characters or
// more, the admin minimum; common10k (SecLists' 10k-most-common.txt, the entries that pass
// the player rule of playeraccount.CheckNewPassword: 8 to 32 printable ASCII characters,
// lowercased) adds the short ones a player password may be ("password", "iloveyou"…).
// Both lists are one set: the players' rule and the admins' rule check it all.

//go:embed common-passwords.txt.gz
var commonGz []byte

//go:embed common-passwords-10k.txt
var common10k string

var (
	commonOnce sync.Once
	commonSet  map[string]struct{}
)

// extraCommon lists obvious passwords for this server, in addition to the lists.
var extraCommon = []string{"bravefrontier", "brave frontier", "bravefrontier1", "bravefrontier123",
	"administrator", "administrateur", "motdepasse123", "passwordpassword", "summoner1234",
	"changeme1234", "changemenow!"}

func commonPasswords() map[string]struct{} {
	commonOnce.Do(func() {
		commonSet = map[string]struct{}{}
		zr, err := gzip.NewReader(bytes.NewReader(commonGz))
		if err == nil {
			sc := bufio.NewScanner(zr)
			for sc.Scan() {
				if line := strings.TrimSpace(sc.Text()); line != "" {
					commonSet[line] = struct{}{}
				}
			}
		}
		for _, line := range strings.Split(common10k, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				commonSet[line] = struct{}{}
			}
		}
		for _, p := range extraCommon {
			commonSet[p] = struct{}{}
		}
	})
	return commonSet
}

// IsCommonPassword reports whether the password (NFC) is in the embedded lists,
// case-insensitively.
func IsCommonPassword(p string) bool {
	_, ok := commonPasswords()[strings.ToLower(NormalizePassword(p))]
	return ok
}

// CheckPassword validates a new password for the account login: 12 to 128 Unicode
// characters (NFC), different from the login, absent from the list of most common ones. No
// composition rule.
func CheckPassword(password, login string) error {
	if !utf8.ValidString(password) || strings.ContainsRune(password, 0) {
		return ErrPasswordInvalid
	}
	p := NormalizePassword(password)
	n := utf8.RuneCountInString(p)
	switch {
	case n < PasswordMinLen:
		return ErrPasswordTooShort
	case n > PasswordMaxLen:
		return ErrPasswordTooLong
	case login != "" && strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(login)):
		return ErrPasswordIsLogin
	case IsCommonPassword(p):
		return ErrPasswordCommon
	}
	return nil
}

// NewTempPassword returns a generated password (system generator), letters and digits.
func NewTempPassword() string { return account.SecureRandomID(TempPasswordLen) }

// kdfQueue is the queue of admin derivations, separate from the players' one
// (account.OffLoop): one computation at a time, four waiting. Player attempts do not block
// the admin, and vice versa.
type kdfQueue struct {
	mu      sync.Mutex
	pending atomic.Int32
	limit   int32 // running and waiting
}

func newKdfQueue() *kdfQueue { return &kdfQueue{limit: 1 + 4} }

// run executes fn on the queue; false (nothing executed) if it is full.
func (q *kdfQueue) run(fn func()) bool {
	if q.pending.Add(1) > q.limit {
		q.pending.Add(-1)
		return false
	}
	defer q.pending.Add(-1)
	q.mu.Lock()
	defer q.mu.Unlock()
	fn()
	return true
}

// hash returns the PBKDF2 digest of the password (NFC); false if the queue is full.
func (q *kdfQueue) hash(password string, iterations uint32) (string, bool) {
	var h string
	ok := q.run(func() { h = account.HashTransferPassword(NormalizePassword(password), iterations) })
	return h, ok
}

// verify reports whether the password (NFC) gives back the digest; ran is false if the queue
// is full.
func (q *kdfQueue) verify(password, stored string) (ok, ran bool) {
	ran = q.run(func() { ok = account.VerifyTransferPassword(NormalizePassword(password), stored) })
	return ok, ran
}
