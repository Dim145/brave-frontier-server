package server

// Go extension (X12, docs/intended-deviations.md): GET /bf/gme/languageCheck.php, the languages
// offered by the language screen of the patched client (scripts/patch-apk.sh --language,
// docs/accounts-client.md § 8). The C++ server does not serve this page (404) and the
// original client never calls it: only the button added by the patch opens that screen
// (OptionLangScene, scene 90005), which requests it at each opening. Since batch B3
// (extension X13), French is offered there only if its column is served
// (server/client_texts.json taken).

import (
	"fmt"
	"net/http"
	"strings"

	"bfserver/internal/forge"
)

// LanguageCodes are the keys that OptionLangScene::onCheckLanguageAvailResult reads
// (0x17721d8 of libgame.so arm64), in its order. A button is active only if its value is the
// integer 1; a missing key, or another value, leaves it greyed out. English has no key: its
// button is always active.
var LanguageCodes = []string{"fr", "pt", "ru", "it", "de", "es", "th", "id", "vi"}

// DefaultLanguages are the languages for which the Global client has a text column, with
// their official translations (Spanish, Portuguese, Thai, Indonesian, Vietnamese), and
// French (batch B3), which is offered only if its column is served (ColumnLanguages).
// German, Italian and Russian have no column (lock 3, docs/accounts-client.md § 8): choosing
// them would crash a client that does not have one; the --language patch greys them out anyway.
var DefaultLanguages = []string{"es", "pt", "th", "id", "vi", "fr"}

// ColumnLanguages are the languages whose text column is not in the Global client's
// dictionaries, but published by the server (server/client_texts.json, extension X13): the
// page offers them only if their column is served, never one without the other.
var ColumnLanguages = []string{"fr"}

// NoColumnLanguages are the languages that can be offered without a text column in the
// --language client; the server accepts them, but reports it at startup (the patch greys them
// out).
var NoColumnLanguages = []string{"ru", "it", "de"}

// languageServed reports whether this language's column is served (forge, extension X13;
// replaced by the tests).
var languageServed = forge.ClientTextsServed

// offered reports whether the language is offered: listed and, for a language of
// ColumnLanguages, its column served.
func offered(code string, listed bool) bool {
	if !listed {
		return false
	}
	for _, c := range ColumnLanguages {
		if c == code {
			return languageServed(code)
		}
	}
	return true
}

// ParseLanguages reads BF_LANGUAGES: codes of LanguageCodes separated by commas (or
// spaces), "none" for none (English only). Empty: DefaultLanguages. An unknown or repeated
// code, or English (always offered), is rejected.
func ParseLanguages(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return append([]string(nil), DefaultLanguages...), nil
	case strings.EqualFold(v, "none"):
		return []string{}, nil
	}
	known := map[string]bool{}
	for _, c := range LanguageCodes {
		known[c] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		c := strings.ToLower(f)
		switch {
		case c == "en":
			return nil, fmt.Errorf("BF_LANGUAGES: English is always offered, do not list it")
		case !known[c]:
			return nil, fmt.Errorf("BF_LANGUAGES: unknown language %q (among %s, or none)", f, strings.Join(LanguageCodes, ", "))
		case seen[c]:
			return nil, fmt.Errorf("BF_LANGUAGES: %q twice", f)
		}
		seen[c] = true
		out = append(out, c)
	}
	if out == nil {
		return nil, fmt.Errorf("BF_LANGUAGES: empty list %q (none for no language)", v)
	}
	return out, nil
}

// LanguageCheckBody returns the JSON object of languageCheck.php, all the keys of
// LanguageCodes in their order, 1 for an offered language, 0 otherwise. French is offered
// only if its column is served (server/client_texts.json taken, extension X13). Example,
// default, without that file: {"fr":0,"pt":1,"ru":0,"it":0,"de":0,"es":1,"th":1,"id":1,"vi":1}
func LanguageCheckBody(langs []string) []byte {
	on := map[string]bool{}
	for _, c := range langs {
		on[c] = true
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range LanguageCodes {
		if i > 0 {
			b.WriteByte(',')
		}
		v := 0
		if offered(c, on[c]) {
			v = 1
		}
		fmt.Fprintf(&b, "%q:%d", c, v)
	}
	b.WriteByte('}')
	return []byte(b.String())
}

// handleLanguageCheck is GET /bf/gme/languageCheck.php (extension X12). The route exists only
// if Deps.Languages is not nil: otherwise 404, like the C++ server.
func (s *Server) handleLanguageCheck(rc *reqCtx) {
	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = LanguageCheckBody(s.d.Languages)
	rc.send(resp)
}

// routeLanguageCheck is called by New.
func (s *Server) routeLanguageCheck() {
	if s.d.Languages != nil {
		s.route("/bf/gme/languageCheck.php", http.MethodGet, s.handleLanguageCheck)
	}
}
