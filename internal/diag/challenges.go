package diag

// The challenge modes (docs/web/challenges.md, docs/web/guild-raids.md): where each one stands
// and what comes next, what a guild raid season or a Frontier Hunter event would run into before
// it is scheduled, and what each place of the Frontier Hunter receives.

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/overlay"
)

// The modes, in the order of the challenges page.
const (
	ModeHunter    = "frontier_hunter"
	ModeGuildRaid = "guild_raids"
	ModeArena     = "arena"
	ModeColosseum = "colosseum"
	ModeRaids     = "raids"
	ModeGate      = "frontier_gate"
	ModeDaily     = "daily_tasks"
)

// Where a mode stands.
const (
	ModeLive      = "live"
	ModeEnding    = "ending"    // its season ends within a day
	ModeScheduled = "scheduled" // nothing now, a season comes
	ModeNone      = "none"      // nothing now, nothing to come
	ModeOff       = "off"       // switched off in the configuration of the server
	ModeFix       = "fix"       // it cannot work as it is
)

// seasonEndsWithin is how close the end of a season must be to be "ending".
const seasonEndsWithin = 24 * 3600

// ModeNext is what comes next in a mode. Reason: rotation, schedule (a scheduled change),
// restart (a change that waits for one), season, or automatic.
type ModeNext struct {
	Ref
	At     Time   `json:"at,omitempty"`
	Reason string `json:"reason"`
}

// ModeState is where a mode stands. Runs counts the open runs, rooms or battles, for the daily
// tasks the players on a challenge. Offered and Total: the gates offered out of all of them, the
// tasks and the challenges of the day, the match in progress out of those of the season.
type ModeState struct {
	Mode    string    `json:"mode"`
	State   string    `json:"state"`
	Text    string    `json:"text"`
	Now     Ref       `json:"now,omitzero"` // the event or the season in progress
	Phase   string    `json:"phase,omitempty"`
	Since   Time      `json:"since,omitempty"`
	Until   Time      `json:"until,omitempty"`
	Players int64     `json:"players"`
	Runs    int64     `json:"runs"`
	Offered int       `json:"offered,omitempty"`
	Total   int       `json:"total,omitempty"`
	Next    *ModeNext `json:"next,omitempty"`
	// Settable: "schedule" (a season or an event can be chosen), "settings" (some values), or
	// "" (the server or the game client keeps everything).
	Settable string `json:"settable,omitempty"`
	// Prizes: what the server pays by place at the end of the season (Colosseum).
	Prizes []HunterTier `json:"prizes,omitempty"`
	Points []Finding    `json:"points,omitempty"`
}

// ChallengesState is every mode at an instant.
type ChallengesState struct {
	At        Time        `json:"at"`
	Modes     []ModeState `json:"modes"`
	Unchecked []Unchecked `json:"unchecked,omitempty"`
}

// ChallengesCheck returns where each mode stands at instant at.
func (s *Service) ChallengesCheck(ctx context.Context, at time.Time) ChallengesState {
	out := ChallengesState{At: Time(at.Unix()), Modes: []ModeState{}}
	for _, m := range []struct {
		id string
		fn func(context.Context, int64) (ModeState, error)
	}{{ModeHunter, s.hunterState}, {ModeGuildRaid, s.guildRaidState}, {ModeArena, s.arenaState}, {ModeColosseum, s.colosseumState},
		{ModeRaids, s.raidState}, {ModeGate, s.gateState}, {ModeDaily, s.dailyState}} {
		st, err := m.fn(ctx, at.Unix())
		if err != nil {
			s.cfg.Log.Warn("diagnostics: challenge mode not read", "mode", m.id, "error", err)
			out.Unchecked = append(out.Unchecked, Unchecked{m.id, "the check failed (details in the server log)"})
			continue
		}
		st.Mode = m.id
		sortFindings(st.Points)
		out.Modes = append(out.Modes, st)
	}
	return out
}

