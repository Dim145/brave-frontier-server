package overlay

import "bfserver/internal/i18n"

// inEN returns a text of the package in English, the default language of the admin.
func inEN(m i18n.Msg) string { return m.In("en") }

// inENs returns texts of the package in English.
func inENs(ms []i18n.Msg) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = inEN(m)
	}
	return out
}
