package forge

// Port of forge/RulesLoad.cpp: rules.json, its strict reading, the rule-by-rule check
// and the hot reload. The queries are in rules.go.

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// ---------------------------------------------------------------------------
// rules.json as written. Strict: an unknown key anywhere rejects the file, so that a
// typo never removes a restriction.

type rawWeekly struct{ from, to string }

// rawMonthly is a monthly span: days from/to, or nth/weekday/days (X33).
type rawMonthly struct {
	from, to, nth, days *int32
	weekday             *string
}

type rawSquad struct {
	id             string
	missions       []int32
	dungeons       []int32
	areas          []int32
	elements       []int32
	oneElement     bool
	maxCost        *int32
	maxUnits       *int32
	bannedUnits    []int32
	requiredUnits  []int32
	helper         string
	helperElements []int32
	message        string
}

type rawUnlock struct {
	id        string
	missions  []int32
	dungeons  []int32
	areas     []int32
	gates     []int32
	needs     []int32
	needsMode string
	message   string
}

type rawSchedule struct {
	id       string
	missions []int32
	dungeons []int32
	areas    []int32
	gates    []int32
	open     *string
	close    *string
	weekly   []rawWeekly
	daily    []rawWeekly // "HH:MM" (X33)
	monthly  []rawMonthly
	yearly   []rawWeekly // "MM-DD HH:MM"
	message  string
}

// rawRotationItem is an item of a rotation's pool (X34).
type rawRotationItem struct {
	label                            string
	missions, dungeons, areas, gates []int32
}

type rawRotation struct {
	id      string
	every   string
	anchor  string
	slots   *int32
	pool    []rawRotationItem
	message string
}

type rawRules struct {
	format    *int32
	squads    []rawSquad
	unlocks   []rawUnlock
	schedules []rawSchedule
	rotations []rawRotation
}

// kRulesOpts: unknown key = error, text after the value = error.
var kRulesOpts = packets.Options{ErrorOnUnknownKeys: true, ValidateTrailingWhitespace: true}

const (
	kMaxRulesBytes   = 1 << 20
	kMaxMessageChars = 300
)

func (w *rawWeekly) read(r *GlzReader) {
	r.Object([]GlzField{
		{"from", true, func(r *GlzReader) { r.String(&w.from) }},
		{"to", true, func(r *GlzReader) { r.String(&w.to) }},
	})
}

func (m *rawMonthly) read(r *GlzReader) {
	r.Object([]GlzField{
		{"from", false, func(r *GlzReader) { r.OptInt32(&m.from) }},
		{"to", false, func(r *GlzReader) { r.OptInt32(&m.to) }},
		{"nth", false, func(r *GlzReader) { r.OptInt32(&m.nth) }},
		{"weekday", false, func(r *GlzReader) { r.OptString(&m.weekday) }},
		{"days", false, func(r *GlzReader) { r.OptInt32(&m.days) }},
	})
}

func (it *rawRotationItem) read(r *GlzReader) {
	r.Object([]GlzField{
		{"label", false, func(r *GlzReader) { r.String(&it.label) }},
		{"missions", false, func(r *GlzReader) { r.Int32s(&it.missions) }},
		{"dungeons", false, func(r *GlzReader) { r.Int32s(&it.dungeons) }},
		{"areas", false, func(r *GlzReader) { r.Int32s(&it.areas) }},
		{"gates", false, func(r *GlzReader) { r.Int32s(&it.gates) }},
	})
}

func (ro *rawRotation) read(r *GlzReader) {
	r.Object([]GlzField{
		{"id", true, func(r *GlzReader) { r.String(&ro.id) }},
		{"every", true, func(r *GlzReader) { r.String(&ro.every) }},
		{"anchor", true, func(r *GlzReader) { r.String(&ro.anchor) }},
		{"slots", false, func(r *GlzReader) { r.OptInt32(&ro.slots) }},
		{"pool", true, func(r *GlzReader) {
			readVector(r, &ro.pool, func() rawRotationItem { return rawRotationItem{} }, (*rawRotationItem).read)
		}},
		{"message", false, func(r *GlzReader) { r.String(&ro.message) }},
	})
}

