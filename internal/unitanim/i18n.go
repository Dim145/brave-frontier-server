package unitanim

// Texts of the package shown to the admin (the errors of a frame layout or a sequence that does
// not read or compose): English msgids, French in i18n_fr.json (docs/web.md "Language of the
// admin"). The errors are *i18n.Error, put in the reader's language by the web layer.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/unitanim")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
