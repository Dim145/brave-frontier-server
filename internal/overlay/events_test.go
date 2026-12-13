package overlay

// The events domain (batch W8): what the forms prepare (rotation reordered, featured event
// created, Bazaar offers added, replaced and removed), validated as a dry run then written,
// is taken as is by the real startup (LoadEventRotation then LoadExchangeArchive); and the
// startup and the dry-run validation agree when the Bazaar breaks: the overlay's rotation
// is set aside, the image's one is served.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
)

// bootEvents loads the events at startup, in the order of cmd/bfserver.
func bootEvents(t *testing.T, archiveDir string) {
	t.Helper()
	events.LoadLoginCampaignArchive(archiveDir)
	if err := events.LoadEventRotation(archiveDir); err != nil {
		t.Fatalf("LoadEventRotation: %v", err)
	}
	if err := events.LoadExchangeArchive(archiveDir); err != nil {
		t.Fatalf("LoadExchangeArchive: %v", err)
	}
}

// sameEventVerdict checks that the startup report (forgeStatus.php) and the dry-run verdict
// of each present file agree.
func sameEventVerdict(t *testing.T, s *Service, label string) {
	t.Helper()
	for p, name := range map[string]string{PathEventRotation: "event_rotation.json", PathEventExchange: "event_exchange.json",
		PathLoginCampaign: "login_campaign.json"} {
		if _, present, _ := s.ReadFile(p); !present {
			continue
		}
		st, ok := forge.GetArchiveStatus(name)
		v := s.VerdictNow(p)
		if !ok || st.Applied == v.Refused() || st.Error != v.Error {
			t.Errorf("%s, %s: startup %v %q, dry run %+v", label, name, st.Applied, st.Error, v)
		}
		var boot, dry []string
		for _, r := range st.Rejected {
			boot = append(boot, r.ID+": "+r.Reason)
		}
		for _, r := range v.Rejected {
			dry = append(dry, r.ID+": "+r.Reason)
		}
		if strings.Join(boot, "\n") != strings.Join(dry, "\n") {
			t.Errorf("%s, %s: dropped at startup %q, dry run %q", label, name, boot, dry)
		}
	}
}

