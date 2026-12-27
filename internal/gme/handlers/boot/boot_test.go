package boot

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
)

func TestRegistered(t *testing.T) {
	ported := map[string]bool{}
	for _, name := range handlers.Ported() {
		ported[name] = true
	}
	for _, name := range []string{"Initialize", "UserInfo", "GetPlayerInfo", "HomeInfo", "UpdateInfoLight",
		"UpdateInfo", "NoticeUpdate", "UserLoginCampaignInfo", "NgwordCheck", "CreateUser", "TutorialSkip",
		"TutorialUpdate", "BadgeInfo", "BannerClick", "NoticeList", "NoticeReadUpdate", "TransferCodeIssue",
		"TransferCodeCheck", "Transfer", "UserEnteredFeature", "UserGemShardInfo", "AreaInfo",
		"GetScenarioPlayingInfo", "RaidUpScenarioInfo"} {
		if !ported[name] {
			t.Errorf("%s not registered", name)
		}
	}
}

// corpusResponse returns the decrypted response (a3vSYuq2) of the first request of this class
// in the phase 0 corpus. Skips the test without a corpus.
func corpusResponse(t *testing.T, class string) map[string]any {
	t.Helper()
	path := filepath.Join(cachetest.Root(), "data/corpus/session-20261105-185025.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Skip("corpus absent")
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<20), 64<<20)
	for sc.Scan() {
		var entry struct {
			Kind     string         `json:"kind"`
			ReqClass string         `json:"req_class"`
			Response map[string]any `json:"response"`
		}
		if err := json.Unmarshal(sc.Bytes(), &entry); err != nil || entry.Kind != "game" ||
			!strings.HasPrefix(entry.ReqClass, class) {
			continue
		}
		body, ok := entry.Response["a3vSYuq2"].(map[string]any)
		if !ok {
			t.Fatalf("%s: response without a3vSYuq2", class)
		}
		return body
	}
	t.Fatalf("%s absent from the corpus", class)
	return nil
}

