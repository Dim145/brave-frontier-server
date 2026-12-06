package handlers

// Port of the GME part of utils/BfCrypt.cpp (BuildGME, ReadGME). The encryption itself
// (AES-128-ECB, text key padded with zeros to 16 bytes, PKCS#7 padding, standard Base64) is
// that of internal/crypto; this file adds what the C++ does around it:
//
//   - ReadGME decodes the Base64 with drogon::utils::base64Decode, permissive (see
//     base64Decode), where internal/crypto rejects any malformed Base64;
//   - BuildGME encrypts a C string: the JSON stops at the first null byte.
//
// BuildSREE (/dls) is ported in internal/server (dls_controller.go).

import (
	"encoding/base64"
	"strings"

	"bfserver/internal/crypto"
	"bfserver/internal/packets"
)

// BuildGME is BfCrypt::BuildGME, the encrypted body of a response.
//
// Identical to the C++: StringSource(input_json.data(), true, …) takes a const char* and so
// reads up to the first null byte (glaze writes some for certain control characters).
func BuildGME(inputJSON, key string) *packets.GmeBody {
	if i := strings.IndexByte(inputJSON, 0); i >= 0 {
		inputJSON = inputJSON[:i]
	}
	return &packets.GmeBody{Body: crypto.EncryptECB(key, []byte(inputJSON))}
}

// ReadGME is BfCrypt::ReadGME, the decrypted body of a request; false if the key is empty,
// the body missing or empty, or the decryption rejected by Crypto++ (length that is not a
// multiple of 16, invalid PKCS#7 padding).
func ReadGME(root *packets.GmeAction, key string) (string, bool) {
	if key == "" || root.Body == nil {
		return "", false
	}
	if root.Body.Body == "" {
		return "", false
	}
	tmp := base64Decode(root.Body.Body)
	// internal/crypto expects Base64: we pass it back the bytes decoded the drogon way,
	// re-encoded in standard Base64.
	out, err := crypto.DecryptECB(key, base64.StdEncoding.EncodeToString(tmp))
	if err != nil {
		what := "StreamTransformationFilter: invalid PKCS #7 block padding found"
		if len(tmp) == 0 || len(tmp)%16 != 0 {
			what = "StreamTransformationFilter: ciphertext length is not a multiple of block size"
		}
		Logger().Error("Unable to decrypt GME request: " + what)
		return "", false
	}
	return string(out), true
}

// base64Index is the Base64CharMap of drogon (Utilities.cc): standard alphabet and "URL"
// alphabet accepted together ('+' and '-' are 62, '/' and '_' 63).
var base64Index = func() (m [256]byte) {
	const std = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for i := 0; i < len(std); i++ {
		m[std[i]] = byte(i)
	}
	m['-'], m['_'] = 62, 63
	return m
}()

// isBase64 is isBase64(unsigned char) of drogon: isalnum (C locale), '+', '/', '-', '_'.
func isBase64(c byte) bool {
	switch {
	case c >= '0' && c <= '9', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		return true
	}
	return c == '+' || c == '/' || c == '-' || c == '_'
}

// base64Decode is drogon::utils::base64Decode (1.9.12).
//
// Identical to drogon: reading stops at the first '=', characters outside the alphabet
// (whitespace, line breaks…) are skipped, an incomplete final group gives what it can (a
// single character gives nothing) and the padding bits are not checked.
func base64Decode(s string) []byte {
	out := make([]byte, 0, len(s)*3/4+2)
	var q [4]byte
	n := 0
	for i := 0; i < len(s) && s[i] != '='; i++ {
		if !isBase64(s[i]) {
			continue
		}
		q[n] = base64Index[s[i]]
		n++
		if n == 4 {
			out = append(out, q[0]<<2|(q[1]&0x30)>>4, (q[1]&0xf)<<4|(q[2]&0x3c)>>2, (q[2]&0x3)<<6|q[3])
			n = 0
		}
	}
	if n > 0 {
		// The empty slots are getIndex(0) in C++: they only go into the bytes that are
		// not written.
		for j := n; j < 4; j++ {
			q[j] = 0
		}
		dec := [3]byte{q[0]<<2 | (q[1]&0x30)>>4, (q[1]&0xf)<<4 | (q[2]&0x3c)>>2, (q[2]&0x3)<<6 | q[3]}
		out = append(out, dec[:n-1]...)
	}
	return out
}
