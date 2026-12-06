package missions

// The mission tree (lands, areas, dungeons, missions) with the state at an instant (now, or
// the simulator's date), a mission's page, and the Vortex matrix. Read only: everything
// comes from the catalog and the game's functions.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// dayShort are the short names of the days, Monday first.
var dayShort = []i18n.Msg{tr.N("Mon##abbr"), tr.N("Tue##abbr"), tr.N("Wed##abbr"), tr.N("Thu##abbr"), tr.N("Fri##abbr"),
	tr.N("Sat##abbr"), tr.N("Sun##abbr")}

// shortDays returns the short names of the days in the language lang, Monday first.
func shortDays(lang string) []string {
	out := make([]string, len(dayShort))
	for i, d := range dayShort {
		out[i] = d.In(lang)
	}
	return out
}

// dungeonTypes are the known dungeon_type values (plan § 4.4).
var dungeonTypes = map[int32]i18n.Msg{1: tr.N("Frontier Hunter"), 2: tr.N("lab"), 8: tr.N("lab"), 6: tr.N("training"), 100: tr.N("daily")}

type landLine struct {
	catalog.Land
	C catalog.MissionCounts
}

type areaLine struct {
	catalog.Area
	Dungeons int
	C        catalog.MissionCounts
}

type dungeonBlock struct {
	catalog.Dungeon
	TypeLabel i18n.Msg
	InVortex  bool
	Days      string
	OpenToday bool
	C         catalog.MissionCounts
	Missions  []catalog.MissionState
	// Unfolded: its missions are unfolded (short area, dungeon targeted by ?dungeon=, or
	// ?expand=1); otherwise they are in a fold, for a short page on a phone.
	Unfolded bool
}

// pager is the pagination of a list (template c-pagination).
type pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

const (
	// areasPerPage is the number of areas of a land per page.
	areasPerPage = 30
	// unfoldedDungeons: beyond it, the missions of an area's dungeons are folded.
	unfoldedDungeons = 3
)

type treeView struct {
	Tabs     []tab
	At       instant
	Today    string
	Total    catalog.MissionCounts
	Rules    int
	Lands    []landLine
	Land     *catalog.Land
	Areas    []areaLine
	Area     *catalog.Area
	AreaLand int32
	Dungeons []dungeonBlock
	Query    string
	Results  []catalog.MissionState
	// Area: Unfold: everything is unfolded (?expand=1); Folded: some dungeons are folded;
	// Focus: the targeted dungeon (?dungeon=). Land: Filter (?filter=) and the pagination.
	Unfold bool
	Folded bool
	Focus  int32
	Filter string
	Pager  pager
}

// vortexDays returns "Mon Wed", "every day", "with a key", in the language lang.
func vortexDays(lang string, d catalog.VortexDungeon) string {
	switch {
	case d.Always:
		return tr.T(lang, "every day")
	case d.Keyed && !d.OpenOn(0) && !d.OpenOn(1) && !d.OpenOn(2) && !d.OpenOn(3) && !d.OpenOn(4) && !d.OpenOn(5) && !d.OpenOn(6):
		return tr.T(lang, "with a key")
	}
	var parts []string
	for day := 0; day < 7; day++ {
		if d.Days[day] {
			parts = append(parts, dayShort[day].In(lang))
		}
	}
	return strings.Join(parts, " ")
}

