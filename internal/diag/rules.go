package diag

// The rules of server/rules.json, one by one: what each names, whether it is in force, and what
// is wrong with it (something the game does not know, hours nobody can use, two windows of which
// one undoes the other). Read from the file as written, so that a rule the server drops is told
// as well.

import (
	"context"
	"fmt"
	"slices"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// Kinds of a RuleReview.
const (
	RuleWindow    = "window"
	RuleCondition = "condition"
	RuleSquad     = "squad"
	RuleRotation  = "rotation"
)

// States of a RuleReview: the words of the admin (docs/web.md).
const (
	RuleScheduled = "scheduled"
	RuleLive      = "live"
	RuleEnding    = "ending" // ends for good within ruleEndingSoon
	RuleEnded     = "ended"
	RuleFix       = "fix"
)

const (
	ruleEndingSoon = 48 * 3600
	// ruleSubjects is how many of the things a window names are looked at.
	ruleSubjects = 40
)

// RuleReview is a rule and what is to know of it.
type RuleReview struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// State: whether the rule is in force, not whether its hours are open now (Open).
	State string    `json:"state"`
	On    []Subject `json:"on"`
	// Of a window: open now; when it closes (Until) or opens (Next) next.
	Open     bool      `json:"open,omitempty"`
	Until    Time      `json:"until,omitempty"`
	Next     Time      `json:"next,omitempty"`
	Findings []Finding `json:"findings"`
}

// RulesReview is the state of the rules.
type RulesReview struct {
	At Time `json:"at"`
	// Rejected: why the server refuses the whole file; it keeps the previous rules.
	Rejected string       `json:"rejected,omitempty"`
	Problems int          `json:"problems"` // rules to fix
	Rules    []RuleReview `json:"rules"`
}

// RulesCheck reviews the rules at instant at. ErrInput when the overlay is off.
func (s *Service) RulesCheck(_ context.Context, at time.Time) (RulesReview, error) {
	now := at.Unix()
	out := RulesReview{At: Time(now), Rules: []RuleReview{}}
	o := s.overlay()
	if o == nil {
		return out, fmt.Errorf("the overlay is disabled: %w", ErrInput)
	}
	// A file that cannot be read is not a file the server refuses.
	data, present, err := o.ReadFile(overlay.PathRules)
	if err != nil || !present {
		return out, err
	}
	file, err := overlay.ParseRulesFile(data)
	if err != nil {
		out.Rejected = err.Error()
		return out, nil
	}
	if file.Empty() {
		return out, nil
	}
	parsed := forge.ValidateRules(data)
	if parsed.Snapshot == nil {
		out.Rejected = parsed.Error
	}
	v := s.view()
	v.rules = parsed.Snapshot
	k := ruleChecker{v: v, now: now, parsed: parsed, taken: map[string]bool{}}
	for i, r := range file.Schedules {
		var rule *forge.ScheduleRule
		if parsed.Snapshot != nil {
			if j := slices.IndexFunc(parsed.Snapshot.Schedules, func(x forge.ScheduleRule) bool { return x.ID == r.ID }); j >= 0 {
				rule = &parsed.Snapshot.Schedules[j]
			}
		}
		x := k.review(RuleWindow, "schedules", r.ID, i, rule != nil, r.Missions, r.Dungeons, r.Areas, r.Gates)
		if rule != nil && x.State != RuleFix {
			k.window(&x, rule)
		}
		out.Rules = append(out.Rules, x)
	}
	for i, r := range file.Unlocks {
		known := parsed.Snapshot != nil && slices.ContainsFunc(parsed.Snapshot.Unlocks, func(x forge.UnlockRule) bool { return x.ID == r.ID })
		out.Rules = append(out.Rules, k.review(RuleCondition, "unlocks", r.ID, i, known, r.Missions, r.Dungeons, r.Areas, r.Gates, r.Needs...))
	}
	for i, r := range file.Squads {
		known := parsed.Snapshot != nil && slices.ContainsFunc(parsed.Snapshot.Squads, func(x forge.SquadRule) bool { return x.ID == r.ID })
		out.Rules = append(out.Rules, k.review(RuleSquad, "squads", r.ID, i, known, r.Missions, r.Dungeons, r.Areas, nil))
	}
	for i, r := range file.Rotations {
		var on overlay.RuleRotationItem
		for _, it := range r.Pool {
			on.Missions, on.Dungeons = append(on.Missions, it.Missions...), append(on.Dungeons, it.Dungeons...)
			on.Areas, on.Gates = append(on.Areas, it.Areas...), append(on.Gates, it.Gates...)
		}
		known := parsed.Snapshot != nil && parsed.Snapshot.RotationOf(r.ID) != nil
		out.Rules = append(out.Rules, k.review(RuleRotation, "rotations", r.ID, i, known, on.Missions, on.Dungeons, on.Areas, on.Gates))
	}
	for _, r := range out.Rules {
		if r.State == RuleFix {
			out.Problems++
		}
	}
	return out, nil
}

