package main

// Texts of the server shown by the web admin (docs/web.md "Language of the admin"): the
// groups and the help of the Configuration page, the warnings of the dashboard. English
// msgids, French in i18n_fr.json, domain "cmd/bfserver" (a lookup falls back to the admin core,
// then the layouts). The wiring files of the modules (web_<module>.go) use their module's
// domain, not this one.

import (
	_ "embed"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the texts of this package.
var tr = i18n.Domain("cmd/bfserver")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }
