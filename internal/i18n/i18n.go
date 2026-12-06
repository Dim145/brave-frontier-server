// Package i18n translates the texts of the web admin (docs/web.md "Language of the admin").
//
// English is the source language: the English text written in the code is also the key
// (msgid) of the catalogs, gettext style. A catalog maps each English text to its text in
// another language ("fr"); there is no English catalog. A msgid without an entry shows as
// itself, so a missing translation falls back to English.
//
// Each package that owns texts has its own catalog, registered under a domain (Domain): two
// packages may translate the same English text differently. A lookup tries its domain, then
// the shared domains of the admin core, Admin then Web. There is no text without a domain:
// a package declares var tr = i18n.Domain("…") and writes tr.T, tr.M, tr.N, tr.Errorf.
//
// A msgid may end with "##context" to tell apart two uses of the same English text that
// translate differently ("Open##state", "Open##action"); the suffix never shows.
//
// Texts are formatted with fmt verbs (%s, %d). A text called without arguments is never
// passed through fmt: a literal "%" is written once. With arguments, write "%%".
//
// Packages that know nothing of HTTP return language-neutral values (Msg, *Error); the web
// layer puts them in the language of the request (Msg.In, Localize). Logs and the MCP tools use English (Msg.String, Error.Error).
//
// This package uses the standard library only, so that any package can import it.
package i18n

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source is the source language: the language of the msgids.
const Source = "en"

// The shared domains of the admin core: every lookup falls back to them, in this order, after
// its own domain. Admin is the catalog of internal/webadmin (core pages and handlers), Web the
// catalog of internal/web (layouts and components).
const (
	Admin Domain = "admin"
	Web   Domain = "web"
)

// langs lists the languages of the admin, the source language first.
var langs = []string{Source, "fr"}

// contextSep starts the context suffix of a msgid.
const contextSep = "##"

var (
	mu       sync.RWMutex
	catalogs = map[string]map[Domain]map[string]string{} // lang -> domain -> msgid -> text
)

// Langs returns the languages of the admin, the source language first.
func Langs() []string { return append([]string(nil), langs...) }

// Valid reports whether lang is a language of the admin.
func Valid(lang string) bool {
	for _, l := range langs {
		if l == lang {
			return true
		}
	}
	return false
}

