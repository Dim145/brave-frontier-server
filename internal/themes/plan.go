package themes

// What the game wears over a period, for the admin and its diagnostics (internal/diag): the
// same ranking as the re-examination, applied to the dated and predicted occurrences.

import (
	"slices"
	"time"

	"bfserver/internal/storage"
)

// Span is a stretch of time during which the game wears the same thing.
type Span struct {
	Interval
	Theme *Theme // nil: the original files
	// Forced: decided by the manual switch, not by the calendar.
	Forced bool
	// Over are the enabled themes whose dates touch the span and that it hides.
	Over []*Theme
}

// Plan returns what the game wears from from to to, without holes, with these themes and this
// manual switch. The occurrences of an event condition are predictions; an event theme counts
// from its last edit, like in choose.
func (s *Service) Plan(list []*Theme, fo Force, from, to time.Time) []Span {
	type occ struct {
		cand
		Interval
	}
	var occs []occ
	bounds := []time.Time{from, to}
	inside := func(t time.Time) {
		if t.After(from) && t.Before(to) {
			bounds = append(bounds, t)
		}
	}
	for _, t := range list {
		if !t.Enabled || !t.Serves() {
			continue
		}
		ivs := []Interval{{from, to}}
		if t.Rule != RuleManual {
			ivs = t.occurrences(from, to, s.cfg.Location)
		}
		for _, iv := range ivs {
			since := iv.Start
			if t.Rule == RuleManual || t.Rule == RuleEvent {
				since = time.Unix(t.UpdatedAt, 0)
			}
			occs = append(occs, occ{cand{t, since}, iv})
			inside(iv.Start)
			inside(iv.End)
		}
	}
	forced := func(at time.Time) bool {
		return fo.Mode != "" && fo.Mode != ForceAuto && (fo.Until == 0 || at.Unix() < fo.Until)
	}
	if fo.Until != 0 && forced(from) {
		inside(time.Unix(fo.Until, 0))
	}
	slices.SortFunc(bounds, time.Time.Compare)
	var out []Span
	for i := 1; i < len(bounds); i++ {
		a, b := bounds[i-1], bounds[i]
		if !a.Before(b) {
			continue
		}
		var cs []cand
		for _, o := range occs {
			if !a.Before(o.Start) && a.Before(o.End) {
				cs = append(cs, o.cand)
			}
		}
		sp := Span{Interval: Interval{a, b}, Forced: forced(a)}
		if sp.Forced {
			if fo.Mode == ForceTheme {
				for _, t := range list {
					if t.ID == fo.ThemeID && t.Serves() {
						sp.Theme = t
					}
				}
			}
		} else {
			sp.Theme = first(cs)
		}
		for _, c := range cs {
			if c.t != sp.Theme {
				sp.Over = append(sp.Over, c.t)
			}
		}
		if n := len(out); n > 0 && out[n-1].Theme == sp.Theme && out[n-1].Forced == sp.Forced && slices.Equal(out[n-1].Over, sp.Over) {
			out[n-1].End = b
			continue
		}
		out = append(out, sp)
	}
	return out
}

// Serves reports whether the theme changes anything (a file, or the title screen background).
func (t *Theme) Serves() bool { return t.serves() }

// Occurrences returns the occurrences of a theme that touch [from, to), dated or predicted.
func (s *Service) Occurrences(t *Theme, from, to time.Time) []Interval {
	return t.occurrences(from, to, s.cfg.Location)
}

// Present reports whether the server has the file.
func (s *Service) Present(f File) bool {
	p, ok := s.path(f)
	if !ok || f.Empty() {
		return false
	}
	_, err := storage.Stat(p)
	return err == nil
}
