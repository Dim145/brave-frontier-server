package players

// "What is happening?" (docs/web/players.md): the operator says what the player complains
// about (?complaint=), the server looks (diag.PlayerDiagnose, the same function as the MCP tool
// player_diagnose) and each finding is worded here from its code and its facts, with the
// repair next to it. The English text of a finding (Finding.Text) is never shown.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
)

// complaints are the four entries, in the order of the page.
var complaints = []struct {
	ID          diag.Complaint
	Title, Hint i18n.Msg
	Icon        string
}{
	{diag.ComplaintMissingGift, tr.N("A gift is missing"), tr.N("\"I did not get…\""), "gift"},
	{diag.ComplaintLostUnit, tr.N("A unit has disappeared"), tr.N("Fused, sold or deleted"), "swords"},
	{diag.ComplaintStuck, tr.N("They are stuck"), tr.N("Frozen fight or screen"), "hourglass"},
	{diag.ComplaintCannotLogin, tr.N("They cannot log in"), tr.N("Account, password, session"), "lock"},
}

// complaintCard is an entry as the page shows it: a link.
type complaintCard struct {
	Title, Hint, Icon, Href string
	Current                 bool
}

// repair is the button of a finding: a link, or a form (Post) that does it at once.
type repair struct {
	Label, Href string
	Post        bool
	Confirm     string // question before a Post
}

// findingView is a finding in the reader's language.
type findingView struct {
	Severity, Icon string // urgent, soon, info
	Title, Text    string
	Repairs        []repair
}

type diagnosisView struct {
	Complaint string
	Title     string
	Findings  []findingView
	More      []findingView // the older campaigns, folded
	Normal    bool          // nothing out of the ordinary
	Problem   string
	// The unit the player names (lost_unit).
	AskUnit     bool
	Unit, UnitQ string
	UnitUnclear bool
}

// shownFindings is how many findings are shown unfolded.
const shownFindings = 5

// complaintCards returns the four entries.
func complaintCards(c *webadmin.Ctx, base string, current diag.Complaint) []complaintCard {
	var out []complaintCard
	for _, x := range complaints {
		out = append(out, complaintCard{Title: c.Text(x.Title), Hint: c.Text(x.Hint), Icon: x.Icon, Current: x.ID == current,
			Href: base + "?complaint=" + url.QueryEscape(string(x.ID)) + "#happening"})
	}
	return out
}

// loadDiagnosis answers ?complaint= (and ?unit_id= / ?unit_id_q= for a lost unit).
func (m *module) loadDiagnosis(r *http.Request, c *webadmin.Ctx, v *sheetView) {
	q := r.URL.Query()
	asked := diag.Complaint(q.Get("complaint"))
	for _, x := range complaints {
		if x.ID != asked {
			continue
		}
		d := &diagnosisView{Complaint: string(x.ID), Title: c.Text(x.Title), AskUnit: x.ID == diag.ComplaintLostUnit}
		v.Diagnosis = d
		pq := diag.PlayerQuery{Player: v.P.ID, Complaint: x.ID}
		if d.AskUnit {
			d.UnitQ = strings.TrimSpace(q.Get("unit_id_q"))
			if d.UnitQ == "" {
				d.UnitQ = strings.TrimSpace(q.Get("unit_id"))
			}
			if d.UnitQ != "" {
				id, ok := m.resolveUnit(q.Get("unit_id"), d.UnitQ)
				d.UnitUnclear = !ok
				if ok {
					pq.Unit, d.Unit = int32(id), strconv.FormatInt(id, 10)
				}
			}
		}
		if m.cfg.Diag == nil {
			d.Problem = c.T("The diagnosis is unavailable on this server.")
			break
		}
		res, err := m.cfg.Diag.PlayerDiagnose(r.Context(), pq, m.svc.Now())
		if err != nil {
			m.log.Error("players: diagnosis", "player", v.P.ID, "complaint", x.ID, "error", err)
			d.Problem = c.T("The diagnosis could not finish (see the server log). Nothing was changed.")
			break
		}
		d.Normal = true
		for _, f := range res.Findings {
			d.Normal = d.Normal && f.Severity == diag.Info
			fv := m.finding(r, c, v, f.Finding)
			if len(d.Findings) < shownFindings {
				d.Findings = append(d.Findings, fv)
			} else {
				d.More = append(d.More, fv)
			}
		}
		// A gift that waits or a unit without a trace is an answer, not "nothing".
		for _, f := range res.Findings {
			switch f.Code {
			case "gift.box_waiting", "gift.waiting", "gift.not_targeted", "gift.cancelled", "gift.scheduled", "unit.no_trace", "unit.in_presents", "unit.never_owned", "unit.owned",
				"fight.open", "device.arrived", "login.never":
				d.Normal = false
			}
		}
	}
	v.Complaints = complaintCards(c, v.Base, asked)
}

