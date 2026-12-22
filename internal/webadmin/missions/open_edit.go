package missions

// Entering the wizard from a rule (Edit, Duplicate), and undoing a write.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
)

// inputOfUnix writes an instant for a datetime-local field, server time.
func inputOfUnix(unix int64) string { return gme.GameTime(unix).Format(inputTime) }

// noHours is the wizard's last step for "always open": what removes every window of what.
func noHours(what string) string {
	return openState{What: what, Model: modelAlways}.Link("check")
}

// announceLinks returns the announce journey (docs/web/news.md) with its text, as a news and as
// a notification.
func announceLinks(title, body string, end int64) (news, push string) {
	v := url.Values{"model": {"event"}, "category": {"event"}, "title": {title}, "body": {body}}
	if end != 0 {
		v.Set("end", inputOfUnix(end))
	}
	news = "/news/announce?" + v.Encode()
	v.Set("news", "0")
	v.Set("push", "1")
	return news, "/news/announce?" + v.Encode()
}

// onlySubject returns the single thing a window names.
func onlySubject(r *overlay.ScheduleRule) (diag.Subject, bool) {
	var out diag.Subject
	n := 0
	for _, kind := range subjectKinds {
		for _, id := range *idsOf(r, kind) {
			out, n = diag.Subject{Kind: kind, ID: id}, n+1
		}
	}
	return out, n == 1
}

var subjectKinds = []string{diag.SubjectDungeon, diag.SubjectArea, diag.SubjectMission, diag.SubjectGate}

// withoutEdited returns the file without the window id of sub, nor the one the wizard wrote to
// open sub again at its end; what was to come back at that end comes back whenever the new
// window ends. False when the file has no such window.
func withoutEdited(f *overlay.RulesFile, id string, sub diag.Subject) (*overlay.RulesFile, bool) {
	i := slices.IndexFunc(f.Schedules, func(x overlay.ScheduleRule) bool { return x.ID == id })
	if i < 0 {
		return f, false
	}
	edited := f.Schedules[i]
	if on, ok := onlySubject(&edited); !ok || on.Kind != sub.Kind || on.ID != sub.ID {
		return f, false
	}
	out := cloneRules(f)
	out.Schedules = nil
	for _, r := range f.Schedules {
		if r.ID == id {
			continue
		}
		if on, ok := onlySubject(&r); ok && on.Kind == sub.Kind && on.ID == sub.ID && edited.Close != nil && r.Open != nil && *r.Open == *edited.Close {
			if r.ID == id+afterSuffix {
				continue
			}
			r.Open = nil
		}
		out.Schedules = append(out.Schedules, r)
	}
	return out, true
}

