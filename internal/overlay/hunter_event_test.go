package overlay

// The Frontier Hunter event in service (extension X7, server/frontier_hunter.json): the
// file written by the overlay, its dry-run verdict on the tables of the next startup, its
// dependencies; then real startups on the oracle's data: without a file the last row, with
// the file the chosen event (quests, grades, rewards, id announced by ChallengeBase),
// rejected file the last row.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	challengehandlers "bfserver/internal/gme/handlers/challenge"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
)

// hunterImage builds an image of five events. 60 is complete, 61 has no dungeon, the dungeon
// of 62 has no mission in mission_mst, the quest of 63 is a mission of another dungeon, and
// 97 (the last row) is the original event.
func hunterImage(t *testing.T, f *fixture) {
	t.Helper()
	dir := filepath.Dir(f.root)
	events := []packets.ChallengeMst{{ID: 60, DungeonID: 900, Description: "Sixty"}, {ID: 61, Description: "No dungeon"},
		{ID: 62, DungeonID: 902, Description: "Empty dungeon"}, {ID: 63, DungeonID: 997, Description: "Foreign quest"},
		{ID: 97, DungeonID: 997, Description: "Last"}}
	quests := []packets.ChallengeMisMst{{ID: 60, MissionID: 5001}, {ID: 60, MissionID: 5002}, {ID: 62, MissionID: 5001},
		{ID: 63, MissionID: 5001}, {ID: 97, MissionID: 5003}}
	missions := []packets.MissionMst{{ID: 5001, DungeonID: 900}, {ID: 5002, DungeonID: 900}, {ID: 5003, DungeonID: 997}}
	var a, b, c []string
	for i := range events {
		a = append(a, string(packets.Marshal(&events[i])))
	}
	for i := range quests {
		b = append(b, string(packets.Marshal(&quests[i])))
	}
	for i := range missions {
		c = append(c, string(packets.Marshal(&missions[i])))
	}
	write(t, filepath.Join(dir, "mst", "challenge_mst.json"), `{"mQC4s5ka":[`+strings.Join(a, ",")+`]}`)
	write(t, filepath.Join(dir, "mst", "chlng_mission_mst.json"), `{"5M8jI4cP":[`+strings.Join(b, ",")+`]}`)
	write(t, filepath.Join(dir, "mst", "mission_mst.json"), `{"oXeC1Ak9":[`+strings.Join(c, ",")+`]}`)
	write(t, filepath.Join(dir, "mst", "challenge_rank_reward_mst.json"), rankImage)
	write(t, filepath.Join(dir, "archive", "mission.json"), `[{"id": 5001}, {"id": 5002}, {"id": 5003}]`)
}

