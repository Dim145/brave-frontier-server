package missions

// The sentences of the wizard "Open or close something", in English and in French. They are the
// reference: the script of the page asks the server for them.

import (
	"html"
	"html/template"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// subjectName returns the name in bold, escaped.
func subjectName(sub diag.Subject) string {
	name := sub.Name
	if name == "" {
		name = "#" + strconv.Itoa(int(sub.ID))
	}
	return "<strong>" + html.EscapeString(name) + "</strong>"
}

// enumerate writes "Friday, Saturday and Sunday".
func enumerate(lang string, parts []string) string {
	n := len(parts)
	if n < 2 {
		return strings.Join(parts, "")
	}
	return tr.T(lang, "%s and %s##list", strings.Join(parts[:n-1], ", "), parts[n-1])
}

// dayList writes "Fri 25, Sat 26 and Sun 27 Dec": the month where it changes and at the end.
func dayList(lang string, days []time.Time) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = dayShort[(int(d.Weekday())+6)%7].In(lang) + " " + strconv.Itoa(d.Day())
		if i == len(days)-1 || days[i+1].Month() != d.Month() {
			parts[i] += " " + monthShort[d.Month()-1].In(lang)
		}
	}
	return enumerate(lang, parts)
}

// longInstant writes "Sun 27 Dec at 22:00", with the year when it is not this one.
func longInstant(lang string, unix int64, now time.Time) string {
	t := gme.GameTime(unix)
	day := dayList(lang, []time.Time{t})
	if t.Year() != now.Year() {
		day += " " + strconv.Itoa(t.Year())
	}
	return tr.T(lang, "%s at %s##instant", day, t.Format("15:04"))
}

func zoneAt(t time.Time) string {
	abbr, _ := gme.ZoneAbbrev(t.Unix())
	return abbr
}

// hoursText writes "from 18:00 to 22:00 (CET)".
func hoursText(lang string, t openTimes, zone string) string {
	from, to := clockText(t.from), clockText(t.to)
	if t.to <= t.from {
		return tr.T(lang, "from %s to %s the next day (%s)", from, to, zone)
	}
	return tr.T(lang, "from %s to %s (%s)", from, to, zone)
}

func clockText(m int) string {
	two := func(n int) string { return strings.Repeat("0", 2-len(strconv.Itoa(n))) + strconv.Itoa(n) }
	return two(m/60) + ":" + two(m%60)
}

// whenText writes when it will be open, "" for the models that have no hours.
func (s openState) whenText(lang string, t openTimes, now time.Time) string {
	zone := zoneAt(now)
	switch s.Model {
	case modelWeekend:
		zone = zoneAt(t.days[0])
		if t.allDay {
			return tr.T(lang, "%s, all day (%s)", dayList(lang, t.days), zone)
		}
		return dayList(lang, t.days) + ", " + hoursText(lang, t, zone)
	case modelEvening:
		return tr.T(lang, "every day") + ", " + hoursText(lang, t, zone)
	case modelWeekly:
		names := make([]string, len(t.weekdays))
		for i, d := range t.weekdays {
			names[i] = weekdays[d].Label.In(lang)
		}
		every := tr.T(lang, "every %s##weekday", enumerate(lang, names))
		if t.allDay {
			return tr.T(lang, "%s, all day (%s)", every, zone)
		}
		return every + ", " + hoursText(lang, t, zone)
	case modelSeason:
		day := func(d time.Time) string { return strconv.Itoa(d.Day()) + " " + monthShort[d.Month()-1].In(lang) }
		return tr.T(lang, "every year, from %s to %s included (%s)", day(t.start), day(t.end), zone)
	}
	return ""
}

