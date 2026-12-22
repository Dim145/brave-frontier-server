package diag

// Why a mission, a dungeon, an area or a summon gate is open or closed at an instant, what
// changes next, and what a new window would run into.
//
// The levels are those of the game (forge.RulesSnapshot): the windows that name the same thing
// add up (one open is enough), the levels combine (all must be open). TestOpeningLikeTheGame
// compares the result with forge.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
)

// Kinds of a Subject.
const (
	SubjectMission = "mission"
	SubjectDungeon = "dungeon"
	SubjectArea    = "area"
	SubjectGate    = "gate"
)

// Subject is what the question is about.
type Subject struct {
	Kind string `json:"kind"`
	ID   int32  `json:"id"`
	Name string `json:"name,omitempty"`
}

// Codes of a Level.
const (
	LevelBattle   = "battle"      // the server has a battle for the mission
	LevelWindow   = "window"      // the windows of rules.json that name On
	LevelRotation = "rotation"    // the rotations of rules.json that hold On
	LevelFeatured = "featured"    // the event of the week opens the dungeon whatever its windows (X35)
	LevelDay      = "vortex_day"  // the Vortex day of the dungeon
	LevelKey      = "dungeon_key" // a dungeon key opens the dungeon
	LevelPool     = "pool"        // the gate has units
	LevelRail     = "rail"        // the gate is on a fixed tile
	LevelWeek     = "gate_week"   // the gate is featured this week
	LevelTutorial = "tutorial"    // the gate of the tutorial
	LevelDungeons = "dungeons"    // the dungeons of the area: one open is enough
	LevelDefault  = "default"     // nothing closes it
)

// Level is one thing that opens or closes the subject. All the levels must be open.
type Level struct {
	Code string `json:"code"`
	Open bool   `json:"open"`
	Text string `json:"text"`
	// On: what the level bears on, when it is not the subject (the dungeon of a mission…).
	On *Subject `json:"on,omitempty"`
	// Rules: the ids of rules.json that make the level.
	Rules []string `json:"rules,omitempty"`
	// Message: what the players read when it is closed.
	Message string `json:"message,omitempty"`
}

// Change is the next time the subject opens or closes.
type Change struct {
	At    Time   `json:"at"`
	Opens bool   `json:"opens"`
	Level string `json:"level"` // code of the level that decides then
	Text  string `json:"text"`
}

// Proposal is a window being written.
type Proposal struct {
	Open, Close int64              // Unix seconds; 0: no bound
	Weekly      []forge.WeeklySpan // minutes since Monday 00:00 UTC
	Daily       []forge.DailySpan  // minutes since midnight, server time
	// Replaces: the id of the rule being edited, left out of the comparison ("": a new one).
	Replaces string
}

// Opening is the answer.
type Opening struct {
	Subject Subject `json:"subject"`
	At      Time    `json:"at"`
	Open    bool    `json:"open"`
	// DecidedBy: the first closed level, or what keeps it open.
	DecidedBy Level   `json:"decided_by"`
	Levels    []Level `json:"levels"`
	// Conditions: what each player must also have done; the answer does not depend on them.
	Conditions []string `json:"conditions,omitempty"`
	// Next: the next change within Horizon; nil: none.
	Next    *Change `json:"next,omitempty"`
	Horizon Time    `json:"horizon"`
	// Conflicts: what the proposed window runs into (only with a Proposal).
	Conflicts []Finding `json:"conflicts,omitempty"`
}

const (
	// openingHorizon is how far the next change is looked for.
	openingHorizon = 120 * 86400
	// proposedID is the id of the proposed window; "~" is refused in rules.json.
	proposedID = "~proposed"
)

// view is what every subject reads, once for a page of them (OpeningsExplain).
type view struct {
	s        *Service
	cat      *catalog.Snapshot
	rules    *forge.RulesSnapshot
	live     catalog.MissionLive
	vortex   *catalog.VortexTable // nil: the server has none
	featured map[int64][]int32    // by instant
}

