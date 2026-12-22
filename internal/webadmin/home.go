package webadmin

// The home page (docs/web.md "Dashboard"): what waits for an action (todo.go) next to what the
// players see now, the tasks one comes to do, the four weeks to come, the drafts to resume, and
// the state of the server in a line. What the figures of Config.Dashboard do not say comes from
// Config.Home. Every block holds with nothing in it.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// Home is what Config.Home returns. The pictures are addresses of the admin (/content/…) of files
// that exist, "" otherwise.
type Home struct {
	// Weeks are the coming game weeks, the current one first.
	Weeks []HomeWeek
	// Theme is the seasonal theme served now; nil: the original look, or the themes are off
	// (ThemesOff).
	Theme     *HomeItem
	ThemesOff bool
	// Vortex holds the banners of the dungeons of the day, by dungeon.
	Vortex map[int32]string
	// Drafts are the contents begun and not published, the most recently changed first.
	Drafts []HomeItem
	// Art returns the address of a game picture, "" without its file; nil: no picture.
	Art func(rel string) string
	// GatePicture returns the best picture there is of a gate that has no tile of its own (diag
	// GatePictures); "": none, or nil.
	GatePicture func(id int32) string
	// BackupsOn, LastBackup: the off-machine backups, the end of the last good one (0: none).
	BackupsOn  bool
	LastBackup int64
	// MissingFiles is the number of game files the phones asked for in vain; -1: unknown.
	MissingFiles int
}

// HomeWeek is a week of the timeline.
type HomeWeek struct {
	Starts, Ends int64
	Gates        []catalog.GateRef // Art: checked, as in Dashboard.Week
	Event        *catalog.EventRef
	Gifts        []HomeItem
	Themes       []HomeItem
	Changes      []HomeItem
}

// HomeItem is something with a name and a page.
type HomeItem struct {
	Name string
	Kind i18n.Msg // what it is ("Unit"), for a draft
	Href string
	Art  string // picture; "": Icon
	Icon string
	// From and To: when it starts and ends, or the time of something that has no length (To 0). A
	// draft: From is its last change. 0: unknown.
	From, To int64
}

// homeView is the page above the "Server details".
type homeView struct {
	Lead, Advice, Mood string
	// Todos are the rows shown, More those folded below; Known: the checks have answered.
	Todos, More []web.Todo
	Known       bool
	// Checked and Unchecked are the names of the checks that ran and that could not.
	Checked, Unchecked string
	Scene              sceneView
	Tasks              []taskView
	Timeline           *web.Timeline
	Drafts             []draftView
	Status             statusView
}

// sceneView is "Now in the game".
type sceneView struct {
	Known  bool // the catalog has answered
	Gates  []sceneItem
	Others string // names of the featured gates past the first two
	Lines  []sceneItem
	// Next switch: the featured gates and the event change by themselves at NextAt; Days are the
	// days of the week, the current one marked.
	NextAt   int64
	NextText string
	Days     []sceneDay
}

type sceneItem struct{ Name, Note, Href, Art, Icon, Missing string }

type sceneDay struct {
	Name string
	Past bool
	Now  bool
}

type taskView struct{ Title, Text, Href, Src, Icon string }

type draftView struct{ Name, Note, Href, Art, Icon string }

type statusView struct {
	OK    bool
	Parts []string
}

// homeTodoMax is the number of rows of "To do" shown before the fold.
const homeTodoMax = 5

func (s *Server) home(ctx context.Context, c *Ctx, now time.Time, d Dashboard) homeView {
	var h Home
	h.MissingFiles = -1
	if s.cfg.Home != nil {
		hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		h = s.cfg.Home(hctx, now)
		cancel()
	}
	art := func(rel string) string {
		if h.Art == nil {
			return ""
		}
		return h.Art(rel)
	}
	q, known := s.todo.of(c).wait(ctx, todoWait)
	q.Items = nameGates(q.Items, d.Week, h.Weeks)
	noTile := missingTiles(q)
	v := homeView{Tasks: s.homeTasks(c, art), Scene: homeScene(c, now, d.Week, h, noTile), Drafts: homeDrafts(c, h.Drafts),
		Status: s.homeStatus(c, d, h)}
	v.Known = known || s.cfg.Todo == nil
	rows := s.homeTodos(ctx, c, now, q, d)
	waiting, urgent := 0, 0
	for _, r := range rows {
		switch r.Severity {
		case web.SeverityUrgent:
			urgent++
			waiting++
		case web.SeveritySoon:
			waiting++
		}
	}
	if s.cfg.Todo != nil && known {
		v.Checked, v.Unchecked = checkNames(c, q)
	}
	v.Todos = rows
	if shown := max(homeTodoMax, urgent); len(rows) > shown {
		v.Todos, v.More = rows[:shown], rows[shown:]
	}
	v.Lead = c.homeLead(now, v.Known, waiting, urgent, v.Unchecked != "")
	v.Advice, v.Mood = c.homeAdvice(v.Known, v.Unchecked != "", rows)
	v.Timeline = homeTimeline(c, h, q)
	return v
}