// TestInitializeLikeOracle checks that the Initialize of a device without a player is that of
// the oracle (phase 0 corpus), field by field.
func TestInitializeLikeOracle(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	d := newTestDB(t)
	p := insertGumi(t, d, "g-oracle")

	want := corpusResponse(t, "InitializeRequest")
	got := success(t, Initialize, "{"+p.login()+"}")
	for key, w := range want {
		if !reflect.DeepEqual(got[key], w) {
			g, _ := json.Marshal(got[key])
			ws, _ := json.Marshal(w)
			t.Errorf("%s:\n  Go     %.300s\n  oracle %.300s", key, g, ws)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d keys, the oracle %d", len(got), len(want))
	}
}

// TestNewAccountFlow checks Initialize → CreateUser → UserInfo → TutorialUpdate → HomeInfo on
// a new database and the oracle's cache.
func TestNewAccountFlow(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-new")

	init := success(t, Initialize, "{"+p.login()+"}")
	if first(t, init, "IKqx1Cn9")["h7eY3sAK"] != "" {
		t.Fatalf("new player: %v", init["IKqx1Cn9"])
	}
	success(t, NgwordCheck, "{}")

	// Without a name: rejected; then created; then rejected (already created).
	res, _ := call(t, CreateUser, `{`+p.login()+`,"9u45RGcV":[{"Kn51uR4Y":"1"}]}`)
	if res.ErrorMsg != "Missing handle name" {
		t.Fatalf("without a name: %+v", res)
	}
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`
	if res, err := call(t, CreateUser, create); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	if res, _ := call(t, CreateUser, create); res.ErrorMsg != "User already exists" {
		t.Fatalf("double creation: %+v", res)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_units WHERE user_id = $1;", p.userID); n != 3 {
		t.Fatalf("units: %d", n)
	}
	if n := scalar(t, d, "SELECT unit_id FROM user_units WHERE user_id = $1 ORDER BY user_unit_id LIMIT 1;", p.userID); n != 20011 {
		t.Fatalf("starting unit: %d", n)
	}

	info := success(t, UserInfo, "{"+p.login()+"}")
	if first(t, info, "IKqx1Cn9")["B5JQyV8j"] != "Hero" || len(info["4ceMWH6k"].([]any)) != 3 {
		t.Fatalf("UserInfo: %v", info["IKqx1Cn9"])
	}
	for _, key := range []string{"yXNM8kL3", "Y73tHKS8", "Y73mHKS8", "2375D38i", "eFU7Qtb0", "5PR2VmH1",
		"8jBJ7uKR", "PQ56vbkI", "71U5wzhI", "kN2i7qds"} {
		if key == "kN2i7qds" {
			continue // UpdateInfoLight only
		}
		if _, ok := info[key]; !ok {
			t.Errorf("UserInfo without %s", key)
		}
	}
	if bar := info["71U5wzhI"].([]any); len(bar) != 1 || bar[0].(map[string]any)["kixHbe54"] != "20000" {
		t.Fatalf("item bar: %v", bar)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_decks WHERE user_id = $1 AND deck_type = 4;", p.userID); n != 10 {
		t.Fatalf("Chapter 3 squads: %d", n)
	}

	// TutorialUpdate: end of the tutorial, gifts only once.
	end := `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`","9sQM2XcN":"15","sv6BEI8X":"1"}]}`
	for i := 0; i < 2; i++ {
		if res, err := call(t, TutorialUpdate, end); err != nil || res.SuccessJSON != "{}" {
			t.Fatalf("TutorialUpdate: %+v %v", res, err)
		}
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = $1 AND receipt_type = 1;", p.userID); n != 3 {
		t.Fatalf("gifts: %d", n)
	}
	if n := scalar(t, d, "SELECT tutorial_status FROM user_info WHERE id = $1;", p.userID); n != 15 {
		t.Fatalf("tutorial_status: %d", n)
	}

	skip := success(t, TutorialSkip, "{}")
	if first(t, skip, "2bD8ak3D")["3tWuc7de"] != "1" {
		t.Fatalf("TutorialSkip: %v", skip)
	}

	// Intended deviation (E62): UserInfo has just sent this list of units.
	home := success(t, HomeInfo, "{"+p.login()+"}")
	if _, ok := home["4ceMWH6k"]; ok || home["fEi17cnx"] == nil {
		t.Fatalf("HomeInfo after UserInfo: %v", home)
	}
	gme.SetKeepUnitChoices(false) // the C++ response
	t.Cleanup(func() { gme.SetKeepUnitChoices(true) })
	home = success(t, HomeInfo, "{"+p.login()+"}")
	if len(home["4ceMWH6k"].([]any)) != 3 {
		t.Fatalf("HomeInfo: %v", home)
	}
	light := success(t, UpdateInfoLight, "{"+p.login()+"}")
	if first(t, light, "kN2i7qds")["38sHatGk"] == nil {
		t.Fatalf("UpdateInfoLight: %v", light)
	}
	upd := success(t, UpdateInfo, "{"+p.login()+"}")
	if first(t, upd, "AhSmZF07")["QxWZoA04"] != "1793907150" {
		t.Fatalf("UpdateInfo: %v", upd["AhSmZF07"])
	}
	player := success(t, GetPlayerInfo, "{"+p.login()+"}")
	if first(t, player, "zI2tJB7R")["dD64grYH"] != "1" { // the day's login counted by UserInfo
		t.Fatalf("GetPlayerInfo: %v", player["zI2tJB7R"])
	}
	badge := success(t, BadgeInfo, "{"+p.login()+"}")
	if _, ok := first(t, badge, "h23iRjGN")["dUujjBBK"]; !ok {
		t.Fatalf("BadgeInfo: %v", badge)
	}
	campaign := success(t, UserLoginCampaignInfo, "{"+p.login()+"}")
	if _, ok := campaign["3da6bd0a"]; !ok {
		t.Fatalf("UserLoginCampaignInfo: %v", campaign)
	}

	// A second login: the existing player is resumed.
	again := success(t, Initialize, "{"+p.login()+"}")
	if first(t, again, "IKqx1Cn9")["h7eY3sAK"] != p.userID {
		t.Fatalf("reprise: %v", again["IKqx1Cn9"])
	}
}

func TestSmallHandlers(t *testing.T) {
	useEmptyCache(t)
	d := newTestDB(t)
	p := insertPlayer(t, d, "u1", "g1")

	for _, fn := range []handlers.Func{UserGemShardInfo, AreaInfo, NgwordCheck} {
		if res, err := call(t, fn, "{}"); err != nil || res.SuccessJSON != "{}" {
			t.Fatalf("empty response: %+v %v", res, err)
		}
	}
	if res, _ := call(t, NoticeUpdate, "{"+p.login()+`,"1eun7Ly7":[{"wDgU3rAh":"2"}]}`); res.SuccessJSON != `{"oOmzJJSd":[],"bcdqwXES":[]}` {
		t.Fatalf("NoticeUpdate: %+v", res)
	}
	if res, _ := call(t, NoticeList, "{"+p.login()+"}"); res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("NoticeList: %+v", res)
	}
	if res, _ := call(t, NoticeReadUpdate, "{"+p.login()+"}"); res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("NoticeReadUpdate: %+v", res)
	}
	if res, _ := call(t, BannerClick, "{"+p.login()+`,"Pk5F1vhx":[{"oL71Fz3a":"7"}]}`); res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("BannerClick: %+v", res)
	}
	// Unknown session: the exception of getUserIdentity propagates.
	if _, err := call(t, NoticeList, `{"IKqx1Cn9":[{"h7eY3sAK":"u1","iN7buP2h":"unknown"}]}`); err == nil {
		t.Fatal("NoticeList without a session")
	}
	// BadgeInfo never makes the login fail: null badge.
	if res, err := call(t, BadgeInfo, `{"IKqx1Cn9":[{"h7eY3sAK":"u1","iN7buP2h":"unknown"}]}`); err != nil ||
		res.SuccessJSON != `{"h23iRjGN":{"u7Htm9P4":"0","yCLEs28F":"0","iakSd6m8":"0","4AjsNu0m":"0","dD40xrsh":"0","dUujjBBK":""}}` {
		t.Fatalf("BadgeInfo without a session: %+v %v", res, err)
	}
}

