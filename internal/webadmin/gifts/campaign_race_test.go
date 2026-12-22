package gifts

// Mass send (batch 128, review 5-03): sensitive mode was decided on a read of the campaign
// made before LaunchCampaign, outside its transaction. A "named players" draft changed to
// "all" between the two went out to everyone without re-entering the password.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCampaignAllWithoutReentryByRace(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	tokenOf := func(path string) string {
		m := csrfRe.FindStringSubmatch(b.get(path).body)
		if m == nil {
			t.Fatalf("no CSRF token on %s", path)
		}
		return m[1]
	}
	raw := func(path string, form url.Values) resp {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return b.send(req)
	}
	won := 0
	tries := 120
	for i := 1; i <= tries; i++ {
		id := b.draft(gemsOf("Outage", "3"), url.Values{"audience": {"one"}, "player": {"271 828 182"}}, url.Values{"rhythm": {"now"}})
		if id != strconv.Itoa(i) {
			t.Fatalf("draft %s, want %d", id, i)
		}
		tok := tokenOf("/gifts/campaigns/" + id + "/who")
		// "Old" session: a send to everyone should ask for the password again.
		if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
			t.Fatal(err)
		}
		seen := seenRe.FindStringSubmatch(b.get("/gifts/campaigns/" + id + "/check").body)
		if seen == nil {
			t.Fatalf("campaign %s: no fingerprint on its check page", id)
		}
		launch := url.Values{"csrf": {tok}, "seen": {seen[1]}}
		edit := url.Values{"csrf": {tok}, "audience": {"all"}}
		offset := time.Duration(i%24-18) * 150 * time.Microsecond // from -2.7 ms to +0.75 ms
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if offset > 0 {
				time.Sleep(offset)
			}
			raw("/gifts/campaigns/"+id+"/launch", launch)
		}()
		go func() {
			defer wg.Done()
			<-start
			if offset < 0 {
				time.Sleep(-offset)
			}
			raw("/gifts/campaigns/"+id+"/who", edit)
		}()
		close(start)
		wg.Wait()
		res, err := e.db.Exec(ctx, "SELECT state, target_json FROM admin_gift_campaigns WHERE id = $1;", i)
		if err != nil || res.Empty() {
			t.Fatalf("campaign %d: %v", i, err)
		}
		st, tg := res.Front().String("state"), res.Front().String("target_json")
		if st != "draft" && strings.Contains(tg, `"all":true`) {
			won++
			t.Logf("try %d (offset %v): campaign %s, target %s, without re-entry", i, offset, st, tg)
		}
	}
	if won > 0 {
		t.Fatalf("%d campaign(s) out of %d went to all players without re-entering the password", won, tries)
	}
}

// TestCampaignStartNeedsFingerprint: a start that does not send back what the check page showed
// has read nothing; it is answered like a campaign changed since, and nothing starts.
func TestCampaignStartNeedsFingerprint(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	id := b.draft(gemsOf("Outage", "3"), url.Values{"audience": {"one"}, "player": {"271 828 182"}}, url.Values{"rhythm": {"now"}})
	page := "/gifts/campaigns/" + id
	for _, action := range []string{"launch", "schedule"} {
		if r := b.post(page+"/who", page+"/"+action, url.Values{}); r.code != http.StatusConflict || !strings.Contains(r.body, "changed since you read it") {
			t.Fatalf("%s without a fingerprint: %d", action, r.code)
		}
	}
	res, err := e.db.Exec(t.Context(), "SELECT state FROM admin_gift_campaigns WHERE id = $1;", 1)
	if err != nil || res.Empty() || res.Front().String("state") != "draft" {
		t.Fatalf("campaign started without a fingerprint: %v", err)
	}
	if r := b.post(page+"/check", page+"/launch", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("launch from the check page: %d", r.code)
	}
}
