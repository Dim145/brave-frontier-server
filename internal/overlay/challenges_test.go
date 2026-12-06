package overlay

// The challenges domain (batch W13): the Frontier Hunter rank rewards, written as a rows
// override whose file declares the key, validated as a dry run then taken as they are by the
// real startup; and the study of how the current event is chosen (plan § 9.2) checked on
// the oracle's data.

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme/challenge"
)

const rankImage = `{"P8V71kbw":[` +
	`{"N1b6SUW4":"7001","c5yZnpB4":"97","9w5e3ZJB":"1","u7Ijep5o":"1","4BtYr6Eg":"100","30Kw4WBa":"10","TdDHf59J":"0","wJsB35iH":"8","37moriMq":"0","WDUyI85C":"Top <b>100</b>"},` +
	`{"N1b6SUW4":"7002","c5yZnpB4":"97","9w5e3ZJB":"1","u7Ijep5o":"1","4BtYr6Eg":"100","30Kw4WBa":"4","TdDHf59J":"800907","wJsB35iH":"40","37moriMq":" ","WDUyI85C":"Top"},` +
	`{"N1b6SUW4":"7003","c5yZnpB4":"97","9w5e3ZJB":"101","u7Ijep5o":"1","4BtYr6Eg":"1","30Kw4WBa":"7","TdDHf59J":"36700","wJsB35iH":"1","37moriMq":"0","WDUyI85C":"MVP"}]}`

func TestRankRewardChange(t *testing.T) {
	f := newFixture(t, nil)
	mst := filepath.Join(filepath.Dir(f.root), "mst")
	write(t, filepath.Join(mst, "challenge_rank_reward_mst.json"), rankImage)
	s := f.s

	tab, err := s.RankRewardTable()
	if err != nil || len(tab.Rows) != 3 || tab.SHA != "" || tab.Key != ColRankRewardID || !tab.Problem.IsZero() {
		t.Fatalf("%+v %v", tab, err)
	}
	// A modified row: the file declares the key, the forge takes it.
	row, _ := tab.Row("7002")
	row = row.Clone()
	_ = row.Set(ColRankCount, "50")
	ch, err := s.RankRewardChange(MstEdit{Upsert: []Row{row}}, "")
	if err != nil {
		t.Fatal(err)
	}
	text := string(ch.Content)
	if !strings.Contains(text, `"N1b6SUW4"`) || !strings.Contains(text, `"key": [`) || !strings.Contains(text, `"wJsB35iH": "50"`) ||
		strings.Contains(text, "7001") {
		t.Fatalf("content:\n%s", text)
	}
	rep, err := s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK || !strings.Contains(inEN(rep.Files[0].After.Summary), "1 row(s) replaced") {
		t.Fatalf("%+v %v", rep, err)
	}
	if e := strings.Join(inENs(rep.Files[0].Effects), "\n"); !strings.Contains(e, "Rank reward 7002 (event 97, total ranking, places 1 to 100)") ||
		!strings.Contains(e, "40 × type 4, target 800907 → 50 × type 4, target 800907") {
		t.Fatalf("effects: %s", e)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	tab, _ = s.RankRewardTable()
	if r, _ := tab.Row("7002"); r.Text(ColRankCount) != "50" || !tab.Overlay["7002"] || tab.Overlay["7001"] || tab.SHA == "" {
		t.Fatalf("after writing: %+v", tab)
	}

	// An added row (new id) and a removed image row, in the same file.
	added := Row{ColRankRewardID: "7010", ColRankEvent: "97", ColRankType: "1", ColRankMin: "101", ColRankMax: "0", ColRankRewardType: "10",
		ColRankTarget: "0", ColRankCount: "3", ColRankParam: "0", ColRankComment: "Keep <going> & fight"}
	ch, err = s.RankRewardChange(MstEdit{Upsert: []Row{added}, Remove: []string{"7003"}}, tab.SHA)
	if err != nil {
		t.Fatal(err)
	}
	text = string(ch.Content)
	if !strings.Contains(text, `"delete": [`) || !strings.Contains(text, `Keep <going> & fight`) || !strings.Contains(text, `"wJsB35iH": "50"`) {
		t.Fatalf("content:\n%s", text)
	}
	rep, err = s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || !strings.Contains(inEN(rep.Files[0].After.Summary), "1 row(s) replaced, 1 added, 1 deleted") {
		t.Fatalf("%+v %v", rep.Files[0].After, err)
	}
	if e := strings.Join(inENs(rep.Files[0].Effects), "\n"); !strings.Contains(e, "Rank reward 7010 (event 97, total ranking, places 101 and beyond) added: Hunter rank +3") ||
		!strings.Contains(e, "Rank reward 7003 (event 97, board 101, place 1) removed") {
		t.Fatalf("effects: %s", e)
	}
	if _, _, err := s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	tab, _ = s.RankRewardTable()
	if len(tab.Rows) != 3 || len(tab.Deleted) != 1 || tab.Deleted[0] != "7003" || tab.Base["7010"] || !tab.Overlay["7010"] {
		t.Fatalf("after adding and removing: %+v", tab)
	}
	// A row the server would reject (missing column) blocks the write.
	bad := Row{ColRankRewardID: "7011", ColRankEvent: "97"}
	ch, _ = s.RankRewardChange(MstEdit{Upsert: []Row{bad}}, tab.SHA)
	if rep, _ := s.Validate(ctx, []Change{ch}); !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, "missing a column") {
		t.Fatalf("incomplete row accepted: %+v", rep.Files[0].After)
	}
	// A row reset to the image's values leaves the override; everything returned: file deleted.
	row, _ = tab.Row("7002")
	row = row.Clone()
	_ = row.Set(ColRankCount, "40")
	ch, _ = s.RankRewardChange(MstEdit{Upsert: []Row{row}}, tab.SHA)
	if strings.Contains(string(ch.Content), "7002") || ch.Delete {
		t.Fatalf("the row that is again the image's should have left the file:\n%s", ch.Content)
	}
	ch, _ = s.RankRewardChange(MstEdit{Upsert: []Row{row}, Revert: []string{"7003"}, Remove: []string{"7010"}}, tab.SHA)
	if !ch.Delete || ch.Path != PathRankRewardMst {
		t.Fatalf("deletion expected: %+v", ch)
	}
	// A file in groups mode, or that declares another key, sends back to expert mode.
	for _, text := range []string{`{"format":1,"table":"challenge_rank_reward_mst.json","group_key":["c5yZnpB4"],"groups":[]}`,
		`{"format":1,"table":"challenge_rank_reward_mst.json","key":["c5yZnpB4","9w5e3ZJB"],"rows":[]}`} {
		write(t, filepath.Join(f.root, PathRankRewardMst), text)
		if _, err := s.RankRewardChange(MstEdit{Upsert: []Row{row}}, ""); !errors.As(err, new(*ErrForm)) {
			t.Errorf("%s: %v", text, err)
		}
		if tab, err := s.RankRewardTable(); err != nil || tab.Problem.IsZero() || len(tab.Rows) != 3 {
			t.Errorf("%s: table %+v %v", text, tab, err)
		}
	}
}

