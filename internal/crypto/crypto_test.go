package crypto

import (
	"bytes"
	"testing"
)

func TestECBRoundTrip(t *testing.T) {
	for _, key := range []string{"EmcshnQoDr20TZz1", "g9N1y7bc", ""} {
		for _, plain := range [][]byte{nil, []byte("{}"), bytes.Repeat([]byte("x"), 16), bytes.Repeat([]byte("é"), 100)} {
			enc := EncryptECB(key, plain)
			dec, err := DecryptECB(key, enc)
			if err != nil || !bytes.Equal(dec, plain) {
				t.Fatalf("key %q: incorrect round trip (%v)", key, err)
			}
		}
	}
}

// Known vector: the 8-character key is padded with zeros (not repeated).
func TestECBShortKeyIsZeroPadded(t *testing.T) {
	a := EncryptECB("g9N1y7bc", []byte("brave"))
	b := EncryptECB("g9N1y7bc\x00\x00\x00\x00\x00\x00\x00\x00", []byte("brave"))
	if a != b {
		t.Fatal("a short key must be padded with zeros")
	}
}

func TestWrongKeyFails(t *testing.T) {
	enc := EncryptECB("EmcshnQoDr20TZz1", []byte(`{"a":"b"}`))
	if dec, err := DecryptECB("autreClef1234567", enc); err == nil && bytes.Equal(dec, []byte(`{"a":"b"}`)) {
		t.Fatal("a wrong key must not decrypt")
	}
}

func TestDLSRoundTrip(t *testing.T) {
	plain := []byte(`{"game":"h:1","gumilive":"h:1/","resource":"h:1","bgimage":"/x.jpg"}`)
	dec, err := DecryptDLS(EncryptDLS(plain))
	if err != nil || !bytes.Equal(dec, plain) {
		t.Fatalf("incorrect /dls round trip (%v)", err)
	}
}
