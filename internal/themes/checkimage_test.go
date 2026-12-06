package themes

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strings"
	"testing"
)

// pngHeaderOnly returns a PNG made of its signature, an IHDR announcing w × h
// (8-bit RGBA) and IEND: no pixel data at all.
func pngHeaderOnly(w, h uint32) []byte {
	chunk := func(typ string, data []byte) []byte {
		b := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
		b = append(b, typ...)
		b = append(b, data...)
		return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	b := []byte("\x89PNG\r\n\x1a\n")
	b = append(b, chunk("IHDR", ihdr)...)
	return append(b, chunk("IEND", nil)...)
}

// TestCheckImageSizeBeforeDecode: a forged header announcing a huge image is refused on
// its dimensions, before the full decode (which would allocate the announced size).
func TestCheckImageSizeBeforeDecode(t *testing.T) {
	_, _, _, err := CheckImage("footer", pngHeaderOnly(65535, 65535))
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("err = %v, want an InvalidError", err)
	}
	if !strings.Contains(inv.Msg.ID, "requires") {
		t.Fatalf("message = %q, want the dimension refusal (header checked before decoding)", inv.Msg.ID)
	}
}
