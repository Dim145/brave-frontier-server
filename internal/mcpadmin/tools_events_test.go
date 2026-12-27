package mcpadmin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// eventsFixture is a server with 60 events of 1 to 3 missions, the first with 300 offers and the
// others with 2, and a permanent Bazaar of 120 offers paid with two tokens; the overlay replaces an
// offer, removes one and adds one. The clock is in the second week of the rotation.
func eventsFixture(t *testing.T, archive map[string]string) func(args map[string]any) (map[string]any, string) {
	t.Helper()
	dir := t.TempDir()
	offer := func(id string, token, n int, name, source string) string {
		return fmt.Sprintf(`{"id":"%s","token_id":%d,"name":"%s","price":%d,"limit":2,"reward_type":6,"target_id":%d,"quantity":1,"source":"%s"}`, id, token, name, 10+n, 70000+n, source)
	}
	var pool, permanent []string
	for i := range 60 {
		var payouts, offers []string
		for m := range 1 + i%3 {
			payouts = append(payouts, fmt.Sprintf(`{"mission":%d,"amount":10,"mode":"daily"}`, 500+m))
		}
		n := 2
		if i == 0 {
			n = 300
		}
		for o := range n {
			offers = append(offers, offer(fmt.Sprintf("e%d-%d", i, o), 40+i, o, fmt.Sprintf("Event Prize %d", o), "wiki"))
		}
		pool = append(pool, fmt.Sprintf(`{"name":"Festival %d","token":%d,"payouts":[%s],"offers":[%s]}`, i+1, 40+i, strings.Join(payouts, ","), strings.Join(offers, ",")))
	}
	for i := range 120 {
		permanent = append(permanent, offer(fmt.Sprintf("p-%d", i), 8+i%2, i, fmt.Sprintf("Standing Prize %d", i), "house"))
	}
	files := map[string]string{
		"archive/event_rotation.json": `{"about":"The order is the calendar","first_week":"2026-10-26","grace_seconds":900,"pool":[` + strings.Join(pool, ",") + `]}`,
		"archive/event_exchange.json": `[` + strings.Join(permanent, ",") + `]`,
		"balance/server/archive/event_exchange.json": `{"format":1,"file":"event_exchange.json","records":[` + offer("p-0", 8, 0, "Changed Prize", "house") + `,` +
			offer("new", 9, 5, "New Prize", "house") + `],"delete":["p-1"]}`,
	}
	for name, text := range archive {
		files[name] = text
	}
	for name, text := range files {
		if text == "" {
			continue
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t, func(cfg *Config) {
		ov := overlay.New(overlay.Config{Root: filepath.Join(dir, "balance"), ArchiveRoot: filepath.Join(dir, "archive"), DB: cfg.DB, Log: quiet})
		cfg.Overlay = func() *overlay.Service { return ov }
		snap := catalog.Build(catalog.Sources{Tokens: []packets.EventTokenInfo{{TokenID: 8, Name: "Rift Token"}, {TokenID: 41, Name: "Shell"}},
			Missions: []packets.MissionMst{{ID: 500, NameKey: "Den Delving"}}})
		cfg.Catalog = func() *catalog.Snapshot { return snap }
		cfg.Now = func() time.Time { return time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC) }
	}, false)
	_, secret := e.key("game.read")
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	return func(args map[string]any) (map[string]any, string) {
		t.Helper()
		return callTool(t, cs, "events", args)
	}
}

func TestEventsShort(t *testing.T) {
	call := eventsFixture(t, nil)
	out, refused := call(nil)
	if refused != "" {
		t.Fatal(refused)
	}
	if n := size(t, out); n > 8_000 {
		t.Errorf("the short answer has %d characters", n)
	}
	var got eventsAnswer
	decode(t, out, &got)
	if got.Total != 60 || got.Shown != linesDefault || got.NextOffset != linesDefault || got.Events[1] != (eventLine{eventRef{2, "Festival 2"}, 41, "Shell", 2, 2}) ||
		got.Events[0].Offers != 300 || got.Events[0].TokenName != "" {
		t.Errorf("events: %+v %+v", got.listPage, got.Events[:2])
	}
	if len(got.Weeks) != eventsWeeks || got.Weeks[0].From != "2026-11-02" || *got.Weeks[0].Event != (eventRef{2, "Festival 2"}) || *got.Weeks[3].Event != (eventRef{5, "Festival 5"}) {
		t.Errorf("weeks: %+v", got.Weeks)
	}
	if r := got.Rotation; r == nil || r.Problem != "" || r.FirstWeek != "2026-10-26" || r.FromOverlay || r.About != "" {
		t.Errorf("rotation: %+v", got.Rotation)
	}
	// 120 offers, one removed, one added.
	if b := got.Bazaar; b == nil || b.Offers != 120 || b.Removed != 1 || b.Digest == "" || len(b.Tokens) != 2 || b.Tokens[0] != (bazaarToken{8, "Rift Token", 60}) ||
		b.Tokens[1] != (bazaarToken{9, "", 60}) {
		t.Errorf("permanent Bazaar: %+v", got.Bazaar)
	}
	if strings.Contains(fmt.Sprint(out), "Prize") {
		t.Error("the short answer lists offers")
	}

	// The second page: the ten other events, without what the first one gave.
	out, _ = call(map[string]any{"offset": linesDefault})
	got = eventsAnswer{}
	decode(t, out, &got)
	if got.Shown != 10 || got.NextOffset != 0 || got.Events[9].Place != 60 || got.Weeks != nil || got.Rotation != nil || got.Bazaar != nil {
		t.Errorf("second page: %+v", got)
	}
	for query, place := range map[string]int{"festival 17": 17, "shell": 2, "42": 3} {
		out, _ = call(map[string]any{"query": query})
		got = eventsAnswer{}
		decode(t, out, &got)
		if len(got.Events) == 0 || got.Events[0].Place != place {
			t.Errorf("query %q: %+v", query, got.Events)
		}
	}
}

