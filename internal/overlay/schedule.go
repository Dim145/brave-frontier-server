package overlay

// Scheduled changes (extension X31, docs/web/overlay.md § "Scheduled changes").
//
// A change checked as a dry run is kept for two hours under a token (the drafts, in memory):
// the preview of every admin form links to the page that gives it a date. The change is then
// kept in admin_overlay_schedule, and the scheduler of the server writes it at that date
// through Write, on behalf of the admin who scheduled it: version, audit line and verdict, as
// for a write by hand. A change the server would reject at that date, or whose file changed
// in the meantime, is not written: it fails with its reason, which the dashboard's "Coming up"
// block shows.
//
// Several scheduled changes of one file follow each other: a change prepared on the file as it
// is now is also accepted on the file that an earlier scheduled change of the same file left,
// when that change was written after this one was scheduled ("Christmas on the 20th, back to
// normal on the 5th", both prepared today).
//
// A change can also be undone at a second date: the files go back to their content of the day
// the change was scheduled (or are deleted again), checked against the hashes the change left.
//
// A file read at startup is written at the date and applied at the next restart; the change
// can ask for a controlled restart just after (BF_WEB_RESTART).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
)

const (
	// The states of a scheduled change.
	SchedulePending   = "pending"
	ScheduleRunning   = "running" // taken by a scheduler (several instances share the table)
	ScheduleDone      = "done"
	ScheduleFailed    = "failed"
	ScheduleCancelled = "cancelled"

	// ScheduleInterval is the period of the scheduler.
	ScheduleInterval = 30 * time.Second
	// ScheduleLabelMax is the length of a label, in characters.
	ScheduleLabelMax = 120
	// ScheduleAheadMax is how far ahead a change can be scheduled.
	ScheduleAheadMax = 400 * 24 * time.Hour
	// scheduleStale: a change still being written after this was interrupted (server stopped).
	scheduleStale = 10 * time.Minute

	// The drafts: kept two hours, 32 at most and 32 MiB in all; a change over 8 MiB is not
	// kept (its preview offers no scheduling).
	draftTTL      = 2 * time.Hour
	draftKeep     = 32
	draftBytesMax = 32 << 20
	draftOneMax   = 8 << 20
)

var (
	// ErrDraftGone: the dry run is no longer kept (two hours, or a restart).
	ErrDraftGone = localized(tr.N("This dry run is no longer kept (two hours, or the server restarted): check the change again."))
	// ErrScheduleState: the change is no longer waiting.
	ErrScheduleState = localized(tr.N("This change is no longer waiting: it was written, failed or cancelled."))
)

// draft is a change checked as a dry run, which can still be scheduled.
type draft struct {
	changes []Change
	size    int
	at      time.Time
}

// draftStore holds the drafts of a service.
type draftStore struct {
	mu    sync.Mutex
	by    map[string]*draft
	order []string // oldest first
	bytes int
}

// drop removes a draft; d.mu is held.
func (d *draftStore) drop(token string) {
	if k, ok := d.by[token]; ok {
		d.bytes -= k.size
		delete(d.by, token)
	}
	d.order = slices.DeleteFunc(d.order, func(t string) bool { return t == token })
}