func TestEventFormsLikeBoot(t *testing.T) {
	dir, f := oracleLayout(t, nil)
	archiveDir := filepath.Join(dir, "archive")
	prev := cache.Instance()
	// Last cleanup run: the image's rotation and Bazaar, without overlay.
	t.Cleanup(func() {
		events.LoadLoginCampaignArchive(archiveDir)
		_ = events.LoadEventRotation(archiveDir)
		_ = events.LoadExchangeArchive(archiveDir)
	})
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		cache.SetInstance(prev)
	})
	c := bootOracle(t, dir, f)
	bootEvents(t, archiveDir)
	now := cachetest.OracleBoot
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: archiveDir,
		DB: testDB(t), Log: quiet, Now: func() time.Time { return now }})
	week := gme.GameWeekAt(now.Unix())

	st, err := s.EventRotation()
	if err != nil {
		t.Fatal(err)
	}
	bz, err := s.Bazaar()
	if err != nil {
		t.Fatal(err)
	}
	image := st.Rotation
	current, ok := events.FeaturedEventIndex(week)
	if len(image.Pool) < 3 || !ok || st.FromOverlay || len(bz.Offers) < 3 {
		t.Skip("image's rotation or Bazaar too short")
	}

	// 1. The rotation: the two events that follow the week's one swapped, and a new event at
	// the end (free token, free mission, one unit and one item for sale).
	used := map[int32]bool{}
	paying := map[uint32]bool{}
	var unitOffer, itemOffer EventOffer
	for _, e := range image.Pool {
		used[e.Token] = true
		for _, p := range e.Payouts {
			paying[p.Mission] = true
		}
		for _, o := range e.Offers {
			if o.RewardType == 6 && o.ExtraSkill == 0 && unitOffer.ID == "" {
				unitOffer = o
			}
		}
	}
	for _, o := range bz.Offers {
		used[o.TokenID] = true
		if o.RewardType != 6 && itemOffer.ID == "" {
			itemOffer = o.EventOffer
		}
	}
	var token int32
	for _, tk := range c.EventTokenMst() {
		if id := int32(tk.TokenID); id > 0 && !used[id] {
			token = id
			break
		}
	}
	var mission uint32
	for _, list := range c.MissionsByDungeon().All() {
		for _, m := range list {
			if m > 0 && !paying[uint32(m)] && mission == 0 {
				mission = uint32(m)
			}
		}
	}
	if token == 0 || mission == 0 || unitOffer.ID == "" || itemOffer.ID == "" {
		t.Skip("expected data missing")
	}
	r := image
	r.Pool = slices.Clone(image.Pool)
	a, b := (current+1)%len(r.Pool), (current+2)%len(r.Pool)
	r.Pool[a], r.Pool[b] = r.Pool[b], r.Pool[a]
	unitOffer.ID, unitOffer.Name, unitOffer.Price = "w8-unite", "W8 unit", 7
	item := itemOffer
	item.ID, item.Name, item.Limit = "w8-objet", "W8 item", 3
	r.Pool = append(r.Pool, RotationEvent{Name: "Forge W8", Token: token,
		Payouts: []EventPayout{{Mission: mission, Amount: 5, Mode: "daily"}}, Offers: []EventOffer{unitOffer, item}})
	ch1, err := s.EventRotationChange(r, st.SHA)
	if err != nil {
		t.Fatal(err)
	}
	// 2. The Bazaar: one offer added, the image's first one taken over, the last one removed.
	first, last := bz.Offers[0].EventOffer, bz.Offers[len(bz.Offers)-1].EventOffer
	first.Price += 3
	added := itemOffer
	added.ID, added.Name = "w8-bazar", "W8 addition"
	ch2, err := s.BazaarChange(BazaarEdit{Upsert: []EventOffer{first, added}, Remove: []string{last.ID}}, bz.SHA)
	if err != nil {
		t.Fatal(err)
	}
	changes := []Change{ch1, ch2}
	rep, err := s.Validate(ctx, changes)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Blocked || rep.Conflict {
		for _, fr := range rep.Files {
			t.Logf("%s: %+v", fr.Spec.Path, fr.After)
		}
		t.Fatal("change blocked")
	}
	var effects []string
	for _, fr := range rep.Files {
		effects = append(effects, inENs(fr.Effects)...)
	}
	all := strings.Join(effects, "\n")
	for _, want := range []string{"Week of Monday", "\"Forge W8\"", "added to the pool", "Offers of the permanent Bazaar"} {
		if !strings.Contains(all, want) {
			t.Errorf("effect %q missing:\n%s", want, all)
		}
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "events", changes); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "events", changes); !errors.As(err, new(*ConflictError)) {
		t.Errorf("conflict expected: %v", err)
	}

	// The next startup takes everything: same verdict, same calendar, same offers.
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "forms")
	for _, name := range []string{"event_rotation.json", "event_exchange.json"} {
		if got, ok := forge.GetArchiveStatus(name); !ok || !got.Applied || len(got.Rejected) > 0 {
			t.Errorf("%s: startup %+v", name, got)
		}
	}
	cfg := events.EventRotation()
	if !cfg.FromForge || len(cfg.Events) != len(r.Pool) || cfg.Events[len(cfg.Events)-1].Name != "Forge W8" ||
		cfg.Events[a].Token != r.Pool[a].Token {
		t.Errorf("served rotation: %+v", cfg)
	}
	weeks, ok := EventWeeks(r, week, len(r.Pool))
	if !ok {
		t.Fatal("EventWeeks")
	}
	for i, w := range weeks {
		got := events.EventScheduleAt(gme.GameWeekStart(week+int64(i)) + 3600)
		if got.Event == nil || got.Event.Token != w.Token || got.Event.Name != w.Name {
			t.Errorf("week %d: eventRotation.php %+v, form %+v", i, got.Event, w)
		}
	}
	if got := events.EventScheduleAt(now.Unix()); got.Event == nil || got.Event.Token != image.Pool[current].Token {
		t.Errorf("the week's event changed: %+v", got.Event)
	}
	catalog := map[string]events.ExchangeOffer{}
	for _, o := range events.EventExchangeCatalog() {
		catalog[o.ID] = o
	}
	if o := catalog["w8-bazar"]; o.Name != "W8 addition" || catalog[first.ID].Price != first.Price || catalog["w8-unite"].TokenID != token ||
		catalog["w8-objet"].Limit != 3 {
		t.Errorf("served Bazaar: %+v %+v", o, catalog[first.ID])
	}
	if _, still := catalog[last.ID]; still {
		t.Errorf("removed offer %s is still served", last.ID)
	}
	bz2, _ := s.Bazaar()
	if o, _ := bz2.Offer(last.ID); o.State != OfferRemoved {
		t.Errorf("state of the removed offer: %+v", o)
	}
	if o, _ := bz2.Offer("w8-bazar"); o.State != OfferAdded || len(bz2.Live()) != len(bz.Offers) {
		t.Errorf("state of the added offer: %+v, %d offers", o, len(bz2.Live()))
	}

	// 3. The broken Bazaar: an offer of the rotation reuses the id of an offer of the image. The
	// dry-run validation blocks; written by hand, the rotation is set aside at startup and the
	// image's one is served: both reports are the same.
	clash := r
	clash.Pool = slices.Clone(r.Pool)
	bad := clash.Pool[len(clash.Pool)-1]
	bad.Offers = slices.Clone(bad.Offers)
	bad.Offers[0].ID = bz.Offers[1].ID
	clash.Pool[len(clash.Pool)-1] = bad
	st2, _ := s.EventRotation()
	ch3, err := s.EventRotationChange(clash, st2.SHA)
	if err != nil {
		t.Fatal(err)
	}
	rep, err = s.Validate(ctx, []Change{ch3})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, "the game's own rotation is served") {
		t.Errorf("broken Bazaar not blocked: %+v", rep.Files[0].After)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "events", []Change{ch3}); !errors.As(err, new(*RefusedError)) {
		t.Errorf("refusal expected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "balance", PathEventRotation), ch3.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "broken Bazaar")
	got, _ := forge.GetArchiveStatus("event_rotation.json")
	if got.Applied || events.EventRotationFromForge() || len(events.EventRotation().Events) != len(image.Pool) ||
		!strings.Contains(got.Error, "Its Bazaar offers are invalid or clash with the Bazaar") {
		t.Errorf("fallback: %+v, %d events served", got, len(events.EventRotation().Events))
	}
	if x, _ := forge.GetArchiveStatus("event_exchange.json"); !x.Applied {
		t.Errorf("the overlay's Bazaar must stay taken: %+v", x)
	}

	// 4. A Bazaar offer that reuses the id of an offer of the rotation: it alone is set
	// aside, in the same words.
	if err := os.WriteFile(filepath.Join(dir, "balance", PathEventRotation), ch1.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	dup := added
	dup.ID = "w8-unite"
	bz3, _ := s.Bazaar()
	ch4, err := s.BazaarChange(BazaarEdit{Upsert: []EventOffer{dup}}, bz3.SHA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "balance", PathEventExchange), ch4.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "id already taken")
	if v := s.VerdictNow(PathEventExchange); v.Status != VerdictPartial || len(v.Rejected) != 1 || v.Rejected[0].ID != "w8-unite" {
		t.Errorf("duplicate offer: %+v", v)
	}

	// 5. The login calendar: one more day, taken as is.
	cal, err := s.LoginCalendar()
	if err != nil || len(cal.Days) == 0 {
		t.Fatalf("calendar: %v", err)
	}
	days := append(slices.Clone(cal.Days), LoginDay{Day: int32(len(cal.Days) + 1),
		Rewards: []LoginPrize{{Kind: "gem", Name: "Gem", Count: 2}, {Kind: "token", Name: "Jeton", ID: token, Count: 10}}})
	ch5, err := s.LoginCalendarChange(days, "", cal.SHA)
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := s.Validate(ctx, []Change{ch5}); err != nil || rep.Blocked {
		t.Fatalf("calendar blocked: %+v %v", rep.Files[0].After, err)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "connexion", []Change{ch5}); err != nil {
		t.Fatal(err)
	}
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "calendrier")
	if n := len(events.LoginCampaignDays()); n != len(days) {
		t.Errorf("served calendar: %d days, want %d", n, len(days))
	}
	// Extension X26: the same days starting again every month, written as an object and
	// served as such; "stop" writes the image's form (an array) again.
	cal, _ = s.LoginCalendar()
	ch6, err := s.LoginCalendarChange(days, events.RepeatMonthly, cal.SHA)
	if err != nil || !bytes.HasPrefix(ch6.Content, []byte("{")) {
		t.Fatalf("monthly calendar: %s %v", ch6.Content, err)
	}
	rep6, err := s.Validate(ctx, []Change{ch6})
	if err != nil || rep6.Blocked {
		t.Fatalf("monthly calendar blocked: %+v %v", rep6, err)
	}
	if all := strings.Join(inENs(rep6.Files[0].Effects), "\n"); !strings.Contains(all,
		"Calendar cycle: stops at the last day → starts again at day 1 on the 1st of each month (extension X26).") {
		t.Errorf("cycle effect missing:\n%s", all)
	}
	if _, _, err := s.Write(ctx, Actor{ID: 1, Login: "admin"}, OriginAdmin, "connexion", []Change{ch6}); err != nil {
		t.Fatal(err)
	}
	bootEvents(t, archiveDir)
	sameEventVerdict(t, s, "calendrier mensuel")
	if cal, _ = s.LoginCalendar(); cal.Repeat != events.RepeatMonthly || len(cal.Days) != len(days) ||
		events.LoginCampaignRepeat() != events.RepeatMonthly || len(events.LoginCampaignDays()) != len(days) {
		t.Errorf("monthly calendar: written %s/%d, served %s/%d", cal.Repeat, len(cal.Days),
			events.LoginCampaignRepeat(), len(events.LoginCampaignDays()))
	}
	ch7, _ := s.LoginCalendarChange(days, events.RepeatStop, cal.SHA)
	if !bytes.HasPrefix(ch7.Content, []byte("[")) {
		t.Errorf("stop must write the image's form: %s", ch7.Content)
	}
	days[2].Day = 99
	bad5, _ := s.LoginCalendarChange(days, "", "")
	if rep, _ := s.Validate(ctx, []Change{{Path: PathLoginCampaign, Content: bad5.Content, AnyBase: true}}); !rep.Blocked {
		t.Error("a calendar with gaps must be blocked")
	}
}

