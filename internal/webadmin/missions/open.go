package missions

// The guided wizard "Open or close something" (/missions/open, docs/web/missions.md): what,
// when, and after, check. It is a front end over the windows of server/rules.json: the last
// step goes through the same check and the same write as the rule form (checkRules,
// overlay.Service.Write). The state of the wizard travels in the URL; nothing is written before
// the last step.
//
//	GET  /missions/open         1. what (?q= search)
//	GET  /missions/open/when    2. when (?what=dungeon-100600)
//	GET  /missions/open/after   3. and after
//	GET  /missions/open/check   4. check
//	POST /missions/open         the write
//	GET  /missions/open/done    and now?
//
// This file holds the state, its reading and the rules it makes; open_text.go the sentences,
// open_pages.go the pages.

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

const openPath = "/missions/open"

// Schedule models.
const (
	modelWeekend = "weekend" // chosen days of the next seven
	modelEvening = "evening" // the same hours every day
	modelWeekly  = "weekly"  // the same days every week
	modelSeason  = "season"  // the same dates every year
	modelAlways  = "always"
	modelClosed  = "closed"
)

// What happens at the end of a window that has one.
const (
	afterBack = "back" // as it is today
	afterStay = "stay" // closed
)

// openState is the state of the wizard as typed.
type openState struct {
	What        string // "dungeon-100600"
	Model       string
	Days        []string // "2026-12-25" (weekend)
	Weekdays    []string // "fri" (weekly)
	AllDay      bool
	From, To    string // "18:00", server time
	Start, Stop string // "2026-12-20", first and last day (season)
	Until       string // datetime-local, server time (evening, weekly, closed)
	Others      string // "replace" or "keep": the other windows of the subject
	After       string
	Ack         bool // the holders of a key are known
	// Edit is the id of the window being changed: the plan replaces it ("": a new one).
	Edit string
}

func readOpenState(v url.Values) openState {
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	return openState{What: get("what"), Model: get("model"), Days: v["day"], Weekdays: v["wd"], AllDay: v.Has("allday"),
		From: get("from"), To: get("to"), Start: get("start"), Stop: get("stop"), Until: get("until"),
		Others: get("others"), After: get("after"), Ack: v.Has("ack"), Edit: get("edit")}
}

// values returns the state as the parameters of a link.
func (s openState) values() url.Values {
	v := url.Values{}
	for k, x := range map[string]string{"what": s.What, "model": s.Model, "from": s.From, "to": s.To, "start": s.Start,
		"stop": s.Stop, "until": s.Until, "others": s.Others, "after": s.After, "edit": s.Edit} {
		if x != "" {
			v.Set(k, x)
		}
	}
	if len(s.Days) > 0 {
		v["day"] = s.Days
	}
	if len(s.Weekdays) > 0 {
		v["wd"] = s.Weekdays
	}
	if s.AllDay {
		v.Set("allday", "1")
	}
	if s.Ack {
		v.Set("ack", "1")
	}
	return v
}

func (s openState) Link(step string) string {
	path := openPath
	if step != "" {
		path += "/" + step
	}
	return path + "?" + s.values().Encode()
}

// hidden is a hidden field.
type hidden struct{ Name, Value string }

// fields returns the state as hidden fields, without the names of skip.
func (s openState) fields(skip ...string) []hidden {
	var out []hidden
	v := s.values()
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if !slices.Contains(skip, k) {
			for _, x := range v[k] {
				out = append(out, hidden{k, x})
			}
		}
	}
	return out
}

// complete fills what a first visit leaves empty: this weekend, in the evening.
func (s *openState) complete(now time.Time) {
	if s.Model == "" {
		s.Model = modelWeekend
		if len(s.Days) == 0 {
			for _, d := range nextDays(now) {
				if wd := d.Weekday(); wd == time.Friday || wd == time.Saturday || wd == time.Sunday {
					// Friday after Saturday in the list is the one of next week.
					if wd != time.Friday || (now.Weekday() != time.Saturday && now.Weekday() != time.Sunday) {
						if wd != time.Saturday || now.Weekday() != time.Sunday {
							s.Days = append(s.Days, d.Format(time.DateOnly))
						}
					}
				}
			}
		}
		if len(s.Weekdays) == 0 {
			s.Weekdays = []string{"fri"}
		}
	}
	if s.From == "" && s.To == "" {
		s.From, s.To = "18:00", "22:00"
	}
	if s.Start == "" && s.Stop == "" {
		s.Start, s.Stop = now.Format(time.DateOnly), now.AddDate(0, 0, 10).Format(time.DateOnly)
	}
	if s.Others != "keep" || s.Model == modelAlways || s.Model == modelClosed {
		s.Others = "replace"
	}
	if s.After != afterStay || s.Others == "keep" || s.Model == modelClosed {
		s.After = afterBack
	}
}