type ruleChecker struct {
	v      *view
	now    int64
	parsed forge.RulesParse
	taken  map[string]bool // ids of the rules the server took: the second of the same id is dropped
}

func (k *ruleChecker) name(sub Subject) (Subject, bool) {
	cat, ok := k.v.cat, false
	switch sub.Kind {
	case SubjectMission:
		var x catalog.Mission
		x, ok = cat.Mission(sub.ID)
		sub.Name = x.Name
	case SubjectDungeon:
		var x catalog.Dungeon
		x, ok = cat.Dungeon(sub.ID)
		sub.Name = x.Name
	case SubjectArea:
		var x catalog.Area
		x, ok = cat.Area(sub.ID)
		sub.Name = x.Name
	case SubjectGate:
		if _, ok = cat.Gate(sub.ID); ok {
			sub.Name = cat.GateTitle(sub.ID)
		}
	}
	return sub, ok
}

// review starts the review of a rule: its things, and whether the server takes it.
func (k *ruleChecker) review(kind, list, id string, index int, known bool, missions, dungeons, areas, gates []int32, needs ...int32) RuleReview {
	label := overlay.RuleLabel(id, list, index)
	r := RuleReview{Kind: kind, ID: label, State: RuleLive, On: []Subject{}, Findings: []Finding{}}
	var missing []Ref
	look := func(kind string, ids []int32, on bool) {
		for _, n := range ids {
			sub, ok := k.name(Subject{Kind: kind, ID: n})
			if on {
				r.On = append(r.On, sub)
			}
			if !ok {
				missing = append(missing, Ref{ID: kind + "-" + itoa(n)})
			}
		}
	}
	look(SubjectMission, missions, true)
	look(SubjectDungeon, dungeons, true)
	look(SubjectArea, areas, true)
	look(SubjectGate, gates, true)
	look(SubjectMission, needs, false)
	if k.parsed.Snapshot == nil {
		r.State = RuleFix // the file as a whole is refused: Rejected says why
		return r
	}
	if known && !k.taken[id] {
		k.taken[id] = true
		return r
	}
	why := "The server dropped this rule."
	if i := slices.IndexFunc(k.parsed.RuleErrors, func(e forge.RuleError) bool { return e.Rule == label }); i >= 0 {
		why = k.parsed.RuleErrors[i].Message
	}
	facts := Facts{ID: label, Reason: kind, Message: why, Items: missing, Count: int64(len(missing))}
	if len(missing) > 0 {
		k.add(&r, "rules.target_missing", Urgent, facts, "The server ignores the rule "+label+": it names something the game does not have ("+missing[0].ID+"). "+why)
	} else {
		k.add(&r, "rules.dropped", Urgent, facts, "The server ignores the rule "+label+": "+why)
	}
	return r
}

// add records a finding; the rule is then to fix, unless it is only good to know.
func (k *ruleChecker) add(r *RuleReview, code string, severity Severity, facts Facts, text string) {
	r.Findings = append(r.Findings, Finding{Code: code, Severity: severity, Module: "missions", Text: text, Facts: facts,
		Action: &Action{"fix_rule", "Fix the rule", "/missions/rules?tab=problem"}})
	if severity != Info {
		r.State = RuleFix
	}
}