func TestUserEnteredFeature(t *testing.T) {
	useEmptyCache(t)
	d := newTestDB(t)
	p := insertPlayer(t, d, "u1", "g1")

	visit := func(features string) (handlers.HandleResult, error) {
		return call(t, UserEnteredFeature, "{"+p.login()+`,"2386Diw1":`+features+"}")
	}
	for body, msg := range map[string]string{
		`[]`: "Expected one feature visit",
		`[{"e63D1BV0":"1","MHx05sXt":"0","Diwl3b56":"0"},{"e63D1BV0":"2","MHx05sXt":"0","Diwl3b56":"0"}]`: "Expected one feature visit",
		`[{"e63D1BV0":"0","MHx05sXt":"0","Diwl3b56":"0"}]`:                                                "Invalid feature visit values",
		`[{"e63D1BV0":"-1","MHx05sXt":"3","Diwl3b56":"0"}]`:                                               "Invalid feature visit values",
		`[{"e63D1BV0":"1","MHx05sXt":"0","Diwl3b56":"1"}]`:                                                "Invalid feature visit values",
		`[{"e63D1BV0":"x"}]`: "Invalid feature visit",
	} {
		if res, err := visit(body); err != nil || res.ErrorMsg != msg {
			t.Errorf("%s: %+v %v, want %q", body, res, err, msg)
		}
	}
	for i := 0; i < 2; i++ {
		res, err := visit(`[{"e63D1BV0":"5","MHx05sXt":"0","Diwl3b56":"0"}]`)
		if err != nil || res.SuccessJSON != `{"2386Diw1":[{"e63D1BV0":"5","MHx05sXt":"0","Diwl3b56":"0"}]}` {
			t.Fatalf("visit: %+v %v", res, err)
		}
	}
	light := success(t, UpdateInfoLight, "{"+p.login()+"}")
	if len(light["2386Diw1"].([]any)) != 1 {
		t.Fatalf("UpdateInfoLight: %v", light)
	}
}

