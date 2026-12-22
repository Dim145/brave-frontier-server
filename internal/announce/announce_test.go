package announce

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	lin   = overlay.Actor{ID: 1, Login: "lin"}
)

type fixture struct {
	t    *testing.T
	d    *db.DB
	s    *Service
	o    *overlay.Service
	now  time.Time
	sent []push.Notification
	on   bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	audit.SetLogger(quiet)
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv)
	if err := d.Migrate(ctx, menv); err != nil {
		t.Fatal(err)
	}
	e := &fixture{t: t, d: d, now: time.Unix(1_800_000_000, 0), on: true}
	clock := func() time.Time { return e.now }
	root := t.TempDir()
	e.o = overlay.New(overlay.Config{Root: filepath.Join(root, "balance"), MstRoot: filepath.Join(root, "mst"),
		ArchiveRoot: filepath.Join(root, "archive"), DB: d, Log: quiet, Now: clock})
	e.s = New(Config{DB: d, Overlay: func() *overlay.Service { return e.o }, Now: clock, Log: quiet,
		Send: func(_ context.Context, n push.Notification) (push.Report, bool) {
			if !e.on {
				return nil, false
			}
			e.sent = append(e.sent, n)
			return push.Report{"queued": 3, "in_game": 1}, true
		}})
	return e
}