func (m *module) tree(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	cat := m.catalog()
	v := treeView{Tabs: m.tabs("/missions"), At: m.instantOf(q.Get("at")), Query: strings.TrimSpace(q.Get("q"))}
	eval := cat.MissionEval(m.live, timeOf(v.At.At))
	v.Today = dayShort[eval.Weekday].In(c.Lang)
	if m.live.Rules != nil {
		if rules := m.live.Rules(); rules != nil {
			v.Rules = len(rules.Schedules) + len(rules.Unlocks) + len(rules.Squads)
		}
	}
	byLand, byArea := map[int32][]int32{}, map[int32][]int32{}
	var all []int32
	for _, ms := range cat.Missions() {
		byLand[ms.Land] = append(byLand[ms.Land], ms.ID)
		byArea[ms.Area] = append(byArea[ms.Area], ms.ID)
		all = append(all, ms.ID)
	}
	crumbs := []web.Crumb{}
	title := c.T("Missions and Vortex")
	switch {
	case v.Query != "":
		for _, ms := range cat.SearchMissions(catalog.ParseQuery(v.Query), 50) {
			if st, ok := eval.State(ms.ID); ok {
				v.Results = append(v.Results, st)
			}
		}
		title = c.T("Mission search")
		crumbs = append(crumbs, web.Crumb{Label: c.T("Search##noun")})
	case q.Get("zone") != "":
		id, _ := parseInt32(q.Get("zone"))
		a, ok := cat.Area(id)
		if !ok {
			m.notFound(w, r, c, c.T("This area does not exist."))
			return
		}
		v.Area, v.AreaLand = &a, a.Land
		v.Unfold = q.Get("expand") == "1"
		v.Focus, _ = parseInt32(q.Get("dungeon"))
		dungeons := cat.DungeonsOf(id)
		for _, d := range dungeons {
			b := dungeonBlock{Dungeon: d, TypeLabel: dungeonTypes[d.Type], C: eval.Count(d.Missions)}
			b.Unfolded = v.Unfold || len(dungeons) <= unfoldedDungeons || d.ID == v.Focus
			v.Folded = v.Folded || !b.Unfolded
			if vd, ok := eval.Vortex().Dungeon(d.ID); ok {
				b.InVortex, b.Days, b.OpenToday = true, vortexDays(c.Lang, vd), vd.OpenOn(eval.Weekday)
			}
			for _, mid := range d.Missions {
				if st, ok := eval.State(mid); ok {
					b.Missions = append(b.Missions, st)
				}
			}
			v.Dungeons = append(v.Dungeons, b)
		}
		title = a.Name
		crumbs = append(crumbs, web.Crumb{Label: c.T("Land %d", a.Land), Href: "/missions?land=" + strconv.Itoa(int(a.Land)) + v.At.Amp},
			web.Crumb{Label: a.Name})
	case q.Get("land") != "":
		id, _ := parseInt32(q.Get("land"))
		for _, l := range cat.Lands() {
			if l.ID == id {
				land := l
				v.Land = &land
			}
		}
		if v.Land == nil {
			m.notFound(w, r, c, c.T("This land does not exist."))
			return
		}
		// Filter by name or id, then one page of areas: only its areas are evaluated.
		v.Filter = strings.TrimSpace(q.Get("filter"))
		needle := strings.ToLower(v.Filter)
		var areas []catalog.Area
		for _, a := range v.Land.Areas {
			if needle == "" || strings.Contains(strings.ToLower(a.Name), needle) || strings.Contains(strconv.Itoa(int(a.ID)), needle) {
				areas = append(areas, a)
			}
		}
		v.Pager = pager{Page: 1, Pages: (len(areas) + areasPerPage - 1) / areasPerPage, Total: len(areas)}
		if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 1 && n <= v.Pager.Pages {
			v.Pager.Page = n
		}
		pageLink := func(n int) string {
			href := "/missions?land=" + strconv.Itoa(int(id)) + "&page=" + strconv.Itoa(n) + v.At.Amp
			if v.Filter != "" {
				href += "&filter=" + url.QueryEscape(v.Filter)
			}
			return href
		}
		if v.Pager.Page > 1 {
			v.Pager.Prev = pageLink(v.Pager.Page - 1)
		}
		if v.Pager.Page < v.Pager.Pages {
			v.Pager.Next = pageLink(v.Pager.Page + 1)
		}
		from := (v.Pager.Page - 1) * areasPerPage
		for _, a := range areas[min(from, len(areas)):min(from+areasPerPage, len(areas))] {
			v.Areas = append(v.Areas, areaLine{Area: a, Dungeons: len(cat.DungeonsOf(a.ID)), C: eval.Count(byArea[a.ID])})
		}
		title = c.T("Land %d: %s", id, c.Text(v.Land.Name))
		crumbs = append(crumbs, web.Crumb{Label: c.T("Land %d", id)})
	default:
		v.Total = eval.Count(all)
		for _, l := range cat.Lands() {
			v.Lands = append(v.Lands, landLine{Land: l, C: eval.Count(byLand[l.ID])})
		}
	}
	p := m.page(r, c, title, crumbs...)
	p.Data = v
	m.render(w, r, http.StatusOK, "tree", p)
}

