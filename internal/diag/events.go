package diag

// The events and the coming weeks: the folder of the event of a week, the plan of the weeks with
// its holes and overlaps, the exchange of two weeks of the rotation, the review of the login
// calendar.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// ---- Folder of an event -----------------------------------------------------------------

// Points of the folder of an event, in order. A gift campaign and a piece of news go with an
// event without being needed for it: their points are optional.
const (
	PointEvent   = "event_planned"
	PointBattles = "missions_open"
	PointToken   = "token"
	PointBazaar  = "bazaar"
	PointGift    = "gift"
	PointNews    = "news"
)

// EventPoint is a point of the folder. Optional: the event is ready without it.
type EventPoint struct {
	Check
	Optional bool `json:"optional,omitempty"`
}

// EventDungeon is a dungeon that pays the token of the event.
type EventDungeon struct {
	ID       int32  `json:"id"`
	Name     string `json:"name"`
	Missions int    `json:"missions"` // that pay the token
	Open     int    `json:"open"`     // of those, the ones open at some time of the week
	Always   bool   `json:"always"`   // all of them are open all week
	Why      Level  `json:"why"`      // what decides, for the first closed mission or the first one
}

// EventFolder is what makes the event of a week for the players.
type EventFolder struct {
	Week  int64 `json:"week"`
	Start Time  `json:"start"`
	End   Time  `json:"end"`
	// Name is empty when the week has no event.
	Name     string         `json:"name"`
	Token    Ref            `json:"token"`
	Dungeons []EventDungeon `json:"dungeons"`
	Offers   int            `json:"offers"`
	Gifts    []Ref          `json:"gifts"`
	News     []Ref          `json:"news"`
	Points   []EventPoint   `json:"points"`
	Passed   int            `json:"passed"`
	Total    int            `json:"total"`
	// Summary: "4 of 6". Ready: every point that is not optional passes.
	Summary string `json:"summary"`
	Ready   bool   `json:"ready"`
	// NextStart: read as the next startup of the server will read it (overlay included).
	NextStart bool `json:"as_of_next_startup"`
}

// TokenPicture is the path of the picture of an event token, relative to content/.
func TokenPicture(id string) string {
	return "mytown_top/event_token_" + strings.Repeat("0", max(0, 4-len(id))) + id + "_item_icon.png"
}

// rotation returns the event rotation as it is written; ErrInput without an overlay.
func (s *Service) rotation() (overlay.EventRotationState, error) {
	o := s.overlay()
	if o == nil {
		return overlay.EventRotationState{}, fmt.Errorf("the overlay is disabled, the event rotation cannot be read: %w", ErrInput)
	}
	return o.EventRotation()
}

// eventOf returns the event of a week of r; nil when there is none.
func eventOf(r *overlay.EventRotationFile, week int64) *overlay.RotationEvent {
	weeks, ok := overlay.EventWeeks(*r, week, 1)
	if !ok || len(weeks) == 0 || weeks[0].Token == 0 {
		return nil
	}
	for i := range r.Pool {
		if r.Pool[i].Token == weeks[0].Token {
			return &r.Pool[i]
		}
	}
	return nil
}

// eventPage is the admin page of event e of r.
func eventPage(r *overlay.EventRotationFile, e *overlay.RotationEvent) string {
	for i := range r.Pool {
		if &r.Pool[i] == e {
			return "/events/event/" + itoa(i)
		}
	}
	return "/events"
}

// EventFolder returns the folder of the event of game week week, seen from at (a week already
// started is judged on what is left of it).
func (s *Service) EventFolder(ctx context.Context, week int64, at time.Time) (EventFolder, error) {
	start, end := gme.GameWeekStart(week), gme.GameWeekStart(week+1)
	out := EventFolder{Week: week, Start: Time(start), End: Time(end), NextStart: true,
		Dungeons: []EventDungeon{}, Gifts: []Ref{}, News: []Ref{}}
	st, err := s.rotation()
	if err != nil {
		return out, err
	}
	add := func(optional bool, c Check) {
		out.Points = append(out.Points, EventPoint{Check: c, Optional: optional})
	}
	e := eventOf(&st.Rotation, week)
	if e == nil {
		add(false, failed(PointEvent, "No event is planned that week.", Facts{Reason: "none", At: Time(start)}, "edit_events", "Plan an event", "/events"))
	} else {
		page := eventPage(&st.Rotation, e)
		out.Name, out.Token = e.Name, Ref{itoa(e.Token), s.cfg.Catalog().TokenName(e.Token)}
		add(false, passed(PointEvent, "The rotation puts "+fmt.Sprintf("%q", e.Name)+" that week.", Facts{Name: e.Name, At: Time(start), Until: Time(end)}))
		var battles Check
		if out.Dungeons, battles, err = s.eventDungeons(e, page, max(start, min(at.Unix(), end-1)), end); err != nil {
			return out, err
		}
		add(false, battles)
		add(false, s.tokenPoint(e, page))
		offers, bazaar := s.eventBazaar(e)
		out.Offers = offers
		add(false, bazaar)
	}
	gifts, err := s.giftDates(ctx, at.Unix(), start, end)
	if err != nil {
		return out, err
	}
	for _, g := range gifts {
		out.Gifts = append(out.Gifts, Ref{g.ID, g.Name})
	}
	if len(gifts) > 0 {
		add(true, passed(PointGift, count(int64(len(gifts)), "gift")+" planned that week.", Facts{Count: int64(len(gifts)), Items: out.Gifts}))
	} else {
		add(true, failed(PointGift, "No gift goes out that week.", Facts{Reason: "none"}, "new_campaign", "Prepare a gift", "/gifts/new"))
	}
	news, err := s.newsBetween(start, end)
	out.News = news
	if err != nil {
		add(true, Check{Code: PointNews, State: CheckUnknown, Text: "The announcements cannot be read: " + s.unread("announcements", err) + "."})
	} else if len(news) > 0 {
		add(true, passed(PointNews, count(int64(len(news)), "announcement")+" visible that week.", Facts{Count: int64(len(news)), Items: news}))
	} else {
		add(true, failed(PointNews, "No announcement is visible that week.", Facts{Reason: "none"}, "write_news", "Write an announcement", "/news/announce?category=event&model=event"))
	}
	out.Ready, out.Total = true, len(out.Points)
	for _, p := range out.Points {
		if p.State == CheckOK {
			out.Passed++
		} else if !p.Optional && p.State == CheckFailed {
			out.Ready = false
		}
	}
	out.Summary = fmt.Sprintf("%d of %d", out.Passed, out.Total)
	return out, nil
}