func TestScenario(t *testing.T) {
	useEmptyCache(t)
	d := newTestDB(t)
	p := insertPlayer(t, d, "u1", "g1")

	if res, _ := call(t, GetScenarioPlayingInfo, "{"+p.login()+"}"); res.SuccessJSON != `{"sBbp47fi":[]}` {
		t.Fatalf("no scenario: %+v", res)
	}
	for _, body := range []string{
		`,"1ry6BKoe":[{"N4XVE1uA":"12"},{"N4XVE1uA":"0,0@0@2@1&|0,0"},{"N4XVE1uA":""},{"N4XVE1uA":"0"},{"N4XVE1uA":"7"}]`,
		`,"1ry6BKoe":[{"N4XVE1uA":"12"}]`,
	} {
		if res, err := call(t, RaidUpScenarioInfo, "{"+p.login()+body+"}"); err != nil || res.SuccessJSON != "{}" {
			t.Fatalf("RaidUpScenarioInfo: %+v %v", res, err)
		}
	}
	// Unreadable body: acknowledged without storing anything.
	if res, err := call(t, RaidUpScenarioInfo, `{"1ry6BKoe":[{"N4XVE1uA":3}]}`); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("unreadable: %+v %v", res, err)
	}
	// E47: one row with every id, the only shape the client reads whole.
	res, _ := call(t, GetScenarioPlayingInfo, "{"+p.login()+"}")
	if res.SuccessJSON != `{"sBbp47fi":[{"mC1JcVM9":"7,12"}]}` {
		t.Fatalf("scenarios: %+v", res)
	}

	// BF_SCENARIO_REPLAY=false: the C++ response, one row per scenario.
	gme.SetScenarioReplay(false)
	t.Cleanup(func() { gme.SetScenarioReplay(true) })
	res, _ = call(t, GetScenarioPlayingInfo, "{"+p.login()+"}")
	if res.SuccessJSON != `{"sBbp47fi":[{"mC1JcVM9":"7"},{"mC1JcVM9":"12"}]}` &&
		res.SuccessJSON != `{"sBbp47fi":[{"mC1JcVM9":"12"},{"mC1JcVM9":"7"}]}` {
		t.Fatalf("C++ response: %+v", res)
	}
}

// clientScenarioList reads the response as the client does: each mC1JcVM9 empties the list, then
// adds the ids it holds, separated by commas (ReplayScenarioInfo::parseScenarioIDList).
func clientScenarioList(t *testing.T, resp map[string]any) []string {
	t.Helper()
	var list []string
	for _, row := range resp["sBbp47fi"].([]any) {
		list = strings.Split(row.(map[string]any)["mC1JcVM9"].(string), ",")
	}
	return list
}

