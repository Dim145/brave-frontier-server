package adminauth

// The short list of common passwords (common-passwords-10k.txt: SecLists' 10k-most-common.txt
// cut to the player password rule, common-passwords.NOTICE): its shape, and the check that the
// players' rule (playeraccount.CheckNewPassword) and the admins' rule (CheckPassword) share.

import (
	"errors"
	"strings"
	"testing"
)

func TestCommonPasswords10k(t *testing.T) {
	// As extracted: 2,087 distinct entries, lowercased, each one a valid player password
	// (8 to 32 printable ASCII characters, without " # ' * , < > \).
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(common10k, "\r", ""), "\n"), "\n")
	if len(lines) != 2087 {
		t.Errorf("%d entries, want 2087", len(lines))
	}
	seen := map[string]bool{}
	for _, p := range lines {
		bad := p != strings.ToLower(p) || len(p) < 8 || len(p) > 32 || seen[p]
		for i := 0; i < len(p); i++ {
			if c := p[i]; c < 0x21 || c > 0x7e || strings.IndexByte(`"#'*,<>\`, c) >= 0 {
				bad = true
			}
		}
		if bad {
			t.Errorf("entry %q: not lowercase, a duplicate or outside the player rule", p)
		}
		seen[p] = true
	}

	// Short common passwords are refused whatever their case; uncommon ones pass.
	for _, p := range []string{"password", "PassWord", "ILOVEYOU", "12345678", "Qwertyuiop", "trustno1"} {
		if !IsCommonPassword(p) {
			t.Errorf("%q not found among the common passwords", p)
		}
	}
	for _, p := range []string{"Kx7-quartz-Moon", "lune-Quartz9", "hgfedcba"} {
		if IsCommonPassword(p) {
			t.Errorf("%q wrongly taken for a common password", p)
		}
	}

	// The admins' rule uses the same set: entries of 12 characters or more that only this list
	// has are refused to an admin too.
	for _, p := range []string{"contortionist", "Scandinavian"} {
		if err := CheckPassword(p, "admin"); !errors.Is(err, ErrPasswordCommon) {
			t.Errorf("CheckPassword(%q) = %v, want ErrPasswordCommon", p, err)
		}
	}
}
