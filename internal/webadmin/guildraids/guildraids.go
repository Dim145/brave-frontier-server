// Package guildraids is the "Guild raids" module of the web admin (batch R10 of the guild
// raids, docs/guild-raids.md § 13): the state of the mode and of the data, the seasons
// (scheduled by the admin only, a decision of the maintainer), their opponent (other guilds, or
// the ghost), and reloading the data after a change through the overlay.
//
//	GET  /guild-raids                          state, data, seasons
//	GET  /guild-raids/season/new          a season, step by step: what (plan.go)
//	GET  /guild-raids/season/when         its length and its start
//	GET  /guild-raids/season/check        what it would run into
//	POST /guild-raids/season                   schedule a season
//	GET  /guild-raids/season/{id}              the matches of a season
//	GET  /guild-raids/season/{id}/scheduled    after the write: "And now?"
//	POST /guild-raids/season/{id}/opponent   ghost only, or other guilds
//	POST /guild-raids/season/{id}/delete    remove a season not yet played (sensitive mode)
//	POST /guild-raids/data/reload           reload server/guild_raid.json
package guildraids

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// DB: the database; nil: read-only, no season.
	DB  *db.DB
	Log *slog.Logger
	// Diag reviews a season before it is scheduled (diag.GuildSeasonReview); nil: a service on DB.
	Diag *diag.Service
	// HasContent reports whether content/<rel> exists; nil: no picture.
	HasContent func(string) bool
	// Now: the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg Config
	now func() time.Time
	mux *webadmin.Mux
}

const (
	path      = "/guild-raids"
	inputTime = "2006-01-02T15:04"
)

// Module is the "Guild raids" module, registered by cmd/bfserver/web_guildraids.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, now: cfg.Now}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Log == nil {
		m.cfg.Log = slog.Default()
	}
	if cfg.Diag == nil {
		m.cfg.Diag = diag.New(diag.Config{DB: cfg.DB, Log: m.cfg.Log})
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/guildraids/templates"); err != nil {
			panic("raids-guilde module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "guild-raids", Group: webadmin.GroupGame, Label: tr.N("Guild raids"), Icon: "swords",
		Path: path, Order: 60, Perm: adminauth.PermView, Batch: "R10",
		Summary: []i18n.Msg{tr.N("Seasons and opponents of the guild raids"), tr.N("Raid data (server/guild_raid.json)")},
		Mount:   m.mount, Domain: tr, Upcoming: m.upcoming,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 60, Guide: "challenges"}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermView, m.index)
	mux.Page(path+"/season/new", adminauth.PermContentWrite, m.newSeason)
	mux.Page(path+"/season/when", adminauth.PermContentWrite, m.whenSeason)
	mux.Page(path+"/season/check", adminauth.PermContentWrite, m.checkSeason)
	mux.Action(path+"/season", adminauth.PermContentWrite, m.createSeason)
	mux.Page(path+"/season/{id}/scheduled", adminauth.PermView, m.scheduled)
	mux.Page(path+"/season/{id}", adminauth.PermView, m.season)
	mux.Action(path+"/season/{id}/opponent", adminauth.PermContentWrite, m.setOpponent)
	mux.Sensitive(path+"/season/{id}/delete", adminauth.PermContentWrite, m.deleteSeason) // a deletion: sensitive mode
	mux.Action(path+"/data/reload", adminauth.PermContentWrite, m.reload)
}

func canWrite(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermContentWrite) }

var done = map[string]i18n.Msg{
	"scheduled": tr.N("Season scheduled."),
	"opponent":  tr.N("Season opponent saved."),
	"deleted":   tr.N("Season removed."),
	"reloaded":  tr.N("Data reloaded."),
}

func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Guild raids"), Href: path}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = path
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "guild-raids/"+name, p)
}

// messageView is a message page (not found, rejection, error).
type messageView struct {
	Icon, Title, Text, Href, Link string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	if v.Href == "" {
		v.Href, v.Link = path, c.T("Back to the guild raids")
	}
	p := m.page(r, c, v.Title, web.Crumb{Label: v.Title})
	p.Data = v
	m.render(w, r, status, "message", p)
}

