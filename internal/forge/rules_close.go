package forge

// When a rules.json window closes what it reaches: the Vortex countdown (intended
// deviation E52, internal/gme/mission/permit_countdown.go) shows the time left until then.

import "math"

// KNever is a closing time that never comes.
const KNever int64 = math.MaxInt64

// closeStepCap bounds the walk over windows that follow one another without a gap: beyond
// it, the stretch is treated as never closing (64 steps cover at least 32 weeks).
const closeStepCap = 64

// entryEnd is the end of the open stretch of a window entry around now, the entry being
// open at now: its closing date, or the end of the weekly slot that contains now
// (KNever when nothing ends it). A slot whose end is its start covers the whole week.
func entryEnd(rule *ScheduleRule, now int64) int64 {
	if Walked(rule) {
		return calendarEntryEnd(rule, now)
	}
	end := KNever
	if rule.Close != nil {
		end = *rule.Close
	}
	if len(rule.Weekly) == 0 {
		return end
	}
	s := weekSecond(now)
	left := int64(-1)
	for _, span := range rule.Weekly {
		from, to := int64(span.From)*60, int64(span.To)*60
		if from == to {
			return end
		}
		var rest int64
		if from < to {
			if s < from || s >= to {
				continue
			}
			rest = to - s
		} else {
			if s < from && s >= to {
				continue
			}
			rest = posMod(to-s, kWeekSeconds)
		}
		left = max(left, rest)
	}
	if left < 0 {
		return now
	}
	return min(end, now+left)
}

// levelEnd is when a level (entries that open it if any of them is open) stops being
// open, from now: now if it is closed, KNever if it never closes. Entries whose stretches
// touch or overlap are followed from one to the next.
func (s *RulesSnapshot) levelEnd(level []int, now int64) int64 {
	t := now
	for step := 0; step < closeStepCap; step++ {
		best := t
		for _, i := range level {
			rule := &s.Schedules[i]
			if IsOpen(rule, t) {
				best = max(best, entryEnd(rule, t))
			}
		}
		if best == t || best == KNever {
			return best
		}
		t = best
	}
	return KNever
}

// DungeonClosesAt is when the windows that reach a dungeon (its own and its area's) close
// it, from now. False when no window closes it, or when it is closed now. Windows on a
// single quest are not counted: they close the quest, not the dungeon's tile.
func (s *RulesSnapshot) DungeonClosesAt(dungeonID int32, now int64) (int64, bool) {
	closes, open := s.levelsCloseAt(dungeonID, now)
	// A featured dungeon (X35) stays open until the end of its week at least.
	if featured, ends := featuredAt(now); featured.Contains(dungeonID) && ends > now {
		switch {
		case !open:
			return ends, true
		case closes == KNever:
			return 0, false
		default:
			return max(closes, ends), true
		}
	}
	if !open || closes == KNever {
		return 0, false
	}
	return closes, true
}

// GateClosesAt is when the windows and rotations of rules.json close a summon gate that is
// open now (extension X36: the end date in the gate's text); false when they keep it closed
// now, never close it, or do not name it.
func (s *RulesSnapshot) GateClosesAt(gateID int32, now int64) (int64, bool) {
	if s == nil {
		return 0, false
	}
	closes := KNever
	for _, index := range []ruleIndex{s.gateSchedules, s.gateRotations} {
		list, ok := index[gateID]
		if !ok {
			continue
		}
		end := s.levelEnd(list, now)
		if end <= now {
			return 0, false
		}
		closes = min(closes, end)
	}
	if closes == KNever {
		return 0, false
	}
	return closes, true
}

// levelsCloseAt is when the windows of the dungeon and of its area close it (KNever: never),
// false when they keep it closed now.
func (s *RulesSnapshot) levelsCloseAt(dungeonID int32, now int64) (int64, bool) {
	closes := KNever
	for _, level := range []struct {
		index ruleIndex
		id    int32
	}{{s.dungeonSchedules, dungeonID}, {s.areaSchedules, areaOfDungeon(dungeonID)},
		{s.dungeonRotations, dungeonID}, {s.areaRotations, areaOfDungeon(dungeonID)}} {
		list, ok := level.index[level.id]
		if !ok {
			continue
		}
		end := s.levelEnd(list, now)
		if end <= now {
			return 0, false
		}
		closes = min(closes, end)
	}
	return closes, true
}
