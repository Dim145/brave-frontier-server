package unitguide

// Texts of the package shown to the admin (the repaint refusals): English msgids, French in
// i18n_fr.json (docs/web.md "Language of the admin"). A Refusal carries an i18n.Msg, put in the
// reader's language by the web layer.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/unitguide")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
