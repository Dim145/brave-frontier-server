package mcpkeys

// Texts of the package shown to the admin (scope labels, key states,
// rejections, audit summaries): English msgids, French in i18n_fr.json
// (docs/web.md "Language of the admin").

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/mcpkeys")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
