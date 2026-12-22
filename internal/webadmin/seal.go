package webadmin

// A value that a page hands to the next one through the address, and that the next one acts on
// (the state an "Undo" button goes back to): it is sealed with the session, so that a page only
// takes a value this session was given. A link written by someone else carries no valid seal.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// Seal returns the seal of text for this session; "" without a session.
func (c *Ctx) Seal(text string) string {
	if c.Session == nil {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(c.Session.CSRFToken))
	mac.Write([]byte("seal\x00" + text))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

// Sealed reports whether seal is the seal of text for this session.
func (c *Ctx) Sealed(text, seal string) bool {
	want := c.Seal(text)
	return want != "" && hmac.Equal([]byte(want), []byte(seal))
}
