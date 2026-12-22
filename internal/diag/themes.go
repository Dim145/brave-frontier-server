package diag

// The seasonal themes (docs/web/themes.md): what the game wears and why, now and over the
// coming weeks; whether a theme is ready, and what its dates run into before it is scheduled.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"bfserver/internal/themes"
)

// Points of the checklist of a theme, in order.
const (
	ThemePictures = "pictures" // it changes at least one picture
	ThemeFiles    = "files"    // the server has every file it names
	ThemeSizes    = "sizes"    // each picture has the size of the game's
	ThemeDates    = "dates"    // it has dates to come
	ThemeEnabled  = "enabled"  // the calendar may show it
	ThemeShown    = "shown"    // nothing hides it on its dates
	// ThemeService is there only when it fails: the server cannot tell the phones.
	ThemeService = "service"
)

// States of a theme, the words of the admin.
const (
	ThemeDraft     = "draft"
	ThemeScheduled = "scheduled"
	ThemeLive      = "live"
	ThemeEnding    = "ending"
	ThemeEnded     = "ended"
	ThemeFix       = "fix"
)

// Why the game wears what it wears.
const (
	WearPlanned = "planned" // the dates of a theme
	WearForced  = "forced"  // a theme shown by hand
	WearStopped = "stopped" // the original look, by hand
	WearDefault = "default" // no theme on these dates
)

const (
	// themeEnding: a theme that leaves within this is "ending soon".
	themeEnding = 48 * time.Hour
	// openEnded is how far a theme without an end is looked at.
	openEnded = 28 * 24 * time.Hour
	// maxThemeWeeks bounds ThemesPlan.
	maxThemeWeeks = 53
)

// ThemeSlot is a picture a theme can replace.
type ThemeSlot struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	File  string `json:"file,omitempty"` // what the theme puts there: content/… or "uploaded"
	// State: ready, missing (the server lacks the file) or original (the game's picture stays).
	State string `json:"state"`
	// Odd: its size is not the game's.
	Odd bool `json:"unexpected_size,omitempty"`
}

// ThemeSpan is a stretch of time during which the game wears the same thing.
type ThemeSpan struct {
	From   Time   `json:"from"`
	Until  Time   `json:"until"`           // exclusive
	Theme  *Ref   `json:"theme,omitempty"` // nil: the original look
	Reason string `json:"reason"`
	// Hidden are the enabled themes with these dates that do not show.
	Hidden []Ref `json:"hidden,omitempty"`
}

// ThemeCard is a theme in the overview.
type ThemeCard struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	From    Time   `json:"from"`  // current or next dates; null: none
	Until   Time   `json:"until"` // exclusive; null: no end
	Ready   int    `json:"pictures"`
	Missing int    `json:"missing_files"`
}

// ThemesPlan is what the game wears, now and later.
type ThemesPlan struct {
	At    Time        `json:"at"`
	Spans []ThemeSpan `json:"spans"` // the first one is now; without holes
	// Problem: why no theme can reach the phones ("": they can).
	Problem string      `json:"problem,omitempty"`
	Themes  []ThemeCard `json:"themes"`
}

// ThemeProposal is a theme as someone is about to schedule it.
type ThemeProposal struct {
	Theme  int64  // a saved theme, or
	Preset string // an archived theme of the game (themes.Presets)
	// Rule: themes.RuleWindow, themes.RuleYearly (Starts and Ends as in the rule), or "" with
	// Now: shown by hand at once, until Until (0: until someone stops it).
	Rule, Starts, Ends string
	Now                bool
	Until              int64
	Priority           *int64 // nil: the theme's own
}

// ThemeReview is a theme read by an attentive colleague.
type ThemeReview struct {
	ID      int64       `json:"id,omitempty"` // 0: not saved
	Name    string      `json:"name"`
	State   string      `json:"state"`
	From    Time        `json:"from"` // current or next dates
	Until   Time        `json:"until"`
	Slots   []ThemeSlot `json:"slots"`
	Checks  []Check     `json:"checks"`
	Passed  int         `json:"passed"`
	Total   int         `json:"total"`
	Summary string      `json:"summary"` // "5 of 6"
	Ready   bool        `json:"ready"`
	// Spans: what the game wears on the dates of the theme.
	Spans    []ThemeSpan `json:"spans,omitempty"`
	Findings []Finding   `json:"findings"`
}

// themeBook is what the reviews of a moment share.
type themeBook struct {
	svc  *themes.Service
	list []*themes.Theme
	st   themes.State
	now  time.Time
}

