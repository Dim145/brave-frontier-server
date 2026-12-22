package events

// A player: their cell in the login calendar (read and placed, write audited by
// admincore); their event tokens and Bazaar purchases, read-only.

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type prizeView struct {
	Label     string // "2 × Gems", "1 × Vargas (unit)"
	Src, Icon string
}

type tokenView struct {
	ID    string
	Name  string
	Count int64
	Event string // the featured event that holds it
	Src   string // its picture
}

type purchaseView struct {
	Shop   string // as in the database
	Where  string // in plain words
	Offer  string
	What   string // the name of the offer or mission
	Count  int64
	Detail string
}

type playerView struct {
	Tabs     []tab
	Title    string
	Section  string
	Login    bool // the cell page (otherwise: tokens and purchases)
	Query    string
	Error    string
	Found    bool
	ID, Name string
	// Calendar cell.
	Cell     admincore.LoginCell
	CanWrite bool
	Next     []prizeView // the prizes of the next cell
	DayText  string
	Counted  bool
	Reason   string
	Errors   errList
	// Tokens and purchases.
	Tokens    []tokenView
	Purchases []purchaseView
}

func sectionOf(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, sectionLogin) {
		return sectionLogin
	}
	return sectionEvents
}

func (m *module) renderPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v playerView, problem string) {
	title, crumb := c.T("A player's purchases"), c.T("A player's purchases")
	if v.Login {
		title, crumb = c.T("A player's cell"), c.T("A player's cell")
	}
	if v.Found {
		title = c.T("%s: %s##title", title, v.Name)
	}
	p := m.page(r, c, v.Section, title, webCrumb(crumb))
	p.Lead = c.T("The event tokens of a player, and what they bought with them. Nothing changes from here.")
	if v.Login {
		p.Lead = c.T("The day a player has reached in the calendar. The game pays the next one when they log in.")
	}
	switch {
	case v.Error != "" || len(v.Errors) > 0:
		webadmin.Guide(p, c.T("Something does not match: read the line in red."), web.MoodWorried)
	case !v.Found:
		webadmin.Guide(p, c.T("Who are we looking for? Their name is enough."), web.MoodNeutral)
	case v.Login:
		webadmin.Guide(p, c.T("Moving a player gives them nothing by itself: for the days they jump over, send a gift."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("To give tokens back to a player, open their record."), web.MoodNeutral)
	}
	p.Problem = problem
	v.Tabs, v.Title = tabs(v.Section, v.Section+"/player"), title
	p.Data = v
	m.render(w, r, status, "player", p)
}

// findPlayer searches for a player (id, Friend ID, username, gumi id), then shows their
// page.
func (m *module) findPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	section := sectionOf(r)
	v := playerView{Section: section, Login: section == sectionLogin}
	v.Query = firstNonEmpty(r.URL.Query().Get("q"), r.URL.Query().Get("q_text"))
	if v.Query == "" || m.core == nil {
		m.renderPlayer(w, r, c, http.StatusOK, v, "")
		return
	}
	hit, err := m.core.FindPlayer(r.Context(), v.Query)
	if err != nil {
		if admincore.AsError(err) == nil {
			m.fail(w, r, c, section, err)
			return
		}
		v.Error = c.T("No player has exactly this id, this Friend ID, this username or this gumi id.")
		m.renderPlayer(w, r, c, http.StatusNotFound, v, "")
		return
	}
	http.Redirect(w, r, section+"/players/"+hit.ID, http.StatusSeeOther)
}

// player loads player {id}; false (page written) if they do not exist.
func (m *module) player(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v *playerView) bool {
	v.Section = sectionOf(r)
	v.Login = v.Section == sectionLogin
	v.ID = r.PathValue("id")
	if m.core == nil || !admincore.ValidPlayerID(v.ID) {
		v.Error = c.T("Unknown player.")
		m.renderPlayer(w, r, c, http.StatusNotFound, *v, "")
		return false
	}
	name, err := m.core.PlayerName(r.Context(), v.ID)
	if err != nil {
		if admincore.AsError(err) == nil {
			m.fail(w, r, c, v.Section, err)
			return false
		}
		v.Error = c.T("Unknown player.")
		m.renderPlayer(w, r, c, http.StatusNotFound, *v, "")
		return false
	}
	v.Found, v.Name = true, name
	return true
}

func (m *module) prizes(c *webadmin.Ctx, day int64) []prizeView {
	var out []prizeView
	cat := m.catalog()
	for _, d := range events.LoginCampaignDays() {
		if int64(d.Day) != day {
			continue
		}
		for _, p := range d.Rewards {
			t := cat.LoginPrizeTarget(p.Kind, p.ID)
			label := strconv.Itoa(int(p.Count)) + " × " + c.Text(catalog.LoginKindLabel(p.Kind))
			if !t.Name.IsZero() {
				label = strconv.Itoa(int(p.Count)) + " × " + c.Text(t.Name) + " (" + strings.ToLower(c.Text(catalog.LoginKindLabel(p.Kind))) + ")"
			}
			src, icon := m.prizeArt(overlay.LoginPrize{Kind: p.Kind, ID: p.ID}, t)
			out = append(out, prizeView{Label: label, Src: src, Icon: icon})
		}
	}
	return out
}

