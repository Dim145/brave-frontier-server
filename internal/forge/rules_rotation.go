package forge

// Extension X34 (docs/intended-deviations.md): rotations in rules.json. A rotation is an
// ordered pool of targets (quests, dungeons, areas, gates) of which a few are open at a
// time, changed every period:
//
//	"rotations": [{"id": "travellers", "every": "2w", "anchor": "2026-12-14 00:00", "slots": 2,
//	  "pool": [{"label": "The Six Heroes", "areas": [801000, 802000]},
//	           {"label": "Goddesses", "areas": [101500, 101600]}, …],
//	  "message": ""}]
//
// every: 1 to 99 days (d), weeks (w) or calendar months (m); anchor: the start of period 0,
// server time (TZ), a day of the month up to 28 for months. At period k, the items
// k·slots to k·slots + slots − 1 of the pool are open, in a loop: the order of the pool is
// the calendar.
//
// Each item becomes a window entry of its own (id "<rotation>#<n>", n from 1) whose targets
// are the item's, kept in its own level: a target in a rotation is open during its periods
// AND when its windows allow it (a collaboration can be in a pool and limited to a season).

import (
	"strconv"
	"strings"
	"time"
)

// RotationSlot is the place of a window entry in a rotation.
type RotationSlot struct {
	Rotation string // the rotation's id
	Label    string
	Unit     byte  // 'd', 'w' or 'm'
	Every    int32 // units per period
	Anchor   int64 // start of period 0
	Slots    int32 // items open at a time
	Pool     int32 // items in the pool
	Index    int32 // this item's place in the pool, from 0
}

// RotationItem is an item of a rotation's pool.
type RotationItem struct {
	Label   string
	Targets Targets
}

// RotationRule is a rotation as read.
type RotationRule struct {
	ID      string
	Unit    byte
	Every   int32
	Anchor  int64
	Slots   int32
	Pool    []RotationItem
	Message string
}

// IsRotationItem tells whether the id of a window entry is that of a rotation's item
// (entries: "<rotation>#<rank>"), which is no window of the file: "#" is refused in the ids of
// rules.json (validID).
func IsRotationItem(id string) bool { return strings.Contains(id, "#") }

// entries returns one window entry per item of the pool.
func (r *RotationRule) entries() []ScheduleRule {
	out := make([]ScheduleRule, 0, len(r.Pool))
	for i, item := range r.Pool {
		out = append(out, ScheduleRule{ID: r.ID + "#" + strconv.Itoa(i+1), Targets: item.Targets, Message: r.Message,
			Rotation: &RotationSlot{Rotation: r.ID, Label: item.Label, Unit: r.Unit, Every: r.Every, Anchor: r.Anchor,
				Slots: r.Slots, Pool: int32(len(r.Pool)), Index: int32(i)}})
	}
	return out
}

// wallClock is the server's wall clock at t, read as UTC seconds.
func wallClock(t int64) int64 {
	_, off := time.Unix(t, 0).In(time.Local).Zone()
	return t + int64(off)
}

// fromWallClock is the instant whose server wall clock is w.
func fromWallClock(w int64) int64 {
	u := time.Unix(w, 0).UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), u.Hour(), u.Minute(), u.Second(), 0, time.Local).Unix()
}

// Start is the instant period k starts.
func (r *RotationSlot) Start(k int64) int64 {
	if r.Unit == 'm' {
		a := time.Unix(r.Anchor, 0).In(time.Local)
		return time.Date(a.Year(), a.Month()+time.Month(k*int64(r.Every)), a.Day(), a.Hour(), a.Minute(), a.Second(), 0, time.Local).Unix()
	}
	return fromWallClock(wallClock(r.Anchor) + k*r.length())
}

func (r *RotationSlot) length() int64 {
	if r.Unit == 'w' {
		return int64(r.Every) * kWeekSeconds
	}
	return int64(r.Every) * 86400
}

// Period is the index of the period that holds now.
func (r *RotationSlot) Period(now int64) int64 {
	var k int64
	if r.Unit == 'm' {
		a, n := time.Unix(r.Anchor, 0).In(time.Local), time.Unix(now, 0).In(time.Local)
		months := int64(n.Year()-a.Year())*12 + int64(n.Month()-a.Month())
		k = floorDiv(months, int64(r.Every))
	} else {
		k = floorDiv(wallClock(now)-wallClock(r.Anchor), r.length())
	}
	for r.Start(k) > now {
		k--
	}
	for r.Start(k+1) <= now {
		k++
	}
	return k
}

// OpenIn reports whether the item is open in period k.
func (r *RotationSlot) OpenIn(k int64) bool {
	return posMod(int64(r.Index)-k*int64(r.Slots), int64(r.Pool)) < int64(r.Slots)
}

func (r *RotationSlot) openAt(now int64) bool { return r.OpenIn(r.Period(now)) }

// Walked reports whether when a window entry opens or closes is found by walking from one
// boundary to the next: calendar spans (X33) or a rotation slot (X34).
func Walked(rule *ScheduleRule) bool { return HasCalendar(rule) || rule.Rotation != nil }

// Rotation levels: a target's rotation entries make a level of their own, next to its
// windows.

func (s *RulesSnapshot) indexRotations() {
	s.missionRotations, s.dungeonRotations, s.areaRotations, s.gateRotations = ruleIndex{}, ruleIndex{}, ruleIndex{}, ruleIndex{}
	for i := range s.Schedules {
		sc := &s.Schedules[i]
		if sc.Rotation == nil {
			continue
		}
		for _, m := range sc.Targets.Missions {
			s.missionRotations[m] = append(s.missionRotations[m], i)
		}
		for _, d := range sc.Targets.Dungeons {
			s.dungeonRotations[d] = append(s.dungeonRotations[d], i)
		}
		for _, a := range sc.Targets.Areas {
			s.areaRotations[a] = append(s.areaRotations[a], i)
		}
		for _, g := range sc.Targets.Gates {
			s.gateRotations[g] = append(s.gateRotations[g], i)
		}
	}
}

// InRotation reports whether a rotation reaches the dungeon, through itself or its area.
func (s *RulesSnapshot) InRotation(dungeonID int32) bool {
	if _, ok := s.dungeonRotations[dungeonID]; ok {
		return true
	}
	_, ok := s.areaRotations[areaOfDungeon(dungeonID)]
	return ok
}

// RotationOf returns the rotation whose id is id, or nil.
func (s *RulesSnapshot) RotationOf(id string) *RotationRule {
	for i := range s.Rotations {
		if s.Rotations[i].ID == id {
			return &s.Rotations[i]
		}
	}
	return nil
}

// rotationEntries counts the window entries that come from rotations: the status counts
// the windows of the file.
func rotationEntries(s *RulesSnapshot) int {
	n := 0
	for i := range s.Rotations {
		n += len(s.Rotations[i].Pool)
	}
	return n
}