// rememberDraft keeps the changes of a preview that can be written, with the hashes it was
// checked on, and returns their token ("": nothing to schedule, or too large).
func (s *Service) rememberDraft(changes []Change, rep *Report) string {
	if rep == nil || rep.Blocked || rep.Conflict || len(rep.Changed()) == 0 || s.cfg.DB == nil {
		return ""
	}
	base := map[string]string{}
	for _, f := range rep.Files {
		base[f.Spec.Path] = f.OldSHA
	}
	kept := make([]Change, len(changes))
	size := 0
	for i, c := range changes {
		b, ok := base[c.Path]
		if !ok {
			b = c.BaseSHA
		}
		kept[i] = Change{Path: c.Path, Content: bytes.Clone(c.Content), Delete: c.Delete, BaseSHA: b}
		size += len(c.Content)
	}
	if size > draftOneMax {
		return ""
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	token := hex.EncodeToString(raw)
	now := s.now()
	d := &s.drafts
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.by == nil {
		d.by = map[string]*draft{}
	}
	for len(d.order) > 0 && now.Sub(d.by[d.order[0]].at) > draftTTL {
		d.drop(d.order[0])
	}
	d.by[token] = &draft{changes: kept, size: size, at: now}
	d.order = append(d.order, token)
	d.bytes += size
	for len(d.order) > draftKeep || d.bytes > draftBytesMax {
		d.drop(d.order[0])
	}
	return token
}

// Draft returns a copy of the changes kept under token, false if they are no longer kept.
func (s *Service) Draft(token string) ([]Change, bool) {
	d := &s.drafts
	d.mu.Lock()
	defer d.mu.Unlock()
	k, ok := d.by[token]
	if !ok || s.now().Sub(k.at) > draftTTL {
		return nil, false
	}
	return slices.Clone(k.changes), true
}

// forgetDraft drops a draft once scheduled.
func (s *Service) forgetDraft(token string) {
	d := &s.drafts
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drop(token)
}

// ScheduledChange is a row of admin_overlay_schedule.
type ScheduledChange struct {
	ID int64
	// At: when it is written (Unix seconds); Label: given by the admin ("": the paths stand
	// for it); Restart: a controlled restart is asked just after.
	At      int64
	Label   string
	Paths   []string
	Restart bool
	State   string
	// Error: why it was not written (i18n.Encode), for a failed change.
	Error        string
	CreatedAt    int64
	CreatedBy    int64
	CreatedLogin string
	// DoneAt: when it was written, failed or cancelled.
	DoneAt int64
	// UndoOf: this change puts back the files as they were before change UndoOf (0: none).
	UndoOf int64
}

// Title is the label, or the paths.
func (c ScheduledChange) Title() string {
	if c.Label != "" {
		return c.Label
	}
	return strings.Join(c.Paths, ", ")
}

// ErrorMsg is the reason of a failure, in the reader's language.
func (c ScheduledChange) ErrorMsg() i18n.Msg {
	if m, ok := i18n.DecodeMsg(c.Error); ok {
		return m
	}
	return Raw(c.Error)
}

// scheduledFile is a file of a scheduled change, as kept: its content, the hash it was
// prepared on and the one it will have.
type scheduledFile struct {
	Path    string `json:"path"`
	Content []byte `json:"content,omitempty"`
	Delete  bool   `json:"delete,omitempty"`
	Base    string `json:"base"`
	New     string `json:"new"`
}

const scheduleColumns = "id, run_at, label, paths, restart, state, error, created_at, created_by, created_login, done_at, undo_of"

func scheduledOf(row interface {
	Int64(string) int64
	String(string) string
}) ScheduledChange {
	c := ScheduledChange{ID: row.Int64("id"), At: row.Int64("run_at"), Label: row.String("label"), Restart: row.Int64("restart") != 0,
		State: row.String("state"), Error: row.String("error"), CreatedAt: row.Int64("created_at"), CreatedBy: row.Int64("created_by"),
		CreatedLogin: row.String("created_login"), DoneAt: row.Int64("done_at"), UndoOf: row.Int64("undo_of")}
	if p := row.String("paths"); p != "" {
		c.Paths = strings.Split(p, "\n")
	}
	return c
}

// Schedule keeps the change of the dry run token, to be written at at. until (zero: never):
// the files go back to their current content at that date. label: free text
// (ScheduleLabelMax characters, "" allowed); restart: ask for a controlled restart just after
// each write (BF_WEB_RESTART). The change is checked again now: a file changed since the dry
// run, or a change the server would now reject, is refused. Returns the id of the change and of
// its undo (0: none).
func (s *Service) Schedule(ctx context.Context, actor Actor, token string, at, until time.Time, label string, restart bool) (id, undo int64, err error) {
	if !s.Enabled() {
		return 0, 0, ErrDisabled
	}
	changes, ok := s.Draft(token)
	if !ok {
		return 0, 0, ErrDraftGone
	}
	now := s.now()
	if !at.After(now.Add(time.Minute)) {
		return 0, 0, localized(tr.N("The date must be at least one minute from now."))
	}
	if at.After(now.Add(ScheduleAheadMax)) || (!until.IsZero() && until.After(now.Add(ScheduleAheadMax))) {
		return 0, 0, localized(tr.N("The dates must be within 400 days."))
	}
	if !until.IsZero() && !until.After(at.Add(time.Minute)) {
		return 0, 0, localized(tr.N("The date of the return must come at least one minute after the change."))
	}
	label = strings.TrimSpace(label)
	if utf8.RuneCountInString(label) > ScheduleLabelMax {
		return 0, 0, localized(tr.M("The label holds %d characters at most.", ScheduleLabelMax))
	}
	if restart && !s.RestartEnabled() {
		return 0, 0, ErrRestartDisabled
	}
	rep, err := s.validate(ctx, changes)
	if err != nil {
		return 0, 0, err
	}
	if rep.Conflict {
		return 0, 0, localized(tr.N("A file changed since the dry run: check the change again."))
	}
	if rep.Blocked {
		return 0, 0, localized(tr.N("The server would now reject this change: check it again."))
	}
	files := make([]scheduledFile, 0, len(changes))
	back := make([]scheduledFile, 0, len(changes))
	var paths []string
	for _, c := range changes {
		f := scheduledFile{Path: c.Path, Content: c.Content, Delete: c.Delete, Base: c.BaseSHA}
		if !c.Delete {
			f.New = sha(c.Content)
		}
		files = append(files, f)
		if !until.IsZero() {
			data, present, err := s.ReadFile(c.Path)
			if err != nil {
				return 0, 0, err
			}
			b := scheduledFile{Path: c.Path, Base: f.New, Delete: !present}
			if present {
				b.Content, b.New = data, sha(data)
			}
			back = append(back, b)
		}
		if !slices.Contains(paths, c.Path) {
			paths = append(paths, c.Path)
		}
	}
	slices.Sort(paths)
	insert := func(run time.Time, files []scheduledFile, undoOf int64) (int64, error) {
		blob, err := json.Marshal(files)
		if err != nil {
			return 0, err
		}
		res, err := s.cfg.DB.Exec(ctx, "INSERT INTO admin_overlay_schedule (run_at, label, paths, changes, restart, state, error,"+
			" created_at, created_by, created_login, done_at, undo_of) VALUES ($1, $2, $3, $4, $5, 'pending', '', $6, $7, $8, 0, $9);",
			run.Unix(), label, strings.Join(paths, "\n"), string(blob), boolInt(restart), now.Unix(), actor.ID, actor.Login, undoOf)
		if err != nil {
			return 0, err
		}
		return res.InsertID(), nil
	}
	if id, err = insert(at, files, 0); err != nil {
		return 0, 0, err
	}
	if !until.IsZero() {
		if undo, err = insert(until, back, id); err != nil {
			return id, 0, err
		}
	}
	s.forgetDraft(token)
	summary := tr.M("change scheduled for %s: %s", at.Format("2006-01-02 15:04 MST"), strings.Join(paths, ", "))
	if !until.IsZero() {
		summary = list(summary, tr.M("back to the current content on %s", until.Format("2006-01-02 15:04 MST")))
	}
	if restart {
		summary = list(summary, tr.N("controlled restart just after"))
	}
	after := map[string]any{"run_at": at.Unix(), "paths": paths, "label": label, "restart": restart}
	if undo != 0 {
		after["undo_id"], after["undo_at"] = undo, until.Unix()
	}
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.schedule", TargetKind: "schedule",
		TargetID: itoa64(id), Summary: i18n.Encode(summary), After: after}))
	return id, undo, nil
}

