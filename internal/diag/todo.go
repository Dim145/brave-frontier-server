package diag

// The queue "what needs an action now", for the whole server.

import (
	"context"
	"errors"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

const (
	// lateAfter: a campaign or a change whose time has passed by more than this was not taken by
	// its scheduler (both run every 30 seconds).
	lateAfter = 5 * 60
	// stalledAfter: a campaign being sent that has served nobody for this long has stopped.
	stalledAfter = 15 * 60
	// planWeeks is how many weeks ahead the rotations are looked at, this one included.
	planWeeks = 5
	// pushCheckEvery bounds the calls to the push relay; pushTimeout is how long one may take.
	pushCheckEvery = time.Minute
	pushTimeout    = 1500 * time.Millisecond
)

// Todo is what needs an action, the most pressing first.
type Todo struct {
	At     Time      `json:"at"`
	Items  []Finding `json:"items"`
	Urgent int       `json:"urgent"`
	Soon   int       `json:"soon"`
	Info   int       `json:"info"`
	// Unchecked: the checks that could not run; the queue says nothing about them.
	Unchecked []Unchecked `json:"unchecked,omitempty"`
}

// TodoOptions narrows the queue.
type TodoOptions struct {
	// WithoutAccounts leaves the administrator accounts unread (MCP server, or a reader without
	// the right to see them).
	WithoutAccounts bool
	// WithoutRequests leaves out the restart requests (a reader who cannot answer them).
	WithoutRequests bool
}

// errOff: the check has nothing to look at on this server (feature off).
var errOff = errors.New("off")

// Todo returns the queue at instant at.
func (s *Service) Todo(ctx context.Context, at time.Time, o TodoOptions) Todo {
	out := Todo{At: Time(at.Unix()), Items: []Finding{}}
	checks := []struct {
		id string
		fn func(context.Context, int64) ([]Finding, error)
	}{{"overlay", s.todoOverlay}, {"restart_requests", s.todoRestartRequests}, {"scheduled_changes", s.todoScheduled}, {"gates", s.todoGates}, {"tickets", s.todoTickets}, {"events", s.todoEvents},
		{"campaigns", s.todoCampaigns}, {"shop", s.todoShop}, {"workshop", s.todoWorkshop}, {"login_calendar", s.todoLogin}, {"backups", s.todoBackups},
		{"missing_files", s.todoFiles}, {"push", s.todoPush}, {"announcements", s.todoAnnounce}, {"challenges", s.todoChallenges}, {"themes", s.todoThemes}, {"rules", s.todoRules}, {"accounts", s.todoAccounts}}
	for _, c := range checks {
		if (c.id == "accounts" && o.WithoutAccounts) || (c.id == "restart_requests" && o.WithoutRequests) {
			continue
		}
		items, err := c.fn(ctx, at.Unix())
		out.Items = append(out.Items, items...)
		if err != nil && !errors.Is(err, errOff) {
			s.cfg.Log.Warn("diagnostics: check failed", "check", c.id, "error", err)
			out.Unchecked = append(out.Unchecked, Unchecked{c.id, "the check failed (details in the server log)"})
		}
	}
	sortFindings(out.Items)
	for _, f := range out.Items {
		switch f.Severity {
		case Urgent:
			out.Urgent++
		case Soon:
			out.Soon++
		default:
			out.Info++
		}
	}
	return out
}

func (s *Service) todoOverlay(ctx context.Context, _ int64) ([]Finding, error) {
	o := s.overlay()
	if o == nil {
		return nil, errOff
	}
	sum, err := o.Summary(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	if n := int64(len(sum.Pending)); n > 0 {
		f := Finding{Code: "overlay.restart_pending", Severity: Soon, Module: "overlay", Facts: Facts{Count: n, Paths: sum.Pending},
			Text:   count(n, "changed file") + " will reach the game only after a restart of the server: " + listed(sum.Pending) + ".",
			Action: &Action{"restart_server", "Put into service", "/restart"}}
		if !sum.RestartEnabled {
			f.Facts.Reason = "restart_by_hand"
			f.Text += " The admin may not restart this server: restart it from its host."
			f.Action = &Action{"open_overlay", "See the changes", "/overlay"}
		}
		out = append(out, f)
	}
	for _, p := range sum.Refused {
		out = append(out, Finding{Code: "overlay.file_refused", Severity: Urgent, Module: "overlay", Facts: Facts{ID: p, Paths: []string{p}},
			Text:   "The server rejects " + p + ": players keep the previous content.",
			Action: &Action{"open_overlay_file", "Fix the file", "/overlay/file/" + p}})
	}
	return out, nil
}

func (s *Service) todoScheduled(ctx context.Context, now int64) ([]Finding, error) {
	o := s.overlay()
	if o == nil {
		return nil, errOff
	}
	list, err := o.ScheduledUpcoming(ctx, time.Unix(now-lateAfter, 0))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, c := range list {
		f := Finding{Code: "overlay.schedule_late", Severity: Urgent, Module: "overlay",
			Facts:  Facts{ID: itoa(c.ID), Name: c.Title(), At: Time(c.At), Paths: c.Paths},
			Text:   "The change " + quoted(c.Title(), itoa(c.ID)) + " was planned for " + stamp(c.At) + " and has not been written.",
			Action: &Action{"open_scheduled_changes", "See the scheduled changes", "/overlay/scheduled"}}
		if c.State == overlay.ScheduleFailed {
			why := c.ErrorMsg().String()
			f.Code, f.Facts.Message = "overlay.schedule_failed", why
			f.Text = "The change " + quoted(c.Title(), itoa(c.ID)) + " planned for " + stamp(c.At) + " was not written: " + why
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Service) todoGates(_ context.Context, now int64) ([]Finding, error) {
	set, err := s.gates()
	if err != nil {
		return nil, err
	}
	week := gme.GameWeekAt(now)
	weeks, ok := set.weeks(week, planWeeks)
	if !ok {
		return []Finding{{Code: "gates.no_featured", Severity: Soon, Module: "gates", Facts: Facts{At: Time(now), Count: planWeeks},
			Text:   "No gate is featured this week nor in the coming ones: the rotation has no usable gate.",
			Action: &Action{"edit_rotation", "Fill the rotation", "/rotation"}}}, nil
	}
	var out []Finding
	seen := map[uint32]bool{}
	for i, gates := range weeks[:2] {
		starts := gme.GameWeekStart(week + int64(i))
		when := "this week"
		if i == 1 {
			when = "from " + stamp(starts)
		}
		for _, id := range gates {
			if seen[id] {
				continue
			}
			seen[id] = true
			g, known := set.byID[id]
			facts := Facts{ID: itoa(id), Name: g.name, At: Time(starts), Until: Time(gme.GameWeekStart(week + int64(i) + 1))}
			name := "Gate " + quoted(g.name, itoa(id))
			open := &Action{"edit_gate", "Fix the gate", "/gates/" + itoa(id)}
			if !known || !g.sold {
				facts.Reason = "unknown_gate"
				out = append(out, Finding{Code: "gate.broken", Severity: Urgent, Module: "gates", Facts: facts, Action: open,
					Text: name + " is featured " + when + " but the game has no such gate."})
				continue
			}
			for _, c := range []Check{s.checkImage(g), s.checkPool(g), s.checkUnits(g)} {
				if c.State != CheckFailed {
					continue
				}
				f := Finding{Severity: Urgent, Module: "gates", Facts: facts, Action: open}
				f.Facts.Count, f.Facts.Items, f.Facts.Paths = c.Facts.Count, c.Facts.Items, c.Facts.Paths
				switch c.Code {
				case PointImage:
					f.Code = "gate.no_tile_image"
					f.Text = name + " is featured " + when + " without its tile image: players will not see its artwork."
					f.Action = &Action{"choose_gate_image", "Choose an image", "/gates/" + itoa(id)}
				case PointPool:
					f.Code = "gate.pool_empty"
					f.Text = name + " is featured " + when + " but gives no unit: nobody can summon there."
				default:
					f.Code = "gate.pool_broken"
					f.Text = name + " is featured " + when + " and its pool has units the game cannot show: " + c.Text
				}
				out = append(out, f)
			}
		}
	}
	return out, nil
}

func (s *Service) todoEvents(_ context.Context, now int64) ([]Finding, error) {
	week := gme.GameWeekAt(now)
	missing := make([]int64, 0, planWeeks)
	if o := s.overlay(); o != nil {
		st, err := o.EventRotation()
		if err != nil {
			return nil, err
		}
		weeks, ok := overlay.EventWeeks(st.Rotation, week, planWeeks)
		for i := int64(0); i < planWeeks; i++ {
			if !ok || int(i) >= len(weeks) || weeks[i].Token == 0 {
				missing = append(missing, week+i)
			}
		}
	} else {
		cat := s.cfg.Catalog()
		for i := int64(0); i < planWeeks; i++ {
			if cat.Week(time.Unix(gme.GameWeekStart(week+i)+3600, 0)).Event == nil {
				missing = append(missing, week+i)
			}
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	first := gme.GameWeekStart(missing[0])
	severity := Soon
	if missing[0] > week+1 {
		severity = Info
	}
	return []Finding{{Code: "events.none_planned", Severity: severity, Module: "events", Facts: Facts{Count: int64(len(missing)), Total: planWeeks, At: Time(first)},
		Text:   "No event is planned for " + count(int64(len(missing)), "week") + " of the next " + itoa(planWeeks) + ", the first one from " + stamp(first) + ".",
		Action: &Action{"edit_events", "Plan an event", "/events"}}}, nil
}

func (s *Service) todoCampaigns(ctx context.Context, now int64) ([]Finding, error) {
	list, err := s.cfg.Core.OpenCampaigns(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, c := range list {
		f, err := s.campaignTrouble(ctx, c, now)
		if err != nil {
			return out, err
		}
		if f != nil {
			out = append(out, *f)
		}
	}
	return out, nil
}

// campaignTrouble returns what is wrong with the sending of a campaign, nil when nothing is.
func (s *Service) campaignTrouble(ctx context.Context, c admincore.Campaign, now int64) (*Finding, error) {
	id := itoa(c.ID)
	name := "Gift campaign " + quoted(c.Title, id)
	f := &Finding{Severity: Urgent, Module: "gifts", Facts: Facts{ID: id, Name: c.Title, At: Time(c.ScheduledAt)},
		Action: &Action{"open_campaign", "See the campaign", "/gifts/campaigns/" + id}}
	switch c.State {
	case admincore.CampaignFailed:
		left, err := s.cfg.Core.CampaignPending(ctx, c)
		if err != nil {
			return nil, err
		}
		f.Code = "gift.send_failed"
		f.Facts.Count, f.Facts.Total, f.Facts.Message = left, left+c.Delivered, i18n.Decode(i18n.Source, c.Error)
		f.Facts.Since = Time(c.FinishedAt)
		f.Text = name + " stopped on an error: " + itoa(left) + " of " + count(left+c.Delivered, "player") + " got nothing. " + f.Facts.Message
		if c.Repeat != admincore.CampaignOnce {
			f.Facts.Reason = "series_stopped"
			f.Text += " The series stays stopped until the sending is retried."
		}
		f.Action = &Action{"retry_campaign", "Retry for " + count(left, "player"), "/gifts/campaigns/" + id}
	case admincore.CampaignScheduled:
		if c.ScheduledAt == 0 || c.ScheduledAt > now-lateAfter {
			return nil, nil
		}
		f.Code = "gift.late"
		f.Text = name + " was planned for " + stamp(c.ScheduledAt) + " and has not started."
	case admincore.CampaignRunning:
		last, err := s.cfg.Core.CampaignLastDelivery(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if last = max(last, c.StartedAt); last > now-stalledAfter {
			return nil, nil
		}
		left, err := s.cfg.Core.CampaignPending(ctx, c)
		if err != nil {
			return nil, err
		}
		f.Code, f.Facts.Since, f.Facts.Count, f.Facts.Total = "gift.stalled", Time(last), left, left+c.Delivered
		f.Text = name + " is being sent but has served nobody for " + span(now-last) + "; " + count(left, "player") + " still waiting."
	case admincore.CampaignDraft:
		if c.ScheduledAt == 0 {
			return nil, nil
		}
		f.Code, f.Severity = "gift.draft_not_scheduled", Soon
		f.Text = name + " has a start date (" + stamp(c.ScheduledAt) + ") but is still a draft: it will not go out."
		if c.ScheduledAt <= now {
			f.Facts.Reason = "date_passed"
			f.Text = name + " is still a draft and its start date (" + stamp(c.ScheduledAt) + ") has passed: it did not go out."
		}
		f.Action = &Action{"schedule_campaign", "Schedule it", "/gifts/campaigns/" + id}
	default:
		return nil, nil
	}
	return f, nil
}

func (s *Service) todoLogin(ctx context.Context, _ int64) ([]Finding, error) {
	o := s.overlay()
	if o == nil {
		return nil, errOff
	}
	st, err := o.LoginCalendar()
	if err != nil {
		return nil, err
	}
	last := int32(0)
	for _, d := range st.Days {
		last = max(last, d.Day)
	}
	if last == 0 || (st.Repeat != "" && st.Repeat != events.RepeatStop) {
		return nil, nil
	}
	n, err := s.cfg.Core.LoginCalendarDone(ctx, last)
	if err != nil || n == 0 {
		return nil, err
	}
	return []Finding{{Code: "login.calendar_finished", Severity: Soon, Module: "login-calendar", Facts: Facts{Count: n, Total: int64(last)},
		Text:   count(n, "player") + " reached day " + itoa(last) + ", the last one of the login calendar: they get no login gift any more.",
		Action: &Action{"extend_login_calendar", "Extend the calendar", "/login-calendar"}}}, nil
}

func (s *Service) todoBackups(_ context.Context, now int64) ([]Finding, error) {
	b := s.cfg.Backup()
	if !b.Read {
		return nil, errors.New("the state of the backups could not be read")
	}
	if !b.Settings.Enabled {
		return nil, errOff
	}
	var out []Finding
	open := &Action{"open_backups", "Back up now", "/backups"}
	if b.LastBackupFailure.ID != 0 && b.LastBackupFailure.FinishedAt > b.LastBackup.FinishedAt {
		out = append(out, Finding{Code: "backup.failed", Severity: Urgent, Module: "backups", Action: open,
			Facts: Facts{ID: itoa(b.LastBackupFailure.ID), Since: Time(b.LastBackup.FinishedAt), At: Time(b.LastBackupFailure.FinishedAt)},
			Text:  "The last backup failed on " + stamp(b.LastBackupFailure.FinishedAt) + "."})
	}
	if b.BackupLate(now) {
		f := Finding{Code: "backup.late", Severity: Soon, Module: "backups", Action: open, Facts: Facts{Since: Time(b.LastBackup.FinishedAt)},
			Text: "No backup has succeeded yet, although backups are on."}
		if b.LastBackup.FinishedAt > 0 {
			f.Text = "The last backup is " + span(now-b.LastBackup.FinishedAt) + " old, more than twice the planned interval."
		}
		out = append(out, f)
	}
	if !b.AgentSeen(now) {
		out = append(out, Finding{Code: "backup.agent_silent", Severity: Soon, Module: "backups", Facts: Facts{Since: Time(b.Agent.LastSeen)},
			Text:   "Backups are on but the backup agent does not answer: no backup will run.",
			Action: &Action{"open_backups", "See the backups", "/backups"}})
	}
	return out, nil
}

func (s *Service) todoFiles(_ context.Context, _ int64) ([]Finding, error) {
	if s.cfg.MissingFiles == nil {
		return nil, errOff
	}
	n := int64(s.cfg.MissingFiles())
	if n == 0 {
		return nil, nil
	}
	return []Finding{{Code: "files.missing", Severity: Info, Module: "operations", Facts: Facts{Count: n},
		Text:   "Phones asked for " + count(n, "game file") + " the server does not have.",
		Action: &Action{"open_missing_files", "See the files", "/operations/missing-files"}}}, nil
}

func (s *Service) todoPush(ctx context.Context, now int64) ([]Finding, error) {
	on, err := s.pushHealth(ctx, time.Unix(now, 0))
	if !on {
		return nil, errOff
	}
	if err == nil {
		return nil, nil
	}
	return []Finding{{Code: "push.unreachable", Severity: Soon, Module: "notifications",
		Text:   "The notification relay does not answer: phones get no notification.",
		Action: &Action{"open_notifications", "See the notifications", "/notifications"}}}, nil
}

// pushHealth asks the relay at most once per pushCheckEvery.
func (s *Service) pushHealth(ctx context.Context, now time.Time) (bool, error) {
	s.pushMu.Lock()
	defer s.pushMu.Unlock()
	if d := now.Sub(s.pushAt); s.pushAt.IsZero() || d < 0 || d >= pushCheckEvery {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushTimeout)
		defer cancel()
		s.pushOn, s.pushEr = s.cfg.PushHealth(ctx)
		s.pushAt = now
	}
	return s.pushOn, s.pushEr
}

func (s *Service) todoAccounts(ctx context.Context, _ int64) ([]Finding, error) {
	acc, err := adminauth.AccountByKey(ctx, s.cfg.DB, adminauth.DefaultLogin)
	if err != nil || acc == nil || acc.Disabled {
		return nil, err
	}
	f := Finding{Code: "admin.default_account", Severity: Info, Module: "accounts", Facts: Facts{ID: itoa(acc.ID)},
		Text:   "The account created at the first startup is still active: a named account per person tells who did what.",
		Action: &Action{"open_accounts", "Review the accounts", "/accounts"}}
	if acc.MustChange {
		f.Severity, f.Facts.Reason = Urgent, "temporary_password"
		f.Text = "The account created at the first startup still has a temporary password nobody has changed."
	}
	return []Finding{f}, nil
}
