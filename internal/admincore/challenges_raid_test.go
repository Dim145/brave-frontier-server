package admincore

// Batch W13: raids. Rooms and their state, a player's raid state, closing an abandoned
// room, correcting the class and the aube; no write to a raid table during an open run.

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

const raidT0 int64 = 1_800_000_000

// setCacheField sets an unexported field of the cache (tables written by hand).
func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// clockAt freezes the game clock.
func clockAt(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// raidTables returns a world, map 1, two missions (2000 of class 1 with four places, 2001
// of class 2 which raises the class), the class 2 reward.
func raidTables(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "raidWorldMst", []packets.RaidWorldMst{{ID: 1, Name: "WORLD1", WorldCode: "rw1"}})
	setCacheField(t, c, "raidMapMst", []packets.RaidMapMst{{MapID: 1, Name: "Moize Plains Lv. 1"}})
	setCacheField(t, c, "raidMissionMst", []packets.RaidMissionMst{
		{ID: 2000, Name: "Fire Eater", RcID: 1, MapID: 1, TimeLimit: 1800, Unk1: 4},
		{ID: 2001, Name: "Class up", RcID: 2, MapID: 1, TimeLimit: 2100, Unk1: 2, Unk2: 1, NeedMissionID: packets.I32CommaList{2000}},
	})
	setCacheField(t, c, "raidRcMst", []packets.RaidRcMst{{RcID: 2, RewardInfo: packets.StrCommaList{"4:20001:3:0:0"}}})
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// raidDump returns all rows of the raid tables, to check that a rejection wrote nothing.
func raidDump(t *testing.T, d *db.DB) string {
	t.Helper()
	var lines []string
	for _, table := range []string{"raid_user", "raid_room", "raid_room_member", "raid_room_mission", "raid_mission_user",
		"raid_mission_party", "raid_mission_boss", "raid_mission_event", "raid_mission_bag", "raid_mission_kill", "raid_chat",
		"raid_blacklist", "raid_clear", "raid_user_stat", "raid_equip_items"} {
		res := exec(t, d, "SELECT * FROM "+table+";")
		for _, row := range res.Rows() {
			cells := make([]string, 0, res.Columns())
			for i := 0; i < res.Columns(); i++ {
				cells = append(cells, res.ColumnName(i)+"="+row.At(i).String())
			}
			lines = append(lines, table+" "+strings.Join(cells, " "))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// sharedRoom returns a shared room in the lobby, held by master, with its members seen at seen.
func sharedRoom(t *testing.T, d *db.DB, mission string, seen int64, master string, others ...string) int64 {
	t.Helper()
	id := one(t, d, "INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, created_at, updated_at)"+
		" VALUES ('1', $1, $2, 0, 0, $3, $4) RETURNING room_id;", master, mission, seen, seen).Int64("room_id")
	for _, u := range append([]string{master}, others...) {
		if _, err := raid.LoadRaidUser(ctx, d, u); err != nil {
			t.Fatal(err)
		}
		exec(t, d, "INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES ($1, $2, 1, $3, $4);", id, u, seen, seen)
		exec(t, d, "UPDATE raid_user SET login_world_id = '1', login_room_id = $1 WHERE user_id = $2;", id, u)
	}
	return id
}

// startRaidRun opens a run of the room's mission, with the given players in it.
func startRaidRun(t *testing.T, d *db.DB, room int64, mission string, users ...string) raid.RaidRun {
	t.Helper()
	mst := raid.FindMission(mission)
	if mst == nil {
		t.Fatalf("unknown raid mission %s", mission)
	}
	run, err := raid.StartRun(ctx, d, itoa(room), *mst)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if err := raid.JoinRun(ctx, d, run, u, nil, *mst); err != nil {
			t.Fatal(err)
		}
	}
	return run
}

func wantRefusal(t *testing.T, label string, err error, code string) {
	t.Helper()
	e := AsError(err)
	if e == nil || e.Code != code {
		t.Fatalf("%s: %v, want refusal %s", label, err, code)
	}
}

func TestRaidRoomsAndClose(t *testing.T) {
	raidTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)

	lobby := sharedRoom(t, d, "2000", raidT0, "P1", "P2")
	field := sharedRoom(t, d, "2000", raidT0, "P3")
	run := startRaidRun(t, d, field, "2000", "P3")

	rooms, truncated, err := s.RaidRooms(ctx)
	if err != nil || truncated || len(rooms) != 2 {
		t.Fatalf("rooms: %d, %v, %v", len(rooms), truncated, err)
	}
	// Most recent first: the running room, then the lobby.
	if r := rooms[0]; r.ID != field || r.State != RaidRoomRunning || r.Run == nil || !r.Run.Open || r.Run.ID != run.ID ||
		r.MissionName != "Fire Eater" || r.WorldName != "WORLD1" || r.Capacity != 4 || r.Closable() {
		t.Fatalf("room on a run: %+v", r)
	}
	if r := rooms[1]; r.ID != lobby || r.State != RaidRoomLobby || r.Present() != 2 || r.MasterName != "Alice" || r.Closable() ||
		!r.Members[0].Master || r.Members[1].Name != "Bob" {
		t.Fatalf("lobby: %+v", r)
	}

	// An open run: closing is rejected and no raid table is touched.
	before := raidDump(t, d)
	_, err = s.CloseRaidRoom(ctx, admin, field, "test run")
	wantRefusal(t, "open run", err, "run_open")
	if got := raidDump(t, d); got != before {
		t.Fatalf("a raid table changed during an open run:\n%s\n---\n%s", before, got)
	}
	if r := lastAudit(t, d, "challenges.raid_room.close"); r.Result != audit.ResultRefused || r.TargetID != itoa(field) ||
		!strings.Contains(i18n.Decode("en", r.Error), "a run is open") {
		t.Fatalf("audit of the refusal: %+v", r)
	}
	// A lobby someone just visited: rejected too, nothing written.
	_, err = s.CloseRaidRoom(ctx, admin, lobby, "")
	wantRefusal(t, "live lobby", err, "room_in_use")
	if got := raidDump(t, d); got != before {
		t.Fatal("a refusal wrote to a raid table")
	}
	_, err = s.CloseRaidRoom(ctx, admin, 9999, "")
	wantRefusal(t, "unknown room", err, "room_not_found")

	// Ten minutes of silence: the lobby is abandoned, the run is still going.
	clockAt(t, raidT0+601)
	room, err := s.RaidRoom(ctx, lobby)
	if err != nil || room.State != RaidRoomAbandoned || !room.Closable() || !room.Why.IsZero() {
		t.Fatalf("abandoned lobby: %+v %v", room, err)
	}
	if room, _ = s.RaidRoom(ctx, field); room.State != RaidRoomRunning || !room.Members[0].InRun || room.Members[0].Hearts != 3 {
		t.Fatalf("run still open: %+v", room)
	}
	_, err = s.CloseRaidRoom(ctx, admin, field, "")
	wantRefusal(t, "open run, silent members", err, "run_open")

	// Closing the abandoned lobby: the game's function removes the members and clears their
	// connection ids; the audit row carries the before, the after and the reason.
	closed, err := s.CloseRaidRoom(ctx, admin, lobby, "ghost room")
	if err != nil || closed.Present() != 2 {
		t.Fatalf("closing: %+v %v", closed, err)
	}
	if n := one(t, d, "SELECT status FROM raid_room WHERE room_id = $1;", lobby).Int64("status"); n != int64(raid.KRoomClosed) {
		t.Fatalf("status %d", n)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM raid_room_member WHERE room_id = $1;", lobby).Int64("n"); n != 0 {
		t.Fatalf("%d member(s) remain", n)
	}
	if got := one(t, d, "SELECT login_room_id FROM raid_user WHERE user_id = 'P1';").String("login_room_id"); got != "" {
		t.Fatalf("login identifier kept: %q", got)
	}
	r := lastAudit(t, d, "challenges.raid_room.close")
	if r.Result != audit.ResultOK || r.ActorName != "admin" || !strings.Contains(i18n.Decode("en", r.Summary), "2 member(s) out") ||
		!strings.Contains(r.AfterJSON, "ghost room") || !strings.Contains(r.BeforeJSON, RaidRoomAbandoned) {
		t.Fatalf("audit of the closing: %+v", r)
	}
	_, err = s.CloseRaidRoom(ctx, admin, lobby, "")
	wantRefusal(t, "already closed", err, "room_closed")
	if rooms, _, _ = s.RaidRooms(ctx); len(rooms) != 1 || rooms[0].ID != field {
		t.Fatalf("open rooms after the closing: %+v", rooms)
	}

	// The run's time is over, but its member was seen less than thirty minutes ago: they
	// keep their result, the room is not abandoned.
	clockAt(t, raidT0+1801)
	exec(t, d, "UPDATE raid_room_member SET last_seen = $1 WHERE room_id = $2;", raidT0+1500, field)
	room, _ = s.RaidRoom(ctx, field)
	if room.State != RaidRoomResult || room.Run == nil || room.Run.Open || !room.Run.TimedOut {
		t.Fatalf("time elapsed, result held: %+v", room)
	}
	_, err = s.CloseRaidRoom(ctx, admin, field, "")
	wantRefusal(t, "result held", err, "room_in_use")

	// Later: abandoned. The game first records the timeout (result 4, not 3).
	clockAt(t, raidT0+1500+1801)
	if _, err = s.CloseRaidRoom(ctx, admin, field, ""); err != nil {
		t.Fatal(err)
	}
	if got := one(t, d, "SELECT result FROM raid_room_mission WHERE room_mission_id = $1;", run.ID).Int64("result"); got != int64(raid.KRunTimeUp) {
		t.Fatalf("result of the run: %d", got)
	}
	if rooms, _, _ = s.RaidRooms(ctx); len(rooms) != 0 {
		t.Fatalf("remaining rooms: %+v", rooms)
	}
	if room, err = s.RaidRoom(ctx, field); err != nil || room.State != RaidRoomClosed || room.ClosedAt == 0 {
		t.Fatalf("closed room read again: %+v %v", room, err)
	}
}

func TestRaidRoomResultHeld(t *testing.T) {
	raidTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	room := sharedRoom(t, d, "2000", raidT0, "P1", "P2")
	run := startRaidRun(t, d, room, "2000", "P1", "P2")
	if err := raid.FinishRun(ctx, d, run, raid.KRunWon); err != nil {
		t.Fatal(err)
	}
	// Run won, results not collected: twenty minutes of silence are not enough.
	clockAt(t, raidT0+1200)
	got, err := s.RaidRoom(ctx, room)
	if err != nil || got.State != RaidRoomResult || got.Members[0].StatusLabel().In("en") != "win to collect" || got.Run.ResultLabel().In("en") != "won" {
		t.Fatalf("result to collect: %+v %v", got, err)
	}
	_, err = s.CloseRaidRoom(ctx, admin, room, "")
	wantRefusal(t, "result to collect", err, "room_in_use")
	clockAt(t, raidT0+1801)
	if got, _ = s.RaidRoom(ctx, room); got.State != RaidRoomAbandoned {
		t.Fatalf("after thirty minutes: %+v", got)
	}
	// A kick row does not keep a result, but a recent visit keeps the room.
	exec(t, d, "UPDATE raid_room_member SET kicked = 1, last_seen = $1 WHERE room_id = $2 AND user_id = 'P2';", raidT0+1700, room)
	if got, _ = s.RaidRoom(ctx, room); got.State != RaidRoomLobby || got.Present() != 1 || got.Members[1].StatusLabel().In("en") != "kicked" {
		t.Fatalf("kicked, seen recently: %+v", got)
	}
}

func TestPlayerRaid(t *testing.T) {
	raidTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)

	if _, err := s.PlayerRaid(ctx, "nope"); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	// Without a raid_user row: the values of a new row, and reading does not create one.
	p, err := s.PlayerRaid(ctx, "P3")
	if err != nil || p.Known || p.Class != 1 || p.Aube != 3 || p.AubeMax != 3 || p.Permitted != 1 || p.OpenRun != nil {
		t.Fatalf("without a row: %+v %v", p, err)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM raid_user;").Int64("n"); n != 0 {
		t.Fatalf("the read created %d raid_user row(s)", n)
	}

	// The derived orbs are the game's, at any hour.
	exec(t, d, "INSERT INTO raid_user(user_id, rc, aube, aube_ts) VALUES ('P1', 2, 0, $1);", raidT0-4000)
	for _, at := range []int64{raidT0, raidT0 + 3199, raidT0 + 3200, raidT0 + 6800, raidT0 + 50000} {
		clockAt(t, at)
		p, err = s.PlayerRaid(ctx, "P1")
		if err != nil {
			t.Fatal(err)
		}
		game, err := raid.LoadRaidUser(ctx, d, "P1")
		if err != nil {
			t.Fatal(err)
		}
		if p.Aube != int64(game.Aube) || p.RestTimer != int64(game.RestTimer) || p.Class != int64(game.Rc) {
			t.Fatalf("at %d: admin %d orb(s), %d s; game %d, %d", at, p.Aube, p.RestTimer, game.Aube, game.RestTimer)
		}
	}
	clockAt(t, raidT0)
	if p, _ = s.PlayerRaid(ctx, "P1"); !p.Known || p.Class != 2 || p.Aube != 1 || p.RestTimer != 3200 || p.Permitted != 2 {
		t.Fatalf("P1: %+v", p)
	}
	exec(t, d, "INSERT INTO raid_clear(user_id, mission_id, cleared_at) VALUES ('P1', '2000', $1);", raidT0-50)
	exec(t, d, "INSERT INTO raid_user_stat(user_id, stat, value) VALUES ('P1', 'quest_clear', 4);")
	room := sharedRoom(t, d, "2000", raidT0, "P1")
	if p, _ = s.PlayerRaid(ctx, "P1"); len(p.Clears) != 1 || p.Clears[0].Name != "Fire Eater" || len(p.Stats) != 1 ||
		len(p.Rooms) != 1 || p.Rooms[0].ID != room || p.LoginRoom != itoa(room) {
		t.Fatalf("clears, archives, rooms: %+v", p)
	}

	// Bounds: audited rejections, nothing written.
	before := raidDump(t, d)
	n := func(v int64) *int64 { return &v }
	for label, ch := range map[string]RaidChange{"nothing": {}, "class 0": {Class: n(0)}, "class 8": {Class: n(8)},
		"aube -1": {Aube: n(-1)}, "aube 4": {Aube: n(4)}} {
		if _, _, err := s.SetPlayerRaid(ctx, admin, "P1", ch); AsError(err) == nil {
			t.Fatalf("%s: %v", label, err)
		}
		if r := lastAudit(t, d, "players.raid.update"); r.Result != audit.ResultRefused || r.TargetID != "P1" {
			t.Fatalf("%s: audit %+v", label, r)
		}
	}
	if _, _, err := s.SetPlayerRaid(ctx, admin, "nope", RaidChange{Class: n(2)}); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	if got := raidDump(t, d); got != before {
		t.Fatal("a refusal wrote to a raid table")
	}

	// Class and orbs corrected; below the cap, recharging restarts from now.
	b, a, err := s.SetPlayerRaid(ctx, admin, "P1", RaidChange{Class: n(5), Aube: n(2), Reason: "ticket 7"})
	if err != nil || b.Class != 2 || b.Aube != 1 || a.Class != 5 || a.Aube != 2 || a.Permitted != 2 {
		t.Fatalf("correction: %+v → %+v, %v", b, a, err)
	}
	row := one(t, d, "SELECT rc, aube, aube_ts FROM raid_user WHERE user_id = 'P1';")
	if row.Int64("rc") != 5 || row.Int64("aube") != 2 || row.Int64("aube_ts") != raidT0 {
		t.Fatalf("row: rc %d aube %d ts %d", row.Int64("rc"), row.Int64("aube"), row.Int64("aube_ts"))
	}
	r := lastAudit(t, d, "players.raid.update")
	if r.Result != audit.ResultOK || !strings.Contains(i18n.Decode("en", r.Summary), "class 2 → 5, orbs 1 → 2") || !strings.Contains(r.AfterJSON, "ticket 7") ||
		!strings.Contains(r.BeforeJSON, `"class":2`) {
		t.Fatalf("audit: %+v", r)
	}
	if game, _ := raid.LoadRaidUser(ctx, d, "P1"); game.Rc != 5 || game.Aube != 2 || game.RestTimer != 3600 {
		t.Fatalf("the game reads %+v", game)
	}
	// Full bar: no clock, like a new row.
	if _, a, err = s.SetPlayerRaid(ctx, admin, "P1", RaidChange{Aube: n(3)}); err != nil || a.Aube != 3 || a.RestTimer != 0 {
		t.Fatalf("full bar: %+v %v", a, err)
	}
	if ts := one(t, d, "SELECT aube_ts FROM raid_user WHERE user_id = 'P1';").Int64("aube_ts"); ts != 0 {
		t.Fatalf("aube_ts %d", ts)
	}
	// A player without a row: it is created as the game creates it.
	if _, a, err = s.SetPlayerRaid(ctx, admin, "P3", RaidChange{Class: n(3)}); err != nil || !a.Known || a.Class != 3 || a.Aube != 3 {
		t.Fatalf("row created: %+v %v", a, err)
	}
	if game, _ := raid.LoadRaidUser(ctx, d, "P3"); game.Rc != 3 || game.Aube != 3 {
		t.Fatalf("the game reads %+v", game)
	}
	// Without a change: audited, nothing written.
	before = raidDump(t, d)
	if _, _, err = s.SetPlayerRaid(ctx, admin, "P3", RaidChange{Class: n(3)}); err != nil {
		t.Fatal(err)
	}
	if got := raidDump(t, d); got != before {
		t.Fatal("a no-op correction wrote")
	}
}

// TestNoRaidWriteDuringOpenRun checks the batch's criterion. While a run is open, neither
// closing its room nor correcting an engaged player writes to a raid table; both
// rejections are audited; the end of the run makes them possible.
func TestNoRaidWriteDuringOpenRun(t *testing.T) {
	raidTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	room := sharedRoom(t, d, "2000", raidT0, "P1", "P2")
	run := startRaidRun(t, d, room, "2000", "P1") // P2 is a member, not yet in the run
	n := func(v int64) *int64 { return &v }

	for _, at := range []int64{raidT0, raidT0 + 900, raidT0 + 1799} {
		clockAt(t, at)
		before := raidDump(t, d)
		audits := one(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;").Int64("n")
		_, err := s.CloseRaidRoom(ctx, admin, room, "")
		wantRefusal(t, "fermeture", err, "run_open")
		for _, player := range []string{"P1", "P2"} {
			for _, ch := range []RaidChange{{Class: n(4)}, {Aube: n(0)}, {Class: n(2), Aube: n(1)}} {
				_, _, err := s.SetPlayerRaid(ctx, admin, player, ch)
				wantRefusal(t, "correction of "+player, err, "run_open")
				if r := lastAudit(t, d, "players.raid.update"); r.Result != audit.ResultRefused || r.TargetID != player ||
					!strings.Contains(i18n.Decode("en", r.Error), "open raid run") {
					t.Fatalf("audit of the refusal: %+v", r)
				}
			}
		}
		if got := raidDump(t, d); got != before {
			t.Fatalf("at %d, a raid table changed during the run:\n%s\n---\n%s", at, before, got)
		}
		if got := one(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log;").Int64("n"); got != audits+7 {
			t.Fatalf("%d audit row(s) for 7 refusals", got-audits)
		}
		if p, _ := s.PlayerRaid(ctx, "P2"); p.OpenRun == nil || p.OpenRun.ID != run.ID {
			t.Fatalf("open run of P2: %+v", p.OpenRun)
		}
	}
	// A player outside the run is not affected.
	if _, _, err := s.SetPlayerRaid(ctx, admin, "P3", RaidChange{Class: n(2)}); err != nil {
		t.Fatalf("player outside the run: %v", err)
	}
	// Once the run is over (here: timed out), the corrections go through.
	clockAt(t, raidT0+1800)
	if p, _ := s.PlayerRaid(ctx, "P1"); p.OpenRun != nil {
		t.Fatalf("run still open: %+v", p.OpenRun)
	}
	if _, a, err := s.SetPlayerRaid(ctx, admin, "P1", RaidChange{Class: n(4)}); err != nil || a.Class != 4 {
		t.Fatalf("correction after the run: %+v %v", a, err)
	}
}

func TestRaidClassesAndWorlds(t *testing.T) {
	raidTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	classes := RaidClasses()
	if len(classes) != RaidMaxClass {
		t.Fatalf("%d classes", len(classes))
	}
	if c := classes[0]; c.Class != 1 || c.Permitted != 1 || len(c.Missions) != 1 || c.Missions[0].Name != "Fire Eater" ||
		c.Missions[0].MapName != "Moize Plains Lv. 1" || c.Missions[0].Capacity != 4 || c.Missions[0].ClassUp {
		t.Fatalf("class 1: %+v", c)
	}
	if c := classes[1]; c.Permitted != 2 || !c.Missions[0].ClassUp || len(c.Missions[0].Needs) != 1 || c.Missions[0].Needs[0] != 2000 ||
		len(c.Rewards) != 1 || c.Missions[0].TimeLimit != 2100 {
		t.Fatalf("class 2: %+v", c)
	}
	if c := classes[6]; c.Permitted != 2 || len(c.Missions) != 0 {
		t.Fatalf("class 7: %+v", c)
	}
	sharedRoom(t, d, "2000", raidT0, "P1", "P2")
	sharedRoom(t, d, "2000", raidT0-700, "P3") // silent for more than ten minutes
	worlds, err := s.RaidWorlds(ctx)
	if err != nil || len(worlds) != 1 || worlds[0].Name != "WORLD1" || worlds[0].Members != 2 {
		t.Fatalf("worlds: %+v %v", worlds, err)
	}
}
