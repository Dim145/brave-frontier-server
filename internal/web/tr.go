package web

// Texts of the admin in the templates (docs/web.md "Language of the admin"): the functions tr,
// trs, trn, trParts, lang and decode, bound to the language of a template set and to the
// domain of the page's namespace (the ns of AddPages; the core's pages are "admin"). A lookup
// tries that domain, then admin, then web (internal/i18n), so the layouts and components,
// executed inside the set of a module, find their texts in the web catalog.
//
// Escaping. A msgid of the catalogs is text of the code, not data: tr returns it as HTML, as a
// text written in the template was, with each argument escaped exactly as {{.X}} escapes it
// (htmlArg). Anything else (a string that is not a msgid: a value of the page) is returned as
// a plain string, which the template escapes like any value. trs always returns a plain
// string: for a value passed to dict or to another template, escaped where it is printed.

import (
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"reflect"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
)

// catalogAdminFR is the French catalog of the admin texts of the layouts and components (domain
// i18n.Web). The keyed catalogs i18n/*.json are those of the public site and in-game pages.
//
//go:embed i18n_admin_fr.json
var catalogAdminFR []byte

// tr is the domain of the texts of this package: the layouts and components of the admin.
var tr = i18n.Web

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogAdminFR) }

// trFuncs returns the text functions of a template set: language lang, domain d.
func trFuncs(lang string, d i18n.Domain) template.FuncMap {
	return template.FuncMap{
		// tr returns a text in the language of the page: {{tr "Delete %s?" .Name}}; {{tr .Label}}
		// for an i18n.Msg (its own domain) or a msgid held in a variable.
		"tr": func(first any, args ...any) (any, error) {
			m, err := trMsg(d, first, args)
			if err != nil {
				return nil, err
			}
			return msgHTML(lang, m), nil
		},
		// trs is tr as a plain string: (dict "text" (trs "Calendar")).
		"trs": func(first any, args ...any) (string, error) {
			m, err := trMsg(d, first, args)
			if err != nil {
				return "", err
			}
			return plain(lang, m), nil
		},
		// trn picks the singular (n is 1) or the plural msgid: {{trn .N "%d file" "%d files" .N}}.
		"trn": func(n any, one, other string, args ...any) (any, error) {
			count, ok := toInt(n)
			if !ok {
				return nil, fmt.Errorf("trn: count %T is not an integer", n)
			}
			id := i18n.PluralID(count, one, other)
			if !i18n.HasVerb(id) {
				args = nil
			}
			return msgHTML(lang, d.M(id, args...)), nil
		},
		// trParts is a text split around its values, which the template formats:
		// {{range trParts "The file %s is published" .Name}}{{if .Value}}<code>{{.Text}}</code>{{else}}{{.Text}}{{end}}{{end}}.
		"trParts": func(first any, args ...any) ([]Part, error) {
			m, err := trMsg(d, first, args)
			if err != nil {
				return nil, err
			}
			return MsgParts(lang, m), nil
		},
		// lang returns the language of the page ("en", "fr"), for the helpers that take one
		// ({{num lang .N}}) and <html lang>.
		"lang": func() string { return lang },
		// decode returns a text stored with i18n.Encode (audit summaries…) in the language of the
		// page; any other string as it is.
		"decode": func(stored string) string { return i18n.Decode(lang, stored) },
	}
}

// trMsg returns the Msg of a call of tr: a string is a msgid of the domain d, with args; an
// i18n.Msg (or *i18n.Error) carries its own domain and arguments.
func trMsg(d i18n.Domain, first any, args []any) (i18n.Msg, error) {
	var m i18n.Msg
	switch v := first.(type) {
	case string:
		return d.M(v, args...), nil
	case i18n.Msg:
		m = v
	case *i18n.Msg:
		if v != nil {
			m = *v
		}
	case *i18n.Error:
		if v != nil {
			m = v.Msg
		}
	default:
		return i18n.Msg{}, fmt.Errorf("tr: %T is neither a msgid nor an i18n.Msg", first)
	}
	if len(args) > 0 {
		return i18n.Msg{}, fmt.Errorf("tr: an i18n.Msg (%q) takes no more arguments", m.ID)
	}
	return m, nil
}

// msgHTML returns m in lang for a template: template.HTML for a msgid of the catalogs (its
// arguments escaped by htmlArg), a plain string for any other text.
func msgHTML(lang string, m i18n.Msg) any {
	if m.ID == "" {
		return ""
	}
	if !i18n.Known(m.Domain, m.ID) {
		return plain(lang, m)
	}
	if len(m.Args) == 0 {
		return template.HTML(m.Domain.T(lang, m.ID))
	}
	safe := make([]any, len(m.Args))
	for i, a := range m.Args {
		safe[i] = htmlArg(lang, a)
	}
	return template.HTML(m.Domain.T(lang, m.ID, safe...))
}

// plain returns m in lang as a plain string. A string that is not a msgid of the catalogs and
// has no arguments is data: it comes back exactly as it is (no "##" suffix removed).
func plain(lang string, m i18n.Msg) string {
	if len(m.Args) == 0 && !i18n.Known(m.Domain, m.ID) {
		return m.ID
	}
	return m.In(lang)
}

