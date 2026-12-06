package gme

// The player name check of DeckEdit.cpp (acceptableHandleName), shared with CreateUser
// (intended deviation E11): moved here from internal/gme/handlers/unit, which handlers/boot
// cannot import.

// KMaxHandleNameChars is the limit of the input box (setMaxLength(8)), in characters.
const KMaxHandleNameChars = 8

// nextCodePoint: nextCodePoint(s, i), the next code point of strictly valid UTF-8, or -1
// (overlong form, surrogate, > U+10FFFF, truncated).
func nextCodePoint(s string, i *int) int32 {
	lead := s[*i]
	var length int
	switch {
	case lead < 0x80:
		length = 1
	case lead>>5 == 0x6:
		length = 2
	case lead>>4 == 0xE:
		length = 3
	case lead>>3 == 0x1E:
		length = 4
	}
	if length == 0 || *i+length > len(s) {
		return -1
	}
	var cp int32
	switch length {
	case 1:
		cp = int32(lead)
	case 2:
		cp = int32(lead & 0x1F)
	case 3:
		cp = int32(lead & 0x0F)
	default:
		cp = int32(lead & 0x07)
	}
	for k := 1; k < length; k++ {
		b := s[*i+k]
		if b&0xC0 != 0x80 {
			return -1
		}
		cp = cp<<6 | int32(b&0x3F)
	}
	minForLength := [...]int32{0, 0, 0x80, 0x800, 0x10000}
	if cp < minForLength[length] || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) {
		return -1
	}
	*i += length
	return cp
}

// forbiddenInName reports a code point that a name cannot contain (control, "<" ">",
// invisible or bidirectional formatting, or -1: invalid UTF-8).
func forbiddenInName(cp int32) bool {
	return cp < 0x20 || cp == 0x7F || (cp >= 0x80 && cp <= 0x9F) || cp == '<' || cp == '>' ||
		(cp >= 0x200B && cp <= 0x200F) || (cp >= 0x2028 && cp <= 0x202E) ||
		(cp >= 0x2060 && cp <= 0x206F) || cp == 0xFEFF
}

// blankInName reports a space (ASCII, non-breaking, ideographic).
func blankInName(cp int32) bool { return cp == ' ' || cp == 0xA0 || cp == 0x3000 }

// AcceptableHandleName is acceptableHandleName(name) of DeckEdit.cpp: strictly valid UTF-8,
// 1 to 8 characters of which at least one is not a space, no control character, no "<" ">",
// and no invisible or bidirectional formatting character.
func AcceptableHandleName(name string) bool {
	chars := 0
	visible := false
	for i := 0; i < len(name); chars++ {
		cp := nextCodePoint(name, &i)
		if forbiddenInName(cp) {
			return false
		}
		if !blankInName(cp) {
			visible = true
		}
	}
	return visible && chars <= KMaxHandleNameChars
}

// SanitizeHandleName returns the name brought down to the rule of AcceptableHandleName: the
// rejected characters and invalid UTF-8 removed, 8 characters at most; "" if nothing visible
// remains. Intended deviation (E11): CreateUser stored the name as is.
func SanitizeHandleName(name string) string {
	var kept []byte
	chars := 0
	visible := false
	for i := 0; i < len(name) && chars < KMaxHandleNameChars; {
		start := i
		cp := nextCodePoint(name, &i)
		if cp < 0 {
			i = start + 1 // invalid byte skipped
			continue
		}
		if forbiddenInName(cp) {
			continue
		}
		kept = append(kept, name[start:i]...)
		chars++
		if !blankInName(cp) {
			visible = true
		}
	}
	if !visible {
		return ""
	}
	return string(kept)
}