func (s *Service) view() *view {
	v := &view{s: s, cat: s.cfg.Catalog(), rules: s.cfg.Rules(), live: s.cfg.Mission(), featured: map[int64][]int32{}}
	if v.live.Vortex != nil {
		v.vortex = v.cat.VortexTable(v.live.Vortex())
	}
	return v
}

// asker holds what the levels of a subject read, once for all the instants.
type asker struct {
	s        *Service
	v        *view
	cat      *catalog.Snapshot
	sub      Subject
	dungeon  int32 // the dungeon of a mission or a dungeon
	area     int32
	named    []*Subject // what the rules can name, from the subject up
	rules    []forge.ScheduleRule
	vortex   catalog.VortexDungeon
	inVortex bool
	battle   bool
	// The dungeons of an area, when all of them can be closed at once (inside).
	dungeons []*asker
	walked   bool
}

// inside returns the dungeons of an area; nil when one of them has no hours of its own, for then
// the area is open whenever its own rules say so.
func (a *asker) inside() []*asker {
	if a.sub.Kind != SubjectArea || a.walked {
		return a.dungeons
	}
	a.walked = true
	for _, d := range a.cat.DungeonsOf(a.sub.ID) {
		k, err := a.v.asker(Subject{Kind: SubjectDungeon, ID: d.ID})
		if err != nil {
			continue
		}
		k.rules = a.rules
		own := &k.sub
		if !k.byDay() && len(k.rulesOn(own, false))+len(k.rulesOn(own, true)) == 0 {
			a.dungeons = nil
			return nil
		}
		a.dungeons = append(a.dungeons, k)
	}
	return a.dungeons
}

// dungeonsLevel is the state of an area as its dungeons make it; false: they do not bear on it.
func (a *asker) dungeonsLevel(t int64) (Level, bool) {
	list := a.inside()
	if len(list) == 0 {
		return Level{}, false
	}
	for _, k := range list {
		if open, _ := decide(k.levels(t)); open {
			return Level{Code: LevelDungeons, Open: true, Text: "At least one dungeon of the area is open at that time."}, true
		}
	}
	return Level{Code: LevelDungeons, Text: "The " + count(int64(len(list)), "dungeon") + " of the area: none is open at that time."}, true
}

// OpeningExplain says whether sub is open at instant at and why; with a proposal, also what the
// proposed window would run into. ErrNotFound for an unknown subject, ErrInput for a kind that
// does not exist.
func (s *Service) OpeningExplain(ctx context.Context, sub Subject, at time.Time, p *Proposal) (Opening, error) {
	return s.view().explain(ctx, sub, at.Unix(), p)
}

