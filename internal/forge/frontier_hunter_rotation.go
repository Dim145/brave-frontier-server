package forge

// Extension X30 (docs/intended-deviations.md): the Frontier Hunter events in turn. Format 2 of
// server/frontier_hunter.json names an ordered list of events and a period of weeks; the event
// in service is a function of the game week, so it changes on Monday without a restart:
//
//	{"format": 2, "rotation": [60, 61, 62], "weeks": 1, "first_week": 2919}
//
// Week first_week runs rotation[0], each period of weeks the next one, then the list starts
// again. Format 1 ({"format": 1, "event": 60}) keeps one event in service, as before.

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// Bounds of a rotation.
const (
	HunterRotationMin = 2
	HunterRotationMax = 52
	HunterWeeksMax    = 4
)

// HunterRotationKeys are the fields of format 2.
func HunterRotationKeys() []string { return []string{"format", "rotation", "weeks", "first_week"} }

// hunterFormat2 tells whether the file asks for format 2; anything else goes to the reader of
// format 1, whose messages stay as they were.
func hunterFormat2(text []byte) bool {
	var probe struct {
		Format json.RawMessage `json:"format"`
	}
	return json.Unmarshal(text, &probe) == nil && string(bytes.TrimSpace(probe.Format)) == "2"
}

// parseHunterRotation reads format 2 strictly, without looking at the tables.
func parseHunterRotation(text []byte) HunterEventParse {
	fail := func(msg string) HunterEventParse { return HunterEventParse{Error: msg} }
	fields, why := strictObject("frontier_hunter.json", text, kMaxHunterEventBytes, HunterRotationKeys())
	if why != "" {
		return fail(why)
	}
	raw, ok := fields["rotation"]
	if !ok {
		return fail("rotation is missing: list the ids of the Frontier Hunter events in the order they run.")
	}
	var numbers []json.RawMessage
	if err := json.Unmarshal(raw, &numbers); err != nil {
		return fail("rotation must be a list of event ids (whole numbers above 0).")
	}
	if n := len(numbers); n < HunterRotationMin || n > HunterRotationMax {
		return fail("rotation holds " + strconv.Itoa(HunterRotationMin) + " to " + strconv.Itoa(HunterRotationMax) +
			" events; for a single one, use format 1.")
	}
	p := HunterEventParse{Weeks: 1}
	seen := map[int32]bool{}
	for _, n := range numbers {
		text := string(bytes.TrimSpace(n))
		id, whole := fromCharsInt32Whole(text)
		if !whole || id <= 0 || strconv.Itoa(int(id)) != text {
			return fail("rotation must be a list of event ids (whole numbers above 0).")
		}
		if seen[id] {
			return fail("event " + text + " is listed twice in rotation.")
		}
		seen[id] = true
		p.Rotation = append(p.Rotation, id)
	}
	if raw, ok := fields["weeks"]; ok {
		w, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 64)
		if err != nil || w < 1 || w > HunterWeeksMax {
			return fail("weeks must be a whole number from 1 to " + strconv.Itoa(HunterWeeksMax) + ".")
		}
		p.Weeks = w
	}
	raw, ok = fields["first_week"]
	if !ok {
		return fail("first_week is missing: the game week in which the first event of rotation runs.")
	}
	first, err := strconv.ParseInt(string(bytes.TrimSpace(raw)), 10, 64)
	if err != nil || first < 0 {
		return fail("first_week must be a game week number (a whole number, 0 or more).")
	}
	p.FirstWeek, p.Event = first, p.Rotation[0]
	return p
}

// GetHunterRotation returns the rotation that the last startup put in service (extension X30);
// no events: a single event, or none.
func GetHunterRotation() (events []int32, weeks, firstWeek int64) {
	hunterEventState.Lock()
	defer hunterEventState.Unlock()
	return append([]int32(nil), hunterEventState.rotation...), hunterEventState.weeks, hunterEventState.firstWeek
}

// hunterRotationHook is the cache hook (cache.ForgeHooks.HunterRotation).
func hunterRotationHook() (events []int32, weeks, firstWeek int64) { return GetHunterRotation() }
