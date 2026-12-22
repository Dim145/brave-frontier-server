package guildraids

// Scheduling a season, step by step (docs/web/guild-raids.md): what (the map, the opponent, the
// rewards read back), when (a ready-made length, the start in server time, the matches it
// makes), check (what it would run into, internal/diag/challenges.go), then the write of
// guildraids.go, and "And now?". Everything a step knows travels in the address; the write is
// the POST of the season.

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// planFields are the fields of a season, in the order of the POST.
var planFields = []string{"id", "map", "ghost", "start", "rounds", "match_count", "preparation", "close", "battle", "countdown", "rest", "results"}

// preset is a ready-made season: its length, and when it starts.
type preset struct {
	Code        string
	Title, Text i18n.Msg
	rounds      int32
	matches     int32
	prep        time.Duration
	start       func(now time.Time) time.Time
}

// atHour is the next hour h:00 at least one hour ahead, on the day of the week wd (-1: any).
func atHour(now time.Time, wd time.Weekday, h int) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), h, 0, 0, 0, now.Location())
	for t.Sub(now) < time.Hour || (wd >= 0 && t.Weekday() != wd) {
		t = time.Date(t.Year(), t.Month(), t.Day()+1, h, 0, 0, 0, t.Location())
	}
	return t
}

// presets: the battle opens at 18:00, one minute late per match (the preparation closed).
var presets = []preset{
	{"match", tr.N("One match"), tr.N("A day to prepare, then 5 hours of battle from 18:00"), 1, 1, 24 * time.Hour,
		func(now time.Time) time.Time { return atHour(now, -1, 18) }},
	{"weekend", tr.N("A weekend"), tr.N("Two matches, Saturday and Sunday, battle from 18:00"), 1, 2, 18 * time.Hour,
		func(now time.Time) time.Time { return atHour(now, time.Saturday, 0) }},
	{"week", tr.N("A week"), tr.N("Two rounds of three matches from Monday, one battle each evening"), 2, 3, 18 * time.Hour,
		func(now time.Time) time.Time { return atHour(now, time.Monday, 0) }},
}

func hours(x time.Duration) string { return strconv.FormatFloat(x.Hours(), 'f', -1, 64) }

func formOf(p guildraid.SeasonPlan) seasonForm {
	return seasonForm{ID: itoa(p.ID), MapID: itoa(p.MapID), Rounds: itoa(p.Rounds), Matches: itoa(p.Matches),
		Start: gme.GameTime(p.Start).Format(inputTime), Prep: hours(p.Prep), Closed: strconv.FormatFloat(p.Closed.Minutes(), 'f', -1, 64),
		Battle: hours(p.Battle), Consolidation: hours(p.Consolidation), Rest: hours(p.Rest), Results: hours(p.Results), GhostOnly: p.GhostOnly}
}

func itoa(n int32) string { return strconv.Itoa(int(n)) }

// value returns a field of the form by its name.
func (f seasonForm) value(field string) string {
	switch field {
	case "id":
		return f.ID
	case "map":
		return f.MapID
	case "ghost":
		if f.GhostOnly {
			return "1"
		}
		return "0"
	case "start":
		return f.Start
	case "rounds":
		return f.Rounds
	case "match_count":
		return f.Matches
	case "preparation":
		return f.Prep
	case "close":
		return f.Closed
	case "battle":
		return f.Battle
	case "countdown":
		return f.Consolidation
	case "rest":
		return f.Rest
	}
	return f.Results
}

// link is the address of a step that keeps the fields.
func (f seasonForm) link(step string, fields ...string) string {
	q := url.Values{}
	for _, name := range fields {
		q.Set(name, f.value(name))
	}
	return path + "/season/" + step + "?" + q.Encode()
}

type hidden struct{ Name, Value string }

func (f seasonForm) hidden(fields ...string) (out []hidden) {
	for _, name := range fields {
		out = append(out, hidden{name, f.value(name)})
	}
	return out
}

// picture returns the address of a content file, "" when it is missing.
func (m *module) picture(rel string) string {
	if m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
		return ""
	}
	return "/content/" + rel
}