func (s *rawSquad) read(r *GlzReader) {
	r.Object([]GlzField{
		{"id", true, func(r *GlzReader) { r.String(&s.id) }},
		{"missions", true, func(r *GlzReader) { r.Int32s(&s.missions) }},
		{"dungeons", true, func(r *GlzReader) { r.Int32s(&s.dungeons) }},
		{"areas", true, func(r *GlzReader) { r.Int32s(&s.areas) }},
		{"elements", true, func(r *GlzReader) { r.Int32s(&s.elements) }},
		{"one_element", true, func(r *GlzReader) { r.Bool(&s.oneElement) }},
		{"max_cost", false, func(r *GlzReader) { r.OptInt32(&s.maxCost) }},
		{"max_units", false, func(r *GlzReader) { r.OptInt32(&s.maxUnits) }},
		{"banned_units", true, func(r *GlzReader) { r.Int32s(&s.bannedUnits) }},
		{"required_units", true, func(r *GlzReader) { r.Int32s(&s.requiredUnits) }},
		{"helper", true, func(r *GlzReader) { r.String(&s.helper) }},
		{"helper_elements", true, func(r *GlzReader) { r.Int32s(&s.helperElements) }},
		{"message", true, func(r *GlzReader) { r.String(&s.message) }},
	})
}

func (u *rawUnlock) read(r *GlzReader) {
	r.Object([]GlzField{
		{"id", true, func(r *GlzReader) { r.String(&u.id) }},
		{"missions", true, func(r *GlzReader) { r.Int32s(&u.missions) }},
		{"dungeons", true, func(r *GlzReader) { r.Int32s(&u.dungeons) }},
		{"areas", true, func(r *GlzReader) { r.Int32s(&u.areas) }},
		{"gates", true, func(r *GlzReader) { r.Int32s(&u.gates) }},
		{"needs", true, func(r *GlzReader) { r.Int32s(&u.needs) }},
		{"needs_mode", true, func(r *GlzReader) { r.String(&u.needsMode) }},
		{"message", true, func(r *GlzReader) { r.String(&u.message) }},
	})
}

func (s *rawSchedule) read(r *GlzReader) {
	r.Object([]GlzField{
		{"id", true, func(r *GlzReader) { r.String(&s.id) }},
		{"missions", true, func(r *GlzReader) { r.Int32s(&s.missions) }},
		{"dungeons", true, func(r *GlzReader) { r.Int32s(&s.dungeons) }},
		{"areas", true, func(r *GlzReader) { r.Int32s(&s.areas) }},
		{"gates", true, func(r *GlzReader) { r.Int32s(&s.gates) }},
		{"open", false, func(r *GlzReader) { r.OptString(&s.open) }},
		{"close", false, func(r *GlzReader) { r.OptString(&s.close) }},
		{"weekly", true, func(r *GlzReader) {
			out := s.weekly[:0]
			r.Array(func(i int) {
				if i < len(s.weekly) {
					out = append(out, s.weekly[i])
				} else {
					out = append(out, rawWeekly{})
				}
				out[len(out)-1].read(r)
			})
			s.weekly = out
		}},
		{"daily", false, func(r *GlzReader) {
			readVector(r, &s.daily, func() rawWeekly { return rawWeekly{} }, (*rawWeekly).read)
		}},
		{"monthly", false, func(r *GlzReader) {
			readVector(r, &s.monthly, func() rawMonthly { return rawMonthly{} }, (*rawMonthly).read)
		}},
		{"yearly", false, func(r *GlzReader) {
			readVector(r, &s.yearly, func() rawWeekly { return rawWeekly{} }, (*rawWeekly).read)
		}},
		{"message", true, func(r *GlzReader) { r.String(&s.message) }},
	})
}

// readVector reads a std::vector<T> of structures: the existing elements are reread in
// place, the new ones start from newElem (C++ member initializers).
func readVector[T any](r *GlzReader, dst *[]T, newElem func() T, read func(*T, *GlzReader)) {
	old := *dst
	out := old[:0:0]
	r.Array(func(i int) {
		if i < len(old) {
			out = append(out, old[i])
		} else {
			out = append(out, newElem())
		}
		read(&out[len(out)-1], r)
	})
	*dst = out
}

func (raw *rawRules) read(r *GlzReader) {
	r.Object([]GlzField{
		{"format", false, func(r *GlzReader) { r.OptInt32(&raw.format) }},
		{"squads", true, func(r *GlzReader) {
			readVector(r, &raw.squads, func() rawSquad { return rawSquad{helper: "any"} }, (*rawSquad).read)
		}},
		{"unlocks", true, func(r *GlzReader) {
			readVector(r, &raw.unlocks, func() rawUnlock { return rawUnlock{needsMode: "all"} }, (*rawUnlock).read)
		}},
		{"schedules", true, func(r *GlzReader) {
			readVector(r, &raw.schedules, func() rawSchedule { return rawSchedule{} }, (*rawSchedule).read)
		}},
		{"rotations", false, func(r *GlzReader) {
			readVector(r, &raw.rotations, func() rawRotation { return rawRotation{} }, (*rawRotation).read)
		}},
	})
}

