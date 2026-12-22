package diag

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/backup"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	now   = time.Unix(1_800_000_000, 0) // Friday 15 January 2027, 08:00 UTC
	actor = admincore.SystemActor()
)

const day = 86400

func gachaRow(id, name, gems, detail string) string {
	return `{"7Ffmi96v":"` + id + `","4N27mkt1":"` + name + `","S1oz60Hc":"2","03UGMHxF":"` + gems + `","J3stQ7jd":"0",` +
		`"1Dg0vUX3":"bg.png","W9ABuJj2":"btn.png","uKYf13AH":"door.png","3sdHQb69":"","W2c9g0Je":"` + detail + `"}`
}

// The image: gate 1000 on a fixed tile, opened by a ticket; 3000 and 4000 in the rotation, one
// a week.
var image = map[string]string{
	"mst/gacha_mst.json": `{"5Y4GJeo3":[` + gachaRow("1000", "Rare", "5", "") + `,` + gachaRow("3000", "Fire", "5", "") + `,` +
		gachaRow("4000", "Water", "5", "") + `,` + gachaRow("5000", "", "0", "") + `]}`,
	"mst/gacha_category_mst.json":   `{"IBs49NiH":[{"vx9uyQVQ":"1","In7lGGLn":"t1.png","2r4EoNt4":1,"3rCmq58M":"1000","qA7M9EjP":0,"SzV0Nps7":2147483647}]}`,
	"mst/summon_ticket_v2_mst.json": `{"hE1d083b":[{"b0D2iq2d":"1","7Ffmi96v":"1000","s35idar9":"Spring","b38adb8i":"spring.png"}]}`,
	"archive/gacha.json": `[{"id":1000,"priority":1,"pool":[{"unit_id":10,"weight":100,"name":"A"}]},` +
		`{"id":3000,"priority":3,"pool":[{"unit_id":30,"weight":1,"name":"C"}]},{"id":4000,"priority":4,"pool":[{"unit_id":20,"weight":1,"name":"B"}]},` +
		`{"id":5000,"priority":5,"pool":[{"unit_id":99,"weight":1,"name":"Ghost"}]}]`,
	"archive/summon_rotation.json": `{"about":"test","first_week":"2026-10-26","grace_seconds":900,"default_art":"def.png","after_tile":3,` +
		`"slot_tiles":[21],"pool":[{"gate":3000,"art":"fire.png"},{"gate":4000,"art":"water.png"}]}`,
	"archive/event_rotation.json": `{"about":"","first_week":"2026-10-26","grace_seconds":900,"pool":[{"name":"Gods","token":48,"payouts":[],"offers":[]}]}`,
	"archive/login_campaign.json": `[{"day":1,"rewards":[]},{"day":25,"rewards":[]}]`,
}

type fixture struct {
	t     *testing.T
	s     *Service
	d     *db.DB
	core  *admincore.Service
	dir   string // the image
	root  string // the overlay
	cfg   Config
	files map[string]bool
	rules *forge.RulesSnapshot
	miss  int
	back  backup.Snapshot
	push  func() (bool, error)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *fixture) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.d.Exec(ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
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
	clock := func() time.Time { return now }
	e := &fixture{t: t, d: d, dir: t.TempDir(), rules: &forge.RulesSnapshot{}, push: func() (bool, error) { return true, nil }, back: backup.Snapshot{Read: true},
		files: map[string]bool{"gacha/t1.png": true, "gacha/fire.png": true, "gacha/water.png": true, "gacha/def.png": true}}
	e.root = filepath.Join(e.dir, "balance")
	for p, text := range image {
		write(t, filepath.Join(e.dir, p), text)
	}
	if err := os.MkdirAll(e.root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"P1", "P2", "P3"} {
		e.exec("INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", "G"+p)
		e.exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ($1, $2, '', $3, 12, 100, 5000, 40);", p, "G"+p, "Name "+p)
	}
	e.core = admincore.New(admincore.Options{DB: d, Now: clock, Log: quiet})
	ov := overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(e.dir, "mst"), ArchiveRoot: filepath.Join(e.dir, "archive"),
		DB: d, Log: quiet, Now: clock, Restart: func() error { return nil }})
	snap := catalog.Build(catalog.Sources{Now: clock,
		Units:    []packets.UnitMst{{ID: 10, Rarity: 5, UnitName: "A"}, {ID: 20, Rarity: 7, UnitName: "B"}, {ID: 30, Rarity: 4, UnitName: "C"}},
		Items:    []packets.ItemMst{{ID: 20000, Name: "Cure"}},
		Areas:    []packets.AreaMst{{AreaID: 100, Name: "Vortex", LandID: 1}},
		Dungeons: []packets.DungeonMst{{DungeonID: 1000, Name: "Metal Parade", AreaID: 100}, {DungeonID: 1001, Name: "Weekend", AreaID: 100}, {DungeonID: 1002, Name: "Prairie"}},
		Missions: []packets.MissionMst{{ID: 1, NameKey: "Metal 1", AreaID: 100, DungeonID: 1000}, {ID: 2, NameKey: "Lost", DungeonID: 1002}},
		Gates: []catalog.GateSource{{Info: packets.GachaInfoMst{ID: 1000, Name: "Rare", Gems: 5},
			Record: packets.GachaRecord{ID: 1000, Pool: []packets.GachaPull{{UnitID: 10, Weight: 1, Name: "A"}}}}},
		Tiles: []packets.GachaCategory{{ID: 1, DispOrder: 1, Img: "t1.png", GachaIDList: "1000"}},
	})
	e.cfg = Config{DB: d, Core: e.core, Log: quiet,
		Overlay: func() *overlay.Service { return ov },
		Catalog: func() *catalog.Snapshot { return snap },
		Rules:   func() *forge.RulesSnapshot { return e.rules },
		Mission: func() catalog.MissionLive {
			return catalog.MissionLive{Archived: func(id int32) bool { return id == 1 }, Needs: func(id int32) []int32 { return nil },
				Vortex: func() catalog.VortexSources {
					src := catalog.VortexSources{Keyed: []int32{1000}}
					src.Day[5], src.Day[6] = []int32{1001}, []int32{1001}
					return src
				}}
		},
		Keys: func() []packets.DungeonKeyMst {
			return []packets.DungeonKeyMst{{ID: 7, Name: "Metal Key", DungeonID: 1000}}
		},
		Featured: func(int64) ([]int32, int64) { return nil, 0 },
		HasFile:  func(rel string) bool { return e.files[rel] }, MissingFiles: func() int { return e.miss },
		Backup:          func() backup.Snapshot { return e.back },
		PushHealth:      func(context.Context) (bool, error) { return e.push() },
		ClientLacksUnit: func(u uint32) bool { return false },
	}
	e.s = New(e.cfg)
	return e
}