func (s *Service) themeBook(ctx context.Context, at time.Time) (themeBook, error) {
	b := themeBook{svc: s.cfg.Themes()}
	if b.svc == nil {
		return b, errOff
	}
	var err error
	if b.list, err = b.svc.List(ctx); err != nil {
		return b, err
	}
	b.now = at.In(b.svc.Location())
	b.st, err = b.svc.State(ctx)
	return b, err
}

// force returns the manual switch still in effect.
func (b themeBook) force() themes.Force {
	fo := b.st.Force
	if fo.Until != 0 && fo.Until <= b.now.Unix() {
		return themes.Force{Mode: themes.ForceAuto}
	}
	return fo
}

func themeRef(t *themes.Theme) Ref { return Ref{ID: itoa(t.ID), Name: t.Name} }

func themeSpan(sp themes.Span) ThemeSpan {
	out := ThemeSpan{From: Time(sp.Start.Unix()), Until: Time(sp.End.Unix()), Reason: WearDefault}
	switch {
	case sp.Theme != nil && sp.Forced:
		out.Reason = WearForced
	case sp.Theme != nil:
		out.Reason = WearPlanned
	case sp.Forced:
		out.Reason = WearStopped
	}
	if sp.Theme != nil {
		r := themeRef(sp.Theme)
		out.Theme = &r
	}
	for _, t := range sp.Over {
		out.Hidden = append(out.Hidden, themeRef(t))
	}
	return out
}

// slots returns the pictures of a theme, the title screen last.
func (b themeBook) slots(t *themes.Theme) (out []ThemeSlot, ready int, missing []string) {
	add := func(id, label string, f themes.File, w, h int) {
		sl := ThemeSlot{ID: id, Label: label, State: "original"}
		if !f.Empty() {
			sl.File = "uploaded"
			if f.Source == themes.SourceGame {
				sl.File = "content/" + f.Ref
			}
			sl.State, sl.Odd = "ready", f.W > 0 && (f.W != w || f.H != h)
			if b.svc.Present(f) {
				ready++
			} else {
				sl.State = "missing"
				missing = append(missing, sl.File)
			}
		}
		out = append(out, sl)
	}
	for _, sl := range themes.Slots {
		add(sl.ID, sl.Label.String(), t.Files[sl.ID], sl.W, sl.H)
	}
	add(themes.WallpaperSlot, "Title screen background", t.Wallpaper, themes.WallpaperW, themes.WallpaperH)
	return out, ready, missing
}

// dates returns the current or next dates of a theme within a year; ok false: none. open: it
// has no end.
func (b themeBook) dates(t *themes.Theme) (iv themes.Interval, open, ok bool) {
	if t.Rule == themes.RuleManual {
		return themes.Interval{Start: b.now, End: b.now.Add(openEnded)}, true, true
	}
	ivs := b.svc.Occurrences(t, b.now, b.now.AddDate(1, 0, 1))
	if len(ivs) == 0 {
		return iv, false, false
	}
	iv = ivs[0]
	return iv, false, true
}

// state names the state of a saved theme; its own dates, or those of the manual switch.
func (b themeBook) state(t *themes.Theme) (state string, from, until Time) {
	iv, open, ok := b.dates(t)
	if ok && !open {
		from, until = Time(iv.Start.Unix()), Time(iv.End.Unix())
	}
	fo := b.force()
	forced := fo.Mode == themes.ForceTheme && fo.ThemeID == t.ID
	live := b.st.Served != nil && b.st.Served.ThemeID == t.ID && b.st.Problem.IsZero()
	if live && forced {
		from, until = Time(fo.At), Time(fo.Until)
	}
	_, ready, missing := b.slots(t)
	switch {
	case (t.Enabled || live) && (ready == 0 || len(missing) > 0):
		return ThemeFix, from, until
	case live && until != 0 && until.Time().Sub(b.now) <= themeEnding:
		return ThemeEnding, from, until
	case live:
		return ThemeLive, from, until
	case !t.Enabled:
		return ThemeDraft, from, until
	case !ok && t.Rule == themes.RuleWindow:
		return ThemeEnded, from, until
	}
	return ThemeScheduled, from, until
}