var kWeekdays = [...]string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// codePoints counts the UTF-8 code points (bytes that are not continuation bytes).
func codePoints(text string) int {
	n := 0
	for i := 0; i < len(text); i++ {
		if text[i]&0xC0 != 0x80 {
			n++
		}
	}
	return n
}

// daysFromCivil returns the days from 1970-01-01 to y-m-d (proleptic Gregorian;
// H. Hinnant's days_from_civil).
func daysFromCivil(y int64, m, d uint32) int64 {
	if m <= 2 {
		y--
	}
	era := y
	if y < 0 {
		era = y - 399
	}
	era /= 400
	yoe := uint32(y - era*400)
	mp := m + 9
	if m > 2 {
		mp = m - 3
	}
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + int64(doe) - 719468
}

func digitsAt(s string, at, n int) (int, bool) {
	if at+n > len(s) {
		return 0, false
	}
	out := 0
	for i := at; i < at+n; i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		out = out*10 + int(s[i]-'0')
	}
	return out, true
}

// parseUtc turns "YYYY-MM-DD HH:MM:SS" UTC into Unix seconds.
func parseUtc(s string) (int64, bool) {
	if len(s) != 19 || s[4] != '-' || s[7] != '-' || s[10] != ' ' || s[13] != ':' || s[16] != ':' {
		return 0, false
	}
	y, ok1 := digitsAt(s, 0, 4)
	mo, ok2 := digitsAt(s, 5, 2)
	d, ok3 := digitsAt(s, 8, 2)
	h, ok4 := digitsAt(s, 11, 2)
	mi, ok5 := digitsAt(s, 14, 2)
	se, ok6 := digitsAt(s, 17, 2)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		return 0, false
	}
	monthDays := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if mo < 1 || mo > 12 || h > 23 || mi > 59 || se > 59 || y < 1970 {
		return 0, false
	}
	leap := (y%4 == 0 && y%100 != 0) || y%400 == 0
	limit := monthDays[mo-1]
	if mo == 2 && leap {
		limit++
	}
	if d < 1 || d > limit {
		return 0, false
	}
	return daysFromCivil(int64(y), uint32(mo), uint32(d))*86400 + int64(h*3600+mi*60+se), true
}

