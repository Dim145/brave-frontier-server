package campaign

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// campaignMasterKeys lists the ten Grand Quest master tables (fillCampaignMst in the C++).
var campaignMasterKeys = []string{
	"as8G75gK", // missions
	"iyCP4N1h", // maps
	"aqb6LS9y", // points
	"Ri1S0JQX", // routes
	"HUo5G8gz", // icons
	"hpGBs2R1", // treasures
	"27tgwCUN", // flags
	"0sT4d2zV", // run endings
	"x3kCNR4Y", // events
	"Q83eyrJM", // rewards
}

// assertNoMasterTables checks that the CampaignStart response has the six player-state
// keys and none of the ten master tables; it returns the strictly parsed response.
func assertNoMasterTables(t *testing.T, body string) packets.CampaignStartRunResp {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatalf("CampaignStart: %v (%s)", err, body)
	}
	for _, k := range campaignMasterKeys {
		if _, ok := top[k]; ok {
			t.Errorf("CampaignStart returns table %s: the client would replace its list and lose the chosen mission", k)
		}
	}
	for _, k := range []string{"2I9V0o6J", "hT95cq8K", "NjZ6ds1S", "5EByfWJ4", "Yusr3Zg5", "RseDpY04"} {
		if _, ok := top[k]; !ok {
			t.Errorf("CampaignStart without %s", k)
		}
	}
	var run packets.CampaignStartRunResp
	if err := packets.UnmarshalStrict([]byte(body), &run); err != nil {
		t.Fatalf("CampaignStart: %s, %v", body, err)
	}
	return run
}

// deckPos returns the Yusr3Zg5 rows as "squad:point:order".
func deckPos(decks []packets.CampaignStartMissionDeckEntry) []string {
	var out []string
	for _, d := range decks {
		out = append(out, itoa(int32(d.DeckNum))+":"+itoa(int32(d.NowPointNum))+":"+itoa(int32(d.ArrivalOrder)))
	}
	return out
}

// Intended deviation (E46): CampaignStart no longer returns the master tables. The
// client chose its mission before (CampaignInfo::setMissionMst keeps a raw pointer); a
// mission list sent back here replaces it and leaves that pointer on a freed mission:
// "Otherworldly Visitors" (5200000) opened on the map of 5000002, with no clickable
// point. CampaignMissionGet, sent before any choice, keeps them.
func TestCampaignStartNoMasterTablesE46(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "grandMissionMst", []packets.GrandMissionMst{
		{MissionID: 5000002, PtNum: 3, MapInitPoint: packets.I32CommaList{1, 2, 3}},
		{MissionID: 5200000, PtNum: 3, MapInitPoint: packets.I32CommaList{1, 1, 1}},
	})
	setCacheField(t, c, "grandMissionMapMst", []packets.GrandMissionMapMst{{ID: 3}, {ID: 50}})
	setCacheField(t, c, "grandMissionSpotMst", []packets.GrandMissionSpotMst{
		{MissionID: 5000002, PointNum: 1}, {MissionID: 5200000, PointNum: 1}, {MissionID: 5200000, PointNum: 2},
	})
	setCacheField(t, c, "grandMissionRouteMst", []packets.GrandMissionRouteMst{
		{ID: 5000, MissionID: 5200000, PointNumStart: 1, PointNumEnd: 2},
	})
	setCacheField(t, c, "grandMissionEventMst", []packets.GrandMissionEventMst{{ID: 5000, MissionID: 5200000}})
	d := newTestDB(t)
	insertPlayer(t, d, "alice")

	// Opening the menu: the ten tables, like the C++ server.
	body := call(t, CampaignMissionGet, "{"+login("alice")+"}").SuccessJSON
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range campaignMasterKeys {
		if _, ok := top[k]; !ok {
			t.Errorf("CampaignMissionGet without %s", k)
		}
	}
	var catalogue packets.CampaignMissionGetResp
	if err := packets.Unmarshal([]byte(body), &catalogue); err != nil ||
		len(catalogue.MissionMst) != 2 || len(catalogue.SpotMst) != 3 || len(catalogue.RouteMst) != 1 {
		t.Fatalf("CampaignMissionGet: %+v, %v", catalogue, err)
	}

	// The run start: player state only, no master table.
	run := assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+`,"2I9V0o6J":[{"j28VNcUW":"5200000"}]}`).SuccessJSON)
	if len(run.Missions) != 2 {
		t.Fatalf("CampaignStart: missions %+v", run.Missions)
	}
	if exec(t, d, "SELECT run_open FROM user_campaign_state WHERE user_id = 'alice';").At(0).Int32("run_open") != 1 {
		t.Fatal("the run is not open")
	}
}