// window dates a window and looks for what makes it useless.
func (k *ruleChecker) window(r *RuleReview, rule *forge.ScheduleRule) {
	st := catalog.WindowAt(rule, k.now)
	r.Open, r.Until, r.Next = st.Open, Time(st.Until), Time(st.Next)
	subs := r.On[:min(len(r.On), ruleSubjects)]
	if rule.Close != nil && *rule.Close <= k.now {
		r.State = RuleEnded
		for _, sub := range subs {
			a, err := k.v.asker(sub)
			if err != nil {
				continue
			}
			if open, by := decide(a.levels(k.now)); !open && by.Code == LevelWindow && by.On == nil && a.next(k.now, false) == nil {
				k.add(r, "rules.closed_for_good", Info, Facts{ID: r.ID, Name: sub.Name, Since: Time(*rule.Close)},
					"The hours of the rule "+r.ID+" ended on "+stamp(*rule.Close)+" and nothing opens "+quoted(sub.Name, itoa(sub.ID))+" again: it stays closed until the rule is changed or removed.")
				break
			}
		}
		return
	}
	switch {
	case rule.Open != nil && *rule.Open > k.now:
		r.State = RuleScheduled
	case rule.Close != nil && *rule.Close-k.now < ruleEndingSoon:
		r.State = RuleEnding
	}

	from := k.now
	if rule.Open != nil {
		from = max(from, *rule.Open)
	}
	to := from + openingHorizon
	if forge.Walked(rule) {
		to = from + 366*86400 // a season comes once a year
	}
	if rule.Close != nil {
		to = min(to, *rule.Close)
	}
	mine := catalog.WindowIntervals(rule, from, to, 0)
	if len(mine) == 0 {
		k.add(r, "rules.never_opens", Soon, Facts{ID: r.ID, Name: firstName(subs), Reason: "own_hours", Until: Time(to)},
			"The hours of the rule "+r.ID+" never fall between its dates: it opens nothing.")
		return
	}
	var blocked []Ref
	var blocker Level
	for _, sub := range subs {
		a, err := k.v.asker(sub)
		if err != nil {
			continue
		}
		if by, never := a.neverDuring(mine, from, to); never {
			if len(blocked) == 0 {
				blocker = by
			}
			blocked = append(blocked, Ref{itoa(sub.ID), sub.Name})
		}
	}
	if len(blocked) > 0 {
		facts := Facts{ID: r.ID, Name: blocked[0].Name, Reason: blocker.Code, Count: int64(len(blocked)), Total: int64(len(r.On)), Items: blocked}
		if blocker.On != nil {
			facts.Message = blocker.On.Name
		}
		k.add(r, "rules.never_opens", Soon, facts, "Nobody can enter "+quoted(blocked[0].Name, blocked[0].ID)+" during the hours of the rule "+r.ID+": something else keeps it closed. "+blocker.Text)
	}

	// Two windows on the same thing add up: hours next to a window that is open all along limit
	// nothing.
	to = k.now + openingHorizon
	if rule.Close != nil {
		to = min(to, *rule.Close)
	}
	if spans(catalog.WindowIntervals(rule, k.now, to, 0), k.now, to) {
		return
	}
	for _, sub := range subs {
		a := &asker{s: k.v.s, v: k.v, cat: k.v.cat, sub: sub, rules: k.v.rules.Schedules}
		for _, other := range a.rulesOn(&sub, false) {
			if other.ID == rule.ID || !spans(catalog.WindowIntervals(other, k.now, to, 0), k.now, to) {
				continue
			}
			k.add(r, "rules.contradiction", Soon, Facts{ID: r.ID, Name: sub.Name, Items: []Ref{{ID: other.ID}}},
				"The rule "+other.ID+" keeps "+quoted(sub.Name, itoa(sub.ID))+" open all along: the hours of the rule "+r.ID+" limit nothing.")
			return
		}
	}
}

func firstName(subs []Subject) string {
	if len(subs) == 0 {
		return ""
	}
	return subs[0].Name
}

// spans reports whether a single period of list covers [from, to).
func spans(list []catalog.Interval, from, to int64) bool {
	return slices.ContainsFunc(list, func(x catalog.Interval) bool { return x.From <= from && x.To >= to })
}

// neverDuring reports whether the subject is closed during all the periods of mine, and by what.
func (a *asker) neverDuring(mine []catalog.Interval, from, to int64) (Level, bool) {
	var blocker Level
	points := a.instants(from, to, nil)
	for _, x := range mine {
		first := max(x.From, from)
		for _, t := range append([]int64{first}, points...) {
			if t < first || t >= x.To {
				continue
			}
			open, by := decide(a.levels(t))
			if open {
				return Level{}, false
			}
			if blocker.Code == "" {
				blocker = by
			}
		}
	}
	return blocker, blocker.Code != ""
}

func (s *Service) todoRules(ctx context.Context, now int64) ([]Finding, error) {
	if s.overlay() == nil {
		return nil, errOff
	}
	review, err := s.RulesCheck(ctx, time.Unix(now, 0))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, r := range review.Rules { // a file refused as a whole is told by todoOverlay
		for _, f := range r.Findings {
			if f.Severity != Info {
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// MissionClears returns who cleared a mission; ErrNotFound for an unknown one.
func (s *Service) MissionClears(ctx context.Context, mission int32, limit int) (admincore.MissionClears, error) {
	if _, ok := s.cfg.Catalog().Mission(mission); !ok {
		return admincore.MissionClears{}, fmt.Errorf("mission %d: %w", mission, ErrNotFound)
	}
	return s.cfg.Core.MissionClears(ctx, mission, limit)
}

// FindPlayers returns the players that match q (name, account, ids), the closest first.
func (s *Service) FindPlayers(ctx context.Context, q string, limit int) ([]admincore.PlayerHit, error) {
	if s.cfg.DB == nil { // no database, no player
		return nil, nil
	}
	return s.cfg.Core.SearchPlayers(ctx, q, limit)
}