func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	m.cfg.Log.Error("guild raids (admin): error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("The operation did not complete; the server log says more.")})
}

func (m *module) noDB(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.cfg.DB != nil {
		return false
	}
	m.message(w, r, c, http.StatusServiceUnavailable, messageView{Icon: "triangle-alert", Title: c.T("No database"),
		Text: c.T("Without a database, no season can be scheduled. The server log says why it did not open.")})
	return true
}

// audit logs an action; its summary is stored language-neutral (i18n.Encode) and shown in the
// language of the reader.
func (m *module) audit(r *http.Request, c *webadmin.Ctx, action, target string, summary i18n.Msg, before, after any) {
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: action, TargetKind: "guild_raids",
		TargetID: target, Summary: i18n.Encode(summary), Before: before, After: after})
}

// SeasonRow is a season in the list.
type SeasonRow struct {
	ID          int32
	Map, Src    string
	State       string // live, ending, scheduled or ended (web.StateLive…)
	Start, End  int64
	Battle      int64
	Matches     int
	GhostOnly   bool
	Rooms       int64
	Href, Phase string
}

// phaseNames are the phases of a season, as a player lives them.
var phaseNames = map[string]i18n.Msg{guildraid.PhasePrep: tr.N("guilds are preparing"), guildraid.PhasePrepClosed: tr.N("the preparation is closed, the battle is about to start"),
	guildraid.PhaseBattle: tr.N("the battle is on"), guildraid.PhaseBattleEnd: tr.N("the points are being counted"),
	guildraid.PhaseConsolidation: tr.N("rest until the next match"), guildraid.PhaseSeasonResult: tr.N("the results are on screen"),
	guildraid.PhaseSeasonEnd: tr.N("the season is closing")}

func (m *module) row(ctx context.Context, c *webadmin.Ctx, s guildraid.Season, now int64) (SeasonRow, error) {
	rooms, err := guildraid.SeasonRooms(ctx, m.cfg.DB, s.ID)
	row := SeasonRow{ID: s.ID, Map: itoa(s.MapID), Start: s.Start(), End: s.End, Matches: len(s.Rounds), GhostOnly: s.GhostOnly, Rooms: rooms,
		Href: path + "/season/" + itoa(s.ID), State: web.StateScheduled, Src: m.picture("raid/raid_map/grand_map" + itoa(s.MapID) + "_01.jpg")}
	if content := guildraid.CurrentContent(); content != nil {
		if mp, ok := content.MapOf(s.MapID); ok && mp.Name != "" {
			row.Map = mp.Name
		}
	}
	if len(s.Rounds) > 0 {
		row.Battle = s.Rounds[0].BattleStart
	}
	switch {
	case s.End <= now:
		row.State = web.StateEnded
	case s.Start() <= now:
		row.State = web.StateLive
		if s.End-now <= 86400 {
			row.State = web.StateEnding
		}
		if round, ok := s.RoundAt(now); ok {
			row.Phase = c.Text(phaseNames[round.Phase])
			if round.MatchID > 0 {
				row.Phase = c.T("match %d-%d: %s", round.RoundID, round.MatchID, row.Phase)
			}
		}
	}
	return row, err
}

