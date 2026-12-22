package missions

// The mission tree (lands, areas, dungeons, missions) with the state at an instant (now, or
// the simulator's date), a mission's page, and the Vortex matrix. Read only: everything
// comes from the catalog and the game's functions.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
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
	C     catalog.MissionCounts
	Src   string
	Cover bool // Src is a tall map, cropped
}

type areaLine struct {
	catalog.Area
	Card     openCard
	Dungeons int
	C        catalog.MissionCounts
}

// missionLine is a mission with its picture, and why it is closed or when it changes.
type missionLine struct {
	catalog.MissionState
	Src, Why string
}

// placeLine is a dungeon or an area found by its name.
type placeLine struct {
	openCard
	Href, Where string
}

type dungeonBlock struct {
	catalog.Dungeon
	TypeLabel i18n.Msg
	InVortex  bool
	Days      string
	OpenToday bool
	C         catalog.MissionCounts
	Missions  []missionLine
	Card      openCard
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
	Card     openCard // of the area
	AreaLand int32
	Dungeons []dungeonBlock
	Query    string
	Places   []placeLine
	Results  []missionLine
	CanWrite bool
	// State keeps what is open ("open") or closed ("closed") at the date of the page.
	State  string
	States []ruleTab
	// Area: Unfold: everything is unfolded (?expand=1); Folded: some dungeons are folded;
	// Focus: the targeted dungeon (?dungeon=). Land: Filter (?filter=) and the pagination.
	Unfold bool
	Folded bool
	Focus  int32
	Filter string
	Pager  pager
	// Missing: the server read no mission; nil: it did.
	Missing *webadmin.NoGameFile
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
	var rules *forge.RulesSnapshot
	if m.live.Rules != nil {
		rules = m.live.Rules()
	}
	v.CanWrite = c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	if s := q.Get("state"); s == "open" || s == "closed" {
		v.State = s
	}
	banners, at := m.banners(), gme.GameTime(v.At.At)
	keep := func(open bool) bool { return v.State == "" || open == (v.State == "open") }
	cards := func(subs []diag.Subject) []openCard { return m.openCardsAt(r, c, rules, subs, at) }
	lines := func(subs []diag.Subject) []missionLine {
		var out []missionLine
		for _, card := range cards(subs) {
			sub, _ := openState{What: card.Key}.subject()
			st, ok := eval.State(sub.ID)
			if !ok || !keep(card.Open) {
				continue
			}
			line := missionLine{MissionState: st, Src: card.Src}
			if !card.Open || card.Changes {
				line.Why = card.Why
			}
			out = append(out, line)
		}
		return out
	}
	for _, x := range []ruleTab{{Label: c.T("Open and closed")}, {Label: c.T("Open now"), Href: "open"}, {Label: c.T("Closed now"), Href: "closed"}} {
		x.Current = x.Href == v.State
		to := url.Values{}
		for _, k := range []string{"q", "land", "zone", "dungeon", "expand", "filter", "at"} {
			if q.Get(k) != "" {
				to.Set(k, q.Get(k))
			}
		}
		if x.Href != "" {
			to.Set("state", x.Href)
		}
		x.Href = "/missions?" + to.Encode()
		v.States = append(v.States, x)
	}
	crumbs := []web.Crumb{}
	title := c.T("Missions and Vortex")
	switch {
	case v.Query != "":
		query := catalog.ParseQuery(v.Query)
		var places, missions []diag.Subject
		where := map[string]string{}
		for _, a := range cat.SearchAreas(query, 6) {
			places = append(places, diag.Subject{Kind: diag.SubjectArea, ID: a.ID})
		}
		for _, d := range cat.SearchDungeons(query, 12) {
			places = append(places, diag.Subject{Kind: diag.SubjectDungeon, ID: d.ID})
			if a, ok := cat.Area(d.Area); ok {
				where["dungeon-"+strconv.Itoa(int(d.ID))] = a.Name
			}
		}
		for _, card := range cards(places) {
			if keep(card.Open) {
				sub, _ := openState{What: card.Key}.subject()
				v.Places = append(v.Places, placeLine{openCard: card, Href: m.placeHref(sub), Where: where[card.Key]})
			}
		}
		for _, ms := range cat.SearchMissions(query, 50) {
			missions = append(missions, diag.Subject{Kind: diag.SubjectMission, ID: ms.ID})
		}
		v.Results = lines(missions)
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
		v.Filter = strings.TrimSpace(q.Get("filter"))
		needle := strings.ToLower(v.Filter)
		var places []diag.Subject
		for _, d := range dungeons {
			places = append(places, diag.Subject{Kind: diag.SubjectDungeon, ID: d.ID})
		}
		byKey := map[string]openCard{}
		for _, card := range cards(append(places, diag.Subject{Kind: diag.SubjectArea, ID: id})) {
			byKey[card.Key] = card
		}
		v.Card = byKey["area-"+strconv.Itoa(int(id))]
		for _, d := range dungeons {
			b := dungeonBlock{Dungeon: d, TypeLabel: dungeonTypes[d.Type], C: eval.Count(d.Missions)}
			b.Unfolded = v.Unfold || len(dungeons) <= unfoldedDungeons || d.ID == v.Focus
			v.Folded = v.Folded || !b.Unfolded
			if vd, ok := eval.Vortex().Dungeon(d.ID); ok {
				b.InVortex, b.Days, b.OpenToday = true, vortexDays(c.Lang, vd), vd.OpenOn(eval.Weekday)
			}
			b.Card = byKey["dungeon-"+strconv.Itoa(int(d.ID))]
			if !keep(b.Card.Open) || !named(needle, d.Name, d.ID) {
				continue
			}
			if b.Unfolded { // the state of the folded ones is enough
				var subs []diag.Subject
				for _, mid := range d.Missions {
					subs = append(subs, diag.Subject{Kind: diag.SubjectMission, ID: mid})
				}
				b.Missions = lines(subs)
			} else {
				for _, mid := range d.Missions {
					if st, ok := eval.State(mid); ok {
						b.Missions = append(b.Missions, missionLine{MissionState: st})
					}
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
		byKey := map[string]openCard{}
		explain := func(list []catalog.Area) {
			var subs []diag.Subject
			for _, a := range list {
				subs = append(subs, diag.Subject{Kind: diag.SubjectArea, ID: a.ID})
			}
			for _, card := range cards(subs) {
				byKey[card.Key] = card
			}
		}
		keyOf := func(a catalog.Area) string { return "area-" + strconv.Itoa(int(a.ID)) }
		var areas []catalog.Area
		for _, a := range v.Land.Areas {
			if named(needle, a.Name, a.ID) {
				areas = append(areas, a)
			}
		}
		if v.State != "" {
			explain(areas)
			areas = slices.DeleteFunc(areas, func(a catalog.Area) bool { return !keep(byKey[keyOf(a)].Open) })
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
			if v.State != "" {
				href += "&state=" + v.State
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
		shown := areas[min(from, len(areas)):min(from+areasPerPage, len(areas))]
		if v.State == "" {
			explain(shown)
		}
		for _, a := range shown {
			v.Areas = append(v.Areas, areaLine{Area: a, Card: byKey[keyOf(a)], Dungeons: len(cat.DungeonsOf(a.ID)), C: eval.Count(byArea[a.ID])})
		}
		title = c.T("Land %d: %s", id, c.Text(v.Land.Name))
		crumbs = append(crumbs, web.Crumb{Label: c.T("Land %d", id)})
	default:
		v.Total = eval.Count(all)
		for _, l := range cat.Lands() {
			line := landLine{Land: l, C: eval.Count(byLand[l.ID])}
			line.Src, line.Cover = m.landPicture(l, banners)
			v.Lands = append(v.Lands, line)
		}
	}
	v.Missing = m.noMissions(c)
	p := m.page(r, c, title, crumbs...)
	p.Lead = c.T("Every land, dungeon and mission of the game, with what is open now and why.")
	switch {
	case v.Missing != nil:
		webadmin.Guide(p, c.T("The server has no quest to show yet. Give it the tables of the game first."), web.MoodWorried)
	case v.Query != "" && len(v.Places)+len(v.Results) == 0:
		webadmin.Guide(p, c.T("Nothing has this name. Try a shorter word, or the id."), web.MoodNeutral)
	case v.Area != nil:
		webadmin.Guide(p, c.T("\"Open or close\" on a dungeon asks when, then shows the result before writing anything."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("Search by name: it is the quickest way to a dungeon or a mission."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "tree", p)
}

// noMissions says why the server has no mission at all: its table is missing, or empty. nil: it has some.
func (m *module) noMissions(c *webadmin.Ctx) *webadmin.NoGameFile {
	if len(m.catalog().Missions()) > 0 {
		return nil
	}
	if v, ok := c.NoGameFile(m.s.GameTable("mission_mst.json")); ok {
		return &v
	}
	return &webadmin.NoGameFile{Icon: "file-json", Title: c.T("No mission in the game"),
		Text: c.T("The table mission_mst.json was read and holds no mission. Check it, then restart the server.")}
}

func named(needle, name string, id int32) bool {
	return needle == "" || strings.Contains(strings.ToLower(name), needle) || strings.Contains(strconv.Itoa(int(id)), needle)
}

// placeHref returns the page of the tree that shows an area or a dungeon.
func (m *module) placeHref(sub diag.Subject) string {
	n := strconv.Itoa(int(sub.ID))
	if sub.Kind == diag.SubjectArea {
		return "/missions?zone=" + n
	}
	d, _ := m.catalog().Dungeon(sub.ID)
	return "/missions?zone=" + strconv.Itoa(int(d.Area)) + "&dungeon=" + n + "#d" + n
}

// ---- Mission page --------------------------------------------------------------------------

// enemyGroup is the same enemy several times in a wave.
type enemyGroup struct {
	Name, Src string
	N         int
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
	Groups  []enemyGroup
}

// giftLink prefills "Give" (docs/web/players.md) with a reward of the mission.
type giftLink struct{ Label, Query string }

// clearLine is a player on the page of a mission: who cleared it, or who was searched.
type clearLine struct {
	ID, Name string
	Level    int64
	Note     string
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
	Card     openCard
	Hours    bool // a window names the mission itself
	Rules    []ruleCard
	Who      *admincore.MissionClears
	WhoText  string
	Last     []clearLine
	Player   string // searched
	Found    []clearLine
	Gifts    []giftLink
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

// rulesOver returns the rules of the file that reach a mission: on it, its dungeon or its area.
// hours: a window names the mission itself. None when the file is unreadable (the page of the
// rules says so).
func (m *module) rulesOver(r *http.Request, c *webadmin.Ctx, st catalog.MissionState, at time.Time) (out []ruleCard, hours bool, err error) {
	f, _, err := m.s.Rules()
	if err != nil {
		return nil, false, nil
	}
	review, err := m.reviewer().RulesCheck(r.Context(), at)
	if err != nil {
		return nil, false, err
	}
	for i, card := range m.ruleCards(r, c, f, review, at) {
		for _, on := range review.Rules[i].On {
			mine := on.Kind == diag.SubjectMission && on.ID == st.ID
			if mine || on.Kind == diag.SubjectDungeon && on.ID == st.Dungeon || on.Kind == diag.SubjectArea && on.ID == st.Area {
				out = append(out, card)
				hours = hours || mine && card.Kind == diag.RuleWindow
				break
			}
		}
	}
	return out, hours, nil
}

// giftKinds are the rewards that "Give" sends to one player, by type code of the list.
var giftKinds = map[string]string{"3": "zel", "8": "gems", "11": "karma", "6": "unit", "4": "item", "5": "item", "7": "item"}

// missionPlayers fills who cleared the mission, the player searched (?player=) and the links that
// give them its reward.
func (m *module) missionPlayers(r *http.Request, c *webadmin.Ctx, v *missionView) error {
	if m.cfg.Diag == nil {
		return nil
	}
	who, err := m.cfg.Diag.MissionClears(r.Context(), v.St.ID, 8)
	if err != nil {
		return err
	}
	v.Who = &who
	v.WhoText = tr.Plural(c.Lang, int(who.Players), "%d player has finished it", "%d players have finished it", who.Players) + ", " +
		tr.Plural(c.Lang, int(who.Clears), "%d victory in all.", "%d victories in all.", who.Clears)
	if who.Players > int64(len(who.Last)) {
		v.WhoText += " " + c.T("The latest:")
	}
	now := m.serverNow()
	for _, x := range who.Last {
		line := clearLine{ID: x.ID, Name: x.Username, Level: x.Level, Note: tr.Plural(c.Lang, int(x.Count), "%d victory", "%d victories", x.Count)}
		if x.LastAt > 0 {
			line.Note += " · " + c.T("last on %s", longInstant(c.Lang, x.LastAt, now))
		}
		v.Last = append(v.Last, line)
	}
	if !c.Account.Can(adminauth.PermPlayersWrite) {
		return nil
	}
	for _, e := range v.FirstList {
		parts := strings.Split(e.Raw, ":")
		kind := giftKinds[parts[0]]
		if kind == "" || len(parts) < 3 || len(v.Gifts) == 3 {
			continue
		}
		q := url.Values{"kind": {kind}, "count": {parts[2]}, "text": {v.St.Name}}
		if kind == "unit" || kind == "item" {
			q.Set(kind+"_id", parts[1])
		}
		name := e.Name
		if name == "" {
			name = c.Text(e.Label)
		}
		v.Gifts = append(v.Gifts, giftLink{Label: c.T("Give %s × %s", parts[2], name), Query: q.Encode()})
	}
	if v.Player = strings.TrimSpace(r.URL.Query().Get("player")); v.Player != "" {
		found, err := m.cfg.Diag.FindPlayers(r.Context(), v.Player, 8)
		if err != nil {
			return err
		}
		for _, x := range found {
			v.Found = append(v.Found, clearLine{ID: x.ID, Name: x.Username, Level: x.Level})
		}
	}
	return nil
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
	at := gme.GameTime(v.At.At)
	if cards := m.openCardsAt(r, c, rules, []diag.Subject{{Kind: diag.SubjectMission, ID: id}}, at); len(cards) > 0 {
		v.Card = cards[0]
	}
	if m.s.Enabled() {
		var err error
		if v.Rules, v.Hours, err = m.rulesOver(r, c, st, at); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	if m.live.Record != nil {
		if rec, ok := m.live.Record(id); ok {
			for _, stage := range rec.Stages {
				wave := waveLine{Boss: stage.IsBoss}
				for _, e := range stage.BattleMonsters {
					src := "unit/img/unit_ills_thum_" + strconv.Itoa(int(e.UnitID)) + ".png"
					if i := slices.IndexFunc(wave.Groups, func(g enemyGroup) bool { return g.Name == e.Name }); i >= 0 {
						wave.Groups[i].N++
					} else {
						if m.cfg.HasContent == nil || !m.cfg.HasContent(src) {
							src = ""
						} else {
							src = "/content/" + src
						}
						wave.Groups = append(wave.Groups, enemyGroup{e.Name, src, 1})
					}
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
	if err := m.missionPlayers(r, c, &v); err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, st.Name, web.Crumb{Label: st.AreaName, Href: "/missions?zone=" + strconv.Itoa(int(st.Area)) + v.At.Amp}, web.Crumb{Label: st.Name})
	p.Lead = c.T("A mission of %s, in %s.", st.DungeonName, st.AreaName)
	switch {
	case v.Card.Open:
		webadmin.Guide(p, c.T("Players can enter now. Below, what it gives and who has finished it."), web.MoodNeutral)
	case !st.Archived:
		webadmin.Guide(p, c.T("The game does not show a mission without a battle. Compose one in the wave editor."), web.MoodWorried)
	default:
		webadmin.Guide(p, c.T("It is closed for now. \"Open or close\" lets you choose its hours."), web.MoodNeutral)
	}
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
	Missing     *webadmin.NoGameFile // the server read no mission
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
	v.Missing = m.noMissions(c)
	p := m.page(r, c, c.T("Vortex"), web.Crumb{Label: c.T("Vortex")})
	p.Lead = c.T("The dungeons of the Vortex, day by day, and what is open today.")
	if len(v.Today) == 0 {
		webadmin.Guide(p, c.T("No dungeon of the Vortex is open that day: players find the portal empty."), web.MoodWorried)
	} else {
		webadmin.Guide(p, c.T("Each dungeon has its days. To open one at chosen hours, go through \"Open or close something\"."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "vortex", p)
}