// TestScenarioReplayE47: with several won missions in an area, the client's list has the scenes
// of all of them, once each, and those recorded in user_scenarios.
func TestScenarioReplayE47(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	p := insertPlayer(t, d, "u1", "g1")
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES"+
		" ('u1', '10', 2), ('u1', '20', 2), ('u1', '30', 2), ('u1', '40', 2), ('u1', '50', 2), ('u1', '60', 1);")

	// Mistral: mission 10 plays a tutorial ending that scenario_mst does not have, 60 is not won.
	want := []string{"10001", "10002", "10003", "10004"}
	if got := clientScenarioList(t, success(t, GetScenarioPlayingInfo, "{"+p.login()+"}")); !slices.Equal(got, want) {
		t.Fatalf("won missions: %v, want %v", got, want)
	}

	exec(t, d, "INSERT INTO user_scenarios (user_id, scenario_id, viewed_at) VALUES ('u1', 10002, 1), ('u1', 90001, 1);")
	want = append(want, "90001")
	if got := clientScenarioList(t, success(t, GetScenarioPlayingInfo, "{"+p.login()+"}")); !slices.Equal(got, want) {
		t.Fatalf("with recorded scenarios: %v, want %v", got, want)
	}
}

func TestTransfer(t *testing.T) {
	c := useEmptyCache(t)
	c.ServerConfig().RequireSessionToken = true
	c.ServerConfig().TransferPbkdf2Iterations = 1000
	c.ServerConfig().TransferCodeTtlDays = 30
	c.ServerConfig().TransferClaimTtlSeconds = 86400
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	old := insertPlayer(t, d, "uOld", "gOld")
	fresh := insertPlayer(t, d, "uNew", "gNew")

	transferLogin := func(p player, extra string) string {
		return `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"` + extra + `}]`
	}
	refusal := func(fn handlers.Func, body, msg string) {
		t.Helper()
		res, err := call(t, fn, body)
		if err != nil || !res.Retry || res.ErrorMsg != msg {
			t.Fatalf("expected rejection %q: %+v %v", msg, res, err)
		}
	}

	// Issue: password too short, then valid.
	refusal(TransferCodeIssue, "{"+transferLogin(old, `,"4WSu1irc":"ab"`)+"}", kBadPasswordMessage)
	issued := success(t, TransferCodeIssue, "{"+transferLogin(old, `,"4WSu1irc":"pass1234"`)+"}")
	info := first(t, issued, "IKqx1Cn9")
	code := info["LZ2PfNm4"].(string)
	if len(code) != 10 || info["4WSu1irc"] != "pass1234" || info["iyJH5k6p"] != "1802592000" {
		t.Fatalf("issuance: %v", info)
	}
	refusal(TransferCodeIssue, `{"IKqx1Cn9":[{"iN7buP2h":"unknown"}]}`, kNoSessionMessage)

	// Check: wrong password, its own code, then the target.
	refusal(TransferCodeCheck, "{"+transferLogin(fresh, `,"LZ2PfNm4":"`+code+`","4WSu1irc":"wrong"`)+"}", kBadCodeMessage)
	refusal(TransferCodeCheck, "{"+transferLogin(old, `,"LZ2PfNm4":"`+code+`","4WSu1irc":"pass1234"`)+"}", kOwnCodeMessage)
	refusal(TransferCodeCheck, "{"+transferLogin(fresh, `,"LZ2PfNm4":"12","4WSu1irc":"pass1234"`)+"}", kBadCodeMessage)
	checked := success(t, TransferCodeCheck, "{"+transferLogin(fresh, `,"LZ2PfNm4":" `+code+` ","4WSu1irc":"pass1234"`)+"}")
	if target := first(t, checked, "u3JU7LzQ"); target["h7eY3sAK"] != "uOld" || target["B5JQyV8j"] != "name-uOld" ||
		target["D9wXQI2V"] != "10" {
		t.Fatalf("target: %v", target)
	}
	if n := scalar(t, d, "SELECT failed_attempts FROM account_transfer_codes WHERE user_id = 'uOld';"); n != 0 {
		t.Fatalf("failures reset to zero: %d", n)
	}

	// Transfer (path A: the device key of gNew moves to gOld), then its replay.
	move := "{" + transferLogin(player{userID: "uOld", gumiID: fresh.gumiID, token: fresh.token},
		`,"LZ2PfNm4":"`+code+`","4WSu1irc":"pass1234"`) + "}"
	if res, err := call(t, Transfer, move); err != nil || res.SuccessJSON != `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}` {
		t.Fatalf("transfer: %+v %v", res, err)
	}
	if key := exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = 'gOld';").At(0).String("device_key"); key != "dev-gNew" {
		t.Fatalf("device key: %q", key)
	}
	if !exec(t, d, "SELECT device_key FROM gumi_live_users WHERE id = 'gNew';").At(0).IsNull("device_key") {
		t.Fatal("the old key remains")
	}
	if n := scalar(t, d, "SELECT model_change_count FROM user_info WHERE id = 'uOld';"); n != 1 {
		t.Fatalf("model_change_count: %d", n)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_codes;"); n != 0 {
		t.Fatalf("code consumed: %d", n)
	}
	if res, err := call(t, Transfer, move); err != nil || res.IsError() {
		t.Fatalf("replay: %+v %v", res, err)
	}
}