func codes(list []Finding) []string {
	out := []string{}
	for _, f := range list {
		out = append(out, f.Code)
		if f.Text == "" || f.Severity.rank() < 0 {
			out = append(out, "INCOMPLETE")
		}
	}
	return out
}

func find(t *testing.T, list []Finding, code string) Finding {
	t.Helper()
	i := slices.IndexFunc(list, func(f Finding) bool { return f.Code == code })
	if i < 0 {
		t.Fatalf("%s missing from %v", code, codes(list))
	}
	return list[i]
}

func (e *fixture) todo() Todo { return e.s.Todo(ctx, now, TodoOptions{}) }

func (e *fixture) campaign(title string, gems, at int64, repeat string) admincore.Campaign {
	e.t.Helper()
	c, err := e.core.SaveCampaign(ctx, actor, 0, admincore.CampaignInput{Title: title, Target: admincore.CampaignTarget{All: true},
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: gems}}, ScheduledAt: at, Repeat: repeat})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *fixture) send(c admincore.Campaign) {
	e.t.Helper()
	if _, err := e.core.LaunchCampaign(ctx, actor, c.ID, true); err != nil {
		e.t.Fatal(err)
	}
	if err := e.core.RunCampaign(ctx, c.ID); err != nil {
		e.t.Fatal(err)
	}
}

func TestTodoNothing(t *testing.T) {
	e := newFixture(t)
	got := e.todo()
	if len(got.Items) != 0 || len(got.Unchecked) != 0 || got.Urgent+got.Soon+got.Info != 0 {
		t.Fatalf("healthy server: %v %v", codes(got.Items), got.Unchecked)
	}
}

// Backups whose state was not read are not good backups.
func TestTodoBackupsUnread(t *testing.T) {
	e := newFixture(t)
	e.back = backup.Snapshot{}
	if got := e.todo(); len(got.Unchecked) != 1 || got.Unchecked[0].Check != "backups" {
		t.Errorf("unchecked: %v", got.Unchecked)
	}
}

func TestTodoOneOfEach(t *testing.T) {
	e := newFixture(t)
	week := gme.GameWeekAt(now.Unix())
	// Which gate is featured this week, and which next.
	set, err := e.s.gates()
	if err != nil {
		t.Fatal(err)
	}
	weeks, ok := set.weeks(week, 2)
	if !ok || len(weeks[0]) != 1 || weeks[0][0] == weeks[1][0] {
		t.Fatalf("weeks %v %v", weeks, ok)
	}
	art := map[uint32]string{3000: "gacha/fire.png", 4000: "gacha/water.png"}
	delete(e.files, art[weeks[1][0]])
	// The gate of this week loses its units on disk; the file waits for a restart too.
	e.s.cfg.ClientLacksUnit = func(u uint32) bool { return u == 20 || u == 30 }
	write(t, filepath.Join(e.root, "server/mst/unit_type_mst.json"), `{"format":1,"rows":[]}`)
	write(t, filepath.Join(e.root, "server/rules.json"), `{"format":`)
	e.exec("INSERT INTO admin_overlay_schedule (run_at, label, paths, changes, state, error, created_at, done_at) VALUES ($1, 'Xmas', 'news/posts.json', '[]', 'failed', 'it changed since', 0, $1);", now.Unix()-day)
	e.exec("INSERT INTO admin_overlay_schedule (run_at, label, paths, changes, state, created_at) VALUES ($1, 'Late', 'news/posts.json', '[]', 'pending', 0);", now.Unix()-3600)

	failed := e.campaign("Series", 5, now.Unix()+day, admincore.CampaignWeekly)
	e.exec("UPDATE admin_gift_campaigns SET state = 'failed', started_at = $1, delivered = 1, error = 'disk full' WHERE id = $2;", now.Unix()-60, failed.ID)
	e.exec("INSERT INTO admin_gift_deliveries (campaign_id, user_id, present_ids, delivered_at) VALUES ($1, 'P1', '', $2);", failed.ID, now.Unix()-60)
	late := e.campaign("Forgotten", 5, now.Unix()+day, "")
	e.exec("UPDATE admin_gift_campaigns SET state = 'scheduled', scheduled_at = $1 WHERE id = $2;", now.Unix()-3600, late.ID)
	stalled := e.campaign("Half", 5, 0, "")
	e.exec("UPDATE admin_gift_campaigns SET state = 'running', started_at = $1 WHERE id = $2;", now.Unix()-7200, stalled.ID)
	draft := e.campaign("Draft", 5, now.Unix()+3*day, "")
	e.campaign("No date", 5, 0, "") // nothing to say: it is sent by hand

	e.exec("INSERT INTO user_login_campaign (user_id, current_day) VALUES ('P1', 25), ('P2', 3);")
	e.miss = 4
	e.push = func() (bool, error) { return true, errors.New("refused") }
	e.back = backup.Snapshot{Read: true, Settings: backup.Settings{Enabled: true, IntervalS: day},
		LastBackup: backup.Run{ID: 1, FinishedAt: now.Unix() - 3*day}, LastBackupFailure: backup.Run{ID: 2, FinishedAt: now.Unix() - day}}
	e.exec("INSERT INTO admin_accounts (login, login_key, role, password_hash, must_change_password, created_at, updated_at) VALUES ('admin', 'admin', 'owner', 'x', 1, 0, 0);")

	got := e.todo()
	if len(got.Unchecked) != 0 {
		t.Fatalf("unchecked: %v", got.Unchecked)
	}
	for _, code := range []string{"overlay.restart_pending", "overlay.file_refused", "overlay.schedule_failed", "overlay.schedule_late",
		"gate.no_tile_image", "gate.pool_broken", "gift.send_failed", "gift.late", "gift.stalled", "gift.draft_not_scheduled",
		"login.calendar_finished", "backup.failed", "backup.late", "backup.agent_silent", "files.missing", "push.unreachable", "admin.default_account"} {
		if f := find(t, got.Items, code); f.Module == "" || f.Action == nil || !strings.HasPrefix(f.Action.Path, "/") {
			t.Errorf("%s: incomplete %+v", code, f)
		}
	}
	if slices.Contains(codes(got.Items), "INCOMPLETE") || slices.Contains(codes(got.Items), "events.none_planned") {
		t.Errorf("items %v", codes(got.Items))
	}
	if f := find(t, got.Items, "gate.no_tile_image"); f.Facts.ID != itoa(weeks[1][0]) || int64(f.Facts.At) != gme.GameWeekStart(week+1) || f.Severity != Urgent {
		t.Errorf("image: %+v", f)
	}
	if f := find(t, got.Items, "gift.send_failed"); f.Facts.Count != 2 || f.Facts.Total != 3 || f.Facts.Reason != "series_stopped" || f.Facts.Message != "disk full" {
		t.Errorf("failed campaign: %+v", f)
	}
	if f := find(t, got.Items, "gift.draft_not_scheduled"); f.Facts.ID != itoa(draft.ID) || f.Facts.Reason != "" {
		t.Errorf("draft: %+v", f)
	}
	if f := find(t, got.Items, "login.calendar_finished"); f.Facts.Count != 1 {
		t.Errorf("calendar: %+v", f)
	}
	if f := find(t, got.Items, "overlay.schedule_failed"); f.Facts.Message != "it changed since" || f.Facts.Name != "Xmas" {
		t.Errorf("scheduled change: %+v", f)
	}
	for i := 1; i < len(got.Items); i++ {
		if got.Items[i-1].Severity.rank() > got.Items[i].Severity.rank() {
			t.Fatalf("not sorted: %v", codes(got.Items))
		}
	}
	if got.Urgent+got.Soon+got.Info != len(got.Items) {
		t.Errorf("counts %d %d %d", got.Urgent, got.Soon, got.Info)
	}
	// Without the right to see the accounts, the item is not there.
	for _, f := range e.s.Todo(ctx, now, TodoOptions{WithoutAccounts: true}).Items {
		if f.Module == "accounts" {
			t.Error("account shown")
		}
	}
	// Read-only, and the same answer twice.
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(e.todo())
	if string(a) != string(b) {
		t.Error("not deterministic")
	}
}