// CancelScheduled cancels a change still waiting.
func (s *Service) CancelScheduled(ctx context.Context, actor Actor, id int64) error {
	if s.cfg.DB == nil {
		return ErrDisabled
	}
	res, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'cancelled', done_at = $1 WHERE id = $2 AND state = 'pending';",
		s.now().Unix(), id)
	if err != nil {
		return err
	}
	if res.AffectedRows() == 0 {
		return ErrScheduleState
	}
	// Its return to the previous content goes with it.
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'cancelled', done_at = $1 WHERE undo_of = $2 AND state = 'pending';",
		s.now().Unix(), id); err != nil {
		return err
	}
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.schedule.cancel", TargetKind: "schedule",
		TargetID: itoa64(id), Summary: i18n.Encode(tr.M("scheduled change #%d cancelled", id))}))
	return nil
}

// ScheduledChanges returns the changes waiting, by date, and the last 30 others (written,
// failed, cancelled), the latest first.
func (s *Service) ScheduledChanges(ctx context.Context) (pending, past []ScheduledChange, err error) {
	if s.cfg.DB == nil {
		return nil, nil, nil
	}
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+scheduleColumns+" FROM admin_overlay_schedule WHERE state IN ('pending', 'running') ORDER BY run_at, id;")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows.Rows() {
		pending = append(pending, scheduledOf(row))
	}
	rows, err = s.cfg.DB.Exec(ctx, "SELECT "+scheduleColumns+" FROM admin_overlay_schedule WHERE state IN ('done', 'failed', 'cancelled')"+
		" ORDER BY done_at DESC, id DESC LIMIT 30;")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows.Rows() {
		past = append(past, scheduledOf(row))
	}
	return pending, past, nil
}