func TestTransferLimits(t *testing.T) {
	c := useEmptyCache(t)
	c.ServerConfig().TransferPbkdf2Iterations = 1000
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	p := insertPlayer(t, d, "u1", "g1")

	// Without a session or a usable device id: the "anon" bucket.
	if got := requesterOf(nil, "0000-0000-0000"); got != kAnonymousRequester {
		t.Fatalf("anon: %s", got)
	}
	if got := requesterOf(nil, "device-1234"); !strings.HasPrefix(got, "anon:") || len(got) != 37 {
		t.Fatalf("device: %s", got)
	}

	body := `{"IKqx1Cn9":[{"iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `","LZ2PfNm4":"1234567890","4WSu1irc":"x"}]}`
	for i := 0; i < 5; i++ {
		if res, _ := call(t, TransferCodeCheck, body); res.ErrorMsg != kBadCodeMessage {
			t.Fatalf("attempt %d: %+v", i, res)
		}
	}
	if res, _ := call(t, TransferCodeCheck, body); res.ErrorMsg != kRateLimitedMessage {
		t.Fatalf("limite: %+v", res)
	}

	// Six issues within the hour: the sixth rejected.
	issue := `{"IKqx1Cn9":[{"iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `","4WSu1irc":"pass1234"}]}`
	for i := 0; i < 5; i++ {
		if res, _ := call(t, TransferCodeIssue, issue); res.IsError() {
			t.Fatalf("issuance %d: %+v", i, res)
		}
	}
	if res, _ := call(t, TransferCodeIssue, issue); res.ErrorMsg != kRateLimitedMessage {
		t.Fatalf("issuances: %+v", res)
	}
}

// Intended deviation (E11): CreateUser stores a name brought down to the rule of DeckEdit,
// and two simultaneous CreateUser create only one player (the second gets "User already
// exists").
func TestCreateUserNameAndRace(t *testing.T) {
	useOracle(t)
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-race")
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"<Hero>\u0007` + strings.Repeat("!", 5000) + `","iN7buP2h":"` + p.gumiID +
		`","iN7buP1i":"` + p.token + `"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`

	hold, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 2)
	for i := 0; i < 2; i++ {
		go func() {
			res, err := call(t, CreateUser, create)
			switch {
			case err != nil:
				results <- "exception: " + err.Error()
			case res.IsError():
				results <- "rejected: " + res.ErrorMsg
			default:
				results <- "created"
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	_ = hold.Rollback()
	outcomes := []string{<-results, <-results}
	slices.Sort(outcomes)
	if outcomes[0] != "created" || outcomes[1] != "rejected: User already exists" {
		t.Fatalf("issues %v", outcomes)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM user_info WHERE gumi_user_id = $1;", p.gumiID); n != 1 {
		t.Fatalf("%d players for one account", n)
	}
	if name := exec(t, d, "SELECT username FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("username"); name != "Hero!!!!" {
		t.Fatalf("registered name %q", name)
	}
}