func TestTodoRotationsEmptyAndBroken(t *testing.T) {
	e := newFixture(t)
	write(t, filepath.Join(e.dir, "archive/summon_rotation.json"), `{"about":"","first_week":"2026-10-26","grace_seconds":0,"default_art":"","after_tile":3,"slot_tiles":[21],"pool":[]}`)
	write(t, filepath.Join(e.dir, "archive/event_rotation.json"), `{"about":"","first_week":"2026-10-26","grace_seconds":0,"pool":[]}`)
	e.s = New(e.cfg)
	got := e.todo()
	find(t, got.Items, "gates.no_featured")
	if f := find(t, got.Items, "events.none_planned"); f.Facts.Count != planWeeks || f.Severity != Soon {
		t.Errorf("events: %+v", f)
	}

	// A file that cannot be read: its check is reported as not run, the others go on.
	e = newFixture(t)
	write(t, filepath.Join(e.dir, "archive/summon_rotation.json"), `{`)
	e.miss = 1
	got = e.todo()
	if len(got.Unchecked) != 1 || got.Unchecked[0].Check != "gates" {
		t.Errorf("unchecked %v", got.Unchecked)
	}
	find(t, got.Items, "files.missing")
}

func (e *fixture) diagnose(q PlayerQuery) []Finding {
	e.t.Helper()
	r, err := e.s.PlayerDiagnose(ctx, q, now)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []Finding
	for _, f := range r.Findings {
		if f.Module != "players" || f.Complaint == "" {
			e.t.Errorf("incomplete %+v", f)
		}
		out = append(out, f.Finding)
	}
	return out
}

func TestPlayerGifts(t *testing.T) {
	e := newFixture(t)
	if got := codes(e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintMissingGift})); !slices.Equal(got, []string{"gift.box_empty"}) {
		t.Fatalf("nothing sent: %v", got)
	}
	waiting := e.campaign("Waiting", 1, 0, "")
	e.send(waiting)
	claimed := e.campaign("Claimed", 2, 0, "")
	e.send(claimed)
	e.exec("UPDATE user_presents SET is_receipt = 1, receipt_date = $1 WHERE user_id = 'P1' AND target_cnt = 2;", now.Unix()+5)
	gone := e.campaign("Gone", 3, 0, "")
	e.send(gone)
	e.exec("DELETE FROM user_presents WHERE user_id = 'P1' AND target_cnt = 3;")
	others := e.campaign("Others", 4, 0, "")
	e.exec("UPDATE admin_gift_campaigns SET target_json = '{\"ids\":[\"P2\"]}' WHERE id = $1;", others.ID)
	e.send(others)
	failed := e.campaign("Failed", 5, 0, "")
	e.exec("UPDATE admin_gift_campaigns SET state = 'failed', started_at = $1, error = 'boom' WHERE id = $2;", now.Unix(), failed.ID)
	missed := e.campaign("Missed", 6, 0, "")
	e.exec("UPDATE admin_gift_campaigns SET state = 'done', started_at = $1 WHERE id = $2;", now.Unix(), missed.ID)
	planned := e.campaign("Planned", 7, now.Unix()+day, "")
	if _, err := e.core.ScheduleCampaign(ctx, actor, planned.ID, true); err != nil {
		t.Fatal(err)
	}
	got := e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintMissingGift})
	for code, id := range map[string]int64{"gift.waiting": waiting.ID, "gift.claimed": claimed.ID, "gift.withdrawn": gone.ID, "gift.not_targeted": others.ID,
		"gift.not_delivered": failed.ID, "gift.missed": missed.ID, "gift.scheduled": planned.ID} {
		if f := find(t, got, code); f.Facts.ID != itoa(id) {
			t.Errorf("%s: %+v", code, f)
		}
	}
	if f := find(t, got, "gift.not_targeted"); f.Facts.Reason != admincore.MissNotListed {
		t.Errorf("reason %+v", f)
	}
	if f := find(t, got, "gift.box_waiting"); f.Facts.Count != 1 {
		t.Errorf("box %+v", f)
	}
	if got[0].Code != "gift.not_delivered" {
		t.Errorf("first: %v", codes(got))
	}
}