// TestRankRewardLikeBoot checks that, on the oracle's data, a rank reward of the current
// event modified through the form is the one the game loads at the next startup (the table
// goes out in Initialize, and claiming reads it).
func TestRankRewardLikeBoot(t *testing.T) {
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	c := bootOracle(t, dir, f)
	event := c.ActiveChallengeID()
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: testDB(t), Log: quiet})
	tab, err := s.RankRewardTable()
	if err != nil {
		t.Fatal(err)
	}
	var row Row
	for _, r := range tab.Rows {
		if r.Text(ColRankEvent) == strconv.Itoa(int(event)) && r.Text(ColRankType) == "1" && r.Text(ColRankRewardType) == "10" && r.Text(ColRankMin) == "1" {
			row = r.Clone()
			break
		}
	}
	if event == 0 || row == nil {
		t.Skip("no rank reward for the current event in this data")
	}
	id := row.Text(ColRankRewardID)
	_ = row.Set(ColRankCount, "77")
	ch, err := s.RankRewardChange(MstEdit{Upsert: []Row{row}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := s.Validate(ctx, []Change{ch}); err != nil || rep.Blocked {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	// The restart.
	c = bootOracle(t, dir, f)
	st, ok := forge.GetMstStatus("challenge_rank_reward_mst.json")
	if !ok || !st.Applied || st.RowsReplaced != 1 {
		t.Fatalf("startup report: %+v %v", st, ok)
	}
	found := false
	for _, r := range c.InitializeResp().ChallengeRankReward {
		if strconv.Itoa(int(r.RewardID)) == id {
			found = int32(r.TargetCnt) == 77
		}
	}
	if !found {
		t.Fatalf("reward %s is not the file's after startup", id)
	}
	if v := s.VerdictNow(PathRankRewardMst); v.Refused() {
		t.Fatalf("dry-run verdict after startup: %+v", v)
	}
}

// TestActiveHunterEventByOverlay is the study of plan § 9.2. The current Frontier Hunter
// event is the LAST row of challenge_mst after merging. A rows override does not reorder: a
// replaced row keeps its place, an added row goes to the end. So it only changes the current
// event by removing the rows that follow the wanted one; a copy added at the end becomes the
// current event, but without quests (the other tables carry the original event's id).
// Checked by real startups.
func TestActiveHunterEventByOverlay(t *testing.T) {
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	c := bootOracle(t, dir, f)
	rows := c.InitializeResp().Challenge
	if len(rows) < 3 {
		t.Skip("challenge_mst too short")
	}
	id := func(i int) string { return strconv.Itoa(int(rows[i].ID)) }
	n := len(rows)
	last, wanted := int32(rows[n-1].ID), int32(rows[n-3].ID)
	if c.ActiveChallengeID() != last || challenge.Frohun.ActiveEventID() != last || len(challenge.Frohun.ActiveQuests()) == 0 {
		t.Fatalf("current event %d, last row %d", c.ActiveChallengeID(), last)
	}
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: testDB(t), Log: quiet})
	base, err := s.mstBaseRows("challenge_mst.json")
	if err != nil {
		t.Fatal(err)
	}
	var model Row
	for _, r := range base {
		if r.Text("c5yZnpB4") == id(n-3) {
			model = r
		}
	}
	rowJSON := func(r Row) string {
		b, err := marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	boot := func(label, overlay string) forge.MstStatus {
		t.Helper()
		write(t, filepath.Join(dir, "balance", "server/mst/challenge_mst.json"), overlay)
		if v := s.VerdictNow("server/mst/challenge_mst.json"); v.Refused() {
			t.Fatalf("%s: dry-run verdict %+v", label, v)
		}
		c = bootOracle(t, dir, f)
		st, _ := forge.GetMstStatus("challenge_mst.json")
		if !st.Applied {
			t.Fatalf("%s: rejected at startup: %+v", label, st)
		}
		return st
	}
	const head = `{"format":1,"table":"challenge_mst.json","key":["c5yZnpB4"],`

	// 1. Replacing the wanted event's row does not move it: nothing changes.
	if st := boot("replacement", head+`"rows":[`+rowJSON(model)+`]}`); st.RowsReplaced != 1 || c.ActiveChallengeID() != last {
		t.Fatalf("replacement: %+v, current %d", st, c.ActiveChallengeID())
	}
	// 2. Removing the rows that follow it: it becomes the last, hence current, with its own
	// quests (chlng_mission_mst carries its id), and it is the one the server keeps open.
	st := boot("removal", head+`"rows":[],"delete":["`+id(n-2)+`","`+id(n-1)+`"]}`)
	if st.RowsDeleted != 2 || c.ActiveChallengeID() != wanted || challenge.Frohun.ActiveEventID() != wanted {
		t.Fatalf("removal of the last two: %+v, current %d, wanted %d", st, c.ActiveChallengeID(), wanted)
	}
	if len(challenge.Frohun.ActiveQuests()) == 0 {
		t.Fatalf("event %d has no quest", wanted)
	}
	kept := c.InitializeResp().Challenge
	if active := kept[len(kept)-1]; int32(active.ID) != wanted || active.EndData <= active.StartData || len(kept) != n-2 {
		t.Fatalf("the row kept open: %+v (%d rows)", active, len(kept))
	}
	// 3. A copy added at the end under a new id becomes the current event, but no quest
	// carries this id: the hall would be empty.
	copyRow := model.Clone()
	_ = copyRow.Set("c5yZnpB4", "99999")
	if st := boot("copie", head+`"rows":[`+rowJSON(copyRow)+`]}`); st.RowsAdded != 1 || c.ActiveChallengeID() != 99999 ||
		len(challenge.Frohun.ActiveQuests()) != 0 {
		t.Fatalf("copy added: %+v, current %d, %d quest(s)", st, c.ActiveChallengeID(), len(challenge.Frohun.ActiveQuests()))
	}
	// Empty override: the image's last row again.
	if boot("empty", head+`"rows":[]}`); c.ActiveChallengeID() != last {
		t.Fatalf("empty override: current %d", c.ActiveChallengeID())
	}
}
