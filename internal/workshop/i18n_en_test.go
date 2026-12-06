package workshop

import "bfserver/internal/i18n"

// en, ens and enErr return the English texts that the assertions of this package check: the
// messages are language-neutral values (i18n.Msg, *i18n.Error) since the admin is bilingual, and
// English is its default language.
func en(m i18n.Msg) string { return m.In(i18n.Source) }

func ens(ms []i18n.Msg) []string { return Msgs(i18n.Source, ms) }

func enErr(err error) string { return i18n.Localize(i18n.Source, err) }

// enStored returns a text kept in the database (i18n.Encode: the verdict of a draft) in English.
func enStored(s string) string { return i18n.Decode(i18n.Source, s) }
