package catalog

// The game at a date: what is active during the game week that contains t (Week), and the
// whole calendar at that moment (At). Each clock is the game's own, computed by its pure
// functions:
//   - game week: from Monday to the next Monday, at midnight in the server's time zone
//     (featured gates, featured event, Merit shop); game day: midnight in the server's
//     time zone (08:00 UTC in the C++ server, intended deviation E44);
//   - Vortex day: LOCAL midnight of the process (PermitPlace); in production, the scratch
//     image has no time zone database: UTC;
//   - 6★ selector: Friday at midnight in the server's time zone (00:00 UTC in the C++ server, E44);
//   - Frontier Hunter cycle: the game week (Monday 00:00 UTC in the C++ server, E44);
//   - Colosseum season: calendar month in the server's time zone (the 1st at midnight);
//   - login campaign: the window of login_campaign_mst, in whole periods.

import (
	"fmt"
	"slices"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
)

// GateRef is a gate as a page cites it.
type GateRef struct {
	ID       int32
	Title    string
	Art      string   // featured tile, otherwise banner, background or button; relative to content/
	Alt      []string // the gate's other images, in the same order (if Art is missing from the content)
	Gems     int32
	Honor    int32
	Units    int           // pool size
	ByRarity []RarityShare // descending rarity
}

// EventRef is a featured event and its week.
type EventRef struct {
	Event
	Starts int64
	Ends   int64
}

// DungeonRef is a cited dungeon.
type DungeonRef struct {
	ID   int32
	Name string
}

// UnitRef is a cited unit.
type UnitRef struct {
	ID      int32
	Name    string
	Rarity  int32
	Element string
}

// VortexDay is the Vortex dungeons of the day.
type VortexDay struct {
	Day      int // 0 = Monday, LOCAL day of the process
	Dungeons []DungeonRef
	Always   []DungeonRef // open every day
	Next     int64        // next local midnight (day change)
	Zone     string       // time zone of the process (UTC in production)
}

// Selector is the 6★ selector of the week.
type Selector struct {
	Week  int64
	Units []UnitRef
	Next  int64 // next rotation, Friday 00:00 UTC
}

// Week is "This week": what the game features during the game week that contains At, and
// the upcoming switchovers.
type Week struct {
	At        int64
	Number    int64 // game week (gme.GameWeekAt)
	Starts    int64 // Monday at midnight (server's time zone)
	Ends      int64 // next Monday at midnight (weekly switchover)
	NextDaily int64 // next daily switchover (midnight in the server's time zone)
	Featured  []GateRef
	Next      []GateRef // featured gates of the next week
	Event     *EventRef
	NextEvent *EventRef
	Vortex    VortexDay
	Selector  Selector
}

// Cycle is a numbered period.
type Cycle struct {
	Number int64
	Starts int64
	Ends   int64
}

// Season is the Colosseum season.
type Season struct {
	ID     string // "YYYYMM"
	Title  string // "November 2026"
	Starts int64
	Ends   int64
}

// Window is a window of rules.json (missions, dungeons, areas, gates) at the instant.
type Window struct {
	ID       string
	Open     bool
	Next     int64 // next opening (At if it is open); 0: never again
	Message  string
	Missions []int32
	Dungeons []int32
	Areas    []int32
	Gates    []int32
}

// Moment is the whole game calendar at an instant.
type Moment struct {
	Week
	Hunter    Cycle
	Colosseum Season
	Login     *Cycle // window of the login campaign; nil without a campaign
	News      []News
	Windows   []Window
}

// gateRef returns a cited gate, with its chosen image.
func (s *Snapshot) gateRef(id int32) GateRef {
	g, ok := s.Gate(id)
	if !ok {
		return GateRef{ID: id, Title: s.GateTitle(id)}
	}
	var arts []string
	for _, a := range []string{g.RotationArt, g.Banner, g.Background, g.Button} {
		if a != "" {
			arts = append(arts, a)
		}
	}
	ref := GateRef{ID: id, Title: g.Title, Gems: g.Gems, Honor: g.Honor, Units: len(g.Pool), ByRarity: g.ByRarity}
	if len(arts) > 0 {
		ref.Art, ref.Alt = arts[0], arts[1:]
	}
	return ref
}

func (s *Snapshot) gateRefs(ids []uint32) []GateRef {
	out := make([]GateRef, 0, len(ids))
	for _, id := range ids {
		out = append(out, s.gateRef(int32(id)))
	}
	return out
}

