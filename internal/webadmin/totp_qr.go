package webadmin

// QR code of the otpauth:// address on the two-factor activation page (docs/web/security.md).
// It is drawn on the server as inline SVG: one path of the dark modules, on a white square,
// so the page keeps the admin's Content-Security-Policy (no script, no style attribute, no
// request elsewhere). Encoder: github.com/boombuler/barcode/qr (MIT).

import (
	"fmt"
	"image"
	"strings"

	"github.com/boombuler/barcode/qr"
)

// qrQuietZone is the white margin around the code, in modules (ISO/IEC 18004: four).
const qrQuietZone = 4

// qrCode is a QR code ready for the template.
type qrCode struct {
	Side int    // side of the viewBox in modules, quiet zone included
	Path string // SVG path data: one rectangle per run of dark modules on a row
}

// qrDark reports whether the module (x, y) of an encoded code is dark; false outside the code.
// The encoder returns an image of one pixel per module.
func qrDark(c image.Image, x, y int) bool {
	if !image.Pt(x, y).In(c.Bounds()) {
		return false
	}
	r, g, b, _ := c.At(x, y).RGBA()
	return r+g+b < 3*0x8000
}

// newQRCode encodes text at error correction level M; false if it does not fit in a QR code.
func newQRCode(text string) (*qrCode, bool) {
	c, err := qr.Encode(text, qr.M, qr.Auto)
	if err != nil {
		return nil, false
	}
	n := c.Bounds().Dx()
	var b strings.Builder
	for y := 0; y < n; y++ {
		for x := 0; x < n; {
			if !qrDark(c, x, y) {
				x++
				continue
			}
			start := x
			for x < n && qrDark(c, x, y) {
				x++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start+qrQuietZone, y+qrQuietZone, x-start, x-start)
		}
	}
	return &qrCode{Side: n + 2*qrQuietZone, Path: b.String()}, true
}