// stateOf reads a window back as a state of the wizard. False when the wizard would not write
// exactly the same window: the form of the rule edits it.
func stateOf(f *overlay.RulesFile, r overlay.ScheduleRule, now time.Time) (openState, bool) {
	sub, ok := onlySubject(&r)
	if !ok || r.Message != "" || len(r.Monthly) > 0 {
		return openState{}, false
	}
	s := openState{What: sub.Kind + "-" + strconv.Itoa(int(sub.ID)), Edit: r.ID, From: "18:00", To: "22:00"}
	open, close := ruleDates(r)
	local := func(unix int64) time.Time { return time.Unix(unix, 0).In(now.Location()) }
	if close != 0 {
		s.Until = inputOfUnix(close)
	}
	hours := func(from, to time.Time) {
		s.From, s.To = from.Format("15:04"), to.Format("15:04")
		if s.From == "00:00" && s.To == "00:00" {
			s.AllDay, s.From, s.To = true, "18:00", "22:00"
		}
	}
	// spanAt returns the slot sp in the week of now.
	spanAt := func(sp overlay.RuleWeekly) (from, to time.Time, ok bool) {
		at := func(slot string) (time.Time, bool) {
			day, clock := splitSlot(slot)
			m, ok := clockMinutes(clock)
			for _, d := range nextDays(now.UTC()) {
				if ok && weekdays[(int(d.Weekday())+6)%7].Code == day {
					return d.Add(time.Duration(m) * time.Minute).In(now.Location()), true
				}
			}
			return time.Time{}, false
		}
		from, ok1 := at(sp.From)
		to, ok2 := at(sp.To)
		return from, to, ok1 && ok2
	}
	switch {
	case len(r.Daily) == 1 && len(r.Weekly)+len(r.Yearly) == 0:
		s.Model, s.From, s.To = modelEvening, r.Daily[0].From, r.Daily[0].To
	case len(r.Yearly) == 1 && len(r.Weekly)+len(r.Daily) == 0:
		from, err1 := time.Parse("01-02 15:04", r.Yearly[0].From)
		to, err2 := time.Parse("01-02 15:04", r.Yearly[0].To)
		if err1 != nil || err2 != nil {
			return s, false
		}
		year := strconv.Itoa(now.Year()) + "-"
		s.Model, s.Start, s.Stop = modelSeason, year+from.Format("01-02"), year+to.AddDate(0, 0, -1).Format("01-02")
	case len(r.Daily)+len(r.Yearly) > 0:
		return s, false
	case open != 0 && close != 0: // days of the coming week
		s.Model = modelWeekend
		if len(r.Weekly) == 0 {
			hours(local(open), local(close))
			for _, d := range nextDays(now) {
				if d.Unix() < close && d.AddDate(0, 0, 1).Unix() > open && (s.AllDay || len(s.Days) == 0) {
					s.Days = append(s.Days, d.Format(time.DateOnly))
				}
			}
		}
		for _, sp := range r.Weekly {
			from, to, ok := spanAt(sp)
			if !ok {
				return s, false
			}
			hours(from, to)
			for _, d := range nextDays(now) {
				if d.Weekday() == from.Weekday() {
					s.Days = append(s.Days, d.Format(time.DateOnly))
				}
			}
		}
	case len(r.Weekly) > 0:
		s.Model = modelWeekly
		for _, sp := range r.Weekly {
			from, to, ok := spanAt(sp)
			if !ok {
				return s, false
			}
			hours(from, to)
			s.Weekdays = append(s.Weekdays, weekdays[(int(from.Weekday())+6)%7].Code)
		}
	case open != 0:
		s.Model, s.Until = modelClosed, inputOfUnix(open)
	default:
		return s, false
	}
	t, errs := s.read(i18n.Source, now)
	if len(errs) > 0 {
		return s, false
	}
	again, ok := s.window(t, now)
	if !ok || !sameHours(again, r) {
		return s, false
	}
	// At the end: back to the other hours when something was to open then, otherwise closed.
	s.Others, s.After = "keep", afterStay
	rest, _ := withoutEdited(f, r.ID, sub)
	others := windowsOf(rest, sub)
	if len(others) == 0 {
		s.Others = "replace"
	}
	for _, x := range windowsOf(f, sub) {
		if x.ID != r.ID && x.Open != nil && r.Close != nil && *x.Open == *r.Close {
			s.Others, s.After = "replace", afterBack
		}
	}
	return s, true
}

func sameHours(a, b overlay.ScheduleRule) bool {
	text := func(r overlay.ScheduleRule) string {
		r.Weekly = slices.Clone(r.Weekly)
		slices.SortFunc(r.Weekly, func(x, y overlay.RuleWeekly) int { return strings.Compare(x.From, y.From) })
		b, _ := json.Marshal([]any{r.Open, r.Close, r.Weekly, r.Daily, r.Yearly, r.Monthly})
		return string(b)
	}
	return text(a) == text(b)
}

// ---- Undo --------------------------------------------------------------------------------

// canUndo reports whether the account may take back version, the first of versions: it is its own
// write and nobody wrote since. Any other version is restored from the history of the file,
// which asks for more (permission "import", password).
func canUndo(c *webadmin.Ctx, versions []overlay.Version, id int64) bool {
	return len(versions) > 0 && versions[0].ID == id && versions[0].CreatedBy == c.Account.ID && versions[0].Origin == overlay.OriginAdmin &&
		(len(versions) == 1 || versions[1].SHA == "" || versions[1].Size <= 16<<20)
}

// undoRules writes the rules as they were before the version of the form: an ordinary write,
// checked like the others.
func (m *module) undoRules(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	refuse := func(text string) {
		m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs("/missions/rules"), Icon: "git-compare", Title: c.T("Nothing was undone"),
			Text: text, Href: "/missions/rules", Link: c.T("Back to the rules")})
	}
	id, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	versions, err := m.s.Versions(r.Context(), overlay.PathRules, 0)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !canUndo(c, versions, id) {
		refuse(c.T("The rules changed again since that write, or somebody else made it. Edit or remove the rule instead."))
		return
	}
	before := &overlay.RulesFile{Format: 1} // the file did not exist
	if len(versions) > 1 && versions[1].SHA != "" {
		v, err := m.s.Version(r.Context(), versions[1].ID)
		if err == nil && v != nil {
			before, err = overlay.ParseRulesFile(v.Content)
		}
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	chk, err := m.checkRules(r, before, versions[0].SHA)
	if err == nil {
		_, _, err = m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("rules: undo of version %d", id)), []overlay.Change{chk.change})
	}
	if err != nil {
		if msg := writeError(c, err); msg != "" {
			refuse(msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/missions/rules?done=undone", http.StatusSeeOther)
}