// Register adds the entries of a catalog (msgid -> text) for a language and a domain. The same
// msgid may be registered twice in a domain with the same text; with two different texts it
// returns an error and registers nothing. Two domains never conflict. The source language has
// no catalog.
func Register(lang, domain string, entries map[string]string) error {
	if !Valid(lang) || lang == Source {
		return fmt.Errorf("i18n: no catalog for language %q", lang)
	}
	if domain == "" {
		return fmt.Errorf("i18n: %s catalog: empty domain", lang)
	}
	d := Domain(domain)
	mu.Lock()
	defer mu.Unlock()
	cat := catalogs[lang][d]
	var conflicts []string
	for id, text := range entries {
		if id == "" {
			return fmt.Errorf("i18n: %s/%s catalog: empty msgid", lang, domain)
		}
		if old, ok := cat[id]; ok && old != text {
			conflicts = append(conflicts, fmt.Sprintf("%q: %q and %q", id, old, text))
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return fmt.Errorf("i18n: %s/%s catalog: msgid registered with two texts (add a ##context): %s",
			lang, domain, strings.Join(conflicts, "; "))
	}
	if catalogs[lang] == nil {
		catalogs[lang] = map[Domain]map[string]string{}
	}
	if cat == nil {
		cat = make(map[string]string, len(entries))
		catalogs[lang][d] = cat
	}
	for id, text := range entries {
		cat[id] = text
	}
	return nil
}

// MustRegisterJSON registers a catalog written as a flat JSON object {"English": "text"} (the
// i18n_<lang>.json file embedded by a package) under a domain. It panics on an invalid file or
// a conflict: call it from an init.
func MustRegisterJSON(lang, domain string, data []byte) {
	var entries map[string]string
	if err := json.Unmarshal(data, &entries); err != nil {
		panic(fmt.Sprintf("i18n: %s/%s catalog: %v", lang, domain, err))
	}
	if err := Register(lang, domain, entries); err != nil {
		panic(err)
	}
}

// Has reports whether msgid has an entry in the catalog of lang for the domain d or one of the
// shared domains (always true for the source language).
func Has(lang string, d Domain, msgid string) bool {
	if lang == Source {
		return true
	}
	_, ok := lookup(lang, d, msgid)
	return ok
}

// Known reports whether msgid is a text of the catalogs: an entry of d or of a shared domain in
// the catalog of any language. A string that is not known is data, not a text of the code
// (the template function tr writes it escaped).
func Known(d Domain, msgid string) bool {
	for _, lang := range langs {
		if lang == Source {
			continue
		}
		if _, ok := lookup(lang, d, msgid); ok {
			return true
		}
	}
	return false
}

// Domains returns the domains registered for lang, sorted (completeness tests).
func Domains(lang string) []Domain {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Domain, 0, len(catalogs[lang]))
	for d := range catalogs[lang] {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Entries returns a copy of the catalog of lang for the domain d alone (completeness tests).
func Entries(lang string, d Domain) map[string]string {
	mu.RLock()
	defer mu.RUnlock()
	out := make(map[string]string, len(catalogs[lang][d]))
	for k, v := range catalogs[lang][d] {
		out[k] = v
	}
	return out
}

// Chain returns the domains a lookup in d tries, in order: d, then Admin, then Web (each once).
func (d Domain) Chain() []Domain {
	out := []Domain{d}
	for _, s := range []Domain{Admin, Web} {
		if s != d {
			out = append(out, s)
		}
	}
	return out
}

func lookup(lang string, d Domain, msgid string) (string, bool) {
	mu.RLock()
	defer mu.RUnlock()
	byDomain := catalogs[lang]
	if byDomain == nil {
		return "", false
	}
	for _, dom := range d.Chain() {
		if text, ok := byDomain[dom][msgid]; ok {
			return text, true
		}
	}
	return "", false
}

// StripContext returns the msgid without its "##context" suffix.
func StripContext(msgid string) string {
	if i := strings.LastIndex(msgid, contextSep); i >= 0 {
		return msgid[:i]
	}
	return msgid
}

// ---- Domain ---------------------------------------------------------------------------------

// Domain names the catalog of a package: the template namespace of a webadmin module
// ("calendrier"), the path in the repository of any other package ("internal/shop",
// "cmd/bfserver"), Admin or Web for the core: a path holds a "/", a namespace never does, so the
// two never meet.
// Each package declares its own once, var tr = i18n.Domain("…"), and makes its texts with it.
type Domain string

// T returns the text of msgid in lang, formatted with args (fmt verbs): the entry of the domain,
// otherwise of Admin, otherwise of Web. English, an unknown language or a missing entry: the
// msgid itself, without its context suffix. An argument that is a Msg, an error or a Value (Num,
// Pct, Date…) is first put in lang (Msg.In, Localize, Value.In). Without arguments the text is not passed through fmt.
func (d Domain) T(lang, msgid string, args ...any) string {
	text, ok := lookup(lang, d, msgid)
	if !ok {
		text = StripContext(msgid)
	}
	if len(args) == 0 {
		return text
	}
	return fmt.Sprintf(text, localizeArgs(lang, args)...)
}

// M returns the Msg of msgid with its arguments, in the domain d: a text put in a language
// later (Msg.In).
func (d Domain) M(msgid string, args ...any) Msg { return Msg{Domain: d, ID: msgid, Args: args} }

// N returns the Msg of msgid without arguments: for package-level tables and constants.
func (d Domain) N(msgid string) Msg { return Msg{Domain: d, ID: msgid} }

// Errorf returns an *Error of msgid with its arguments, in the domain d; the arguments that
// are errors become its cause (see Error).
func (d Domain) Errorf(msgid string, args ...any) *Error {
	var causes []error
	for _, a := range args {
		if err, ok := a.(error); ok && err != nil {
			causes = append(causes, err)
		}
	}
	e := &Error{Msg: d.M(msgid, args...)}
	switch len(causes) {
	case 0:
	case 1:
		e.Err = causes[0]
	default:
		e.Err = errors.Join(causes...)
	}
	return e
}

// Plural returns d.T(lang, one, args...) when n is 1, otherwise d.T(lang, other, args...): the
// rule "1 is singular" of most call sites. Both forms take the same arguments; a form without
// any fmt verb ("1 player") is used without them. A call site whose rule differs (0 singular,
// for instance) picks the form itself and calls T.
func (d Domain) Plural(lang string, n int, one, other string, args ...any) string {
	id := PluralID(n, one, other)
	if !HasVerb(id) {
		return d.T(lang, id)
	}
	return d.T(lang, id, args...)
}

// PluralID returns one when n is 1, otherwise other (the rule of Domain.Plural).
func PluralID(n int, one, other string) string {
	if n == 1 {
		return one
	}
	return other
}

// HasVerb reports whether the msgid (without its context) holds a fmt verb.
func HasVerb(msgid string) bool { return strings.Contains(StripContext(msgid), "%") }

// localizeArgs returns args with each Msg, error and Value put in lang.
func localizeArgs(lang string, args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case Msg:
			out[i] = v.In(lang)
		case *Msg:
			if v == nil {
				out[i] = ""
			} else {
				out[i] = v.In(lang)
			}
		case error:
			out[i] = Localize(lang, v)
		case Value: // Num, Pct, Date, DateTime, DayMonth
			out[i] = v.In(lang)
		default:
			out[i] = a
		}
	}
	return out
}