func (s *Snapshot) eventRef(week int64) *EventRef {
	i, ok := s.live.FeaturedEvent(week)
	if !ok || i < 0 || i >= len(s.events) {
		return nil
	}
	return &EventRef{Event: s.events[i], Starts: gme.GameWeekStart(week), Ends: gme.GameWeekStart(week + 1)}
}

func (s *Snapshot) dungeonRefs(ids []int32) []DungeonRef {
	out := []DungeonRef{}
	seen := map[string]bool{}
	for _, id := range ids {
		d, ok := s.Dungeon(id)
		if !ok || seen[d.Name] {
			continue // like eventRotation.php: the known dungeons, each name once
		}
		seen[d.Name] = true
		out = append(out, DungeonRef{ID: id, Name: d.Name})
	}
	return out
}

// Week returns "This week" at instant t.
func (s *Snapshot) Week(t time.Time) Week {
	now := t.Unix()
	week := gme.GameWeekAt(now)
	w := Week{At: now, Number: week, Starts: gme.GameWeekStart(week), Ends: gme.GameWeekStart(week + 1),
		NextDaily: gme.NextGameDayStart(now),
		Featured:  s.gateRefs(s.live.FeaturedGates(week)), Next: s.gateRefs(s.live.FeaturedGates(week + 1)),
		Event: s.eventRef(week), NextEvent: s.eventRef(week + 1)}

	zone := s.live.Zone()
	local := t.In(zone)
	w.Vortex = VortexDay{Day: (int(local.Weekday()) + 6) % 7, Zone: zone.String(),
		Next: time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, zone).Unix()}
	w.Vortex.Dungeons = s.dungeonRefs(s.live.VortexDay(w.Vortex.Day))
	w.Vortex.Always = s.dungeonRefs(s.live.VortexAlways())

	sel := s.live.SelectorWeek(now)
	// Selector week w: game days 7w−6 to 7w (summon.SelectorWeekIndex).
	w.Selector = Selector{Week: sel, Next: gme.GameDayStart(7*(sel+1) - 6)}
	for _, id := range s.live.SelectorPool(sel) {
		u, _ := s.Unit(id)
		w.Selector.Units = append(w.Selector.Units, UnitRef{ID: id, Name: s.UnitName(id), Rarity: u.Rarity, Element: u.Element})
	}
	return w
}

// At returns the game at instant t, the whole calendar.
func (s *Snapshot) At(t time.Time) Moment {
	m := Moment{Week: s.Week(t)}
	now := m.At

	cycle := challenge.Frohun.CycleAt(now)
	m.Hunter = Cycle{Number: cycle, Starts: challenge.Frohun.CycleStartsAt(cycle), Ends: challenge.Frohun.CycleStartsAt(cycle + 1)}

	// Colosseum season: the calendar month of the game clock (server's time zone).
	clock := gme.GameTime(now)
	id := fmt.Sprintf("%04d%02d", clock.Year(), int(clock.Month()))
	m.Colosseum = Season{ID: id, Title: challenge.Colosseum.SeasonTitle(id),
		Starts: gme.GameDayStart(gme.GameDayDate(clock.Year(), clock.Month(), 1)),
		Ends:   gme.GameDayStart(gme.GameDayDate(clock.Year(), clock.Month()+1, 1))}

	if lc := s.loginCampaign; lc.TotalDays > 0 {
		period := int64(lc.TotalDays) * 86400
		start := lc.StartMs / 1000
		n := gme.FloorDiv(now-start, period)
		m.Login = &Cycle{Number: n, Starts: start + n*period, Ends: start + (n+1)*period}
	}

	m.News = s.live.News(now)
	for _, rule := range s.live.Schedules() {
		r := rule
		w := Window{ID: r.ID, Open: forge.IsOpen(&r, now), Message: r.Message,
			Missions: slices.Clone(r.Targets.Missions), Dungeons: slices.Clone(r.Targets.Dungeons),
			Areas: slices.Clone(r.Targets.Areas), Gates: slices.Clone(r.Targets.Gates)}
		if next, ok := forge.NextOpening(&r, now); ok {
			w.Next = next
		}
		m.Windows = append(m.Windows, w)
	}
	return m
}

// Weeks returns the game weeks from to to (inclusive), each seen at its Monday midnight
// (server's time zone) plus one hour: featured gates and event, for a calendar.
func (s *Snapshot) Weeks(from, to int64) []Week {
	if to < from || to-from > 520 {
		return nil
	}
	out := make([]Week, 0, to-from+1)
	for w := from; w <= to; w++ {
		out = append(out, s.Week(time.Unix(gme.GameWeekStart(w)+3600, 0)))
	}
	return out
}
