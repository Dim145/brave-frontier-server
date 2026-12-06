package i18n

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"
)

// td is the domain of the tests; other is a second domain, admin and web the shared ones.
var (
	td    = Domain("test")
	other = Domain("other")
)

func init() {
	MustRegisterJSON("fr", "other", []byte(`{
		"Test: the box": "Test : le carton",
		"Test: only in other": "Test : seulement dans other"
	}`))
	MustRegisterJSON("fr", "admin", []byte(`{
		"Test: Save": "Test : enregistrer",
		"Test: shared": "Test : partagé (admin)"
	}`))
	MustRegisterJSON("fr", "web", []byte(`{
		"Test: shared": "Test : partagé (web)",
		"Test: Cancel": "Test : annuler"
	}`))
	MustRegisterJSON("fr", "test", []byte(`{
		"Test: Delete %s?": "Test : supprimer %s ?",
		"Test: %d players": "Test : %d joueurs",
		"Test: 1 player": "Test : 1 joueur",
		"Test: Open##state": "Test : ouvert",
		"Test: Open##action": "Test : ouvrir",
		"Test: gift %s": "Test : cadeau %s",
		"Test: the box": "Test : la boîte",
		"Test: cannot read %s: %v": "Test : lecture de %s impossible : %v",
		"Test: file missing": "Test : fichier absent",
		"Test: 100%": "Test : 100 %",
		"Test: %s and %s": "Test : %[2]s puis %[1]s"
	}`))
}

func TestRegisterConflict(t *testing.T) {
	if err := Register("fr", "test", map[string]string{"Test: the box": "Test : la boîte"}); err != nil {
		t.Fatalf("same text twice: %v", err)
	}
	err := Register("fr", "test", map[string]string{"Test: the box": "Test : le carton", "Test: brand new": "Test : neuf"})
	if err == nil || !strings.Contains(err.Error(), "Test: the box") {
		t.Fatalf("conflict: %v", err)
	}
	if Has("fr", td, "Test: brand new") {
		t.Fatal("a rejected catalog registered part of its entries")
	}
	if td.T("fr", "Test: the box") != "Test : la boîte" {
		t.Fatal("conflict changed the first text")
	}
	if err := Register("en", "test", map[string]string{"a": "b"}); err == nil {
		t.Fatal("English catalog accepted")
	}
	if err := Register("de", "test", map[string]string{"a": "b"}); err == nil {
		t.Fatal("unknown language accepted")
	}
	if err := Register("fr", "", map[string]string{"a": "b"}); err == nil {
		t.Fatal("empty domain accepted")
	}
}

// TestDomains checks that two domains translate the same msgid each their own way, and the
// lookup order: the domain, then admin, then web.
func TestDomains(t *testing.T) {
	cases := []struct {
		d        Domain
		id, want string
	}{
		{td, "Test: the box", "Test : la boîte"},
		{other, "Test: the box", "Test : le carton"},
		{td, "Test: only in other", "Test: only in other"},
		{td, "Test: Save", "Test : enregistrer"},
		{td, "Test: Cancel", "Test : annuler"},
		{td, "Test: shared", "Test : partagé (admin)"},
		{Web, "Test: shared", "Test : partagé (web)"},
		{Web, "Test: Save", "Test : enregistrer"},
		{Admin, "Test: Cancel", "Test : annuler"},
		{"", "Test: Save", "Test : enregistrer"},
	}
	for _, c := range cases {
		if got := c.d.T("fr", c.id); got != c.want {
			t.Errorf("%q.T(fr, %q) = %q, want %q", c.d, c.id, got, c.want)
		}
	}
	if got := other.M("Test: the box").In("fr"); got != "Test : le carton" {
		t.Fatalf("Msg keeps its domain: %q", got)
	}
	if !Known(td, "Test: Cancel") || !Known(other, "Test: only in other") || Known(td, "Test: only in other") {
		t.Fatal("Known")
	}
	if e := Entries("fr", other); len(e) != 2 || e["Test: the box"] != "Test : le carton" {
		t.Fatalf("Entries: %v", e)
	}
	if ds := Domains("fr"); len(ds) != 4 || ds[0] != Admin || ds[3] != Web {
		t.Fatalf("Domains: %v", ds)
	}
	if c := Admin.Chain(); len(c) != 2 || c[0] != Admin || c[1] != Web {
		t.Fatalf("Chain: %v", c)
	}
}

func TestMustRegisterJSONPanics(t *testing.T) {
	for _, data := range []string{`{"Test: the box": "Test : autre"}`, `not json`} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", data)
				}
			}()
			MustRegisterJSON("fr", "test", []byte(data))
		}()
	}
}