// ThemesPlan returns what the game wears over the coming weeks, and the state of each theme.
func (s *Service) ThemesPlan(ctx context.Context, at time.Time, weeks int) (ThemesPlan, error) {
	if weeks < 1 || weeks > maxThemeWeeks {
		return ThemesPlan{}, fmt.Errorf("%w: weeks goes from 1 to %d", ErrInput, maxThemeWeeks)
	}
	b, err := s.themeBook(ctx, at)
	if errors.Is(err, errOff) {
		return ThemesPlan{}, fmt.Errorf("%w: the themes service is not started on this server", ErrInput)
	}
	if err != nil {
		return ThemesPlan{}, err
	}
	out := ThemesPlan{At: Time(at.Unix()), Themes: []ThemeCard{}, Problem: b.st.Problem.String()}
	list, fo := b.list, b.force()
	if out.Problem != "" {
		list, fo = nil, themes.Force{} // nothing is served
	}
	for _, sp := range b.svc.Plan(list, fo, b.now, b.now.AddDate(0, 0, 7*weeks)) {
		out.Spans = append(out.Spans, themeSpan(sp))
	}
	for _, t := range b.list {
		c := ThemeCard{ID: t.ID, Name: t.Name}
		c.State, c.From, c.Until = b.state(t)
		_, ready, missing := b.slots(t)
		c.Ready, c.Missing = ready, len(missing)
		out.Themes = append(out.Themes, c)
	}
	return out, nil
}

// ThemeReview reviews a saved theme on its own dates; ErrNotFound: there is none.
func (s *Service) ThemeReview(ctx context.Context, id int64, at time.Time) (ThemeReview, error) {
	return s.themeReview(ctx, id, nil, at)
}

// ThemeProposalReview reviews a theme as if it were scheduled that way; nothing is written.
func (s *Service) ThemeProposalReview(ctx context.Context, p ThemeProposal, at time.Time) (ThemeReview, error) {
	return s.themeReview(ctx, p.Theme, &p, at)
}

