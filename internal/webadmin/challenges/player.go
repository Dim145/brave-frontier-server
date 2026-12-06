package challenges

// A player's challenges: a tabbed profile (one address per tab), the search that leads to
// it, and the fix of their raid state (class, dawn), written and audited by admincore.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// playerTab is a tab of the profile and what fills it.
type playerTab struct {
	Key   string
	Label i18n.Msg
	Icon  string
	// load fills the view for this tab.
	load func(m *module, r *http.Request, v *playerView) error
}

// playerTabs lists the tabs, in order; the first is the one of the address without a tab.
var playerTabs = []playerTab{
	{"raid", same("Raid"), "swords", (*module).loadPlayerRaid},
	{"frontier-gate", same("Frontier Gate"), "flag", (*module).loadPlayerGate},
	{"frontier-hunter", same("Frontier Hunter"), "crown", (*module).loadPlayerHunter},
	{"colosseum", tr.N("Colosseum"), "shield-check", (*module).loadPlayerPvp},
	{"arena", tr.N("Arena"), "star", (*module).loadPlayerPvp},
	{"tasks", tr.N("Daily tasks"), "list-ordered", (*module).loadPlayerDaily},
}

func playerTabOf(key string) (playerTab, bool) {
	if key == "" {
		return playerTabs[0], true
	}
	for _, t := range playerTabs {
		if t.Key == key {
			return t, true
		}
	}
	return playerTab{}, false
}

// raidForm is the fix form, as entered ("": unchanged).
type raidForm struct {
	Class, Aube, Reason string
}

type playerView struct {
	Tabs       []tab
	PlayerTabs []tab
	Tab        string
	Title      string
	Query      string
	Error      string // search without a result, unknown player
	Found      bool
	ID, Name   string
	Activity   admincore.Activity
	CanWrite   bool
	Errors     errList
	// c is the request, for the tab loaders (its language).
	c *webadmin.Ctx

	// Raid tab.
	Raid       admincore.PlayerRaid
	RaidForm   raidForm
	ClassRange []int64
	AubeRange  []int64

	// Frontier Gate tab.
	Gate     admincore.PlayerFrontierGate
	GateForm gateForm

	// Frontier Hunter tab.
	Hunter playerHunterView

	// Colosseum and Arena tabs.
	Colosseum   admincore.PlayerColosseum
	Arena       admincore.PlayerArena
	SeasonTitle string

	// Daily tasks tab.
	Daily       admincore.PlayerDaily
	DailyPrizes []prizeView
}