// when returns an instant for a sentence, "" if unknown.
func when(t diag.Time) i18n.DateTime { return i18n.DateTime(time.Unix(int64(t), 0)) }

// lasted returns a duration in words: "4 min", "3 h", "12 days".
func lasted(sec int64) i18n.Msg {
	switch {
	case sec < 3600:
		return tr.M("%d min", max(sec/60, 1))
	case sec < 48*3600:
		return tr.M("%d h", sec/3600)
	}
	return tr.M("%d days", sec/86400)
}

// missTexts say why a campaign leaves the player out.
var missTexts = map[string]i18n.Msg{
	admincore.MissNotListed:   tr.N("It names other players."),
	admincore.MissSandbox:     tr.N("It leaves Sandbox players out, and this player is in Sandbox mode."),
	admincore.MissCreatedLate: tr.N("The player joined after it started."),
	admincore.MissLevel:       tr.N("The player's level is outside the levels it aims at."),
	admincore.MissInactive:    tr.N("The player had not played recently enough."),
	admincore.MissNoAccount:   tr.N("It asks for a username account, and the player has none."),
	admincore.MissRegistered:  tr.N("The player registered outside its dates."),
	admincore.MissNotAway:     tr.N("It is for players who had been away, and this one had played or joined too recently."),
	admincore.MissNotNew:      tr.N("It is for new players, and this one joined too long before."),
}

