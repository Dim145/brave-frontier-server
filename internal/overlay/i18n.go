package overlay

// Texts of the package shown to the admin (verdicts, states, labels of the registry, effects
// of a change, form and import errors): English msgids, French in i18n_fr.json (docs/web.md
// "Language of the admin"). They are i18n.Msg and *i18n.Error values, put in the reader's
// language by the web layer (Ctx.Text, Ctx.Localize, {{tr .X}}); the MCP tools and the logs
// use English (String, Error). The audit summaries the package writes are stored with
// i18n.Encode.

import (
	_ "embed"
	"errors"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/overlay")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Raw returns a text that is data (a file name, a value, a text of another package not yet
// translated): it shows as it is in every language.
func Raw(s string) i18n.Msg { return i18n.Msg{ID: s} }

// pluralMsg returns one when n is 1, otherwise other (the rule "1 is singular").
func pluralMsg(n int, one, other i18n.Msg) i18n.Msg {
	if n == 1 {
		return one
	}
	return other
}

// list joins texts with commas ("a, b, c"); empty texts are skipped.
func list(parts ...i18n.Msg) i18n.Msg {
	var out i18n.Msg
	for _, p := range parts {
		switch {
		case p.IsZero():
		case out.IsZero():
			out = p
		default:
			out = tr.M("%s, %s", out, p)
		}
	}
	return out
}

// then joins two sentences with a space ("a b"); an empty one is skipped.
func then(a, b i18n.Msg) i18n.Msg {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	}
	return tr.M("%s %s", a, b)
}

// localized is an error of the package whose text is an i18n.Msg: Error is the English text,
// and errors.As finds the *i18n.Error that i18n.Localize puts in the reader's language.
func localized(m i18n.Msg) error { return &i18n.Error{Msg: m} }

// pathError is ErrPath for the path p (errors.Is(err, ErrPath) holds).
func pathError(p string) error {
	return &i18n.Error{Msg: tr.M("invalid overlay path: %q", p), Err: ErrPath}
}

// errMsg returns the text of err as a Msg: that of the first *i18n.Error of its chain (as
// i18n.Localize shows it), otherwise its plain text.
func errMsg(err error) i18n.Msg {
	var e *i18n.Error
	if errors.As(err, &e) && e != nil {
		return e.Msg
	}
	return Raw(err.Error())
}