type mapCard struct {
	ID        int32
	Name, Src string
	Places    int
	On        bool
}

func (m *module) maps(sel string) (out []mapCard) {
	c := guildraid.CurrentContent()
	if c == nil {
		return nil
	}
	for i, mp := range c.Raid.Maps {
		card := mapCard{ID: mp.ID, Name: mp.Name, Places: len(mp.Points), Src: m.picture("raid/raid_map/grand_map" + itoa(mp.ID) + "_01.jpg"),
			On: itoa(mp.ID) == sel || (sel == "" && i == 0)}
		out = append(out, card)
	}
	return out
}

// lot is a prize with its picture.
type lot struct {
	Src, Icon string
	Text      i18n.Msg
}

type rankRow struct {
	Places i18n.Msg
	Lots   []lot
}

// rewards returns what each player receives, by rank of their guild.
func (m *module) rewards() (out []rankRow) {
	for _, r := range diag.GuildRewards() {
		row := rankRow{Places: tr.M("Guilds ranked %d to %d", r.From, r.To)}
		if r.From == r.To {
			row.Places = tr.M("Guild ranked %d", r.From)
			if r.From == 1 {
				row.Places = tr.N("First guild")
			}
		}
		add := func(n int64, rel, icon string, one, many i18n.Msg) {
			if n == 1 {
				many = one
			}
			if n > 0 {
				row.Lots = append(row.Lots, lot{m.picture(rel), icon, many})
			}
		}
		add(r.Zel, "common/zell_thum.png", "crown", tr.N("1 zel"), tr.M("%s zel", i18n.Num(r.Zel)))
		add(r.Karma, "common/karma_thum.png", "sparkles", tr.N("1 karma"), tr.M("%s karma", i18n.Num(r.Karma)))
		add(r.Gems, "common/gem_thum.png", "gem", tr.N("1 gem"), tr.M("%s gems", i18n.Num(r.Gems)))
		out = append(out, row)
	}
	return out
}

func steps(c *webadmin.Ctx, current int, f seasonForm) []web.Step {
	out := []web.Step{{Name: c.T("What##step")}, {Name: c.T("When##step")}, {Name: c.T("Check##step")}}
	for i := range out {
		out[i].Done, out[i].Current = i < current, i == current
	}
	if current > 0 {
		out[0].Href = f.link("new", "id", "map", "ghost")
	}
	if current > 1 {
		out[1].Href = f.link("when", planFields...)
	}
	return out
}

// note is something to know before scheduling.
type note struct {
	Kind, Icon string // Kind: err, warn or info
	Title      string
	Text       string
	Href, Link string
}

// notes writes the points of a review.
func notes(c *webadmin.Ctx, points []diag.Finding) (out []note) {
	for _, p := range points {
		x := p.Facts
		n := note{Kind: "warn", Icon: "triangle-alert"}
		switch p.Severity {
		case diag.Urgent:
			n.Kind, n.Icon = "err", "octagon-alert"
		case diag.Info:
			n.Kind, n.Icon = "info", "info"
		}
		switch p.Code {
		case "guildraid.map_unknown":
			n.Title, n.Text = c.T("Map missing from the data."), c.T("Choose another map.")
		case "guildraid.no_data":
			n.Title = c.T("The data of the raids is not loaded")
			n.Text = c.T("The season can be scheduled, but nobody can play it until server/guild_raid.json is read.")
			n.Href, n.Link = path, c.T("See the state of the data")
		case "guildraid.mode_off":
			n.Title = c.T("Guild raids are switched off on this server")
			n.Text = c.T("The season will be kept, but nobody can enter until whoever hosts the server turns the mode on (BF_GUILD_RAID).")
		case "guildraid.over":
			n.Title, n.Text = c.T("This season would already be over"), c.T("Choose a later start.")
		case "guildraid.started":
			n.Title = c.T("It would have started already")
			n.Text = c.T("The preparation began on %s: players lose a part of it.", c.Moment(int64(x.Since)))
		case "guildraid.night_battles":
			n.Title = tr.Plural(c.Lang, int(x.Count), "%d battle falls at night", "%d battles fall at night", x.Count)
			n.Text = c.T("Most of it runs between midnight and 08:00, server time. Players elsewhere may be awake.")
		case "guildraid.number_taken":
			n.Title, n.Text = c.T("This season already exists."), c.T("Give it another number.")
		case "guildraid.overlap":
			n.Title = c.T("Season %s runs at the same time", x.ID)
			n.Text = c.T("It lasts from %s to %s. While both are open, only the one that starts last is played.", c.Moment(int64(x.At)), c.Moment(int64(x.Until)))
			if x.Reason == "in_progress" && x.Count > 0 {
				n.Text += " " + tr.Plural(c.Lang, int(x.Count), "%d room is already open in it: its players would be cut off.", "%d rooms are already open in it: their players would be cut off.", x.Count)
			}
			n.Href, n.Link = path+"/season/"+x.ID, c.T("See season %s", x.ID)
		default:
			n.Title = p.Text
		}
		out = append(out, n)
	}
	return out
}