// unread logs why a source cannot be read and returns what a report says of it: the text of an
// error made for a reader; that of the storage or of the database can name hosts and folders.
func (s *Service) unread(source string, err error) string {
	s.cfg.Log.Warn("diagnostics: not read", "source", source, "error", err)
	var known *i18n.Error
	switch {
	case errors.As(err, &known):
		return known.Error()
	case errors.Is(err, ErrInput):
		return err.Error()
	}
	return "the check failed (details in the server log)"
}

func passed(code, text string, facts Facts) Check {
	return Check{Code: code, State: CheckOK, Text: text, Facts: facts}
}

func failed(code, text string, facts Facts, id, label, path string) Check {
	return Check{Code: code, State: CheckFailed, Text: text, Facts: facts, Action: &Action{id, label, path}}
}

// sampleStep is the step at which a week is looked at: a window of the admin forms lasts at
// least that long in practice, and its bounds are looked at as well.
const sampleStep = 3 * 3600

// eventDungeons says which missions of e are open between from and to, by dungeon.
func (s *Service) eventDungeons(e *overlay.RotationEvent, page string, from, to int64) ([]EventDungeon, Check, error) {
	cat := s.cfg.Catalog()
	// The dungeons that pay the token of the event of the week are open whatever their windows
	// (extension X35): told from this rotation, not from the one in service.
	var ids []int32
	for _, p := range e.Payouts {
		if m, ok := cat.Mission(int32(p.Mission)); ok && m.Dungeon != 0 && !slices.Contains(ids, m.Dungeon) {
			ids = append(ids, m.Dungeon)
		}
	}
	cfg := s.cfg
	cfg.Featured = func(int64) ([]int32, int64) { return ids, to }
	then := &Service{cfg: cfg}

	list := []EventDungeon{}
	open, unknown := 0, 0
	var closed []Ref
	for _, p := range e.Payouts {
		a, err := then.asker(Subject{Kind: SubjectMission, ID: int32(p.Mission)})
		if errors.Is(err, ErrNotFound) {
			unknown++
			closed = append(closed, Ref{itoa(p.Mission), ""})
			continue
		}
		if err != nil {
			return nil, Check{}, err
		}
		some, all, why := a.over(from, to)
		i := slices.IndexFunc(list, func(d EventDungeon) bool { return d.ID == a.dungeon })
		if i < 0 {
			d := EventDungeon{ID: a.dungeon, Name: a.sub.Name, Always: true, Why: why}
			if x, ok := cat.Dungeon(a.dungeon); ok {
				d.Name = x.Name
			}
			list, i = append(list, d), len(list)
		}
		d := &list[i]
		if d.Missions++; some {
			open++
			d.Open++
		} else {
			closed = append(closed, Ref{itoa(a.sub.ID), a.sub.Name})
		}
		if !all && d.Always {
			d.Always, d.Why = false, why
		}
	}
	total := len(e.Payouts)
	facts := Facts{Count: int64(open), Total: int64(total), Items: closed}
	switch {
	case total == 0:
		facts.Reason = "no_mission"
		return list, failed(PointBattles, "No mission pays the token of the event.", facts, "edit_event", "Choose the missions", page), nil
	case unknown > 0:
		facts.Reason = "unknown"
		return list, failed(PointBattles, count(int64(unknown), "mission")+" of the event unknown to the game.", facts, "edit_event", "Choose the missions", page), nil
	case open == 0:
		facts.Reason = "closed"
		return list, failed(PointBattles, "None of the "+count(int64(total), "mission")+" of the event is open that week.", facts,
			"open_missions", "Open them", "/missions/open?what=dungeon-"+itoa(list[0].ID)), nil
	case open < total:
		facts.Reason = "some_closed"
		first := closed[0]
		return list, failed(PointBattles, itoa(open)+" of the "+itoa(total)+" missions of the event are open that week. Closed: "+quoted(first.Name, first.ID)+".", facts,
			"open_missions", "Open the others", "/missions/open?what=mission-"+first.ID), nil
	}
	return list, passed(PointBattles, "The "+count(int64(total), "mission")+" of the event can be played that week.", facts), nil
}

