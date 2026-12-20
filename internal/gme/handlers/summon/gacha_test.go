package summon

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/util"
)

// The whole GachaList response, byte for byte, against the oracle's (account
// wFbOgVUm, tutorial finished, no ticket and no pick used), at the same time.
func TestGachaListMatchesOracle(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC).Unix())
	req, want := oracleLog(t, "http_log_Uo86DcRh_20261107_175543.log")
	p := insertPlayer(t, d, "wFbOgVUm", "DfLiCZkV", 0)
	req = strings.Replace(req, `"<redacted>"`, `"`+p.token+`"`, 1)

	res, err := call(t, GachaList, req)
	if err != nil || res.IsError() {
		t.Fatalf("GachaList: %v / %+v", err, res)
	}
	if res.SuccessJSON != want {
		t.Errorf("response differs from the oracle:\n%s\n---\n%s", head(res.SuccessJSON), head(want))
	}

	// During the tutorial: the tile of gate 2000 and its gate stay.
	exec(t, d, "UPDATE user_info SET tutorial_end_flag = 0 WHERE id = $1;", p.userID)
	out := success(t, GachaList, req)
	if !strings.Contains(asJSON(out["IBs49NiH"]), `"3rCmq58M":"2000"`) || !strings.Contains(asJSON(out["1IR86sAv"]), `"7Ffmi96v":"2000"`) {
		t.Error("the tutorial gate is missing during the tutorial")
	}
}

// head returns the start of a response, for failure messages.
func head(s string) string {
	if len(s) > 600 {
		return s[:600] + "…"
	}
	return s
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func gachaBody(p player, gate, count, payment string) string {
	return `{` + p.login() + `,"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}],"1IR86sAv":[{"7Ffmi96v":"` + gate +
		`","a329kbl8":"` + count + `","324b023k":"` + payment + `"}]}`
}

func TestGachaAction(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC).Unix())
	util.SeedRandomEngine(1)
	p := insertPlayer(t, d, "U0000100", "G0000100", 10)

	// A summon on 11960 (3 gems): one unit, the encyclopedia, the header.
	out := success(t, GachaAction, gachaBody(p, "11960", "1", "0"))
	if first(t, out, "6FrKacq7")["Kn51uR4Y"] != "5EdKHavF" || len(out["Km35HAXv"].([]any)) != 1 ||
		len(out["qC2tJs4E"].([]any)) != 1 || len(out["GV81ctzR"].([]any)) == 0 {
		t.Fatalf("response: %s", head(asJSON(out)))
	}
	if gems := first(t, out, "fEi17cnx")["03UGMHxF"]; gems != float64(7) {
		t.Errorf("gems after summon: %v", gems)
	}
	if _, ok := out["CGHaOZda"]; ok {
		t.Error("CGHaOZda is only sent by UnitSelectorGachaTicket")
	}
	if _, ok := out["a3d5d12i"]; ok {
		t.Error("a3d5d12i is only sent after a pull paid with V2 tickets")
	}

	// The rejections, in the order of the C++ checks.
	const invalid = "Invalid gacha request"
	refused(t, GachaAction, gachaBody(p, "11960", "1", "3"), invalid, false)
	refused(t, GachaAction, gachaBody(p, "11960", "11", "0"), invalid, false)
	refused(t, GachaAction, gachaBody(p, "12345", "1", "0"), "Invalid gacha", false)
	refused(t, GachaAction, gachaBody(p, "17650", "1", "0"), invalid, false) // selector gate
	refused(t, GachaAction, gachaBody(p, "8560", "1", "0"),
		"This banner has rotated out. Open Summon again to see this week's featured banners.", true)
	refused(t, GachaAction, gachaBody(p, "2000", "1", "0"), invalid, false)  // tutorial finished
	refused(t, GachaAction, gachaBody(p, "1000", "1", "1"), invalid, false)  // Honor: no ticket
	refused(t, GachaAction, gachaBody(p, "11960", "1", "1"), invalid, false) // gate's own tickets
	refused(t, GachaAction, gachaBody(p, "16920", "1", "2"), invalid, false) // no V2 ticket
	refused(t, GachaAction, gachaBody(p, "11960", "3", "0"), invalid, false) // 9 gems > 7
	refused(t, GachaAction, gachaBody(p, "11960", "1", "2"), invalid, false) // no V2 ticket owned
	refused(t, GachaAction, gachaBody(p, "1000", "1", "0"), invalid, false)  // 200 Honor points

	// Nothing was debited by the rejections.
	if gems := exec(t, d, "SELECT gems FROM user_info WHERE id = $1;", p.userID).At(0).Int32("gems"); gems != 7 {
		t.Errorf("gems after the rejections: %d", gems)
	}

	// Paid with V2 tickets: the inventory after the spending, the type at 0.
	exec(t, d, "INSERT INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES ($1, 8, 2);", p.userID)
	out = success(t, GachaAction, gachaBody(p, "11960", "2", "2"))
	if got := asJSON(out["a3d5d12i"]); got != `[{"Rs7bCE3t":"0","b0D2iq2d":"8"}]` {
		t.Errorf("inventaire V2: %s", got)
	}
	if len(out["Km35HAXv"].([]any)) != 2 {
		t.Error("two units expected")
	}

	// Honor: 200 points per pull, counted toward trophy 100100.
	exec(t, d, "UPDATE user_info SET friend_points = 450 WHERE id = $1;", p.userID)
	success(t, GachaAction, gachaBody(p, "1000", "2", "0"))
	if fp := exec(t, d, "SELECT friend_points FROM user_info WHERE id = $1;", p.userID).At(0).Int32("friend_points"); fp != 50 {
		t.Errorf("Honor points: %d", fp)
	}
	if used := exec(t, d, "SELECT friend_p_use FROM user_team_archive WHERE user_id = $1;", p.userID).At(0).Int64("friend_p_use"); used != 400 {
		t.Errorf("friend_p_use: %d", used)
	}
}

