package catalog

// Texts of the package shown to the admin (prize kinds, names made by the catalog when the
// game has none): English msgids, French in i18n_fr.json (docs/web.md "Language of the
// admin"). They are i18n.Msg values, put in the reader's language by the web layer.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/catalog")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// plain returns a text of the game tables (a name) as an i18n.Msg: shown as it is in every
// language, even when it happens to be a msgid of a catalog. "" gives a zero Msg.
func plain(text string) i18n.Msg {
	if text == "" {
		return i18n.Msg{}
	}
	return tr.M("%s", text)
}
