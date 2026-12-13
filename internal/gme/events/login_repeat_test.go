package events

import (
	"testing"
	"time"

	"bfserver/internal/cache"
)

// TestLoginCampaignRepeatX26 checks extension X26 (docs/intended-deviations.md): the
// override's calendar can start again at day 1 after its last day, every Monday or every
// month; without the option it stops, as before.
func TestLoginCampaignRepeatX26(t *testing.T) {
	useCppZone(t) // days switch at 08:00 UTC
	useCache(t, cache.New())
	t.Cleanup(func() { gDays, gRepeat = nil, RepeatStop })
	archiveDir := t.TempDir()
	writeArchive(t, archiveDir, "login_campaign.json", `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]}]`)
	balance := overlayDir(t)
	const days = `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]},` +
		`{"day":2,"rewards":[{"kind":"zel","name":"Zel","id":0,"count":100}]},` +
		`{"day":3,"rewards":[{"kind":"karma","name":"Karma","id":0,"count":10}]}]`

	load := func(text string) {
		t.Helper()
		putOverlay(t, balance, "login_campaign.json", &text)
		LoadLoginCampaignArchive(archiveDir)
		if why := ValidateLoginCampaignOverlay([]byte(text)); why != "" {
			t.Fatalf("rejected: %s", why)
		}
	}
	// at is noon UTC on a day of November or December 2026.
	at := func(m time.Month, d int) int64 { return unixAt(2026, m, d, 12, 0, 0) }

	// run logs a new player in on each date and returns the cell after each login, with a
	// "*" when that login paid.
	run := func(user string, dates ...int64) []string {
		t.Helper()
		d := newTestDB(t)
		id := insertUser(t, d, user)
		var out []string
		for _, when := range dates {
			freezeClock(t, when)
			s := noErr(AdvanceLoginCampaign(ctx, d, id))
			cell := itoa(s.CurrentDay)
			if s.FirstForTheDay {
				cell += "*"
			}
			out = append(out, cell)
		}
		paid := queryInt(t, d, "SELECT COUNT(*) FROM user_presents;")
		out = append(out, "presents="+itoa(int32(paid)))
		return out
	}
	expect := func(name string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: %v, want %v", name, got, want)
			}
		}
	}
	nov := func(d int) int64 { return at(time.November, d) }

	// The image's form: stops at the last day (unchanged behaviour).
	load(days)
	if LoginCampaignRepeat() != RepeatStop {
		t.Fatalf("array form: %s", LoginCampaignRepeat())
	}
	expect("stop", run("u1", nov(7), nov(8), nov(9), nov(10), nov(11)),
		"1*", "2*", "3*", "3", "3", "presents=3")

	// The object form with "stop" behaves the same.
	load(`{"format":1,"repeat":"stop","days":` + days + `}`)
	expect("stop object", run("u2", nov(7), nov(8), nov(9), nov(10)), "1*", "2*", "3*", "3", "presents=3")

	// Loop: day 1 again after the last day, the same day counted once.
	load(`{"format":1,"repeat":"loop","days":` + days + `}`)
	if LoginCampaignRepeat() != RepeatLoop || len(LoginCampaignDays()) != 3 {
		t.Fatalf("loop: %s, %d days", LoginCampaignRepeat(), len(LoginCampaignDays()))
	}
	expect("loop", run("u3", nov(7), nov(8), nov(9), nov(10), nov(10)+3600, nov(11)),
		"1*", "2*", "3*", "1*", "1", "2*", "presents=5")

	// Weekly: 2026-11-07 is a Saturday. Monday the 9th starts again at day 1 although the
	// run is not over; a finished run waits for the next Monday.
	load(`{"format":1,"repeat":"weekly","days":` + days + `}`)
	expect("weekly", run("u4", nov(7), nov(8), nov(9), nov(10), nov(11), nov(12), nov(16)),
		"1*", "2*", "1*", "2*", "3*", "3", "1*", "presents=6")
	// A missed week changes nothing: the next login still starts again at day 1.
	expect("weekly gap", run("u5", nov(7), nov(18)), "1*", "1*", "presents=2")

	// Monthly: December starts again at day 1; within a month the run stops at its end.
	load(`{"format":1,"repeat":"monthly","days":` + days + `}`)
	expect("monthly", run("u6", nov(26), nov(27), nov(28), nov(29), at(time.December, 1), at(time.December, 2)),
		"1*", "2*", "3*", "3", "1*", "2*", "presents=5")

	// A cell placed by the admin with "paid at their next login" (empty last_day) is not a
	// new period: the player goes on from it.
	d := newTestDB(t)
	id := insertUser(t, d, "u7")
	exec(t, d, "INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ('u7', 1, '');")
	freezeClock(t, at(time.December, 1))
	if s := noErr(AdvanceLoginCampaign(ctx, d, id)); s.CurrentDay != 2 || !s.FirstForTheDay {
		t.Fatalf("placed cell: %+v", s)
	}

	// Back to the image: the calendar stops again.
	putOverlay(t, balance, "login_campaign.json", nil)
	LoadLoginCampaignArchive(archiveDir)
	if LoginCampaignRepeat() != RepeatStop {
		t.Fatalf("image: %s", LoginCampaignRepeat())
	}
}

// TestLoginCampaignRepeatRejectedX26: a wrong object is rejected as a whole, in the same
// words by the loader and by the admin's dry run; the image's calendar is then served.
func TestLoginCampaignRepeatRejectedX26(t *testing.T) {
	useCache(t, cache.New())
	t.Cleanup(func() { gDays, gRepeat = nil, RepeatStop })
	archiveDir := t.TempDir()
	writeArchive(t, archiveDir, "login_campaign.json", `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]}]`)
	balance := overlayDir(t)
	const day = `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]}]`
	for _, tc := range []struct{ text, want string }{
		{`{"format":2,"repeat":"loop","days":` + day + `}`, `"format" must be 1.`},
		{`{"format":1,"repeat":"daily","days":` + day + `}`, `"repeat" is "daily"; it is stop, loop, weekly or monthly.`},
		{`{"format":1,"repeat":"loop","days":[]}`, "The calendar has no days."},
		{`{"format":1,"days":` + day + `}`, ""}, // missing key: a read error
		{`{"format":1,"repeat":"loop","days":` + day + `,"note":"x"}`, ""},
	} {
		text := tc.text
		putOverlay(t, balance, "login_campaign.json", &text)
		LoadLoginCampaignArchive(archiveDir)
		got := ValidateLoginCampaignOverlay([]byte(text))
		if got == "" || (tc.want != "" && got != tc.want) {
			t.Errorf("%s: %q", text, got)
		}
		if LoginCampaignRepeat() != RepeatStop || len(LoginCampaignDays()) != 1 {
			t.Errorf("%s: %s, %d days served", text, LoginCampaignRepeat(), len(LoginCampaignDays()))
		}
	}
}
