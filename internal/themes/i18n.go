package themes

// Texts of the package shown to the admin (slots, rules, conditions, validation
// rejections, audit summaries): English msgids, French in i18n_fr.json
// (docs/web.md "Language of the admin").

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md), never the
// namespace of an admin module ("themes" is internal/webadmin/themes).
var tr = i18n.Domain("internal/themes")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
