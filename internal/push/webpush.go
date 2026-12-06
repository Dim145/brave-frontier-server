package push

// Message encryption (RFC 8291, aes128gcm of RFC 8188) and VAPID token (RFC 8292), with only
// the Go standard library (decision D4 of the study). A message fits in a single record of 4096
// bytes.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// RecordSize is the announced record size (rs), the one of UnifiedPush.
	RecordSize = 4096
	// headerSize: salt (16) + rs (4) + key length (1) + public key (65).
	headerSize = 16 + 4 + 1 + 65
	// MaxPlaintext is the longest plaintext of a message (4096 − 86 − 16 of GCM − 1 of
	// delimiter).
	MaxPlaintext = RecordSize - headerSize - 16 - 1
)

var b64 = base64.RawURLEncoding

// decodeB64 reads base64url with or without padding (clients differ).
func decodeB64(s string) ([]byte, error) {
	return b64.DecodeString(strings.TrimRight(s, "="))
}

// encrypt encrypts plaintext for the subscriber (uaPublic: uncompressed P-256 point of 65
// bytes; authSecret: 16 bytes). asPrivate and salt are drawn at random if they are nil (the
// tests set them to appendix A of RFC 8291).
func encrypt(plaintext, uaPublic, authSecret []byte, asPrivate *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, fmt.Errorf("push: message too long (%d bytes, %d at most)", len(plaintext), MaxPlaintext)
	}
	if len(authSecret) != 16 {
		return nil, errors.New("push: 16-byte auth secret expected")
	}
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("push: p256dh key rejected: %w", err)
	}
	if asPrivate == nil {
		if asPrivate, err = ecdh.P256().GenerateKey(rand.Reader); err != nil {
			return nil, err
		}
	}
	if salt == nil {
		salt = make([]byte, 16)
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return nil, err
		}
	}
	asPublic := asPrivate.PublicKey().Bytes()
	ecdhSecret, err := asPrivate.ECDH(ua)
	if err != nil {
		return nil, err
	}

	// § 3.3 of RFC 8291: PRK_key = HMAC(auth_secret, ecdh_secret);
	// IKM = HMAC(PRK_key, "WebPush: info" || 0x00 || ua_public || as_public || 0x01).
	mac := hmac.New(sha256.New, authSecret)
	mac.Write(ecdhSecret)
	prkKey := mac.Sum(nil)
	keyInfo := append(append(append([]byte("WebPush: info\x00"), uaPublic...), asPublic...), 0x01)
	mac = hmac.New(sha256.New, prkKey)
	mac.Write(keyInfo)
	ikm := mac.Sum(nil)

	// RFC 8188: CEK and NONCE derived from PRK = HKDF-Extract(salt, IKM).
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 0, headerSize+len(plaintext)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, RecordSize)
	out = append(out, byte(len(asPublic)))
	out = append(out, asPublic...)
	record := append(append([]byte{}, plaintext...), 0x02) // delimiter of the last record
	return gcm.Seal(out, nonce, record, nil), nil
}

// VAPID is the server's key pair (RFC 8292).
type VAPID struct {
	key       *ecdsa.PrivateKey
	publicB64 string // uncompressed point, base64url (87 characters)
	subject   string
}

// NewVAPID reads the base64url keys (public: uncompressed point; private: 32-byte scalar) and
// checks that they belong together.
func NewVAPID(publicB64, privateB64, subject string) (*VAPID, error) {
	priv, err := decodeB64(privateB64)
	if err != nil {
		return nil, fmt.Errorf("VAPID private key: base64url expected: %w", err)
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), priv)
	if err != nil {
		return nil, fmt.Errorf("VAPID private key rejected: %w", err)
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	if got, err := decodeB64(publicB64); err != nil || string(got) != string(pub) {
		return nil, errors.New("the VAPID public key does not match the private key")
	}
	if !strings.HasPrefix(subject, "mailto:") && !strings.HasPrefix(subject, "https:") {
		return nil, fmt.Errorf("VAPID subject: mailto: or https: expected, not %q", subject)
	}
	return &VAPID{key: key, publicB64: b64.EncodeToString(pub), subject: subject}, nil
}

// GenerateVAPID draws a new key pair (push-keys subcommand): public and private in base64url.
func GenerateVAPID() (publicB64, privateB64 string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return "", "", err
	}
	priv, err := key.Bytes()
	if err != nil {
		return "", "", err
	}
	return b64.EncodeToString(pub), b64.EncodeToString(priv), nil
}

// PublicKey returns the public key in base64url, given to the client by /bf/push/config.
func (v *VAPID) PublicKey() string { return v.publicB64 }

// Authorization returns the "vapid t=<JWT>, k=<key>" header for the origin audience, valid 12 h.
func (v *VAPID) Authorization(audience string, now time.Time) (string, error) {
	header := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{"aud": audience, "exp": now.Add(12 * time.Hour).Unix(), "sub": v.subject})
	if err != nil {
		return "", err
	}
	signing := header + "." + b64.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, v.key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + b64.EncodeToString(sig) + ", k=" + v.publicB64, nil
}
