package web

// Texts of the public site, the in-game pages and the "Account" page, in English (default, the
// game's language) and in French: embedded catalogs i18n/en.json and i18n/fr.json, key ->
// text, with fmt verbs (%s, %d) for the values; Parts splits a text around its values so that
// the template formats them.
//
// The admin does not use these keyed catalogs: its English texts are the keys of the catalogs
// of internal/i18n (tr, trs, trn, trParts and lang in its templates, tr.go; MsgParts).

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"bfserver/internal/i18n"
)

//go:embed i18n/*.json
var i18nFS embed.FS

// Langs lists the served languages, the first one being the default.
var Langs = []string{"en", "fr"}

// Catalog holds the texts of each language.
type Catalog struct {
	msgs map[string]map[string]string
}

func loadCatalog() (*Catalog, error) {
	c := &Catalog{msgs: map[string]map[string]string{}}
	for _, lang := range Langs {
		data, err := i18nFS.ReadFile("i18n/" + lang + ".json")
		if err != nil {
			return nil, err
		}
		m := map[string]string{}
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("web: i18n/%s.json: %w", lang, err)
		}
		c.msgs[lang] = m
	}
	return c, nil
}

var defaultCatalog = func() *Catalog {
	c, err := loadCatalog()
	if err != nil {
		panic(err)
	}
	return c
}()

// ValidLang reports whether the language is served.
func ValidLang(lang string) bool {
	for _, l := range Langs {
		if l == lang {
			return true
		}
	}
	return false
}

// T returns the text of key in lang (fallback to English, then to the key itself), formatted
// with args.
func (c *Catalog) T(lang, key string, args ...any) string {
	msg, ok := c.msgs[lang][key]
	if !ok {
		if msg, ok = c.msgs["en"][key]; !ok {
			return key
		}
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// Keys returns the keys of a language (tests: both catalogs have the same ones).
func (c *Catalog) Keys(lang string) []string {
	out := make([]string, 0, len(c.msgs[lang]))
	for k := range c.msgs[lang] {
		out = append(out, k)
	}
	return out
}

// Parts returns the text of key in lang split around its values (the %s, at the place the
// text of each language gives them), without empty pieces. The template formats each value
// and escapes each piece: the catalog stays text, never HTML. A key that is in neither the
// language nor English is read as an i18n msgid of the admin (MsgParts), so that
// {{parts lang "Text %s"}} also works for an admin text.
func (c *Catalog) Parts(lang, key string, args ...string) []Part {
	values := make([]any, len(args))
	for i, a := range args {
		values[i] = a
	}
	_, inLang := c.msgs[lang][key]
	_, inEn := c.msgs["en"][key]
	if !inLang && !inEn {
		return MsgParts(lang, i18n.Admin.M(key, values...))
	}
	return splitParts(func(marks []any) string { return c.T(lang, key, marks...) }, values)
}

// T returns the text of a key of the embedded catalog.
func T(lang, key string, args ...any) string { return defaultCatalog.T(lang, key, args...) }

// Parts returns the text of a key of the embedded catalog split around its values.
func Parts(lang, key string, args ...string) []Part { return defaultCatalog.Parts(lang, key, args...) }

// DefaultCatalog returns the embedded catalog (tests).
func DefaultCatalog() *Catalog { return defaultCatalog }

// PickLang returns the language of a public-site request: ?lang= if it is served, otherwise
// the default language. No cookie.
func PickLang(query, def string) string {
	q := strings.ToLower(strings.TrimSpace(query))
	if ValidLang(q) {
		return q
	}
	if ValidLang(def) {
		return def
	}
	return Langs[0]
}
