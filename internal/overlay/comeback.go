package overlay

// server/comeback_gift.json as seen by the admin (Go extension X29: docs/intended-deviations.md,
// docs/web/gifts.md): the gifts of a player who comes back after an absence. The server reads
// the file again when it changes (forge.GetComebackGift, looked at by each UserInfo); the
// dry-run verdict is that of its reader (forge.ParseComebackGift). Without the file, no
// comeback gift.

import (
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// PathComebackGift: the file of the comeback gift; KindComebackGift: its kind.
const (
	PathComebackGift = "server/comeback_gift.json"
	KindComebackGift = "comeback_gift"
)

func init() { domainEffects = append(domainEffects, comebackDomainEffects) }

// comebackVerdict returns the reader's verdict on these bytes.
func comebackVerdict(data []byte) Verdict {
	p := forge.ParseComebackGift(data)
	if p.Gift == nil {
		return refused(p.Error)
	}
	if !p.Gift.Enabled {
		return accepted(tr.N("comeback gift disabled: nothing is given"))
	}
	return accepted(tr.M("comeback gift in service: %d gift(s) after %d day(s) of absence", len(p.Gift.Gifts),
		int(p.Gift.AbsentDays)))
}

// ComebackGiftState is the file as it is written, for the form.
type ComebackGiftState struct {
	// Gift: the settings of the file; without a file (or with a file that does not read), the
	// form's starting point: enabled, the default absence and text, no gift.
	Gift forge.ComebackGift
	// Present: the file exists; SHA: its digest; Error: why its reader rejects it ("": it
	// reads, or there is no file).
	Present bool
	SHA     string
	Error   string
}

// DefaultComebackGift is the form's starting point without a file: what is in force, no
// comeback gift (off), with the default absence and text.
func DefaultComebackGift() forge.ComebackGift {
	return forge.ComebackGift{Enabled: false, AbsentDays: forge.ComebackDefaultDays, Text: forge.ComebackDefaultText}
}

// ComebackGift returns comeback_gift.json as it is written.
func (s *Service) ComebackGift() (ComebackGiftState, error) {
	st := ComebackGiftState{Gift: DefaultComebackGift()}
	data, present, err := s.readFile(PathComebackGift)
	if err != nil {
		return st, err
	}
	if !present {
		return st, nil
	}
	st.Present, st.SHA = true, sha(data)
	p := forge.ParseComebackGift(data)
	if p.Gift == nil {
		st.Error = p.Error
		return st, nil
	}
	st.Gift = *p.Gift
	return st, nil
}

// ComebackGiftChange returns the change that writes these settings; remove: the file is
// deleted, no comeback gift.
func (s *Service) ComebackGiftChange(g forge.ComebackGift, remove bool, baseSHA string) Change {
	if remove {
		return Change{Path: PathComebackGift, Delete: true, BaseSHA: baseSHA}
	}
	return Change{Path: PathComebackGift, Content: g.Marshal(), BaseSHA: baseSHA}
}

// ---- Effects in the preview -------------------------------------------------------------

func comebackDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path != PathComebackGift {
		return nil
	}
	label := func(e *env) (bool, i18n.Msg) {
		data := e.readOpt(PathComebackGift)
		if data == nil {
			return false, tr.N("no comeback gift")
		}
		p := forge.ParseComebackGift(data)
		switch {
		case p.Gift == nil:
			return false, tr.N("the settings in force (the file is rejected)")
		case !p.Gift.Enabled:
			return false, tr.N("no comeback gift (disabled)")
		}
		g := p.Gift
		var gifts []string
		for _, line := range g.Gifts {
			item := line.Type
			if line.ID != "" {
				item += " " + line.ID
			}
			gifts = append(gifts, "×"+strconv.FormatInt(line.Count, 10)+" "+item)
		}
		return true, tr.M("%s, at the first login after %d day(s) of absence, with the text \"%s\"",
			strings.Join(gifts, ", "), int(g.AbsentDays), g.Text)
	}
	_, before := label(cur)
	on, after := label(next)
	if before.String() == after.String() {
		return nil
	}
	out := []i18n.Msg{tr.M("Comeback gift: %s → %s.", before, after)}
	if on {
		out = append(out, tr.N("Taken by the server at the next login, without a restart. A player gets it once per return, in their Presents box."))
	}
	return out
}