// ScheduledUpcoming returns the changes waiting until until, and those that failed in the last
// 14 days (the dashboard's "Coming up" block).
func (s *Service) ScheduledUpcoming(ctx context.Context, until time.Time) ([]ScheduledChange, error) {
	if !s.Enabled() || s.cfg.DB == nil {
		return nil, nil
	}
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+scheduleColumns+" FROM admin_overlay_schedule WHERE (state = 'pending' AND run_at <= $1)"+
		" OR (state = 'failed' AND done_at >= $2) ORDER BY run_at, id LIMIT 20;", until.Unix(), s.now().Add(-14*24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	var out []ScheduledChange
	for _, row := range rows.Rows() {
		out = append(out, scheduledOf(row))
	}
	return out, nil
}

// RunScheduler writes the changes whose time has come, at startup then every period, until ctx
// is cancelled (server shutdown).
func (s *Service) RunScheduler(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if _, err := s.RunDueScheduled(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("overlay: scheduled changes", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunDueScheduled writes the changes whose time has come, by date, and returns their number.
// A change that cannot be written fails with its reason and does not stop the others. If one of
// them asked for it and wrote a file read at startup, the controlled restart follows the pass.
func (s *Service) RunDueScheduled(ctx context.Context) (handled int, err error) {
	if !s.Enabled() || s.cfg.DB == nil {
		return 0, nil
	}
	now := s.now().Unix()
	// A change left half-done by a stopped server: its files may or may not be written.
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'failed', error = $1 WHERE state = 'running' AND done_at < $2;",
		i18n.Encode(tr.N("interrupted while it was being written (server stopped): check its files and their versions.")),
		now-int64(scheduleStale/time.Second)); err != nil {
		return 0, err
	}
	rows, err := s.cfg.DB.Exec(ctx, "SELECT "+scheduleColumns+", changes FROM admin_overlay_schedule"+
		" WHERE state = 'pending' AND run_at <= $1 ORDER BY run_at, id;", s.now().Unix())
	if err != nil {
		return 0, err
	}
	var restartBy *Actor
	var boot []string
	for _, row := range rows.Rows() {
		if ctx.Err() != nil {
			break
		}
		c := scheduledOf(row)
		// Taken by this scheduler only (another instance may run the same pass).
		res, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'running', done_at = $1 WHERE id = $2 AND state = 'pending';",
			s.now().Unix(), c.ID)
		if err != nil {
			return handled, err
		}
		if res.AffectedRows() == 0 {
			continue
		}
		handled++
		actor := Actor{ID: c.CreatedBy, Login: c.CreatedLogin}
		if c.UndoOf != 0 {
			// A return to the previous content follows its change only if that one was written.
			res, err := s.cfg.DB.Exec(ctx, "SELECT state FROM admin_overlay_schedule WHERE id = $1;", c.UndoOf)
			if err != nil {
				return handled, err
			}
			if res.Empty() || res.At(0).String("state") != ScheduleDone {
				s.failScheduled(ctx, actor, c, tr.M("the change #%d it undoes was not written.", c.UndoOf))
				continue
			}
		}
		var files []scheduledFile
		if err := json.Unmarshal([]byte(row.String("changes")), &files); err != nil {
			s.failScheduled(ctx, actor, c, tr.M("unreadable change: %s", err.Error()))
			continue
		}
		changes, err := s.scheduledChanges(ctx, files, c.CreatedAt)
		if err != nil {
			return handled, err
		}
		summary := i18n.Encode(tr.M("scheduled change #%d: %s", c.ID, c.Title()))
		results, _, werr := s.Write(ctx, actor, OriginSchedule, summary, changes)
		if werr != nil {
			s.log.Error("overlay: scheduled change", "id", c.ID, "error", werr)
			s.failScheduled(ctx, actor, c, scheduleFailure(werr))
			continue
		}
		if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'done', done_at = $1 WHERE id = $2 AND state = 'running';",
			s.now().Unix(), c.ID); err != nil {
			return handled, err
		}
		s.log.Info("overlay: scheduled change written", "id", c.ID, "files", len(results))
		for _, r := range results {
			if c.Restart && r.Apply == ApplyBoot {
				a := actor
				restartBy = &a
				boot = append(boot, r.Path)
			}
		}
	}
	if restartBy != nil && s.RestartEnabled() && ctx.Err() == nil {
		if err := s.Restart(ctx, *restartBy, boot); err != nil {
			return handled, err
		}
	}
	return handled, nil
}

// scheduledChanges turns the kept files into changes. Each one is checked against the hash it
// was prepared on, or against the hash the latest scheduled change of the same file left, when
// that change was written after this one was scheduled.
func (s *Service) scheduledChanges(ctx context.Context, files []scheduledFile, scheduledAt int64) ([]Change, error) {
	rows, err := s.cfg.DB.Exec(ctx, "SELECT changes FROM admin_overlay_schedule WHERE state = 'done' AND done_at >= $1 ORDER BY done_at, id;",
		scheduledAt)
	if err != nil {
		return nil, err
	}
	left := map[string]string{}
	for _, row := range rows.Rows() {
		var done []scheduledFile
		if json.Unmarshal([]byte(row.String("changes")), &done) == nil {
			for _, f := range done {
				left[f.Path] = f.New
			}
		}
	}
	out := make([]Change, 0, len(files))
	for _, f := range files {
		c := Change{Path: f.Path, Content: f.Content, Delete: f.Delete, BaseSHA: f.Base}
		if after, ok := left[f.Path]; ok && after != f.Base {
			if data, present, err := s.ReadFile(f.Path); err == nil {
				cur := ""
				if present {
					cur = sha(data)
				}
				if cur == after {
					c.BaseSHA = cur
				}
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// failScheduled records why a change was not written.
func (s *Service) failScheduled(ctx context.Context, actor Actor, c ScheduledChange, why i18n.Msg) {
	if _, err := s.cfg.DB.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'failed', done_at = $1, error = $2 WHERE id = $3 AND state IN ('pending', 'running');",
		s.now().Unix(), i18n.Encode(why), c.ID); err != nil {
		s.log.Error("overlay: scheduled change", "id", c.ID, "error", err)
	}
	s.log.Warn("overlay: scheduled change not written", "id", c.ID, "reason", why.String())
	_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.schedule.fail", TargetKind: "schedule",
		TargetID: itoa64(c.ID), Result: audit.ResultRefused, Summary: i18n.Encode(tr.M("scheduled change #%d not written", c.ID)),
		Error: why.String()}))
}

// scheduleFailure is the reason of a write that failed.
func scheduleFailure(err error) i18n.Msg {
	var conflict *ConflictError
	var refused *RefusedError
	switch {
	case errors.As(err, &conflict):
		return tr.M("%s changed since the change was scheduled.", strings.Join(conflict.Paths, ", "))
	case errors.As(err, &refused):
		for _, f := range refused.Report.Files {
			if f.Blocking {
				why := f.After.Error
				if why == "" {
					why = f.After.BootError
				}
				return tr.M("The server would reject %s: %s", f.Spec.Path, why)
			}
		}
		return tr.N("The server would reject this change.")
	}
	var e *i18n.Error
	if errors.As(err, &e) && e != nil {
		return e.Msg
	}
	// The reason is read outside the overlay pages (todo): the text of the storage or of the database
	// can name hosts and folders, and stays in the log.
	return tr.N("The server could not write the change: the details are in its log.")
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