// finding words a finding and picks its repairs; those that write are only for who may write.
func (m *module) finding(r *http.Request, c *webadmin.Ctx, v *sheetView, f diag.Finding) findingView {
	x := f.Facts
	var title, text i18n.Msg
	out := findingView{Severity: string(f.Severity), Icon: "info"}
	switch f.Severity {
	case diag.Urgent:
		out.Icon = "octagon-alert"
	case diag.Soon:
		out.Icon = "triangle-alert"
	}
	name := x.Name
	if name == "" {
		name = "#" + x.ID
	}
	n := i18n.Num(x.Count)
	switch f.Code {
	// A gift is missing.
	case "gift.box_waiting":
		title = tr.M("Gifts wait in the Presents box: %s", n)
		text = tr.M("The oldest one since %s. They never expire: the player opens the box in the game and claims them.", when(x.Since))
	case "gift.box_empty":
		title, text = tr.N("The Presents box is empty"), tr.N("There is nothing left to claim in the game.")
	case "gift.waiting":
		title = tr.M("The campaign \"%s\" reached them", name)
		text = tr.M("Its gifts are in the box since %s, and %s of %s are not claimed yet.", when(x.At), n, i18n.Num(x.Total))
	case "gift.claimed":
		title = tr.M("The campaign \"%s\" was claimed", name)
		text = tr.M("The player took its gifts on %s.", when(x.At))
		out.Icon = "check"
	case "gift.withdrawn":
		title = tr.M("The gifts of the campaign \"%s\" were taken back", name)
		text = tr.M("They reached the box on %s and were removed before the player claimed them.", when(x.At))
	case "gift.cancelled":
		title, text = tr.M("The campaign \"%s\" was cancelled", name), tr.N("It stopped before it reached this player.")
	case "gift.not_targeted":
		title, text = tr.M("The campaign \"%s\" was not for them", name), missTexts[x.Reason]
	case "gift.scheduled":
		title, text = tr.M("The campaign \"%s\" has not gone out yet", name), tr.M("They will get it on %s.", when(x.At))
	case "gift.not_delivered":
		title = tr.M("The campaign \"%s\" did not reach them", name)
		text = tr.N("The sending stopped on an error before it got to this player.")
	case "gift.on_its_way":
		title, text = tr.M("The campaign \"%s\" is being sent", name), tr.N("This player is on the list: look again in a few minutes.")
	case "gift.missed":
		title = tr.M("The campaign \"%s\" passed them by", name)
		text = tr.N("They match its conditions today, but did not when it was sent.")
	// A unit has disappeared.
	case "unit.owned":
		title, text = tr.M("They still have %s", name), tr.M("Units of this species in their box: %s. The player may have filtered or sorted their list.", n)
		out.Icon = "check"
	case "unit.owned_before":
		title = tr.M("They had %s, and have none now", name)
		text = tr.N("The game keeps no trace of units sold, fused or evolved: it cannot say which of the three, nor when.")
	case "unit.never_owned":
		title, text = tr.M("They never had %s", name), tr.N("Their collection has no trace of it.")
	case "unit.deleted_by_admin":
		title = tr.M("%s, level %s, was deleted from the admin", name, n)
		text = tr.M("On %s.", when(x.At))
		if x.Message != "" {
			text = tr.M("On %s. Reason: %s", when(x.At), x.Message)
		}
	case "unit.paid_to_shop":
		title, text = tr.M("%s, level %s, paid for a purchase", name, n), tr.M("The player gave it to the shop on %s.", when(x.At))
	case "unit.in_presents":
		title, text = tr.M("Units wait in the Presents box: %s", n), tr.N("The player has not claimed them yet.")
	case "unit.box_full":
		title = tr.M("Their unit box is full: %s of %s", n, i18n.Num(x.Total))
		text = tr.N("A new unit stays in the Presents box until they make room.")
	case "unit.no_trace":
		title = tr.N("The server keeps no trace of units sold, fused or evolved")
		text = tr.N("If that is what happened, nobody can say when. No unit was deleted from the admin or paid to the shop. You can give the unit back.")
	// They are stuck.
	case "fight.open":
		title, text = tr.M("A fight is in progress: %s", name), tr.N("The server does not know since when. The next fight they start replaces it.")
		if x.Since > 0 {
			text = tr.M("It started %s ago, which is not unusual. The next fight they start replaces it.", lasted(m.svc.Now().Unix()-int64(x.Since)))
		}
	case "fight.stale":
		title = tr.M("A fight has been open for a long time: %s", name)
		text = tr.M("It started %s ago. If the game is frozen, end their session: the game makes them log in again.", lasted(m.svc.Now().Unix()-int64(x.Since)))
	case "fight.none":
		title, text = tr.N("No fight is open"), tr.N("The server is not waiting for the end of a fight.")
	case "session.open":
		title, text = tr.N("Their session is open"), tr.N("The server has seen no request from them since it started.")
		if x.At > 0 {
			text = tr.M("Last request %s ago. Ending the session forces a fresh login.", lasted(m.svc.Now().Unix()-int64(x.At)))
		}
	case "session.none":
		title, text = tr.N("They have no open session"), tr.N("The next start of the game logs them in afresh.")
	// They cannot log in.
	case "account.none":
		title = tr.N("They have no username account")
		text = tr.N("Only the phone that created the player opens the game, or a transfer code. There is no password to reset.")
	case "account.locked":
		title = tr.M("Their account is locked until %s", when(x.Until))
		text = tr.M("Too many wrong passwords (%s). A new password unlocks it.", n)
	case "account.wrong_password":
		title = tr.M("Wrong passwords since the last good one: %s", n)
		text = tr.M("The account locks after %s. If they forgot it, set a new one.", i18n.Num(x.Total))
	case "account.ok":
		title, text = tr.N("Their account is in order"), tr.N("It is not locked and has no failed attempt.")
		out.Icon = "check"
	case "device.none":
		title, text = tr.N("No phone is linked to this player"), tr.N("They log in with their username, or with a transfer code.")
	case "device.unbound":
		title = tr.N("Their phone was unlinked")
		text = tr.M("On %s. They log in with their username, or with a transfer code.", when(x.At))
	case "device.arrived":
		title, text = tr.N("They changed phone"), tr.M("On %s. The former phone no longer opens this player.", when(x.At))
	case "device.left":
		title, text = tr.N("Their phone went over to another player"), tr.M("On %s.", when(x.At))
	case "login.last":
		title, text = tr.M("Last seen %s ago", lasted(m.svc.Now().Unix()-int64(x.At))), tr.M("On %s.", when(x.At))
	case "login.never":
		title, text = tr.N("They have never logged in"), tr.N("The server has no login on record.")
	default:
		// A code this page does not know yet: better its name than silence.
		title = tr.M("Finding \"%s\"", f.Code)
	}
	out.Title, out.Text = c.Text(title), c.Text(text)
	if f.Action != nil {
		out.Repairs = m.repairs(r, c, v, f)
	}
	return out
}