// todoChallenges reports the problems of the modes in the queue.
func (s *Service) todoChallenges(ctx context.Context, now int64) ([]Finding, error) {
	var out []Finding
	for _, fn := range []func(context.Context, int64) (ModeState, error){s.hunterState, s.guildRaidState, s.raidState} {
		st, err := fn(ctx, now)
		if err != nil {
			return out, err
		}
		for _, p := range st.Points {
			if p.Action != nil {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// ---- Frontier Hunter ------------------------------------------------------------------------

const (
	hunterPath     = "/challenges/frontier-hunter"
	hunterPlanPath = "/challenges/frontier-hunter/plan"
	hunterRewards  = "/challenges/frontier-hunter/rewards"
	guildRaidsPath = "/guild-raids"
)

// HunterEventName names a Frontier Hunter event from its quests: "Uncharted Frontier - Entrance
// 96" and "Uncharted Frontier - End 96" make "Uncharted Frontier 96". The table describes every
// event by the same word. "" when no quest has a name.
func (s *Service) HunterEventName(quests []int32) string {
	cat := s.cfg.Catalog()
	if cat == nil {
		return ""
	}
	var names []string
	for _, id := range quests {
		if m, ok := cat.Mission(id); ok && m.Name != "" {
			names = append(names, m.Name)
		}
	}
	return commonName(names)
}

// commonName keeps the words that every name starts and ends with.
func commonName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	words := make([][]string, len(names))
	short := math.MaxInt
	for i, n := range names {
		words[i] = strings.Fields(n)
		short = min(short, len(words[i]))
	}
	same := func(at func(w []string) string) bool {
		return !slices.ContainsFunc(words, func(w []string) bool { return at(w) != at(words[0]) })
	}
	head := 0
	for head < short && same(func(w []string) string { return w[head] }) {
		head++
	}
	tail := 0
	for tail < short-head && same(func(w []string) string { return w[len(w)-1-tail] }) {
		tail++
	}
	first := words[0]
	kept := slices.Concat(first[:head], first[len(first)-tail:])
	kept = slices.DeleteFunc(kept, func(w string) bool { return strings.Trim(w, "-–—:") == "" })
	if head == 0 || len(kept) == 0 {
		return names[0]
	}
	return strings.Join(kept, " ")
}

func (s *Service) hunterRef(id int32, quests []int32) Ref {
	if id == 0 {
		return Ref{}
	}
	return Ref{ID: itoa(id), Name: s.HunterEventName(quests)}
}

func (s *Service) servedRef(id int32) Ref {
	row, _ := overlay.HunterEventServed(id)
	return s.hunterRef(id, row.Quests)
}

// scheduledHunter returns the scheduled changes of the event file that wait, the soonest first.
func (s *Service) scheduledHunter(ctx context.Context) ([]overlay.ScheduledChange, error) {
	o := s.overlay()
	if o == nil || s.cfg.DB == nil {
		return nil, nil
	}
	pending, _, err := o.ScheduledChanges(ctx)
	return slices.DeleteFunc(pending, func(c overlay.ScheduledChange) bool { return !slices.Contains(c.Paths, overlay.PathHunterEvent) }), err
}

func (s *Service) hunterState(ctx context.Context, now int64) (ModeState, error) {
	c := cache.Instance()
	if c == nil {
		return ModeState{State: ModeNone, Text: "The game tables are not loaded."}, nil
	}
	week := gme.GameWeekAt(now)
	st := ModeState{State: ModeLive, Since: Time(gme.GameWeekStart(week)), Until: Time(gme.GameWeekStart(week + 1)), Settable: "schedule"}
	if s.overlay() == nil {
		st.Settable = ""
	}
	if f := admincore.Features(); f.Known && !f.FrontierHunter {
		st.State, st.Settable, st.Text = ModeOff, "", "The Frontier Hunter is switched off (BF_FEATURES)."
		return st, nil
	}
	id := c.ChallengeForWeek(week)
	if id == 0 {
		st.State, st.Text = ModeNone, "No Frontier Hunter event is in service."
		st.Points = []Finding{{Code: "hunter.none", Severity: Soon, Module: "challenges", Text: "No Frontier Hunter event is in service: challenge_mst is empty.",
			Action: &Action{"choose_hunter_event", "Choose an event", hunterPlanPath}}}
		return st, nil
	}
	w, err := s.cfg.Core.HunterWeek(ctx, week, false)
	if err != nil {
		return st, err
	}
	st.Now, st.Players, st.Runs = s.servedRef(id), int64(w.Players), w.Runs
	st.Text = "Event " + quoted(st.Now.Name, st.Now.ID) + " is open; its week ends on " + stamp(int64(st.Until)) + "; " + count(st.Players, "player") + " ranked."
	if next := c.ChallengeForWeek(week + 1); next != id {
		st.Next = &ModeNext{Ref: s.servedRef(next), At: st.Until, Reason: "rotation"}
	}
	scheduled, err := s.scheduledHunter(ctx)
	if err != nil {
		return st, err
	}
	if len(scheduled) > 0 && (st.Next == nil || scheduled[0].At <= int64(st.Next.At)) {
		st.Next = &ModeNext{Ref: Ref{Name: scheduled[0].Title()}, At: Time(scheduled[0].At), Reason: "schedule"}
	}
	if o := s.overlay(); o != nil && st.Next == nil {
		table, err := o.HunterEvents()
		if err != nil {
			return st, err
		}
		if row, ok := table.Row(table.Next); ok && table.Next != id {
			st.Next = &ModeNext{Ref: s.hunterRef(table.Next, row.Quests), Reason: "restart"}
		}
	}
	rewards, err := s.HunterRewards(id)
	if err != nil {
		return st, err
	}
	st.Points = rewards.Points
	return st, nil
}

// HunterPrize is a lot of a place. Row: its line of challenge_rank_reward_mst. Type 10 is the
// Hunter Rank, any other one a present type.
type HunterPrize struct {
	Row     int64  `json:"row"`
	Type    int64  `json:"type"`
	ID      int64  `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Count   int64  `json:"count"`
	Unknown bool   `json:"unknown,omitempty"` // the game does not know it
}

// HunterTier is what the places From to To receive (To 0: and beyond), every line added up: the
// game pays all the lines that hold the place.
type HunterTier struct {
	From   int64         `json:"from"`
	To     int64         `json:"to"`
	Prizes []HunterPrize `json:"prizes"`
}

// HunterBoard is a ranking of the event and what it pays. Board 1: the total ranking, 101 to 199
// a quest, 201 and up the MVP boards. Extra: the lone places far down that get one more lot.
type HunterBoard struct {
	Board int64        `json:"board"`
	Tiers []HunterTier `json:"tiers"`
	Extra []HunterTier `json:"extra,omitempty"`
}

// At returns what a place receives, the same lots added up.
func (b HunterBoard) At(place int64) []HunterPrize {
	var out []HunterPrize
	for _, t := range slices.Concat(b.Tiers, b.Extra) {
		if place >= t.From && (t.To == 0 || place <= t.To) {
			for _, p := range t.Prizes {
				out = addPrize(out, p)
			}
		}
	}
	return out
}

func addPrize(list []HunterPrize, p HunterPrize) []HunterPrize {
	for i := range list {
		if list[i].Type == p.Type && list[i].ID == p.ID {
			list[i].Count += p.Count
			return list
		}
	}
	return append(list, p)
}

// HunterRewardTable is the rank rewards of an event, as the next startup will read them.
type HunterRewardTable struct {
	Event  Ref           `json:"event"`
	Boards []HunterBoard `json:"boards"`
	Points []Finding     `json:"points,omitempty"`
}

// extraFrom: a line for one place from this one on is an extra lot, not a tier.
const extraFrom = 11

// HunterRewards returns what each place of the event receives, and what is wrong with it.
func (s *Service) HunterRewards(event int32) (HunterRewardTable, error) {
	rows, err := s.hunterRewardRows(event)
	if err != nil {
		return HunterRewardTable{}, err
	}
	out := HunterRewardTable{Event: s.servedRef(event), Boards: []HunterBoard{}}
	byBoard := map[int64][]admincore.HunterRankReward{}
	var order []int64
	var unknown []Ref
	for _, r := range rows {
		if r.Min <= 0 {
			continue // the line said to the unranked
		}
		if byBoard[r.RankType] == nil {
			order = append(order, r.RankType)
		}
		byBoard[r.RankType] = append(byBoard[r.RankType], r)
	}
	slices.Sort(order)
	for _, board := range order {
		b := HunterBoard{Board: board}
		var tiers []admincore.HunterRankReward
		var cuts []int64
		prize := func(r admincore.HunterRankReward) HunterPrize {
			name, known := s.prizeName(r.Type, r.TargetID)
			p := HunterPrize{Row: r.ID, Type: r.Type, ID: r.TargetID, Name: name, Count: max(r.Count, 1), Unknown: !known}
			if ref := (Ref{ID: itoa(r.TargetID), Name: name}); !known && !slices.Contains(unknown, ref) {
				unknown = append(unknown, ref)
			}
			return p
		}
		for _, r := range byBoard[board] {
			if r.Min == r.Max && r.Min >= extraFrom {
				b.Extra = append(b.Extra, HunterTier{From: r.Min, To: r.Max, Prizes: []HunterPrize{prize(r)}})
				continue
			}
			tiers = append(tiers, r)
			cuts = append(cuts, r.Min)
			if r.Max > 0 {
				cuts = append(cuts, r.Max+1)
			}
		}
		slices.Sort(cuts)
		cuts = slices.Compact(cuts)
		for i, from := range cuts {
			t := HunterTier{From: from}
			if i+1 < len(cuts) {
				t.To = cuts[i+1] - 1
			}
			for _, r := range tiers {
				if r.Min <= from && (r.Max == 0 || r.Max >= from) {
					t.Prizes = addPrize(t.Prizes, prize(r))
				}
			}
			if len(t.Prizes) > 0 {
				b.Tiers = append(b.Tiers, t)
			} else if board == admincore.HunterRankTotal && t.To > 0 {
				out.Points = append(out.Points, Finding{Code: "hunter.places_gap", Severity: Info, Module: "challenges",
					Facts: Facts{ID: out.Event.ID, Count: from, Total: t.To},
					Text:  "Places " + itoa(from) + " to " + itoa(t.To) + " of the total ranking receive nothing."})
			}
		}
		out.Boards = append(out.Boards, b)
	}
	if len(unknown) > 0 {
		var ids []string
		for _, u := range unknown {
			ids = append(ids, u.ID)
		}
		out.Points = append(out.Points, Finding{Code: "hunter.reward_unknown", Severity: Urgent, Module: "challenges",
			Facts:  Facts{ID: itoa(event), Name: out.Event.Name, Count: int64(len(unknown)), Items: unknown},
			Text:   "The rank rewards of event " + itoa(event) + " name " + count(int64(len(unknown)), "lot") + " the game does not know: " + listed(ids) + ".",
			Action: &Action{"edit_hunter_rewards", "Fix the rewards", hunterRewards}})
	}
	if len(out.Boards) == 0 {
		out.Points = append(out.Points, Finding{Code: "hunter.no_rewards", Severity: Soon, Module: "challenges",
			Facts:  Facts{ID: itoa(event), Name: out.Event.Name},
			Text:   "Event " + itoa(event) + " has no rank reward: its players will receive nothing at the end of the week.",
			Action: &Action{"edit_hunter_rewards", "Add rewards", hunterRewards}})
	}
	sortFindings(out.Points)
	return out, nil
}

// hunterRewardRows reads the lines of the event in the table of the next startup, or in the one
// in service without an overlay.
func (s *Service) hunterRewardRows(event int32) ([]admincore.HunterRankReward, error) {
	var out []admincore.HunterRankReward
	o := s.overlay()
	if o == nil {
		if c := cache.Instance(); c != nil {
			for _, r := range c.InitializeResp().ChallengeRankReward {
				if int32(r.FronhunID) == event {
					out = append(out, admincore.HunterRankReward{ID: int64(r.RewardID), RankType: int64(r.RankType), Min: int64(r.RankMin), Max: int64(r.RankMax),
						Type: int64(r.RewardType), TargetID: int64(r.TargetID), Count: int64(r.TargetCnt), Param: r.RewardParam, Comment: r.Commentm})
				}
			}
		}
		return out, nil
	}
	tab, err := o.RankRewardTable()
	if err != nil {
		return nil, err
	}
	for _, r := range tab.Rows {
		n := func(col string) int64 {
			v, _ := strconv.ParseInt(strings.TrimSpace(r.Text(col)), 10, 64)
			return v
		}
		if n(overlay.ColRankEvent) == int64(event) {
			out = append(out, admincore.HunterRankReward{ID: n(overlay.ColRankRewardID), RankType: n(overlay.ColRankType), Min: n(overlay.ColRankMin),
				Max: n(overlay.ColRankMax), Type: n(overlay.ColRankRewardType), TargetID: n(overlay.ColRankTarget), Count: n(overlay.ColRankCount),
				Param: r.Text(overlay.ColRankParam), Comment: r.Text(overlay.ColRankComment)})
		}
	}
	return out, nil
}

// prizeName names what a present gives; false: the game does not know it.
func (s *Service) prizeName(typ, id int64) (string, bool) {
	cat := s.cfg.Catalog()
	if cat == nil || id < 0 || id > math.MaxInt32 {
		return "", id == 0 || cat == nil
	}
	n := int32(id)
	switch typ {
	case 4, 5, 7:
		it, ok := cat.Item(n)
		return it.Name, ok && admincore.CheckItemKnownToClient(id) == nil
	case 6:
		u, ok := cat.Unit(n)
		return u.Name, ok && !s.cfg.ClientLacksUnit(uint32(n))
	case 9:
		for _, k := range s.cfg.Keys() {
			if int64(k.ID) == id {
				return k.Name, true
			}
		}
		return "", false
	case 8004:
		name := cat.TokenName(n)
		return name, name != ""
	}
	return "", true
}

// HunterPlan is an event about to be put in service. From 0: at the next restart, now. Until 0:
// it stays until somebody changes it.
type HunterPlan struct {
	Event int32
	From  int64
	Until int64
}

// HunterReview is what a plan would run into.
type HunterReview struct {
	Event   Ref               `json:"event"`
	Quests  []Ref             `json:"quests"`
	Now     Ref               `json:"now"` // the event in service
	From    Time              `json:"from"`
	Until   Time              `json:"until,omitempty"`
	Players int64             `json:"players"` // ranked in the current week
	Rewards HunterRewardTable `json:"rewards"`
	// Blocked: the server would refuse the event.
	Blocked bool      `json:"blocked"`
	Points  []Finding `json:"points"`
}

// HunterReview reviews a plan at instant at. ErrNotFound: no such event.
func (s *Service) HunterReview(ctx context.Context, p HunterPlan, at time.Time) (HunterReview, error) {
	now := at.Unix()
	out := HunterReview{From: Time(p.From), Until: Time(p.Until), Points: []Finding{}, Quests: []Ref{}}
	o := s.overlay()
	c := cache.Instance()
	if o == nil || c == nil {
		return out, fmt.Errorf("the overlay is disabled, or the game data are not loaded: %w", ErrInput)
	}
	table, err := o.HunterEvents()
	if err != nil {
		return out, err
	}
	row, ok := table.Row(p.Event)
	if !ok {
		return out, ErrNotFound
	}
	out.Event = s.hunterRef(row.ID, row.Quests)
	for _, q := range row.Quests {
		ref := Ref{ID: itoa(q)}
		if m, ok := s.cfg.Catalog().Mission(q); ok {
			ref.Name = m.Name
		}
		out.Quests = append(out.Quests, ref)
	}
	add := func(code string, sev Severity, text string, x Facts, a *Action) {
		out.Points = append(out.Points, Finding{Code: code, Severity: sev, Module: "challenges", Text: text, Facts: x, Action: a})
	}
	if row.Refusal != "" {
		out.Blocked = true
		add("hunter.event_refused", Urgent, "The server would not put this event in service: "+row.Refusal+".", Facts{ID: out.Event.ID, Message: row.Refusal}, nil)
	}
	week := gme.GameWeekAt(now)
	served := c.ChallengeForWeek(week)
	out.Now = s.servedRef(served)
	rotation, _, _ := c.HunterRotation()
	switch {
	case len(rotation) > 0:
		add("hunter.rotation_stops", Soon, "Events run in turn now ("+count(int64(len(rotation)), "event")+"): this one alone would take their place.",
			Facts{Count: int64(len(rotation))}, &Action{"open_hunter_rotation", "See the events in turn", "/challenges/frontier-hunter/event"})
	case served == p.Event && table.Next == p.Event:
		add("hunter.same_event", Info, "This event is already the one in service.", Facts{ID: out.Event.ID}, nil)
	}
	if served != 0 {
		w, err := s.cfg.Core.HunterWeek(ctx, week, false)
		if err != nil {
			return out, err
		}
		out.Players = int64(w.Players)
	}
	from := max(p.From, now)
	if start := gme.GameWeekStart(gme.GameWeekAt(from)); from > start && served != p.Event && (out.Players > 0 || p.From != 0) {
		add("hunter.mid_week", Soon, "The change falls in the middle of a week: the ranking would mix the points of both events. Weeks change on Monday at midnight.",
			Facts{Count: out.Players, At: Time(gme.GameWeekStart(gme.GameWeekAt(from) + 1))}, nil)
	}
	_, waiting, err := s.cfg.Core.HunterClaims(ctx, 1)
	if err != nil {
		return out, err
	}
	// Points of this week also wait for their rewards on the Monday the event changes.
	unpaid := int64(len(waiting))
	if p.From > gme.GameWeekStart(week) && gme.GameWeekAt(from) > week {
		unpaid += out.Players
	}
	if unpaid > 0 && served != p.Event {
		add("hunter.unclaimed_weeks", Info, count(unpaid, "finished week")+" not claimed yet will be paid with the rewards of the new event.", Facts{Count: unpaid}, nil)
	}
	scheduled, err := s.scheduledHunter(ctx)
	if err != nil {
		return out, err
	}
	for _, x := range scheduled {
		add("hunter.other_change", Soon, "Another change of the event is already scheduled: "+strconv.Quote(x.Title())+", "+stamp(x.At)+". The later one would find the file changed and not be made.",
			Facts{ID: itoa(x.ID), Name: x.Title(), At: Time(x.At)}, &Action{"open_scheduled_changes", "See the scheduled changes", "/overlay/scheduled"})
	}
	if out.Rewards, err = s.HunterRewards(p.Event); err != nil {
		return out, err
	}
	out.Rewards.Event = out.Event
	out.Points = append(out.Points, out.Rewards.Points...)
	sortFindings(out.Points)
	return out, nil
}

// ---- Guild raids ----------------------------------------------------------------------------

// GuildRaids returns where the guild raids stand at instant at (as ChallengesCheck).
func (s *Service) GuildRaids(ctx context.Context, at time.Time) (ModeState, error) {
	st, err := s.guildRaidState(ctx, at.Unix())
	st.Mode = ModeGuildRaid
	sortFindings(st.Points)
	return st, err
}

func seasonRef(s guildraid.Season) Ref {
	return Ref{ID: itoa(s.ID), Name: "Season " + itoa(s.ID)}
}

func (s *Service) guildRaidState(ctx context.Context, now int64) (ModeState, error) {
	st := ModeState{State: ModeNone, Settable: "schedule"}
	if s.cfg.DB == nil {
		st.Settable, st.Text = "", "No database: no season."
		return st, nil
	}
	seasons, err := guildraid.LoadSeasons(ctx, s.cfg.DB)
	if err != nil {
		return st, err
	}
	var current, next *guildraid.Season
	left := seasons[:0:0]
	for i := range seasons {
		x := &seasons[i]
		if x.End <= now {
			continue
		}
		left = append(left, *x)
		if x.Start() <= now {
			current = x // the most recent start wins, as guildraid.CurrentRound
		} else if next == nil {
			next = x
		}
	}
	if current != nil {
		round, _ := current.RoundAt(now)
		st.State, st.Now, st.Phase, st.Since, st.Until = ModeLive, seasonRef(*current), round.Phase, Time(current.Start()), Time(current.End)
		st.Total, st.Offered = len(current.Rounds), int(round.MatchID)
		if current.End-now <= seasonEndsWithin {
			st.State = ModeEnding
		}
		if st.Runs, err = guildraid.SeasonRooms(ctx, s.cfg.DB, current.ID); err != nil {
			return st, err
		}
		st.Text = st.Now.Name + " is open until " + stamp(current.End) + "; " + count(st.Runs, "room") + " opened."
	}
	if next != nil {
		st.Next = &ModeNext{Ref: seasonRef(*next), At: Time(next.Start()), Reason: "season"}
		if current == nil {
			st.State, st.Text = ModeScheduled, st.Next.Name+" starts on "+stamp(next.Start())+"."
		}
	}
	add := func(code string, sev Severity, text string, x Facts, a *Action) {
		st.Points = append(st.Points, Finding{Code: code, Severity: sev, Module: "guild-raids", Text: text, Facts: x, Action: a})
	}
	see := &Action{"open_guild_raids", "See the seasons", guildRaidsPath}
	switch {
	case !guildraid.Enabled():
		if len(left) > 0 {
			add("guildraid.mode_off", Soon, count(int64(len(left)), "guild raid season")+" planned, but the mode is off (BF_GUILD_RAID): nobody can enter.",
				Facts{Count: int64(len(left)), ID: itoa(left[0].ID), At: Time(left[0].Start())}, see)
		}
		st.State, st.Text = ModeOff, "Guild raids are switched off (BF_GUILD_RAID)."
	case guildraid.CurrentContent() == nil:
		st.State, st.Text = ModeFix, "The data of the guild raids is not loaded: nobody can play."
		add("guildraid.no_data", Urgent, st.Text, Facts{Message: guildraid.ContentStatus()}, see)
	case len(left) == 0:
		st.Text = "No guild raid season is scheduled."
	}
	for i := range left {
		for j := i + 1; j < len(left); j++ {
			if a, b := left[i], left[j]; a.Start() < b.End && b.Start() < a.End {
				add("guildraid.overlap", Soon, "Seasons "+itoa(a.ID)+" and "+itoa(b.ID)+" run at the same time from "+stamp(b.Start())+": only the later one is played.",
					Facts{ID: itoa(b.ID), Name: itoa(a.ID), At: Time(b.Start()), Until: Time(min(a.End, b.End))}, see)
			}
		}
	}
	return st, nil
}

// GuildMatch is a match of a season.
type GuildMatch struct {
	Round       int32 `json:"round"`
	Match       int32 `json:"match"`
	Preparation Time  `json:"preparation"`
	Battle      Time  `json:"battle"`
	BattleEnd   Time  `json:"battle_end"`
	// Night: the battle runs between midnight and 08:00, server time, for the most part.
	Night bool `json:"night,omitempty"`
}

// GuildRank is what each player who played for a guild ranked From to To receives, once per
// round (guildraid.DueRoundRewards).
type GuildRank struct {
	From  int32 `json:"from"`
	To    int32 `json:"to"`
	Zel   int64 `json:"zel"`
	Karma int64 `json:"karma"`
	Gems  int64 `json:"gems"`
}

// SeasonReview is a guild raid season read by an attentive colleague, before it is scheduled.
type SeasonReview struct {
	Season    int32        `json:"season"`
	Map       Ref          `json:"map"`
	GhostOnly bool         `json:"ghost_only"`
	Start     Time         `json:"start"`
	Battle    Time         `json:"first_battle"`
	LastEnd   Time         `json:"last_battle_end"`
	Results   Time         `json:"results_until"`
	End       Time         `json:"end"`
	Matches   []GuildMatch `json:"matches"`
	Rewards   []GuildRank  `json:"rewards"`
	// Blocked: the server would refuse to schedule it.
	Blocked bool      `json:"blocked"`
	Points  []Finding `json:"points"`
}

// GuildRewards returns the end-of-round rewards by rank of the guild, those in service.
func GuildRewards() []GuildRank {
	out := []GuildRank{}
	c := guildraid.CurrentContent()
	if c == nil {
		return out
	}
	from := int32(1)
	for _, r := range c.Raid.RoundRewards {
		out = append(out, GuildRank{From: from, To: r.MaxRank, Zel: r.Zel, Karma: r.Karma, Gems: r.Gems})
		from = r.MaxRank + 1
	}
	return out
}

const nightEnds = 8 // the night runs from midnight to this hour, server time

// nightly reports whether the most of [from, to) falls at night.
func nightly(from, to int64) bool {
	night, total := int64(0), int64(0)
	for t := from; t < to; t += 900 {
		total++
		if gme.GameTime(t).Hour() < nightEnds {
			night++
		}
	}
	return night*2 > total
}

// GuildSeasonReview reviews a season about to be scheduled at instant at.
func (s *Service) GuildSeasonReview(ctx context.Context, x guildraid.Season, at time.Time) (SeasonReview, error) {
	now := at.Unix()
	out := SeasonReview{Season: x.ID, Map: Ref{ID: itoa(x.MapID)}, GhostOnly: x.GhostOnly, Start: Time(x.Start()), Results: Time(x.ResultEnd),
		End: Time(x.End), Rewards: GuildRewards(), Points: []Finding{}, Matches: []GuildMatch{}}
	add := func(code string, sev Severity, text string, f Facts) {
		out.Points = append(out.Points, Finding{Code: code, Severity: sev, Module: "guild-raids", Text: text, Facts: f})
	}
	nights := int64(0)
	for _, r := range x.Rounds {
		m := GuildMatch{Round: r.Round, Match: r.Match, Preparation: Time(r.PrepStart), Battle: Time(r.BattleStart), BattleEnd: Time(r.BattleEnd),
			Night: nightly(r.BattleStart, r.BattleEnd)}
		if m.Night {
			nights++
		}
		out.Matches = append(out.Matches, m)
	}
	if n := len(x.Rounds); n > 0 {
		out.Battle, out.LastEnd = Time(x.Rounds[0].BattleStart), Time(x.Rounds[n-1].BattleEnd)
	}
	if content := guildraid.CurrentContent(); content != nil {
		if m, ok := content.MapOf(x.MapID); ok {
			out.Map.Name = m.Name
		} else {
			out.Blocked = true
			add("guildraid.map_unknown", Urgent, "Map "+out.Map.ID+" is not in the data of the guild raids.", Facts{ID: out.Map.ID})
		}
	} else {
		add("guildraid.no_data", Urgent, "The data of the guild raids is not loaded: nobody can play.", Facts{Message: guildraid.ContentStatus()})
	}
	if !guildraid.Enabled() {
		add("guildraid.mode_off", Soon, "Guild raids are switched off (BF_GUILD_RAID): nobody can enter until the mode is on.", Facts{ID: itoa(x.ID), At: out.Start})
	}
	if x.End <= now {
		add("guildraid.over", Urgent, "This season would already be over.", Facts{Until: out.End})
	} else if x.Start() < now {
		add("guildraid.started", Soon, "This season would have started already: players lose a part of the preparation.", Facts{Since: out.Start})
	}
	if nights > 0 {
		add("guildraid.night_battles", Info, count(nights, "battle")+" of "+strconv.Itoa(len(x.Rounds))+" at night, server time.", Facts{Count: nights, Total: int64(len(x.Rounds))})
	}
	if s.cfg.DB != nil {
		seasons, err := guildraid.LoadSeasons(ctx, s.cfg.DB)
		if err != nil {
			return out, err
		}
		for _, y := range seasons {
			if y.ID == x.ID {
				out.Blocked = true
				add("guildraid.number_taken", Urgent, "Season "+itoa(y.ID)+" already exists.", Facts{ID: itoa(y.ID)})
				continue
			}
			if x.Start() < y.End && y.Start() < x.End {
				f := Facts{ID: itoa(y.ID), At: Time(y.Start()), Until: Time(y.End), Reason: "planned"}
				if y.Start() <= now && y.End > now {
					f.Reason = "in_progress"
					if f.Count, err = guildraid.SeasonRooms(ctx, s.cfg.DB, y.ID); err != nil {
						return out, err
					}
				}
				add("guildraid.overlap", Soon, "Season "+itoa(y.ID)+" runs from "+stamp(y.Start())+" to "+stamp(y.End)+": at the same time, only the season that starts last is played.", f)
			}
		}
	}
	sortFindings(out.Points)
	return out, nil
}

// ---- The other modes --------------------------------------------------------------------------

func (s *Service) arenaState(ctx context.Context, _ int64) (ModeState, error) {
	b, err := s.cfg.Core.ArenaBoard(ctx, false)
	return ModeState{State: ModeLive, Settable: "settings", Players: int64(b.Ranked), Runs: b.OpenBattles,
		Text: "Always open, without a season: " + count(int64(b.Ranked), "player") + " ranked by points."}, err
}

// ColosseumPrizes returns the gems of a season by final place, in each class.
func ColosseumPrizes() (out []HunterTier) {
	for place := int64(1); place <= 100; place++ {
		gems := int64(challenge.Colosseum.SeasonGems(int32(place)))
		if n := len(out); n > 0 && out[n-1].Prizes[0].Count == gems {
			out[n-1].To = place
			continue
		}
		out = append(out, HunterTier{From: place, To: place, Prizes: []HunterPrize{{Type: 8, Count: gems}}})
	}
	out[len(out)-1].To = 0 // and beyond
	return out
}

func (s *Service) colosseumState(ctx context.Context, now int64) (ModeState, error) {
	x, err := s.cfg.Core.ColosseumSeason(ctx, admincore.ColosseumSeasonNow(), false)
	if err != nil {
		return ModeState{}, err
	}
	st := ModeState{State: ModeLive, Now: Ref{ID: x.ID, Name: x.Title}, Until: Time(x.Ends), Players: int64(x.Players),
		Next: &ModeNext{At: Time(x.Ends), Reason: "automatic"},
		Text: "The season of the month ends on " + stamp(x.Ends) + "; " + count(int64(x.Players), "player") + " ranked. The next one starts by itself.", Prizes: ColosseumPrizes()}
	if x.Ends-now <= seasonEndsWithin {
		st.State = ModeEnding
	}
	return st, nil
}

func (s *Service) raidState(ctx context.Context, _ int64) (ModeState, error) {
	rooms, _, err := s.cfg.Core.RaidRooms(ctx)
	if err != nil {
		return ModeState{}, err
	}
	st := ModeState{State: ModeLive, Settable: "settings"}
	abandoned := int64(0)
	for _, r := range rooms {
		switch r.State {
		case admincore.RaidRoomRunning:
			st.Runs++
			st.Players += int64(r.Present())
		case admincore.RaidRoomAbandoned:
			abandoned++
		default:
			st.Players += int64(r.Present())
		}
	}
	st.Text = "Always open: " + count(st.Runs, "run") + " in progress, " + count(st.Players, "player") + " in a room."
	if f := admincore.Features(); f.Known && !f.Raid {
		st.State, st.Text = ModeOff, "Raids are switched off (BF_FEATURES)."
	}
	if abandoned > 0 {
		st.Points = []Finding{{Code: "raids.rooms_abandoned", Severity: Info, Module: "challenges", Facts: Facts{Count: abandoned},
			Text:   count(abandoned, "raid room") + " nobody comes back to: the game never closes them by itself.",
			Action: &Action{"close_raid_rooms", "Close them", "/challenges/raids?state=abandoned"}}}
	}
	return st, nil
}

func (s *Service) gateState(ctx context.Context, _ int64) (ModeState, error) {
	x, err := s.cfg.Core.FrontierGateStats(ctx)
	if err != nil {
		return ModeState{}, err
	}
	st := ModeState{State: ModeLive, Players: x.Players, Runs: x.Runs}
	for _, g := range admincore.FrontierGates() {
		st.Total++
		if g.Offered {
			st.Offered++
		}
	}
	if st.Offered == 0 {
		st.State = ModeNone
	}
	st.Text = "Always open: " + itoa(st.Offered) + " gates out of " + itoa(st.Total) + ", " + count(st.Players, "player") + " with progress."
	return st, nil
}

func (s *Service) dailyState(ctx context.Context, _ int64) (ModeState, error) {
	x, err := s.cfg.Core.DailyOverview(ctx)
	if err != nil {
		return ModeState{}, err
	}
	st := ModeState{State: ModeLive, Until: Time(x.NextReset), Players: x.TaskPlayers, Runs: x.ChallengePlayers, Offered: len(x.Tasks),
		Next: &ModeNext{At: Time(x.NextReset), Reason: "automatic"}}
	for _, c := range x.Challenges {
		if c.Target > 0 {
			st.Total++
		}
	}
	if len(x.Tasks) == 0 && st.Total == 0 {
		st.State = ModeNone
	}
	st.Text = count(int64(len(x.Tasks)), "task") + " and " + count(int64(st.Total), "challenge") + " today, until " + stamp(x.NextReset) + "."
	return st, nil
}

// HunterEventNow returns the event of the week of at, 0 without one.
func (s *Service) HunterEventNow(at time.Time) int32 {
	if c := cache.Instance(); c != nil {
		return c.ChallengeForWeek(gme.GameWeekAt(at.Unix()))
	}
	return 0
}