// ---- Mission page --------------------------------------------------------------------------

type ruleRef struct {
	Kind  string // fenetre, condition, escouade
	ID    string
	Level string // mission, dungeon, area
	Known bool
	State catalog.WindowState
	Text  string
}

type enemyLine struct {
	Name         string
	HP, Atk, Def uint32
	AI           uint32
	CapturePct   uint32
	ChestPct     uint32
}

type waveLine struct {
	Boss    bool
	Enemies []enemyLine
}

type clearStats struct {
	Runs, Clears, Fails, Abandons int64
	Seconds, Turns                string
}

type missionView struct {
	Tabs     []tab
	At       instant
	CanWrite bool
	St       catalog.MissionState
	Days     string
	Rules    []ruleRef
	Waves    []waveLine
	Enemies  int
	Clears   *clearStats
	First    string
	Repeat   string
	// FirstList, RepeatList: the rewards served, named; Next: those of the next startup
	// (nil: overlay disabled or table unreadable); Waiting: they differ.
	FirstList, RepeatList []rewardEntry
	Next                  *overlay.MissionRewards
	Waiting               bool
	// Fight is the file server/missions/<id>.json (nil: none); InArchive: the archive has a
	// battle for this mission.
	Fight      *overlay.FileState
	FightShape overlay.FightShape
	InArchive  bool
	// Reserved: the loader never lets the battle of this mission be replaced.
	Reserved bool
	// Needs are the story prerequisites (need_mission_id), named.
	Needs []target
}

func hasID(list []int32, id int32) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}

// median renders a median from forgeClears.php (number or null) as text.
func median(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return ""
}