// repairs turns the action a finding suggests into buttons.
func (m *module) repairs(r *http.Request, c *webadmin.Ctx, v *sheetView, f diag.Finding) []repair {
	see := func(label i18n.Msg) []repair { return []repair{{Label: c.Text(label), Href: f.Action.Path}} }
	switch f.Action.ID {
	case "open_gifts":
		return see(tr.N("See the Presents box"))
	case "open_campaign":
		return see(tr.N("See the campaign"))
	case "open_units":
		out := see(tr.N("See their units"))
		if f.Code == "unit.no_trace" && v.CanWrite {
			out = append([]repair{{Label: c.T("Give a unit back"), Href: v.Base + "/give?kind=unit"}}, out...)
		}
		return out
	case "open_purchase":
		return see(tr.N("See the purchase"))
	case "open_account":
		if f.Code == "login.last" || f.Code == "account.ok" {
			return nil
		}
		return see(tr.N("See the account"))
	case "retry_campaign":
		return append(m.giveRewards(r, c, v, f), see(tr.N("See the campaign"))...)
	case "set_password":
		if v.CanWrite {
			return []repair{{Label: c.T("Set a new password"), Href: v.Base + "/account#title-username"}}
		}
	case "give_unit":
		if v.CanWrite {
			return []repair{{Label: c.T("Give the unit back"), Href: v.Base + "/give?kind=unit&unit_id=" + url.QueryEscape(f.Facts.ID)}}
		}
	case "send_gift":
		if f.Code == "gift.box_empty" {
			if v.CanWrite {
				return []repair{{Label: c.T("Give something"), Href: v.Base + "/give"}}
			}
			return nil
		}
		return m.giveRewards(r, c, v, f)
	case "end_session":
		if v.CanWrite && v.P.SessionOpen && f.Code != "fight.none" {
			return []repair{{Label: c.T("End the session"), Href: v.Base + "/session", Post: true, Confirm: v.EndSessionQuestion}}
		}
	}
	return nil
}

// giveRewards returns one button per reward of the campaign a finding names, to give it by
// hand: the composer filled in, or the detailed form for a kind the composer does not have.
func (m *module) giveRewards(r *http.Request, c *webadmin.Ctx, v *sheetView, f diag.Finding) []repair {
	id, err := strconv.ParseInt(f.Facts.ID, 10, 64)
	if !v.CanWrite || err != nil {
		return nil
	}
	camp, err := m.svc.Campaign(r.Context(), id)
	if err != nil {
		if admincore.AsError(err) == nil {
			m.log.Error("players: campaign of a finding", "campaign", id, "error", err)
		}
		return nil
	}
	var out []repair
	for _, w := range camp.Rewards {
		kind, ok := composerKind(w.Type)
		if !ok || len(out) == 3 {
			// The rest goes through the detailed form.
			return append(out, repair{Label: c.T("Send the rest by hand"), Href: v.Base + "/gifts#send-gift"})
		}
		q := url.Values{"kind": {kind}, "count": {strconv.FormatInt(w.Count, 10)}}
		if text := strings.TrimSpace(camp.Description); text != "" {
			q.Set("text", text)
		}
		if w.ID != "" {
			q.Set(kind+"_id", w.ID)
		}
		out = append(out, repair{Label: c.T("Give %s", m.giftWords(w.Type, w.ID, w.Count)), Href: v.Base + "/give?" + q.Encode()})
	}
	return out
}
