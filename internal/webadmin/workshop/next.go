package workshop

// What follows a creation: duplicate it, or put it in the hands of the players. The pages below
// choose the gate or the player, then open the page that does the work, already filled in: they
// write nothing themselves.

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// duplicate handles POST /workshop/{id}/duplicate: a new draft, opened at once.
func (m *module) duplicate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	d, k, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	copied, err := m.svc().Duplicate(r.Context(), actorOf(c), d.ID)
	if err != nil {
		var ie *core.InputError
		var fe *core.FileError
		if !errors.As(err, &ie) && !errors.As(err, &fe) && core.CanDuplicate(d.Kind) {
			m.fail(w, r, c, err)
			return
		}
		j, _ := m.svc().Judge(r.Context(), d)
		m.contentPage(w, r, c, http.StatusUnprocessableEntity, k, d, d.Form, nil, j, c.T("Not duplicated: %s", c.Localize(err)))
		return
	}
	page := "/workshop/" + strconv.FormatInt(copied.ID, 10)
	if copied.Kind == "unit" {
		page += "/step/identity" // its name first
	}
	http.Redirect(w, r, page+"?done=duplicated", http.StatusSeeOther)
}

// giftOf returns the gift that gives a creation, as the gift pages name it; "": it is not given.
func giftOf(d *core.Draft) (kind, id string) {
	switch d.Kind {
	case "unit":
		return "unit", d.Ident
	case "item":
		switch d.Form.Get("kind") {
		case "2":
			return "material", d.Ident
		case "3":
			return "sphere", d.Ident
		}
		return "item", d.Ident
	case "ticket":
		return "summon_ticket_v2", d.Ident
	case "token":
		return "event_token", d.Ident
	}
	return "", ""
}

// giftLink is the address that begins the gift campaign of a creation.
func giftLink(d *core.Draft) string {
	kind, id := giftOf(d)
	return "/gifts/new?" + url.Values{"kind": {kind}, "id": {id}, "title": {d.Name()}}.Encode()
}

// giveLink is the address that gives a creation to one player.
func giveLink(player string, d *core.Draft) string {
	q := url.Values{"kind": {"item"}, "item_id": {d.Ident}}
	if d.Kind == "unit" {
		q = url.Values{"kind": {"unit"}, "unit_id": {d.Ident}}
	}
	return "/players/" + url.PathEscape(player) + "/give?" + q.Encode()
}

type choiceRow struct{ Href, Art, Icon, Name, Text string }

// pickView is the page that chooses a gate or a player.
type pickView struct {
	Base, Action   string
	Q, Label, Hint string
	Rows           []choiceRow
	Empty, Text    string // what an empty list says
	Link, LinkText string
	Waiting        string // what the creation still needs first
	More           bool   // only the first ones are shown
	What           string
}

// maxChoices is how many gates or players a page shows: the search does the rest.
const maxChoices = 60

// picking begins a page that chooses who or what receives the creation d.
func (m *module) picking(r *http.Request, c *webadmin.Ctx, d *core.Draft, action string) *pickView {
	base := "/workshop/" + strconv.FormatInt(d.ID, 10)
	v := &pickView{Base: base, Action: base + "/next/" + action, Q: strings.TrimSpace(r.URL.Query().Get("q")), What: d.Name()}
	switch {
	case !d.IsPublished():
		v.Waiting = c.T("This creation is not published: the game does not know it yet. Publish it first, then come back here.")
	case m.cfg.Diag.DraftState(d) == diag.ContentScheduled:
		v.Waiting = c.T("This creation is published, but the server has not restarted since: it can be chosen after the restart.")
	}
	return v
}

func (m *module) pickPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, d *core.Draft, title, line string, v *pickView) {
	p := m.page(r, c, title, web.Crumb{Label: d.Name(), Href: v.Base}, web.Crumb{Label: title})
	mood := web.MoodNeutral
	if v.Waiting != "" {
		line, mood = v.Waiting, web.MoodWorried
	}
	webadmin.Guide(p, line, mood)
	p.Data = v
	m.render(w, r, http.StatusOK, "pick", p)
}

// pickGate handles GET /workshop/{id}/next/gate.
func (m *module) pickGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	d, _, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if d.Kind != "unit" { // only a unit goes into a pool
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	v := m.picking(r, c, d, "gate")
	v.Label, v.Hint = c.T("Find a gate"), c.T("Its name or its number.")
	v.Empty, v.Text = c.T("No gate matches"), c.T("Try a shorter name.")
	v.Link, v.LinkText = "/gates", c.T("See the gates")
	cat := m.cfg.Catalog()
	if cat == nil || len(cat.Gates()) == 0 {
		v.Empty, v.Text = c.T("The gates are not known"), c.T("The server could not read the summon gates of the game (gacha_mst). The server health page says which files are missing.")
		v.Link, v.LinkText = "/operations", c.T("Open the server health")
	} else {
		gates := cat.Gates()
		if v.Q != "" {
			gates = cat.SearchGates(catalog.ParseQuery(v.Q), maxChoices+1)
		}
		if len(gates) > maxChoices {
			gates, v.More = gates[:maxChoices], true
		}
		pics, err := m.cfg.Diag.GatePictures(r.Context())
		if err != nil {
			m.log.Warn("atelier: gate pictures unavailable", "error", err)
		}
		now := time.Now()
		for _, g := range gates {
			row := choiceRow{Href: "/gates/" + strconv.Itoa(int(g.ID)) + "?unit=" + d.Ident + "#pool-add", Icon: "sparkles", Name: g.Title,
				Text: c.T("Gate %d", g.ID)}
			if cat.GateState(g.ID, now).Open {
				row.Text = c.T("Gate %d, open now", g.ID)
			}
			if p := pics[g.ID].Path; p != "" {
				row.Art = "/content/" + p
			}
			v.Rows = append(v.Rows, row)
		}
	}
	m.pickPage(w, r, c, d, c.T("Which gate?"), c.T("Choose the gate that will give %s. You set its chances on the next page.", d.Name()), v)
}

// pickPlayer handles GET /workshop/{id}/next/player.
func (m *module) pickPlayer(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	d, _, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if d.Kind != "unit" && d.Kind != "item" {
		m.fail(w, r, c, core.ErrNotFound)
		return
	}
	v := m.picking(r, c, d, "player")
	v.Label, v.Hint = c.T("Find a player"), c.T("Name, id, Friend ID or username.")
	v.Empty, v.Text = c.T("Who receives it?"), c.T("Search for the player: the gift opens filled in.")
	if v.Q != "" {
		hits, err := m.cfg.Diag.FindPlayers(r.Context(), v.Q, maxChoices+1)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if len(hits) > maxChoices {
			hits, v.More = hits[:maxChoices], true
		}
		v.Empty, v.Text = c.T("No player matches"), c.T("Try another name or a full id.")
		for _, h := range hits {
			name := h.Username
			if name == "" {
				name = h.ID
			}
			v.Rows = append(v.Rows, choiceRow{Href: giveLink(h.ID, d), Icon: "users", Name: name, Text: c.T("Level %s, %s", i18n.Num(h.Level), h.ID)})
		}
	}
	m.pickPage(w, r, c, d, c.T("Which player?"), c.T("Find who receives %s. Nothing is sent before you confirm on the next page.", d.Name()), v)
}