// nameGates returns the findings with, for the featured gates, the title of the catalog: the one
// the rest of the page shows, where the game may hold another name.
func nameGates(items []diag.Finding, w *catalog.Week, weeks []HomeWeek) []diag.Finding {
	titles := map[string]string{}
	add := func(list []catalog.GateRef) {
		for _, g := range list {
			titles[strconv.Itoa(int(g.ID))] = g.Title
		}
	}
	if w != nil {
		add(w.Featured)
		add(w.Next)
	}
	for _, w := range weeks {
		add(w.Gates)
	}
	out := append([]diag.Finding(nil), items...) // the queue is shared between the requests
	for i, f := range out {
		if t := titles[f.Facts.ID]; t != "" && strings.HasPrefix(f.Code, "gate.") {
			out[i].Facts.Name = t
		}
	}
	return out
}

// missingTiles returns the gates whose tile has no image, by number.
func missingTiles(q diag.Todo) map[string]bool {
	out := map[string]bool{}
	for _, f := range q.Items {
		if f.Code == "gate.no_tile_image" {
			out[f.Facts.ID] = true
		}
	}
	return out
}

var longDays = [7]i18n.Msg{tr.N("Sunday##long"), tr.N("Monday##long"), tr.N("Tuesday##long"), tr.N("Wednesday##long"),
	tr.N("Thursday##long"), tr.N("Friday##long"), tr.N("Saturday##long")}

// homeLead says the server's date and what waits.
func (c *Ctx) homeLead(now time.Time, known bool, waiting, urgent int, unchecked bool) string {
	t := gme.GameTime(now.Unix())
	out := c.Text(longDays[t.Weekday()]) + " " + web.DateOnly(c.lang(), now.Unix()) + ", " + web.ZoneText(now.Unix(), "15:04") + ". "
	switch {
	case !known:
		return out + c.T("The checks are still running: reload the page in a moment.")
	case waiting == 0 && unchecked:
		return out + c.T("Nothing found that waits for you, but some checks could not run.")
	case waiting == 0:
		return out + c.T("Nothing waits for you.")
	case urgent == 0:
		return out + tr.Plural(c.lang(), waiting, "%d thing waits for you, nothing urgent.", "%d things wait for you, nothing urgent.", waiting)
	case waiting == urgent && urgent > 1:
		return out + c.T("%d things wait for you, all of them urgent.", waiting)
	case waiting == 1:
		return out + c.T("One thing waits for you, and it is urgent.")
	}
	return out + tr.Plural(c.lang(), urgent, "%d things wait for you, %d of them urgent.##one urgent", "%d things wait for you, %d of them urgent.", waiting, urgent)
}

// homeAdvice is the line of the guide: the first thing to do.
func (c *Ctx) homeAdvice(known, unchecked bool, rows []web.Todo) (line, mood string) {
	switch {
	case !known, len(rows) == 0 && unchecked:
		return c.Text(guides["home"].line), web.MoodNeutral
	case len(rows) == 0 || rows[0].Severity == web.SeverityInfo:
		return c.T("Everything is in order. A good time to prepare the next weeks!"), web.MoodHappy
	case rows[0].Severity == web.SeverityUrgent:
		if rows[0].When != "" {
			return c.T("Start here: %s (%s).", rows[0].What, rows[0].When), web.MoodWorried
		}
		return c.T("Start here: %s.", rows[0].What), web.MoodWorried
	}
	return c.T("Nothing is broken. When you have a moment: %s.", rows[0].What), web.MoodNeutral
}

