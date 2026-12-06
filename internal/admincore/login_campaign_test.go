package admincore

import (
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
)

// The calendar in service during the test: four days that pay a Gem.
func loadCalendar(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	text := `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]},{"day":2,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]},` +
		`{"day":3,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]},{"day":4,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":2}]}]`
	if err := os.WriteFile(filepath.Join(dir, "login_campaign.json"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	events.LoadLoginCampaignArchive(dir)
	t.Cleanup(func() { events.LoadLoginCampaignArchive(t.TempDir()) })
	if len(events.LoginCampaignDays()) != 4 {
		t.Fatalf("calendar: %d days", len(events.LoginCampaignDays()))
	}
}

func TestSetLoginCell(t *testing.T) {
	s, d := newService(t)
	loadCalendar(t)
	actor := AdminActor(1, "admin", "127.0.0.1")
	alice := gme.UserIdentity{GumiUserID: "GUMI-A1", UserID: "P1"}

	cell, err := s.PlayerLoginCell(ctx, "P1")
	if err != nil || cell.Day != 0 || cell.LastDay != "" || cell.Total != 4 || cell.Counted() || cell.Today == "" {
		t.Fatalf("new cell: %+v %v", cell, err)
	}
	if _, err := s.PlayerLoginCell(ctx, "nope"); err != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	// Rejections: out of bounds, unknown player; nothing is written, the rejection is logged.
	if _, _, err := s.SetLoginCell(ctx, actor, "P1", LoginCellChange{Day: 5}); AsError(err) == nil || AsError(err).Code != "out_of_bounds" {
		t.Fatalf("out of bounds: %v", err)
	}
	if _, _, err := s.SetLoginCell(ctx, actor, "nope", LoginCellChange{Day: 1}); err != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_login_campaign;").At(0).Int64("n"); n != 0 {
		t.Fatalf("a refusal wrote %d row(s)", n)
	}
	// Cell 3, counted today: the game keeps it, without paying anything.
	before, after, err := s.SetLoginCell(ctx, actor, "P1", LoginCellChange{Day: 3, Counted: true, Reason: "test run"})
	if err != nil || before.Day != 0 || after.Day != 3 || after.LastDay != after.Today || !after.Counted() {
		t.Fatalf("cell 3: %+v %+v %v", before, after, err)
	}
	st, err := events.AdvanceLoginCampaign(ctx, d, alice)
	if err != nil || st.CurrentDay != 3 || st.FirstForTheDay || st.TotalDays != 4 {
		t.Fatalf("cell held: %+v %v", st, err)
	}
	// Cell 3, not counted: the next login pays cell 4 (2 Gems as a gift).
	if _, after, err = s.SetLoginCell(ctx, actor, "P1", LoginCellChange{Day: 3}); err != nil || after.LastDay != "" || after.Counted() {
		t.Fatalf("cell 3 to pay: %+v %v", after, err)
	}
	st, err = events.AdvanceLoginCampaign(ctx, d, alice)
	if err != nil || st.CurrentDay != 4 || !st.FirstForTheDay {
		t.Fatalf("cell 4: %+v %v", st, err)
	}
	if cell, _ = s.PlayerLoginCell(ctx, "P1"); cell.Day != 4 || !cell.Counted() || !cell.Finished() {
		t.Fatalf("after the login: %+v", cell)
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1';").At(0).Int64("n"); n != 1 {
		t.Errorf("gifts of day 4: %d", n)
	}
	// Log: two writes, two rejections; before and after, with no other detail.
	recs, _ := audit.List(ctx, d, audit.Filter{Action: "players.login_calendar.update", Limit: 10})
	ok, refused := 0, 0
	for _, r := range recs {
		switch r.Result {
		case audit.ResultOK:
			ok++
		case audit.ResultRefused:
			refused++
		}
	}
	if ok != 2 || refused != 2 {
		t.Errorf("log: %d writes, %d refusals", ok, refused)
	}

	// Tokens and purchases, read-only.
	exec(t, d, "INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ('P1', '61', 40), ('P1', '8', 3), ('P2', '8', 9);")
	exec(t, d, "INSERT INTO user_exchange_purchases (user_id, shop, offer_id, count) VALUES ('P1', 'event@2970', '48-6-1', 2),"+
		" ('P1', 'event', '13-4-2', 1), ('P1', 'event-claim', '1001@w2970', 1);")
	ev, err := s.PlayerEvents(ctx, "P1")
	if err != nil || len(ev.Tokens) != 2 || ev.Tokens[0].Token != "8" || ev.Tokens[1].Count != 40 || len(ev.Purchases) != 3 ||
		ev.Purchases[0].Shop != "event" || ev.Purchases[2].Offer != "48-6-1" {
		t.Fatalf("events of the player: %+v %v", ev, err)
	}
	if _, err := s.PlayerEvents(ctx, "nope"); err != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
}