// readback says the season in one sentence.
func readback(c *webadmin.Ctx, s guildraid.Season) i18n.Msg {
	first, last := s.Rounds[0], s.Rounds[len(s.Rounds)-1]
	if len(s.Rounds) == 1 {
		return tr.M("<strong>Season %d</strong> opens on <strong>%s</strong>. Guilds prepare, then fight from <strong>%s</strong> to <strong>%s</strong>.",
			s.ID, c.Moment(first.PrepStart), c.Moment(first.BattleStart), c.Moment(first.BattleEnd))
	}
	return tr.M("<strong>Season %d</strong> opens on <strong>%s</strong> for <strong>%d matches</strong>. The first battle starts on <strong>%s</strong>, the last one ends on <strong>%s</strong>.",
		s.ID, c.Moment(first.PrepStart), len(s.Rounds), c.Moment(first.BattleStart), c.Moment(last.BattleEnd))
}

func opponent(ghost bool) i18n.Msg {
	if ghost {
		return tr.N("Every guild faces its own ghost.")
	}
	return tr.N("Guilds fight each other; a guild left alone faces its ghost.")
}

type matchLine struct {
	Name              string
	Prep, Battle, End int64
	Night             bool
}

func matchLines(r diag.SeasonReview) (out []matchLine) {
	for _, x := range r.Matches {
		out = append(out, matchLine{itoa(x.Round) + "-" + itoa(x.Match), int64(x.Preparation), int64(x.Battle), int64(x.BattleEnd), x.Night})
	}
	return out
}

// planView is a step of the journey.
type planView struct {
	seasonForm
	Steps   []web.Step
	Hidden  []hidden
	Maps    []mapCard
	Rewards []rankRow
	Presets []presetCard
	Custom  bool
	Zone    string

	Read, Versus i18n.Msg
	Battles      []matchLine // not Matches nor Results: these are fields of the form
	ResultsEnd   int64
	Notes        []note
	Checks       []web.Check
	Blocked      bool
	Back         string
	CSRFPath     string
}

type presetCard struct {
	Title, Text i18n.Msg
	Href        string
	On          bool
}

func (m *module) nextID(r *http.Request) (int32, error) {
	seasons, err := guildraid.LoadSeasons(r.Context(), m.cfg.DB)
	next := int32(1)
	for _, s := range seasons {
		next = max(next, s.ID+1)
	}
	return next, err
}

// newSeason is the first step: the map, the opponent, what guilds win.
func (m *module) newSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	next, err := m.nextID(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	q := r.URL.Query()
	f := seasonForm{ID: q.Get("id"), MapID: q.Get("map"), GhostOnly: q.Get("ghost") == "1"}
	if f.ID == "" {
		f.ID = itoa(next)
	}
	v := planView{seasonForm: f, Steps: steps(c, 0, f), Maps: m.maps(f.MapID), Rewards: m.rewards()}
	p := m.page(r, c, c.T("New season"), web.Crumb{Label: c.T("New season")})
	p.Lead = c.T("Which map, and against whom? Nothing is written before the last step.")
	webadmin.Guide(p, c.T("Pick a map and an opponent. The dates come next."), web.MoodNeutral)
	p.Data = v
	m.render(w, r, http.StatusOK, "new", p)
}