// homeTodos returns the rows of "To do", the most pressing first: the queue, then what only the
// admin itself knows (two-factor, settings).
func (s *Server) homeTodos(ctx context.Context, c *Ctx, now time.Time, q diag.Todo, d Dashboard) []web.Todo {
	entries := s.tasks()
	by := map[string][]web.Todo{}
	add := func(r web.Todo) {
		if r.Href != "" && !canOpen(c, entries, r.Href) {
			r.Href, r.Action = "", ""
		}
		by[r.Severity] = append(by[r.Severity], r)
	}
	for _, f := range q.Items {
		r, _ := todoRow(c, f, now.Unix())
		if r.Href == "/restart" && !c.Account.Can(adminauth.PermRestart) {
			r.Href, r.Action = "", ""
			r.Why = c.T("An owner must restart the server for the change to reach the game.")
		}
		add(r)
	}
	// Owner without two-factor authentication on an exposed admin (plan § 3.9):
	// BF_WEB_ADMIN_ORIGIN, BF_WEB_ADMIN_ALLOW_HTTP, or a request coming from somewhere other
	// than the loopback.
	if (s.origin != nil || s.cfg.AllowHTTP || !c.Loopback) && c.Account.Can(adminauth.PermAccounts) {
		if accs, err := adminauth.Accounts(ctx, s.auth.DB()); err == nil {
			var without []string
			mine := false
			for _, a := range accs {
				if a.Role == adminauth.RoleOwner && !a.Disabled && !a.HasTOTP() {
					without = append(without, a.Login)
					mine = mine || a.ID == c.Account.ID
				}
			}
			if len(without) > 0 {
				r := web.Todo{Severity: web.SeveritySoon, Icon: "shield-alert", Href: "/accounts", Action: c.T("Review the accounts"),
					What: c.T("Owner(s) without two-factor authentication: %s", strings.Join(without, ", ")),
					Why:  c.T("This admin can be reached from outside the server: a stolen password would be enough.")}
				if mine {
					r.Href, r.Action = "/two-factor", c.T("Turn it on")
				}
				add(r)
			}
		}
	}
	for _, w := range d.Warnings {
		add(web.Todo{Severity: web.SeveritySoon, Icon: "settings", What: c.T("A setting of the server needs a look"), Why: c.Text(w),
			Href: "/system", Action: c.T("See the configuration")})
	}
	return append(append(by[web.SeverityUrgent], by[web.SeveritySoon]...), by[web.SeverityInfo]...)
}

// gateArt returns the picture of a featured gate, for the operator to know it by: its tile, or the
// best one there is. missing: the players see no picture on its tile (noTile, by the checks).
func (h Home) gateArt(g catalog.GateRef, noTile map[string]bool) (src string, missing bool) {
	missing = noTile[strconv.Itoa(int(g.ID))]
	if g.Art != "" && !missing {
		return "/content/" + g.Art, false
	}
	if h.GatePicture != nil {
		src = h.GatePicture(g.ID)
	}
	return src, missing
}

// homeScene is what the players see now.
func homeScene(c *Ctx, now time.Time, w *catalog.Week, h Home, noTile map[string]bool) sceneView {
	var v sceneView
	if w != nil {
		v.Known = true
		end := c.lastMoment(w.Ends)
		var others []string
		for i, g := range w.Featured {
			title := g.Title
			if title == "" {
				title = "#" + strconv.Itoa(int(g.ID))
			}
			if i >= 2 {
				others = append(others, title)
				continue
			}
			it := sceneItem{Name: title, Note: c.T("Featured gate, %s", end), Href: "/gates/" + strconv.Itoa(int(g.ID)), Icon: "sparkles"}
			missing := false
			if it.Art, missing = h.gateArt(g, noTile); missing {
				it.Missing = c.T("tile image missing")
			}
			v.Gates = append(v.Gates, it)
		}
		v.Others = strings.Join(others, ", ")

		if ds := w.Vortex.Dungeons; len(ds) > 0 {
			var more []string
			for _, d := range ds[1:] {
				more = append(more, d.Name)
			}
			it := sceneItem{Name: ds[0].Name, Note: c.T("Vortex of the day, %s", c.lastMoment(w.Vortex.Next)), Href: "/missions/vortex",
				Art: h.Vortex[ds[0].ID], Icon: "swords"}
			if len(more) > 0 {
				it.Name += ", " + strings.Join(more, ", ")
			}
			v.Lines = append(v.Lines, it)
		} else {
			v.Lines = append(v.Lines, sceneItem{Name: c.T("No dungeon of the day"), Note: c.T("Vortex of the day, %s", c.lastMoment(w.Vortex.Next)),
				Href: "/missions/vortex", Icon: "swords"})
		}
		if e := w.Event; e != nil {
			it := sceneItem{Name: e.Name, Note: c.T("Event, token %s", e.TokenName), Href: "/events", Icon: "party-popper"}
			if h.Art != nil {
				it.Art = h.Art(tokenArt(e.Token))
			}
			v.Lines = append(v.Lines, it)
		} else {
			v.Lines = append(v.Lines, sceneItem{Name: c.T("No event this week"), Note: c.T("No mission pays an event token."), Href: "/events", Icon: "party-popper"})
		}
	}
	switch {
	case h.Theme != nil:
		it := sceneItem{Name: h.Theme.Name, Note: c.T("Theme of the game"), Href: h.Theme.Href, Art: h.Theme.Art, Icon: "palette"}
		if h.Theme.To != 0 {
			it.Note = c.T("Theme of the game, %s", c.lastMoment(h.Theme.To))
		}
		v.Lines = append(v.Lines, it)
	case !h.ThemesOff && len(h.Weeks) > 0:
		v.Lines = append(v.Lines, sceneItem{Name: c.T("Original look"), Note: c.T("No theme is served."), Href: "/themes", Icon: "palette"})
	}
	if w != nil && w.Ends > 0 {
		v.NextAt, v.NextText = w.Ends, c.moment(w.Ends)
		today := gme.GameTime(now.Unix()).Weekday()
		for i := range 7 {
			wd := time.Weekday((i + 1) % 7)
			v.Days = append(v.Days, sceneDay{Name: c.Text(shortDays[wd]), Now: wd == today, Past: i < (int(today)+6)%7})
		}
	}
	return v
}

