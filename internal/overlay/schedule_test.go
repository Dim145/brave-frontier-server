package overlay

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scheduleFixture is newFixture with a clock the test moves.
func scheduleFixture(t *testing.T) (*fixture, *time.Time) {
	t.Helper()
	f := newFixture(t, nil)
	now := time.Unix(1_800_000_000, 0)
	dir := filepath.Dir(f.root)
	f.s = New(Config{Root: f.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: f.db, Log: quiet, Now: func() time.Time { return now }, Commit: "test",
		Restart: func() error { f.restarts++; return nil }, Sessions: func() int { return 2 }})
	return f, &now
}

// dryRun validates a change and returns its token.
func (f *fixture) dryRun(changes ...Change) string {
	f.t.Helper()
	rep, err := f.s.Validate(ctx, changes)
	if err != nil {
		f.t.Fatal(err)
	}
	return rep.Token
}

func (f *fixture) state(id int64) string {
	f.t.Helper()
	res, err := f.db.Exec(ctx, "SELECT state, error FROM admin_overlay_schedule WHERE id = $1;", id)
	if err != nil || res.Empty() {
		f.t.Fatalf("schedule %d: %v", id, err)
	}
	if e := res.At(0).String("error"); e != "" {
		return res.At(0).String("state") + ": " + e
	}
	return res.At(0).String("state")
}