func (m *module) cellPage(r *http.Request, c *webadmin.Ctx, v *playerView) error {
	cell, err := m.core.PlayerLoginCell(r.Context(), v.ID)
	if err != nil {
		return err
	}
	v.Cell, v.CanWrite = cell, c.Account.Can(adminauth.PermPlayersWrite)
	v.Next = m.prizes(c, cell.Day+1)
	if v.DayText == "" {
		v.DayText, v.Counted = strconv.FormatInt(cell.Day, 10), cell.Counted()
	}
	return nil
}

func (m *module) playerCell(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.player(w, r, c, &v) {
		return
	}
	if err := m.cellPage(r, c, &v); err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	m.renderPlayer(w, r, c, http.StatusOK, v, "")
}

func (m *module) savePlayerCell(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.player(w, r, c, &v) {
		return
	}
	v.DayText, v.Counted, v.Reason = strings.TrimSpace(r.PostFormValue("day")), r.PostFormValue("counted") == "yes", strings.TrimSpace(r.PostFormValue("reason"))
	day, err := strconv.ParseInt(v.DayText, 10, 32)
	problem := ""
	if err != nil {
		v.Errors.add("day", c.T("The cell is a whole number: 0 (no cell paid) up to the number of days of the calendar in service."))
	} else {
		_, _, err = m.core.SetLoginCell(r.Context(), admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP), v.ID,
			admincore.LoginCellChange{Day: day, Counted: v.Counted, Reason: v.Reason})
		switch e := admincore.AsError(err); {
		case err == nil:
			http.Redirect(w, r, "/login-calendar/players/"+v.ID+"?done=cell", http.StatusSeeOther)
			return
		case e == nil:
			m.fail(w, r, c, sectionLogin, err)
			return
		default:
			msg := c.Localize(e)
			if msg != "" {
				msg = strings.ToUpper(msg[:1]) + msg[1:] + "."
			}
			v.Errors.add("day", msg)
			problem = c.T("Rejected: nothing was written. The rejection is logged.")
		}
	}
	if err := m.cellPage(r, c, &v); err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	m.renderPlayer(w, r, c, http.StatusUnprocessableEntity, v, problem)
}

// playerEvents shows the player's tokens and purchase record, in plain words.
func (m *module) playerEvents(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var v playerView
	if !m.player(w, r, c, &v) {
		return
	}
	ev, err := m.core.PlayerEvents(r.Context(), v.ID)
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	cat := m.catalog()
	owner := map[int32]string{}
	for _, e := range cat.Events() {
		owner[e.Token] = e.Name
	}
	for _, t := range ev.Tokens {
		id, _ := atoi32(t.Token)
		v.Tokens = append(v.Tokens, tokenView{ID: t.Token, Name: cat.TokenName(id), Count: t.Count, Event: owner[id], Src: m.tokenArt(id)})
	}
	offers := map[string]string{}
	for _, o := range events.EventExchangeCatalog() {
		offers[o.ID] = o.Name
	}
	weekOf := func(s string) string {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return s
		}
		return c.T("week of Monday %s", web.PlainDate(c.Lang, gme.GameWeekStart(n)))
	}
	for _, p := range ev.Purchases {
		pv := purchaseView{Shop: p.Shop, Offer: p.Offer, Count: p.Count, What: offers[p.Offer]}
		shop, run, _ := strings.Cut(p.Shop, "@")
		switch {
		case p.Shop == "event":
			pv.Where = c.T("Permanent Bazaar")
		case shop == "event" && run != "":
			pv.Where = c.T("Bazaar of a featured event, %s", weekOf(run))
		case p.Shop == "event-claim":
			mission, period, _ := strings.Cut(p.Offer, "@")
			id, _ := atoi32(mission)
			pv.Where, pv.What = c.T("Event payout already taken"), cat.MissionName(id)
			if strings.HasPrefix(period, "w") {
				pv.Detail = c.T("\"run\" payout, %s", weekOf(period[1:]))
			} else if strings.HasPrefix(period, "d") {
				pv.Detail = c.T("\"daily\" payout, game day %s", period[1:])
			}
		case p.Shop == "guild":
			pv.Where = c.T("Guild exchange")
		default:
			pv.Where = p.Shop
		}
		v.Purchases = append(v.Purchases, pv)
	}
	m.renderPlayer(w, r, c, http.StatusOK, v, "")
}