func (s *Service) themeReview(ctx context.Context, id int64, p *ThemeProposal, at time.Time) (ThemeReview, error) {
	b, err := s.themeBook(ctx, at)
	if errors.Is(err, errOff) {
		return ThemeReview{}, fmt.Errorf("%w: the themes service is not started on this server", ErrInput)
	}
	if err != nil {
		return ThemeReview{}, err
	}
	var t *themes.Theme
	if p != nil && p.Preset != "" {
		preset, ok := themes.PresetByKey(p.Preset)
		if !ok {
			return ThemeReview{}, ErrNotFound
		}
		t = &themes.Theme{Name: preset.Name, Files: map[string]themes.File{}}
		for slot, rel := range preset.Files {
			t.Files[slot] = themes.File{Source: themes.SourceGame, Ref: rel}
		}
		if preset.Wallpaper != "" {
			t.Wallpaper = themes.File{Source: themes.SourceGame, Ref: preset.Wallpaper}
		}
		b.list = append(b.list, t)
	} else {
		i := slices.IndexFunc(b.list, func(x *themes.Theme) bool { return x.ID == id })
		if i < 0 {
			return ThemeReview{}, ErrNotFound
		}
		x := *b.list[i]
		t = &x
		b.list[i] = t
	}
	r := ThemeReview{ID: t.ID, Name: t.Name, State: ThemeDraft, Findings: []Finding{}}
	fo := b.force()
	switch {
	case p == nil:
		r.State, _, _ = b.state(t)
	case p.Now:
		if p.Until != 0 && p.Until <= at.Unix() {
			return ThemeReview{}, fmt.Errorf("%w: until must come after now", ErrInput)
		}
		fo = themes.Force{Mode: themes.ForceTheme, ThemeID: t.ID, Until: p.Until}
	default:
		if p.Rule != themes.RuleWindow && p.Rule != themes.RuleYearly {
			return ThemeReview{}, fmt.Errorf("%w: rule is window or yearly", ErrInput)
		}
		if err := themes.ValidateRule(p.Rule, p.Starts, p.Ends, themes.Condition{}, b.svc.Location()); err != nil {
			return ThemeReview{}, fmt.Errorf("%w: %s", ErrInput, err)
		}
		t.Enabled, t.Rule, t.Starts, t.Ends, t.UpdatedAt = true, p.Rule, p.Starts, p.Ends, at.Unix()
		if p.Priority != nil {
			t.Priority = *p.Priority
		}
	}

	path := "/themes/" + itoa(t.ID)
	if t.ID == 0 {
		path = "/themes/dress"
	}
	edit := &Action{"open_theme", "Open the theme", path}
	name := "The theme " + strconv.Quote(t.Name)
	point := func(code string, ok bool, text string, f Facts) {
		c := Check{Code: code, State: CheckOK, Text: text, Facts: f}
		if !ok {
			c.State, c.Action = CheckFailed, edit
		} else {
			r.Passed++
		}
		r.Total++
		r.Checks = append(r.Checks, c)
	}
	find := func(code string, sev Severity, f Facts, text string) {
		f.ID, f.Name = itoa(t.ID), t.Name
		r.Findings = append(r.Findings, Finding{Code: code, Severity: sev, Module: "themes", Text: text, Facts: f, Action: edit})
	}

	// The pictures.
	slots, ready, missing := b.slots(t)
	r.Slots = slots
	if ready == 0 {
		point(ThemePictures, false, "It changes no picture yet.", Facts{})
		find("theme.no_picture", Urgent, Facts{}, name+" changes nothing: the server has none of its pictures.")
	} else {
		point(ThemePictures, true, "It changes "+count(int64(ready), "picture")+" of the game.", Facts{Count: int64(ready), Total: int64(len(slots))})
	}
	if len(missing) > 0 {
		point(ThemeFiles, false, "The server does not have: "+listed(missing)+".", Facts{Count: int64(len(missing)), Paths: missing})
		if ready > 0 {
			find("theme.file_missing", Soon, Facts{Count: int64(len(missing)), Paths: missing},
				name+" names files the server does not have: "+listed(missing)+". The game's own pictures show in their place.")
		}
	} else {
		point(ThemeFiles, true, "The server has every file it names.", Facts{})
	}
	var odd []string
	for _, sl := range slots {
		if sl.Odd {
			odd = append(odd, sl.ID)
		}
	}
	// The archived themes of gumi were drawn for these places: their frame may be larger.
	if t.Preset != "" || p != nil && p.Preset != "" {
		odd = nil
	}
	if len(odd) > 0 {
		point(ThemeSizes, false, "Not the size of the game's picture: "+listed(odd)+".", Facts{Count: int64(len(odd)), Paths: odd})
	} else {
		point(ThemeSizes, true, "Each picture fits its place.", Facts{})
	}

	// The dates.
	iv, open, dated := b.dates(t)
	if p != nil && p.Now {
		iv, open, dated = themes.Interval{Start: b.now, End: b.now.Add(openEnded)}, p.Until == 0, true
		if !open {
			iv.End = time.Unix(p.Until, 0)
		}
	}
	switch {
	case !dated:
		point(ThemeDates, false, "It has no dates to come.", Facts{})
		if p != nil {
			find("theme.over", Urgent, Facts{}, "These dates are already over: "+name+" would never show.")
		}
	case open:
		point(ThemeDates, true, "It has no end.", Facts{})
	default:
		r.From, r.Until = Time(iv.Start.Unix()), Time(iv.End.Unix())
		point(ThemeDates, true, "From "+stamp(iv.Start.Unix())+" to "+stamp(iv.End.Unix())+".", Facts{At: r.From, Until: r.Until})
	}
	if p == nil {
		if t.Enabled {
			point(ThemeEnabled, true, "The calendar shows it on its dates.", Facts{})
		} else {
			point(ThemeEnabled, false, "It is a draft: the calendar never shows it.", Facts{})
		}
	}
	if dated && ready > 0 {
		s.themeConflicts(&r, b, t, fo, iv, p, point, find)
	}
	if !b.st.Problem.IsZero() {
		point(ThemeService, false, b.st.Problem.String(), Facts{})
		find("theme.service_off", Urgent, Facts{}, "No theme can reach the phones: "+b.st.Problem.String())
	}
	sortFindings(r.Findings)
	r.Summary, r.Ready = fmt.Sprintf("%d of %d", r.Passed, r.Total), r.Passed == r.Total
	return r, nil
}