// TestScheduledChanges (extension X31): a dry run that can be written gets a token, the change
// is written at its date on behalf of its admin, its return to the previous content follows,
// two changes prepared on the same file run in the order of their dates, a file changed by hand
// fails the change, a cancelled change takes its return with it.
func TestScheduledChanges(t *testing.T) {
	f, clock := scheduleFixture(t)
	s := f.s
	const path = "server/tuning.json"
	tuning := func(pct int) []byte { return []byte(`{"fusion_sp_chance_pct": ` + itoa64(int64(pct)) + `}`) }
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{{Path: path, Content: tuning(10)}}); err != nil {
		t.Fatal(err)
	}
	s10 := sha(tuning(10))

	// Tokens: only for a change that can be written.
	if tok := f.dryRun(Change{Path: path, Content: tuning(300), BaseSHA: s10}); tok != "" {
		t.Error("token for a rejected change")
	}
	if tok := f.dryRun(Change{Path: path, Content: tuning(10), BaseSHA: s10}); tok != "" {
		t.Error("token for a change that changes nothing")
	}
	if tok := f.dryRun(Change{Path: path, Content: tuning(30), BaseSHA: "abc"}); tok != "" {
		t.Error("token for a conflict")
	}
	christmas := f.dryRun(Change{Path: path, Content: tuning(30), AnyBase: true})
	if christmas == "" {
		t.Fatal("no token")
	}
	t0 := *clock
	if _, _, err := s.Schedule(ctx, f.actor, christmas, t0.Add(30*time.Second), time.Time{}, "", false); err == nil {
		t.Error("a date under one minute accepted")
	}
	if _, _, err := s.Schedule(ctx, f.actor, christmas, t0.Add(2*time.Hour), t0.Add(time.Hour), "", false); err == nil {
		t.Error("a return before the change accepted")
	}
	id1, undo1, err := s.Schedule(ctx, f.actor, christmas, t0.Add(time.Hour), t0.Add(48*time.Hour), "Christmas", false)
	if err != nil || id1 == 0 || undo1 == 0 {
		t.Fatalf("schedule: %d %d %v", id1, undo1, err)
	}
	if _, _, err := s.Schedule(ctx, f.actor, christmas, t0.Add(time.Hour), time.Time{}, "", false); !errors.Is(err, ErrDraftGone) {
		t.Errorf("token used twice: %v", err)
	}
	// Another change, prepared today on the same file, for the day after Christmas.
	id3, _, err := s.Schedule(ctx, f.actor, f.dryRun(Change{Path: path, Content: tuning(50), BaseSHA: s10}), t0.Add(24*time.Hour), time.Time{}, "Boxing day", false)
	if err != nil {
		t.Fatal(err)
	}
	pending, _, err := s.ScheduledChanges(ctx)
	if err != nil || len(pending) != 3 || pending[0].ID != id1 || pending[1].ID != id3 || pending[2].UndoOf != id1 || pending[0].Title() != "Christmas" {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	if up, _ := s.ScheduledUpcoming(ctx, t0.Add(30*time.Hour)); len(up) != 2 {
		t.Errorf("upcoming: %+v", up)
	}

	run := func(at time.Duration, want int) {
		t.Helper()
		*clock = t0.Add(at)
		if n, err := s.RunDueScheduled(ctx); err != nil || n != want {
			t.Fatalf("run at %v: %d %v", at, n, err)
		}
	}
	run(30*time.Minute, 0)
	if got, _ := f.read(path); got != string(tuning(10)) {
		t.Fatalf("written early: %s", got)
	}
	run(time.Hour, 1)
	if got, _ := f.read(path); got != string(tuning(30)) || f.state(id1) != ScheduleDone {
		t.Fatalf("Christmas: %s %s", got, f.state(id1))
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1 AND origin = 'schedule' AND created_by = 1;", path); n != 1 {
		t.Errorf("%d scheduled version(s)", n)
	}
	// Prepared on the file of today, the change of the 26th is taken on what Christmas left.
	run(24*time.Hour, 1)
	if got, _ := f.read(path); got != string(tuning(50)) || f.state(id3) != ScheduleDone {
		t.Fatalf("Boxing day: %s %s", got, f.state(id3))
	}
	// Then the return to the content of the day the change was scheduled.
	run(48*time.Hour, 1)
	if got, _ := f.read(path); got != string(tuning(10)) || f.state(undo1) != ScheduleDone {
		t.Fatalf("return: %s %s", got, f.state(undo1))
	}

	// A file changed by hand meanwhile: the change fails, with its reason; nothing is written.
	*clock = t0.Add(50 * time.Hour)
	id4, _, err := s.Schedule(ctx, f.actor, f.dryRun(Change{Path: path, Content: tuning(70), AnyBase: true}), clock.Add(time.Hour), time.Time{}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{{Path: path, Content: tuning(20), AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	run(51*time.Hour, 1)
	if got, _ := f.read(path); got != string(tuning(20)) || !strings.HasPrefix(f.state(id4), "failed: ") {
		t.Fatalf("conflict: %s %s", got, f.state(id4))
	}
	if up, _ := s.ScheduledUpcoming(ctx, clock.Add(time.Hour)); len(up) != 1 || up[0].ID != id4 ||
		!strings.Contains(up[0].ErrorMsg().String(), "server/tuning.json changed since the change was scheduled") {
		t.Errorf("failure in the upcoming lines: %+v", up)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.schedule.fail' AND target_id = $1;", itoa64(id4)); n != 1 {
		t.Errorf("%d failure(s) audited", n)
	}

	// Cancelled: its return goes with it; a cancelled change cannot be cancelled again.
	id5, undo5, err := s.Schedule(ctx, f.actor, f.dryRun(Change{Path: path, Content: tuning(40), AnyBase: true}), clock.Add(time.Hour), clock.Add(2*time.Hour), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CancelScheduled(ctx, f.actor, id5); err != nil || f.state(id5) != ScheduleCancelled || f.state(undo5) != ScheduleCancelled {
		t.Fatalf("cancel: %v %s %s", err, f.state(id5), f.state(undo5))
	}
	if err := s.CancelScheduled(ctx, f.actor, id5); !errors.Is(err, ErrScheduleState) {
		t.Errorf("second cancel: %v", err)
	}
	run(60*time.Hour, 0)
	if got, _ := f.read(path); got != string(tuning(20)) {
		t.Fatalf("a cancelled change was written: %s", got)
	}

	// Taken by another instance: not written twice; left half-done by a stopped server: failed
	// after ten minutes.
	id6, _, err := s.Schedule(ctx, f.actor, f.dryRun(Change{Path: path, Content: tuning(80), AnyBase: true}), clock.Add(time.Hour), time.Time{}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "UPDATE admin_overlay_schedule SET state = 'running', done_at = $1 WHERE id = $2;", clock.Add(time.Hour).Unix(), id6); err != nil {
		t.Fatal(err)
	}
	run(61*time.Hour+5*time.Minute, 0)
	if got, _ := f.read(path); got != string(tuning(20)) || f.state(id6) != ScheduleRunning {
		t.Fatalf("taken elsewhere: %s %s", got, f.state(id6))
	}
	if pending, _, _ := s.ScheduledChanges(ctx); len(pending) != 1 || pending[0].ID != id6 {
		t.Errorf("a change being written is still listed as waiting: %+v", pending)
	}
	run(61*time.Hour+11*time.Minute, 0)
	if !strings.Contains(f.state(id6), "interrupted") {
		t.Fatalf("stale change: %s", f.state(id6))
	}
}

// TestScheduledRestart: a change of a file read at startup that asks for it is followed by the
// controlled restart; a return whose change was not written fails.
func TestScheduledRestart(t *testing.T) {
	f, clock := scheduleFixture(t)
	hunterImage(t, f)
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "mission.json"), `[{"id": 5001}, {"id": 5002}, {"id": 5003}]`)
	s := f.s
	ch, err := s.HunterEventChange(60, "")
	if err != nil {
		t.Fatal(err)
	}
	tok := f.dryRun(ch)
	if tok == "" {
		t.Fatal("no token")
	}
	t0 := *clock
	id, undo, err := s.Schedule(ctx, f.actor, tok, t0.Add(time.Hour), t0.Add(2*time.Hour), "event 60", true)
	if err != nil {
		t.Fatal(err)
	}
	*clock = t0.Add(time.Hour)
	if n, err := s.RunDueScheduled(ctx); err != nil || n != 1 || f.restarts != 1 || f.state(id) != ScheduleDone {
		t.Fatalf("run: %d %v, %d restart(s), %s", n, err, f.restarts, f.state(id))
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'server.restart';"); n != 1 {
		t.Errorf("%d restart(s) audited", n)
	}
	if got, _ := f.read(PathHunterEvent); !strings.Contains(got, `"event": 60`) {
		t.Fatalf("file: %s", got)
	}
	// The return deletes the file again (it was absent when the change was scheduled).
	*clock = t0.Add(2 * time.Hour)
	if n, err := s.RunDueScheduled(ctx); err != nil || n != 1 || f.state(undo) != ScheduleDone {
		t.Fatalf("return: %d %v %s", n, err, f.state(undo))
	}
	if _, ok := f.read(PathHunterEvent); ok {
		t.Fatal("file still there")
	}

	// Without BF_WEB_RESTART, no restart can be asked.
	ch, _ = s.HunterEventChange(97, "")
	plain := New(Config{Root: f.root, MstRoot: filepath.Join(filepath.Dir(f.root), "mst"), ArchiveRoot: filepath.Join(filepath.Dir(f.root), "archive"),
		DB: f.db, Log: quiet, Now: func() time.Time { return *clock }, Commit: "test"})
	if tok, err := plain.Validate(ctx, []Change{ch}); err != nil || tok.Token == "" {
		t.Fatalf("dry run: %v", err)
	} else if _, _, err := plain.Schedule(ctx, f.actor, tok.Token, clock.Add(time.Hour), time.Time{}, "", true); !errors.Is(err, ErrRestartDisabled) {
		t.Errorf("restart without BF_WEB_RESTART: %v", err)
	}

	// A return whose change failed is not written.
	id2, undo2, err := s.Schedule(ctx, f.actor, f.dryRun(ch), clock.Add(time.Hour), clock.Add(2*time.Hour), "", false)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(f.root, PathHunterEvent), `{"format": 1, "event": 60}`)
	*clock = clock.Add(2 * time.Hour)
	if n, err := s.RunDueScheduled(ctx); err != nil || n != 2 || !strings.HasPrefix(f.state(id2), "failed") ||
		!strings.Contains(f.state(undo2), "was not written") {
		t.Fatalf("failed change and its return: %d %v %s / %s", n, err, f.state(id2), f.state(undo2))
	}
}