type indexView struct {
	CanWrite, NoDB, Enabled bool
	Content                 string
	Loaded                  bool
	Summary                 string
	Now, Next               *SeasonRow
	Seasons                 []SeasonRow
	Problems                []note
	Rewards                 []rankRow
	Banner                  string
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v := indexView{CanWrite: canWrite(c) && m.cfg.DB != nil, NoDB: m.cfg.DB == nil, Enabled: guildraid.Enabled(), Loaded: guildraid.CurrentContent() != nil,
		Content: guildraid.ContentStatus(), Summary: c.Text(guildraid.Summary(guildraid.CurrentContent())), Rewards: m.rewards(),
		Banner: m.picture("raid/raid_map/grand_map801_01.jpg")}
	if m.cfg.DB != nil {
		ctx, now := r.Context(), m.now().Unix()
		seasons, err := guildraid.LoadSeasons(ctx, m.cfg.DB)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		for i := len(seasons) - 1; i >= 0; i-- {
			row, err := m.row(ctx, c, seasons[i], now)
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			v.Seasons = append(v.Seasons, row)
			switch row.State {
			case web.StateScheduled:
				v.Next = &row // the list goes back in time: the last one is the soonest
			case web.StateLive, web.StateEnding:
				if v.Now == nil {
					v.Now = &row
				}
			}
		}
		state, err := m.cfg.Diag.GuildRaids(ctx, m.now())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		for _, p := range state.Points {
			t := webadmin.FindingRow(c, p, now)
			n := note{Kind: "warn", Icon: "triangle-alert", Title: t.What, Text: t.Why}
			if p.Severity == diag.Urgent {
				n.Kind, n.Icon = "err", "octagon-alert"
			}
			v.Problems = append(v.Problems, n)
		}
	}
	p := m.page(r, c, c.T("Guild raids"))
	p.Lead = c.T("Guilds open rooms, place their guardians, then fight another guild for the points of the map. Nothing opens by itself: you schedule each season.")
	switch {
	case len(v.Problems) > 0:
		webadmin.Guide(p, c.T("Something keeps your guilds from playing: it is just below."), web.MoodWorried)
	case v.Now != nil:
		webadmin.Guide(p, c.T("Season %d is under way. Let us see how the guilds are doing.", v.Now.ID), web.MoodHappy)
	case v.Next != nil:
		webadmin.Guide(p, c.T("Season %d opens on %s. Have you told your players?", v.Next.ID, c.Moment(v.Next.Start)), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("No season is planned. Shall we give the guilds something to fight for?"), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "index", p)
}

// upcoming gives the dashboard the seasons that open or end soon.
func (m *module) upcoming(ctx context.Context, now time.Time) (out []webadmin.Upcoming) {
	if m.cfg.DB == nil {
		return nil
	}
	seasons, err := guildraid.LoadSeasons(ctx, m.cfg.DB)
	if err != nil {
		return nil
	}
	for _, s := range seasons {
		href := path + "/season/" + itoa(s.ID)
		if s.Start() > now.Unix() {
			out = append(out, webadmin.Upcoming{At: s.Start(), Icon: "swords", Href: href, Text: tr.M("Guild raids: season %d opens.", s.ID)})
		} else if s.End > now.Unix() {
			out = append(out, webadmin.Upcoming{At: s.End, Icon: "swords", Href: href, Text: tr.M("Guild raids: season %d ends.", s.ID)})
		}
	}
	return out
}

// FieldError is an error under a form field.
type FieldError struct{ Field, Msg string }

type seasonForm struct {
	ID, MapID, Rounds, Matches                         string
	Start                                              string
	Prep, Closed, Battle, Consolidation, Rest, Results string
	GhostOnly                                          bool
	Errors                                             []FieldError
}

func (f seasonForm) ErrFor(field string) string {
	for _, e := range f.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// readPlan reads the plan of a form or of an address (get returns a field), or the errors by field.
func readPlan(get func(string) string, c *webadmin.Ctx) (guildraid.SeasonPlan, seasonForm) {
	f := seasonForm{ID: get("id"), MapID: get("map"), Rounds: get("rounds"),
		Matches: get("match_count"), Start: get("start"), Prep: get("preparation"),
		Closed: get("close"), Battle: get("battle"), Consolidation: get("countdown"),
		Rest: get("rest"), Results: get("results"), GhostOnly: get("ghost") == "1"}
	var p guildraid.SeasonPlan
	integer := func(field, raw string, lo, hi int64) int32 {
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
		if err != nil || n < lo || n > hi {
			f.Errors = append(f.Errors, FieldError{field, c.T("An integer from %d to %d.", lo, hi)})
		}
		return int32(n)
	}
	duration := func(field, raw string, unit time.Duration, zero bool) time.Duration {
		x, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(raw, ",", ".")), 64)
		if err != nil || x < 0 || (x == 0 && !zero) || x > 24*60 {
			f.Errors = append(f.Errors, FieldError{field, c.T("A positive duration.")})
		}
		return time.Duration(x * float64(unit))
	}
	p.ID = integer("id", f.ID, 1, 1_000_000)
	p.MapID = integer("map", f.MapID, 1, 1_000_000)
	p.Rounds = integer("rounds", f.Rounds, 1, 20)
	p.Matches = integer("match_count", f.Matches, 1, 10)
	if t, err := time.ParseInLocation(inputTime, strings.TrimSpace(f.Start), gme.LocalZone()); err != nil {
		f.Errors = append(f.Errors, FieldError{"start", c.T("A date and a time.")})
	} else {
		p.Start = t.Unix()
	}
	p.Prep = duration("preparation", f.Prep, time.Hour, false)
	p.Closed = duration("close", f.Closed, time.Minute, true)
	p.Battle = duration("battle", f.Battle, time.Hour, false)
	p.Consolidation = duration("countdown", f.Consolidation, time.Hour, true)
	p.Rest = duration("rest", f.Rest, time.Hour, true)
	p.Results = duration("results", f.Results, time.Hour, false)
	p.GhostOnly = f.GhostOnly
	return p, f
}

