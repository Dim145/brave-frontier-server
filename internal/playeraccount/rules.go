package playeraccount

import (
	"errors"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/server/account"
)

// Account rules.
const (
	UsernameMinLen = 3
	UsernameMaxLen = 16
	PasswordMinLen = 8
	PasswordMaxLen = 32
)

// The messages shown to the player for input that breaks the rules are in the i18n catalogue
// of the "Account" page (internal/web/i18n, account.msg.bad_username and
// account.msg.bad_password, in English and French): keep them in line with these rules.

// gameFilteredChars are the characters the game's field rejects (filterText, mode 4: the
// client writes its JSON without escaping). A password containing one could never be
// typed on the game's login screen (docs/accounts-client.md).
const gameFilteredChars = "\"#'*,<>\\"

// asciiSpace is the ASCII whitespace that NormalizeTransferCode strips around a code.
const asciiSpace = " \t\r\n\f\v"

// NormalizeUsername returns the typed username without the ASCII whitespace around it,
// and its uniqueness key (lowercase), or false if it does not follow the rule: 3 to 16
// characters [A-Za-z0-9_-], at least one of them a letter. The mandatory letter always
// tells it apart from a Transfer ID, which has only digits.
func NormalizeUsername(input string) (display, key string, ok bool) {
	name := strings.Trim(input, asciiSpace)
	if len(name) < UsernameMinLen || len(name) > UsernameMaxLen {
		return "", "", false
	}
	letter := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
			letter = true
		case c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return "", "", false
		}
	}
	if !letter {
		return "", "", false
	}
	return name, strings.ToLower(name), true
}

// Rejections of a new password (CheckNewPassword).
var (
	ErrPasswordRule   = errors.New("playeraccount: password does not meet the rules")
	ErrPasswordCommon = errors.New("playeraccount: password too common")
)

// CheckNewPassword validates a NEW password (account creation, change, password set by
// the admin): 8 to 32 printable ASCII characters, no space (0x21 to 0x7E), and none of
// the characters the game's field rejects (gameFilteredChars), otherwise ErrPasswordRule.
// The game keyboard does not type other characters reliably, and a space at the edge of
// the field is easily lost.
//
// Review 127 (2-04): a password from the admin's lists of most common passwords
// (adminauth.IsCommonPassword, case-insensitive) is rejected too (ErrPasswordCommon). They
// include SecLists' 10k-most-common.txt cut to this rule (8 to 32 characters), so that the
// short ones ("password", "iloveyou"…) are refused as well. The lists only validate new
// passwords: a player whose current password is on them can still log in.
func CheckNewPassword(password string) error {
	if len(password) < PasswordMinLen || len(password) > PasswordMaxLen {
		return ErrPasswordRule
	}
	for i := 0; i < len(password); i++ {
		if c := password[i]; c < 0x21 || c > 0x7e || strings.IndexByte(gameFilteredChars, c) >= 0 {
			return ErrPasswordRule
		}
	}
	if adminauth.IsCommonPassword(password) {
		return ErrPasswordCommon
	}
	return nil
}

// ValidPassword reports whether CheckNewPassword accepts this new password.
func ValidPassword(password string) bool { return CheckNewPassword(password) == nil }

// IsTransferCodeInput reports whether the Transfer ID field (LZ2PfNm4) of a
// TransferCodeCheck or a Transfer follows the transfer code path, unchanged. True if,
// with surrounding ASCII whitespace stripped, it contains only digits, or nothing.
// Otherwise it is a username.
func IsTransferCodeInput(typed string) bool {
	code := strings.Trim(typed, asciiSpace)
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// generatedPasswordLen is the length of a password drawn by the admin (letters and digits
// only, about 71 bits).
const generatedPasswordLen = 12

// NewPassword returns a random password (system generator), letters and digits, that
// passes ValidPassword: the one the admin gives the player.
func NewPassword() string { return account.SecureRandomID(generatedPasswordLen) }