// readback returns the sentence to read back, and the one about the end ("" without an end).
func (s openState) readback(lang string, sub diag.Subject, t openTimes, now time.Time) (template.HTML, template.HTML) {
	name, until := subjectName(sub), ""
	if t.over != 0 {
		until = longInstant(lang, t.over, now)
	}
	var main, after string
	switch s.Model {
	case modelAlways:
		return template.HTML(tr.T(lang, "%s will be <strong>open all the time</strong>, without hours.", name)), ""
	case modelClosed:
		if t.until == 0 {
			return template.HTML(tr.T(lang, "%s will be <strong>closed</strong> as soon as you schedule it, <strong>until you open it again</strong>.", name)), ""
		}
		main = tr.T(lang, "%s will be <strong>closed</strong> as soon as you schedule it, <strong>until %s (%s)</strong>.", name, until, zoneAt(gme.GameTime(t.until)))
	default:
		when := s.whenText(lang, t, now)
		if t.until != 0 {
			when = tr.T(lang, "%s, until %s", when, until)
		}
		if s.Others == "keep" {
			main = tr.T(lang, "%s will be open <strong>%s</strong>, <strong>on top of the hours it already has</strong>.", name, when)
		} else {
			main = tr.T(lang, "%s will be open <strong>%s</strong>, and <strong>closed the rest of the time</strong>.", name, when)
		}
	}
	switch {
	case t.over == 0:
	case s.Edit != "" && s.After != afterStay:
		after = tr.T(lang, "After %s, it <strong>goes back to how it is without this rule</strong>.", until)
	case s.After == afterStay:
		after = tr.T(lang, "After %s, it <strong>stays closed</strong> until you open it again.", until)
	default:
		after = tr.T(lang, "After %s, it <strong>goes back to how it is today</strong>.", until)
	}
	return template.HTML(main), template.HTML(after)
}

