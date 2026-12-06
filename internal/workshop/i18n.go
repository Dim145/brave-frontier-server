package workshop

// Texts of the package shown to the admin (kinds, fields, slots, checks, verdicts, refusals,
// audit summaries): English msgids, French in i18n_fr.json (docs/web.md "Language of the admin").
// They are language-neutral values (i18n.Msg, *i18n.Error) that the web layer puts in the
// reader's language; the MCP tools and the logs use English. The texts kept in the database
// (verdict_text of admin_workshop_drafts, summary of admin_workshop_publications, the audit
// summaries) are stored with i18n.Encode and shown with i18n.Decode.
//
// The domain is the package's path. Texts stored under its former path, "internal/atelier", are
// read through internal/i18n's legacyDomains. It never meets the template namespace of an admin
// module (internal/webadmin/workshop owns "workshop").

import (
	_ "embed"
	"unicode/utf8"

	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/workshop")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// joinMsgs returns the messages one after the other, separated by "; " (" ; " in French);
// none: the zero Msg.
func joinMsgs(msgs []i18n.Msg) i18n.Msg {
	var out i18n.Msg
	for i, m := range msgs {
		if i == 0 {
			out = m
		} else {
			out = tr.M("%s; %s", out, m)
		}
	}
	return out
}

// listMsgs returns the items separated by ", ": names, labels.
func listMsgs[T any](items []T) i18n.Msg {
	var out i18n.Msg
	for i, it := range items {
		var m i18n.Msg
		switch v := any(it).(type) {
		case i18n.Msg:
			m = v
		default:
			m = tr.M("%v", v)
		}
		if i == 0 {
			out = m
		} else {
			out = tr.M("%s, %s", out, m)
		}
	}
	return out
}

// errMsg returns the text of err as a Msg: an *i18n.Error in the reader's language, any other
// error as its text.
func errMsg(err error) i18n.Msg { return tr.M("%v", err) }

// storedText returns m for a text column (i18n.Encode). A text longer than limit characters in
// English is stored as its English text, cut at limit (the column stays bounded).
func storedText(m i18n.Msg, limit int) string {
	if utf8.RuneCountInString(m.String()) > limit {
		return clip(m.String(), limit)
	}
	return i18n.Encode(m)
}

// Msgs returns the texts of msgs in lang (a list of problems for a page).
func Msgs(lang string, msgs []i18n.Msg) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.In(lang)
	}
	return out
}

// plain returns a text that is the same in every language (a number shown as a choice label).
func plain(s string) i18n.Msg { return tr.M("%s", s) }