// themeConflicts looks at what the game wears on the dates iv of theme t.
func (s *Service) themeConflicts(r *ThemeReview, b themeBook, t *themes.Theme, fo themes.Force, iv themes.Interval, p *ThemeProposal,
	point func(string, bool, string, Facts), find func(string, Severity, Facts, string)) {
	list := b.list
	if p == nil && !t.Enabled {
		// A draft: as if it were enabled.
		x := *t
		x.Enabled = true
		list = slices.Clone(list)
		list[slices.Index(list, t)], t = &x, &x
	}
	from := iv.Start
	if from.Before(b.now) {
		from = b.now
	}
	type meet struct {
		ref      Ref
		at, till Time
		time     time.Duration
		order    int
	}
	loses, beats := map[string]*meet{}, map[string]*meet{}
	note := func(m map[string]*meet, k string, ref Ref, sp themes.Span) {
		x := m[k]
		if x == nil {
			x = &meet{ref: ref, at: Time(sp.Start.Unix()), order: len(m)}
			m[k] = x
		}
		x.till, x.time = Time(sp.End.Unix()), x.time+sp.End.Sub(sp.Start)
	}
	var shown time.Duration
	for _, sp := range b.svc.Plan(list, fo, from, iv.End) {
		r.Spans = append(r.Spans, themeSpan(sp))
		switch {
		case sp.Theme == t:
			shown += sp.End.Sub(sp.Start)
			for _, o := range sp.Over {
				if o != t {
					note(beats, itoa(o.ID), themeRef(o), sp)
				}
			}
		case sp.Theme != nil:
			note(loses, itoa(sp.Theme.ID), themeRef(sp.Theme), sp)
			if sp.Forced {
				loses[itoa(sp.Theme.ID)].ref.ID = "forced"
			}
		default:
			note(loses, "", Ref{ID: "forced"}, sp) // stopped by hand
		}
	}
	sorted := func(m map[string]*meet) []*meet {
		out := make([]*meet, 0, len(m))
		for _, x := range m {
			out = append(out, x)
		}
		slices.SortFunc(out, func(a, b *meet) int { return a.order - b.order })
		return out
	}
	all := shown == 0
	for _, x := range sorted(loses) {
		f := Facts{At: x.at, Until: x.till, Items: []Ref{x.ref}, Reason: "priority"}
		sev, code, tail := Soon, "theme.hidden_partly", ""
		if all {
			sev, code, tail = Urgent, "theme.never_shown", " It would never show."
		}
		when := " from " + stamp(int64(x.at)) + " to " + stamp(int64(x.till)) + "."
		text := strconv.Quote(x.ref.Name) + " shows instead of " + strconv.Quote(t.Name) + when + " Give it a higher priority, or other dates."
		if x.ref.ID == "forced" {
			f.Reason, f.Items[0].ID = "by_hand", ""
			text = "The look chosen by hand hides " + strconv.Quote(t.Name) + when + " Let the calendar decide again."
		}
		find(code, sev, f, text+tail)
	}
	for _, x := range sorted(beats) {
		find("theme.hides", Info, Facts{At: x.at, Until: x.till, Items: []Ref{x.ref}},
			strconv.Quote(t.Name)+" shows instead of "+strconv.Quote(x.ref.Name)+" from "+stamp(int64(x.at))+" to "+stamp(int64(x.till))+".")
	}
	switch {
	case len(loses) == 0:
		point(ThemeShown, true, "Nothing hides it on its dates.", Facts{})
	case all:
		point(ThemeShown, false, "Something else shows on all its dates.", Facts{Count: int64(len(loses)), Reason: "always"})
	default:
		point(ThemeShown, false, "Something else shows on a part of its dates.", Facts{Count: int64(len(loses)), Reason: "partly"})
	}
}

// todoThemes: the themes shown now or in the coming weeks that lack a file or change nothing.
func (s *Service) todoThemes(ctx context.Context, now int64) ([]Finding, error) {
	b, err := s.themeBook(ctx, time.Unix(now, 0))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, t := range b.list {
		state, from, _ := b.state(t)
		if state != ThemeFix {
			continue
		}
		live := b.st.Served != nil && b.st.Served.ThemeID == t.ID
		if !live && int64(from) > now+planWeeks*7*86400 {
			continue
		}
		if _, _, ok := b.dates(t); !ok && !live {
			continue
		}
		_, ready, missing := b.slots(t)
		f := Finding{Code: "theme.file_missing", Severity: Soon, Module: "themes",
			Facts:  Facts{ID: itoa(t.ID), Name: t.Name, Count: int64(len(missing)), Paths: missing},
			Text:   "The theme " + quoted(t.Name, itoa(t.ID)) + " names files the server does not have: " + listed(missing) + ".",
			Action: &Action{"fix_theme", "Choose the pictures", "/themes/" + itoa(t.ID)}}
		if live {
			f.Severity = Urgent
		} else if int64(from) > now {
			f.Facts.At = from
		}
		if ready == 0 {
			f.Code, f.Text = "theme.no_picture", "The theme "+quoted(t.Name, itoa(t.ID))+" is scheduled and changes no picture."
		}
		out = append(out, f)
	}
	return out, nil
}
