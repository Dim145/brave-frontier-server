package web

import "strings"

// BreakableFrenchSpace returns the first mark of French text s that a breakable space sits
// next to ("" when none): a space (or a line break) before ":", ";", "?", "!", "»", or after
// "«". French typography holds them with a no-break space: U+00A0 before ":", U+202F
// elsewhere. Used by the tests of the French texts (the site's catalog, the default texts).
func BreakableFrenchSpace(s string) string {
	for i, r := range s {
		switch r {
		case ':', ';', '?', '!', '»':
			if i > 0 && strings.ContainsRune(" \t\n", rune(s[i-1])) {
				return string(r)
			}
		case '«':
			if j := i + len("«"); j < len(s) && strings.ContainsRune(" \t\n", rune(s[j])) {
				return string(r)
			}
		}
	}
	return ""
}

// FrenchSpaces returns French text s with the breakable space next to a French mark made
// no-break: the space before ":" becomes U+00A0, the space before ";", "?", "!", "»" and the
// one after "«" become U+202F. Only an ordinary space (U+0020) changes: "GQ:", "https://", a
// tab or a line break stay as they are. A restricted Markdown code span (`…`, on one line) and
// a link address ("](…)") are copied untouched; a backslash escape is copied with its
// character. The result is stable: FrenchSpaces(FrenchSpaces(s)) == FrenchSpaces(s). Used on
// the operator's texts of the public site when its page is in French.
func FrenchSpaces(s string) string {
	if !strings.ContainsRune(s, ' ') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			b.WriteString(s[i : i+2])
			i += 2
			continue
		case c == '`':
			line := s[i+1:]
			if nl := strings.IndexByte(line, '\n'); nl >= 0 {
				line = line[:nl]
			}
			if end := strings.IndexByte(line, '`'); end > 0 {
				b.WriteString(s[i : i+end+2])
				i += end + 2
				continue
			}
		case c == ']' && strings.HasPrefix(s[i:], "]("):
			line := s[i:]
			if nl := strings.IndexByte(line, '\n'); nl >= 0 {
				line = line[:nl]
			}
			if end := strings.IndexByte(line, ')'); end > 0 {
				b.WriteString(s[i : i+end+1])
				i += end + 1
				continue
			}
		case c == ' ':
			next := s[i+1:]
			switch {
			case strings.HasPrefix(next, ":"):
				b.WriteString("\u00a0")
				i++
				continue
			case strings.HasPrefix(next, ";"), strings.HasPrefix(next, "?"), strings.HasPrefix(next, "!"), strings.HasPrefix(next, "»"):
				b.WriteString("\u202f")
				i++
				continue
			}
		case strings.HasPrefix(s[i:], "« "):
			b.WriteString("«\u202f")
			i += len("« ")
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}
