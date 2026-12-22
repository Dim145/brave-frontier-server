package diag

import (
	"bytes"
	"testing"
	"time"

	"bfserver/internal/backup"
	"bfserver/internal/metrics"
)

func TestHealth(t *testing.T) {
	e := newFixture(t)
	e.back = backup.Snapshot{Read: true}
	reg := metrics.New()
	e.cfg.Metrics = func(b *bytes.Buffer) { reg.Write(b) }
	health := func() (Health, map[string]Finding, map[string]Figure) {
		h := New(e.cfg).Health(ctx, now)
		p, f := map[string]Finding{}, map[string]Figure{}
		for _, x := range h.Problems {
			p[x.Code] = x
		}
		for _, x := range h.Figures {
			f[x.Code] = x
		}
		return h, p, f
	}
	// A few requests say nothing, even failed ones; no backup is a point to look at.
	reg.ObserveHandler("Initialize", time.Millisecond, true)
	h, p, f := health()
	if f["game.errors"].State != FigureFew || p["health.game_errors"].Code != "" || h.Healthy || h.Severity != Soon || p["backup.no_destination"].Code == "" {
		t.Errorf("few requests: %+v", h)
	}
	// Two percent of errors: to look at, with the handler that fails.
	for range 98 {
		reg.ObserveHandler("UserInfo", 2*time.Millisecond, false)
	}
	reg.ObserveHandler("Initialize", time.Millisecond, true)
	if _, p, f = health(); f["game.errors"].State != FigureWatch || p["health.game_errors"].Severity != Soon || p["health.game_errors"].Facts.Name != "Initialize" || f["game.speed"].State != FigureOK {
		t.Errorf("two percent: %+v %+v", p, f)
	}
	// Slow, and failing a lot: players feel it, and it comes first.
	for range 100 {
		reg.ObserveHandler("MissionStart", 8*time.Second, true)
	}
	if h, p, f = health(); h.Severity != Urgent || f["game.errors"].State != FigureBroken || f["game.speed"].State != FigureBroken || h.Problems[0].Severity != Urgent || p["health.game_slow"].Severity != Urgent {
		t.Errorf("broken: %+v", h)
	}
	if f["database.speed"].State != FigureOK {
		t.Errorf("database: %+v", f["database.speed"])
	}
	// No figure at all: said, not guessed.
	e.cfg.Metrics = func(*bytes.Buffer) {}
	if h, _, _ = health(); len(h.Unchecked) == 0 || h.Unchecked[0].Check != "metrics" {
		t.Errorf("without figures: %+v", h)
	}
}