// CampaignMiss explains what campaignPlayers decides: both agree on every kind of filter.
func TestCampaignMissAgrees(t *testing.T) {
	e := newFixture(t)
	e.exec("UPDATE user_info SET level = 50, friend_id = '123456789' WHERE id = 'P2';")
	e.exec("UPDATE user_info SET sandbox_at = 5 WHERE id = 'P3';")
	e.exec("UPDATE gumi_live_users SET last_login_at = $1, created_at = $2 WHERE id = 'GP1';", now.Unix()-day, now.Unix()-10*day)
	all, err := e.core.PreviewCampaign(ctx, admincore.CampaignTarget{All: true, Sandbox: true}, 10)
	if err != nil || len(all.Sample) != 3 {
		t.Fatalf("players %+v %v", all, err)
	}
	for _, target := range []admincore.CampaignTarget{{All: true}, {All: true, Sandbox: true}, {IDs: []string{"P1"}}, {IDs: []string{"123 456 789"}},
		{MinLevel: 20}, {MaxLevel: 20}, {ActiveDays: 3}, {InactiveDays: 3}, {NewDays: 20}, {WithAccount: true}, {RegisteredAfter: now.Unix() - 20*day}, {RegisteredBefore: now.Unix() - 20*day}} {
		p, err := e.core.PreviewCampaign(ctx, target, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, one := range all.Sample {
			in := slices.ContainsFunc(p.Sample, func(x admincore.CampaignPlayer) bool { return x.ID == one.ID })
			if miss := admincore.CampaignMiss(one, target, now.Unix(), 0); in != (miss == admincore.MissNone) {
				t.Errorf("target %+v, player %s: targeted %v, reason %q", target, one.ID, in, miss)
			}
		}
	}
}

func TestPlayerUnits(t *testing.T) {
	e := newFixture(t)
	if got := e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintLostUnit}); len(got) != 1 || got[0].Code != "unit.no_trace" {
		t.Fatalf("no trace: %v", codes(got))
	}
	unit := func(species int) {
		e.exec("INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ('P1', $1, 1, 1, 1, 1, 1);", species)
	}
	unit(10)
	e.exec("INSERT INTO user_unit_dictionary (user_id, unit_id) VALUES ('P1', 20);")
	for species, want := range map[int32]string{10: "unit.owned", 20: "unit.owned_before", 30: "unit.never_owned"} {
		find(t, e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintLostUnit, Unit: species}), want)
	}
	unit(20)
	unit(20)
	res, err := e.d.Exec(ctx, "SELECT MAX(user_unit_id) AS id FROM user_units;")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.core.DeleteUnit(ctx, actor, "P1", res.At(0).Int64("id"), admincore.UnitDelete{Reason: "duplicate"}); err != nil {
		t.Fatal(err)
	}
	e.exec("INSERT INTO shop_purchases (offer_id, offer_version, user_id, quantity, window_key, channel, request_key, cost_json, rewards_json, consumed_units, created_at)"+
		" VALUES (1, 1, 'P1', 1, 0, 'web', 'k', '[]', '[]', '[{\"user_unit_id\":9,\"unit_id\":30,\"level\":40}]', $1);", now.Unix()-day)
	e.exec("INSERT INTO user_presents (user_id, present_type, target_id, present_date) VALUES ('P1', 6, '10', $1);", now.Unix())
	e.exec("UPDATE user_info SET max_unit_count = $1 WHERE id = 'P1';", 2-int64(gme.KBaseUnitBoxSlots))
	got := e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintLostUnit})
	if f := find(t, got, "unit.deleted_by_admin"); f.Facts.ID != "20" || f.Facts.Message != "duplicate" {
		t.Errorf("deleted: %+v", f)
	}
	if f := find(t, got, "unit.paid_to_shop"); f.Facts.ID != "30" || f.Facts.Count != 40 {
		t.Errorf("shop: %+v", f)
	}
	find(t, got, "unit.in_presents")
	find(t, got, "unit.box_full")
}

