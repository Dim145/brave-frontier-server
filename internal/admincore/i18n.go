package admincore

// Texts of the package shown to the admin (rejections, labels, audit summaries): English
// msgids, French in i18n_fr.json (docs/web.md "Language of the admin"). The rejections
// (*Error) carry an i18n.Msg and unwrap to an *i18n.Error, so that the web layer shows them in
// the reader's language (Ctx.Localize); the …Label functions return an i18n.Msg; the audit
// summaries and reasons, and the error of a failed campaign, are stored with i18n.Encode and
// shown with i18n.Decode.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/admincore")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Plain returns a text that is not a text of the code (a name from the game tables, a text
// already in its final language) as an i18n.Msg: it is shown as it is in every language, even
// when it happens to be a msgid of a catalog. "" gives a zero Msg.
func Plain(text string) i18n.Msg {
	if text == "" {
		return i18n.Msg{}
	}
	return tr.M("%s", text)
}

// encode returns a text for an audit column (Summary, Error) or a stored text: language-neutral,
// shown in the reader's language (i18n.Decode). A zero Msg is "".
func encode(m i18n.Msg) string {
	if m.IsZero() {
		return ""
	}
	return i18n.Encode(m)
}
