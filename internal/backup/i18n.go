package backup

// Texts of the package shown to the admin (rejected fields, dashboard warnings): English
// msgids, French in i18n_fr.json (docs/web.md "Language of the admin").

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/backup")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