func TestPlayerStuckAndLogin(t *testing.T) {
	e := newFixture(t)
	if got := codes(e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintStuck})); !slices.Equal(got, []string{"fight.none", "session.none"}) {
		t.Errorf("not stuck: %v", got)
	}
	e.exec("UPDATE user_info SET open_mission_id = 1 WHERE id = 'P1';")
	e.exec("UPDATE gumi_live_users SET token_hash = 'x', last_login_at = $1 WHERE id = 'GP1';", now.Unix()-3*3600)
	find(t, e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintStuck}), "fight.open")
	e.exec("INSERT INTO user_mission_runs (user_id, mission_id, started_at) VALUES ('P1', 1, $1);", now.Unix()-2*3600)
	got := e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintStuck})
	if f := find(t, got, "fight.stale"); f.Severity != Soon || f.Action.ID != "end_session" || !strings.Contains(f.Text, "2 hours") || !strings.Contains(f.Text, "Metal 1") {
		t.Errorf("stale: %+v", f)
	}
	find(t, got, "session.open")

	login := func() []Finding { return e.diagnose(PlayerQuery{Player: "P1", Complaint: ComplaintCannotLogin}) }
	find(t, login(), "account.none")
	find(t, login(), "login.last")
	e.exec("INSERT INTO player_accounts (user_id, username, username_key, password_hash, created_at, updated_at) VALUES ('P1', 'Hero', 'hero', 'x', 0, 0);")
	find(t, login(), "account.ok")
	e.exec("UPDATE player_accounts SET failed_attempts = 3;")
	find(t, login(), "account.wrong_password")
	e.exec("UPDATE player_accounts SET failed_attempts = 10, locked_until = $1;", now.Unix()+600)
	e.exec("UPDATE gumi_live_users SET unbound_at = $1 WHERE id = 'GP1';", now.Unix()-60)
	if got := login(); got[0].Code != "account.locked" || got[0].Facts.Until != Time(now.Unix()+600) {
		t.Errorf("locked: %+v", got[0])
	}
	find(t, login(), "device.unbound")
	e.exec("INSERT INTO account_transfers (from_gumi_user_id, from_user_id, to_gumi_user_id, to_user_id, via, created_at) VALUES ('GOLD', '', 'GP1', 'P1', 'code', $1);", now.Unix()-300)
	if f := find(t, login(), "device.arrived"); f.Facts.Reason != "code" || int64(f.Facts.At) != now.Unix()-300 {
		t.Errorf("transfer: %+v", f)
	}
	e.exec("INSERT INTO account_transfers (from_gumi_user_id, from_user_id, to_gumi_user_id, to_user_id, via, created_at) VALUES ('GP1', 'P1', 'GNEW', 'P2', 'code', $1);", now.Unix()-100)
	find(t, login(), "device.left")
	b, _ := json.Marshal(login())
	if strings.Contains(string(b), "password_hash") {
		t.Error("hash in the answer")
	}

	if _, err := e.s.PlayerDiagnose(ctx, PlayerQuery{Player: "nobody"}, now); !errors.Is(err, admincore.ErrNoPlayer) {
		t.Errorf("unknown player: %v", err)
	}
	if _, err := e.s.PlayerDiagnose(ctx, PlayerQuery{Player: "P1", Complaint: "sad"}, now); !errors.Is(err, ErrInput) {
		t.Errorf("unknown complaint: %v", err)
	}
	r, err := e.s.PlayerDiagnose(ctx, PlayerQuery{Player: "P1"}, now)
	if err != nil || r.Complaint != ComplaintAll || len(r.Findings) < 6 {
		t.Errorf("all: %+v %v", r, err)
	}
}

func (e *fixture) explain(kind string, id int32, at time.Time, p *Proposal) Opening {
	e.t.Helper()
	o, err := e.s.OpeningExplain(ctx, Subject{Kind: kind, ID: id}, at, p)
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

func ptr(n int64) *int64 { return &n }

func TestOpeningExplain(t *testing.T) {
	e := newFixture(t)
	t0 := now.Unix()
	if o := e.explain(SubjectMission, 1, now, nil); !o.Open || o.DecidedBy.Code != LevelKey || o.Next != nil {
		t.Errorf("keyed: %+v", o)
	}
	if o := e.explain(SubjectArea, 100, now, nil); !o.Open || o.DecidedBy.Code != LevelDefault {
		t.Errorf("default: %+v", o)
	}
	if o := e.explain(SubjectMission, 2, now, nil); o.Open || o.DecidedBy.Code != LevelBattle {
		t.Errorf("no battle: %+v", o)
	}
	// Friday: the weekend dungeon opens on Saturday at midnight, and closes on Monday.
	saturday := time.Date(2027, 1, 16, 0, 0, 0, 0, gme.LocalZone())
	o := e.explain(SubjectDungeon, 1001, now, nil)
	if o.Open || o.DecidedBy.Code != LevelDay || o.Next == nil || !o.Next.Opens || o.Next.At.Time().Unix() != saturday.Unix() || o.Next.Level != LevelDay {
		t.Errorf("day: %+v %+v", o, o.Next)
	}
	if o = e.explain(SubjectDungeon, 1001, saturday, nil); !o.Open || o.Next == nil || int64(o.Next.At) != saturday.Unix()+2*day {
		t.Errorf("weekend: %+v", o)
	}
	// A window on the area reaches the mission.
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{{ID: "winter", Open: ptr(t0 + day), Close: ptr(t0 + 3*day), Message: "Soon.", Targets: forge.Targets{Areas: []int32{100}}}},
		Unlocks: []forge.UnlockRule{{ID: "first", Targets: forge.Targets{Missions: []int32{1}}, Needs: []int32{2}}}}
	o = e.explain(SubjectMission, 1, now, nil)
	if o.Open || o.DecidedBy.Code != LevelWindow || o.DecidedBy.Message != "Soon." || !slices.Equal(o.DecidedBy.Rules, []string{"winter"}) ||
		o.DecidedBy.On == nil || o.DecidedBy.On.Kind != SubjectArea || o.Next == nil || int64(o.Next.At) != t0+day {
		t.Errorf("window: %+v", o)
	}
	if len(o.Conditions) != 1 || !strings.Contains(o.Conditions[0], "Lost") {
		t.Errorf("conditions: %v", o.Conditions)
	}
	if o = e.explain(SubjectMission, 1, time.Unix(t0+2*day, 0), nil); !o.Open || o.Next == nil || o.Next.Opens || int64(o.Next.At) != t0+3*day {
		t.Errorf("window open: %+v", o)
	}
	// The event of the week opens the dungeon whatever its windows.
	e.s.cfg.Featured = func(int64) ([]int32, int64) { return []int32{1000}, 0 }
	if o = e.explain(SubjectDungeon, 1000, now, nil); !o.Open || !slices.ContainsFunc(o.Levels, func(l Level) bool { return l.Code == LevelFeatured }) {
		t.Errorf("featured: %+v", o)
	}
	if o = e.explain(SubjectGate, 1000, now, nil); !o.Open || o.DecidedBy.Code != LevelRail || o.Subject.Name == "" {
		t.Errorf("gate: %+v", o)
	}
	for _, sub := range []Subject{{Kind: SubjectMission, ID: 999}, {Kind: SubjectDungeon, ID: 999}, {Kind: SubjectArea, ID: 999}, {Kind: SubjectGate, ID: 999}} {
		if _, err := e.s.OpeningExplain(ctx, sub, now, nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v: %v", sub, err)
		}
	}
	if _, err := e.s.OpeningExplain(ctx, Subject{Kind: "planet", ID: 1}, now, nil); !errors.Is(err, ErrInput) {
		t.Errorf("kind: %v", err)
	}
}