// over says whether the subject is open at some time of [from, to), and all along; why is what
// decides when it is closed, otherwise what keeps it open.
func (a *asker) over(from, to int64) (some, all bool, why Level) {
	all = true
	closed := false
	for _, t := range a.weekInstants(from, to) {
		ok, l := decide(a.levels(t))
		some, all = some || ok, all && ok
		if !ok && !closed {
			closed, why = true, l
		} else if ok && !closed {
			why = l
		}
	}
	return some, all, why
}

// weekInstants returns the instants at which [from, to) is looked at: a step, and the bounds of
// the windows that name the subject.
func (a *asker) weekInstants(from, to int64) []int64 {
	out := []int64{from}
	for t := from + sampleStep; t < to; t += sampleStep {
		out = append(out, t)
	}
	for _, on := range a.named {
		for _, r := range a.rulesOn(on, false) {
			for _, iv := range catalog.WindowIntervals(r, from, to, 0) {
				if iv.From > from && iv.From < to {
					out = append(out, iv.From)
				}
			}
		}
	}
	return out
}

func (s *Service) tokenPoint(e *overlay.RotationEvent, page string) Check {
	cat, rel := s.cfg.Catalog(), TokenPicture(itoa(e.Token))
	facts := Facts{ID: itoa(e.Token), Name: cat.TokenName(e.Token), Paths: []string{rel}}
	switch {
	case !cat.KnownToken(e.Token):
		facts.Reason = "unknown"
		return failed(PointToken, "The game has no token "+itoa(e.Token)+".", facts, "edit_event", "Choose the token", page)
	case s.cfg.HasFile == nil:
		return Check{Code: PointToken, State: CheckUnknown, Text: "The game files cannot be read here: whether the token has a picture is unknown.", Facts: facts}
	case !s.cfg.HasFile(rel):
		facts.Reason = "no_picture"
		return failed(PointToken, "The picture of the token, "+rel+", is missing from the game files.", facts, "open_missing_files", "See the missing files", "/operations/missing-files")
	}
	return passed(PointToken, "The token "+quoted(facts.Name, facts.ID)+" exists, with its picture.", facts)
}

// eventBazaar counts what the players can buy with the token of e: the offers of the event and
// those of the Bazaar.
func (s *Service) eventBazaar(e *overlay.RotationEvent) (int, Check) {
	n, bad := 0, []Ref{}
	look := func(o overlay.EventOffer) {
		if n++; o.Price < 1 || !s.cfg.Catalog().OfferTarget(o.RewardType, o.TargetID).Known {
			bad = append(bad, Ref{o.ID, o.Name})
		}
	}
	for _, o := range e.Offers {
		look(o)
	}
	path := "/events/bazaar?token=" + itoa(e.Token)
	b, err := s.overlay().Bazaar()
	if err != nil {
		return n, Check{Code: PointBazaar, State: CheckUnknown, Text: "The Bazaar cannot be read: " + s.unread("bazaar", err) + "."}
	}
	for _, o := range b.Offers {
		if o.TokenID == e.Token && o.State != overlay.OfferRemoved {
			look(o.EventOffer)
		}
	}
	facts := Facts{Count: int64(n), Items: bad}
	switch {
	case n == 0:
		facts.Reason = "none"
		return n, failed(PointBazaar, "The token buys nothing at the Bazaar.", facts, "edit_bazaar", "Add an offer", path)
	case len(bad) > 0:
		facts.Reason = "broken"
		return n, failed(PointBazaar, count(int64(len(bad)), "offer")+" of the Bazaar cannot be paid out: "+quoted(bad[0].Name, bad[0].ID)+".", facts, "edit_bazaar", "Fix the offers", path)
	}
	return n, passed(PointBazaar, count(int64(n), "offer")+" to buy with the token.", facts)
}