func span(from, to int64) []int64 {
	out := make([]int64, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

// playerHref returns the address of a player's profile (a path of the site, the id escaped).
func playerHref(id, tabKey string) string {
	href := "/challenges/players/" + url.PathEscape(id)
	if tabKey == "" || tabKey == playerTabs[0].Key {
		return href
	}
	return href + "/" + tabKey
}

// seeOther redirects a POST (303) to a path of the site.
func seeOther(w http.ResponseWriter, r *http.Request, path string) {
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (m *module) renderPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v playerView, problem string) {
	v.Title = c.T("A player's challenges")
	crumbs := []web.Crumb{{Label: c.T("A player")}}
	if v.Found {
		v.Title = c.T("Challenges of %s", v.Name)
		crumbs = []web.Crumb{{Label: c.T("A player"), Href: "/challenges/player"}, {Label: v.Name}}
		for _, t := range playerTabs {
			v.PlayerTabs = append(v.PlayerTabs, tab{Href: playerHref(v.ID, t.Key), Label: t.Label, Icon: t.Icon, Current: t.Key == v.Tab})
		}
	}
	p := m.page(r, c, sectionChallenges, v.Title, crumbs...)
	p.Problem = problem
	v.Tabs = tabs(sectionChallenges, "/challenges/player")
	p.Data = v
	m.render(w, r, status, "player", p)
}

// findPlayer searches for a player (id, Friend ID, username, gumi id), then shows their
// profile.
func (m *module) findPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	v.Query = strings.TrimSpace(r.URL.Query().Get("q"))
	if v.Query == "" {
		v.Query = strings.TrimSpace(r.URL.Query().Get("q_text"))
	}
	if v.Query == "" {
		m.renderPlayer(w, r, c, http.StatusOK, v, "")
		return
	}
	hit, err := m.core.FindPlayer(r.Context(), v.Query)
	if err != nil {
		if admincore.AsError(err) == nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Error = c.T("No player has exactly this id, this Friend ID, this username or this gumi id.")
		m.renderPlayer(w, r, c, http.StatusNotFound, v, "")
		return
	}
	seeOther(w, r, playerHref(hit.ID, ""))
}

// playerOf loads the player of the address and their activity; false (page written) if they
// do not exist.
func (m *module) playerOf(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v *playerView) bool {
	v.ID = r.PathValue("id")
	unknown := func() bool {
		v.Error = c.T("Unknown player.")
		m.renderPlayer(w, r, c, http.StatusNotFound, *v, "")
		return false
	}
	if !admincore.ValidPlayerID(v.ID) {
		return unknown()
	}
	name, err := m.core.PlayerName(r.Context(), v.ID)
	if err != nil {
		if admincore.AsError(err) == nil {
			m.fail(w, r, c, sectionChallenges, err)
			return false
		}
		return unknown()
	}
	v.Found, v.Name = true, name
	if v.Name == "" {
		v.Name = v.ID
	}
	if v.Activity, err = m.core.PlayerActivity(r.Context(), v.ID); err != nil && admincore.AsError(err) == nil {
		m.fail(w, r, c, sectionChallenges, err)
		return false
	}
	v.CanWrite = c.Account.Can(adminauth.PermPlayersWrite)
	return true
}

// showPlayer renders the tab tabKey of the profile, filled; status and problem: those of a
// rejection.
func (m *module) showPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v playerView, tabKey string, status int, problem string) {
	t, ok := playerTabOf(tabKey)
	if !ok {
		m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "users", Title: c.T("Tab not found"),
			Text: c.T("This profile has no tab of this name."), Href: playerHref(v.ID, ""), Link: c.T("The player's challenges")})
		return
	}
	v.Tab, v.c = t.Key, c
	if err := t.load(m, r, &v); err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	m.renderPlayer(w, r, c, status, v, problem)
}

func (m *module) player(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.playerOf(w, r, c, &v) {
		return
	}
	m.showPlayer(w, r, c, v, r.PathValue("tab"), http.StatusOK, "")
}

// ---- Raid tab ----------------------------------------------------------------------------

func (m *module) loadPlayerRaid(r *http.Request, v *playerView) error {
	p, err := m.core.PlayerRaid(r.Context(), v.ID)
	if err != nil {
		return err
	}
	v.Raid = p
	v.ClassRange, v.AubeRange = span(1, admincore.RaidMaxClass), span(0, int64(raid.KAubeMax))
	return nil
}

// savePlayerRaid fixes the class or the dawn. admincore refuses, without writing anything,
// during an open run the player is engaged in.
func (m *module) savePlayerRaid(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.playerOf(w, r, c, &v) {
		return
	}
	v.RaidForm = raidForm{Class: strings.TrimSpace(r.PostFormValue("class")), Aube: strings.TrimSpace(r.PostFormValue("dawn")),
		Reason: strings.TrimSpace(r.PostFormValue("reason"))}
	ch := admincore.RaidChange{Reason: v.RaidForm.Reason}
	number := func(text, field, msg string) *int64 {
		if text == "" {
			return nil
		}
		n, err := strconv.ParseInt(text, 10, 32)
		if err != nil {
			v.Errors.add(field, msg)
			return nil
		}
		return &n
	}
	ch.Class = number(v.RaidForm.Class, "class", c.T("The class: a whole number is expected."))
	ch.Aube = number(v.RaidForm.Aube, "dawn", c.T("The orbs: a whole number is expected."))
	status, problem := http.StatusUnprocessableEntity, ""
	if len(v.Errors) == 0 {
		_, _, err := m.core.SetPlayerRaid(r.Context(), actorOf(c), v.ID, ch)
		if err == nil {
			seeOther(w, r, playerHref(v.ID, "")+"?done=raid")
			return
		}
		msg := refusal(c, err)
		if msg == "" {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		field := "class"
		if ch.Class == nil && ch.Aube != nil {
			field = "dawn"
		}
		v.Errors.add(field, msg)
		problem = refusedNotice(c)
		if e := admincore.AsError(err); e != nil && e.Status == admincore.StatusConflict {
			status = http.StatusConflict
		}
	}
	m.showPlayer(w, r, c, v, "raid", status, problem)
}
