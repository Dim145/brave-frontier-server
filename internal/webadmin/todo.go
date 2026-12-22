package webadmin

// The queue "what needs an action now" (internal/diag, docs/web/diagnostics.md) in the admin: the
// numbers of the menu and the "To do" list of the home page, both from the same reading, kept a
// few seconds. Each finding is written from its code and its facts, never from its English text,
// which only stands in for a code this file does not know.

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// todoWait is the longest the home page waits for the checks; the other pages wait pendingWait.
const todoWait = 3 * time.Second

// todoQueue holds the queue, read with and without the administrator accounts.
type todoQueue struct{ full, public *lastRead[diag.Todo] }

func newTodoQueue(read func(context.Context, diag.TodoOptions) diag.Todo, log *slog.Logger) todoQueue {
	if read == nil {
		return todoQueue{}
	}
	one := func(o diag.TodoOptions) *lastRead[diag.Todo] {
		return &lastRead[diag.Todo]{what: "to do", log: log, read: func(ctx context.Context) diag.Todo { return read(ctx, o) }}
	}
	return todoQueue{one(diag.TodoOptions{}), one(diag.TodoOptions{WithoutAccounts: true, WithoutRequests: true})}
}

// of returns the queue an account may read; nil without a source.
func (q todoQueue) of(c *Ctx) *lastRead[diag.Todo] {
	if c.Account != nil && c.Account.Can(adminauth.PermAccounts) {
		return q.full
	}
	return q.public
}

// dropStates makes the next page read the pending changes and the queue again.
func (s *Server) dropStates() {
	s.pending.drop()
	s.firstSteps.drop()
	if s.todo.full != nil {
		s.todo.full.drop()
		s.todo.public.drop()
	}
}

// todoBadges is the BadgeSource of the queue: the number of things that wait, by path of menu
// entry. What is only good to know does not count, nor does the pending restart, counted by its
// own files (badges, pending.go).
func (s *Server) todoBadges(ctx context.Context, c *Ctx) map[string]int {
	out := map[string]int{}
	entries := s.tasks()
	for _, f := range s.todo.of(c).get(ctx).Items {
		if f.Severity == diag.Info || f.Action == nil || f.Code == "overlay.restart_pending" {
			continue
		}
		if e := entryOf(entries, f.Action.Path); e != "" {
			out[e]++
		}
	}
	return out
}

// entryOf returns the path of the menu entry with a line of its own that holds path, or "".
func entryOf(entries []TaskEntry, path string) string {
	hrefs := make([]string, len(entries))
	for i, e := range entries {
		hrefs[i] = e.Path
	}
	at := closest(path, hrefs)
	for hops := 0; at != "" && hops < 3; hops++ {
		up := ""
		for _, e := range entries {
			if e.Path == at && e.Under == "" {
				return at
			} else if e.Path == at {
				up = e.Under
			}
		}
		at = up
	}
	return ""
}

// canOpen reports whether the account may open a page and the menu entry that holds it.
func canOpen(c *Ctx, entries []TaskEntry, path string) bool {
	if !c.Opens(path) {
		return false
	}
	hrefs := make([]string, len(entries))
	for i, e := range entries {
		hrefs[i] = e.Path
	}
	at := closest(path, hrefs)
	for _, e := range entries {
		if e.Path == at && c.Account != nil && c.Account.Can(e.Perm) {
			return true
		}
	}
	return at == ""
}

// ---- Dates in a sentence ------------------------------------------------------------------

// shortDays are the days of the week, Sunday first (time.Weekday).
var shortDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

// day writes a day in server time: "Mon 28 Dec".
func (c *Ctx) day(unix int64) string {
	t := gme.GameTime(unix)
	return c.Text(shortDays[t.Weekday()]) + " " + i18n.DayMonth(t).In(c.lang())
}

// moment writes a day and a time in server time: "Mon 28 Dec at 00:00".
func (c *Ctx) moment(unix int64) string {
	return c.T("%s at %s##day, time", c.day(unix), gme.GameTime(unix).Format("15:04"))
}

// lastMoment writes the end of a period; a period that ends at midnight ends the day before.
func (c *Ctx) lastMoment(end int64) string {
	if gme.GameTime(end).Format("15:04") == "00:00" {
		return c.T("until %s at midnight", c.day(end-1))
	}
	return c.T("until %s", c.moment(end))
}