// nextDays returns the next seven days, today first, at midnight server time.
func nextDays(now time.Time) []time.Time {
	out := make([]time.Time, 7)
	for i := range out {
		out[i] = time.Date(now.Year(), now.Month(), now.Day()+i, 0, 0, 0, 0, now.Location())
	}
	return out
}

// subject reads "dungeon-100600".
func (s openState) subject() (diag.Subject, bool) {
	kind, id, ok := strings.Cut(s.What, "-")
	n, good := parseInt32(id)
	if !ok || !good || !slices.Contains([]string{diag.SubjectMission, diag.SubjectDungeon, diag.SubjectArea, diag.SubjectGate}, kind) {
		return diag.Subject{}, false
	}
	return diag.Subject{Kind: kind, ID: n}, true
}

// openTimes is the state once read: instants and hours, server time.
type openTimes struct {
	days       []time.Time
	weekdays   []int // 0 = Monday
	allDay     bool
	from, to   int       // minutes since midnight; to <= from: the next day
	start, end time.Time // season: first and last day
	until      int64     // evening, weekly, closed; 0: none
	over       int64     // when the window ends for good; 0: never
}

func clockMinutes(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	return t.Hour()*60 + t.Minute(), err == nil
}

// spanOf returns the opening of the day d.
func (t openTimes) spanOf(d time.Time) (time.Time, time.Time) {
	at := func(day, minute int) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day()+day, 0, minute, 0, 0, d.Location())
	}
	switch {
	case t.allDay:
		return at(0, 0), at(1, 0)
	case t.to <= t.from:
		return at(0, t.from), at(1, t.to)
	}
	return at(0, t.from), at(0, t.to)
}

// read checks what was typed. The errors name the field of the "when" page.
func (s openState) read(lang string, now time.Time) (openTimes, []fieldErr) {
	var t openTimes
	var errs []fieldErr
	bad := func(field string, m i18n.Msg) { errs = append(errs, fieldErr{Field: field, Msg: m.In(lang)}) }
	zone := now.Location()
	hours := func(allDay bool) {
		t.allDay = allDay
		if allDay {
			return
		}
		var ok1, ok2 bool
		t.from, ok1 = clockMinutes(s.From)
		t.to, ok2 = clockMinutes(s.To)
		switch {
		case !ok1:
			bad("oc-from", tr.N("Type the opening hour, for example 18:00."))
		case !ok2:
			bad("oc-to", tr.N("Type the closing hour, for example 22:00."))
		case t.from == t.to:
			bad("oc-to", tr.N("It would open and close at the same hour. Change one of them, or choose the whole day."))
		}
	}
	until := func() {
		if s.Until == "" {
			return
		}
		at, ok := parseInstant(s.Until, zone)
		switch {
		case !ok:
			bad("oc-until", tr.N("This end date cannot be read. Type a day and an hour, or leave the field empty."))
		case !at.After(now):
			bad("oc-until", tr.N("This end date is already past. Choose a later one, or leave the field empty."))
		default:
			t.until, t.over = at.Unix(), at.Unix()
		}
	}
	switch s.Model {
	case modelWeekend:
		for _, d := range nextDays(now) {
			if slices.Contains(s.Days, d.Format(time.DateOnly)) {
				t.days = append(t.days, d)
			}
		}
		if len(t.days) == 0 {
			bad("oc-days", tr.N("Tick at least one day."))
		}
		hours(s.AllDay)
		if len(errs) == 0 {
			_, last := t.spanOf(t.days[len(t.days)-1])
			t.over = last.Unix()
			if !last.After(now) {
				bad("oc-to", tr.N("These hours are already past today. Choose later hours, or another day."))
			}
		}
	case modelEvening:
		hours(false)
		until()
	case modelWeekly:
		for i, d := range weekdays {
			if slices.Contains(s.Weekdays, d.Code) {
				t.weekdays = append(t.weekdays, i)
			}
		}
		if len(t.weekdays) == 0 {
			bad("oc-weekdays", tr.N("Tick at least one day of the week."))
		}
		hours(s.AllDay)
		until()
	case modelSeason:
		var err1, err2 error
		t.start, err1 = time.ParseInLocation(time.DateOnly, s.Start, zone)
		t.end, err2 = time.ParseInLocation(time.DateOnly, s.Stop, zone)
		switch {
		case err1 != nil:
			bad("oc-start", tr.N("Choose the first day of the season."))
		case err2 != nil:
			bad("oc-stop", tr.N("Choose the last day of the season."))
		case t.end.AddDate(0, 0, 1).Format("01-02") == t.start.Format("01-02"):
			bad("oc-stop", tr.N("This season lasts the whole year. Choose \"Always open\" instead."))
		}
	case modelAlways:
	case modelClosed:
		until()
	default:
		bad("oc-models", tr.N("Choose a schedule."))
	}
	return t, errs
}

