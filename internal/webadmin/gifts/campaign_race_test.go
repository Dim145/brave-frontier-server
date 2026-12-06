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
		f := url.Values{"title": {"Outage"}, "description": {"Sorry!"}, "gems": {"3"}, "audience": {"selection"}, "ids": {"271 828 182"}, "op": {"save"}}
		if r := b.post("/gifts/new", "/gifts/new", f); r.code != http.StatusSeeOther {
			t.Fatalf("draft: %d\n%s", r.code, r.body)
		}
		id := strconv.Itoa(i)
		tok := tokenOf("/gifts/campaigns/" + id + "/edit")
		// "Old" session: a send to everyone should ask for the password again.
		if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
			t.Fatal(err)
		}
		launch := url.Values{"csrf": {tok}}
		edit := url.Values{"csrf": {tok}, "title": {"Outage"}, "description": {"Sorry!"}, "gems": {"3"}, "audience": {"all"}, "op": {"save"}}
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
			raw("/gifts/campaigns/"+id+"/edit", edit)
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
