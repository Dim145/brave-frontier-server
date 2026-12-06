// Package guildraids is the "Guild raids" module of the web admin (batch R10 of the guild
// raids, docs/guild-raids.md § 13): the state of the mode and of the data, the seasons
// (scheduled by the admin only, a decision of the maintainer), their opponent (other guilds, or
// the ghost), and reloading the data after a change through the overlay.
//
//	GET  /guild-raids                          state, data, seasons
//	GET  /guild-raids/season/new          form for a season (generator)
//	POST /guild-raids/season                   schedule a season
//	GET  /guild-raids/season/{id}              the matches of a season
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
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/guildraids/templates"); err != nil {
			panic("raids-guilde module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "guild-raids", Group: webadmin.GroupGame, Label: tr.N("Guild raids"), Icon: "swords",
		Path: path, Order: 60, Perm: adminauth.PermView, Batch: "R10",
		Summary: []i18n.Msg{tr.N("Seasons and opponents of the guild raids"), tr.N("Raid data (server/guild_raid.json)")},
		Mount:   m.mount, Domain: tr}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermView, m.index)
	mux.Page(path+"/season/new", adminauth.PermContentWrite, m.newSeason)
	mux.Action(path+"/season", adminauth.PermContentWrite, m.createSeason)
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
		Text: c.T("Without a database, no season can be scheduled.")})
	return true
}

// audit logs an action; its summary is stored language-neutral (i18n.Encode) and shown in the
// language of the reader.
func (m *module) audit(r *http.Request, c *webadmin.Ctx, action, target string, summary i18n.Msg, before, after any) {
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: action, TargetKind: "guild_raids",
		TargetID: target, Summary: i18n.Encode(summary), Before: before, After: after})
}

// when is a date and time in the language of the request; a dash for none.
func when(lang string, t int64) string { return web.PlainDateTime(lang, t) }

// SeasonRow is a season in the list.
type SeasonRow struct {
	ID, MapID          int32
	Start, Battle, End string
	Matches            int
	GhostOnly, Current bool
	Rooms              int64
	Href               string
}

type indexView struct {
	CanWrite, NoDB, Enabled bool
	Content                 string
	Summary                 string
	Phase                   string
	Seasons                 []SeasonRow
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v := indexView{CanWrite: canWrite(c) && m.cfg.DB != nil, NoDB: m.cfg.DB == nil, Enabled: guildraid.Enabled(),
		Content: guildraid.ContentStatus(), Summary: c.Text(guildraid.Summary(guildraid.CurrentContent()))}
	if m.cfg.DB != nil {
		ctx := r.Context()
		seasons, err := guildraid.LoadSeasons(ctx, m.cfg.DB)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		round, current, _, open, _ := guildraid.CurrentRound(ctx, m.cfg.DB, m.now().Unix())
		if open {
			v.Phase = c.T("season %d, round %d-%d: %s", round.SeasonID, round.RoundID, round.MatchID, round.Phase)
		}
		for i := len(seasons) - 1; i >= 0; i-- {
			s := seasons[i]
			rooms, err := guildraid.SeasonRooms(ctx, m.cfg.DB, s.ID)
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			row := SeasonRow{ID: s.ID, MapID: s.MapID, End: when(c.Lang, s.End), Matches: len(s.Rounds), GhostOnly: s.GhostOnly,
				Current: open && current.ID == s.ID, Rooms: rooms, Href: path + "/season/" + strconv.Itoa(int(s.ID))}
			if len(s.Rounds) > 0 {
				row.Start, row.Battle = when(c.Lang, s.Rounds[0].PrepStart), when(c.Lang, s.Rounds[0].BattleStart)
			}
			v.Seasons = append(v.Seasons, row)
		}
	}
	p := m.page(r, c, c.T("Guild raids"))
	p.Data = v
	m.render(w, r, http.StatusOK, "index", p)
}

// FieldError is an error under a form field.
type FieldError struct{ Field, Msg string }