func (m *module) createSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	plan, f := readPlan(r.PostFormValue, c)
	if content := guildraid.CurrentContent(); len(f.Errors) == 0 && content != nil {
		if _, ok := content.MapOf(plan.MapID); !ok {
			f.Errors = append(f.Errors, FieldError{"map", c.T("Map missing from the data.")})
		}
	}
	var s guildraid.Season
	if len(f.Errors) == 0 {
		var err error
		if s, err = guildraid.GenerateSeason(plan); err != nil {
			f.Errors = append(f.Errors, FieldError{"start", c.T("Season rejected: %s", c.Localize(err))})
		}
	}
	if len(f.Errors) == 0 {
		existing, err := guildraid.LoadSeasons(r.Context(), m.cfg.DB)
		if err != nil { // SaveSeason would replace a season of this number
			m.fail(w, r, c, err)
			return
		}
		for _, x := range existing {
			if x.ID == s.ID {
				f.Errors = append(f.Errors, FieldError{"id", c.T("This season already exists.")})
			}
		}
	}
	if len(f.Errors) == 0 {
		// What the check page blocks is refused here too: a request can skip that page.
		rev, err := m.cfg.Diag.GuildSeasonReview(r.Context(), s, m.now())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if rev.Blocked {
			f.Errors = append(f.Errors, FieldError{"start", c.T("The check refuses this season: open its check page to read why.")})
		}
	}
	if len(f.Errors) == 0 {
		err := guildraid.CreateSeason(r.Context(), m.cfg.DB, s)
		if errors.Is(err, guildraid.ErrSeasonExists) { // scheduled by someone else since the check above
			f.Errors = append(f.Errors, FieldError{"id", c.T("This season already exists.")})
		} else if err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	if len(f.Errors) > 0 {
		m.renderWhen(w, r, c, http.StatusUnprocessableEntity, f)
		return
	}
	m.audit(r, c, "guild_raids.season.create", strconv.Itoa(int(s.ID)),
		tr.M("season %d scheduled: %d match(es) from %s", s.ID, len(s.Rounds), i18n.DateTime(web.InZone(s.Rounds[0].PrepStart))),
		nil, map[string]any{"season": s.ID, "map": s.MapID, "rounds": len(s.Rounds), "start": s.Rounds[0].PrepStart, "end": s.End,
			"ghost": s.GhostOnly})
	http.Redirect(w, r, path+"/season/"+itoa(s.ID)+"/scheduled", http.StatusSeeOther)
}

type seasonView struct {
	CanWrite bool
	S        SeasonRow
	Matches  []matchLine
	Results  int64
	Rewards  []rankRow
	Versus   i18n.Msg
}

func (m *module) find(ctx context.Context, id string) (guildraid.Season, bool, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return guildraid.Season{}, false, nil
	}
	seasons, err := guildraid.LoadSeasons(ctx, m.cfg.DB)
	if err != nil {
		return guildraid.Season{}, false, err
	}
	for _, s := range seasons {
		if s.ID == int32(n) {
			return s, true, nil
		}
	}
	return guildraid.Season{}, false, nil
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Season not found"),
		Text: c.T("This season does not exist, or no longer does.")})
}