// Intended deviation (E46): a new run starts from its mission's starting points
// (map_init_point, Mw3F0V8C), one row per squad the client composed. The client does
// not place its squads itself (missionDeckInfoAdd only reads "squad,point:…") and
// takes Yusr3Zg5 as is: with a new player's zeros or the previous run's positions,
// the squads were off the map, no clickable point.
func TestCampaignStartDeckPositionsE46(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "grandMissionMst", []packets.GrandMissionMst{
		{MissionID: 5000015, PtNum: 2, MapInitPoint: packets.I32CommaList{2, 1, 15}, ReservePartyFlgDef: 1},
		{MissionID: 5200000, PtNum: 3, MapInitPoint: packets.I32CommaList{1, 1, 1}},
	})
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	// The previous run: squad 0 at point 7, a squad 5 left in the database.
	exec(t, d, "INSERT INTO user_campaign_deck_pos (user_id, deck_num, now_point_num, arrival_order)"+
		" VALUES ('alice', 0, 7, 1), ('alice', 5, 3, 1);")
	stored := func() []string {
		var out []string
		for _, r := range exec(t, d, "SELECT deck_num, now_point_num, arrival_order FROM user_campaign_deck_pos"+
			" WHERE user_id = 'alice' ORDER BY deck_num;").Rows() {
			out = append(out, itoa(r.Int32("deck_num"))+":"+itoa(r.Int32("now_point_num"))+":"+itoa(r.Int32("arrival_order")))
		}
		return out
	}
	same := func(name string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: %v, expected %v", name, got, want)
		}
	}

	// No mission (bfdiff scenarios, C++ request): the stored positions, ten rows.
	run := assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+"}").SuccessJSON)
	if len(run.MissionDecks) != 10 || run.MissionDecks[0].NowPointNum != 7 || run.MissionDecks[5].NowPointNum != 3 {
		t.Fatalf("without a mission: %v", deckPos(run.MissionDecks))
	}

	// "Otherworldly Visitors": three squads (members from the 2026-11-23 capture),
	// all at point 1, arrived in the order of their number; the database follows.
	members := `"w5vHLT0q":[{"zsiAn9P1":"0","edy7fq3L":"guestRoyal Guard Paris","1e6jxQzf":"5000"},` +
		`{"zsiAn9P1":"0","edy7fq3L":"1136"},{"zsiAn9P1":"1","1e6jxQzf":"5001"},{"zsiAn9P1":"1","edy7fq3L":"1215"},` +
		`{"zsiAn9P1":"2","edy7fq3L":"1059"}]`
	run = assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+
		`,"CHd0w9WU":[{"nA95Bdj6":"0","5Z1LNoyH":"1"}],"2I9V0o6J":[{"j28VNcUW":"5200000"}],`+members+`}`).SuccessJSON)
	same("5200000", deckPos(run.MissionDecks), "0:1:1", "1:1:2", "2:1:3")
	same("5200000 en base", stored(), "0:1:1", "1:1:2", "2:1:3")

	// The reserve (99) takes the point after the squads' points: 5000015, "2,1,15".
	run = assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+
		`,"2I9V0o6J":[{"j28VNcUW":"5000015"}],"w5vHLT0q":[{"zsiAn9P1":"99"},{"zsiAn9P1":"1"},{"zsiAn9P1":"0"}]}`).SuccessJSON)
	same("5000015", deckPos(run.MissionDecks), "0:2:1", "1:1:1", "99:15:1")

	// No squad in the request: the pt_num squads, and the reserve if the mission enables it.
	run = assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+`,"2I9V0o6J":[{"j28VNcUW":"5000015"}]}`).SuccessJSON)
	same("5000015 without a squad", deckPos(run.MissionDecks), "0:2:1", "1:1:1", "99:15:1")

	// A mission that is not a Grand Mission: the stored positions, as with no mission.
	run = assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+`,"2I9V0o6J":[{"j28VNcUW":"12"}]}`).SuccessJSON)
	if len(run.MissionDecks) != 10 || run.MissionDecks[0].NowPointNum != 2 || run.MissionDecks[1].NowPointNum != 1 {
		t.Fatalf("unknown mission: %v", deckPos(run.MissionDecks))
	}
}