// ---- Msg ------------------------------------------------------------------------------------

// Msg is a text that is not yet in a language: its domain, its msgid and its arguments. An
// argument that is itself a Msg or an error is put in the same language. Made by Domain.M and
// Domain.N.
type Msg struct {
	Domain Domain
	ID     string
	Args   []any
}

// In returns the text in lang.
func (m Msg) In(lang string) string {
	if m.ID == "" {
		return ""
	}
	return m.Domain.T(lang, m.ID, m.Args...)
}

// String returns the English text (logs, MCP, exports).
func (m Msg) String() string { return m.In(Source) }

// MarshalJSON writes the English text: a Msg in a JSON answer (MCP tools, exports) reads as
// the text it stands for.
func (m Msg) MarshalJSON() ([]byte, error) { return json.Marshal(m.String()) }

// IsZero reports whether the Msg is empty.
func (m Msg) IsZero() bool { return m.ID == "" && len(m.Args) == 0 }

// ---- Error ----------------------------------------------------------------------------------

// Error is an error whose message can be shown in the language of the reader. Error() is the
// English text; Localize (or In) gives it in another language.
//
// Err is the cause, optional. Domain.Errorf sets it from the arguments that are errors: one error
// argument becomes Err, several are joined with errors.Join. Unwrap returns Err, so that
// errors.Is and errors.As see through an *Error to the errors it was built from. The text of
// a cause shows only where the msgid places it (a %v argument); Err itself is never printed.
type Error struct {
	Msg Msg
	Err error
}

// Error returns the English text.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Msg.String()
}

// In returns the text in lang.
func (e *Error) In(lang string) string {
	if e == nil {
		return ""
	}
	return e.Msg.In(lang)
}

// Unwrap returns the cause (nil: none).
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Localize returns the text of err for a reader of lang: the text of the first *Error in its
// chain (errors.As), in lang, otherwise err.Error(). A wrapper made with fmt.Errorf("…: %w",
// err) around an *Error shows the *Error only: its own prefix is a detail for the logs.
// A nil error gives "".
func Localize(lang string, err error) string {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e.In(lang)
	}
	return err.Error()
}

// ---- Stored texts ---------------------------------------------------------------------------

// storedPrefix starts a string written by Encode. It cannot start a human sentence, and it is
// plain ASCII, safe in any text column.
const storedPrefix = "i18n:1:"

// storedMsg and storedArg are the JSON form of an encoded Msg. Each argument keeps its kind,
// so that %d still receives an integer after a round trip.
type storedMsg struct {
	Domain string      `json:"d,omitempty"`
	ID     string      `json:"id"`
	Args   []storedArg `json:"args,omitempty"`
}

type storedArg struct {
	S *string    `json:"s,omitempty"`
	I *int64     `json:"i,omitempty"`
	U *uint64    `json:"u,omitempty"`
	F *float64   `json:"f,omitempty"`
	B *bool      `json:"b,omitempty"`
	M *storedMsg `json:"m,omitempty"`
	// Arguments formatted in the reader's language (format.go).
	N *int64      `json:"n,omitempty"`
	P *float64    `json:"p,omitempty"`
	T *storedTime `json:"t,omitempty"`
}

// Encode returns m as a language-neutral string for a text column, its domain and msgid
// included; Decode gives it back in a language. Arguments keep their kind for strings, booleans, integers and floats (named types
// included); a Msg or an *Error stays a Msg; Num, Pct, Date, DateTime and DayMonth keep their
// type (formatted in the language of Decode); any other error, and any other value, is stored
// as its text (err.Error(), fmt.Sprint).
func Encode(m Msg) string {
	b, err := json.Marshal(encodeMsg(m))
	if err != nil { // not reachable: only strings and numbers
		return m.String()
	}
	return storedPrefix + string(b)
}

func encodeMsg(m Msg) *storedMsg {
	s := &storedMsg{Domain: string(m.Domain), ID: m.ID}
	for _, a := range m.Args {
		s.Args = append(s.Args, encodeArg(a))
	}
	return s
}

