package social

import (
	"strings"
	"testing"
)

func TestDisplayTime(t *testing.T) {
	for at, want := range map[int64]string{0: "01/01 00:00 UTC", 1_800_000_000: "01/15 08:00 UTC", 1_800_000_059: "01/15 08:00 UTC"} {
		if got := displayTime(at); got != want {
			t.Errorf("displayTime(%d) = %q, want %q", at, got, want)
		}
	}
}

func TestGuildHandlers(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "QA", 10, "11")
	b := insertPlayer(t, d, "QB", 10, "12")
	c := insertPlayer(t, d, "QC", 10, "13")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'QA';")
	exec(t, d, "UPDATE user_info SET zel = 49999 WHERE id = 'QC';")

	// Without a guild: the founding cost, a zeroed row, no recommended guilds.
	noGuild := `{"IkdSufj5":[{"sD73jd20":"0","s35idar9":"","qp37xTDh":"","dDKCN293":"0","osidufj5":"0","P_RANK":"0",` +
		`"sc83dkh3":"0","SivJ9sL9":"0","aBcniqj8":"","Siv49s0l":"0","39bDai1y":"0","b6D19bg9":0,"o94cnA8P":""}],` +
		`"csIuech30":[],"jKeiqDbl":[{"ODdetio0":"3","HFAI8WT4":"50000"}]}`
	if got := success(t, GuildInfo, a.body("")); got != noGuild {
		t.Errorf("GuildInfo without a guild =\n%s", got)
	}

	create := func(p player, name, desc, art string) string {
		return p.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"` + name + `","qp37xTDh":"` + desc + `","dDKCN293":"` + art + `"}]`)
	}
	refused(t, GuildCreate, create(a, ` \t\r\n `, "x", "1"), "A guild needs a name.", false, true)
	res, err := call(t, GuildCreate, create(c, "Pauvre", "", "1"))
	if err != nil || res.ErrorMsg != "Insufficient funds" || res.ExceptionMsg != "Not enough Zel to found a guild" || res.Retry || res.ReturnHome {
		t.Errorf("insufficient funds = %+v, %v", res, err)
	}
	raw := success(t, GuildCreate, create(a, "  My Guild ", " Hello ", "abc"))
	want := `{"baD81eqw":[],"nMe3ai17":[],"IkdSufj5":[{"sD73jd20":"1","s35idar9":"My Guild","qp37xTDh":"Hello","dDKCN293":"1",` +
		`"osidufj5":"1","P_RANK":"1","sc83dkh3":"0","SivJ9sL9":"1","aBcniqj8":"name-QA","Siv49s0l":"0","39bDai1y":"0",` +
		`"b6D19bg9":0,"o94cnA8P":"2027-01-15"}],"csIuech30":[{"sD73jd20":"1","h7eY3sAK":"QA","B5JQyV8j":"name-QA",` +
		`"2Fh3J7ng":"10","98WfKiyA":"911","bM7RLu5K":"","gr48vsdJ":"1","9SVsdnwl":"0","23b6d2ia":"0","Z0Y4RoD7":"1",` +
		`"93nclsc8":"1000","JmFn3g9t":"","Fnxab5CN":"","2pAyFjmZ":"1","pn16CNah":"10011","4A6LzBxr":"10","e7DK0FQT":"11",` +
		`"67CApcti":"12","q08xLEsy":"13","PWXu25cg":"14","cuIWp89g":"0","TokWs1B3":"0","RT4CtH5d":"0","t4m1RH6Y":"0",` +
		`"GcMD0hy6":"0","e6mY8Z0k":"0","C1HZr3pb":"0","X6jf8DUw":"0","Ge8Yo32T":"0","mZA7fH2v":"0","nj9Lw7mV":"1011",` +
		`"3NbeC8AB":"3","iEFZ6H19":"0","RQ5GnFE2":"0","cP83zNsv":"0","LjY4DfRg":"0","49sa3sld":"0"}],"jKeiqDbl":[]}`
	if raw != want {
		t.Errorf("GuildCreate =\n%s\nwant\n%s", raw, want)
	}
	if int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'QA';") != 10000 {
		t.Error("fee deducted")
	}
	// Already in a guild: refunded, the current guild.
	exec(t, d, "UPDATE user_info SET zel = 50000 WHERE id = 'QA';")
	if got := success(t, GuildCreate, create(a, "Two", "", "7")); !strings.Contains(got, `"s35idar9":"My Guild"`) ||
		int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'QA';") != 50000 {
		t.Errorf("second founding = %.200s", got)
	}

	// B applies, A accepts from the requests screen: "{}" (A already had a guild).
	success(t, GuildJoin, b.body(`"aj38Jk10":[{"sD73jd20":"1","h7eY3sAK":"QB","xvkLFco0":"1"}]`))
	joined := decode(t, success(t, GuildJoinedList, a.body("")))
	rows := list(joined, "aj38Jk10")
	if len(rows) != 1 || rows[0]["7ad38bad"] != "1" || rows[0]["sD73jd20"] != "0" || rows[0]["xvkLFco0"] != "1" ||
		rows[0]["SL7ySqi8"] != "01/15 08:00 UTC" || rows[0]["pn16CNah"] != "10011" || rows[0]["nj9Lw7mV"] != "1011" {
		t.Errorf("demandes = %v", rows)
	}
	if got := success(t, GuildInviteManage, a.body(`"aj38Jk10":[{"7ad38bad":"1","ad8D1kqP":"1"}]`)); got != "{}" {
		t.Errorf("acceptance by the guild = %s", got)
	}
	// A invites C: C accepts it from their box and receives the guild.
	success(t, GuildJoin, a.body(`"aj38Jk10":[{"sD73jd20":"1","h7eY3sAK":"QC","xvkLFco0":"2"}]`))
	msgs := list(decode(t, success(t, InboxMessageManage, c.body(`"YBsNO3cI":[{"78Zema70":"0","Hhgi79M1":"2"}]`))), "D9dkXSPY")
	if len(msgs) != 1 || msgs[0]["oohpPLCt"] != "90" || msgs[0]["y53KRhOb"] != "Guild invitation: My Guild" ||
		msgs[0]["bQvVOkkR"] != "name-QA invited you to join My Guild." || msgs[0]["7ad38bad"] != "2" || msgs[0]["78Zema70"] != "2" {
		t.Errorf("C's inbox = %v", msgs)
	}
	if got := success(t, InboxMessageManage, c.body(`"YBsNO3cI":[{"78Zema70":"5","Hhgi79M1":"7"}]`)); got != "{}" {
		t.Errorf("without reading = %s", got)
	}
	got := decode(t, success(t, GuildInviteManage, c.body(`"aj38Jk10":[{"7ad38bad":"2","ad8D1kqP":"1"}]`)))
	if g := list(got, "IkdSufj5"); len(g) != 1 || g[0]["SivJ9sL9"] != "3" || len(list(got, "csIuech30")) != 3 {
		t.Errorf("guild joined = %v", got)
	}

	// Board: unread badge for B until they open it.
	board := decode(t, success(t, GuildBoardPost, a.body(`"YBsNO3cI":[{"ZC0msu2L":"  Hi  "}]`)))
	posts := list(board, "adf38ba1")
	if len(posts) != 1 || posts[0]["ZC0msu2L"] != "Hi" || posts[0]["o94cnA8P"] != "01/15 08:00 UTC" || posts[0]["pn16CNah"] != "10011" ||
		posts[0]["98WfKiyA"] != "911" || posts[0]["2Fh3J7ng"] != "10" {
		t.Errorf("board = %v", posts)
	}
	flag := func(p player) any {
		return list(decode(t, success(t, GuildInfo, p.body(""))), "IkdSufj5")[0]["b6D19bg9"]
	}
	if flag(b) != float64(1) || flag(a) != float64(0) {
		t.Error("board badge")
	}
	success(t, GuildBoardInfo, b.body(""))
	if flag(b) != float64(0) {
		t.Error("board read")
	}

	// Ranking: the player's guild on the last row; "-" without a guild.
	insertPlayer(t, d, "QD", 10, "14")
	dd := player{userID: "QD", gumiID: "GQD", token: "tok-QD"}
	ranking := decode(t, success(t, GuildRanking, dd.body(`"g7hx43Pq":[{"C6W4Vpow":"1","X7hZ03iq":"0"}]`)))
	rk := list(ranking, "g7hx43Pq")
	if len(rk) != 2 || rk[0]["P_RANK"] != "1" || rk[0]["C6W4Vpow"] != "1" || rk[0]["X7hZ03iq"] != "1" ||
		rk[1]["s35idar9"] != "-" || rk[1]["sD73jd20"] != "0" || rk[1]["dDKCN293"] != "1" || rk[1]["P_RANK"] != "0" ||
		len(list(ranking, "mK6fd7L7")) != 1 || list(ranking, "Nebq4d8x")[0]["z1I0P1Qk"] != "1800000000" {
		t.Errorf("ranking = %v", ranking)
	}
	detail := list(decode(t, success(t, GuildRankingDetail, dd.body(`"R6YwbeCB":[{"dk39bDa1":"1","sD73jd20":"1"}]`))), "R6YwbeCB")
	if len(detail) != 3 || detail[0]["s35idar9"] != detail[0]["B5JQyV8j"] || detail[2]["P_RANK"] != "3" {
		t.Errorf("detail = %v", detail)
	}
	if got := success(t, GuildRankingDetail, dd.body(`"R6YwbeCB":[{"dk39bDa1":"1","sD73jd20":"0"}]`)); got != `{"R6YwbeCB":[]}` {
		t.Errorf("detail without guild = %s", got)
	}
	if got := success(t, GuildMemberGuildInfo, dd.body(`"csIuech30":[{"h7eY3sAK":"QB"}]`)); !strings.Contains(got, `"Nt38aDqi":"10"`) {
		t.Errorf("View Guild = %s", got)
	}
	for _, empty := range []struct {
		name string
		got  string
	}{
		{"GuildMemberGuildInfo", success(t, GuildMemberGuildInfo, dd.body(`"csIuech30":[{"h7eY3sAK":"QD"}]`))},
		{"GuildJoinedList", success(t, GuildJoinedList, dd.body(""))},
		{"GuildBoardInfo", success(t, GuildBoardInfo, dd.body(""))},
		{"GuildBoardPost", success(t, GuildBoardPost, dd.body(`"YBsNO3cI":[{"ZC0msu2L":"x"}]`))},
		{"GuildMemberUpdate", success(t, GuildMemberUpdate, a.body(`"csIuech30":[{"h7eY3sAK":"QB","gr48vsdJ":"2"}]`))},
		{"GuildUpdate", success(t, GuildUpdate, b.body(`"IkdSufj5":[{"sD73jd20":"1","qp37xTDh":"x","dDKCN293":"2","ad8bdAj1":"-1"}]`))},
		{"GuildUnimplemented", success(t, GuildUnimplemented, a.body(""))},
	} {
		if empty.got != "{}" {
			t.Errorf("%s = %s", empty.name, empty.got)
		}
	}
	if int64Of(t, d, "SELECT member_type AS v FROM user_guild_members WHERE member_id = 'QB';") != 2 {
		t.Error("B Vice")
	}

	// Settings: description and emblem; disbanding by the Guild Master.
	success(t, GuildUpdate, a.body(`"IkdSufj5":[{"sD73jd20":"1","qp37xTDh":" New ","dDKCN293":"1000","ad8bdAj1":"0"}]`))
	g := exec(t, d, "SELECT description, guild_art_id FROM user_guilds WHERE guild_id = 1;").At(0)
	if g.String("description") != "New" || g.Int32("guild_art_id") != 1 {
		t.Error("settings")
	}
	success(t, GuildUpdate, a.body(`"IkdSufj5":[{"sD73jd20":"1","qp37xTDh":"","dDKCN293":"1","ad8bdAj1":"-1"}]`))
	if int64Of(t, d, "SELECT COUNT(*) AS v FROM user_guild_members;") != 0 || success(t, GuildInfo, b.body("")) != noGuild {
		t.Error("disbanded")
	}
}

// Intended deviation (E18): a database error during founding also cancels the fee.
// The C++ took the 50,000 zel outside the transaction and gave it back only on a rejection.
func TestGuildCreateFeeNotLostOnError(t *testing.T) {
	noCacheInstalled(t)
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	a := insertPlayer(t, d, "QA", 10, "11")
	exec(t, d, "UPDATE user_info SET zel = 60000 WHERE id = 'QA';")
	exec(t, d, "DROP TABLE user_guilds;") // founding fails after the charge

	res, err := call(t, GuildCreate, a.body(`"IkdSufj5":[{"sD73jd20":"0","s35idar9":"My Guild","qp37xTDh":"","dDKCN293":"1"}]`))
	if err == nil && !res.IsError() {
		t.Fatalf("founding without table: %+v", res)
	}
	if zel := int64Of(t, d, "SELECT zel AS v FROM user_info WHERE id = 'QA';"); zel != 60000 {
		t.Fatalf("zel %d after a failed founding (60000 expected: fee rolled back)", zel)
	}
}