// The changes of the Bazaar and of the campaign, without the oracle's data.
func TestEventChanges(t *testing.T) {
	f := newFixture(t, nil)
	dir := filepath.Dir(f.root)
	write(t, filepath.Join(dir, "archive", "event_exchange.json"), `[{"id":"a","token_id":8,"name":"A","price":1,"limit":2,"reward_type":4,"target_id":10,"quantity":1,"source":"wiki"},`+
		`{"id":"b","token_id":8,"name":"B","price":1,"limit":2,"reward_type":4,"target_id":10}]`)
	write(t, filepath.Join(dir, "mst", "login_campaign_mst.json"), `{"1adb38d5":"56","H1Dkq93v":"1","b38adb8i":"/logincampaign/b.png","qA7M9EjP":1646294400}`)
	write(t, filepath.Join(dir, "mst", "login_campaign_reward_mst.json"), `{"bD18x9Ti":[{"H1Dkq93v":"1","b38adb8i":"/logincampaign/d1.png","n0He37p1":"1"},`+
		`{"H1Dkq93v":"1","b38adb8i":"/logincampaign/d2.png","n0He37p1":"2"},{"H1Dkq93v":"2","b38adb8i":"/x.png","n0He37p1":"1"}]}`)
	s := f.s
	bz, err := s.Bazaar()
	if err != nil || len(bz.Offers) != 2 || bz.Offers[1].Quantity != 1 || bz.SHA != "" {
		t.Fatalf("%+v %v", bz, err)
	}
	ch, err := s.BazaarChange(BazaarEdit{Upsert: []EventOffer{{ID: "c", TokenID: 8, Name: "C <1>", Price: 5, Limit: 1, RewardType: 6, TargetID: 20, Quantity: 1, ExtraSkill: 9}},
		Remove: []string{"a", "zz"}}, "")
	if err != nil || !strings.Contains(string(ch.Content), `"delete": [`) || !strings.Contains(string(ch.Content), `"extra_skill": 9`) ||
		!strings.Contains(string(ch.Content), `C <1>`) || strings.Contains(string(ch.Content), `zz`) {
		t.Fatalf("%s %v", ch.Content, err)
	}
	write(t, filepath.Join(f.root, PathEventExchange), string(ch.Content))
	bz, _ = s.Bazaar()
	if a, _ := bz.Offer("a"); a.State != OfferRemoved || len(bz.Live()) != 2 || bz.Offers[2].State != OfferAdded {
		t.Errorf("after writing: %+v", bz.Offers)
	}
	// Replacing a returns it to the Bazaar (its removal goes); returning c and a: nothing left,
	// file deleted.
	ch, _ = s.BazaarChange(BazaarEdit{Upsert: []EventOffer{{ID: "a", TokenID: 8, Name: "A2", Price: 2, Limit: 2, RewardType: 4, TargetID: 10, Quantity: 1}}}, bz.SHA)
	if strings.Contains(string(ch.Content), `"delete"`) {
		t.Errorf("the removal of a should have gone:\n%s", ch.Content)
	}
	if ch, _ = s.BazaarChange(BazaarEdit{Revert: []string{"a", "c"}}, bz.SHA); !ch.Delete {
		t.Errorf("deletion expected: %s", ch.Content)
	}
	write(t, filepath.Join(f.root, PathEventExchange), `{"format":1,"file":"event_exchange.json","records":3}`)
	if _, err := s.BazaarChange(BazaarEdit{Remove: []string{"a"}}, ""); !errors.As(err, new(*ErrForm)) {
		t.Errorf("unreadable file: %v", err)
	}

	// The campaign object: only the keys that differ from the image, as numbers.
	w, err := s.LoginWindow()
	if err != nil || w.Window.TotalDays != 56 || w.Window.Start != 1646294400 || w.Campaign != "1" || w.Overridden {
		t.Fatalf("%+v %v", w, err)
	}
	ch, err = s.LoginWindowChange(LoginWindow{Start: 1700000000, TotalDays: 56, Image: "/logincampaign/b.png"}, "")
	if err != nil || !strings.Contains(string(ch.Content), `"qA7M9EjP": 1700000000`) || strings.Contains(string(ch.Content), "1adb38d5") {
		t.Fatalf("%s %v", ch.Content, err)
	}
	if rep, err := s.Validate(ctx, []Change{ch}); err != nil || rep.Blocked {
		t.Fatalf("item refused: %+v %v", rep.Files[0].After, err)
	}
	write(t, filepath.Join(f.root, PathLoginMst), string(ch.Content))
	if w, _ = s.LoginWindow(); w.Window.Start != 1700000000 || !w.Overridden {
		t.Errorf("after writing: %+v", w)
	}
	if ch, _ = s.LoginWindowChange(w.Base, w.SHA); !ch.Delete {
		t.Errorf("back to the image: %s", ch.Content)
	}

	// The icons: day 2 changed, day 3 added, day 1 kept; the other campaign intact.
	ic, err := s.LoginIcons("1")
	if err != nil || len(ic.Icons) != 2 || ic.Icons[1].Image != "/logincampaign/d2.png" {
		t.Fatalf("%+v %v", ic, err)
	}
	ch, err = s.LoginIconsChange("1", []LoginIcon{{1, "/logincampaign/d1.png"}, {2, "/logincampaign/n2.png"}, {3, "/logincampaign/n3.png"}}, "")
	if err != nil || strings.Contains(string(ch.Content), "d1.png") || strings.Contains(string(ch.Content), "delete") ||
		!strings.Contains(string(ch.Content), `"n0He37p1": "3"`) {
		t.Fatalf("%s %v", ch.Content, err)
	}
	if rep, err := s.Validate(ctx, []Change{ch}); err != nil || rep.Blocked {
		t.Fatalf("icons refused: %+v %v", rep.Files[0].After, err)
	}
	write(t, filepath.Join(f.root, PathLoginIcons), string(ch.Content))
	if ic, _ = s.LoginIcons("1"); len(ic.Icons) != 3 || ic.Icons[1].Image != "/logincampaign/n2.png" {
		t.Errorf("after writing: %+v", ic)
	}
	ch, _ = s.LoginIconsChange("1", []LoginIcon{{1, "/logincampaign/d1.png"}}, ic.SHA)
	if !strings.Contains(string(ch.Content), `"delete": [`) || strings.Contains(string(ch.Content), "n3.png") {
		t.Errorf("removal of day 2:\n%s", ch.Content)
	}
	if rep, err := s.Validate(ctx, []Change{ch}); err != nil || rep.Blocked {
		t.Fatalf("removal refused: %+v %v", rep.Files[0].After, err)
	}
}