// preset fills the dates and the lengths of a ready-made season.
func (m *module) preset(f seasonForm, code string) seasonForm {
	i := max(slices.IndexFunc(presets, func(x preset) bool { return x.Code == code }), 0)
	x, d := presets[i], guildraid.DefaultSeasonPlan()
	d.Rounds, d.Matches, d.Prep = x.rounds, x.matches, x.prep
	d.Start = x.start(m.now().In(gme.LocalZone())).Unix()
	g := formOf(d)
	g.ID, g.MapID, g.GhostOnly = f.ID, f.MapID, f.GhostOnly
	return g
}

// sameLength reports whether the form still has the lengths of the preset x.
func sameLength(f seasonForm, x preset) bool {
	d := guildraid.DefaultSeasonPlan()
	d.Rounds, d.Matches, d.Prep = x.rounds, x.matches, x.prep
	g := formOf(d)
	return f.Rounds == g.Rounds && f.Matches == g.Matches && f.Prep == g.Prep && f.Closed == g.Closed && f.Battle == g.Battle &&
		f.Consolidation == g.Consolidation && f.Rest == g.Rest && f.Results == g.Results
}

// whenSeason is the second step: a length, a start, and the matches they make.
func (m *module) whenSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	q := r.URL.Query()
	var f seasonForm
	if q.Get("start") == "" {
		f = m.preset(seasonForm{ID: q.Get("id"), MapID: q.Get("map"), GhostOnly: q.Get("ghost") == "1"}, q.Get("preset"))
		if f.ID == "" || f.MapID == "" {
			http.Redirect(w, r, path+"/season/new", http.StatusSeeOther)
			return
		}
	} else {
		_, f = readPlan(q.Get, c)
	}
	m.renderWhen(w, r, c, http.StatusOK, f)
}

