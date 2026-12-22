package players

// Identity card of a player (docs/web/players.md): who they are at a glance, with the pictures
// of the game, and what they are doing now, in words.

import (
	"net/http"
	"net/url"
	"strconv"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// coin is a balance of the card.
type coin struct {
	Label, Thumb, Icon string
	Value              int64
}

// kindArt holds the game icon of each currency and gift kind (content), and the icon shown
// without it.
var kindArt = map[string]struct{ rel, icon string }{
	"gems": {"common/gem_thum.png", "gem"}, "zel": {"common/zell_thum.png", "crown"}, "karma": {"common/karma_thum.png", "sparkles"},
	"honor": {"common/friend_p_thum.png", "trophy"}, "ticket": {"shop_buy_coin/ticket_thum.png", "star"},
	"unit": {"common/unit_thum.png", "swords"}, "item": {"common/material_thum.png", "layers"},
}

// cardView is what the card shows besides the sheet.
type cardView struct {
	Coins      []coin
	Leader     *unitRow // leader of the active squad, nil without one
	Registered int64
	Streak     int64
}

// identity fills the card, the state in words and the fight in progress. Nothing here stops
// the page: what cannot be read is left out, and logged.
func (m *module) identity(r *http.Request, c *webadmin.Ctx, v *sheetView) {
	ctx, p := r.Context(), v.P
	card := &cardView{}
	v.Card = card
	for _, x := range []struct {
		art, label string
		n          int64
	}{{"gems", c.T("Gems"), p.Gems}, {"zel", "Zel", p.Zel}, {"karma", "Karma", p.Karma}, {"honor", c.T("Honor"), p.FriendPoints},
		{"ticket", c.T("Summon tickets"), p.SummonTickets}} {
		a := kindArt[x.art]
		card.Coins = append(card.Coins, coin{Label: x.label, Thumb: m.thumb(a.rel), Icon: a.icon, Value: x.n})
	}
	if logins, err := m.svc.PlayerLogins(ctx, p.ID); err != nil {
		m.log.Error("players: logins", "player", p.ID, "error", err)
	} else {
		card.Registered, card.Streak = logins.Registered, logins.Streak
	}
	units, err := m.svc.PlayerUnitList(ctx, p.ID)
	if err != nil {
		m.log.Error("players: leader", "player", p.ID, "error", err)
	}
	for _, u := range units {
		if u.Helper() {
			row := m.unitRow(u, v.Base)
			card.Leader = &row
			break
		}
	}
	if v.State == "" {
		m.state(r, c, v)
	}
}

// dress adds what every page of the sheet shows around its content: the card, the composer,
// the receipt of the last write and the guide.
func (m *module) dress(r *http.Request, c *webadmin.Ctx, v *sheetView, p *web.Page) {
	m.identity(r, c, v)
	if v.CanWrite {
		v.Give = m.newGive(c, v, url.Values{})
	}
	if p.Problem == "" {
		if m.loadReceipt(r, c, v, p.Notice); v.Receipt != nil {
			p.Notice = "" // the receipt says it, with the figures
		}
	}
	p.Lead = v.State
	m.guide(p, c, v)
}

// state says what the player is doing, from the diagnosis of a stuck player.
func (m *module) state(r *http.Request, c *webadmin.Ctx, v *sheetView) {
	a, now := v.P.Activity, m.svc.Now().Unix()
	since := int64(0)
	if a.OpenMission != 0 {
		v.Fight = "#" + strconv.FormatInt(a.OpenMission, 10)
		if m.cfg.Diag != nil {
			d, err := m.cfg.Diag.PlayerDiagnose(r.Context(), diag.PlayerQuery{Player: v.P.ID, Complaint: diag.ComplaintStuck}, m.svc.Now())
			if err != nil {
				m.log.Error("players: state", "player", v.P.ID, "error", err)
			}
			for _, f := range d.Findings {
				if f.Code == "fight.open" || f.Code == "fight.stale" {
					since = int64(f.Facts.Since)
					if f.Facts.Name != "" {
						v.Fight = f.Facts.Name
					}
				}
			}
		}
	}
	var s i18n.Msg
	switch {
	case a.Online && v.Fight != "" && since > 0:
		s = tr.M("Online, in a fight: %s, for %s", v.Fight, lasted(now-since))
	case a.Online && v.Fight != "":
		s = tr.M("Online, in a fight: %s", v.Fight)
	case a.Online:
		s = tr.N("Online, not in a fight")
	case a.Last() > 0 && v.Fight != "":
		s = tr.M("Last seen %s ago, with a fight left open: %s", lasted(now-a.Last()), v.Fight)
	case a.Last() > 0:
		s = tr.M("Last seen %s ago", lasted(now-a.Last()))
	default:
		s = tr.N("Never seen on this server")
	}
	v.State = c.Text(s)
	v.EndSessionQuestion = c.T("End the session of %s? The game will show \"session expired\" then restart.", v.Name)
	if v.Fight != "" {
		v.EndSessionQuestion += " " + c.T("Their fight in progress will be lost.")
	}
}

// guide makes Lin say one useful line about this player, now.
func (m *module) guide(p *web.Page, c *webadmin.Ctx, v *sheetView) {
	line, mood := tr.N("Start from what the player tells you: I look at their fights, gifts and sessions for you."), web.MoodNeutral
	a, d := v.P.Activity, v.Diagnosis
	switch {
	case p.Problem != "":
		line, mood = tr.N("Nothing was changed. What you typed is still there."), web.MoodWorried
	case v.Receipt != nil:
		line, mood = tr.N("It is done, and written in the log. Look below to know when they will see it."), web.MoodHappy
	case d != nil && d.Problem == "" && d.Normal:
		line = tr.N("Everything looks normal from here. Ask the player what is on their screen, word for word.")
	case d != nil && d.Problem == "":
		line = tr.N("Read the first answer first: it is the one that explains the most.")
	case a.Last() == 0:
		line = tr.N("They have never logged in. What you give now will wait for them in the Presents box.")
	case a.Online && v.Fight != "":
		line = tr.N("They are in a fight. Prefer the Presents box: a gift waits there until they are back.")
	case v.P.UnitsOwned == 0:
		line, mood = tr.N("They have no unit, and the game needs one to log in: give them one."), web.MoodWorried
	case v.P.GiftsUnclaimed > 0 && !a.Online:
		line = tr.N("Gifts wait for them in the Presents box. Look there before you send another one.")
	}
	webadmin.Guide(p, c.Text(line), mood)
}
