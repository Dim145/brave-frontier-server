package account

import (
	"regexp"
	"strings"
	"testing"
)

func TestRandom(t *testing.T) {
	if h := SecureRandomHex(16); !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(h) {
		t.Errorf("SecureRandomHex: %q", h)
	}
	if id := SecureRandomID(8); !regexp.MustCompile(`^[0-9A-Za-z]{8}$`).MatchString(id) {
		t.Errorf("SecureRandomID: %q", id)
	}
	for i := 0; i < 200; i++ {
		if c := NewTransferCode(); !regexp.MustCompile(`^[1-9][0-9]{9}$`).MatchString(c) {
			t.Fatalf("NewTransferCode: %q", c)
		}
	}
}

func TestSha256Hex(t *testing.T) {
	// android_id of the device key, like deriveDeviceKey.
	if got := Sha256Hex("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Errorf("Sha256Hex: %s", got)
	}
	if !ConstantTimeEquals("abc", "abc") || ConstantTimeEquals("abc", "abd") || ConstantTimeEquals("ab", "abc") {
		t.Error("ConstantTimeEquals")
	}
}

func TestTransferCode(t *testing.T) {
	cases := map[string]string{
		" 1234567890\t":  "1234567890",
		"1234567890":     "1234567890",
		"123456789":      "",
		"12345678901":    "",
		"12345a7890":     "",
		"   ":            "",
		"\v0123456789\f": "0123456789",
	}
	for in, want := range cases {
		got, ok := NormalizeTransferCode(in)
		if got != want || ok != (want != "") {
			t.Errorf("NormalizeTransferCode(%q) = %q, %v", in, got, ok)
		}
	}
	if TransferCodeHash("1234567890") != Sha256Hex("code:1234567890") {
		t.Error("TransferCodeHash")
	}
	for pw, ok := range map[string]bool{"abcd": true, "abc": false, "abcdefghijkl": true, "abcdefghijklm": false, "ab-d": false, "éabc": false} {
		if ValidTransferPassword(pw) != ok {
			t.Errorf("ValidTransferPassword(%q)", pw)
		}
	}
}

func TestPbkdf2(t *testing.T) {
	// RFC 7914, § 11 (PBKDF2-HMAC-SHA-256).
	if got := derivePbkdf2("password", "salt", 1); got != "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b" {
		t.Errorf("PBKDF2 c=1: %s", got)
	}
	if got := derivePbkdf2("password", "salt", 2); got != "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43" {
		t.Errorf("PBKDF2 c=2: %s", got)
	}
	enc := HashTransferPassword("Pass1234", 1000)
	parts := strings.Split(enc, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" || parts[1] != "1000" || len(parts[2]) != 32 || len(parts[3]) != 64 {
		t.Fatalf("HashTransferPassword: %q", enc)
	}
	if !VerifyTransferPassword("Pass1234", enc) || VerifyTransferPassword("pass1234", enc) {
		t.Error("VerifyTransferPassword")
	}
	for _, bad := range []string{
		"", "pbkdf2-sha256$1000$" + parts[2], enc + "$x", "sha1$1000$" + parts[2] + "$" + parts[3],
		"pbkdf2-sha256$0$" + parts[2] + "$" + parts[3], "pbkdf2-sha256$+1000$" + parts[2] + "$" + parts[3],
		"pbkdf2-sha256$$" + parts[2] + "$" + parts[3], "pbkdf2-sha256$99999999999$" + parts[2] + "$" + parts[3],
		"pbkdf2-sha256$1000$" + strings.ToUpper(parts[2]) + "$" + parts[3],
		"pbkdf2-sha256$1000$" + parts[2] + "$" + strings.ToUpper(parts[3]),
	} {
		if VerifyTransferPassword("Pass1234", bad) {
			t.Errorf("form accepted: %q", bad)
		}
	}
	if !VerifyTransferPassword("Pass1234", "pbkdf2-sha256$0001000$"+parts[2]+"$"+parts[3]) {
		t.Error("leading zeros rejected (from_chars accepts them)")
	}
}
