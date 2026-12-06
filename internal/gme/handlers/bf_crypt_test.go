package handlers

import (
	"bytes"
	"encoding/base64"
	"testing"

	"bfserver/internal/crypto"
	"bfserver/internal/packets"
)

// base64Decode follows drogon::utils::base64Decode: valid Base64 decoded as usual, the rest
// tolerated.
func TestBase64DecodeDrogon(t *testing.T) {
	for _, n := range []int{0, 1, 2, 3, 4, 15, 16, 17, 31, 32, 33, 100} {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*37 + 11)
		}
		if got := base64Decode(base64.StdEncoding.EncodeToString(b)); !bytes.Equal(got, b) {
			t.Errorf("%d bytes: %x, want %x", n, got, b)
		}
		if got := base64Decode(base64.RawURLEncoding.EncodeToString(b)); !bytes.Equal(got, b) {
			t.Errorf("%d bytes (URL, without '='): %x", n, got)
		}
	}
	cases := []struct{ in, want string }{
		{"TWFu", "Man"},
		{"TW\nFu", "Man"},       // whitespace skipped
		{" T W F u ", "Man"},    // same
		{"TWFu=TWFu", "Man"},    // stop at the first '='
		{"TWE", "Ma"},           // incomplete final group
		{"TW", "M"},             //
		{"T", ""},               // a single character gives nothing
		{"TWF=", "Ma"},          //
		{"TWG=", "Ma"},          // non-zero padding bits, not checked
		{"TW-_", "Mo\xbf"},      // URL alphabet
		{"TW+/", "Mo\xbf"},      // standard alphabet
		{"T\xc3\xa9WFu", "Man"}, // non-ASCII bytes skipped
	}
	for _, c := range cases {
		if got := string(base64Decode(c.in)); got != c.want {
			t.Errorf("base64Decode(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestReadGME(t *testing.T) {
	const key = "bGxX67KB"
	enc := crypto.EncryptECB(key, []byte(`{"a":"1"}`))
	gme := &packets.GmeAction{Body: &packets.GmeBody{Body: enc}}
	if got, ok := ReadGME(gme, key); !ok || got != `{"a":"1"}` {
		t.Fatalf("ReadGME = %q, %v", got, ok)
	}
	// Base64 split into lines: drogon reads it, internal/crypto alone would reject it.
	wrapped := &packets.GmeAction{Body: &packets.GmeBody{Body: enc[:10] + "\r\n" + enc[10:]}}
	if got, ok := ReadGME(wrapped, key); !ok || got != `{"a":"1"}` {
		t.Errorf("Base64 with line break: %q, %v", got, ok)
	}
	if _, ok := ReadGME(gme, ""); ok {
		t.Error("empty key accepted")
	}
	if _, ok := ReadGME(&packets.GmeAction{}, key); ok {
		t.Error("missing body accepted")
	}
	if _, ok := ReadGME(&packets.GmeAction{Body: &packets.GmeBody{}}, key); ok {
		t.Error("empty body accepted")
	}
	// Key of 16 characters or more: only the first 16 count.
	long := "EmcshnQoDr20TZz1"
	enc = crypto.EncryptECB(long, []byte("{}"))
	if got, ok := ReadGME(&packets.GmeAction{Body: &packets.GmeBody{Body: enc}}, long+"XYZ"); !ok || got != "{}" {
		t.Errorf("long key: %q, %v", got, ok)
	}
}

func TestBuildGME(t *testing.T) {
	body := BuildGME(`{"x":1}`, "Hd8c3Y6") // 7-character key (DailyTaskUserInfo)
	plain, err := crypto.DecryptECB("Hd8c3Y6", body.Body)
	if err != nil || string(plain) != `{"x":1}` {
		t.Fatalf("BuildGME: %q, %v", plain, err)
	}
	if got := BuildGME("", "k").Body; got != crypto.EncryptECB("k", nil) {
		t.Errorf("empty body: %q", got)
	}
}