func TestT(t *testing.T) {
	cases := []struct {
		lang, id string
		args     []any
		want     string
	}{
		{"fr", "Test: Delete %s?", []any{"Alice"}, "Test : supprimer Alice ?"},
		{"en", "Test: Delete %s?", []any{"Alice"}, "Test: Delete Alice?"},
		{"de", "Test: Delete %s?", []any{"Alice"}, "Test: Delete Alice?"},
		{"", "Test: Delete %s?", []any{"Alice"}, "Test: Delete Alice?"},
		{"fr", "Test: not in the catalog", nil, "Test: not in the catalog"},
		{"fr", "Test: Open##state", nil, "Test : ouvert"},
		{"fr", "Test: Open##action", nil, "Test : ouvrir"},
		{"en", "Test: Open##action", nil, "Test: Open"},
		{"fr", "Test: missing##ctx", nil, "Test: missing"},
		{"fr", "Test: 100%", nil, "Test : 100 %"},
		{"en", "Test: 100%", nil, "Test: 100%"},
		{"fr", "Test: %s and %s", []any{"a", "b"}, "Test : b puis a"},
		{"fr", "Test: %d players", []any{3}, "Test : 3 joueurs"},
	}
	for _, c := range cases {
		if got := td.T(c.lang, c.id, c.args...); got != c.want {
			t.Errorf("T(%q, %q, %v) = %q, want %q", c.lang, c.id, c.args, got, c.want)
		}
	}
}

func TestMsgArguments(t *testing.T) {
	box := td.N("Test: the box")
	m := td.M("Test: gift %s", box)
	if got := m.In("fr"); got != "Test : cadeau Test : la boîte" {
		t.Fatalf("fr: %q", got)
	}
	if got := td.M("Test: gift %s", other.N("Test: the box")).In("fr"); got != "Test : cadeau Test : le carton" {
		t.Fatalf("argument of another domain: %q", got)
	}
	if got := m.String(); got != "Test: gift Test: the box" {
		t.Fatalf("en: %q", got)
	}
	if got := td.T("fr", "Test: gift %s", &box); got != "Test : cadeau Test : la boîte" {
		t.Fatalf("*Msg: %q", got)
	}
	if got := td.T("fr", "Test: gift %s", td.Errorf("Test: file missing")); got != "Test : cadeau Test : fichier absent" {
		t.Fatalf("*Error argument: %q", got)
	}
	if got := fmt.Sprint(box); got != "Test: the box" {
		t.Fatalf("Stringer: %q", got)
	}
	if b, err := json.Marshal(map[string]any{"m": m}); err != nil || string(b) != `{"m":"Test: gift Test: the box"}` {
		t.Fatalf("JSON: %s %v", b, err)
	}
	if !(Msg{}).IsZero() || box.IsZero() || (Msg{}).In("fr") != "" {
		t.Fatal("IsZero")
	}
}

func TestN(t *testing.T) {
	label := td.N("Test: the box")
	if label.ID != "Test: the box" || label.Domain != td || label.Args != nil || label.In("fr") != "Test : la boîte" {
		t.Fatalf("N: %#v", label)
	}
}

func TestPlural(t *testing.T) {
	for _, c := range []struct {
		lang string
		n    int
		want string
	}{{"fr", 1, "Test : 1 joueur"}, {"fr", 0, "Test : 0 joueurs"}, {"fr", 2, "Test : 2 joueurs"}, {"en", 1, "Test: 1 player"}, {"en", 5, "Test: 5 players"}} {
		got := td.Plural(c.lang, c.n, "Test: 1 player", "Test: %d players", c.n)
		if got != c.want {
			t.Errorf("Plural(%s, %d) = %q, want %q", c.lang, c.n, got, c.want)
		}
	}
}