// parseWeekTime turns "sat 08:00" into minutes since Monday 00:00.
func parseWeekTime(s string) (int32, bool) {
	if len(s) != 9 || s[3] != ' ' || s[6] != ':' {
		return 0, false
	}
	day := []byte(s[:3])
	for i := range day {
		day[i] = util.ToLower(day[i])
	}
	h, ok1 := digitsAt(s, 4, 2)
	m, ok2 := digitsAt(s, 7, 2)
	if !ok1 || !ok2 || h > 23 || m > 59 {
		return 0, false
	}
	for i, name := range kWeekdays {
		if string(day) == name {
			return int32(i*1440 + h*60 + m), true
		}
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// Checking, one rule at a time: a reason removes the rule.

func isAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !isAlnum(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

func commonProblem(id, message string) string {
	if !validID(id) {
		return "A rule id must be 1-64 letters, digits, '_', '.' or '-'."
	}
	if n := codePoints(message); n > kMaxMessageChars {
		return "The message is " + strconv.Itoa(n) + " characters long; at most 300 fit the popup."
	}
	return ""
}

func targetProblem(t Targets, takesGates bool) string {
	idx := mapIndex()
	if len(t.Missions) == 0 && len(t.Dungeons) == 0 && len(t.Areas) == 0 && len(t.Gates) == 0 {
		if takesGates {
			return "The rule names no quest, dungeon, area or banner."
		}
		return "The rule names no quest, dungeon or area."
	}
	for _, id := range t.Missions {
		if _, ok := idx.missions[id]; !ok {
			return "Quest " + strconv.Itoa(int(id)) + " is not in the game."
		}
	}
	for _, id := range t.Dungeons {
		if _, ok := idx.dungeons[id]; !ok {
			return "Dungeon " + strconv.Itoa(int(id)) + " is not in the game."
		}
	}
	for _, id := range t.Areas {
		if !idx.areas[id] {
			return "Area " + strconv.Itoa(int(id)) + " is not in the game."
		}
		if idx.categoryAreas[id] {
			return "Area " + strconv.Itoa(int(id)) + " is a category that holds other areas; put the rule on the areas inside it."
		}
	}
	for _, id := range t.Gates {
		if id == 2000 {
			return "Banner 2000 is the tutorial summon; it cannot take a rule."
		}
		if id <= 0 || !sources.gachaKnown(uint32(id)) {
			return "Banner " + strconv.Itoa(int(id)) + " is not in the game."
		}
	}
	return ""
}

func elementProblem(elements []int32, field string) string {
	for _, e := range elements {
		if e < 1 || e > 6 {
			return field + " has " + strconv.Itoa(int(e)) +
				"; elements are 1 Fire, 2 Water, 3 Earth, 4 Thunder, 5 Light, 6 Dark."
		}
	}
	return ""
}

func unitProblem(units []int32) string {
	for _, u := range units {
		if _, ok := mapIndex().units[u]; !ok {
			return "Unit " + strconv.Itoa(int(u)) + " is not in the game."
		}
	}
	return ""
}

func firstProblem(checks ...func() string) string {
	for _, c := range checks {
		if why := c(); why != "" {
			return why
		}
	}
	return ""
}

func validateSquad(r *rawSquad) (SquadRule, string) {
	if why := commonProblem(r.id, r.message); why != "" {
		return SquadRule{}, why
	}
	out := SquadRule{ID: r.id, Targets: Targets{Missions: r.missions, Dungeons: r.dungeons, Areas: r.areas}}
	why := firstProblem(
		func() string { return targetProblem(out.Targets, false) },
		func() string { return elementProblem(r.elements, "elements") },
		func() string { return elementProblem(r.helperElements, "helper_elements") },
		func() string {
			if r.maxCost != nil && (*r.maxCost < 1 || *r.maxCost > 999) {
				return "max_cost must be 1 to 999."
			}
			return ""
		},
		func() string {
			if r.maxUnits != nil && (*r.maxUnits < 1 || *r.maxUnits > 5) {
				return "max_units must be 1 to 5 (the helper is not counted)."
			}
			return ""
		},
		func() string { return unitProblem(r.bannedUnits) },
		func() string { return unitProblem(r.requiredUnits) },
		func() string {
			if len(r.requiredUnits) > 5 {
				return "required_units lists " + strconv.Itoa(len(r.requiredUnits)) + " units; a squad holds at most 5."
			}
			return ""
		},
		func() string {
			switch r.helper {
			case "any":
				out.Helper = HelperAny
			case "none":
				out.Helper = HelperNone
			case "own_units":
				out.Helper = HelperOwnUnits
			case "friends_only":
				out.Helper = HelperFriendsOnly
			default:
				return "helper \"" + r.helper + "\" is not one of any, none, own_units, friends_only."
			}
			return ""
		},
		func() string {
			if out.Helper == HelperNone && len(r.helperElements) > 0 {
				return "helper none takes no helper_elements: there is no helper to check."
			}
			return ""
		},
	)
	if why != "" {
		return SquadRule{}, why
	}
	out.Elements = r.elements
	out.OneElement = r.oneElement
	if r.maxCost != nil {
		out.MaxCost = *r.maxCost
	}
	if r.maxUnits != nil {
		out.MaxUnits = *r.maxUnits
	}
	for _, u := range r.bannedUnits {
		out.Banned.Insert(u)
	}
	out.Required = r.requiredUnits
	for _, unit := range r.requiredUnits {
		out.RequiredLines = append(out.RequiredLines, lineOf(unit))
	}
	out.HelperElements = r.helperElements
	out.Message = r.message
	var dungeons util.SortedSet[int32]
	expand(out.Targets, &out.Missions, &dungeons)
	return out, ""
}

func validateUnlock(r *rawUnlock) (UnlockRule, string) {
	if why := commonProblem(r.id, r.message); why != "" {
		return UnlockRule{}, why
	}
	out := UnlockRule{ID: r.id, Targets: Targets{Missions: r.missions, Dungeons: r.dungeons, Areas: r.areas, Gates: r.gates}}
	if why := targetProblem(out.Targets, true); why != "" {
		return UnlockRule{}, why
	}
	if len(r.needs) == 0 || len(r.needs) > 20 {
		return UnlockRule{}, "needs must list 1 to 20 quests."
	}
	for _, need := range r.needs {
		if _, ok := mapIndex().missions[need]; !ok {
			return UnlockRule{}, "Needed quest " + strconv.Itoa(int(need)) + " is not in the game."
		}
	}
	if r.needsMode != "all" && r.needsMode != "any" {
		return UnlockRule{}, "needs_mode \"" + r.needsMode + "\" is not all or any."
	}
	out.Needs = r.needs
	out.NeedsAll = r.needsMode == "all"
	out.Message = r.message
	expand(out.Targets, &out.Missions, &out.Dungeons)
	for _, need := range r.needs {
		if out.Missions.Contains(need) {
			return UnlockRule{}, "The rule locks quest " + strconv.Itoa(int(need)) + ", which it also needs, so it could never open."
		}
	}
	return out, ""
}

func validateSchedule(r *rawSchedule) (ScheduleRule, string) {
	if why := commonProblem(r.id, r.message); why != "" {
		return ScheduleRule{}, why
	}
	out := ScheduleRule{ID: r.id, Targets: Targets{Missions: r.missions, Dungeons: r.dungeons, Areas: r.areas, Gates: r.gates}}
	if why := targetProblem(out.Targets, true); why != "" {
		return ScheduleRule{}, why
	}
	for _, f := range []struct {
		field string
		text  *string
		slot  **int64
	}{{"open", r.open, &out.Open}, {"close", r.close, &out.Close}} {
		if f.text == nil {
			continue
		}
		at, ok := parseUtc(*f.text)
		if !ok {
			return ScheduleRule{}, f.field + " \"" + *f.text + "\" is not a UTC time like 2026-10-30 08:00:00."
		}
		*f.slot = &at
	}
	if out.Open != nil && out.Close != nil && *out.Close <= *out.Open {
		return ScheduleRule{}, "close (" + *r.close + ") must be later than open (" + *r.open + ")."
	}
	for _, span := range r.weekly {
		from, ok1 := parseWeekTime(span.from)
		to, ok2 := parseWeekTime(span.to)
		if !ok1 || !ok2 {
			return ScheduleRule{}, "Weekly span from \"" + span.from + "\" to \"" + span.to +
				"\" is not \"<day> HH:MM\" with day mon, tue, wed, thu, fri, sat or sun."
		}
		if from == to {
			return ScheduleRule{}, "Weekly span from " + span.from + " to " + span.to + " is empty."
		}
		out.Weekly = append(out.Weekly, WeeklySpan{From: from, To: to})
	}
	if why := readCalendar(r, &out); why != "" {
		return ScheduleRule{}, why
	}
	out.Message = r.message
	return out, ""
}

// readCalendar checks the calendar spans of a window (X33) into out.
func readCalendar(r *rawSchedule, out *ScheduleRule) string {
	for _, span := range r.daily {
		from, ok1 := parseDayTime(span.from)
		to, ok2 := parseDayTime(span.to)
		if !ok1 || !ok2 {
			return "Daily span from \"" + span.from + "\" to \"" + span.to + "\" is not \"HH:MM\" to \"HH:MM\" (server time)."
		}
		if from == to {
			return "Daily span from " + span.from + " to " + span.to + " is empty."
		}
		out.Daily = append(out.Daily, DailySpan{From: from, To: to})
	}
	for _, span := range r.monthly {
		m, why := monthlySpan(&span)
		if why != "" {
			return why
		}
		out.Monthly = append(out.Monthly, m)
	}
	for _, span := range r.yearly {
		from, ok1 := parseYearPoint(span.from)
		to, ok2 := parseYearPoint(span.to)
		if !ok1 || !ok2 {
			return "Yearly span from \"" + span.from + "\" to \"" + span.to + "\" is not \"MM-DD HH:MM\" to \"MM-DD HH:MM\" (server time)."
		}
		if from.key() == to.key() {
			return "Yearly span from " + span.from + " to " + span.to + " is empty."
		}
		out.Yearly = append(out.Yearly, YearlySpan{From: from, To: to})
	}
	return ""
}

// monthlySpan checks a monthly span: days from/to (1 to 31), or the nth (1 to 5, -1 the
// last) weekday of the month for days days (1 to 14).
func monthlySpan(m *rawMonthly) (MonthlySpan, string) {
	byDays := m.from != nil || m.to != nil
	byNth := m.nth != nil || m.weekday != nil || m.days != nil
	switch {
	case byDays && byNth:
		return MonthlySpan{}, "A monthly span has either from and to (days of the month), or nth, weekday and days."
	case byDays:
		if m.from == nil || m.to == nil || *m.from < 1 || *m.from > 31 || *m.to < 1 || *m.to > 31 {
			return MonthlySpan{}, "A monthly span needs from and to, days of the month from 1 to 31."
		}
		return MonthlySpan{From: *m.from, To: *m.to}, ""
	case byNth:
		if m.nth == nil || m.weekday == nil || (*m.nth < 1 || *m.nth > 5) && *m.nth != -1 {
			return MonthlySpan{}, "A monthly span by weekday needs nth (1 to 5, or -1 for the last) and weekday."
		}
		day := -1
		for i, name := range kWeekdays {
			if strings.ToLower(*m.weekday) == name {
				day = i
			}
		}
		if day < 0 {
			return MonthlySpan{}, "Monthly weekday \"" + *m.weekday + "\" is not mon, tue, wed, thu, fri, sat or sun."
		}
		days := int32(1)
		if m.days != nil {
			days = *m.days
		}
		if days < 1 || days > 14 {
			return MonthlySpan{}, "A monthly span by weekday lasts 1 to 14 days."
		}
		return MonthlySpan{Nth: *m.nth, Weekday: int32(day), Days: days}, ""
	}
	return MonthlySpan{}, "A monthly span is empty."
}

// Rotation limits (X34).
const (
	kMaxRotationPool  = 100
	kMaxRotationLabel = 64
)

// validateRotation checks a rotation (X34).
func validateRotation(r *rawRotation) (RotationRule, string) {
	if why := commonProblem(r.id, r.message); why != "" {
		return RotationRule{}, why
	}
	out := RotationRule{ID: r.id, Message: r.message}
	unit, every, ok := parseEvery(r.every)
	if !ok {
		return RotationRule{}, "every \"" + r.every + "\" is not 1 to 99 followed by d (days), w (weeks) or m (months), like 2w."
	}
	out.Unit, out.Every = unit, every
	anchor, err := time.ParseInLocation("2006-01-02 15:04", r.anchor, time.Local)
	if err != nil || len(r.anchor) != 16 {
		return RotationRule{}, "anchor \"" + r.anchor + "\" is not a server time like 2026-12-14 00:00."
	}
	if unit == 'm' && anchor.Day() > 28 {
		return RotationRule{}, "A monthly rotation needs an anchor on day 1 to 28."
	}
	out.Anchor = anchor.Unix()
	if len(r.pool) < 2 || len(r.pool) > kMaxRotationPool {
		return RotationRule{}, "A rotation pool holds 2 to 100 items."
	}
	out.Slots = 1
	if r.slots != nil {
		out.Slots = *r.slots
	}
	if out.Slots < 1 || int(out.Slots) >= len(r.pool) {
		return RotationRule{}, "slots must be 1 to " + strconv.Itoa(len(r.pool)-1) + " (the pool holds " + strconv.Itoa(len(r.pool)) + " items)."
	}
	seen := map[string]int{}
	for i, item := range r.pool {
		at := "Pool item " + strconv.Itoa(i+1) + ": "
		if codePoints(item.label) > kMaxRotationLabel {
			return RotationRule{}, at + "the label is longer than 64 characters."
		}
		t := Targets{Missions: item.missions, Dungeons: item.dungeons, Areas: item.areas, Gates: item.gates}
		if why := targetProblem(t, true); why != "" {
			return RotationRule{}, at + why
		}
		for _, kind := range []struct {
			name string
			ids  []int32
		}{{"quest", t.Missions}, {"dungeon", t.Dungeons}, {"area", t.Areas}, {"banner", t.Gates}} {
			for _, id := range kind.ids {
				key := kind.name + " " + strconv.Itoa(int(id))
				if j, dup := seen[key]; dup {
					return RotationRule{}, at + key + " is already in item " + strconv.Itoa(j) + "."
				}
				seen[key] = i + 1
			}
		}
		out.Pool = append(out.Pool, RotationItem{Label: item.label, Targets: t})
	}
	return out, ""
}

// parseEvery reads a rotation period: 1 to 99 then d, w or m.
func parseEvery(s string) (byte, int32, bool) {
	if len(s) < 2 || len(s) > 3 {
		return 0, 0, false
	}
	unit := s[len(s)-1]
	if unit != 'd' && unit != 'w' && unit != 'm' {
		return 0, 0, false
	}
	n, ok := digitsAt(s, 0, len(s)-1)
	if !ok || n < 1 {
		return 0, 0, false
	}
	return unit, int32(n), true
}

// parseDayTime reads "HH:MM" into minutes since midnight.
func parseDayTime(s string) (int32, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h, ok1 := digitsAt(s, 0, 2)
	m, ok2 := digitsAt(s, 3, 2)
	if !ok1 || !ok2 || h > 23 || m > 59 {
		return 0, false
	}
	return int32(h*60 + m), true
}

// parseYearPoint reads "MM-DD HH:MM" (February 29 allowed).
func parseYearPoint(s string) (YearPoint, bool) {
	if len(s) != 11 || s[2] != '-' || s[5] != ' ' || s[8] != ':' {
		return YearPoint{}, false
	}
	mo, ok1 := digitsAt(s, 0, 2)
	d, ok2 := digitsAt(s, 3, 2)
	h, ok3 := digitsAt(s, 6, 2)
	mi, ok4 := digitsAt(s, 9, 2)
	if !ok1 || !ok2 || !ok3 || !ok4 || mo < 1 || mo > 12 || d < 1 || h > 23 || mi > 59 {
		return YearPoint{}, false
	}
	if d > [...]int{31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[mo-1] {
		return YearPoint{}, false
	}
	return YearPoint{Month: int32(mo), Day: int32(d), Hour: int32(h), Minute: int32(mi)}, true
}

// ruleLabel: "squads #2" for a rule whose id cannot be used as a name.
func ruleLabel(id, list string, at int) string {
	if validID(id) {
		return id
	}
	return list + " #" + strconv.Itoa(at+1)
}

// RulesParse is forge::RulesParse: the snapshot or the file's error.
type RulesParse struct {
	Snapshot   *RulesSnapshot // nil when the file is rejected
	Error      string         // file-level reason
	RuleErrors []RuleError    // {rule id, reason}
}

// ParseRules is forge::parseRules: one read of the rules.json text (no file, no status
// report).
func ParseRules(text string) RulesParse {
	var out RulesParse
	var raw rawRules
	r := NewGlzReader([]byte(text), kRulesOpts)
	if err := r.Read(raw.read); err != nil {
		out.Error = "rules.json does not read: " + PlainReadError(err, []byte(text))
		return out
	}
	if raw.format == nil || *raw.format != 1 {
		out.Error = "rules.json must say \"format\": 1."
		return out
	}
	snapshot := &RulesSnapshot{}
	ids := map[string]bool{}
	take := func(id, list string, at int, why string) bool {
		label := ruleLabel(id, list, at)
		if why != "" {
			out.RuleErrors = append(out.RuleErrors, RuleError{label, why})
			return false
		}
		if ids[id] {
			out.RuleErrors = append(out.RuleErrors, RuleError{label, "Another rule already uses the id \"" + id + "\"; ids must be unique."})
			return false
		}
		ids[id] = true
		return true
	}
	for i := range raw.squads {
		rule, why := validateSquad(&raw.squads[i])
		if take(raw.squads[i].id, "squads", i, why) {
			snapshot.Squads = append(snapshot.Squads, rule)
		}
	}
	for i := range raw.unlocks {
		rule, why := validateUnlock(&raw.unlocks[i])
		if take(raw.unlocks[i].id, "unlocks", i, why) {
			snapshot.Unlocks = append(snapshot.Unlocks, rule)
		}
	}
	for i := range raw.schedules {
		rule, why := validateSchedule(&raw.schedules[i])
		if take(raw.schedules[i].id, "schedules", i, why) {
			snapshot.Schedules = append(snapshot.Schedules, rule)
		}
	}
	for i := range raw.rotations {
		rule, why := validateRotation(&raw.rotations[i])
		if take(raw.rotations[i].id, "rotations", i, why) {
			snapshot.Rotations = append(snapshot.Rotations, rule)
			snapshot.Schedules = append(snapshot.Schedules, rule.entries()...)
		}
	}
	snapshot.index()
	out.Snapshot = snapshot
	return out
}

// ---------------------------------------------------------------------------
// The active snapshot and its reload.

type rulesLive struct {
	reload      sync.Mutex // one reload at a time; the others take the current snapshot
	snapshot    atomic.Pointer[RulesSnapshot]
	lastCheckMs atomic.Int64
	seen        *fileKey // the last file read (taken or rejected); nil = none
	status      RulesStatus
}

var rulesState = newRulesLive()

func newRulesLive() *rulesLive {
	l := &rulesLive{}
	empty := &RulesSnapshot{}
	empty.index()
	l.snapshot.Store(empty)
	l.lastCheckMs.Store(-(1 << 62)) // INT64_MIN / 2
	return l
}

var steadyStart = time.Now()

// steadyMs is steady_clock in milliseconds.
func steadyMs() int64 { return time.Since(steadyStart).Milliseconds() }

func sameKey(a *fileKey, b fileKey, bOK bool) bool {
	if a == nil || !bOK {
		return a == nil && !bOK
	}
	return *a == b
}

func (l *rulesLive) refuse(why string) {
	logger().Warn("forge: rules.json REJECTED: " + why + "; the previous rules stay live")
	l.status.Error = why
	SetRulesStatus(l.status)
}

// refresh is called with l.reload held.
func (l *rulesLive) refresh() {
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "rules.json")
	key, ok := statKey(path)
	if sameKey(l.seen, key, ok) {
		return
	}
	if ok {
		k := key
		l.seen = &k
	} else {
		l.seen = nil
	}
	if !ok {
		// Removed: no more rules.
		logger().Info("forge: rules.json is gone; no rules are enforced")
		empty := &RulesSnapshot{}
		empty.index()
		l.snapshot.Store(empty)
		l.status = RulesStatus{Engine: true, LoadedAt: unixNow()}
		SetRulesStatus(l.status)
		return
	}
	if key.size > kMaxRulesBytes {
		l.refuse("rules.json is " + strconv.FormatInt(key.size, 10) + " bytes; at most 1 MiB is read.")
		return
	}
	b, err := storage.ReadFile(path)
	if err != nil {
		l.refuse("rules.json cannot be opened.")
		return
	}
	if len(b) > kMaxRulesBytes {
		l.refuse("rules.json is over 1 MiB.")
		return
	}
	text := string(b)
	parsed := ParseRules(text)
	if parsed.Snapshot == nil {
		l.refuse(parsed.Error)
		return
	}
	status := RulesStatus{Engine: true, Sha256: Sha256Hex(b), LoadedAt: unixNow(),
		Squads: int32(len(parsed.Snapshot.Squads)), Unlocks: int32(len(parsed.Snapshot.Unlocks)),
		Schedules: int32(len(parsed.Snapshot.Schedules) - rotationEntries(parsed.Snapshot))}
	for _, e := range parsed.RuleErrors {
		logger().Warn("forge: rules.json rule " + e.Rule + " dropped: " + e.Message)
		status.Errors = append(status.Errors, e)
	}
	logger().Info(fmt.Sprintf("forge: rules.json loaded: %d squad, %d unlock, %d schedule rule(s), %d dropped (sha256 %s)",
		status.Squads, status.Unlocks, status.Schedules, len(status.Errors), status.Sha256))
	l.snapshot.Store(parsed.Snapshot)
	l.status = status
	SetRulesStatus(l.status)
}

// safeRefresh is refresh inside a try/catch (std::exception).
func (l *rulesLive) safeRefresh(prefix string) {
	defer func() {
		if p := recover(); p != nil {
			logger().Error(prefix + fmt.Sprint(p))
		}
	}()
	l.refresh()
}

// Rules is forge::rules(): the active rules (never nil; empty without a file). Rereads
// the file at most every 2 s.
func Rules() *RulesSnapshot {
	l := rulesState
	now := steadyMs()
	if now-l.lastCheckMs.Load() >= 2000 {
		if l.reload.TryLock() {
			if now-l.lastCheckMs.Load() >= 2000 {
				l.safeRefresh("forge: rules.json reload failed: ")
				l.lastCheckMs.Store(steadyMs())
			}
			l.reload.Unlock()
		}
	}
	return l.snapshot.Load()
}

// LoadRulesAtBoot is forge::loadRulesAtBoot: end of startup, the first read, so that
// forgeStatus.php reports on the file from the start.
func LoadRulesAtBoot() {
	l := rulesState
	l.reload.Lock()
	defer l.reload.Unlock()
	l.status.Engine = true
	SetRulesStatus(l.status)
	l.safeRefresh("forge: rules.json could not be read at boot: ")
	l.lastCheckMs.Store(steadyMs())
}