// ---- Findings -----------------------------------------------------------------------------

// todoIcons are the icons of the rows, by admin module.
var todoIcons = map[string]string{"overlay": "layers", "gates": "sparkles", "events": "party-popper", "gifts": "gift",
	"login-calendar": "calendar-check", "backups": "history", "operations": "image", "notifications": "smartphone", "shop": "gem", "workshop": "pencil", "missions": "swords", "accounts": "shield-user", "challenges": "trophy", "guild-raids": "swords"}

// todoActions are the buttons, by diag.Action.ID ("retry_campaign" carries a number).
var todoActions = map[string]i18n.Msg{
	"restart_server":         tr.N("Go live"),
	"choose_hunter_event":    tr.N("Choose an event"),
	"edit_hunter_rewards":    tr.N("See the rewards"),
	"close_raid_rooms":       tr.N("Close them##raid rooms"),
	"open_guild_raids":       tr.N("See the seasons"),
	"answer_restart_request": tr.N("Answer the request"),
	"open_overlay":           tr.N("See the changes"),
	"open_overlay_file":      tr.N("Fix the file"),
	"open_scheduled_changes": tr.N("See the scheduled changes"),
	"edit_rotation":          tr.N("Fill the rotation"),
	"edit_gate":              tr.N("Fix the gate"),
	"choose_gate_image":      tr.N("Choose an image"),
	"edit_ticket":            tr.N("Choose its gate"),
	"edit_events":            tr.N("Plan an event"),
	"open_campaign":          tr.N("See the campaign"),
	"schedule_campaign":      tr.N("Schedule it"),
	"extend_login_calendar":  tr.N("Extend the calendar"),
	"open_offer":             tr.N("See the offer"),
	"edit_offer":             tr.N("Fix the offer"),
	"open_category":          tr.N("Open the section"),
	"fix_draft":              tr.N("Fix the draft"),
	"publish_drafts":         tr.N("Read and publish"),
	"open_backups":           tr.N("See the backups"),
	"open_missing_files":     tr.N("See the files"),
	"open_notifications":     tr.N("See the notifications"),
	"open_accounts":          tr.N("Review the accounts"),
	"fix_rule":               tr.N("Fix the rule"),
	"fix_theme":              tr.N("Choose the pictures"),
}

// todoChecks name the checks, by diag.Unchecked.Check, in the order they run.
var todoChecks = []struct {
	id   string
	name i18n.Msg
}{
	{"overlay", tr.N("files waiting for a restart##check")}, {"scheduled_changes", tr.N("scheduled changes##check")},
	{"gates", tr.N("featured gates##check")}, {"tickets", tr.N("summon tickets##check")}, {"events", tr.N("events##check")}, {"campaigns", tr.N("gift campaigns##check")},
	{"shop", tr.N("shop offers##check")}, {"workshop", tr.N("content drafts##check")},
	{"login_calendar", tr.N("login calendar##check")}, {"backups", tr.N("backups##check")}, {"missing_files", tr.N("game files##check")},
	{"restart_requests", tr.N("restart requests##check")}, {"push", tr.N("notifications##check")}, {"rules", tr.N("opening rules##check")}, {"themes", tr.N("seasonal themes##check")}, {"challenges", tr.N("challenge modes##check")}, {"accounts", tr.N("admin accounts##check")},
}

// checkNames splits the names of the checks between those that ran and those that could not.
func checkNames(c *Ctx, q diag.Todo) (ran, failed string) {
	missed := map[string]bool{}
	for _, u := range q.Unchecked {
		missed[u.Check] = true
	}
	var ok, ko []string
	for _, k := range todoChecks {
		switch {
		case missed[k.id]:
			ko = append(ko, c.Text(k.name))
			delete(missed, k.id)
		case (k.id != "accounts" && k.id != "restart_requests") || c.Account.Can(adminauth.PermAccounts):
			ok = append(ok, c.Text(k.name))
		}
	}
	for _, u := range q.Unchecked { // a check this file does not know
		if missed[u.Check] {
			ko = append(ko, u.Check)
		}
	}
	return strings.Join(ok, ", "), strings.Join(ko, ", ")
}