// ---- The rules --------------------------------------------------------------------------

// afterSuffix ends the id of the window that opens the subject again after the main one.
const afterSuffix = "-after"

// openPlan is what the wizard writes.
type openPlan struct {
	file *overlay.RulesFile
	main string   // id of the window ("": none, "always open")
	ids  []string // the windows added
	// others: the windows that already name the subject, as they are now.
	others []overlay.ScheduleRule
}

func hasSubject(r *overlay.ScheduleRule, sub diag.Subject) bool {
	return slices.Contains(*idsOf(r, sub.Kind), sub.ID)
}

func idsOf(r *overlay.ScheduleRule, kind string) *[]int32 {
	switch kind {
	case diag.SubjectMission:
		return &r.Missions
	case diag.SubjectDungeon:
		return &r.Dungeons
	case diag.SubjectArea:
		return &r.Areas
	}
	return &r.Gates
}

func windowsOf(f *overlay.RulesFile, sub diag.Subject) []overlay.ScheduleRule {
	var out []overlay.ScheduleRule
	for i := range f.Schedules {
		if hasSubject(&f.Schedules[i], sub) {
			out = append(out, f.Schedules[i])
		}
	}
	return out
}

// freeID returns want, or want-2, want-3… when a rule of the file already has it.
func freeID(f *overlay.RulesFile, want string) string {
	taken := map[string]bool{}
	for _, r := range f.Schedules {
		taken[r.ID] = true
	}
	for _, r := range f.Unlocks {
		taken[r.ID] = true
	}
	for _, r := range f.Squads {
		taken[r.ID] = true
	}
	for _, r := range f.Rotations {
		taken[r.ID] = true
	}
	id := want
	for n := 2; taken[id]; n++ {
		id = want + "-" + strconv.Itoa(n)
	}
	return id
}

func utcText(unix int64) *string {
	s := time.Unix(unix, 0).UTC().Format("2006-01-02 15:04:05")
	return &s
}

// weeklyUTC writes a span in the clock of the weekly slots of rules.json (UTC).
func weeklyUTC(from, to time.Time) overlay.RuleWeekly {
	text := func(t time.Time) string {
		t = t.UTC()
		return weekdays[(int(t.Weekday())+6)%7].Code + t.Format(" 15:04")
	}
	return overlay.RuleWeekly{From: text(from), To: text(to)}
}

// window returns the window of the state, without id nor target; false for "always open".
func (s openState) window(t openTimes, now time.Time) (overlay.ScheduleRule, bool) {
	var r overlay.ScheduleRule
	switch s.Model {
	case modelWeekend:
		type stretch struct{ from, to time.Time }
		var spans []stretch
		for _, d := range t.days {
			from, to := t.spanOf(d)
			if n := len(spans); n > 0 && !from.After(spans[n-1].to) {
				spans[n-1].to = to
				continue
			}
			spans = append(spans, stretch{from, to})
		}
		r.Open, r.Close = utcText(spans[0].from.Unix()), utcText(t.over)
		if len(spans) > 1 {
			for _, x := range spans {
				r.Weekly = append(r.Weekly, weeklyUTC(x.from, x.to))
			}
		}
	case modelEvening:
		r.Daily = []overlay.RuleWeekly{{From: s.From, To: s.To}}
	case modelWeekly:
		today := nextDays(now)
		for _, wd := range t.weekdays {
			for _, d := range today {
				if (int(d.Weekday())+6)%7 == wd {
					from, to := t.spanOf(d)
					r.Weekly = append(r.Weekly, weeklyUTC(from, to))
				}
			}
		}
	case modelSeason:
		r.Yearly = []overlay.RuleWeekly{{From: t.start.Format("01-02") + " 00:00", To: t.end.AddDate(0, 0, 1).Format("01-02") + " 00:00"}}
	case modelClosed:
		if t.until != 0 {
			r.Open = utcText(t.until)
		} else {
			r.Close = utcText(now.Unix())
		}
		return r, true
	default:
		return r, false
	}
	if t.until != 0 {
		r.Close = utcText(t.until)
	}
	return r, true
}

