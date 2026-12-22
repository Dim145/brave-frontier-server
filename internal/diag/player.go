package diag

// What happened to a player, from what the server keeps.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
	"bfserver/internal/playeraccount"
)

// Complaint is what a player says.
type Complaint string

const (
	ComplaintAll         Complaint = "all"
	ComplaintMissingGift Complaint = "missing_gift"
	ComplaintLostUnit    Complaint = "lost_unit"
	ComplaintStuck       Complaint = "stuck"
	ComplaintCannotLogin Complaint = "cannot_login"
)

// Complaints lists the complaints, "all" first.
var Complaints = []Complaint{ComplaintAll, ComplaintMissingGift, ComplaintLostUnit, ComplaintStuck, ComplaintCannotLogin}

const (
	// playerCampaigns is how many campaigns are looked at.
	playerCampaigns = 20
	// oldFight: a battle open for this long is most likely a stuck one.
	oldFight = 3600
	// unitTraces is how many lost units are listed.
	unitTraces = 10
)

// PlayerQuery is a question about a player.
type PlayerQuery struct {
	Player    string // user_info.id
	Complaint Complaint
	// Unit: the species the player says they lost (0: none named).
	Unit int32
}

// PlayerFinding is a finding, with the complaint it answers.
type PlayerFinding struct {
	Complaint Complaint `json:"complaint"`
	Finding
}

// PlayerDiagnosis is what the server knows about the complaint. In each complaint, the finding
// that explains the most comes first.
type PlayerDiagnosis struct {
	Player    Ref             `json:"player"`
	Complaint Complaint       `json:"complaint"`
	At        Time            `json:"at"`
	Findings  []PlayerFinding `json:"findings"`
}

// PlayerDiagnose answers q at instant at; admincore.ErrNoPlayer if the player does not exist,
// ErrInput for an unknown complaint.
func (s *Service) PlayerDiagnose(ctx context.Context, q PlayerQuery, at time.Time) (PlayerDiagnosis, error) {
	if q.Complaint == "" {
		q.Complaint = ComplaintAll
	}
	out := PlayerDiagnosis{Complaint: q.Complaint, At: Time(at.Unix()), Findings: []PlayerFinding{}}
	name, err := s.cfg.Core.PlayerName(ctx, q.Player)
	if err != nil {
		return out, err
	}
	out.Player = Ref{q.Player, name}
	known := q.Complaint == ComplaintAll
	for _, c := range []struct {
		id Complaint
		fn func(context.Context, PlayerQuery, int64) ([]Finding, error)
	}{{ComplaintMissingGift, s.missingGift}, {ComplaintLostUnit, s.lostUnit}, {ComplaintStuck, s.stuck}, {ComplaintCannotLogin, s.cannotLogin}} {
		if q.Complaint != ComplaintAll && q.Complaint != c.id {
			continue
		}
		known = true
		list, err := c.fn(ctx, q, at.Unix())
		if err != nil {
			return out, err
		}
		sortFindings(list)
		for _, f := range list {
			f.Module = "players"
			out.Findings = append(out.Findings, PlayerFinding{c.id, f})
		}
	}
	if !known {
		return out, fmt.Errorf("complaint %q: %w", q.Complaint, ErrInput)
	}
	return out, nil
}

func playerPath(id, tab string) string {
	if tab != "" {
		tab = "/" + tab
	}
	return "/players/" + id + tab
}

// missReasons says why a campaign left the player out.
var missReasons = map[string]string{
	admincore.MissNotListed:   "it names other players",
	admincore.MissSandbox:     "the player is in Sandbox mode",
	admincore.MissCreatedLate: "the player joined after it started",
	admincore.MissLevel:       "the player's level is outside its bounds",
	admincore.MissInactive:    "the player had not played recently enough",
	admincore.MissNotAway:     "the player had played too recently",
	admincore.MissNotNew:      "the player registered too long ago",
	admincore.MissNoAccount:   "the player has no username account",
	admincore.MissRegistered:  "the player registered outside its dates",
}

