package gifts

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"bfserver/internal/gme"
)

// TestCampaignRepeatForm: the Repeat field of a campaign (extension X28): choices, rejections
// next to the field, a weekly draft shown as such and kept when edited.
func TestCampaignRepeatForm(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "new campaign", b.get("/gifts/new"), 200, `name="repeat"`, `<option value="" selected>once</option>`,
		`<option value="weekly">every week</option>`, `<option value="monthly">every month</option>`)

	f := url.Values{"op": {"save"}, "title": {"Weekly"}, "gems": {"2"}, "audience": {"all"}, "repeat": {"weekly"}}
	r := b.post("/gifts/new", "/gifts/new", f)
	checkPage(t, "weekly without a time", r, 422, "A recurring campaign needs a start time.", `id="repeat-err"`,
		`<option value="weekly" selected>every week</option>`)
	day29 := time.Date(testNow.Year()+1, time.January, 29, 10, 0, 0, 0, gme.LocalZone()).Format(localLayout)
	f.Set("repeat", "monthly")
	f.Set("scheduled_at", day29)
	r = b.post("/gifts/new", "/gifts/new", f)
	checkPage(t, "monthly on the 29th", r, 422, "A monthly campaign starts on day 1 to 28, a day every month has.")
	f.Set("repeat", "hourly")
	r = b.post("/gifts/new", "/gifts/new", f)
	checkPage(t, "unknown repetition", r, 422, "Unknown repetition: hourly.")
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns;"); n != 0 {
		t.Fatalf("a rejection wrote %d campaign(s)", n)
	}

	f.Set("repeat", "weekly")
	f.Set("scheduled_at", testNow.Add(2*time.Hour).Format(localLayout))
	if r = b.post("/gifts/new", "/gifts/new", f); r.code != http.StatusSeeOther {
		t.Fatalf("weekly draft: %d\n%s", r.code, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE repeat_every = 'weekly';"); n != 1 {
		t.Fatalf("weekly draft in the database: %d", n)
	}
	checkPage(t, "weekly detail", b.get("/gifts/campaigns/1"), 200, "<dt>Repeat</dt><dd>every week</dd>", "Schedule the start")
	checkPage(t, "list", b.get("/gifts"), 200, "every week")
	checkPage(t, "edit form", b.get("/gifts/campaigns/1/edit"), 200, `<option value="weekly" selected>every week</option>`)
	// Back to once: the column follows.
	f.Set("repeat", "")
	if r = b.post("/gifts/campaigns/1/edit", "/gifts/campaigns/1/edit", f); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_gift_campaigns WHERE repeat_every = '';"); n != 1 {
		t.Fatalf("back to once: %d", n)
	}
}
