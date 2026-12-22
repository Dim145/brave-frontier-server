package diag

import (
	"errors"
	"slices"
	"testing"
	"time"

	"bfserver/internal/announce"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
)

func (e *fixture) review(a announce.Announcement, skip int32) *Announcement {
	e.t.Helper()
	out, err := e.s.AnnouncementReview(ctx, &a, skip, now)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *fixture) posts(posts ...overlay.NewsPost) {
	e.t.Helper()
	o := e.cfg.Overlay()
	f, sha, err := o.News()
	if err != nil {
		e.t.Fatal(err)
	}
	f.Posts = posts
	c, err := o.NewsChange(f, sha)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := o.Write(ctx, overlay.Actor{}, overlay.OriginAdmin, "", []overlay.Change{c}); err != nil {
		e.t.Fatal(err)
	}
}

func TestAnnouncementReview(t *testing.T) {
	e := newFixture(t)
	at := now.Unix()
	good := announce.Announcement{Title: "Winter gate", Body: "Come", News: true, Image: "gacha/t1.png", Start: at + day, End: at + 3*day}
	if got := e.review(good, 0); len(got.Findings) != 0 || !got.Ready || int64(got.Starts) != at+day || got.Reach != nil {
		t.Fatalf("%+v", got)
	}
	got := e.review(announce.Announcement{Image: "banner/none.png"}, 0)
	for _, code := range []string{"announce.title_missing", "announce.nowhere", "announce.image_missing"} {
		if f := find(t, got.Findings, code); f.Action == nil || f.Action.Path == "" {
			t.Errorf("%s: %+v", code, f)
		}
	}
	if got.Ready {
		t.Error("ready without a title")
	}
	for code, a := range map[string]announce.Announcement{
		"announce.no_end":           {Title: "x", Body: "y", News: true},
		"announce.text_missing":     {Title: "x", News: true, End: at + day},
		"announce.end_past":         {Title: "x", News: true, End: at - 10},
		"announce.end_before_start": {Title: "x", News: true, Start: at + day, End: at + 10},
	} {
		find(t, e.review(a, 0).Findings, code)
	}

	// The same title at the same dates; another time, or the entry itself: nothing.
	e.posts(overlay.NewsPost{ID: 4, Title: "winter GATE ", Start: overlay.FormatNewsTime(now), End: overlay.FormatNewsTime(time.Unix(at+2*day, 0))})
	if f := find(t, e.review(good, 0).Findings, "announce.duplicate"); f.Facts.ID != "4" || int64(f.Facts.Until) != at+2*day {
		t.Errorf("%+v", f)
	}
	later := good
	later.Start, later.End = at+4*day, at+5*day
	if len(e.review(good, 4).Findings) != 0 || len(e.review(later, 0).Findings) != 0 {
		t.Error("a duplicate that is not one")
	}
	var many []overlay.NewsPost
	for i := range 30 {
		many = append(many, overlay.NewsPost{ID: int32(i + 1), Title: "n" + itoa(i), Start: overlay.FormatNewsTime(now)})
	}
	e.posts(many...)
	if f := find(t, e.review(good, 0).Findings, "announce.page_full"); f.Facts.Count != 31 {
		t.Errorf("%+v", f)
	}
	if slices.Contains(codes(e.review(good, 3).Findings), "announce.page_full") {
		t.Error("an entry replaced is counted twice")
	}
}

func TestPushAudience(t *testing.T) {
	e := newFixture(t)
	reach := func() *Reach {
		e.s = New(e.cfg) // the answer of the relay is kept for a minute
		out, err := e.s.PushAudience(ctx, push.Event, now)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := reach(); !got.Enabled {
		t.Errorf("%+v", got)
	}
	e.push = func() (bool, error) { return true, errors.New("refused") }
	find(t, reach().Findings, "push.unreachable")
	e.push = func() (bool, error) { return false, nil }
	if got := reach(); got.Enabled || codes(got.Findings)[0] != "push.off" {
		t.Errorf("%+v", got)
	}
	a := e.review(announce.Announcement{Title: "x", Push: true, Start: now.Unix() + 18*3600}, 0)
	if a.Ready || a.Reach == nil {
		t.Errorf("%+v", a)
	}
	find(t, a.Findings, "announce.night")
}

func TestTodoAnnouncePush(t *testing.T) {
	e := newFixture(t)
	e.exec("INSERT INTO admin_announcements (state, title, push_state, push_at, push_error) VALUES ('published', 'Gate', 'failed', $1, 'late'),"+
		" ('published', 'Old', 'failed', $2, 'late'), ('published', 'Fine', 'sent', $1, '');", now.Unix()-3600, now.Unix()-30*day)
	got, err := e.s.todoAnnounce(ctx, now.Unix())
	if err != nil || len(got) != 1 || got[0].Facts.Name != "Gate" || got[0].Facts.Reason != "late" || got[0].Action.Path != "/news/announce/1/done" {
		t.Errorf("%v %+v", err, got)
	}
}