func (s *Service) missingGift(ctx context.Context, q PlayerQuery, now int64) ([]Finding, error) {
	n, _, oldest, err := s.cfg.Core.WaitingGifts(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	var out []Finding
	if n > 0 {
		out = append(out, Finding{Code: "gift.box_waiting", Severity: Info, Facts: Facts{Count: n, Since: Time(oldest)},
			Text:   count(n, "gift") + " waiting in the Presents box, the oldest since " + stamp(oldest) + ". They never expire: the player has to open the box and claim them.",
			Action: &Action{"open_gifts", "See the gifts", playerPath(q.Player, "gifts")}})
	} else {
		out = append(out, Finding{Code: "gift.box_empty", Severity: Info, Text: "The Presents box holds nothing to claim.",
			Action: &Action{"send_gift", "Send a gift", playerPath(q.Player, "gifts")}})
	}
	list, err := s.cfg.Core.PlayerCampaigns(ctx, q.Player, playerCampaigns)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		id := itoa(c.ID)
		name := "Gift campaign " + quoted(c.Title, id)
		f := Finding{Severity: Info, Facts: Facts{ID: id, Name: c.Title, Since: Time(c.StartedAt)}}
		campaign := &Action{"open_campaign", "See the campaign", "/gifts/campaigns/" + id}
		send := &Action{"send_gift", "Send the gift by hand", playerPath(q.Player, "gifts")}
		switch {
		case c.Served && c.Unclaimed > 0:
			f.Code, f.Facts.At, f.Facts.Count, f.Facts.Total = "gift.waiting", Time(c.DeliveredAt), c.Unclaimed, c.Unclaimed+c.Claimed+c.Gone
			f.Text = name + " put its gifts in the box on " + stamp(c.DeliveredAt) + "; " + itoa(c.Unclaimed) + " of " + itoa(f.Facts.Total) + " not claimed yet."
			f.Action = &Action{"open_gifts", "See the gifts", playerPath(q.Player, "gifts")}
		case c.Served && c.Claimed > 0:
			f.Code, f.Facts.At, f.Facts.Count = "gift.claimed", Time(c.ClaimedAt), c.Claimed
			f.Text = name + ": the player claimed its gifts on " + stamp(c.ClaimedAt) + "."
			f.Action = campaign
		case c.Served:
			f.Code, f.Severity, f.Facts.At, f.Facts.Count = "gift.withdrawn", Soon, Time(c.DeliveredAt), c.Gone
			f.Text = name + " put its gifts in the box on " + stamp(c.DeliveredAt) + ", but they were withdrawn before the player claimed them."
			f.Action = send
		case c.State == admincore.CampaignCancelled:
			f.Code, f.Text, f.Action = "gift.cancelled", name+" was cancelled before it reached the player.", send
		case c.Miss != admincore.MissNone:
			f.Code, f.Facts.Reason = "gift.not_targeted", c.Miss
			f.Text, f.Action = name+" does not target this player: "+missReasons[c.Miss]+".", send
		case c.State == admincore.CampaignScheduled:
			f.Code, f.Facts.At = "gift.scheduled", Time(c.ScheduledAt)
			f.Text, f.Action = name+" targets this player and goes out on "+stamp(c.ScheduledAt)+".", campaign
		case c.State == admincore.CampaignFailed:
			f.Code, f.Severity, f.Facts.Message = "gift.not_delivered", Urgent, i18n.Decode(i18n.Source, c.Error)
			f.Text = name + " targets this player but stopped on an error before reaching them: " + f.Facts.Message
			f.Action = &Action{"retry_campaign", "Retry the campaign", "/gifts/campaigns/" + id}
		case c.State == admincore.CampaignRunning:
			f.Code, f.Text, f.Action = "gift.on_its_way", name+" targets this player and is being sent.", campaign
		default:
			// Done, not served, and today the target matches: it did not when it was sent.
			f.Code, f.Severity = "gift.missed", Soon
			f.Text = name + " would target this player today, but did not when it was sent: their level, activity or account has changed since."
			f.Action = send
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) lostUnit(ctx context.Context, q PlayerQuery, _ int64) ([]Finding, error) {
	core, cat := s.cfg.Core, s.cfg.Catalog()
	unit := func(id int64) string { return quoted(cat.UnitName(int32(id)), itoa(id)) }
	units := &Action{"open_units", "See the units", playerPath(q.Player, "units")}
	give := &Action{"give_unit", "Give the unit back", playerPath(q.Player, "units")}
	var out []Finding
	explained := false
	if q.Unit != 0 {
		owned, ever, err := core.UnitOwnership(ctx, q.Player, int64(q.Unit))
		if err != nil {
			return nil, err
		}
		f := Finding{Severity: Info, Facts: Facts{ID: itoa(q.Unit), Name: cat.UnitName(q.Unit), Count: owned}, Action: units}
		switch {
		case owned > 0:
			f.Code, f.Text, explained = "unit.owned", "The player has "+itoa(owned)+" × "+unit(int64(q.Unit))+".", true
		case ever:
			f.Code, f.Severity, f.Text = "unit.owned_before", Soon, "The player once had "+unit(int64(q.Unit))+" and has none now."
			f.Action = give
		default:
			f.Code, f.Text, explained = "unit.never_owned", "The player's collection has no trace of "+unit(int64(q.Unit))+": they never had it.", true
		}
		out = append(out, f)
	}
	traces, err := core.UnitTraces(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	shown := 0
	for _, t := range traces {
		if q.Unit != 0 && t.UnitID != int64(q.Unit) || shown == unitTraces {
			continue
		}
		shown++
		explained = true
		f := Finding{Severity: Soon, Facts: Facts{ID: itoa(t.UnitID), Name: cat.UnitName(int32(t.UnitID)), Count: t.Level, At: Time(t.At), Message: t.Reason, Reason: t.Source}, Action: give}
		if t.Source == "shop" {
			f.Code = "unit.paid_to_shop"
			f.Text = unit(t.UnitID) + ", level " + itoa(t.Level) + ", paid for shop purchase " + itoa(t.Purchase) + " on " + stamp(t.At) + "."
			f.Action = &Action{"open_purchase", "See the purchase", "/shop/purchases/" + itoa(t.Purchase)}
		} else {
			f.Code = "unit.deleted_by_admin"
			f.Text = unit(t.UnitID) + ", level " + itoa(t.Level) + ", was deleted from the admin on " + stamp(t.At) + "."
		}
		out = append(out, f)
	}
	_, inBox, _, err := core.WaitingGifts(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	if inBox > 0 {
		out = append(out, Finding{Code: "unit.in_presents", Severity: Info, Facts: Facts{Count: inBox},
			Text:   count(inBox, "gift") + " in the Presents box hold units the player has not claimed.",
			Action: &Action{"open_gifts", "See the gifts", playerPath(q.Player, "gifts")}})
	}
	n, slots, err := core.UnitCount(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	if n >= slots {
		out = append(out, Finding{Code: "unit.box_full", Severity: Soon, Facts: Facts{Count: n, Total: slots}, Action: units,
			Text: "The unit box is full (" + itoa(n) + " of " + itoa(slots) + ")."})
	}
	if !explained {
		out = append(out, Finding{Code: "unit.no_trace", Severity: Info, Action: units,
			Text: "The server keeps no trace of the units a player sells, fuses or evolves: a unit lost that way cannot be told apart nor dated. " +
				"It only keeps the deletions made from the admin and the units paid to the shop, and there is none here."})
	}
	return out, nil
}

func (s *Service) stuck(ctx context.Context, q PlayerQuery, now int64) ([]Finding, error) {
	fight, err := s.cfg.Core.PlayerOpenFight(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	act, err := s.cfg.Core.PlayerActivity(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	dev, _, err := s.cfg.Core.PlayerDevices(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	end := &Action{"end_session", "End the session", playerPath(q.Player, "account")}
	var out []Finding
	if fight.Mission != 0 {
		mission := quoted(s.cfg.Catalog().MissionName(int32(fight.Mission)), itoa(fight.Mission))
		f := Finding{Code: "fight.open", Severity: Info, Facts: Facts{ID: itoa(fight.Mission), Name: s.cfg.Catalog().MissionName(int32(fight.Mission)), Since: Time(fight.StartedAt)},
			Text: "A battle is in progress in " + mission + ", for an unknown time.", Action: end}
		if fight.StartedAt > 0 {
			f.Text = "A battle is in progress in " + mission + " for " + span(now-fight.StartedAt) + "."
			if now-fight.StartedAt >= oldFight {
				f.Code, f.Severity = "fight.stale", Soon
			}
		}
		f.Text += " The next battle the player starts replaces it; if the game is frozen, ending the session makes it log in again."
		out = append(out, f)
	} else {
		out = append(out, Finding{Code: "fight.none", Severity: Info, Text: "No battle is in progress.", Action: end})
	}
	switch {
	case dev == nil || !dev.SessionOpen:
		out = append(out, Finding{Code: "session.none", Severity: Info, Facts: Facts{At: Time(act.Last())},
			Text:   "The player has no open session: the next start of the game logs them in afresh.",
			Action: &Action{"open_account", "See the account", playerPath(q.Player, "account")}})
	default:
		f := Finding{Code: "session.open", Severity: Info, Facts: Facts{At: Time(act.LastSeen), Since: Time(act.LastLogin)}, Action: end,
			Text: "A session is open; the server has seen no request from it since it started."}
		if act.LastSeen > 0 {
			f.Text = "A session is open; its last request came on " + stamp(act.LastSeen) + "."
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) cannotLogin(ctx context.Context, q PlayerQuery, now int64) ([]Finding, error) {
	core := s.cfg.Core
	act, err := core.PlayerActivity(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	dev, moves, err := core.PlayerDevices(ctx, q.Player)
	if err != nil {
		return nil, err
	}
	tab := playerPath(q.Player, "account")
	account := &Action{"open_account", "See the account", tab}
	var out []Finding
	acc, err := core.PlayerAccount(ctx, q.Player)
	switch {
	case errors.Is(err, admincore.ErrNoAccount):
		out = append(out, Finding{Code: "account.none", Severity: Info, Action: account,
			Text: "The player has no username account: only the device that created the player can log in, or a transfer code."})
	case err != nil:
		return nil, err
	case acc.LockedUntil > now:
		out = append(out, Finding{Code: "account.locked", Severity: Urgent, Facts: Facts{Count: acc.FailedAttempts, Total: playeraccount.MaxFailedPasswords, Until: Time(acc.LockedUntil)},
			Text:   "The account is locked until " + stamp(acc.LockedUntil) + " after too many wrong passwords. A new password unlocks it.",
			Action: &Action{"set_password", "Set a new password", tab}})
	case acc.FailedAttempts > 0:
		out = append(out, Finding{Code: "account.wrong_password", Severity: Soon, Facts: Facts{Count: acc.FailedAttempts, Total: playeraccount.MaxFailedPasswords},
			Text:   count(acc.FailedAttempts, "wrong password") + " since the last good one; the account locks at " + itoa(playeraccount.MaxFailedPasswords) + ".",
			Action: &Action{"set_password", "Set a new password", tab}})
	default:
		out = append(out, Finding{Code: "account.ok", Severity: Info, Facts: Facts{At: Time(acc.LastCheckOkAt)}, Action: account,
			Text: "The username account is not locked and has no failed attempt."})
	}
	switch {
	case dev == nil:
		out = append(out, Finding{Code: "device.none", Severity: Urgent, Action: account,
			Text: "No device is bound to the player: they must log in with their username, or with a transfer code."})
	case dev.UnboundAt > 0:
		out = append(out, Finding{Code: "device.unbound", Severity: Soon, Facts: Facts{At: Time(dev.UnboundAt)}, Action: account,
			Text: "The device was unbound from the player on " + stamp(dev.UnboundAt) + "."})
	}
	if len(moves) > 0 {
		m := moves[0]
		f := Finding{Code: "device.arrived", Severity: Info, Facts: Facts{Reason: strings.TrimSpace(m.Via), At: Time(m.At), Count: int64(len(moves))}, Action: account,
			Text: "The player was moved to the phone they use now on " + stamp(m.At) + ": the former one no longer opens this player."}
		if !m.Incoming {
			f.Code, f.Severity = "device.left", Soon
			f.Text = "The phone that opened this player went over to another one on " + stamp(m.At) + "."
		}
		out = append(out, f)
	}
	if last := act.Last(); last > 0 {
		out = append(out, Finding{Code: "login.last", Severity: Info, Facts: Facts{At: Time(last)}, Action: account,
			Text: "The player was last seen on " + stamp(last) + "."})
	} else {
		out = append(out, Finding{Code: "login.never", Severity: Info, Action: account, Text: "The server has no login on record for this player."})
	}
	return out, nil
}