func encodeArg(a any) storedArg {
	switch v := a.(type) {
	case Msg:
		return storedArg{M: encodeMsg(v)}
	case *Msg:
		if v != nil {
			return storedArg{M: encodeMsg(*v)}
		}
		return text("")
	case *Error:
		if v != nil {
			return storedArg{M: encodeMsg(v.Msg)}
		}
		return text("")
	case error:
		var e *Error
		if errors.As(v, &e) && e != nil {
			return storedArg{M: encodeMsg(e.Msg)}
		}
		return text(v.Error())
	case Num:
		n := int64(v)
		return storedArg{N: &n}
	case Pct:
		f := float64(v)
		return storedArg{P: &f}
	case Date:
		return encodeTime(kindDate, time.Time(v))
	case DateTime:
		return encodeTime(kindDateTime, time.Time(v))
	case DayMonth:
		return encodeTime(kindDayMonth, time.Time(v))
	case fmt.Stringer:
		return text(v.String())
	case string:
		return text(v)
	case bool:
		return storedArg{B: &v}
	case int:
		return integer(int64(v))
	case int8:
		return integer(int64(v))
	case int16:
		return integer(int64(v))
	case int32:
		return integer(int64(v))
	case int64:
		return integer(v)
	case uint:
		return unsigned(uint64(v))
	case uint8:
		return unsigned(uint64(v))
	case uint16:
		return unsigned(uint64(v))
	case uint32:
		return unsigned(uint64(v))
	case uint64:
		return unsigned(v)
	case float32:
		f := float64(v)
		return storedArg{F: &f}
	case float64:
		return storedArg{F: &v}
	}
	// Named types (type count int32): by their kind.
	switch rv := reflect.ValueOf(a); rv.Kind() {
	case reflect.String:
		return text(rv.String())
	case reflect.Bool:
		b := rv.Bool()
		return storedArg{B: &b}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return integer(rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return unsigned(rv.Uint())
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		return storedArg{F: &f}
	}
	return text(fmt.Sprint(a))
}

func text(s string) storedArg     { return storedArg{S: &s} }
func integer(n int64) storedArg   { return storedArg{I: &n} }
func unsigned(n uint64) storedArg { return storedArg{U: &n} }
func (a storedArg) value() any {
	switch {
	case a.M != nil:
		return a.M.msg()
	case a.N != nil:
		return Num(*a.N)
	case a.P != nil:
		return Pct(*a.P)
	case a.T != nil:
		return a.T.value()
	case a.I != nil:
		return *a.I
	case a.U != nil:
		return *a.U
	case a.F != nil:
		return *a.F
	case a.B != nil:
		return *a.B
	case a.S != nil:
		return *a.S
	}
	return ""
}

// legacyDomains maps the domains used before 2026-12-06 to their names since. The admin tables
// were rewritten by the migration 06122026_I18nDomainsEnglish, but the journal keeps its rows
// as written: its texts are read through this map. The map goes after one release; the journal
// rows written before then will show their texts in English (the msgid) from then on.
var legacyDomains = map[string]string{"atelier": "workshop", "avis": "bounties", "calendrier": "calendar",
	"defis": "challenges", "evenements": "events", "cadeaux": "gifts", "raids-guilde": "guild-raids", "annonces": "news",
	"surcouche": "overlay", "joueurs": "players", "portails": "gates", "boutique": "shop", "site-public": "public-site",
	"recherche": "search", "internal/atelier": "internal/workshop", "internal/contenus": "internal/contentexport"}

func (s *storedMsg) msg() Msg {
	d := s.Domain
	if n, ok := legacyDomains[d]; ok {
		d = n
	}
	m := Msg{Domain: Domain(d), ID: s.ID}
	for _, a := range s.Args {
		m.Args = append(m.Args, a.value())
	}
	return m
}

// DecodeMsg returns the Msg of a string written by Encode; false for any other string.
func DecodeMsg(stored string) (Msg, bool) {
	rest, ok := strings.CutPrefix(stored, storedPrefix)
	if !ok {
		return Msg{}, false
	}
	var s storedMsg
	if err := json.Unmarshal([]byte(rest), &s); err != nil || s.ID == "" {
		return Msg{}, false
	}
	return s.msg(), true
}

// Decode returns a stored text in lang. A string that Encode did not write (rows written
// before the admin was bilingual, in French) is returned as it is.
func Decode(lang, stored string) string {
	m, ok := DecodeMsg(stored)
	if !ok {
		return stored
	}
	return m.In(lang)
}
