package summon

// Extension X36: the {open_until} marker of a gate that rules.json opens for a while.

import (
	"testing"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

func TestApplyOpenNotes(t *testing.T) {
	useOracle(t) // gate 11960 is in the archive
	p := forge.ParseRules(`{"format": 1, "schedules": [
		{"id": "all-star", "gates": [11960], "open": "2026-12-01 00:00:00", "close": "2026-12-08 00:00:00"}]}`)
	if p.Snapshot == nil || len(p.RuleErrors) > 0 {
		t.Fatalf("rules: %s %+v", p.Error, p.RuleErrors)
	}
	caption := "[All Star]<br>{open_until}<br>5★"
	gates := func() []packets.GachaInfoMst {
		return []packets.GachaInfoMst{{ID: packets.I32Str(11960), CaptionMsg: caption}, {ID: packets.I32Str(2000), CaptionMsg: caption}}
	}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC).Unix()
	g := gates()
	applyOpenNotes(g, p.Snapshot, now)
	want := "[All Star]<br>Open until " + boundaryText(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC).Unix()) + "<br>5★"
	if g[0].CaptionMsg != want {
		t.Errorf("closing gate: %q, want %q", g[0].CaptionMsg, want)
	}
	if g[1].CaptionMsg != "[All Star]<br><br>5★" {
		t.Errorf("gate without a window: %q", g[1].CaptionMsg)
	}
	// Without rules.json the marker goes too.
	g = gates()
	applyOpenNotes(g, nil, now)
	if g[0].CaptionMsg != "[All Star]<br><br>5★" {
		t.Errorf("no rules: %q", g[0].CaptionMsg)
	}
}
