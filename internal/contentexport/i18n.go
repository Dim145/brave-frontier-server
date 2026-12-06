package contentexport

// Texts of the package shown by the web admin: the summary of the import in the audit log,
// stored with i18n.Encode and shown in the reader's language (docs/web.md "Language of the
// admin"); English msgids, French in i18n_fr.json. The refusals, the notes and the summary
// printed by the commands are command-line output, plain English.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md). Texts stored
// under its former path, "internal/contenus", are read through internal/i18n's legacyDomains.
var tr = i18n.Domain("internal/contentexport")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