// Intended deviation (E60): with a padder (BF_TILE_PAD), GachaList changes the image of the
// first tile the client shows, and only that; during the tutorial, nothing.
func TestGachaListPadsFirstTileE60(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	now := time.Date(2026, 11, 7, 17, 55, 43, 0, time.UTC).Unix()
	freezeClock(t, now)
	req, _ := oracleLog(t, "http_log_Uo86DcRh_20261107_175543.log")
	p := insertPlayer(t, d, "wFbOgVUm", "DfLiCZkV", 0)
	req = strings.Replace(req, `"<redacted>"`, `"`+p.token+`"`, 1)

	plain := railOf(t, success(t, GachaList, req))
	gmesummon.SetFirstTilePadder(func(img string) string { return "bftop84_" + img })
	t.Cleanup(func() { gmesummon.SetFirstTilePadder(nil) })
	padded := railOf(t, success(t, GachaList, req))
	if len(padded) <= len(plain) {
		t.Fatalf("%d tiles, %d without the padder: no variant announced", len(padded), len(plain))
	}
	for _, tile := range padded[len(plain):] {
		if img, _ := tile["In7lGGLn"].(string); !strings.HasPrefix(img, "bftop84_") || num(tile["qA7M9EjP"]) <= now {
			t.Errorf("announced tile: %s", asJSON(tile))
		}
	}
	first, changed := -1, 0
	for i := range plain {
		order, start, end := num(plain[i]["2r4EoNt4"]), num(plain[i]["qA7M9EjP"]), num(plain[i]["SzV0Nps7"])
		if start <= now && now < end && (first < 0 || order < num(plain[first]["2r4EoNt4"])) {
			first = i
		}
		if asJSON(plain[i]) != asJSON(padded[i]) {
			changed++
		}
	}
	if first < 0 || changed != 1 || padded[first]["In7lGGLn"] != "bftop84_"+plain[first]["In7lGGLn"].(string) {
		t.Fatalf("first tile %d, %d tile(s) changed: %s", first, changed, head(asJSON(padded)))
	}

	exec(t, d, "UPDATE user_info SET tutorial_end_flag = 0 WHERE id = $1;", p.userID)
	if out := asJSON(success(t, GachaList, req)["IBs49NiH"]); strings.Contains(out, "bftop84_") {
		t.Error("a padded tile during the tutorial")
	}
}

// railOf returns the tiles of a GachaList response.
func railOf(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	var rail []map[string]any
	for _, v := range out["IBs49NiH"].([]any) {
		rail = append(rail, v.(map[string]any))
	}
	if len(rail) == 0 {
		t.Fatal("GachaList without tiles")
	}
	return rail
}

// num reads a number of a decoded response (number or numeric string).
func num(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