// OpeningsExplain is OpeningExplain for several subjects, in their order; what they share is
// read once.
func (s *Service) OpeningsExplain(ctx context.Context, subs []Subject, at time.Time) ([]Opening, error) {
	v, out := s.view(), make([]Opening, len(subs))
	for i, sub := range subs {
		var err error
		if out[i], err = v.explain(ctx, sub, at.Unix(), nil); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (v *view) explain(ctx context.Context, sub Subject, now int64, p *Proposal) (Opening, error) {
	out := Opening{At: Time(now), Horizon: Time(now + openingHorizon)}
	a, err := v.asker(sub)
	if err != nil {
		return out, err
	}
	out.Subject = a.sub
	out.Levels = a.levels(now)
	out.Open, out.DecidedBy = decide(out.Levels)
	out.Conditions = a.conditions()
	out.Next = a.next(now, out.Open)
	if p != nil {
		if out.Conflicts, err = a.conflicts(ctx, *p, now); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (s *Service) asker(sub Subject) (*asker, error) { return s.view().asker(sub) }

func (v *view) asker(sub Subject) (*asker, error) {
	a := &asker{s: v.s, v: v, cat: v.cat, sub: sub}
	if v.rules != nil {
		a.rules = v.rules.Schedules
	}
	missing := fmt.Errorf("%s %d: %w", sub.Kind, sub.ID, ErrNotFound)
	switch sub.Kind {
	case SubjectMission:
		m, ok := a.cat.Mission(sub.ID)
		if !ok {
			return nil, missing
		}
		a.sub.Name, a.dungeon, a.area = m.Name, m.Dungeon, m.Area
		a.battle = v.live.Archived == nil || v.live.Archived(sub.ID)
	case SubjectDungeon:
		if _, ok := a.cat.Dungeon(sub.ID); !ok {
			return nil, missing
		}
		a.dungeon = sub.ID
	case SubjectArea:
		ar, ok := a.cat.Area(sub.ID)
		if !ok {
			return nil, missing
		}
		a.sub.Name, a.area = ar.Name, sub.ID
	case SubjectGate:
		g, ok := a.cat.Gate(sub.ID)
		if !ok {
			return nil, missing
		}
		a.sub.Name = g.Title
	default:
		return nil, fmt.Errorf("subject %q: %w", sub.Kind, ErrInput)
	}
	a.named = []*Subject{&a.sub}
	if d, ok := a.cat.Dungeon(a.dungeon); ok && a.dungeon != 0 {
		if d.Area != 0 {
			a.area = d.Area
		}
		if sub.Kind == SubjectDungeon {
			a.sub.Name = d.Name
		} else {
			a.named = append(a.named, &Subject{Kind: SubjectDungeon, ID: d.ID, Name: d.Name})
		}
		if v.vortex != nil {
			a.vortex, a.inVortex = v.vortex.Dungeon(a.dungeon)
		}
	}
	if ar, ok := a.cat.Area(a.area); ok && a.area != 0 && sub.Kind != SubjectArea {
		a.named = append(a.named, &Subject{Kind: SubjectArea, ID: ar.ID, Name: ar.Name})
	}
	return a, nil
}

// rulesOn returns the rules that name on: its windows, or its rotation items.
func (a *asker) rulesOn(on *Subject, rotation bool) []*forge.ScheduleRule {
	var out []*forge.ScheduleRule
	for i := range a.rules {
		r := &a.rules[i]
		ids := map[string][]int32{SubjectMission: r.Targets.Missions, SubjectDungeon: r.Targets.Dungeons,
			SubjectArea: r.Targets.Areas, SubjectGate: r.Targets.Gates}[on.Kind]
		if (r.Rotation != nil) == rotation && slices.Contains(ids, on.ID) {
			out = append(out, r)
		}
	}
	return out
}

func (a *asker) featured(t int64) bool {
	if a.dungeon == 0 || a.sub.Kind == SubjectArea {
		return false
	}
	list, known := a.v.featured[t]
	if !known {
		list, _ = a.s.cfg.Featured(t)
		a.v.featured[t] = list
	}
	return slices.Contains(list, a.dungeon)
}

func weekday(t int64) int { return (int(gme.GameTime(t).Weekday()) + 6) % 7 }

// byDay reports whether the Vortex day opens and closes the dungeon.
func (a *asker) byDay() bool {
	return a.inVortex && !a.vortex.Always && a.vortex.Days != [7]bool{}
}

func (a *asker) byKey() bool {
	return a.inVortex && a.vortex.Keyed && !a.vortex.Always && a.vortex.Days == [7]bool{}
}

var dayNames = [7]string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

// levels returns the levels of the subject at t, in the order they are told.
func (a *asker) levels(t int64) []Level {
	var out []Level
	if a.sub.Kind == SubjectMission && !a.battle {
		out = append(out, Level{Code: LevelBattle, Text: "The server has no battle for this mission: the game does not show it."})
	}
	if a.sub.Kind == SubjectGate {
		out = append(out, a.gateLevels(t)...)
	}
	featured := a.featured(t)
	skipped := false
	for _, on := range a.named {
		for _, rotation := range []bool{false, true} {
			rules := a.rulesOn(on, rotation)
			if len(rules) == 0 {
				continue
			}
			if featured && on.Kind != SubjectMission {
				skipped = true
				continue
			}
			out = append(out, a.ruleLevel(on, rotation, rules, t))
		}
	}
	if skipped {
		out = append(out, Level{Code: LevelFeatured, Open: true, Text: "The event of the week opens the dungeon, whatever the windows of the dungeon and of its area."})
	}
	switch {
	case a.byDay():
		var days []string
		for i, open := range a.vortex.Days {
			if open {
				days = append(days, dayNames[i])
			}
		}
		out = append(out, Level{Code: LevelDay, Open: a.vortex.OpenOn(weekday(t)), Text: "The Vortex opens the dungeon on " + strings.Join(days, ", ") + ", server time."})
	case a.byKey():
		out = append(out, Level{Code: LevelKey, Open: true, Text: "A player opens the dungeon with a dungeon key, any day."})
	}
	if own, _ := decide(out); own { // the hours of the area itself come first
		if l, ok := a.dungeonsLevel(t); ok {
			out = append(out, l)
		}
	}
	return out
}

func (a *asker) ruleLevel(on *Subject, rotation bool, rules []*forge.ScheduleRule, t int64) Level {
	l := Level{Code: LevelWindow}
	if rotation {
		l.Code = LevelRotation
	}
	what := "it"
	if *on != a.sub {
		l.On = on
		what = "its " + on.Kind + " " + quoted(on.Name, itoa(on.ID))
	}
	for _, r := range rules {
		id := r.ID
		if rotation {
			id = r.Rotation.Rotation
		}
		if !slices.Contains(l.Rules, id) {
			l.Rules = append(l.Rules, id)
		}
		if forge.IsOpen(r, t) {
			l.Open = true
		} else if l.Message == "" {
			l.Message = r.Message
		}
	}
	kind, state := "window", "closes "
	if rotation {
		kind = "rotation"
	}
	if l.Open {
		state, l.Message = "opens ", ""
	}
	l.Text = "The " + kind + " " + strings.Join(l.Rules, ", ") + " of rules.json " + state + what + " at that time."
	if len(l.Rules) > 1 {
		l.Text = "The " + kind + "s " + strings.Join(l.Rules, ", ") + " of rules.json " + strings.Replace(state, "s ", " ", 1) + what + " at that time."
	}
	return l
}

func (a *asker) gateLevels(t int64) []Level {
	g, _ := a.cat.Gate(a.sub.ID)
	st := a.cat.GateState(a.sub.ID, gme.GameTime(t))
	if st.Tutorial {
		return []Level{{Code: LevelTutorial, Text: "This is the gate of the tutorial: no player sees it afterwards."}}
	}
	var out []Level
	if len(g.Pool) == 0 {
		out = append(out, Level{Code: LevelPool, Text: "The gate has no unit to give."})
	}
	switch {
	case st.Rotating && st.Featured:
		out = append(out, Level{Code: LevelWeek, Open: true, Text: "The gate is featured that week."})
	case st.Rotating:
		out = append(out, Level{Code: LevelWeek, Text: "The gate is in the weekly rotation and is not featured that week."})
	case st.Rail:
		out = append(out, Level{Code: LevelRail, Open: true, Text: "The gate has its own tile, all year round."})
	default:
		out = append(out, Level{Code: LevelRail, Text: "No tile leads to the gate and it is not in the rotation."})
	}
	return out
}

// decide returns whether all the levels are open, and the one that decides.
func decide(levels []Level) (bool, Level) {
	for _, l := range levels {
		if !l.Open {
			return false, l
		}
	}
	if len(levels) > 0 {
		return true, levels[len(levels)-1]
	}
	return true, Level{Code: LevelDefault, Open: true, Text: "No window, rotation or Vortex day bears on it: it is always open."}
}

func (a *asker) conditions() []string {
	r := a.v.rules
	var out []string
	if r != nil {
		for _, u := range r.Unlocks {
			for _, on := range a.named {
				ids := map[string][]int32{SubjectMission: u.Targets.Missions, SubjectDungeon: u.Targets.Dungeons,
					SubjectArea: u.Targets.Areas, SubjectGate: u.Targets.Gates}[on.Kind]
				if !slices.Contains(ids, on.ID) {
					continue
				}
				how := " or "
				if u.NeedsAll {
					how = " and "
				}
				out = append(out, "The unlock "+u.ID+" asks to have cleared "+strings.Join(a.missionNames(u.Needs), how)+".")
				break
			}
		}
	}
	if a.sub.Kind == SubjectMission {
		if live := a.v.live; live.Needs != nil {
			if needs := live.Needs(a.sub.ID); len(needs) > 0 {
				out = append(out, "The game offers it only after "+strings.Join(a.missionNames(needs), " and ")+".")
			}
		}
	}
	return out
}

func (a *asker) missionNames(ids []int32) []string {
	var out []string
	for _, id := range ids {
		out = append(out, quoted(a.cat.MissionName(id), itoa(id)))
	}
	return out
}

// instants returns the instants of (from, to) where a level may change, in order; extra is
// another window to walk (a proposal).
func (a *asker) instants(from, to int64, extra *forge.ScheduleRule) []int64 {
	var out []int64
	for _, on := range a.named {
		for _, rotation := range []bool{false, true} {
			for _, r := range a.rulesOn(on, rotation) {
				out = append(out, forge.Boundaries(r, from, to)...)
			}
		}
	}
	if extra != nil {
		out = append(out, forge.Boundaries(extra, from, to)...)
	}
	for _, k := range a.inside() {
		out = append(out, k.instants(from, to, nil)...)
	}
	if a.byDay() {
		for t := gme.NextGameDayStart(from); t < to; t = gme.NextGameDayStart(t) {
			out = append(out, t)
		}
	}
	for w := gme.GameWeekAt(from) + 1; gme.GameWeekStart(w) < to; w++ {
		out = append(out, gme.GameWeekStart(w)) // featured gates and events
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.DeleteFunc(out, func(t int64) bool { return t <= from || t >= to })
}

func (a *asker) next(now int64, open bool) *Change {
	for _, t := range a.instants(now, now+openingHorizon, nil) {
		then, by := decide(a.levels(t))
		if then == open {
			continue
		}
		if then { // what opens it is the level that was closed just before
			_, by = decide(a.levels(t - 1))
			return &Change{At: Time(t), Opens: true, Level: by.Code, Text: "It opens on " + stamp(t) + "."}
		}
		return &Change{At: Time(t), Level: by.Code, Text: "It closes on " + stamp(t) + ". " + by.Text}
	}
	return nil
}

// conflicts returns what the proposed window runs into.
func (a *asker) conflicts(ctx context.Context, p Proposal, now int64) ([]Finding, error) {
	out := []Finding{}
	module, path := "missions", "/missions/rules"
	if a.sub.Kind == SubjectGate {
		module = "gates"
	}
	add := func(code string, severity Severity, facts Facts, text, action, label, to string) {
		out = append(out, Finding{Code: code, Severity: severity, Module: module, Text: text, Facts: facts, Action: &Action{action, label, to}})
	}
	dates := func(code string, severity Severity, facts Facts, text string) {
		add(code, severity, facts, text, "change_dates", "Change the dates", path)
	}
	rule := &forge.ScheduleRule{ID: proposedID, Weekly: p.Weekly, Daily: p.Daily}
	if p.Open != 0 {
		rule.Open = &p.Open
	}
	if p.Close != 0 {
		rule.Close = &p.Close
	}
	switch {
	case p.Open == 0 && p.Close == 0 && len(p.Weekly) == 0 && len(p.Daily) == 0:
		return nil, fmt.Errorf("a window needs dates, days or hours: %w", ErrInput)
	case p.Close != 0 && p.Close <= p.Open:
		dates("window.empty", Urgent, Facts{At: Time(p.Open), Until: Time(p.Close)}, "The window closes before it opens.")
		return out, nil
	case p.Close != 0 && p.Close <= now:
		dates("window.over", Urgent, Facts{Until: Time(p.Close)}, "The window is already over: it closed on "+stamp(p.Close)+".")
		return out, nil
	case p.Open != 0 && p.Open < now:
		dates("window.starts_in_past", Soon, Facts{At: Time(p.Open)}, "The window starts in the past ("+stamp(p.Open)+"): it would open at once.")
	}

	from := max(now, p.Open)
	to := from + openingHorizon
	if p.Close != 0 {
		to = min(to, p.Close)
	}
	mine := catalog.WindowIntervals(rule, from, to, 0)
	for _, rotation := range []bool{false, true} {
		for _, r := range a.rulesOn(&a.sub, rotation) {
			if r.ID == p.Replaces || (rotation && r.Rotation.Rotation == p.Replaces) {
				continue
			}
			shared, ok := firstOverlap(mine, catalog.WindowIntervals(r, from, to, 0))
			facts := Facts{ID: r.ID, At: Time(shared.From), Until: Time(shared.To)}
			switch {
			case rotation:
				facts.ID = r.Rotation.Rotation
				text := "The rotation " + facts.ID + " also decides here: both must be open."
				if !ok {
					text += " They never are together."
					facts.At, facts.Until, facts.Reason = 0, 0, "never_together"
				} else {
					text += " They first are from " + stamp(shared.From) + "."
				}
				add("window.with_rotation", Soon, facts, text, "open_rules", "See the rotation", "/missions/rules")
			case ok:
				add("window.overlap", Soon, facts, "The window "+r.ID+" is open at the same time from "+stamp(shared.From)+": the two add up, and closing one does not close the other.",
					"open_rules", "See the windows", path)
			}
		}
	}

	// The same subject with the proposed window in place: does it ever open?
	with := *a
	with.dungeons, with.walked = nil, false // read again with the proposed window
	with.rules = slices.DeleteFunc(slices.Clone(a.rules), func(r forge.ScheduleRule) bool {
		return p.Replaces != "" && (r.ID == p.Replaces || (r.Rotation != nil && r.Rotation.Rotation == p.Replaces))
	})
	own := *rule
	switch a.sub.Kind {
	case SubjectMission:
		own.Targets.Missions = []int32{a.sub.ID}
	case SubjectDungeon:
		own.Targets.Dungeons = []int32{a.sub.ID}
	case SubjectArea:
		own.Targets.Areas = []int32{a.sub.ID}
	case SubjectGate:
		own.Targets.Gates = []int32{a.sub.ID}
	}
	with.rules = append(with.rules, own)
	opens, blocker := false, Level{}
	for _, t := range append([]int64{from}, with.instants(from, to, nil)...) {
		if !forge.IsOpen(rule, t) {
			continue
		}
		ok, by := decide(with.levels(t))
		if ok {
			opens = true
			break
		}
		if blocker.Code == "" {
			blocker = by
		}
	}
	if !opens {
		text := "The window never opens before " + stamp(to) + "."
		if blocker.Code != "" {
			text = "Nobody could enter during this window: something else keeps it closed. " + blocker.Text
		}
		dates("window.never_opens", Urgent, Facts{Reason: blocker.Code, Until: Time(to)}, text)
	}

	if a.sub.Kind == SubjectGate {
		if err := a.ticketConflicts(ctx, add); err != nil {
			return out, err
		}
	} else if err := a.keyConflicts(ctx, now, add); err != nil {
		return out, err
	}
	sortFindings(out)
	return out, nil
}

type addFinding func(code string, severity Severity, facts Facts, text, action, label, to string)

// keyConflicts tells the players who hold a key of a dungeon the window reaches: the rules of
// rules.json refuse a quest even to a player whose key has the dungeon open.
func (a *asker) keyConflicts(ctx context.Context, now int64, add addFinding) error {
	dungeons := []int32{a.dungeon}
	if a.sub.Kind == SubjectArea {
		dungeons = nil
		for _, d := range a.cat.DungeonsOf(a.sub.ID) {
			dungeons = append(dungeons, d.ID)
		}
	}
	for _, k := range a.s.cfg.Keys() {
		if !slices.Contains(dungeons, int32(k.DungeonID)) {
			continue
		}
		n, err := a.s.cfg.Core.DungeonKeyHolders(ctx, int64(k.ID), now)
		if err != nil {
			return err
		}
		if n > 0 {
			add("window.key_holders", Soon, Facts{ID: itoa(int32(k.ID)), Name: k.Name, Count: n},
				count(n, "player")+" with a "+k.Name+": outside the window, their key no longer opens the dungeon.",
				"warn_players", "Announce it", "/news/announce?category=event&model=event")
		}
	}
	return nil
}

func (a *asker) ticketConflicts(ctx context.Context, add addFinding) error {
	o := a.s.overlay()
	if o == nil {
		return nil
	}
	table, err := o.SummonTable("summon_ticket_v2_mst.json")
	if err != nil {
		return nil // a server without this table has no ticket
	}
	for _, r := range table.Rows {
		if r.Text(overlay.ColTicketGate) != itoa(a.sub.ID) {
			continue
		}
		id, err := strconv.ParseInt(r.Text(overlay.ColTicketID), 10, 64)
		if err != nil {
			continue
		}
		n, err := a.s.cfg.Core.SummonTicketHolders(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			name := r.Text(overlay.ColTicketName)
			add("window.ticket_holders", Soon, Facts{ID: itoa(id), Name: name, Count: n},
				count(n, "player")+" with the summon ticket "+quoted(name, itoa(id))+": outside the window, their ticket no longer opens the gate.",
				"warn_players", "Announce it", "/news/announce?category=event&model=event")
		}
	}
	return nil
}

func firstOverlap(a, b []catalog.Interval) (catalog.Interval, bool) {
	for _, x := range a {
		for _, y := range b {
			if from, to := max(x.From, y.From), min(x.To, y.To); from < to {
				return catalog.Interval{From: from, To: to}, true
			}
		}
	}
	return catalog.Interval{}, false
}

// Span is a slot of a proposed window, as rules.json writes it.
type Span struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ParseProposal reads a proposed window: open and close "2006-01-02 15:04" in server time (""
// for none), weekly slots "sat 08:00" in UTC (the clock of the weekly slots of rules.json),
// daily slots "18:00" in server time. ErrInput with what cannot be read.
func ParseProposal(open, close string, weekly, daily []Span) (Proposal, error) {
	var p Proposal
	bad := func(what string) (Proposal, error) {
		return Proposal{}, fmt.Errorf("%q cannot be read: %w", what, ErrInput)
	}
	for _, d := range []struct {
		text string
		to   *int64
	}{{open, &p.Open}, {close, &p.Close}} {
		if d.text == "" {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02 15:04", d.text, gme.LocalZone())
		if err != nil {
			return bad(d.text)
		}
		*d.to = t.Unix()
	}
	minute := func(text string) (int32, bool) {
		t, err := time.Parse("15:04", text)
		return int32(t.Hour()*60 + t.Minute()), err == nil
	}
	weekMinute := func(text string) (int32, bool) {
		day, hour, _ := strings.Cut(strings.ToLower(strings.TrimSpace(text)), " ")
		d := slices.IndexFunc(dayNames[:], func(n string) bool { return strings.ToLower(n[:3]) == day })
		m, ok := minute(hour)
		return int32(d)*1440 + m, ok && d >= 0
	}
	for _, w := range weekly {
		from, ok1 := weekMinute(w.From)
		to, ok2 := weekMinute(w.To)
		if !ok1 || !ok2 || from == to {
			return bad(w.From + " to " + w.To)
		}
		p.Weekly = append(p.Weekly, forge.WeeklySpan{From: from, To: to})
	}
	for _, w := range daily {
		from, ok1 := minute(w.From)
		to, ok2 := minute(w.To)
		if !ok1 || !ok2 || from == to {
			return bad(w.From + " to " + w.To)
		}
		p.Daily = append(p.Daily, forge.DailySpan{From: from, To: to})
	}
	return p, nil
}
