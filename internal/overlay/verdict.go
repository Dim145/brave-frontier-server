package overlay

// The verdict of an overlay file: what the server does (or would do) with it at startup or
// on hot reload, through the "dry-run" validators of the game packages (forge, archive,
// gme/summon, gme/events, gme/boot).

import "bfserver/internal/i18n"

// Statuses of a verdict.
const (
	VerdictOK      = "ok"      // taken in full
	VerdictPartial = "partial" // taken, with records, rules or announcements set aside
	VerdictRefused = "refused" // rejected: the server keeps the image (or the last good copy)
	VerdictUnread  = "unread"  // the server does not read this file
	VerdictAbsent  = "absent"  // no file
)

// Rejection is a record, a rule or an announcement set aside.
type Rejection struct {
	ID     string
	Reason string
}

// Verdict is what the server does with a file.
type Verdict struct {
	Status string
	// Error is the reason for a rejection, in the server's words (English, like
	// forgeStatus.php).
	Error string
	// Rejected holds the elements set aside from a taken file (VerdictPartial).
	Rejected []Rejection
	// Summary is what is taken ("3 replaced, 1 added").
	Summary i18n.Msg
	// BootError: with this file, the startup would stop (error of an image file revealed
	// by the combination); "" otherwise.
	BootError string
}

// Refused reports whether the file is rejected (or the startup would stop).
func (v Verdict) Refused() bool { return v.Status == VerdictRefused || v.BootError != "" }

// Label returns the status.
func (v Verdict) Label() i18n.Msg {
	switch v.Status {
	case VerdictOK:
		return tr.N("valid")
	case VerdictPartial:
		return tr.N("valid, with elements set aside")
	case VerdictRefused:
		return tr.N("rejected")
	case VerdictUnread:
		return tr.N("not read by the server")
	case VerdictAbsent:
		return tr.N("absent")
	}
	return Raw(v.Status)
}

// Pill returns the kind of pill (c-pill) of the status.
func (v Verdict) Pill() string {
	switch {
	case v.BootError != "":
		return "err"
	case v.Status == VerdictOK:
		return "ok"
	case v.Status == VerdictPartial:
		return "warn"
	case v.Status == VerdictRefused:
		return "err"
	}
	return "off"
}

func refused(why string) Verdict    { return Verdict{Status: VerdictRefused, Error: why} }
func accepted(sum i18n.Msg) Verdict { return Verdict{Status: VerdictOK, Summary: sum} }

// withRejected returns a taken verdict, with elements set aside.
func withRejected(sum i18n.Msg, rej []Rejection) Verdict {
	if len(rej) == 0 {
		return accepted(sum)
	}
	return Verdict{Status: VerdictPartial, Summary: sum, Rejected: rej}
}

func recordsSummary(replaced, added, deleted int) i18n.Msg {
	return tr.M("%d replaced, %d added, %d deleted", replaced, added, deleted)
}