func TestErrors(t *testing.T) {
	missing := td.Errorf("Test: file missing")
	if missing.Error() != "Test: file missing" || Localize("fr", missing) != "Test : fichier absent" || missing.Unwrap() != nil {
		t.Fatalf("plain *Error: %q", missing.Error())
	}

	// An *Error wrapped by fmt.Errorf: Localize finds it, errors.Is too.
	wrapped := fmt.Errorf("loading the overlay: %w", missing)
	if got := Localize("fr", wrapped); got != "Test : fichier absent" {
		t.Fatalf("wrapped: %q", got)
	}
	if !errors.Is(wrapped, missing) {
		t.Fatal("errors.Is through fmt.Errorf")
	}

	// An Errorf whose arguments include an error: the text places it, Unwrap exposes it.
	e := td.Errorf("Test: cannot read %s: %v", "rules.json", fs.ErrNotExist)
	if got := e.In("fr"); got != "Test : lecture de rules.json impossible : file does not exist" {
		t.Fatalf("cause in fr: %q", got)
	}
	if got := e.Error(); got != "Test: cannot read rules.json: file does not exist" {
		t.Fatalf("cause in en: %q", got)
	}
	if !errors.Is(e, fs.ErrNotExist) || !errors.Is(fmt.Errorf("x: %w", e), fs.ErrNotExist) {
		t.Fatal("errors.Is does not reach the cause")
	}
	var pe *fs.PathError
	pathErr := &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}
	if !errors.As(td.Errorf("Test: cannot read %s: %v", "x", pathErr), &pe) || pe != pathErr {
		t.Fatal("errors.As does not reach the cause")
	}

	// The cause is itself an *Error: put in the same language.
	nested := td.Errorf("Test: cannot read %s: %v", "rules.json", missing)
	if got := Localize("fr", nested); got != "Test : lecture de rules.json impossible : Test : fichier absent" {
		t.Fatalf("nested: %q", got)
	}
	if !errors.Is(nested, missing) {
		t.Fatal("errors.Is on a nested *Error")
	}

	// Several error arguments: all reachable.
	two := td.Errorf("Test: %s and %s", fs.ErrExist, fs.ErrClosed)
	if !errors.Is(two, fs.ErrExist) || !errors.Is(two, fs.ErrClosed) {
		t.Fatal("several causes")
	}

	// Any other error: its text; nil: "".
	if Localize("fr", errors.New("plain")) != "plain" || Localize("fr", nil) != "" {
		t.Fatal("non-i18n error")
	}
	var nilErr *Error
	if nilErr.Error() != "" || nilErr.In("fr") != "" || nilErr.Unwrap() != nil {
		t.Fatal("nil *Error")
	}
}

func TestEncodeDecode(t *testing.T) {
	m := td.M("Test: cannot read %s: %v", "rules.json", other.N("Test: the box"))
	stored := Encode(m)
	if !strings.HasPrefix(stored, storedPrefix) || strings.ContainsRune(stored, 0) {
		t.Fatalf("stored: %q", stored)
	}
	if got := Decode("fr", stored); got != "Test : lecture de rules.json impossible : Test : le carton" {
		t.Fatalf("fr: %q", got)
	}
	if got := Decode("en", stored); got != "Test: cannot read rules.json: Test: the box" {
		t.Fatalf("en: %q", got)
	}

	// Arguments keep their kind: %d still gets an integer.
	type count int32
	for _, n := range []any{3, int64(3), uint8(3), count(3)} {
		if got := Decode("fr", Encode(td.M("Test: %d players", n))); got != "Test : 3 joueurs" {
			t.Errorf("%T: %q", n, got)
		}
	}
	if got, ok := DecodeMsg(stored); !ok || got.Domain != td || got.Args[1].(Msg).Domain != other {
		t.Fatalf("domains lost: %#v", got)
	}
	// The same msgid in another domain: its own text.
	if got := Decode("fr", Encode(other.N("Test: the box"))); got != "Test : le carton" {
		t.Fatalf("other domain: %q", got)
	}
	got, ok := DecodeMsg(Encode(td.M("x %v %v %v %s", 1.5, true, 2*time.Second, td.Errorf("Test: file missing"))))
	if !ok || got.In("fr") != "x 1.5 true 2s Test : fichier absent" {
		t.Fatalf("kinds: %v %q", ok, got.In("fr"))
	}

	// A text stored under a former domain name (a journal row) reads in the renamed domain,
	// nested ones too.
	MustRegisterJSON("fr", "gifts", []byte(`{"Test: legacy %s": "Test : ancien %s"}`))
	if got := Decode("fr", `i18n:1:{"d":"cadeaux","id":"Test: legacy %s","args":[{"m":{"d":"cadeaux","id":"Test: legacy %s","args":[{"s":"x"}]}}]}`); got != "Test : ancien Test : ancien x" {
		t.Fatalf("former domain: %q", got)
	}

	// Strings not written by Encode come back unchanged.
	for _, s := range []string{"", "Joueur supprimé.", "i18n:", "i18n:1:", "i18n:1:{broken", "i18n:2:{}", `i18n:1:{"id":""}`} {
		if got := Decode("fr", s); got != s {
			t.Errorf("Decode(%q) = %q", s, got)
		}
	}
}

func TestLangs(t *testing.T) {
	if l := Langs(); len(l) != 2 || l[0] != "en" || l[1] != "fr" {
		t.Fatalf("Langs: %v", l)
	}
	if !Valid("fr") || !Valid("en") || Valid("FR") || Valid("") {
		t.Fatal("Valid")
	}
	if !Has("en", td, "anything") || !Has("fr", td, "Test: the box") || Has("fr", td, "Test: nothing") || !Has("fr", td, "Test: Save") {
		t.Fatal("Has")
	}
}
