package gme

import (
	"strings"
	"testing"
)

// Intended deviation (E11): the name of CreateUser follows the rule of DeckEdit; the rejected
// characters are removed and the excess cut, instead of being stored as is.
func TestSanitizeHandleName(t *testing.T) {
	for in, want := range map[string]string{
		"Ayaka":                    "Ayaka",
		"日本語の名前ok":                 "日本語の名前ok",
		"<3Ayaka>":                 "3Ayaka",
		"a\x00b\nc\x7fd":           "abcd",
		"a\u200bb\u202ec\ufeffd":   "abcd",
		"123456789":                "12345678",
		strings.Repeat("x", 1<<20): "xxxxxxxx",
		"\xc3\x28ok":               "(ok",
		"   ":                      "",
		"<<>>":                     "",
		"":                         "",
		" a ":                      " a ",
	} {
		got := SanitizeHandleName(in)
		if got != want {
			t.Errorf("SanitizeHandleName(%.20q) = %q, want %q", in, got, want)
		}
		if got != "" && !AcceptableHandleName(got) {
			t.Errorf("SanitizeHandleName(%.20q) = %q rejected by AcceptableHandleName", in, got)
		}
	}
}