// plan returns the file that gives the state. The windows that name the subject add up
// (one open is enough), so the others leave it, unless the operator keeps them; to come back
// to today's hours at the end, they return with that date as their opening.
func (s openState) plan(file *overlay.RulesFile, sub diag.Subject, t openTimes, now time.Time) openPlan {
	p := openPlan{file: cloneRules(file), others: windowsOf(file, sub)}
	target := func(r overlay.ScheduleRule, id string) {
		r.ID = freeID(p.file, id)
		r.Missions, r.Dungeons, r.Areas, r.Gates = nil, nil, nil, nil
		*idsOf(&r, sub.Kind) = []int32{sub.ID}
		p.file.Schedules, p.ids = append(p.file.Schedules, r), append(p.ids, r.ID)
	}
	name := sub.Kind + "-" + strconv.Itoa(int(sub.ID))
	if s.Edit != "" {
		name = s.Edit
	}
	if s.Others != "keep" {
		var kept []overlay.ScheduleRule
		for _, r := range p.file.Schedules {
			if hasSubject(&r, sub) {
				ids := idsOf(&r, sub.Kind)
				*ids = slices.DeleteFunc(slices.Clone(*ids), func(id int32) bool { return id == sub.ID })
				if len(r.Missions)+len(r.Dungeons)+len(r.Areas)+len(r.Gates) == 0 {
					continue
				}
			}
			kept = append(kept, r)
		}
		p.file.Schedules = kept
	}
	main, ok := s.window(t, now)
	if !ok {
		return p
	}
	var back []overlay.ScheduleRule
	if s.Others != "keep" && s.After == afterBack && t.over != 0 {
		for _, r := range p.others {
			if r.Close != nil {
				if at, ok := parseInstant(*r.Close, time.UTC); ok && at.Unix() <= t.over {
					continue
				}
			}
			if r.Open != nil {
				if at, ok := parseInstant(*r.Open, time.UTC); ok && at.Unix() > t.over {
					back = append(back, r)
					continue
				}
			}
			r.Open = utcText(t.over)
			back = append(back, r)
		}
		if len(p.others) == 0 && s.Model != modelClosed {
			back = append(back, overlay.ScheduleRule{ID: name + afterSuffix, Open: utcText(t.over)})
		}
	}
	if s.Model == modelClosed && len(p.others) > 0 {
		main = overlay.ScheduleRule{Close: utcText(now.Unix())} // the others open it again at their date
	}
	target(main, name)
	p.main = p.ids[0]
	for _, r := range back {
		target(r, r.ID)
	}
	return p
}

// clockChange returns when the offset of the server's time zone next changes within a year, 0
// if it does not.
func clockChange(now time.Time) int64 {
	_, off := now.Zone()
	for i := 1; i <= 366; i++ {
		d := now.AddDate(0, 0, i)
		if _, o := d.Zone(); o != off {
			return d.Unix()
		}
	}
	return 0
}

// snapshotOf returns the rules of a file as the game would read them, nil if it refuses it.
func snapshotOf(f *overlay.RulesFile) *forge.RulesSnapshot {
	if f.Empty() {
		return forge.ValidateRules([]byte(`{"format":1}`)).Snapshot
	}
	b, err := f.Marshal()
	if err != nil {
		return nil
	}
	return forge.ValidateRules(b).Snapshot
}

// serverNow is the instant of the page, in the server's time zone.
func (m *module) serverNow() time.Time { return m.now().In(gme.LocalZone()) }