// TestAreaFollowsItsDungeons: an area whose dungeons are all closed is closed, and opens with the
// first of them; one dungeon without hours keeps it open.
func TestAreaFollowsItsDungeons(t *testing.T) {
	e := newFixture(t)
	t0 := now.Unix()
	saturday := time.Date(2027, 1, 16, 0, 0, 0, 0, gme.LocalZone())
	// The keyed dungeon closed for good, the other on its Vortex days: the weekend only.
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{{ID: "over", Close: ptr(t0 - day), Targets: forge.Targets{Dungeons: []int32{1000}}}}}
	o := e.explain(SubjectArea, 100, now, nil)
	if o.Open || o.DecidedBy.Code != LevelDungeons || o.Next == nil || !o.Next.Opens || int64(o.Next.At) != saturday.Unix() || o.Next.Level != LevelDungeons {
		t.Errorf("all closed on a Friday: %+v %+v", o, o.Next)
	}
	if o = e.explain(SubjectArea, 100, saturday, nil); !o.Open || o.DecidedBy.Code != LevelDungeons || o.Next == nil || int64(o.Next.At) != saturday.Unix()+2*day {
		t.Errorf("one open on a Saturday: %+v %+v", o, o.Next)
	}
	// Hours proposed on the area while every dungeon is closed: nobody could enter.
	if f := find(t, e.explain(SubjectArea, 100, now, &Proposal{Open: t0 + 3600, Close: t0 + 7200}).Conflicts, "window.never_opens"); f.Facts.Reason != LevelDungeons {
		t.Errorf("hours on a closed area: %+v", f)
	}
	// The rule of the area itself comes first.
	e.rules.Schedules = append(e.rules.Schedules, forge.ScheduleRule{ID: "area", Open: ptr(t0 + 30*day), Targets: forge.Targets{Areas: []int32{100}}})
	if o = e.explain(SubjectArea, 100, now, nil); o.Open || o.DecidedBy.Code != LevelWindow {
		t.Errorf("its own hours: %+v", o)
	}
}

func TestOpeningConflicts(t *testing.T) {
	e := newFixture(t)
	t0 := now.Unix()
	conflicts := func(kind string, id int32, p Proposal) []Finding { return e.explain(kind, id, now, &p).Conflicts }
	week := Proposal{Open: t0 + day, Close: t0 + 8*day}
	if got := conflicts(SubjectDungeon, 1000, week); len(got) != 0 {
		t.Errorf("no conflict: %v", codes(got))
	}
	e.exec("INSERT INTO user_dungeon_keys (user_id, dungeon_key_id, possession, active_until) VALUES ('P1', 7, 2, 0), ('P2', 7, 0, $1), ('P3', 7, 0, 5);", t0+600)
	for kind, id := range map[string]int32{SubjectDungeon: 1000, SubjectMission: 1, SubjectArea: 100} {
		if f := find(t, conflicts(kind, id, week), "window.key_holders"); f.Facts.Count != 2 || f.Facts.Name != "Metal Key" {
			t.Errorf("%s keys: %+v", kind, f)
		}
	}
	e.exec("INSERT INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES ('P1', 1, 3), ('P2', 1, 0);")
	if f := find(t, conflicts(SubjectGate, 1000, week), "window.ticket_holders"); f.Facts.Count != 1 || f.Module != "gates" {
		t.Errorf("tickets: %+v", f)
	}
	find(t, conflicts(SubjectDungeon, 1000, Proposal{Open: t0 - day}), "window.starts_in_past")
	find(t, conflicts(SubjectDungeon, 1000, Proposal{Close: t0 - day}), "window.over")
	find(t, conflicts(SubjectDungeon, 1000, Proposal{Open: t0 + day, Close: t0}), "window.empty")

	// The weekend dungeon, from Tuesday to Thursday: nobody could enter.
	if f := find(t, conflicts(SubjectDungeon, 1001, Proposal{Weekly: []forge.WeeklySpan{{From: 1440, To: 3 * 1440}}}), "window.never_opens"); f.Facts.Reason != LevelDay {
		t.Errorf("never: %+v", f)
	}
	if got := conflicts(SubjectDungeon, 1001, Proposal{Weekly: []forge.WeeklySpan{{From: 4 * 1440, To: 6 * 1440}}}); len(got) != 0 {
		t.Errorf("Friday to Sunday: %v", codes(got))
	}

	target := forge.Targets{Dungeons: []int32{1000}}
	e.rules = &forge.RulesSnapshot{Schedules: []forge.ScheduleRule{{ID: "winter", Open: ptr(t0 + 2*day), Close: ptr(t0 + 3*day), Targets: target},
		{ID: "rot#0", Targets: target, Rotation: &forge.RotationSlot{Rotation: "rot", Unit: 'w', Every: 1, Anchor: t0 - 7*day, Slots: 1, Pool: 2}}}}
	got := conflicts(SubjectDungeon, 1000, week)
	if f := find(t, got, "window.overlap"); f.Facts.ID != "winter" || int64(f.Facts.At) != t0+2*day {
		t.Errorf("overlap: %+v", f)
	}
	if f := find(t, got, "window.with_rotation"); f.Facts.ID != "rot" {
		t.Errorf("rotation: %+v", f)
	}
	week.Replaces = "winter"
	if got := codes(conflicts(SubjectDungeon, 1000, week)); slices.Contains(got, "window.overlap") {
		t.Errorf("the window being edited conflicts with itself: %v", got)
	}
	if _, err := e.s.OpeningExplain(ctx, Subject{Kind: SubjectDungeon, ID: 1000}, now, &Proposal{}); !errors.Is(err, ErrInput) {
		t.Errorf("empty proposal: %v", err)
	}
}