func (m *module) mission(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := parseInt32(r.PathValue("id"))
	cat := m.catalog()
	v := missionView{Tabs: m.tabs("/missions"), At: m.instantOf(r.URL.Query().Get("at"))}
	eval := cat.MissionEval(m.live, timeOf(v.At.At))
	st, found := eval.State(id)
	if !ok || !found {
		m.notFound(w, r, c, c.T("This mission does not exist."))
		return
	}
	v.St = st
	v.Reserved = reservedMission(id)
	v.Needs = m.targetsOf("mission", st.Needs)
	if st.InVortex {
		v.Days = vortexDays(c.Lang, st.Days)
	}
	var rules *forge.RulesSnapshot
	if m.live.Rules != nil {
		rules = m.live.Rules()
	}
	if rules != nil {
		for i := range rules.Schedules {
			s := &rules.Schedules[i]
			level := ""
			switch {
			case hasID(s.Targets.Missions, id):
				level = "mission"
			case hasID(s.Targets.Dungeons, st.Dungeon):
				level = "dungeon"
			case hasID(s.Targets.Areas, st.Area):
				level = "zone"
			}
			if level != "" {
				v.Rules = append(v.Rules, ruleRef{Kind: "window", ID: s.ID, Level: level, Known: true, State: catalog.WindowAt(s, v.At.At)})
			}
		}
		for i := range rules.Unlocks {
			u := &rules.Unlocks[i]
			if u.Missions.Contains(id) {
				mode := c.T("all##missions")
				if !u.NeedsAll {
					mode = c.T("only one")
				}
				names := make([]string, 0, len(u.Needs))
				for _, n := range u.Needs {
					names = append(names, cat.MissionName(n))
				}
				v.Rules = append(v.Rules, ruleRef{Kind: "condition", ID: u.ID, Text: c.T("to finish (%s): %s", mode, strings.Join(names, ", "))})
			}
		}
		for _, s := range rules.SquadRulesFor(id) {
			v.Rules = append(v.Rules, ruleRef{Kind: "squad", ID: s.ID, Text: s.Message})
		}
	}
	if m.live.Record != nil {
		if rec, ok := m.live.Record(id); ok {
			for _, stage := range rec.Stages {
				wave := waveLine{Boss: stage.IsBoss}
				for _, e := range stage.BattleMonsters {
					wave.Enemies = append(wave.Enemies, enemyLine{Name: e.Name, HP: uint32(e.Hp), Atk: uint32(e.Atk), Def: uint32(e.Def),
						AI: uint32(e.AiID), CapturePct: uint32(e.UnitDropChance), ChestPct: uint32(e.TreasureChestChance)})
				}
				v.Enemies += len(wave.Enemies)
				v.Waves = append(v.Waves, wave)
			}
		}
	}
	if m.live.Clears != nil {
		var doc struct {
			Missions map[string]map[string]any `json:"missions"`
		}
		if json.Unmarshal([]byte(m.live.Clears()), &doc) == nil {
			if a, ok := doc.Missions[strconv.Itoa(int(id))]; ok {
				n := func(k string) int64 { f, _ := a[k].(float64); return int64(f) }
				v.Clears = &clearStats{Runs: n("runs"), Clears: n("clears"), Fails: n("fails"), Abandons: n("abandons"),
					Seconds: median(a["clear_seconds_median"]), Turns: median(a["clear_turns_median"])}
			}
		}
	}
	if row := missionRow(id); row != nil {
		v.First, v.Repeat = row.ClearRewards, row.RepeatClearBonus
		v.FirstList, _ = rewardList(cat, v.First)
		v.RepeatList, _ = rewardList(cat, v.Repeat)
	}
	v.CanWrite = c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	if m.live.InArchive != nil {
		v.InArchive = m.live.InArchive(id)
	}
	if m.s.Enabled() {
		path := overlay.MissionPath(uint32(id))
		if fs, err := m.s.State(r.Context(), path); err == nil && fs.Present {
			v.Fight = &fs
			if data, present, err := m.s.ReadFile(path); err == nil && present {
				v.FightShape = overlay.ParseFight(data)
			}
		}
		if next, err := m.s.MissionRewards(id); err == nil {
			v.Next = &next
			v.Waiting = next.First != v.First || next.Repeat != v.Repeat
		}
	}
	p := m.page(r, c, st.Name, web.Crumb{Label: st.AreaName, Href: "/missions?zone=" + strconv.Itoa(int(st.Area)) + v.At.Amp}, web.Crumb{Label: st.Name})
	p.Data = v
	m.render(w, r, http.StatusOK, "mission", p)
}

// ---- Vortex --------------------------------------------------------------------------------

type vortexRow struct {
	catalog.VortexDungeon
	Fights int
	Total  int
	// Asked is what server/vortex.json, as written, asks for this dungeon ("Mon Wed",
	// "every day"); "": nothing.
	Asked string
}

// dayLink is a day of the matrix filter.
type dayLink struct {
	Label   string
	Href    string
	Current bool
	Count   int
}

type vortexView struct {
	Tabs       []tab
	At         instant
	CanWrite   bool
	Weekday    int
	Days       []string
	Zone       string
	WeekendAll bool
	Forced     []target
	Rotation   []vortexRow
	Always     []vortexRow
	Keyed      []vortexRow
	Today      []vortexRow
	// The matrix filter: Day is the day shown (-1: the whole week), Shown its dungeons.
	Day      int
	Shown    []vortexRow
	DayLinks []dayLink
	// server/vortex.json (extension X6): its state, what it asks as written (File nil:
	// unreadable by the forms), and what the startup took from it.
	Files       []overlay.FileState
	Pending     bool
	File        *overlay.VortexFile
	FileProblem string
	Asked       int
	WeekendAsk  string // "": the configuration's; "yes", "no" (codes)
	Boot        forge.VortexStatus
}