func TestEventsDetail(t *testing.T) {
	call := eventsFixture(t, nil)
	seen := map[string]bool{}
	for offset, calls := 0, 0; ; calls++ {
		out, refused := call(map[string]any{"event": 1, "offset": offset, "limit": 200})
		if refused != "" || calls > 2 {
			t.Fatalf("offset %d: %s", offset, refused)
		}
		var got eventDetail
		decode(t, out, &got)
		if got.Name != "Festival 1" || got.Offers != 300 || got.Bazaar.Total != 300 || got.Bazaar.Sources["wiki"] != 300 || got.Rotation.About == "" ||
			len(got.Payouts) != 1 || got.Payouts[0] != (payoutLine{500, "Den Delving", 10, "daily"}) {
			t.Fatalf("detail: %+v", got)
		}
		// 60 events: the first one was last week, and comes back in 59.
		if len(got.NextWeeks) != 1 || got.NextWeeks[0] != "2027-12-20" {
			t.Errorf("next weeks: %v", got.NextWeeks)
		}
		for _, o := range got.Bazaar.Offers {
			if seen[o.ID] || o.Event != 1 || o.Token != 40 {
				t.Errorf("offer: %+v", o)
			}
			seen[o.ID] = true
		}
		if offset = got.Bazaar.NextOffset; offset == 0 {
			break
		}
	}
	if len(seen) != 300 {
		t.Errorf("%d offers over the pages", len(seen))
	}
}

func TestEventsOffers(t *testing.T) {
	call := eventsFixture(t, nil)
	list := func(args map[string]any) offersAnswer {
		t.Helper()
		args["list"] = "offers"
		out, refused := call(args)
		if refused != "" {
			t.Fatalf("%v: %s", args, refused)
		}
		var got offersAnswer
		decode(t, out, &got)
		return got
	}
	// 120 permanent offers with the removed one, the added one, 300 and 59 times 2 of the events.
	if got := list(map[string]any{}); got.Total != 539 || got.Shown != linesDefault || got.Sources["house"] != 121 || got.Sources["wiki"] != 418 ||
		got.Offers[0].State != overlay.OfferReplaced || got.Offers[0].Name != "Changed Prize" || got.Offers[1].State != overlay.OfferRemoved || got.Offers[2].State != "" {
		t.Errorf("offers: %+v %v %+v", got.listPage, got.Sources, got.Offers[:3])
	}
	if got := list(map[string]any{"query": "new prize"}); got.Total != 1 || got.Offers[0].State != overlay.OfferAdded || got.Offers[0].Event != 0 {
		t.Errorf("added offer: %+v", got)
	}
	if got := list(map[string]any{"token": 41}); got.Total != 2 || got.Offers[1].Event != 2 {
		t.Errorf("offers of a token: %+v", got)
	}
	if got := list(map[string]any{"query": "p-7"}); got.Total == 0 || !strings.HasPrefix(got.Offers[0].ID, "p-7") {
		t.Errorf("offer by its id: %+v", got)
	}
	if got := list(map[string]any{"query": "nothing like it"}); got.Total != 0 || got.Note != "no offers found" || got.Offers == nil {
		t.Errorf("no offer: %+v", got)
	}
	for want, args := range map[string]map[string]any{
		"not both": {"event": 1, "list": "offers"}, "unknown list": {"list": "gates"}, "list=offers": {"token": 8}, "the rotation has 60": {"event": 61}, "from 1": {"event": -1},
	} {
		if _, refused := call(args); !strings.Contains(refused, want) {
			t.Errorf("%v: %q, expected %q", args, refused, want)
		}
	}
}

// TestEventsWithoutFiles: a file that cannot be read does not hide the other.
func TestEventsWithoutFiles(t *testing.T) {
	call := eventsFixture(t, map[string]string{"archive/event_rotation.json": ""})
	out, refused := call(nil)
	if refused != "" || out["rotation_error"] == nil || out["permanent_bazaar"] == nil {
		t.Errorf("without rotation: %s %v", refused, out)
	}
	if out, refused = call(map[string]any{"list": "offers"}); refused != "" || out["rotation_error"] == nil || out["total"] != float64(121) {
		t.Errorf("offers without rotation: %s %v", refused, out["total"])
	}
	if _, refused = call(map[string]any{"event": 1}); refused == "" {
		t.Error("detail without rotation accepted")
	}
	call = eventsFixture(t, map[string]string{"archive/event_exchange.json": ""})
	if out, refused = call(nil); refused != "" || out["permanent_bazaar_error"] == nil || out["total"] != float64(60) {
		t.Errorf("without Bazaar: %s %v", refused, out["permanent_bazaar_error"])
	}
	// The rotation does not start on a Monday: said, without weeks.
	call = eventsFixture(t, map[string]string{"archive/event_rotation.json": `{"about":"","first_week":"2026-10-27","grace_seconds":900,"pool":[{"name":"Gods","token":48,"payouts":[],"offers":[]}]}`})
	if out, refused = call(nil); refused != "" || out["weeks"] != nil || !strings.Contains(fmt.Sprint(out["rotation"]), "cannot run") {
		t.Errorf("stopped rotation: %s %v", refused, out)
	}
}