// tokenArt is the picture of an event token in the game content.
func tokenArt(id int32) string {
	n := strconv.Itoa(int(id))
	return "mytown_top/event_token_" + strings.Repeat("0", max(0, 4-len(n))) + n + "_item_icon.png"
}

// homeTasks returns the cards the account may use.
func (s *Server) homeTasks(c *Ctx, art func(string) string) []taskView {
	var out []taskView
	for _, t := range []struct {
		title, text, href, src, icon string
		perm                         adminauth.Permission
	}{
		{c.T("Give a gift"), c.T("To one player, a group or everyone"), "/gifts/new", "common/gift_thum.png", "gift", adminauth.PermContentWrite},
		{c.T("Help a player"), c.T("Find an account and see what went wrong"), "/players", "common/unit_thum.png", "users", adminauth.PermView},
		{c.T("Open or close something"), c.T("A dungeon, a gate, a mission"), "/missions/open", "dungeon_key/metal_king_key.png", "lock-open", adminauth.PermContentWrite},
		{c.T("Prepare a gate"), c.T("Featured units, rates, image, week"), "/gates", "shop_buy_coin/ticket_thum.png", "sparkles", adminauth.PermContentWrite},
		{c.T("Schedule an event"), c.T("Its missions, its token, its Bazaar"), "/events", "home/home_exchange_bazaar_icon1.png", "party-popper", adminauth.PermContentWrite},
		{c.T("Announce something"), c.T("News the players read in the game"), "/news/announce", "home/home_new_btn_info1.png", "megaphone", adminauth.PermContentWrite},
		{c.T("Create a unit or an item"), c.T("Step by step, in the workshop"), "/workshop", "common/material_thum.png", "pencil", adminauth.PermContentWrite},
		{c.T("Change the theme"), c.T("Christmas, New Year, summer…"), "/themes", "", "palette", adminauth.PermContentWrite},
	} {
		if !c.Account.Can(t.perm) {
			continue
		}
		v := taskView{Title: t.title, Text: t.text, Href: t.href, Icon: t.icon}
		if t.src != "" {
			v.Src = art(t.src)
		}
		out = append(out, v)
	}
	return out
}