func TestHunterEventChange(t *testing.T) {
	f := newFixture(t, nil)
	hunterImage(t, f)
	s := f.s

	if spec, ok := Lookup(PathHunterEvent); !ok || spec.Kind.ID != KindHunterEvent || spec.Kind.Apply != ApplyBoot || !spec.Writable ||
		spec.Domain != DomainChallens || !slices.Contains(FixedPaths(), PathHunterEvent) {
		t.Fatalf("registry: %+v %v", spec, ok)
	}
	tab, err := s.HunterEvents()
	if err != nil || len(tab.Rows) != 5 || tab.Last != 97 || tab.Present || tab.File != 0 || tab.Next != 97 || tab.ByFile {
		t.Fatalf("table without a file: %+v %v", tab, err)
	}
	if r, _ := tab.Row(60); r.Description != "Sixty" || r.DungeonID != 900 || !slices.Equal(r.Quests, []int32{5001, 5002}) || r.Refusal != "" {
		t.Fatalf("event 60: %+v", r)
	}
	if r, _ := tab.Row(61); r.Refusal != "Event 61 has no dungeon." {
		t.Fatalf("event 61: %+v", r)
	}
	if r, _ := tab.Row(97); r.RankRewards != 3 || r.Refusal != "" {
		t.Fatalf("event 97: %+v", r)
	}
	// A hall that would open unplayable (the Frontier Hunter permits are the missions of the
	// event's dungeon): rejected in the list, in the dry run, and at write time.
	unplayable := map[int32]string{62: "Dungeon 902 of event 62 has no mission in mission_mst.",
		63: "Quest mission 5001 of event 63 is not a mission of dungeon 997 in mission_mst."}
	for id, want := range unplayable {
		if r, _ := tab.Row(id); r.Refusal != want {
			t.Errorf("event %d: refusal %q, want %q", id, r.Refusal, want)
		}
		bad, _ := s.HunterEventChange(id, "")
		if rep, _ := s.Validate(ctx, []Change{bad}); !rep.Blocked || rep.Files[0].After.Error != want {
			t.Errorf("event %d, dry run: %+v", id, rep.Files[0].After)
		}
		if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{bad}); err == nil {
			t.Errorf("event %d: written despite the refusal", id)
		}
	}

	// The change: the strict file, accepted in the dry run, with its effect.
	ch, err := s.HunterEventChange(60, "")
	if err != nil || string(ch.Content) != "{\n  \"format\": 1,\n  \"event\": 60\n}\n" || ch.Path != PathHunterEvent {
		t.Fatalf("change: %+v %v", ch, err)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK || inEN(rep.Files[0].After.Summary) != "event 60 put in service" {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if e := strings.Join(inENs(rep.Files[0].Effects), "\n"); !strings.Contains(e,
		"Frontier Hunter event in service at the next startup: event 97 \"Last\", the last row of challenge_mst → event 60 \"Sixty\", chosen by the file.") {
		t.Fatalf("effects: %s", e)
	}
	// Rejected in the dry run: an event without a dungeon, an absent event, a quest without a
	// fight.
	for id, want := range map[int32]string{61: "Event 61 has no dungeon.", 59: "Event 59 is not in challenge_mst."} {
		bad, _ := s.HunterEventChange(id, "")
		if rep, _ := s.Validate(ctx, []Change{bad}); !rep.Blocked || rep.Files[0].After.Error != want {
			t.Fatalf("event %d: %+v", id, rep.Files[0].After)
		}
		if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{bad}); err == nil {
			t.Fatalf("event %d: written despite the refusal", id)
		}
	}
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "mission.json"), `[{"id": 5002}]`)
	if rep, _ := s.Validate(ctx, []Change{ch}); !rep.Blocked || rep.Files[0].After.Error != "Quest mission 5001 of event 60 has no battle in the mission archive." {
		t.Fatalf("quest without a battle: %+v", rep.Files[0].After)
	}
	// The archive reloaded when it changes (size and date): the fight is back, the event can be
	// chosen.
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "mission.json"), `[{"id": 5001, "name": "back"}, {"id": 5002}, {"id": 5003}]`)
	if _, ok := f.read(PathHunterEvent); ok {
		t.Fatal("a refusal wrote")
	}

	// Write: waiting for restart; the table says what the next startup will serve.
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	if st, err := s.State(ctx, PathHunterEvent); err != nil || st.State != StatePending || !st.Present || st.Verdict.Refused() {
		t.Fatalf("state: %+v %v", st, err)
	}
	tab, _ = s.HunterEvents()
	if !tab.Present || tab.File != 60 || tab.Next != 60 || !tab.ByFile || tab.SHA != sha(ch.Content) || tab.Last != 97 {
		t.Fatalf("table after writing: %+v", tab)
	}
	// An override of challenge_mst that removes the named event would make the file
	// rejected: it is blocked (dependency).
	drop := Change{Path: "server/mst/challenge_mst.json", BaseSHA: "",
		Content: []byte(`{"format":1,"table":"challenge_mst.json","key":["c5yZnpB4"],"rows":[],"delete":["60"]}`)}
	rep, err = s.Validate(ctx, []Change{drop})
	if err != nil || !rep.Blocked || len(rep.Files) != 2 || rep.Files[1].Spec.Path != PathHunterEvent || !rep.Files[1].Blocking ||
		rep.Files[1].After.Error != "Event 60 is not in challenge_mst." {
		t.Fatalf("dependency: %+v %v", rep, err)
	}
	// Likewise an override of mission_mst that removes a quest of the named event from the
	// dungeon.
	gone := Change{Path: PathMissionMst, BaseSHA: "",
		Content: []byte(`{"format":1,"table":"mission_mst.json","key":["j28VNcUW"],"rows":[],"delete":["5001"]}`)}
	rep, err = s.Validate(ctx, []Change{gone})
	if err != nil || !rep.Blocked || len(rep.Files) != 2 || rep.Files[1].Spec.Path != PathHunterEvent || !rep.Files[1].Blocking ||
		rep.Files[1].After.Error != "Quest mission 5001 of event 60 is not a mission of dungeon 900 in mission_mst." {
		t.Fatalf("dependency of mission_mst: %+v %v", rep, err)
	}
	// A single imported file is placed by its shape.
	var v any
	_ = json.Unmarshal(ch.Content, &v)
	if p, ok := deducePath(v); !ok || p != PathHunterEvent {
		t.Fatalf("import by shape: %q %v", p, ok)
	}
	// A file its reader rejects: the table says so, the next startup serves the last row.
	write(t, filepath.Join(f.root, PathHunterEvent), `{"format": 1, "event": 60, "nope": 1}`)
	if tab, _ = s.HunterEvents(); !tab.Present || tab.File != 0 || tab.Next != 97 || tab.ByFile {
		t.Fatalf("file refused: %+v", tab)
	}
	if v := s.VerdictNow(PathHunterEvent); !v.Refused() || !strings.Contains(v.Error, `unknown field "nope"`) {
		t.Fatalf("verdict of the refused file: %+v", v)
	}
	// Back to the original event: the file is deleted.
	del, _ := s.HunterEventChange(0, tab.SHA)
	if !del.Delete {
		t.Fatalf("deletion expected: %+v", del)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{del}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.read(PathHunterEvent); ok {
		t.Fatal("the file should have been deleted")
	}

	// Something unreadable in place of the file (here a directory): the list can still be
	// read, the problem is reported, and the faulty file is removed.
	path := filepath.Join(f.root, filepath.FromSlash(PathHunterEvent))
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	tab, err = s.HunterEvents()
	if err != nil || tab.FileError == "" || !tab.Present || tab.SHA != "" || tab.File != 0 || tab.Next != 97 || tab.ByFile || len(tab.Rows) != 5 {
		t.Fatalf("unreadable file: %+v %v", tab, err)
	}
	if err := s.RemoveUnreadable(ctx, f.actor, "test", PathHunterEvent); err != nil {
		t.Fatalf("deleting the unreadable file: %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the unreadable file is still there: %v", err)
	}
	if tab, err = s.HunterEvents(); err != nil || tab.Present || tab.FileError != "" {
		t.Fatalf("after the deletion: %+v %v", tab, err)
	}
	if v, err := s.Versions(ctx, PathHunterEvent, 1); err != nil || len(v) != 1 || v[0].SHA != "" || v[0].Origin != OriginAdmin {
		t.Fatalf("version of the deletion: %+v %v", v, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.delete' AND target_id = $1 AND before_json LIKE '%unreadable%';",
		PathHunterEvent); n != 1 {
		t.Fatalf("%d audit row(s) for the deletion of the unreadable file", n)
	}
	// A readable file does not go through there, nor a path the admin does not write.
	write(t, path, `{"format": 1, "event": 60}`)
	if err := s.RemoveUnreadable(ctx, f.actor, "test", PathHunterEvent); err == nil {
		t.Fatal("a readable file was deleted as unreadable")
	}
	if _, ok := f.read(PathHunterEvent); !ok {
		t.Fatal("the readable file is gone")
	}
}

// The kinds of the Go extensions follow the order of docs/web/overlay.md (X6, X7, X8, X9,
// X13, X17, X20, X21 then X18, X27, X29 and X41), and the last one stays the fallback of KindByID: the order
// does not depend on the file names.
func TestExtensionKindsOrder(t *testing.T) {
	var ids []string
	for _, k := range Kinds() {
		ids = append(ids, k.ID)
	}
	vortex, hunter, raids := slices.Index(ids, KindVortex), slices.Index(ids, KindHunterEvent), slices.Index(ids, KindRaids)
	units, texts := slices.Index(ids, KindClientUnits), slices.Index(ids, KindClientTexts)
	dicts := slices.Index(ids, KindClientTextsDict) // X13, one file per dictionary
	workshop, places := slices.Index(ids, KindClientUnitsWorkshop), slices.Index(ids, KindClientPlaces)
	clientRaids := slices.Index(ids, KindClientRaids) // X21, batch AT8b
	guildRaid := slices.Index(ids, KindGuildRaid)     // X18, batch R3
	arenaBots := slices.Index(ids, KindArenaBots)     // X27
	comeback := slices.Index(ids, KindComebackGift)   // X29
	scripts := slices.Index(ids, KindClientScripts)   // X41
	if vortex < 0 || hunter != vortex+1 || raids != hunter+1 || units != raids+1 || texts != units+1 || dicts != texts+1 || workshop != dicts+1 ||
		places != workshop+1 || clientRaids != places+1 || guildRaid != clientRaids+1 || arenaBots != guildRaid+1 ||
		comeback != arenaBots+1 || scripts != comeback+1 || ids[len(ids)-1] != KindUnread || scripts != len(ids)-2 {
		t.Fatalf("order of the kinds: %v", ids)
	}
	if k := KindByID("unknown"); k.ID != KindUnread {
		t.Fatalf("KindByID fallback: %+v", k)
	}
}

// TestHunterEventLikeBoot checks, on the oracle's data, through real startups: without a
// file, the event in service is the last row of challenge_mst; with the file written by the
// overlay, it is the chosen event: its quests, its grades and its point rewards (the
// accepted score), its rank rewards (a claim), its permits, and the id ChallengeBase
// announces; a rejected file leaves the last row, and the dry-run verdict is the startup's.
func TestHunterEventLikeBoot(t *testing.T) {
	dir, f := oracleLayout(t, nil)
	prev, prevClock := cache.Instance(), gme.SystemClock
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.LoadHunterEventAtBoot(forge.HunterEventSource{})
		cache.SetInstance(prev)
		gme.SystemClock = prevClock
	})
	gme.SystemClock = func() time.Time { return cachetest.OracleBoot }
	const opened, closes = packets.Datetime(1420070400 * 1000), packets.Datetime(2145916800 * 1000)

	// 1. Without a file: the last row, no report.
	c := bootOracle(t, dir, f)
	origin := slices.Clone(c.InitializeResp().Challenge)
	n := len(origin)
	if n < 3 {
		t.Skip("challenge_mst too short")
	}
	last := int32(origin[n-1].ID)
	wanted, wantedRow := int32(origin[n-3].ID), n-3
	for i := range origin { // the study's example, when the image carries it
		if int32(origin[i].ID) == 60 && i != n-1 {
			wanted, wantedRow = 60, i
		}
	}
	if c.ActiveChallengeID() != last || challenge.Frohun.ActiveEventID() != last || forge.GetHunterEventStatus() != (forge.HunterEventStatus{}) {
		t.Fatalf("without a file: event %d in service, last row %d, report %+v", c.ActiveChallengeID(), last, forge.GetHunterEventStatus())
	}
	originQuests := challenge.Frohun.ActiveQuests()
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: testDB(t), Log: quiet})
	tab, err := s.HunterEvents()
	if err != nil || len(tab.Rows) != n || tab.Last != last || tab.Next != last || tab.Present {
		t.Fatalf("table: %d row(s), last %d, next %d, %v", len(tab.Rows), tab.Last, tab.Next, err)
	}
	// The study: each event of the image has its dungeon, its quests and their fights.
	for _, r := range tab.Rows {
		if r.Refusal != "" || len(r.Quests) == 0 || r.RankRewards == 0 {
			t.Errorf("event %d: %q, %d quest(s), %d rank reward(s)", r.ID, r.Refusal, len(r.Quests), r.RankRewards)
		}
	}

	// 2. The file, written by the overlay after its dry-run validation.
	ch, err := s.HunterEventChange(wanted, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := s.Validate(ctx, []Change{ch}); err != nil || rep.Blocked {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	c = bootOracle(t, dir, f)
	if st := forge.GetHunterEventStatus(); !st.Present || !st.Applied || st.Event != wanted || st.Sha256 != sha(ch.Content) {
		t.Fatalf("startup report: %+v", st)
	}
	if c.ActiveChallengeID() != wanted || challenge.Frohun.ActiveEventID() != wanted {
		t.Fatalf("event in service %d (game: %d), wanted %d", c.ActiveChallengeID(), challenge.Frohun.ActiveEventID(), wanted)
	}
	init := c.InitializeResp()
	// The table goes out whole; only the chosen row is open, the last one has its dates.
	if len(init.Challenge) != n {
		t.Fatalf("%d row(s) in Initialize, %d in the image", len(init.Challenge), n)
	}
	for i, row := range init.Challenge {
		isOpen := row.StartData == opened && row.EndData == closes && row.CntStartData == opened && row.CntEndData == closes &&
			row.RankStartData == opened && row.RankEndData == closes
		if isOpen != (i == wantedRow) || int32(row.ID) != int32(origin[i].ID) {
			t.Errorf("row %d (event %d): open %v", i, int32(row.ID), isOpen)
		}
	}
	if lastRow := init.Challenge[n-1]; lastRow.EndData >= packets.Datetime(cachetest.OracleBoot.UnixMilli()) {
		t.Errorf("the last row (event %d) should have kept its past window: end %d", last, int64(lastRow.EndData))
	}
	// Its quests, and not those of the last row.
	var quests []int32
	for _, q := range init.ChallengeMis {
		if int32(q.ID) == wanted {
			quests = append(quests, int32(q.MissionID))
		}
	}
	slices.Sort(quests)
	if got := challenge.Frohun.ActiveQuests(); len(quests) == 0 || !slices.Equal(got, quests) || slices.Equal(got, originQuests) {
		t.Fatalf("quests in service %v, those of event %d: %v (last row: %v)", got, wanted, quests, originQuests)
	}
	// Its grades and its point rewards: the accepted score of a quest is three times its
	// highest tier (grade or reward), seven digits at least.
	graded := 0
	for _, mission := range quests {
		var top int64
		for _, g := range init.ChallengeGrade {
			if int32(g.MissionID) == mission {
				top, graded = max(top, int64(int32(g.Scope))), graded+1
			}
		}
		for _, r := range init.ChallengeReward {
			if int32(r.MissionID) == mission {
				top, graded = max(top, int64(int32(r.PointStart))), graded+1
			}
		}
		rules := challenge.Frohun.QuestRules(mission)
		if rules == nil || rules.EventID != wanted || rules.ScoreCap != max(top*3, 9_999_999) {
			t.Errorf("quest %d: rules %+v, highest tier %d", mission, rules, top)
		}
		if !c.ChallengePermits().Missions.Contains(mission) {
			t.Errorf("quest %d: not in the Frontier Hunter permits", mission)
		}
		if !slices.Contains(originQuests, mission) && challenge.Frohun.QuestRules(mission) == nil {
			t.Errorf("quest %d without rules", mission)
		}
	}
	if graded == 0 {
		t.Errorf("event %d has neither grade nor point reward", wanted)
	}
	for _, mission := range originQuests {
		if !slices.Contains(quests, mission) && challenge.Frohun.QuestRules(mission) != nil {
			t.Errorf("quest %d of the last row is still served", mission)
		}
	}
	if d := int32(origin[wantedRow].DungeonID); !c.ChallengePermits().Dungeons.Contains(d) || c.ChallengePermits().Dungeons.Len() != 1 {
		t.Errorf("permits: dungeon %d of event %d expected alone", d, wanted)
	}

	// The id announced by ChallengeBase, and its rank rewards: a single player ranked
	// last week claims first place in the total ranking.
	d := gameDB(t, c)
	exec := func(sql string, args ...any) db.Result {
		t.Helper()
		res, err := d.Exec(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	exec("INSERT INTO gumi_live_users (id, token_hash) VALUES ('gA', $1);", account.Sha256Hex("tok-A"))
	exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag) VALUES ('A', 'gA', '', 'name-A', 30, 1);")
	unit := exec("INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec, bb_id, bb_lvl)" +
		" VALUES ('A', 10011, 1, 9, 900, 300, 200, 100, '10011', 1);").InsertID()
	exec("INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('A', $1, 1, 0, 0, 0);", unit)
	exec("INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs) VALUES ('A', $1, $2, $3, 0, 50, 0);",
		challenge.Frohun.CycleNow()-1, int64(quests[0]), int64(wanted))
	body := `{"IKqx1Cn9":[{"h7eY3sAK":"A","iN7buP2h":"gA","iN7buP1i":"tok-A"}]}`
	call := func(fn handlers.Func) string {
		t.Helper()
		var res handlers.HandleResult
		if err := handlers.Catch(func() (err error) { res, err = fn(ctx, handlers.NewSession("test"), body); return err }); err != nil || res.IsError() {
			t.Fatalf("handler: %v / %+v", err, res)
		}
		return res.SuccessJSON
	}
	announced := `"c5yZnpB4":"` + strconv.Itoa(int(wanted)) + `"`
	if raw := call(challengehandlers.ChallengeBase); !strings.HasPrefix(raw, `{"cvg8hzp9":{`+announced+`}`) ||
		strings.Contains(raw, `"c5yZnpB4":"`+strconv.Itoa(int(last))+`"`) {
		t.Fatalf("ChallengeBase does not announce event %d:\n%s", wanted, raw)
	}
	// The rows of first place in the total ranking, deduplicated like the game.
	type rankKey struct{ min, max, typ, target, count int32 }
	seen := map[rankKey]bool{}
	var gain int32
	gifts := 0
	for _, r := range init.ChallengeRankReward {
		key := rankKey{int32(r.RankMin), int32(r.RankMax), int32(r.RewardType), int32(r.TargetID), int32(r.TargetCnt)}
		if int32(r.FronhunID) != wanted || int32(r.RankType) != 1 || seen[key] {
			continue
		}
		seen[key] = true
		if key.min != 1 {
			continue
		}
		if key.typ == 10 {
			gain += max(key.count, 0)
		} else {
			gifts++
		}
	}
	if gain == 0 && gifts == 0 {
		t.Fatalf("event %d does not reward first place", wanted)
	}
	raw := call(challengehandlers.ChallengeRankReward)
	claim := exec("SELECT event_id, final_rank, hr_before, hr_after FROM user_frohun_claims WHERE user_id = 'A';")
	if claim.Empty() || !strings.Contains(raw, announced) {
		t.Fatalf("claim missing, or response without event %d:\n%s", wanted, raw)
	}
	row := claim.At(0)
	wantRank := min(row.Int32("hr_before")+gain, challenge.Frohun.MaxHunterRank())
	if row.Int32("event_id") != wanted || row.Int32("final_rank") != 1 || row.Int32("hr_after") != wantRank {
		t.Errorf("claim: event %d, place %d, RC %d → %d; want event %d, place 1, RC → %d", row.Int32("event_id"),
			row.Int32("final_rank"), row.Int32("hr_before"), row.Int32("hr_after"), wanted, wantRank)
	}
	if paid := exec("SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'A' AND description = 'Frontier Hunter: ranking reward';").At(0).Int64("n"); paid != int64(gifts) {
		t.Errorf("%d rank gift(s) paid, %d row(s) for first place of event %d", paid, gifts, wanted)
	}

	// 3. A rejected file: the last row, as without a file, and the dry-run verdict is the
	// startup's.
	for _, c := range []struct{ text, want string }{
		{`{"format": 1, "event": 2000000000}`, "Event 2000000000 is not in challenge_mst."},
		{`{"format": 1, "event": ` + strconv.Itoa(int(wanted)) + `, "why": "x"}`, `unknown field "why"; only format and event are read.`},
	} {
		write(t, filepath.Join(dir, "balance", PathHunterEvent), c.text)
		dry := s.VerdictNow(PathHunterEvent)
		booted := bootOracle(t, dir, f)
		st := forge.GetHunterEventStatus()
		if !st.Present || st.Applied || st.Event != 0 || st.Error != c.want || !dry.Refused() || dry.Error != st.Error {
			t.Fatalf("%s: report %+v, dry-run verdict %+v", c.text, st, dry)
		}
		if booted.ActiveChallengeID() != last || challenge.Frohun.ActiveEventID() != last || !slices.Equal(challenge.Frohun.ActiveQuests(), originQuests) ||
			!reflect.DeepEqual(booted.InitializeResp().Challenge, origin) {
			t.Fatalf("%s: event %d in service, last row %d", c.text, booted.ActiveChallengeID(), last)
		}
	}
	// The file deleted by the overlay: the last row again, no report.
	if tab, err = s.HunterEvents(); err != nil || !tab.Present || tab.File != 0 || tab.Next != last {
		t.Fatalf("table before going back: %+v %v", tab.Next, err)
	}
	del, _ := s.HunterEventChange(0, tab.SHA)
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "test", []Change{del}); err != nil {
		t.Fatal(err)
	}
	c = bootOracle(t, dir, f)
	if c.ActiveChallengeID() != last || forge.GetHunterEventStatus() != (forge.HunterEventStatus{}) || !reflect.DeepEqual(c.InitializeResp().Challenge, origin) {
		t.Fatalf("file deleted: event %d in service, report %+v", c.ActiveChallengeID(), forge.GetHunterEventStatus())
	}
}

// gameDB returns a new database, migrated like the game's, installed like theDb().
func gameDB(t *testing.T, c *cache.ServerCache) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "jeu.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	c.FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	return d
}
