package events

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

func writeArchive(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoginCampaign(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	useCache(t, cache.New())
	dir := t.TempDir()
	// Days out of order: the loader sorts.
	writeArchive(t, dir, "login_campaign.json", `[
 {"day": 3, "rewards": [{"kind": "selector", "name": "S", "id": 7, "count": 1}, {"kind": "bogus", "name": "B", "id": 0, "count": 1}]},
 {"day": 1, "rewards": [{"kind": "gem", "name": "Gem", "id": 0, "count": 1}, {"kind": "token", "name": "Burst Token", "id": 61, "count": 200}]},
 {"day": 2, "rewards": [{"kind": "unit", "name": "Totem", "id": 50354, "count": 2}, {"kind": "honor", "name": "H", "id": 0, "count": 50}, {"kind": "zel", "name": "Z", "id": 0, "count": 0}]}
]`)
	LoadLoginCampaignArchive(dir)
	t.Cleanup(func() { gDays = nil })
	if days := LoginCampaignDays(); len(days) != 3 || days[0].Day != 1 || days[2].Day != 3 {
		t.Fatalf("calendar: %+v", days)
	}

	day1 := unixAt(2026, time.November, 7, 12, 0, 0)
	freezeClock(t, day1)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")

	advance := func(when int64) LoginCampaignState {
		t.Helper()
		freezeClock(t, when)
		return noErr(AdvanceLoginCampaign(ctx, d, id))
	}
	presents := func() []string {
		var out []string
		for _, r := range exec(t, d, "SELECT present_type, target_id, target_cnt, description FROM user_presents ORDER BY present_id;").Rows() {
			out = append(out, itoa(r.Int32("present_type"))+"/"+r.String("target_id")+"/"+itoa(r.Int32("target_cnt"))+"/"+r.String("description"))
		}
		return out
	}

	if s := advance(day1); s != (LoginCampaignState{CurrentDay: 1, TotalDays: 3, FirstForTheDay: true}) {
		t.Fatalf("day 1: %+v", s)
	}
	// Same day (before 08:00 UTC the next day): same slot, nothing paid.
	if s := advance(day1 + 19*3600); s != (LoginCampaignState{CurrentDay: 1, TotalDays: 3}) {
		t.Fatalf("day 1 again: %+v", s)
	}
	want := []string{"8//1/Login Bonus Day 1", "8004/61/200/Login Bonus Day 1"}
	if got := presents(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("gifts of day 1: %v", got)
	}

	if s := advance(day1 + 86400); s.CurrentDay != 2 || !s.FirstForTheDay {
		t.Fatalf("day 2: %+v", s)
	}
	// One unit per present, Honor credited directly, a zero quantity skipped.
	got := presents()
	if len(got) != 4 || got[2] != "6/50354/1/Login Bonus Day 2" || got[3] != got[2] {
		t.Fatalf("gifts of day 2: %v", got)
	}
	if fp := queryInt(t, d, "SELECT friend_points FROM user_info WHERE id = 'u1';"); fp != 50 {
		t.Fatalf("Honor: %d", fp)
	}

	if s := advance(day1 + 2*86400); s.CurrentDay != 3 || !s.FirstForTheDay {
		t.Fatalf("day 3: %+v", s)
	}
	got = presents()
	if len(got) != 5 || got[4] != "8005/7/1/This ticket can be used to select from a weekly refreshing"+
		" (Friday at 0:00 Server Time) list of 10 heroes" {
		t.Fatalf("gifts of day 3: %v", got)
	}

	// The run is over: the grid stays lit, the day is recorded.
	if s := advance(day1 + 3*86400); s.CurrentDay != 3 || s.FirstForTheDay {
		t.Fatalf("after the end: %+v", s)
	}
	if last := exec(t, d, "SELECT last_day FROM user_login_campaign WHERE user_id = 'u1';").At(0).String("last_day"); last != "2026-11-10" {
		t.Fatalf("last_day = %s", last)
	}
	// A day recorded later than today is held.
	if s := advance(day1); s.CurrentDay != 3 || s.FirstForTheDay {
		t.Fatalf("clock going backwards: %+v", s)
	}
	if len(presents()) != 5 {
		t.Fatal("paid twice")
	}

	info := LoginCampaignInfo(LoginCampaignState{CurrentDay: 2, TotalDays: 3, FirstForTheDay: true})
	if string(packets.Marshal(&packets.UserLoginCampaignInfoResp{CampaignInfo: info})) !=
		`{"3da6bd0a":[{"H1Dkq93v":"1","ad6i23pO":2,"1adb38d5":"3","4tswNoV9":1}]}` {
		t.Fatalf("block: %s", packets.Marshal(&packets.UserLoginCampaignInfoResp{CampaignInfo: info}))
	}
}

func TestLoginCampaignLoadErrors(t *testing.T) {
	useCache(t, cache.New())
	t.Cleanup(func() { gDays = nil })
	dir := t.TempDir()
	// An unknown key (annotation) prevents loading: empty calendar.
	writeArchive(t, dir, "login_campaign.json", `[{"day": 1, "note": "x", "rewards": []}]`)
	LoadLoginCampaignArchive(dir)
	if len(LoginCampaignDays()) != 0 {
		t.Fatal("unknown key accepted")
	}
	LoadLoginCampaignArchive("")
	LoadLoginCampaignArchive(filepath.Join(dir, "absent"))
	if len(LoginCampaignDays()) != 0 {
		t.Fatal("calendar without a file")
	}
	// Empty calendar: nothing moves forward.
	freezeClock(t, unixAt(2026, time.November, 7, 12, 0, 0))
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	if s := noErr(AdvanceLoginCampaign(ctx, d, id)); s != (LoginCampaignState{}) {
		t.Fatalf("empty calendar: %+v", s)
	}
	// Problems of the forge override.
	for _, tc := range []struct {
		days []LoginCampaignDayRow
		want string
	}{
		{nil, "The calendar has no days."},
		{[]LoginCampaignDayRow{{Day: 0, Rewards: []LoginCampaignPrizeRow{{Kind: "gem", Count: 1}}}}, "Day 0: days are numbered from 1."},
		{[]LoginCampaignDayRow{{Day: 2, Rewards: []LoginCampaignPrizeRow{{Kind: "gem", Count: 1}}}}, "Days must run 1, 2, 3, ... with no gap: day 1 is missing."},
		{[]LoginCampaignDayRow{{Day: 1}}, "Day 1 has no rewards."},
		{[]LoginCampaignDayRow{{Day: 1, Rewards: []LoginCampaignPrizeRow{{Kind: "gem", Count: 0}}}}, "Day 1's gem reward must count at least 1."},
		{[]LoginCampaignDayRow{{Day: 1, Rewards: []LoginCampaignPrizeRow{{Kind: "unit", ID: 5, Count: 1}}}}, "Day 1's unit 5 is not in the game."},
		{[]LoginCampaignDayRow{{Day: 1, Rewards: []LoginCampaignPrizeRow{{Kind: "x", Count: 1}}}},
			"Day 1 has a reward of kind \"x\"; the kinds are gem, zel, karma, honor, unit, item, ticket, selector and token."},
	} {
		if got, bad := forgeCalendarProblem(tc.days); !bad || got != tc.want {
			t.Errorf("%+v: %q", tc.days, got)
		}
	}
}