// askedText returns what the file asks for the dungeon id, in the language lang; "" if it
// asks nothing.
func askedText(lang string, f *overlay.VortexFile, id int32) string {
	if f == nil {
		return ""
	}
	if days := f.DaysOf(id); len(days) > 0 {
		var parts []string
		for i, tok := range forge.VortexDayTokens {
			for _, d := range days {
				if d == tok {
					parts = append(parts, dayShort[i].In(lang))
				}
			}
		}
		return strings.Join(parts, " ")
	}
	if f.Always(id) {
		return tr.T(lang, "every day")
	}
	return ""
}

func (m *module) vortex(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	cat := m.catalog()
	q := r.URL.Query()
	v := vortexView{Tabs: m.tabs("/missions/vortex"), At: m.instantOf(q.Get("at")), Days: shortDays(c.Lang), Zone: "UTC",
		CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(), Boot: forge.GetVortexStatus()}
	eval := cat.MissionEval(m.live, timeOf(v.At.At))
	t := eval.Vortex()
	v.Weekday, v.WeekendAll = eval.Weekday, t.WeekendAll
	if m.live.Zone != nil {
		if z := m.live.Zone(); z != nil {
			v.Zone = z.String()
		}
	}
	if m.s.Enabled() {
		v.Files = m.fileStates(r, overlay.PathVortex)
		for _, f := range v.Files {
			v.Pending = v.Pending || f.Pending
		}
		if f, _, err := m.s.Vortex(); err == nil {
			v.File = f
			v.Asked = len(f.Days) + len(f.AlwaysOpen)
			if f.WeekendOpensAll != nil {
				v.WeekendAsk = "no"
				if *f.WeekendOpensAll {
					v.WeekendAsk = "yes"
				}
			}
		} else {
			v.FileProblem = c.Localize(err)
		}
	}
	rows := func(list []catalog.VortexDungeon) []vortexRow {
		out := make([]vortexRow, 0, len(list))
		for _, d := range list {
			row := vortexRow{VortexDungeon: d, Total: len(d.Missions), Asked: askedText(c.Lang, v.File, d.ID)}
			for _, id := range d.Missions {
				if m.live.Archived != nil && m.live.Archived(id) {
					row.Fights++
				}
			}
			if d.Forced {
				v.Forced = append(v.Forced, m.targetsOf("dungeon", []int32{d.ID})...)
			}
			out = append(out, row)
		}
		return out
	}
	v.Rotation, v.Always, v.Keyed = rows(t.Rotation), rows(t.Always), rows(t.Keyed)
	for _, row := range v.Rotation {
		if row.OpenOn(v.Weekday) {
			v.Today = append(v.Today, row)
		}
	}
	// The filter: the day shown (today, or that of the simulated date) by default;
	// ?day=all: the whole week; ?day=0…6: another day.
	v.Day = v.Weekday
	switch raw := q.Get("day"); {
	case raw == "all":
		v.Day = -1
	case raw != "":
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n < 7 {
			v.Day = n
		}
	}
	link := func(day string) string {
		href := "/missions/vortex?day=" + day
		if v.At.Simulated {
			href += v.At.Amp
		}
		return href
	}
	for day := 0; day < 7; day++ {
		l := dayLink{Label: dayShort[day].In(c.Lang), Href: link(strconv.Itoa(day)), Current: v.Day == day}
		for _, row := range v.Rotation {
			if row.OpenOn(day) {
				l.Count++
			}
		}
		v.DayLinks = append(v.DayLinks, l)
	}
	v.DayLinks = append(v.DayLinks, dayLink{Label: c.T("whole week"), Href: link("all"), Current: v.Day < 0, Count: len(v.Rotation)})
	for _, row := range v.Rotation {
		if v.Day < 0 || row.OpenOn(v.Day) {
			v.Shown = append(v.Shown, row)
		}
	}
	p := m.page(r, c, c.T("Vortex"), web.Crumb{Label: c.T("Vortex")})
	p.Data = v
	m.render(w, r, http.StatusOK, "vortex", p)
}