// homeTimeline puts the weeks side by side; nil without a week. A hole is shown as one only when
// the diagnostics report it.
func homeTimeline(c *Ctx, h Home, q diag.Todo) *web.Timeline {
	weeks := h.Weeks
	if len(weeks) == 0 {
		return nil
	}
	noGate, noEvent, noTile := false, false, missingTiles(q)
	for _, f := range q.Items {
		switch f.Code {
		case "gates.no_featured":
			noGate = true
		case "events.none_planned":
			noEvent = true
		}
	}
	t := &web.Timeline{Caption: c.T("What is planned over four weeks")}
	gates, events := web.TimelineRow{Label: c.T("Gates")}, web.TimelineRow{Label: c.T("Event")}
	gifts, themes, changes := web.TimelineRow{Label: c.T("Gifts##row")}, web.TimelineRow{Label: c.T("Theme##row")}, web.TimelineRow{Label: c.T("Changes##row")}
	for i, w := range weeks {
		col := web.TimelineWeek{Label: c.day(w.Starts), Now: i == 0}
		switch i {
		case 0:
			col.Note = c.T("this week")
		case 1:
			col.Note = c.T("next week")
		default:
			col.Note = c.T("in %d weeks", i)
		}
		t.Weeks = append(t.Weeks, col)

		var cell []web.TimelineItem
		for _, g := range w.Gates {
			id := strconv.Itoa(int(g.ID))
			it := web.TimelineItem{Text: g.Title, Href: "/gates/" + id}
			if it.Text == "" {
				it.Text = "#" + id
			}
			if it.Src, it.Gap = h.gateArt(g, noTile); it.Gap {
				it.Note = c.T("tile image missing")
			}
			cell = append(cell, it)
		}
		if len(cell) == 0 && noGate {
			cell = []web.TimelineItem{{Text: c.T("No featured gate"), Href: "/rotation", Gap: true}}
		}
		gates.Cells = append(gates.Cells, cell)

		switch {
		case w.Event != nil:
			events.Cells = append(events.Cells, []web.TimelineItem{{Text: w.Event.Name, Note: w.Event.TokenName, Href: "/events"}})
		case noEvent:
			events.Cells = append(events.Cells, []web.TimelineItem{{Text: c.T("No event"), Href: "/events", Gap: true}})
		default:
			events.Cells = append(events.Cells, nil)
		}
		gifts.Cells = append(gifts.Cells, homeCell(c, w.Gifts, w, false))
		themes.Cells = append(themes.Cells, homeCell(c, w.Themes, w, true))
		changes.Cells = append(changes.Cells, homeCell(c, w.Changes, w, false))
	}
	t.Rows = []web.TimelineRow{gates, events, gifts}
	if !h.ThemesOff {
		t.Rows = append(t.Rows, themes)
	}
	t.Rows = append(t.Rows, changes)
	return t
}

// homeCell writes things in a week: their time, or, for what lasts, the end that falls in it.
func homeCell(c *Ctx, items []HomeItem, w HomeWeek, lasts bool) []web.TimelineItem {
	var out []web.TimelineItem
	for _, it := range items {
		line := web.TimelineItem{Text: it.Name, Href: it.Href}
		switch {
		case !lasts:
			line.Note = c.moment(it.From)
		case it.From > w.Starts && it.To != 0 && it.To <= w.Ends:
			line.Note = c.T("from %s, %s", c.day(it.From), c.lastMoment(it.To))
		case it.From > w.Starts:
			line.Note = c.T("from %s", c.day(it.From))
		case it.To != 0 && it.To <= w.Ends:
			line.Note = c.lastMoment(it.To)
		}
		out = append(out, line)
	}
	return out
}

// homeDraftsMax is the number of drafts offered in "Resume".
const homeDraftsMax = 6

func homeDrafts(c *Ctx, items []HomeItem) []draftView {
	var out []draftView
	for _, it := range items[:min(len(items), homeDraftsMax)] {
		v := draftView{Name: it.Name, Note: c.Text(it.Kind), Href: it.Href, Art: it.Art, Icon: it.Icon}
		if it.From != 0 {
			v.Note = c.T("%s, changed %s", v.Note, c.moment(it.From))
		}
		out = append(out, v)
	}
	return out
}

// homeStatus is the state of the server in a line.
func (s *Server) homeStatus(c *Ctx, d Dashboard, h Home) statusView {
	v := statusView{OK: true}
	add := func(t string) { v.Parts = append(v.Parts, t) }
	if !s.cfg.StartedAt.IsZero() {
		add(c.T("Started %s", web.Ago(c.lang(), s.cfg.StartedAt.Unix())))
	}
	if d.GameSessions == 0 {
		add(c.T("Nobody in the game"))
	} else {
		add(tr.Plural(c.lang(), d.GameSessions, "%d player in the game", "%d players in the game", d.GameSessions))
	}
	if d.Players < 0 {
		v.OK = false
		add(c.T("The database does not answer"))
	} else {
		add(c.T("The database answers"))
	}
	if h.MissingFiles > 0 {
		add(tr.Plural(c.lang(), h.MissingFiles, "%d game file is missing", "%d game files are missing", h.MissingFiles))
	} else if h.MissingFiles == 0 {
		add(c.T("No game file missing"))
	}
	switch {
	case s.cfg.Home == nil:
	case !h.BackupsOn:
		add(c.T("Backups are off"))
	case h.LastBackup == 0:
		v.OK = false
		add(c.T("No backup yet"))
	default:
		add(c.T("Last backup: %s", c.moment(h.LastBackup)))
	}
	return v
}
