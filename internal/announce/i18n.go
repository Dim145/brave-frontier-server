package announce

// i18n domain of the package (docs/web.md "Language of the admin"): its texts are English
// msgids, French in i18n_fr.json; the domain is also the namespace of its templates.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

// catalogFR is the French catalog of the package's texts (templates and Go): English text ->
// French text.
//
//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: also the namespace of its templates.
var tr = i18n.Domain("internal/announce")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