// giftDates returns the departures of the scheduled campaigns within [from, to), in order.
func (s *Service) giftDates(ctx context.Context, now, from, to int64) ([]WeekItem, error) {
	list, err := s.cfg.Core.OpenCampaigns(ctx)
	if err != nil {
		return nil, err
	}
	var out []WeekItem
	for _, c := range list {
		if c.State != admincore.CampaignScheduled {
			continue
		}
		name := c.Title
		if name == "" {
			name = "#" + itoa(c.ID)
		}
		for at := c.ScheduledAt; at > 0 && at < to; at = admincore.NextOccurrence(at, c.Repeat, now) {
			if at >= from {
				out = append(out, WeekItem{Kind: ItemGift, ID: itoa(c.ID), Name: name, From: Time(at)})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b WeekItem) int { return cmp.Compare(a.From, b.From) })
	return out, nil
}

// newsBetween returns the announcements visible at some time of [from, to).
func (s *Service) newsBetween(from, to int64) ([]Ref, error) {
	out := []Ref{}
	f, _, err := s.overlay().News()
	if err != nil {
		return out, err
	}
	bound := func(text string, none int64) int64 {
		if t, err := time.Parse("2006-01-02 15:04:05", text); err == nil {
			return t.Unix()
		}
		return none
	}
	for _, p := range f.Posts {
		if bound(p.Start, math.MinInt64) < to && bound(p.End, math.MaxInt64) > from {
			out = append(out, Ref{itoa(p.ID), p.Title})
		}
	}
	return out, nil
}

// ---- Exchange of two weeks --------------------------------------------------------------

// SwapWeek is a week whose event the exchange changes.
type SwapWeek struct {
	Week   int64  `json:"week"`
	Start  Time   `json:"start"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// EventSwap is the exchange of the events of two weeks.
type EventSwap struct {
	A SwapWeek `json:"a"`
	B SwapWeek `json:"b"`
	// Every: the exchange comes back every that many weeks (the length of the rotation).
	Every int `json:"every_weeks"`
	// Weeks: the weeks that change over the next half year.
	Weeks []SwapWeek `json:"weeks"`
	// ThisWeek: the event the players have now changes as well.
	ThisWeek bool   `json:"changes_this_week"`
	Text     string `json:"text"`
	// Rotation is the rotation to write, on the digest SHA.
	Rotation overlay.EventRotationFile `json:"-"`
	SHA      string                    `json:"-"`
}

const swapHorizon = 26

// EventSwap prepares the exchange of the events of weeks a and b: the two events trade their
// places in the rotation, so every turn of it changes. Nothing is written. ErrInput for a past
// week, a week without event or twice the same event.
func (s *Service) EventSwap(a, b int64, at time.Time) (EventSwap, error) {
	if a > b {
		a, b = b, a
	}
	var out EventSwap
	st, err := s.rotation()
	if err != nil {
		return out, err
	}
	now := gme.GameWeekAt(at.Unix())
	if a < now {
		return out, fmt.Errorf("a past week cannot change: %w", ErrInput)
	}
	r := st.Rotation
	r.Pool = slices.Clone(r.Pool)
	ea, eb := eventOf(&r, a), eventOf(&r, b)
	if ea == nil || eb == nil {
		return out, fmt.Errorf("one of the two weeks has no event: %w", ErrInput)
	}
	if ea == eb {
		return out, fmt.Errorf("both weeks have the same event: %w", ErrInput)
	}
	nameA, nameB := ea.Name, eb.Name
	*ea, *eb = *eb, *ea
	out.Rotation, out.SHA, out.Every = r, st.SHA, len(r.Pool)
	before, _ := overlay.EventWeeks(st.Rotation, now, swapHorizon)
	after, _ := overlay.EventWeeks(r, now, swapHorizon)
	for i := range min(len(before), len(after)) {
		if before[i].Token != after[i].Token {
			out.Weeks = append(out.Weeks, SwapWeek{Week: before[i].Week, Start: Time(before[i].Start), Before: before[i].Name, After: after[i].Name})
		}
	}
	out.A = SwapWeek{a, Time(gme.GameWeekStart(a)), nameA, nameB}
	out.B = SwapWeek{b, Time(gme.GameWeekStart(b)), nameB, nameA}
	out.ThisWeek = len(out.Weeks) > 0 && out.Weeks[0].Week == now
	out.Text = fmt.Sprintf("%q moves to the week of %s; %q takes the week of %s. The rotation turns every %s: the exchange comes back at each turn.",
		nameA, stamp(int64(out.B.Start)), nameB, stamp(int64(out.A.Start)), count(int64(out.Every), "week"))
	return out, nil
}

// ---- Weeks to come ----------------------------------------------------------------------

// Kinds of a WeekItem.
const (
	ItemOpening   = "opening"   // a window of rules.json opens or closes something
	ItemGift      = "gift"      // a gift campaign goes out
	ItemTheme     = "theme"     // a seasonal theme has its dates
	ItemScheduled = "scheduled" // a scheduled change is written
)

// WeekItem is something planned in a week.
type WeekItem struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// From, Until: 0: before the week, or no end. More: how many other targets the window has.
	From  Time `json:"from,omitempty"`
	Until Time `json:"until,omitempty"`
	More  int  `json:"more,omitempty"`
	// Subject: what an opening bears on.
	Subject *Subject `json:"subject,omitempty"`
}

// WeekPlan is what the players will have during a game week.
type WeekPlan struct {
	Week    int64      `json:"week"`
	Start   Time       `json:"start"`
	End     Time       `json:"end"`
	Current bool       `json:"current,omitempty"`
	Gates   []Ref      `json:"gates"`
	Event   *Ref       `json:"event"` // ID: the token
	Items   []WeekItem `json:"items"`
}

// WeeksCheck is the plan of the coming weeks and what is wrong with it.
type WeeksCheck struct {
	Weeks     []WeekPlan  `json:"weeks"`
	Findings  []Finding   `json:"findings"`
	Unchecked []Unchecked `json:"unchecked,omitempty"`
	// Errors are those of Unchecked, by check, for a page that explains a missing game file.
	Errors map[string]error `json:"-"`
}

// MaxWeeks is the longest plan.
const MaxWeeks = 26

// WeeksCheck returns the plan of n game weeks from the one that holds from, and its holes and
// overlaps; now is the present, on which the severities depend.
func (s *Service) WeeksCheck(ctx context.Context, from time.Time, n int, now time.Time) (WeeksCheck, error) {
	if n < 1 || n > MaxWeeks {
		return WeeksCheck{}, fmt.Errorf("from 1 to %d weeks: %w", MaxWeeks, ErrInput)
	}
	first, present := gme.GameWeekAt(from.Unix()), gme.GameWeekAt(now.Unix())
	out := WeeksCheck{Weeks: make([]WeekPlan, n), Findings: []Finding{}, Errors: map[string]error{}}
	for i := range out.Weeks {
		w := first + int64(i)
		out.Weeks[i] = WeekPlan{Week: w, Start: Time(gme.GameWeekStart(w)), End: Time(gme.GameWeekStart(w + 1)), Current: w == present, Gates: []Ref{}, Items: []WeekItem{}}
	}
	run := func(name string, err error) {
		if err != nil {
			out.Unchecked = append(out.Unchecked, Unchecked{Check: name, Reason: s.unread(name, err)})
			out.Errors[name] = err
		}
	}
	run("gates", s.weekGates(&out, present, now))
	run("events", s.weekEvents(&out, present, now))
	run("openings", s.weekOpenings(&out))
	run("gifts", s.weekGifts(ctx, &out, now.Unix()))
	run("themes", s.weekThemes(ctx, &out, present))
	run("scheduled", s.weekScheduled(ctx, &out))
	for i := range out.Weeks {
		slices.SortStableFunc(out.Weeks[i].Items, func(a, b WeekItem) int { return cmp.Compare(a.From, b.From) })
	}
	sortFindings(out.Findings)
	return out, nil
}

// pressing is the severity of a trouble of a week: soon for this week and the next.
func pressing(week, present int64) Severity {
	if week <= present+1 {
		return Soon
	}
	return Info
}

// gapRuns calls fn for each run of consecutive weeks for which empty is true.
func gapRuns(weeks []WeekPlan, empty func(WeekPlan) bool, fn func(first WeekPlan, last WeekPlan, n int)) {
	for i := 0; i < len(weeks); i++ {
		if !empty(weeks[i]) {
			continue
		}
		j := i
		for j+1 < len(weeks) && empty(weeks[j+1]) {
			j++
		}
		fn(weeks[i], weeks[j], j-i+1)
		i = j
	}
}

func (s *Service) weekGates(out *WeeksCheck, present int64, now time.Time) error {
	set, err := s.gates()
	if err != nil {
		return err
	}
	cat := s.cfg.Catalog()
	weeks, _ := set.weeks(out.Weeks[0].Week, len(out.Weeks))
	closed := map[uint32]bool{}
	for i := range out.Weeks {
		w := &out.Weeks[i]
		if i >= len(weeks) {
			break
		}
		for _, id := range weeks[i] {
			name := cat.GateTitle(int32(id))
			if name == "" {
				name = set.byID[id].name
			}
			w.Gates = append(w.Gates, Ref{itoa(id), name})
			if closed[id] || w.Week < present {
				continue
			}
			// Of the current week, what is left of it.
			if rule, some := s.gateWindow(int32(id), max(int64(w.Start), now.Unix()), int64(w.End)); rule != "" {
				closed[id] = true
				text := "Gate " + quoted(name, itoa(id)) + " is featured the week of " + stamp(int64(w.Start)) + " but the window " + rule + " of rules.json closes it"
				reason := "partly"
				if some {
					text += " part of the week."
				} else {
					reason, text = "all_week", text+" all week."
				}
				out.Findings = append(out.Findings, Finding{Code: "weeks.gate_closed", Severity: pressing(w.Week, present), Module: "gates",
					Facts: Facts{ID: itoa(id), Name: name, Reason: reason, At: w.Start, Until: w.End, Message: rule}, Text: text,
					Action: &Action{"open_gate", "Open the gate", "/missions/open?what=gate-" + itoa(id)}})
			}
		}
	}
	gapRuns(out.Weeks, func(w WeekPlan) bool { return len(w.Gates) == 0 && w.Week >= present }, func(a, b WeekPlan, n int) {
		out.Findings = append(out.Findings, Finding{Code: "weeks.no_gate", Severity: pressing(a.Week, present), Module: "gates",
			Facts:  Facts{Count: int64(n), At: a.Start, Until: b.End},
			Text:   "No gate is featured for " + count(int64(n), "week") + " from " + stamp(int64(a.Start)) + ".",
			Action: &Action{"edit_rotation", "Fill the rotation", "/rotation"}})
	})
	return nil
}

// gateWindow returns the window of rules.json that closes gate id during [from, to), and whether
// it is open some of the time; "": none closes it.
func (s *Service) gateWindow(id int32, from, to int64) (rule string, some bool) {
	a := &asker{s: s, cat: s.cfg.Catalog(), sub: Subject{Kind: SubjectGate, ID: id}}
	if r := s.cfg.Rules(); r != nil {
		a.rules = r.Schedules
	}
	a.named = []*Subject{&a.sub}
	windows, turns := a.rulesOn(&a.sub, false), a.rulesOn(&a.sub, true)
	if len(windows)+len(turns) == 0 {
		return "", true
	}
	for _, t := range a.weekInstants(from, to) {
		open := true
		if len(windows) > 0 {
			if l := a.ruleLevel(&a.sub, false, windows, t); !l.Open {
				open, rule = false, l.Rules[0]
			}
		}
		if len(turns) > 0 {
			if l := a.ruleLevel(&a.sub, true, turns, t); !l.Open {
				open, rule = false, l.Rules[0]
			}
		}
		some = some || open
	}
	return rule, some
}

func (s *Service) weekEvents(out *WeeksCheck, present int64, now time.Time) error {
	cat := s.cfg.Catalog()
	var rotation *overlay.EventRotationFile
	if s.overlay() != nil {
		st, err := s.rotation()
		if err != nil {
			return err
		}
		rotation = &st.Rotation
	}
	told := map[string]bool{}
	for i := range out.Weeks {
		w := &out.Weeks[i]
		if rotation == nil {
			if e := cat.Week(time.Unix(int64(w.Start)+3600, 0)).Event; e != nil {
				w.Event = &Ref{itoa(e.Token), e.Name}
			}
			continue
		}
		e := eventOf(rotation, w.Week)
		if e == nil {
			continue
		}
		w.Event = &Ref{itoa(e.Token), e.Name}
		if w.Week < present || told[w.Event.ID] {
			continue
		}
		_, c, err := s.eventDungeons(e, eventPage(rotation, e), max(int64(w.Start), min(now.Unix(), int64(w.End)-1)), int64(w.End))
		if err != nil {
			return err
		}
		if c.State == CheckFailed && c.Facts.Count == 0 {
			told[w.Event.ID] = true
			facts := c.Facts
			facts.ID, facts.Name, facts.At, facts.Until = w.Event.ID, e.Name, w.Start, w.End
			out.Findings = append(out.Findings, Finding{Code: "weeks.event_closed", Severity: pressing(w.Week, present), Module: "events", Facts: facts,
				Text:   fmt.Sprintf("The event %q of the week of %s cannot be played: %s", e.Name, stamp(int64(w.Start)), c.Text),
				Action: &Action{"see_event", "See the event", "/events?week=" + w.Start.Time().Format(time.DateOnly)}})
		}
	}
	gapRuns(out.Weeks, func(w WeekPlan) bool { return w.Event == nil && w.Week >= present }, func(a, b WeekPlan, n int) {
		out.Findings = append(out.Findings, Finding{Code: "weeks.no_event", Severity: pressing(a.Week, present), Module: "events",
			Facts:  Facts{Count: int64(n), At: a.Start, Until: b.End},
			Text:   "No event for " + count(int64(n), "week") + " from " + stamp(int64(a.Start)) + ".",
			Action: &Action{"edit_events", "Plan an event", "/events"}})
	})
	return nil
}

// weekOpenings puts in each week what the windows of rules.json open or close during it. Several
// windows on one target add up; a target open, or closed, all week is left out.
func (s *Service) weekOpenings(out *WeeksCheck) error {
	rules := s.cfg.Rules()
	if rules == nil {
		return nil
	}
	cat := s.cfg.Catalog()
	type target struct {
		sub  Subject
		more int
		a    *asker
	}
	var targets []target
	for i := range rules.Schedules {
		r := &rules.Schedules[i]
		if r.Rotation != nil {
			continue
		}
		var subs []Subject
		for kind, ids := range map[string][]int32{SubjectMission: r.Targets.Missions, SubjectDungeon: r.Targets.Dungeons, SubjectArea: r.Targets.Areas, SubjectGate: r.Targets.Gates} {
			for _, id := range ids {
				subs = append(subs, Subject{Kind: kind, ID: id})
			}
		}
		slices.SortFunc(subs, func(a, b Subject) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) })
		more := 0
		if len(subs) > 3 { // one line for a long list
			more, subs = len(subs)-1, subs[:1]
		}
		for _, sub := range subs {
			if slices.ContainsFunc(targets, func(t target) bool { return t.sub.Kind == sub.Kind && t.sub.ID == sub.ID }) {
				continue
			}
			switch sub.Kind {
			case SubjectMission:
				if m, ok := cat.Mission(sub.ID); ok {
					sub.Name = m.Name
				}
			case SubjectDungeon:
				if d, ok := cat.Dungeon(sub.ID); ok {
					sub.Name = d.Name
				}
			case SubjectArea:
				if a, ok := cat.Area(sub.ID); ok {
					sub.Name = a.Name
				}
			default:
				sub.Name = cat.GateTitle(sub.ID)
			}
			targets = append(targets, target{sub, more, &asker{s: s, cat: cat, sub: sub, rules: rules.Schedules}})
		}
	}
	for i := range out.Weeks {
		w := &out.Weeks[i]
		from, to := int64(w.Start), int64(w.End)
		for _, t := range targets {
			var spans []catalog.Interval
			for _, r := range t.a.rulesOn(&t.sub, false) {
				spans = append(spans, catalog.WindowIntervals(r, from, to, 0)...)
			}
			spans = mergeIntervals(spans)
			if len(spans) == 0 || spans[0].From <= from && spans[0].To >= to {
				continue
			}
			sub := t.sub
			it := WeekItem{Kind: ItemOpening, ID: sub.Kind + "-" + itoa(sub.ID), Name: sub.Name, More: t.more, Subject: &sub}
			if it.Name == "" {
				it.Name = "#" + itoa(sub.ID)
			}
			if spans[0].From > from {
				it.From = Time(spans[0].From)
			}
			if last := spans[len(spans)-1].To; last < to {
				it.Until = Time(last)
			}
			w.Items = append(w.Items, it)
		}
	}
	return nil
}

// mergeIntervals joins the intervals that touch, in order.
func mergeIntervals(list []catalog.Interval) []catalog.Interval {
	slices.SortFunc(list, func(a, b catalog.Interval) int { return cmp.Compare(a.From, b.From) })
	var out []catalog.Interval
	for _, iv := range list {
		if n := len(out); n > 0 && iv.From <= out[n-1].To {
			out[n-1].To = max(out[n-1].To, iv.To)
			continue
		}
		out = append(out, iv)
	}
	return out
}

func (w *WeekPlan) holds(t Time) bool { return t >= w.Start && t < w.End }

func (s *Service) weekGifts(ctx context.Context, out *WeeksCheck, now int64) error {
	last := out.Weeks[len(out.Weeks)-1]
	list, err := s.giftDates(ctx, now, int64(out.Weeks[0].Start), int64(last.End))
	if err != nil {
		return err
	}
	byDay := map[string][]WeekItem{}
	var days []string
	for _, g := range list {
		for i := range out.Weeks {
			if out.Weeks[i].holds(g.From) {
				out.Weeks[i].Items = append(out.Weeks[i].Items, g)
			}
		}
		if int64(g.From) < now {
			continue
		}
		d := g.From.Time().Format(time.DateOnly)
		if byDay[d] == nil {
			days = append(days, d)
		}
		byDay[d] = append(byDay[d], g)
	}
	for _, d := range days {
		if g := byDay[d]; len(g) > 1 {
			var refs []Ref
			var names []string
			for _, x := range g {
				refs, names = append(refs, Ref{x.ID, x.Name}), append(names, fmt.Sprintf("%q", x.Name))
			}
			out.Findings = append(out.Findings, Finding{Code: "weeks.gifts_same_day", Severity: Info, Module: "gifts",
				Facts:  Facts{Count: int64(len(g)), At: g[0].From, Items: refs},
				Text:   itoa(len(g)) + " gift campaigns go out on " + g[0].From.Time().Format("Mon 2 Jan 2006") + ": " + listed(names) + ".",
				Action: &Action{"see_campaign", "Move one", "/gifts/campaigns/" + g[1].ID}})
		}
	}
	return nil
}

func (s *Service) weekThemes(ctx context.Context, out *WeeksCheck, present int64) error {
	svc := s.cfg.Themes()
	if svc == nil {
		return nil
	}
	last := out.Weeks[len(out.Weeks)-1]
	list, err := svc.Calendar(ctx, out.Weeks[0].Start.Time(), last.End.Time())
	if err != nil {
		return err
	}
	type span struct {
		id, priority int64
		name         string
		from, to     int64
	}
	var spans []span
	for _, e := range list {
		if !e.Theme.Enabled {
			continue
		}
		x := span{e.Theme.ID, int64(e.Theme.Priority), e.Theme.Name, e.Interval.Start.Unix(), e.Interval.End.Unix()}
		spans = append(spans, x)
		for i := range out.Weeks {
			w := &out.Weeks[i]
			if x.from >= int64(w.End) || x.to <= int64(w.Start) {
				continue
			}
			it := WeekItem{Kind: ItemTheme, ID: itoa(x.id), Name: x.name}
			if w.holds(Time(x.from)) {
				it.From = Time(x.from)
			}
			if x.to < int64(w.End) {
				it.Until = Time(x.to)
			}
			w.Items = append(w.Items, it)
		}
	}
	told := map[[2]int64]bool{}
	for i, a := range spans {
		for _, b := range spans[i+1:] {
			from, to := max(a.from, b.from), min(a.to, b.to)
			key := [2]int64{min(a.id, b.id), max(a.id, b.id)}
			week := max(gme.GameWeekAt(from), present)
			if a.id == b.id || from >= to || told[key] || gme.GameWeekAt(to-1) < present {
				continue
			}
			told[key] = true
			facts := Facts{At: Time(from), Until: Time(to), Items: []Ref{{itoa(a.id), a.name}, {itoa(b.id), b.name}}}
			text := fmt.Sprintf("Two themes have the same dates from %s: %q and %q. ", stamp(from), a.name, b.name)
			path := "/themes/" + itoa(b.id)
			switch {
			case a.priority > b.priority:
				facts.Name = a.name
			case b.priority > a.priority:
				facts.Name, path = b.name, "/themes/"+itoa(a.id)
			}
			if facts.Name != "" {
				text += fmt.Sprintf("The game shows %q, whose priority is higher.", facts.Name)
			} else {
				facts.Reason, text = "same_priority", text+"They have the same priority: the game shows the one that started last."
			}
			out.Findings = append(out.Findings, Finding{Code: "weeks.themes_overlap", Severity: pressing(week, present), Module: "themes", Facts: facts, Text: text,
				Action: &Action{"edit_theme", "Change the dates", path}})
		}
	}
	return nil
}

func (s *Service) weekScheduled(ctx context.Context, out *WeeksCheck) error {
	o := s.overlay()
	if o == nil {
		return nil
	}
	last := out.Weeks[len(out.Weeks)-1]
	list, err := o.ScheduledUpcoming(ctx, time.Unix(int64(last.End)-1, 0))
	if err != nil {
		return err
	}
	for _, c := range list {
		for i := range out.Weeks {
			if w := &out.Weeks[i]; c.State == overlay.SchedulePending && w.holds(Time(c.At)) {
				w.Items = append(w.Items, WeekItem{Kind: ItemScheduled, ID: itoa(c.ID), Name: c.Title(), From: Time(c.At)})
			}
		}
	}
	return nil
}

// ---- Login calendar ---------------------------------------------------------------------

// LoginTotal is what a player receives of one thing over the whole calendar.
type LoginTotal struct {
	Kind  string `json:"kind"`
	ID    int32  `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Count int64  `json:"count"`
}

// LoginDayPlayers is how many players received this day last.
type LoginDayPlayers struct {
	Day     int32 `json:"day"`
	Players int64 `json:"players"`
}

// LoginReview is what a login calendar gives, and where the players are in it.
type LoginReview struct {
	Last   int32  `json:"last_day"`
	Repeat string `json:"repeat"`
	// Totals: a player who logs in every day, over the whole calendar once.
	Totals []LoginTotal `json:"totals"`
	// Empty: the days without reward.
	Empty      []int32           `json:"empty_days,omitempty"`
	ByDay      []LoginDayPlayers `json:"players_by_day"`
	NotStarted int64             `json:"not_started"`
	// Finished: the players at the last day or past it. Stuck: the calendar stops there, so they
	// receive nothing any more.
	Finished int64 `json:"finished"`
	Stuck    bool  `json:"stuck"`
}

// LoginReview reviews the login calendar as it is written, or the one given (days not nil).
func (s *Service) LoginReview(ctx context.Context, days []overlay.LoginDay, repeat string) (LoginReview, error) {
	if days == nil {
		o := s.overlay()
		if o == nil {
			return LoginReview{}, fmt.Errorf("the overlay is disabled, the login calendar cannot be read: %w", ErrInput)
		}
		st, err := o.LoginCalendar()
		if err != nil {
			return LoginReview{}, err
		}
		days, repeat = st.Days, st.Repeat
	}
	if repeat == "" {
		repeat = events.RepeatStop
	}
	out := LoginReview{Repeat: repeat, Totals: []LoginTotal{}, ByDay: []LoginDayPlayers{}}
	cat := s.cfg.Catalog()
	for _, d := range days {
		out.Last = max(out.Last, d.Day)
		if len(d.Rewards) == 0 {
			out.Empty = append(out.Empty, d.Day)
		}
		for _, p := range d.Rewards {
			i := slices.IndexFunc(out.Totals, func(t LoginTotal) bool { return t.Kind == p.Kind && t.ID == p.ID })
			if i < 0 {
				t := LoginTotal{Kind: p.Kind, ID: p.ID, Name: strings.TrimSpace(cat.LoginPrizeTarget(p.Kind, p.ID).Name.String())}
				out.Totals, i = append(out.Totals, t), len(out.Totals)
			}
			out.Totals[i].Count += int64(p.Count)
		}
	}
	byDay, none, err := s.cfg.Core.LoginCalendarDays(ctx)
	if err != nil {
		return out, err
	}
	out.NotStarted = none
	for day, n := range byDay {
		if out.Last > 0 && day >= out.Last {
			out.Finished += n
		}
		out.ByDay = append(out.ByDay, LoginDayPlayers{day, n})
	}
	slices.SortFunc(out.ByDay, func(a, b LoginDayPlayers) int { return cmp.Compare(a.Day, b.Day) })
	out.Stuck = repeat == events.RepeatStop && out.Finished > 0
	return out, nil
}
