package adminauth

// Texts of the package shown to the admin (role names, rejections, audit summaries): English
// msgids, French in i18n_fr.json (docs/web.md "Language of the admin"). The errors are
// *i18n.Error, put in the reader's language by the web layer (Ctx.Localize); the audit
// summaries and reasons are stored with i18n.Encode and shown in the reader's language.

import (
	_ "embed"
	"errors"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/adminauth")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// encode returns a text for an audit column (Summary, Error): language-neutral, shown in the
// reader's language (i18n.Decode).
func encode(m i18n.Msg) string { return i18n.Encode(m) }

// storedError returns an error for the Error column of an audit entry: an *i18n.Error stays
// translatable, any other error is its text.
func storedError(err error) string {
	var e *i18n.Error
	if errors.As(err, &e) && e != nil {
		return i18n.Encode(e.Msg)
	}
	return err.Error()
}
