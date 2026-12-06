package main

// In-game pages (batch 128, reviews 5-05 and 5-07): a gate closed by rules.json is not
// shown; the table of languages by Friend ID does not stop keeping once full.

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

// /bf/web/gacha/html/index.php?gate=<id> (anonymous) served the pool and the rates of a
// gate that a rules.json window still closes (scheduled release); the game and the public
// site hide it.
func TestGameGateHidesClosedGate(t *testing.T) {
	pool := func(unit uint32) []packets.GachaPull {
		return []packets.GachaPull{{UnitID: packets.U32Int(unit), Weight: 1, Name: "Secret Unit"}}
	}
	gate := func(id int32, name string, units []packets.GachaPull) catalog.GateSource {
		return catalog.GateSource{Info: packets.GachaInfoMst{ID: packets.I32Str(id), Name: name}, Record: packets.GachaRecord{ID: packets.U32Int(id), Pool: units}}
	}
	later := time.Now().Add(24 * time.Hour).Unix() // the window only opens tomorrow
	closed := forge.ScheduleRule{ID: "closed-gate", Open: &later, Message: "Tomorrow", Targets: forge.Targets{Gates: []int32{2100}}}
	prev := catalog.Current()
	t.Cleanup(func() { catalog.Set(prev) })
	catalog.Set(catalog.Build(catalog.Sources{
		Gates: []catalog.GateSource{gate(2000, "Rare Summon", pool(1)), gate(2100, "Next Week Summon", pool(2)), gate(2200, "Ticket Summon", pool(3))},
		Tiles: []packets.GachaCategory{{ID: 1, DispOrder: 1, GachaIDList: "2000,2100"}},
		Live:  catalog.Live{Schedules: func() []forge.ScheduleRule { return []forge.ScheduleRule{closed} }},
	}))
	if st := catalog.Current().GateState(2100, time.Now()); st.Visible() || !st.Closed {
		t.Fatalf("setup: gate 2100 should be closed and hidden: %+v", st)
	}
	if g, ok := gameGate(2100); ok {
		t.Errorf("gate closed by rules.json served to the anonymous game page: %q, %d unit(s) (%+v)", g.Title, len(g.Units), g.Units)
	}
	if _, ok := gameGate(2000); !ok {
		t.Error("the open gate is no longer served")
	}
	// A ticket gate (neither rail nor rotation, not closed) stays served to whoever names it.
	if _, ok := gameGate(2200); !ok {
		t.Error("the ticket gate is no longer served")
	}
}

// After 4,096 invented Friend IDs (anonymous requests), the table kept nothing anymore:
// each page of each player redid its SQL query.
func TestGameLanguageTableFull(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()
	for _, q := range []string{
		"CREATE TABLE IF NOT EXISTS user_info (id TEXT PRIMARY KEY, friend_id TEXT);",
		"CREATE TABLE IF NOT EXISTS player_languages (user_id TEXT PRIMARY KEY, lang TEXT);",
		"INSERT INTO user_info (id, friend_id) VALUES ('u1', '111111111');",
		"INSERT INTO player_languages (user_id, lang) VALUES ('u1', 'fr');",
	} {
		if _, err := d.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	lang := gameLanguage(d, quiet, gameTextsTTL, func() time.Time { return now })
	ask := func(id string) string {
		return lang(httptest.NewRequest("GET", "/bf/web/contact?friendId="+id, nil))
	}
	for i := 0; i < maxGameLanguages; i++ {
		ask(strconv.Itoa(900000000 + i))
	}
	if got := ask("111111111"); got != "fr" {
		t.Fatalf("first read: %q", got)
	}
	if _, err := d.Exec(ctx, "UPDATE player_languages SET lang = 'es' WHERE user_id = 'u1';"); err != nil {
		t.Fatal(err)
	}
	// Same instant, within the keep delay: the kept response is expected.
	if got := ask("111111111"); got != "fr" {
		t.Errorf("Friend ID not kept once the table is full: the database is read again on every page (%q)", got)
	}
	// Once the delay has passed, the language is reread.
	now = now.Add(gameTextsTTL)
	if got := ask("111111111"); got != "es" {
		t.Errorf("after the keep delay: %q (want es)", got)
	}
}