func (m *module) season(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	s, ok, err := m.find(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		m.fail(w, r, c, err)
		return
	case !ok:
		m.notFound(w, r, c)
		return
	}
	row, err := m.row(r.Context(), c, s, m.now().Unix())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := seasonView{CanWrite: canWrite(c), S: row, Results: s.ResultEnd, Rewards: m.rewards(), Versus: opponent(s.GhostOnly)}
	for _, t := range s.Rounds {
		v.Matches = append(v.Matches, matchLine{Name: itoa(t.Round) + "-" + itoa(t.Match), Prep: t.PrepStart, Battle: t.BattleStart, End: t.BattleEnd})
	}
	title := c.T("Season %d", s.ID)
	p := m.page(r, c, title, web.Crumb{Label: title})
	p.Lead = c.T("On the map \"%s\", from %s to %s.", row.Map, c.Moment(row.Start), c.Moment(row.End))
	switch row.State {
	case web.StateScheduled:
		webadmin.Guide(p, c.T("It opens on %s. You can still change the opponent, or remove it.", c.Moment(row.Start)), web.MoodNeutral)
	case web.StateEnded:
		webadmin.Guide(p, c.T("This one is over. Its battles stay on record."), web.MoodNeutral)
	default:
		webadmin.Guide(p, tr.Plural(c.Lang, int(row.Rooms), "%d room is open in this season.", "%d rooms are open in this season.", row.Rooms), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "season", p)
}

func (m *module) setOpponent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	s, ok, err := m.find(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		m.fail(w, r, c, err)
		return
	case !ok:
		m.notFound(w, r, c)
		return
	}
	ghost := r.PostFormValue("ghost") == "1"
	if _, err := guildraid.SetSeasonGhostOnly(r.Context(), m.cfg.DB, s.ID, ghost); err != nil {
		m.fail(w, r, c, err)
		return
	}
	summary := tr.M("season %d: other guilds, else the ghost", s.ID)
	if ghost {
		summary = tr.M("season %d: the ghost only", s.ID)
	}
	m.audit(r, c, "guild_raids.season.update", strconv.Itoa(int(s.ID)), summary,
		map[string]any{"ghost": s.GhostOnly}, map[string]any{"ghost": ghost})
	http.Redirect(w, r, path+"/season/"+strconv.Itoa(int(s.ID))+"?done=opponent", http.StatusSeeOther)
}

func (m *module) deleteSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	s, ok, err := m.find(r.Context(), r.PathValue("id"))
	switch {
	case err != nil:
		m.fail(w, r, c, err)
		return
	case !ok:
		m.notFound(w, r, c)
		return
	}
	if err := guildraid.DeleteSeason(r.Context(), m.cfg.DB, s.ID); errors.Is(err, guildraid.ErrSeasonPlayed) {
		m.message(w, r, c, http.StatusConflict, messageView{Icon: "circle-alert", Title: c.T("Season played"),
			Text: c.T("Rooms were opened during this season: their battles, scores and objectives refer to it. It stays."),
			Href: path + "/season/" + strconv.Itoa(int(s.ID)), Link: c.T("Back to the season")})
		return
	} else if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.audit(r, c, "guild_raids.season.delete", strconv.Itoa(int(s.ID)), tr.M("season %d removed", s.ID),
		map[string]any{"season": s.ID, "rounds": len(s.Rounds)}, nil)
	http.Redirect(w, r, path+"?done=deleted", http.StatusSeeOther)
}

func (m *module) reload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	before := guildraid.Summary(guildraid.CurrentContent()).String()
	if err := guildraid.ReloadContent(); err != nil {
		m.audit(r, c, "guild_raids.data.reload", guildraid.ContentPath, tr.M("data rejected: %s", err.Error()), before, nil)
		m.message(w, r, c, http.StatusUnprocessableEntity, messageView{Icon: "circle-alert", Title: c.T("Data rejected"),
			Text: c.T("server/guild_raid.json is not valid (%s); the previous data stays in service.", c.Localize(err))})
		return
	}
	afterMsg := guildraid.Summary(guildraid.CurrentContent())
	after := afterMsg.String()
	m.audit(r, c, "guild_raids.data.reload", guildraid.ContentPath, tr.M("data reloaded: %s", afterMsg), before, after)
	http.Redirect(w, r, path+"?done=reloaded", http.StatusSeeOther)
}