// htmlArg returns an argument of tr as {{.X}} writes it in a text node: numbers and booleans
// as they are (so that %d and %.1f still format them), template.HTML as it is, anything else
// as its escaped text. An i18n.Msg, an *i18n.Error or an i18n.Value (Num, Pct, Date…) is put
// in lang first (a msgid of the catalogs as HTML, like tr), any other error is its escaped
// text.
func htmlArg(lang string, a any) any {
	switch v := a.(type) {
	case nil:
		return escapeValue(a)
	case i18n.Msg:
		return asHTML(msgHTML(lang, v))
	case *i18n.Msg:
		if v == nil {
			return template.HTML("")
		}
		return asHTML(msgHTML(lang, *v))
	case error:
		var e *i18n.Error
		if errors.As(v, &e) && e != nil {
			return asHTML(msgHTML(lang, e.Msg))
		}
		return escapeValue(v.Error())
	case i18n.Value: // Num, Pct, Date…: their text in lang, escaped
		return escapeValue(v.In(lang))
	}
	switch reflect.ValueOf(a).Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint,
		reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64:
		if _, ok := a.(fmt.Stringer); !ok {
			return a
		}
	}
	return escapeValue(a)
}

// asHTML returns what msgHTML returned as HTML: a plain string escaped.
func asHTML(v any) template.HTML {
	if h, ok := v.(template.HTML); ok {
		return h
	}
	return escapeValue(v)
}

// htmlReplacer escapes a text as html/template does in a text node (its own htmlEscaper). The
// exported template.HTMLEscaper is text/template's: it does not escape "+", and it escapes a
// template.HTML value.
var htmlReplacer = strings.NewReplacer("\x00", "\uFFFD", `"`, "&#34;", "&", "&amp;", "'", "&#39;", "+", "&#43;",
	"<", "&lt;", ">", "&gt;")

// escapeValue returns a value as {{.X}} writes it in a text node: template.HTML as it is, any
// other value (pointers followed to a Stringer, an error or a plain value) as its fmt.Sprint
// text, escaped.
func escapeValue(a any) template.HTML {
	if h, ok := a.(template.HTML); ok {
		return h
	}
	return template.HTML(htmlReplacer.Replace(fmt.Sprint(indirect(a))))
}

var (
	errorType       = reflect.TypeFor[error]()
	fmtStringerType = reflect.TypeFor[fmt.Stringer]()
)

// indirect follows pointers until a value that is a fmt.Stringer, an error, not a pointer or
// a nil pointer, as html/template does before printing a value.
func indirect(a any) any {
	if a == nil {
		return nil
	}
	v := reflect.ValueOf(a)
	for !v.Type().Implements(fmtStringerType) && !v.Type().Implements(errorType) && v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	return v.Interface()
}

// toInt reads the count of trn.
func toInt(v any) (int, bool) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int(rv.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int(rv.Uint()), true
	}
	return 0, false
}

// ---- Parts ----------------------------------------------------------------------------------

// Part is a piece of a text split around its values (Parts, MsgParts): plain text, or a value
// (Value) that the template formats (bold, link).
type Part struct {
	Text  string
	Value bool
}

// partMark marks a value in a text, while the text is being split.
const partMark = "\x01"

// MsgParts returns the text of m in lang split around its values, at the place the text of
// the language gives them, without empty pieces. Each value is formatted with its own verb
// (%d, %s, %.1f…); a value that is an i18n.Msg or an error is put in lang first. The template
// escapes each piece: the result is text, never HTML.
func MsgParts(lang string, m i18n.Msg) []Part {
	values := make([]any, len(m.Args))
	for i, a := range m.Args {
		switch v := a.(type) {
		case i18n.Msg:
			values[i] = v.In(lang)
		case *i18n.Msg:
			values[i] = ""
			if v != nil {
				values[i] = v.In(lang)
			}
		case error:
			values[i] = i18n.Localize(lang, v)
		case i18n.Value: // Num, Pct, Date…
			values[i] = v.In(lang)
		default:
			values[i] = a
		}
	}
	return splitParts(func(marks []any) string { return m.Domain.T(lang, m.ID, marks...) }, values)
}

// partArg stands for a value while the text is formatted: it writes a mark in the text, and
// keeps the value formatted with the verb the text gives it.
type partArg struct {
	i   int
	v   any
	out []string
}

// Format writes the mark of the value and records the value formatted with verb, flags, width
// and precision.
func (p partArg) Format(f fmt.State, verb rune) {
	directive := "%"
	for _, flag := range "+-# 0" {
		if f.Flag(int(flag)) {
			directive += string(flag)
		}
	}
	if w, ok := f.Width(); ok {
		directive += strconv.Itoa(w)
	}
	if prec, ok := f.Precision(); ok {
		directive += "." + strconv.Itoa(prec)
	}
	p.out[p.i] = fmt.Sprintf(directive+string(verb), p.v)
	_, _ = fmt.Fprint(f, partMark+strconv.Itoa(p.i)+partMark)
}

// splitParts formats a text with a mark for each value (format), then cuts it around the
// marks.
func splitParts(format func(marks []any) string, args []any) []Part {
	formatted := make([]string, len(args))
	marks := make([]any, len(args))
	for i, a := range args {
		marks[i] = partArg{i: i, v: a, out: formatted}
	}
	var out []Part
	for i, s := range strings.Split(format(marks), partMark) {
		if i%2 == 1 {
			if n, err := strconv.Atoi(s); err == nil && n >= 0 && n < len(args) {
				out = append(out, Part{Text: formatted[n], Value: true})
				continue
			}
		}
		if s != "" {
			out = append(out, Part{Text: s})
		}
	}
	return out
}
