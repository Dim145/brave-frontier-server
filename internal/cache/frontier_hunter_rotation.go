package cache

// Extension X30 (docs/intended-deviations.md): the Frontier Hunter events in turn, that format 2
// of <balance_root>/server/frontier_hunter.json puts in service, one per period of game weeks.
// Startup builds the permits of each event and keeps each row's own dates; the event of a week
// is then a function of the week (ChallengeForWeek), and each Initialize opens its row in its
// own copy of the tables (OpenChallenge). Nothing is rebuilt and nothing restarts on Monday.

import "bfserver/internal/packets"

// hunterRotation is the rotation in service; no events: a single event, activeChallengeID.
type hunterRotation struct {
	events    []int32
	weeks     int64
	firstWeek int64
	permits   map[int32]*TopologyPermits
	dates     map[int32]challengeDates // each event's row as the tables carry it, before opening
}

// challengeDates are the six dates of a challenge_mst row.
type challengeDates [6]packets.Datetime

func datesOf(row *packets.ChallengeMst) challengeDates {
	return challengeDates{row.StartData, row.EndData, row.CntStartData, row.CntEndData, row.RankStartData, row.RankEndData}
}

func (d challengeDates) apply(row *packets.ChallengeMst) {
	row.StartData, row.EndData, row.CntStartData, row.CntEndData, row.RankStartData, row.RankEndData = d[0], d[1], d[2], d[3], d[4], d[5]
}

// openDates are the dates of the event in service: open from 2015-01-01 to 2038-01-01.
var openDates = func() challengeDates {
	const opened = packets.Datetime(1420070400 * 1000) // 2015-01-01
	const closes = packets.Datetime(2145916800 * 1000) // 2038-01-01
	return challengeDates{opened, closes, opened, closes, opened, closes}
}()

// HunterEventOfWeek returns the event that a rotation runs in a game week: week firstWeek runs
// events[0], each period of weeks the next one, then the list starts again (floor division:
// the weeks before firstWeek run it backwards). 0 without events.
func HunterEventOfWeek(events []int32, weeks, firstWeek, week int64) int32 {
	n := int64(len(events))
	if n == 0 {
		return 0
	}
	if weeks < 1 {
		weeks = 1
	}
	d := week - firstWeek
	k := d / weeks
	if d%weeks != 0 && d < 0 {
		k--
	}
	return events[((k%n)+n)%n]
}

// HunterRotation returns the rotation in service (extension X30); no events: a single event.
func (c *ServerCache) HunterRotation() (events []int32, weeks, firstWeek int64) {
	return append([]int32(nil), c.hunter.events...), c.hunter.weeks, c.hunter.firstWeek
}

// ChallengeForWeek returns the Frontier Hunter event in service in a game week: the one the
// rotation runs (extension X30), otherwise ActiveChallengeID.
func (c *ServerCache) ChallengeForWeek(week int64) int32 {
	if len(c.hunter.events) == 0 {
		return c.activeChallengeID
	}
	return HunterEventOfWeek(c.hunter.events, c.hunter.weeks, c.hunter.firstWeek, week)
}

// ChallengePermitsFor returns the topology of a Frontier Hunter event: a rotation event's own,
// otherwise ChallengePermits.
func (c *ServerCache) ChallengePermitsFor(eventID int32) *TopologyPermits {
	if p, ok := c.hunter.permits[eventID]; ok {
		return p
	}
	return &c.challengePermits
}

// OpenChallenge puts an event of the rotation in service in rows, a copy of the Initialize
// tables: its row opens from 2015 to 2038 and the row that startup opened gets its own dates
// back. Without a rotation, or for the event startup opened, nothing changes.
func (c *ServerCache) OpenChallenge(rows []packets.ChallengeMst, eventID int32) {
	if len(c.hunter.events) == 0 || eventID == c.activeChallengeID {
		return
	}
	if _, ok := c.hunter.dates[eventID]; !ok {
		return
	}
	for i := range rows {
		switch int32(rows[i].ID) {
		case c.activeChallengeID:
			if d, ok := c.hunter.dates[c.activeChallengeID]; ok {
				d.apply(&rows[i])
			}
		case eventID:
			openDates.apply(&rows[i])
		}
	}
}

// takeHunterRotation records the rotation that the forge has just taken, with each event's own
// dates, before startup opens the first one.
func (s *setup) takeHunterRotation(rows []packets.ChallengeMst) {
	if s.forge.HunterRotation == nil {
		return
	}
	events, weeks, firstWeek := s.forge.HunterRotation()
	if len(events) == 0 {
		return
	}
	r := hunterRotation{events: events, weeks: weeks, firstWeek: firstWeek,
		permits: map[int32]*TopologyPermits{}, dates: map[int32]challengeDates{}}
	for i := range rows {
		id := int32(rows[i].ID)
		for _, e := range events {
			if e == id {
				r.dates[id] = datesOf(&rows[i]) // the last row of an id wins, as for X7
			}
		}
	}
	s.c.hunter = r
}

// challengePermitsOf collects the topology of a Frontier Hunter event: its dungeon and the
// missions that mission_mst places in it, with their parents.
func (c *ServerCache) challengePermitsOf(p *TopologyPermits, eventID int32, missionByID map[int32]*packets.MissionMst) {
	for i := range c.initrsp.Challenge {
		challenge := &c.initrsp.Challenge[i]
		if int32(challenge.ID) != eventID || challenge.DungeonID == 0 {
			continue
		}
		p.Dungeons.Insert(int32(challenge.DungeonID))
		ids, ok := c.missionsByDungeon.Get(int32(challenge.DungeonID))
		if !ok {
			continue
		}
		for _, missionID := range ids {
			p.Missions.Insert(missionID)
			if m, ok := missionByID[missionID]; ok {
				permitParents(p, m)
			}
		}
	}
}
