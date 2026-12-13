package campaign

import (
	"encoding/json"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// partyDecks returns hT95cq8K rows as "squad:order:type:unit".
func partyDecks(decks []packets.CampaignStartDeckEntry) string {
	var out []string
	for _, m := range decks {
		out = append(out, itoa(int32(m.DeckNum))+":"+itoa(int32(m.DispOrder))+":"+
			itoa(int32(m.MemberType))+":"+m.UserUnitID)
	}
	return strings.Join(out, " ")
}

// deckGet calls CampaignDeckGet, checks that its response carries both lists, and returns
// it strictly parsed.
func deckGet(t *testing.T, userID string) packets.CampaignDeckGetRunResp {
	t.Helper()
	body := call(t, CampaignDeckGet, "{"+login(userID)+"}").SuccessJSON
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &top); err != nil {
		t.Fatalf("CampaignDeckGet: %v (%s)", err, body)
	}
	if _, ok := top["w5vHLT0q"]; !ok {
		t.Errorf("CampaignDeckGet without w5vHLT0q (the map squads): %s", body)
	}
	if _, ok := top["hT95cq8K"]; !ok {
		t.Errorf("CampaignDeckGet without hT95cq8K: the Edit Squad screen keeps an empty list and"+
			" copies the home squad into squad 1, squads 2 and 3 empty (%s)", body)
	}
	var resp packets.CampaignDeckGetRunResp
	if err := packets.UnmarshalStrict([]byte(body), &resp); err != nil {
		t.Fatalf("CampaignDeckGet: %s, %v", body, err)
	}
	return resp
}

// TestCampaignDeckGetEditSquadE53: the squads composed for a Grand Mission come back to the
// Edit Squad screen under hT95cq8K, as CampaignStart sends them, so a new start finds
// squads 2 and 3 as the player left them.
func TestCampaignDeckGetEditSquadE53(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "grandMissionMst", []packets.GrandMissionMst{
		{MissionID: 5200000, PtNum: 3, MapInitPoint: packets.I32CommaList{1, 1, 1}},
	})
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	for _, id := range []string{"1136", "1215", "1059", "7"} {
		exec(t, d, "INSERT INTO user_units (user_unit_id, user_id, unit_id, unit_type_id, unit_lvl,"+
			" base_hp, base_atk, base_def, base_rec) VALUES ($1, 'alice', 10011, 1, 5, 1, 1, 1, 1);", id)
	}

	// No Grand Quest squad yet: the ordinary squads, in both lists (as CampaignStart).
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ('alice', 7, 1, 0, 0, 0);")
	resp := deckGet(t, "alice")
	if got := partyDecks(resp.PartyDecks); got != "0:0:0:7" {
		t.Fatalf("ordinary squads: hT95cq8K = %q", got)
	}
	if len(resp.Members) != 1 || resp.Members[0].UserUnitID != 7 {
		t.Fatalf("ordinary squads: w5vHLT0q = %+v", resp.Members)
	}

	// "Otherworldly Visitors", three squads as the client composed them on 2026-11-23:
	// the guests 5000 and 5001 lead squads 1 and 2.
	call(t, CampaignDeckEdit, "{"+login("alice")+`,"2I9V0o6J":[{"j28VNcUW":"5200000"}],"hT95cq8K":[`+
		`{"zsiAn9P1":"0","edy7fq3L":"","gr48vsdJ":"0","XuJL4pc5":"0","1e6jxQzf":"5000"},`+
		`{"zsiAn9P1":"0","edy7fq3L":"1136","gr48vsdJ":"1","XuJL4pc5":"1"},`+
		`{"zsiAn9P1":"1","edy7fq3L":"","gr48vsdJ":"0","XuJL4pc5":"0","1e6jxQzf":"5001"},`+
		`{"zsiAn9P1":"1","edy7fq3L":"1215","gr48vsdJ":"1","XuJL4pc5":"3"},`+
		`{"zsiAn9P1":"2","edy7fq3L":"1059","gr48vsdJ":"0","XuJL4pc5":"0"}]}`)

	resp = deckGet(t, "alice")
	want := "0:0:0:0 0:1:1:1136 1:0:0:0 1:3:1:1215 2:0:0:1059"
	if got := partyDecks(resp.PartyDecks); got != want {
		t.Fatalf("after the edit: hT95cq8K = %q, expected %q", got, want)
	}
	// Three squads, as many as the mission has: CampaignPartyScene::initialize keeps them.
	squads := map[packets.I32Str]bool{}
	for _, m := range resp.PartyDecks {
		squads[m.DeckNum] = true
	}
	if len(squads) != 3 {
		t.Fatalf("after the edit: %d squads, expected 3", len(squads))
	}
	// The map list does not change.
	if len(resp.Members) != 5 || resp.Members[3].UserUnitID != 1215 || resp.Members[3].Disporder != 3 {
		t.Fatalf("after the edit: w5vHLT0q = %+v", resp.Members)
	}

	// The same squads as the ones CampaignStart sends back.
	run := assertNoMasterTables(t, call(t, CampaignStart, "{"+login("alice")+`,"2I9V0o6J":[{"j28VNcUW":"5200000"}]}`).SuccessJSON)
	if got := partyDecks(run.PartyDecks); got != want {
		t.Fatalf("CampaignStart: hT95cq8K = %q, CampaignDeckGet %q", got, want)
	}
}