// announceText returns what to tell the players: its hours, without what the operator chose
// around them.
func (s openState) announceText(lang string, sub diag.Subject, t openTimes, now time.Time) string {
	name := plainText(template.HTML(subjectName(sub)))
	switch when := s.whenText(lang, t, now); {
	case s.Model == modelAlways:
		return tr.T(lang, "%s is open all the time.", name)
	case s.Model == modelClosed && t.until == 0:
		return tr.T(lang, "%s is closed.", name)
	case s.Model == modelClosed:
		return tr.T(lang, "%s is closed until %s.", name, longInstant(lang, t.until, now))
	case t.until != 0:
		return tr.T(lang, "%s is open %s, until %s.", name, when, longInstant(lang, t.until, now))
	default:
		return tr.T(lang, "%s is open %s.", name, when)
	}
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// plainText returns a sentence without its markup.
func plainText(h template.HTML) string {
	return html.UnescapeString(htmlTag.ReplaceAllString(string(h), ""))
}

// slotsText writes the hours of a window without its dates, server time: "every Friday and
// Saturday, from 18:00 to 22:00". The weekly slots, kept in UTC, are read at the offset of now.
func slotsText(lang string, r overlay.ScheduleRule, now time.Time) []string {
	var parts []string
	_, off := now.Zone()
	var same []struct {
		hours string
		days  []int
	}
	daily := func(day int, hours string) {
		for i := range same {
			if same[i].hours == hours {
				same[i].days = append(same[i].days, day)
				return
			}
		}
		same = append(same, struct {
			hours string
			days  []int
		}{hours, []int{day}})
	}
	hours := func(from, to string) string {
		switch {
		case from == "00:00" && to == "00:00":
			return tr.T(lang, "all day")
		case to <= from:
			return tr.T(lang, "from %s to %s the next day", from, to)
		}
		return tr.T(lang, "from %s to %s", from, to)
	}
	for _, sp := range r.Weekly {
		clock := func(s string) (int, string, bool) {
			day, hour := splitSlot(s)
			m, ok := clockMinutes(hour)
			for i, d := range weekdays {
				if ok && d.Code == day {
					at := ((i*1440+m+off/60)%10080 + 10080) % 10080
					return at / 1440, clockText(at % 1440), true
				}
			}
			return 0, "", false
		}
		d1, h1, ok1 := clock(sp.From)
		d2, h2, ok2 := clock(sp.To)
		switch {
		case !ok1 || !ok2:
			parts = append(parts, sp.From+" → "+sp.To)
		case d1 == d2 && h1 < h2, d2 == (d1+1)%7 && h2 <= h1:
			daily(d1, hours(h1, h2))
		case h1 == "00:00" && h2 == "00:00": // several whole days
			for d := d1; d != d2; d = (d + 1) % 7 {
				daily(d, hours(h1, h2))
			}
		default:
			parts = append(parts, tr.T(lang, "every week, %s %s → %s %s", weekdays[d1].Label.In(lang), h1, weekdays[d2].Label.In(lang), h2))
		}
	}
	for _, x := range same {
		slices.Sort(x.days)
		names := make([]string, len(x.days))
		for i, d := range x.days {
			names[i] = weekdays[d].Label.In(lang)
		}
		parts = append(parts, tr.T(lang, "every %s##weekday", enumerate(lang, names))+", "+x.hours)
	}
	for _, sp := range r.Daily {
		parts = append(parts, tr.T(lang, "every day")+", "+hours(sp.From, sp.To))
	}
	for _, sp := range r.Yearly {
		parts = append(parts, yearText(lang, sp))
	}
	for _, l := range calendarLines(overlay.ScheduleRule{Monthly: r.Monthly}) {
		parts = append(parts, l.In(lang))
	}
	return parts
}

// yearText writes a yearly span, whose end is excluded: "every year, from 20 Dec to 31 Dec
// included".
func yearText(lang string, sp overlay.RuleWeekly) string {
	from, err1 := time.Parse("01-02 15:04", sp.From)
	to, err2 := time.Parse("01-02 15:04", sp.To)
	if err1 != nil || err2 != nil {
		return tr.T(lang, "every year, %s → %s", sp.From, sp.To)
	}
	day := func(d time.Time) string { return strconv.Itoa(d.Day()) + " " + monthShort[d.Month()-1].In(lang) }
	if from.Format("15:04") == "00:00" && to.Format("15:04") == "00:00" {
		return tr.T(lang, "every year, from %s to %s included", day(from), day(to.AddDate(0, 0, -1)))
	}
	return tr.T(lang, "every year, from %s at %s to %s at %s", day(from), from.Format("15:04"), day(to), to.Format("15:04"))
}

// ruleDates returns the dates of a window, 0 without one.
func ruleDates(r overlay.ScheduleRule) (open, close int64) {
	if r.Open != nil {
		if at, ok := parseInstant(*r.Open, time.UTC); ok {
			open = at.Unix()
		}
	}
	if r.Close != nil {
		if at, ok := parseInstant(*r.Close, time.UTC); ok {
			close = at.Unix()
		}
	}
	return open, close
}

// fullHours writes the hours of a window and its dates, past ones included: what the sentence
// of a rule says after "is open".
func fullHours(lang string, r overlay.ScheduleRule, now time.Time) string {
	parts := slotsText(lang, r, now)
	open, close := ruleDates(r)
	switch {
	case open != 0 && close != 0 && len(parts) > 0: // the hours are said already
		day := func(unix int64) string { return dayList(lang, []time.Time{gme.GameTime(unix)}) }
		parts = append(parts, tr.T(lang, "between %s and %s##days", day(open), day(close-1)))
	case open != 0 && close != 0:
		parts = append(parts, tr.T(lang, "from %s to %s##instants", longInstant(lang, open, now), longInstant(lang, close, now)))
	case open != 0:
		parts = append(parts, tr.T(lang, "from %s", longInstant(lang, open, now)))
	case close != 0:
		parts = append(parts, tr.T(lang, "until %s", longInstant(lang, close, now)))
	}
	if len(parts) == 0 {
		return tr.T(lang, "all the time")
	}
	return strings.Join(parts, ", ")
}

// describeWindow writes the hours a window still gives, server time.
func describeWindow(lang string, r overlay.ScheduleRule, now time.Time) string {
	parts := slotsText(lang, r, now)
	open, close := int64(0), int64(0)
	if r.Open != nil {
		if at, ok := parseInstant(*r.Open, time.UTC); ok && at.After(now) {
			open = at.Unix()
		}
	}
	if r.Close != nil {
		if at, ok := parseInstant(*r.Close, time.UTC); ok {
			close = at.Unix()
		}
	}
	if close != 0 && close <= now.Unix() {
		return tr.T(lang, "closed since %s", longInstant(lang, close, now))
	}
	if open != 0 && close == 0 && len(parts) == 0 {
		return tr.T(lang, "closed until %s, then open", longInstant(lang, open, now))
	}
	if open != 0 {
		parts = append(parts, tr.T(lang, "from %s", longInstant(lang, open, now)))
	}
	if close != 0 {
		parts = append(parts, tr.T(lang, "until %s", longInstant(lang, close, now)))
	}
	if len(parts) == 0 {
		return tr.T(lang, "open all the time")
	}
	return strings.Join(parts, ", ")
}

// vortexOf returns the Vortex row of the dungeon of the subject.
func (m *module) vortexOf(sub diag.Subject) (catalog.VortexDungeon, bool) {
	cat, id := m.catalog(), sub.ID
	switch sub.Kind {
	case diag.SubjectMission:
		mi, ok := cat.Mission(id)
		if !ok {
			return catalog.VortexDungeon{}, false
		}
		id = mi.Dungeon
	case diag.SubjectDungeon:
	default:
		return catalog.VortexDungeon{}, false
	}
	if m.live.Vortex == nil {
		return catalog.VortexDungeon{}, false
	}
	return cat.VortexTable(m.live.Vortex()).Dungeon(id)
}

// vortexDayNames writes "Monday and Thursday".
func (m *module) vortexDayNames(lang string, sub diag.Subject) string {
	d, _ := m.vortexOf(sub)
	var names []string
	for i, open := range d.Days {
		if open {
			names = append(names, weekdays[i].Label.In(lang))
		}
	}
	return enumerate(lang, names)
}

// usualText writes how the subject opens today, as a rule and not at this instant.
func (m *module) usualText(lang string, others []overlay.ScheduleRule, o diag.Opening, now time.Time) string {
	if len(others) > 0 {
		var parts []string
		for _, r := range others {
			parts = append(parts, describeWindow(lang, r, now))
		}
		return strings.Join(parts, "; ")
	}
	for _, l := range o.Levels {
		switch l.Code {
		case diag.LevelDay:
			return tr.T(lang, "open every %s, its day in the Vortex", m.vortexDayNames(lang, o.Subject))
		case diag.LevelKey:
			return tr.T(lang, "open every day to the players who have a key")
		case diag.LevelWeek:
			return tr.T(lang, "open the weeks the summon rotation features it")
		case diag.LevelDungeons:
			return tr.T(lang, "open when one of its dungeons is")
		}
	}
	return tr.T(lang, "open all the time")
}

// whyText says in one sentence why the subject is open or closed.
func (m *module) whyText(lang string, o diag.Opening, now time.Time) string {
	l, on := o.DecidedBy, ""
	if l.On != nil {
		on = l.On.Name
	}
	var why string
	switch l.Code {
	case diag.LevelBattle:
		why = tr.T(lang, "Closed: the server has no battle for this mission, so the game does not show it.")
	case diag.LevelWindow, diag.LevelRotation:
		switch {
		case l.Open && on != "":
			why = tr.T(lang, "Open: the hours of \"%s\" let players in now.", on)
		case l.Open:
			why = tr.T(lang, "Open: we are within its hours.")
		case on != "":
			why = tr.T(lang, "Closed: \"%s\", which holds it, is outside its hours.", on)
		default:
			why = tr.T(lang, "Closed: we are outside its hours.")
		}
	case diag.LevelFeatured:
		why = tr.T(lang, "Open: it is part of the event of the week.")
	case diag.LevelDay:
		if l.Open {
			why = tr.T(lang, "Open: today is its day in the Vortex.")
		} else {
			why = tr.T(lang, "Closed: the Vortex opens it every %s.", m.vortexDayNames(lang, o.Subject))
		}
	case diag.LevelKey:
		why = tr.T(lang, "Open to the players who have a key.")
	case diag.LevelPool:
		why = tr.T(lang, "Closed: this gate has no unit to give.")
	case diag.LevelRail, diag.LevelWeek:
		if l.Open {
			why = tr.T(lang, "Open: this gate is among the tiles of the summon screen.")
		} else {
			why = tr.T(lang, "Closed: this gate is not among the tiles of the summon screen now.")
		}
	case diag.LevelDungeons:
		if l.Open {
			why = tr.T(lang, "Open: at least one of its dungeons is open.")
		} else {
			why = tr.T(lang, "Closed: none of its dungeons is open.")
		}
	case diag.LevelTutorial:
		why = tr.T(lang, "Closed: this is the gate of the tutorial.")
	default:
		why = tr.T(lang, "Open all the time: nothing limits it.")
	}
	if o.Next != nil {
		at := longInstant(lang, int64(o.Next.At), now)
		if o.Next.Opens {
			why += " " + tr.T(lang, "It opens on %s.", at)
		} else {
			why += " " + tr.T(lang, "It closes on %s.", at)
		}
	}
	return why
}

// modelCard is a schedule model on its card.
type modelCard struct {
	Code        string
	Title, Text i18n.Msg
}

var modelCards = []modelCard{
	{modelWeekend, tr.N("This weekend"), tr.N("Or any of the next seven days")},
	{modelEvening, tr.N("Every evening"), tr.N("The same hours, every day")},
	{modelWeekly, tr.N("One day every week"), tr.N("Every Friday, for example")},
	{modelSeason, tr.N("A season every year"), tr.N("20 to 31 December, for example")},
	{modelAlways, tr.N("Always open"), tr.N("Without hours")},
	{modelClosed, tr.N("Closed"), tr.N("Until a date, or until you open it again")},
}

func modelTitle(code string) i18n.Msg {
	for _, c := range modelCards {
		if c.Code == code {
			return c.Title
		}
	}
	return i18n.Msg{}
}