func (m *module) renderWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f seasonForm) {
	plan, again := readPlan(f.value, c)
	if len(f.Errors) == 0 {
		f.Errors = again.Errors
	}
	v := planView{Zone: gme.ZoneName(), Hidden: f.hidden("id", "map", "ghost"), Steps: steps(c, 1, f), Back: f.link("new", "id", "map", "ghost"), Custom: true}
	for _, x := range presets {
		card := presetCard{Title: x.Title, Text: x.Text, Href: f.link("when", "id", "map", "ghost") + "&preset=" + x.Code, On: sameLength(f, x)}
		v.Custom = v.Custom && !card.On
		v.Presets = append(v.Presets, card)
	}
	if len(again.Errors) == 0 {
		if s, err := guildraid.GenerateSeason(plan); err != nil {
			if len(f.Errors) == 0 {
				f.Errors = append(f.Errors, FieldError{"start", c.T("Season rejected: %s", c.Localize(err))})
			}
		} else if err := m.review(r, c, s, &v); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	v.seasonForm = f
	p := m.page(r, c, c.T("When does the season run?"), web.Crumb{Label: c.T("New season"), Href: path + "/season/new"}, web.Crumb{Label: c.T("When##step")})
	p.Lead = c.T("Start from a ready-made season, then adjust. The matches follow one another.")
	webadmin.Guide(p, c.T("Players need time to open a room and place their guardians: a day is comfortable."), web.MoodNeutral)
	p.Data = v
	m.render(w, r, status, "when", p)
}

// review fills what the season is and what it would run into.
func (m *module) review(r *http.Request, c *webadmin.Ctx, s guildraid.Season, v *planView) error {
	v.Read, v.Versus = readback(c, s), opponent(s.GhostOnly)
	rev, err := m.cfg.Diag.GuildSeasonReview(r.Context(), s, m.now())
	if err != nil {
		return err
	}
	v.Battles, v.ResultsEnd, v.Blocked, v.Notes = matchLines(rev), int64(rev.Results), rev.Blocked, notes(c, rev.Points)
	has := func(codes ...string) bool {
		return slices.ContainsFunc(rev.Points, func(p diag.Finding) bool { return slices.Contains(codes, p.Code) })
	}
	name := rev.Map.Name
	if name == "" {
		name = rev.Map.ID
	}
	v.Checks = []web.Check{
		{Label: c.T("The map is in the data: %s", name), OK: !has("guildraid.map_unknown", "guildraid.no_data")},
		{Label: c.T("The number %d is free", s.ID), OK: !has("guildraid.number_taken")},
		{Label: c.T("No other season at the same time"), OK: !has("guildraid.overlap")},
		{Label: c.T("It starts in the future"), OK: !has("guildraid.over", "guildraid.started")},
		{Label: c.T("Guild raids are switched on"), OK: !has("guildraid.mode_off")},
	}
	return nil
}

// checkSeason is the last step before the write.
func (m *module) checkSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	plan, f := readPlan(r.URL.Query().Get, c)
	s, err := guildraid.GenerateSeason(plan)
	if err != nil && len(f.Errors) == 0 {
		f.Errors = append(f.Errors, FieldError{"start", c.T("Season rejected: %s", c.Localize(err))})
	}
	if len(f.Errors) > 0 {
		m.renderWhen(w, r, c, http.StatusUnprocessableEntity, f)
		return
	}
	v := planView{seasonForm: f, Hidden: f.hidden(planFields...), Steps: steps(c, 2, f), Back: f.link("when", planFields...), Rewards: m.rewards()}
	if err := m.review(r, c, s, &v); err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Check the season"), web.Crumb{Label: c.T("New season"), Href: path + "/season/new"}, web.Crumb{Label: c.T("Check##step")})
	p.Lead = c.T("Read it as your players will live it.")
	switch {
	case v.Blocked:
		webadmin.Guide(p, c.T("The server would refuse this one. Go back a step to fix it."), web.MoodWorried)
	case len(v.Notes) > 0:
		webadmin.Guide(p, c.T("It can be scheduled, but have a look at what I noticed."), web.MoodWorried)
	default:
		webadmin.Guide(p, c.T("Everything is in order. You can schedule it."), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "check", p)
}

// scheduled is the page after the write: what is planned, and what to do next.
func (m *module) scheduled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	s, ok, err := m.find(r.Context(), r.PathValue("id"))
	if err != nil {
		m.fail(w, r, c, err)
		return
	} else if !ok || len(s.Rounds) == 0 {
		m.notFound(w, r, c)
		return
	}
	v := struct {
		ID           int32
		Read, Versus i18n.Msg
		News, Push   string // the announcement and the notification, filled in
		Enabled      bool
	}{s.ID, readback(c, s), opponent(s.GhostOnly), "", "", guildraid.Enabled()}
	first := s.Rounds[0]
	text := c.T("Guild raids, season %d: open a room from %s, the first battle starts on %s. Gather your guild!", s.ID, c.Moment(first.PrepStart), c.Moment(first.BattleStart))
	q := url.Values{"title": {c.T("Guild raids: season %d", s.ID)}, "text": {text}, "category": {"event"}}
	v.Push = "/notifications?" + q.Encode()
	q.Set("push", "1")
	q.Set("end", gme.GameTime(first.BattleStart).Format("2006-01-02T15:04"))
	v.News = "/news/announce?" + q.Encode()
	p := m.page(r, c, c.T("Season %d is scheduled", s.ID), web.Crumb{Label: c.T("Season %d", s.ID), Href: path + "/season/" + itoa(s.ID)}, web.Crumb{Label: c.T("And now?")})
	p.Lead = c.T("It opens by itself. Tell your players, so that nobody misses it.")
	webadmin.Guide(p, c.T("Well done! A guild raid lives by its guilds: announce it early."), web.MoodHappy)
	p.Data = v
	m.render(w, r, http.StatusOK, "scheduled", p)
}