// todoRow writes a finding in the language of the request; false: unknown code, shown with its
// English text.
func todoRow(c *Ctx, f diag.Finding, now int64) (web.Todo, bool) {
	r := web.Todo{Severity: string(f.Severity), Icon: todoIcons[f.Module]}
	x := f.Facts
	name := x.Name
	if name == "" {
		name = "#" + x.ID
	}
	if a := f.Action; a != nil {
		r.Href = a.Path
		if m, ok := todoActions[a.ID]; ok {
			r.Action = c.Text(m)
		} else if a.ID == "retry_campaign" {
			r.Action = tr.Plural(c.lang(), int(x.Count), "Retry for %d player", "Retry for %d players", x.Count)
		} else {
			r.Action = a.Label
		}
	}
	if f.Code == "backup.failed" || f.Code == "backup.late" {
		r.Action = c.T("Back up now")
	}
	planned := func() string {
		if x.At == 0 {
			return ""
		}
		return c.T("planned for %s", c.moment(int64(x.At)))
	}
	switch f.Code {
	case "overlay.restart_pending":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d change waits for a restart", "%d changes wait for a restart", x.Count)
		r.Why = c.T("Saved, but not in the game yet.")
		r.When = c.T("whenever you like")
		if x.Reason == "restart_by_hand" {
			r.Why = c.T("Saved, but not in the game yet. The admin may not restart this server: do it from its host.")
		}
	case "overlay.restart_requested":
		r.What = c.T("%s asks you to put changes live", name)
		r.Why = c.T("This account cannot restart the server.")
		if x.Message != "" {
			r.Why = c.T("Their note: \"%s\"", x.Message)
		}
		if x.Since != 0 {
			r.When = c.T("asked %s", c.moment(int64(x.Since)))
		}
	case "overlay.file_refused":
		r.What = c.T("The server rejects a file: %s", x.ID)
		r.Why = c.T("Players keep its previous content.")
		r.When = c.T("now##todo")
	case "overlay.schedule_late":
		r.What = c.T("The change \"%s\" was not made", name)
		r.Why = c.T("Its time has passed and its files were not written.")
		r.When = planned()
	case "overlay.schedule_failed":
		r.What = c.T("The change \"%s\" failed", name)
		r.Why = c.T("Its files were not written. The list of scheduled changes gives the reason.")
		r.When = planned()
	case "gates.no_featured":
		r.What = c.T("No gate is featured, this week or later")
		r.Why = c.T("The rotation has no gate the server can use.")
		r.When = c.T("now##todo")
	case "gate.broken", "gate.no_tile_image", "gate.pool_empty", "gate.pool_broken":
		switch f.Code {
		case "gate.broken":
			r.What = c.T("The featured gate \"%s\" does not exist", name)
			r.Why = c.T("The rotation names it, but the game has no such gate.")
		case "gate.no_tile_image":
			r.What = c.T("The gate \"%s\" has no tile image", name)
			r.Why = c.T("Players will not see its artwork in the list of gates.")
		case "gate.pool_empty":
			r.What = c.T("The gate \"%s\" gives no unit", name)
			r.Why = c.T("Nobody can summon there.")
		default:
			r.What = c.T("The gate \"%s\" gives units the game does not know", name)
			var units []string
			for i, u := range x.Items {
				if i == 3 {
					units = append(units, "…")
					break
				}
				if u.Name != "" {
					units = append(units, u.Name)
				} else {
					units = append(units, "#"+u.ID)
				}
			}
			r.Why = c.T("To replace in its pool: %s.", strings.Join(units, ", "))
		}
		if int64(x.At) > now {
			r.When = c.T("before %s", c.moment(int64(x.At)))
		} else {
			r.When = c.T("already featured")
		}
	case "ticket.no_gate":
		r.What = c.T("The summon ticket \"%s\" opens nothing", name)
		r.Why = tr.Plural(c.lang(), int(x.Count), "The game does not have its gate. %d player holds it.", "The game does not have its gate. %d players hold it.", x.Count)
		r.When = c.T("now##todo")
	case "events.none_planned":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d week without an event", "%d weeks without an event", x.Count)
		r.Why = c.T("Out of the next %d. No mission pays an event token then.", x.Total)
		r.When = c.T("from %s", c.day(int64(x.At)))
	case "gift.send_failed":
		r.What = c.T("The gift campaign \"%s\" stopped on an error", name)
		r.Why = tr.Plural(c.lang(), int(x.Count), "%d player out of %d got nothing.", "%d players out of %d got nothing.", x.Count, x.Total)
		if x.Reason == "series_stopped" {
			r.Why += " " + c.T("The series stays stopped until you retry.")
		}
		if x.Since != 0 {
			r.When = c.T("stopped %s", c.moment(int64(x.Since)))
		}
	case "gift.late":
		r.What = c.T("The gift campaign \"%s\" has not started", name)
		r.Why = c.T("Its time has passed and nobody was served.")
		r.When = planned()
	case "gift.stalled":
		r.What = c.T("The gift campaign \"%s\" is stuck", name)
		r.Why = tr.Plural(c.lang(), int(x.Count), "%d player out of %d still waits.", "%d players out of %d still wait.", x.Count, x.Total)
		if x.Since != 0 {
			r.When = c.T("nothing sent since %s", c.moment(int64(x.Since)))
		}
	case "gift.draft_not_scheduled":
		r.What = c.T("The gift campaign \"%s\" is still a draft", name)
		r.Why = c.T("It has a date, but will not go out until you schedule it.")
		if x.Reason == "date_passed" {
			r.Why = c.T("Its date has passed: it did not go out.")
		}
		r.When = planned()
	case "shop.offer_invalid":
		r.What = c.T("The offer \"%s\" cannot be sold any more", name)
		r.Why = c.T("The game does not know its content, or its settings are out of bounds.")
	case "shop.offer_free":
		r.What = c.T("The offer \"%s\" is free, without a limit", name)
		r.Why = c.T("Any player can take it again and again.")
	case "shop.offer_profit":
		r.What = c.T("The offer \"%s\" gives back more than it costs", name)
		r.Why = c.T("Players gain at each purchase, and nothing limits them.")
	case "shop.offer_hidden":
		r.What = c.T("Nobody sees the offer \"%s\"", name)
		r.Why = c.T("It is on sale, but its section of the shop is closed.")
	case "shop.offer_no_image":
		r.What = c.T("The offer \"%s\" has no image in the game", name)
		r.Why = c.T("The Shop menu asks for a file the game does not have.")
	case "shop.offer_sold_out":
		r.What = c.T("The offer \"%s\" is sold out", name)
		r.Why = tr.Plural(c.lang(), int(x.Total), "The only copy is sold.", "The %d copies are sold.", x.Total)
	case "shop.draft_not_on_sale":
		r.What = c.T("The offer \"%s\" is still a draft", name)
		r.Why = c.T("Its sale has begun, but you have not put it on sale.")
		r.When = c.lastMoment(int64(x.Until))
	case "workshop.draft_problem":
		r.What = c.T("The draft \"%s\" cannot be published", name)
		r.Why = c.T("The trial startup refuses it: its page says what to correct.")
	case "workshop.ready":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d creation is ready to publish", "%d creations are ready to publish", x.Count)
		r.Why = c.T("Players will not see it until you publish.")
	case "login.calendar_finished":
		r.What = tr.Plural(c.lang(), int(x.Count), "The login calendar is over for %d player", "The login calendar is over for %d players", x.Count)
		r.Why = c.T("After day %d, the last one, signing in gives nothing more.", x.Total)
		r.When = c.T("now##todo")
	case "backup.failed":
		r.What = c.T("The last backup failed")
		r.Why = c.T("No backup has ever succeeded.")
		if x.Since != 0 {
			r.Why = c.T("The last good one dates from %s.", c.moment(int64(x.Since)))
		}
		if x.At != 0 {
			r.When = c.moment(int64(x.At))
		}
	case "backup.late":
		r.What = c.T("No recent backup")
		r.Why = c.T("Backups are on, but none has succeeded yet.")
		if x.Since != 0 {
			r.Why = c.T("The last good one dates from %s.", c.moment(int64(x.Since)))
		}
		r.When = c.T("today##todo")
	case "backup.agent_silent":
		r.What = c.T("The backup agent does not answer")
		r.Why = c.T("No backup will run until it is back.")
		if x.Since != 0 {
			r.When = c.T("last seen %s", c.moment(int64(x.Since)))
		}
	case "files.missing":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d game file is missing", "%d game files are missing", x.Count)
		r.Why = c.T("Phones asked for them and the server does not have them.")
	case "push.unreachable":
		r.What = c.T("The notification relay does not answer")
		r.Why = c.T("Phones get no notification.")
		r.When = c.T("now##todo")
	case "announce.push_failed":
		r.What = c.T("The notification of the announcement \"%s\" did not go out", x.Name)
		switch x.Reason {
		case "off":
			r.Why = c.T("The notifications are off on this server.")
		case "late":
			r.Why = c.T("The server was stopped at that time.")
		default:
			r.Why = c.T("The server stopped while it was sending: some players may have got it.")
		}
		r.When = c.moment(int64(x.At))
	case "rules.target_missing", "rules.dropped":
		r.What = c.T("The server ignores the opening rule \"%s\"", x.ID)
		r.Why = c.T("What it names follows no hours: the rule cannot be read.")
		if f.Code == "rules.target_missing" {
			r.Why = c.T("It names something the game does not have.")
		}
	case "rules.never_opens":
		r.What = c.T("Nobody can ever enter \"%s\"", name)
		r.Why = c.T("Its opening hours never come together with what else closes it.")
	case "rules.contradiction":
		r.What = c.T("The hours of \"%s\" have no effect", name)
		r.Why = c.T("Another rule keeps it open all along.")
	case "theme.file_missing", "theme.no_picture":
		r.What = tr.Plural(c.lang(), int(x.Count), "The theme \"%s\" lacks %d picture", "The theme \"%s\" lacks %d pictures", name, x.Count)
		r.Why = c.T("The server does not have it: the game keeps its own there.")
		if f.Code == "theme.no_picture" {
			r.What = c.T("The theme \"%s\" would change nothing", name)
			r.Why = c.T("It is planned, but the server has none of its pictures.")
		}
		r.When = c.T("already in the game")
		if x.At != 0 {
			r.When = c.T("before %s", c.moment(int64(x.At)))
		}
	case "admin.default_account":
		r.What = c.T("The account of the first startup is still active")
		r.Why = c.T("One account per person tells who did what.")
		if x.Reason == "temporary_password" {
			r.What = c.T("The account of the first startup keeps its temporary password")
			r.Why = c.T("Nobody has changed it since the server was installed.")
		}
	case "hunter.none":
		r.What = c.T("No Frontier Hunter is running")
		r.Why = c.T("The table of events is empty: players find the mode closed.")
	case "hunter.no_rewards":
		r.What = c.T("The Frontier Hunter in progress pays nothing")
		r.Why = c.T("No reward is written for its ranking: the best hunters will get nothing on Monday.")
	case "hunter.reward_unknown":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d reward of the Frontier Hunter does not exist in the game", "%d rewards of the Frontier Hunter do not exist in the game", x.Count)
		r.Why = c.T("The players who win it may get nothing, or a broken gift.")
	case "raids.rooms_abandoned":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d raid room was abandoned", "%d raid rooms were abandoned", x.Count)
		r.Why = c.T("Nobody comes back to it, and the game never closes it by itself.")
	case "guildraid.mode_off":
		r.What = tr.Plural(c.lang(), int(x.Count), "%d guild raid season is planned, but the mode is off", "%d guild raid seasons are planned, but the mode is off", x.Count)
		r.Why = c.T("Nobody can enter until the mode is turned on where the server is hosted (BF_GUILD_RAID).")
		r.When = c.T("before %s", c.moment(int64(x.At)))
	case "guildraid.no_data":
		r.What = c.T("The guild raids have no data")
		r.Why = c.T("The server has not read server/guild_raid.json: nobody can play.")
		r.When = c.T("now##todo")
	case "guildraid.overlap":
		r.What = c.T("Guild raid seasons %s and %s run at the same time", x.Name, x.ID)
		r.Why = c.T("Only the one that starts last is played: the other one is cut off.")
		r.When = c.T("before %s", c.moment(int64(x.At)))
	default:
		r.What = f.Text
		return r, false
	}
	return r, true
}