func (e *fixture) save(a Announcement) int64 {
	e.t.Helper()
	id, err := e.s.Save(ctx, lin, &a)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *fixture) publish(id int64) *Announcement {
	e.t.Helper()
	a, err := e.s.Publish(ctx, lin, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func (e *fixture) get(id int64) *Announcement {
	e.t.Helper()
	a, err := e.s.Get(ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

func TestDraftIsLeftAndResumed(t *testing.T) {
	e := newFixture(t)
	id := e.save(Announcement{Title: "Winter", News: true})
	a := e.get(id)
	if a.State != Draft || a.Author != "lin" || a.PushCategory != "event" {
		t.Fatalf("%+v", a)
	}
	a.Body, a.Image, a.Link = "The **cold** gate", "banner/w.png", "https://example.com/x"
	e.save(*a)
	if a = e.get(id); a.Text() != "The **cold** gate\n\n[Read more](https://example.com/x)" || a.Image != "banner/w.png" {
		t.Errorf("%+v", a)
	}
	if f, _, _ := e.o.News(); len(f.Posts) != 0 {
		t.Error("a draft reached the players")
	}
	if err := e.s.Delete(ctx, lin, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Get(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	for field, bad := range map[string]Announcement{"title": {Title: strings.Repeat("x", 201)}, "link": {Link: "javascript:alert(1)"},
		"image": {Image: "../secret.png"}, "push_text": {PushText: strings.Repeat("x", 501)}, "push_category": {PushCategory: "spam"}} {
		var refused *Error
		if _, err := e.s.Save(ctx, lin, &bad); !errors.As(err, &refused) || refused.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestPublishAtOnce(t *testing.T) {
	e := newFixture(t)
	id := e.save(Announcement{Title: "Maintenance", Body: "Back at **18:00**", News: true, Push: true, PushCategory: "server"})
	a := e.publish(id)
	if a.State != Published || a.PostID != 1 || a.PushState != PushSent || a.PushReport["queued"] != 3 {
		t.Fatalf("%+v", a)
	}
	f, _, err := e.o.News()
	if err != nil || len(f.Posts) != 1 || overlay.NewsStatus(f.Posts[0], e.now.Unix()) != overlay.NewsVisible {
		t.Fatalf("%v %+v", err, f)
	}
	if len(e.sent) != 1 || e.sent[0].Body != "Back at 18:00" || e.sent[0].Category != push.Server {
		t.Errorf("%+v", e.sent)
	}
	if _, err := e.s.Publish(ctx, lin, id); !errors.Is(err, ErrBusy) {
		t.Errorf("published twice: %v", err)
	}
	if err := e.s.Delete(ctx, lin, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("an announcement online was deleted: %v", err)
	}
}

func TestPublishRefusals(t *testing.T) {
	e := newFixture(t)
	now := e.now.Unix()
	for field, a := range map[string]Announcement{"title": {News: true}, "news": {Title: "x"}, "end": {Title: "x", News: true, Start: now + 100, End: now + 50}} {
		var refused *Error
		id := e.save(a)
		if _, err := e.s.Publish(ctx, lin, id); !errors.As(err, &refused) || refused.Field != field {
			t.Errorf("%s: %v", field, err)
		}
		if e.get(id).State != Draft {
			t.Errorf("%s: not a draft any more", field)
		}
	}
	// A refused write gives the draft back.
	e.o = overlay.New(overlay.Config{})
	id := e.save(Announcement{Title: "x", News: true})
	if _, err := e.s.Publish(ctx, lin, id); !errors.Is(err, overlay.ErrDisabled) || e.get(id).State != Draft {
		t.Errorf("%v %s", err, e.get(id).State)
	}
	// An interrupted publication starts again after two minutes.
	id = e.save(Announcement{Title: "y", Push: true})
	if _, err := e.d.Exec(ctx, "UPDATE admin_announcements SET state = 'publishing', updated_at = $1 WHERE id = $2;", now-10, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Publish(ctx, lin, id); !errors.Is(err, ErrBusy) {
		t.Error(err)
	}
	e.now = e.now.Add(5 * time.Minute)
	if a := e.publish(id); a.PushState != PushSent {
		t.Errorf("%+v", a)
	}
}

// The draft that is published is the one its caller read: a notification added in between, by
// someone who may not send any, does not go out.
func TestPublishSeen(t *testing.T) {
	e := newFixture(t)
	id := e.save(Announcement{Title: "Gate", News: true})
	seen := e.get(id)
	other := *seen
	other.Push = true
	e.save(other)
	if _, err := e.s.PublishSeen(ctx, lin, seen); !errors.Is(err, ErrChanged) || e.get(id).State != Draft || len(e.sent) != 0 {
		t.Errorf("%v, %s, %d sent", err, e.get(id).State, len(e.sent))
	}
	if f, _, _ := e.o.News(); len(f.Posts) != 0 {
		t.Error("published")
	}
	if a, err := e.s.PublishSeen(ctx, lin, e.get(id)); err != nil || a.State != Published || len(e.sent) != 1 {
		t.Errorf("%v %+v", err, a)
	}
}

// The caller leaves once the publication has begun: it goes to its end.
func TestPublishSurvivesTheCaller(t *testing.T) {
	e := newFixture(t)
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	cfg := e.s.cfg
	cfg.Overlay = func() *overlay.Service { cancel(); return e.o }
	id := e.save(Announcement{Title: "Gate", News: true, Push: true})
	if a, err := New(cfg).Publish(c, lin, id); err != nil || a.State != Published || a.PushState != PushSent {
		t.Errorf("%v %+v", err, a)
	}
}

func TestDeleteWhilePublishing(t *testing.T) {
	e := newFixture(t)
	id := e.save(Announcement{Title: "Gate", News: true})
	if _, err := e.d.Exec(ctx, "UPDATE admin_announcements SET state = 'publishing' WHERE id = $1;", id); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(ctx, lin, id); !errors.Is(err, ErrNotFound) || e.get(id).State != Publishing {
		t.Errorf("deleted while it is being published: %v", err)
	}
	e.now = e.now.Add(5 * time.Minute) // interrupted
	if err := e.s.Delete(ctx, lin, id); err != nil {
		t.Error(err)
	}
}

// A notification alone, for later: the log says who planned it.
func TestPlannedNotificationIsAudited(t *testing.T) {
	e := newFixture(t)
	e.publish(e.save(Announcement{Title: "Soon", Push: true, Start: e.now.Unix() + 3600}))
	list, err := audit.List(ctx, e.d, audit.Filter{Action: "announce.publish", Limit: 10})
	if err != nil || len(list) != 1 || list[0].ActorName != "lin" {
		t.Errorf("%v %+v", err, list)
	}
}

func (e *fixture) tick() {
	e.t.Helper()
	if err := e.s.Tick(ctx); err != nil {
		e.t.Fatal(err)
	}
}

func (e *fixture) edit(fn func(f *overlay.NewsFile)) {
	e.t.Helper()
	f, sha, err := e.o.News()
	if err != nil {
		e.t.Fatal(err)
	}
	fn(f)
	c, err := e.o.NewsChange(f, sha)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := e.o.Write(ctx, lin, overlay.OriginAdmin, "", []overlay.Change{c}); err != nil {
		e.t.Fatal(err)
	}
	if err := e.s.Sync(ctx); err != nil {
		e.t.Fatal(err)
	}
}

func TestPlannedNotification(t *testing.T) {
	e := newFixture(t)
	start := e.now.Unix() + 3600
	plan := func() int64 {
		return e.publish(e.save(Announcement{Title: "Gate", News: true, Push: true, Start: start})).ID
	}
	id := plan()
	e.tick()
	if a := e.get(id); a.PushState != PushScheduled || a.PushAt != start || len(e.sent) != 0 {
		t.Fatalf("%+v", a)
	}
	// It follows the announcement.
	e.edit(func(f *overlay.NewsFile) { f.Posts[0].Start = overlay.FormatNewsTime(time.Unix(start+600, 0)) })
	if a := e.get(id); a.PushAt != start+600 {
		t.Errorf("not moved: %d", a.PushAt-start)
	}
	e.now = time.Unix(start+601, 0)
	e.tick()
	e.tick()
	if a := e.get(id); a.PushState != PushSent || len(e.sent) != 1 {
		t.Errorf("%+v, %d sent", a, len(e.sent))
	}
	// Withdrawn: cancelled.
	start = e.now.Unix() + 3600
	id = plan()
	e.edit(func(f *overlay.NewsFile) { f.Posts = f.Posts[:1] })
	if a := e.get(id); a.PushState != PushCancelled || a.PushError != WhyGone {
		t.Errorf("%+v", a)
	}
	// Too late, off.
	id = plan()
	e.now = time.Unix(start+lateAfter+60, 0)
	e.tick()
	if a := e.get(id); a.PushState != PushFailed || a.PushError != WhyLate {
		t.Errorf("%+v", a)
	}
	e.on = false
	if a := e.publish(e.save(Announcement{Title: "Off", Push: true})); a.PushState != PushFailed || a.PushError != WhyOff || a.PostID != 0 {
		t.Errorf("%+v", a)
	}
	if len(e.sent) != 1 {
		t.Errorf("%d sent", len(e.sent))
	}
}

func TestPlain(t *testing.T) {
	if got := Plain("## Hello\n\n- **a** [b](https://x.y/z) c\n> `d`"); got != "Hello a b c d" {
		t.Errorf("%q", got)
	}
	n := (&Announcement{Title: strings.Repeat("é", 100)}).Notification()
	if len([]rune(n.Title)) != MaxPushTitle || n.Body == "" {
		t.Errorf("%+v", n)
	}
}

// TestPlainText: what is saved is text. A NUL or a byte that is not UTF-8 would be refused by
// PostgreSQL, a control character shows as a square on a phone.
func TestPlainText(t *testing.T) {
	for _, c := range []struct {
		in    string
		lines bool
		want  string
	}{
		{"Winter\x00 event\x07", false, "Winter event"},
		{"one\r\ntwo\tthree", true, "one\ntwo\tthree"},
		{"one\ntwo", false, "one two"},
		{"caf\xc3", false, "caf"},
		{"café ★", true, "café ★"},
	} {
		if got := plain(c.in, c.lines); got != c.want {
			t.Errorf("plain(%q, %v) = %q, want %q", c.in, c.lines, got, c.want)
		}
	}
}