type seasonForm struct {
	ID, MapID, Rounds, Matches                         string
	Start                                              string
	Prep, Closed, Battle, Consolidation, Rest, Results string
	GhostOnly                                          bool
	Maps                                               []int32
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

func (m *module) newSeason(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	seasons, err := guildraid.LoadSeasons(r.Context(), m.cfg.DB)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	next := int32(1)
	for _, s := range seasons {
		next = max(next, s.ID+1)
	}
	d := guildraid.DefaultSeasonPlan()
	hours := func(x time.Duration) string { return strconv.FormatFloat(x.Hours(), 'f', -1, 64) }
	start := m.now().In(gme.LocalZone()).Add(time.Hour).Truncate(time.Hour)
	f := seasonForm{ID: strconv.Itoa(int(next)), MapID: strconv.Itoa(int(d.MapID)), Rounds: "1", Matches: "1",
		Start: start.Format(inputTime), Prep: hours(d.Prep), Closed: strconv.Itoa(int(d.Closed.Minutes())), Battle: hours(d.Battle),
		Consolidation: hours(d.Consolidation), Rest: hours(d.Rest), Results: hours(d.Results)}
	m.renderForm(w, r, c, http.StatusOK, f)
}

func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f seasonForm) {
	if content := guildraid.CurrentContent(); content != nil {
		for _, mp := range content.Raid.Maps {
			f.Maps = append(f.Maps, mp.ID)
		}
	}
	p := m.page(r, c, c.T("New season"), web.Crumb{Label: c.T("New season")})
	p.Data = f
	m.render(w, r, status, "new", p)
}

// readPlan reads the form's plan, or the errors by field.
func readPlan(r *http.Request, c *webadmin.Ctx) (guildraid.SeasonPlan, seasonForm) {
	f := seasonForm{ID: r.PostFormValue("id"), MapID: r.PostFormValue("map"), Rounds: r.PostFormValue("rounds"),
		Matches: r.PostFormValue("match_count"), Start: r.PostFormValue("start"), Prep: r.PostFormValue("preparation"),
		Closed: r.PostFormValue("close"), Battle: r.PostFormValue("battle"), Consolidation: r.PostFormValue("countdown"),
		Rest: r.PostFormValue("rest"), Results: r.PostFormValue("results"), GhostOnly: r.PostFormValue("ghost") == "1"}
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
	plan, f := readPlan(r, c)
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
		if existing, err := guildraid.LoadSeasons(r.Context(), m.cfg.DB); err == nil {
			for _, x := range existing {
				if x.ID == s.ID {
					f.Errors = append(f.Errors, FieldError{"id", c.T("This season already exists.")})
				}
			}
		}
	}
	if len(f.Errors) > 0 {
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, f)
		return
	}
	if err := guildraid.SaveSeason(r.Context(), m.cfg.DB, s); err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.audit(r, c, "guild_raids.season.create", strconv.Itoa(int(s.ID)),
		tr.M("season %d scheduled: %d match(es) from %s", s.ID, len(s.Rounds), i18n.DateTime(web.InZone(s.Rounds[0].PrepStart))),
		nil, map[string]any{"season": s.ID, "map": s.MapID, "rounds": len(s.Rounds), "start": s.Rounds[0].PrepStart, "end": s.End,
			"ghost": s.GhostOnly})
	http.Redirect(w, r, path+"?done=scheduled", http.StatusSeeOther)
}

// MatchRow is a match of a season.
type MatchRow struct {
	Round, Match                                    int32
	PrepStart, PrepEnd, BattleStart, BattleEnd, End string
}

type seasonView struct {
	CanWrite bool
	S        SeasonRow
	Matches  []MatchRow
	Result   string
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
	rooms, err := guildraid.SeasonRooms(r.Context(), m.cfg.DB, s.ID)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := seasonView{CanWrite: canWrite(c), S: SeasonRow{ID: s.ID, MapID: s.MapID, End: when(c.Lang, s.End), Matches: len(s.Rounds),
		GhostOnly: s.GhostOnly, Rooms: rooms, Href: path + "/season/" + strconv.Itoa(int(s.ID))}, Result: when(c.Lang, s.ResultEnd)}
	for _, t := range s.Rounds {
		v.Matches = append(v.Matches, MatchRow{Round: t.Round, Match: t.Match, PrepStart: when(c.Lang, t.PrepStart), PrepEnd: when(c.Lang, t.PrepEnd),
			BattleStart: when(c.Lang, t.BattleStart), BattleEnd: when(c.Lang, t.BattleEnd), End: when(c.Lang, t.ConsolidationEnd)})
	}
	title := c.T("Season %d", s.ID)
	p := m.page(r, c, title, web.Crumb{Label: title})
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
