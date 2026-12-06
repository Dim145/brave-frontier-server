package shop

// Texts of the package shown to the admin (state and cost labels, admin
// rejections, validation, refusal details, audit summaries): English msgids, French in i18n_fr.json
// (docs/web.md "Language of the admin").

import (
	_ "embed"
	"errors"

	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
)

//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the package: its path in the repository (docs/web.md).
var tr = i18n.Domain("internal/shop")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// adminErr returns an admin rejection: an *i18n.Error (its text in the reader's language,
// i18n.Localize) whose cause is the *admincore.Error that carries the status and the stable
// code (admincore.AsError finds it), with the same message.
func adminErr(status admincore.Status, code string, m i18n.Msg) *i18n.Error {
	return &i18n.Error{Msg: m, Err: &admincore.Error{Status: status, Code: code, Msg: m}}
}

func invalid(code string, m i18n.Msg) *i18n.Error {
	return adminErr(admincore.StatusInvalid, code, m)
}

func conflict(code string, m i18n.Msg) *i18n.Error {
	return adminErr(admincore.StatusConflict, code, m)
}

// storedError returns the text of err for the Error column of an audit entry: an *i18n.Error
// or any other admin rejection stays translatable (i18n.Encode).
func storedError(err error) string {
	var e *i18n.Error
	if errors.As(err, &e) && e != nil {
		return i18n.Encode(e.Msg)
	}
	if ae := admincore.AsError(err); ae != nil {
		return ae.Stored()
	}
	return err.Error()
}