func TestParseProposal(t *testing.T) {
	p, err := ParseProposal("2027-01-16 10:00", "", []Span{{"sat 08:00", "mon 08:00"}}, []Span{{"18:00", "23:30"}})
	if err != nil || p.Open != time.Date(2027, 1, 16, 10, 0, 0, 0, gme.LocalZone()).Unix() || p.Close != 0 ||
		p.Weekly[0] != (forge.WeeklySpan{From: 5*1440 + 480, To: 480}) || p.Daily[0] != (forge.DailySpan{From: 1080, To: 1410}) {
		t.Errorf("%+v %v", p, err)
	}
	for _, bad := range []func() (Proposal, error){
		func() (Proposal, error) { return ParseProposal("tomorrow", "", nil, nil) },
		func() (Proposal, error) { return ParseProposal("", "", []Span{{"someday 08:00", "mon 08:00"}}, nil) },
		func() (Proposal, error) { return ParseProposal("", "", nil, []Span{{"18:00", "18:00"}}) },
		func() (Proposal, error) { return ParseProposal("", "", nil, []Span{{"25:00", "26:00"}}) },
	} {
		if _, err := bad(); !errors.Is(err, ErrInput) {
			t.Errorf("accepted: %v", err)
		}
	}
}

// The answer is the game's: on the real map, the levels say what forge decides at each instant.
func TestOpeningLikeTheGame(t *testing.T) {
	prev := cache.Instance()
	cache.SetInstance(cachetest.Load(t).Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
	e := newFixture(t)
	snap := catalog.Build(catalog.ServerSources())
	var m catalog.Mission
	for _, x := range snap.Missions() {
		if d, ok := snap.Dungeon(x.Dungeon); ok && x.Vortex && d.Area != 0 {
			m = x
			break
		}
	}
	if m.ID == 0 {
		t.Skip("no Vortex mission in the data")
	}
	d, _ := snap.Dungeon(m.Dungeon)
	var other int32 // the other item of the rotation
	for _, x := range snap.Missions() {
		if x.Vortex && x.Dungeon != d.ID {
			other = x.Dungeon
			break
		}
	}
	parsed := forge.ParseRules(`{"format":1,"schedules":[
	 {"id":"m","missions":[` + itoa(m.ID) + `],"open":"2027-01-20 00:00:00"},
	 {"id":"d1","dungeons":[` + itoa(d.ID) + `],"weekly":[{"from":"sat 08:00","to":"mon 08:00"}]},
	 {"id":"d2","dungeons":[` + itoa(d.ID) + `],"daily":[{"from":"18:00","to":"23:00"}]},
	 {"id":"a","areas":[` + itoa(d.Area) + `],"close":"2027-02-20 00:00:00"}],
	 "rotations":[{"id":"r","every":"1w","anchor":"2027-01-04 00:00","slots":1,"pool":[{"label":"x","dungeons":[` + itoa(d.ID) + `]},{"label":"y","dungeons":[` + itoa(other) + `]}]}]}`)
	if parsed.Error != "" || len(parsed.RuleErrors) > 0 {
		t.Fatalf("rules: %s %v", parsed.Error, parsed.RuleErrors)
	}
	e.rules = parsed.Snapshot
	e.s.cfg.Catalog = func() *catalog.Snapshot { return snap }
	e.s.cfg.Mission = func() catalog.MissionLive { return catalog.MissionLive{} } // the rules alone
	open, closed := 0, 0
	for at := now.Unix(); at < now.Unix()+50*day; at += 3 * 3600 {
		if o := e.explain(SubjectDungeon, d.ID, time.Unix(at, 0), nil); o.Open != e.rules.DungeonOpenAt(d.ID, at) {
			t.Fatalf("dungeon at %s: %+v", stamp(at), o)
		} else if o.Open {
			open++
		} else {
			closed++
			if o.Next != nil && (o.Next.At <= o.At || !o.Next.Opens || !e.rules.DungeonOpenAt(d.ID, int64(o.Next.At)) || e.rules.DungeonOpenAt(d.ID, int64(o.Next.At)-1)) {
				t.Fatalf("next opening from %s: %+v", stamp(at), o.Next)
			}
		}
		if o := e.explain(SubjectMission, m.ID, time.Unix(at, 0), nil); o.Open != (e.rules.QuestRefusal(m.ID, nil, at) == nil) {
			t.Fatalf("mission at %s: %+v", stamp(at), o)
		}
	}
	if open == 0 || closed == 0 {
		t.Errorf("open %d, closed %d: the rules say nothing", open, closed)
	}
}

func states(g GateCheck) map[string]string {
	out := map[string]string{}
	for _, c := range g.Checks {
		out[c.Code] = c.State
	}
	return out
}

func TestGateCheck(t *testing.T) {
	e := newFixture(t)
	text, ok := e.s.cfg.Catalog().RatesText([]packets.GachaPull{{UnitID: 10, Weight: 100}})
	if !ok {
		t.Fatal("no rates text")
	}
	quoted, _ := json.Marshal(text)
	set := func(detail string) {
		write(t, filepath.Join(e.dir, "archive/gacha.json"), strings.Replace(image["archive/gacha.json"], `{"id":1000,"priority":1,`, `{"id":1000,"priority":1,"detail_msg":`+detail+`,`, 1))
	}
	check := func(id int32) GateCheck {
		t.Helper()
		ov := overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(e.dir, "mst"), ArchiveRoot: filepath.Join(e.dir, "archive"), DB: e.d, Log: quiet})
		e.s.cfg.Overlay = func() *overlay.Service { return ov }
		g, err := e.s.GateCheck(ctx, id, now)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	set(string(quoted))
	if g := check(1000); !g.Ready || g.Summary != "6 of 6" || g.Name != "Rare" || !g.NextStart {
		t.Errorf("ready gate: %+v", g)
	}
	stale, _ := json.Marshal(strings.Replace(text, "100", "50", 1))
	set(string(stale))
	if g := check(1000); g.Ready || g.Summary != "5 of 6" || states(g)[PointText] != CheckFailed {
		t.Errorf("stale text: %+v", g)
	}
	set(`"By hand"`)
	if g := check(1000); states(g)[PointText] != CheckUnknown {
		t.Errorf("handwritten: %v", states(g))
	}
	// Everything wrong: no name nor price, on no tile, an unknown unit.
	g := check(5000)
	if want := map[string]string{PointName: CheckFailed, PointImage: CheckFailed, PointPool: CheckOK, PointText: CheckUnknown, PointUnits: CheckFailed, PointRail: CheckFailed}; !mapsEqual(states(g), want) {
		t.Errorf("broken gate: %v", states(g))
	}
	for _, c := range g.Checks {
		if (c.State == CheckFailed) != (c.Action != nil) || c.Text == "" {
			t.Errorf("incomplete %+v", c)
		}
	}
	// Both gates of the rotation come up this week or next.
	for _, id := range []int32{3000, 4000} {
		if s := states(check(id)); s[PointRail] != CheckOK || s[PointImage] != CheckOK {
			t.Errorf("gate %d: %v", id, s)
		}
	}
	// GateChecks says the same of every gate.
	all, err := e.s.GateChecks(ctx, now)
	if err != nil || len(all) < 4 {
		t.Fatalf("every gate: %d %v", len(all), err)
	}
	for id, g := range all {
		if one := check(id); !reflect.DeepEqual(one, g) {
			t.Errorf("gate %d: %+v, alone %+v", id, g, one)
		}
	}
	e.s.cfg.HasFile = nil
	if s := states(check(3000)); s[PointImage] != CheckUnknown {
		t.Errorf("without the game files: %v", s)
	}
	if _, err := e.s.GateCheck(ctx, 9999, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown gate: %v", err)
	}
	// Overlay off: from the catalog.
	e.s.cfg.Overlay = func() *overlay.Service { return nil }
	if g, err := e.s.GateCheck(ctx, 1000, now); err != nil || g.NextStart || states(g)[PointRail] != CheckOK {
		t.Errorf("catalog: %+v %v", g, err)
	}
}

