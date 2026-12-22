package gifts

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/gme"
)

// TestCampaignSeries: the step When of a series (extension X28): every day, week or month, with
// or without an end, rejections next to the field, what is typed kept.
func TestCampaignSeries(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	at := time.Date(testNow.Year()+1, time.January, 10, 18, 0, 0, 0, gme.LocalZone())
	series := func(every, times, day string) url.Values {
		return url.Values{"rhythm": {"series"}, "every": {every}, "times": {times}, "day": {day}, "time": {"18:00"}}
	}
	const when = "/gifts/campaigns/1/when"
	day := at.Format(time.DateOnly)
	b.draft(gemsOf("Weekly", "2"), url.Values{"audience": {"all"}}, series("weekly", "3", day))
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE repeat_every = 'weekly until 2027-01-24';"); n != 1 {
		t.Fatalf("weekly draft in the database: %d", n)
	}
	checkPage(t, "weekly", b.get(when), 200, `value="series" checked`, `name="times" value="3"`, "Sunday 10 January 2027 at 18:00", "Sunday 24 January 2027 at 18:00", "then it stops")
	checkPage(t, "weekly check", b.get("/gifts/campaigns/1/check"), 200, "3 times in all, the last one Sunday 24 January 2027 at 18:00", "Schedule the series from")
	checkPage(t, "weekly page", b.get("/gifts/campaigns/1"), 200, "every week until")
	checkPage(t, "list", b.get("/gifts"), 200, "Every week")

	for label, c := range map[string]struct {
		form url.Values
		want string
	}{
		"monthly on the 29th": {series("monthly", "", "2027-01-29"), "A monthly campaign starts on day 1 to 28, a day every month has."},
		"unknown rhythm":      {series("hourly", "", day), "Choose a day, a week or a month."},
		"too many":            {series("daily", "5000", day), "A number from 1 to 400"},
		"past":                {series("daily", "", "2026-11-01"), "This date has passed"},
		"no day":              {series("daily", "", ""), "Choose the day."},
		"nothing chosen":      {url.Values{}, "Choose when the gift goes out."},
	} {
		checkPage(t, label, b.post(when, when, c.form), 422, c.want)
	}
	if r := b.post(when, when, series("daily", "", day)); r.code != http.StatusSeeOther {
		t.Fatalf("daily without an end: %d\n%s", r.code, r.body)
	}
	checkPage(t, "daily", b.get(when), 200, "and so on, until you stop the series", "Monday 11 January 2027")
	// Back to once: the column follows.
	if r := b.post(when, when, url.Values{"rhythm": {"once"}, "day": {day}, "time": {"18:00"}}); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE repeat_every = '';"); n != 1 {
		t.Fatalf("back to once: %d", n)
	}
}

// TestLongSeries: a series longer than the form allows (the MCP server writes them) is read back
// with its true number of sendings and its true last date.
func TestLongSeries(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	at := time.Date(2027, time.January, 10, 18, 0, 0, 0, gme.LocalZone())
	if _, err := e.core.SaveCampaign(ctx, admincore.AdminActor(1, "admin", "127.0.0.1"), 0, admincore.CampaignInput{Title: "Daily",
		Rewards: []admincore.CampaignReward{{Type: "gems", Count: 1}}, Target: admincore.CampaignTarget{All: true},
		ScheduledAt: at.Unix(), Repeat: "daily until 2028-12-31"}); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "check", b.get("/gifts/campaigns/1/check"), 200, "722 times in all, the last one Sunday 31 December 2028 at 18:00")
	// The form does not shorten it silently: its number is refused.
	r := b.post("/gifts/campaigns/1/when", "/gifts/campaigns/1/when", url.Values{"rhythm": {"series"}, "every": {"daily"}, "times": {"722"},
		"day": {"2027-01-10"}, "time": {"18:00"}})
	checkPage(t, "when", r, 422, "A number from 1 to 400")
}