func mapsEqual(a, b map[string]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestCampaignReview(t *testing.T) {
	e := newFixture(t)
	for _, gems := range []int64{10, 12, 11} {
		e.send(e.campaign("Past", gems, 0, ""))
	}
	review := func(c admincore.Campaign) CampaignReview {
		t.Helper()
		r, err := e.s.CampaignReview(ctx, c.ID, now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	at := now.Unix() + day
	c := e.campaign("Usual", 11, at, admincore.CampaignWeekly)
	if _, err := e.core.ScheduleCampaign(ctx, actor, c.ID, true); err != nil {
		t.Fatal(err)
	}
	r := review(c)
	if len(r.Findings) != 0 || !r.Scheduled || r.Audience != 3 || r.Totals[0].Total != 33 || r.Totals[0].Usual != 33 || r.Totals[0].Past != 3 {
		t.Errorf("nothing to report: %+v", r)
	}
	if len(r.Dates) != seriesDates || int64(r.Dates[0]) != at || int64(r.Dates[1]) != at+7*day || int64(r.Dates[3]) != at+21*day {
		t.Errorf("dates: %v", r.Dates)
	}
	r = review(e.campaign("Huge", 110, at, ""))
	if f := find(t, r.Findings, "campaign.above_usual"); f.Facts.Factor != 10 || f.Facts.Count != 330 || f.Facts.Reason != "gems" {
		t.Errorf("factor: %+v", f)
	}
	if r.Scheduled {
		t.Error("a draft is not scheduled")
	}
	find(t, r.Findings, "gift.draft_not_scheduled")
	find(t, review(e.campaign("By hand", 1, 0, "")).Findings, "campaign.no_date")

	r, err := e.s.CampaignInputReview(ctx, admincore.CampaignInput{Title: "New", ScheduledAt: now.Unix() - day,
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 5}, {Type: "gems", Count: 6}}, Target: admincore.CampaignTarget{IDs: []string{"nobody"}}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Totals) != 1 || r.Totals[0].PerPlayer != 11 {
		t.Errorf("same gift twice: %+v", r.Totals)
	}
	for _, code := range []string{"campaign.no_audience", "campaign.unknown_players", "campaign.start_past"} {
		find(t, r.Findings, code)
	}
	r, err = e.s.CampaignInputReview(ctx, admincore.CampaignInput{Target: admincore.CampaignTarget{All: true}, Rewards: []admincore.CampaignReward{{Type: "gold", Count: -1}}}, now)
	if err != nil {
		t.Fatal(err)
	}
	find(t, r.Findings, "campaign.invalid")
	if _, err := e.s.CampaignReview(ctx, 9999, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown campaign: %v", err)
	}
}

func TestChangeEffect(t *testing.T) {
	for path, want := range map[string]Effect{"server/rules.json": EffectNow, "server/tuning.json": EffectNow, "server/missions/12.json": EffectNow,
		"server/archive/ai.json": EffectNow, "server/archive/gacha.json": EffectRestart, "server/mst/gacha_mst.json": EffectRestart, "server/unit_mst.json": EffectRestart,
		"news/posts.json": EffectLogin, "server/comeback_gift.json": EffectLogin, "content/F_UNIT_MST/x.dat": EffectLaunch,
		"server/mst/no_such_mst.json": EffectNever} {
		e, err := EffectOf(path)
		if err != nil || e.Effect != want || e.Label != want.Label() || e.Reload == "" {
			t.Errorf("%s: %+v %v", path, e, err)
		}
	}
	for _, bad := range []string{"../etc/passwd", "server/other.txt", ""} {
		if _, err := EffectOf(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for id, want := range map[string]Effect{overlay.DomainRules: EffectNow, overlay.DomainSummon: EffectRestart, "portails": EffectRestart, overlay.DomainNews: EffectRestart} {
		d, err := EffectOfDomain(id)
		if err != nil || d.Effect != want || len(d.Files) == 0 {
			t.Errorf("domain %s: %+v %v", id, d, err)
		}
	}
	if _, err := EffectOfDomain("moon"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown domain: %v", err)
	}
	// A new kind read while running must get its notch here, not a guess.
	for _, k := range overlay.Kinds() {
		if _, ok := kindEffects[k.ID]; k.Apply == overlay.ApplyHot && !ok {
			t.Errorf("kind %s is reloaded live and has no effect", k.ID)
		}
	}
}
