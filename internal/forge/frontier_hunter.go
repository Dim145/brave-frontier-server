package forge

// Extension X7 (docs/intended-deviations.md, docs/web/challenges.md): the Frontier Hunter event in
// service, chosen by <balance_root>/server/frontier_hunter.json. The C++ server has no such
// file: it keeps the LAST row of challenge_mst open. Without the file, nothing is read,
// nothing is logged, and the last row stays in service, as before.
//
//	{"format": 1, "event": 60}
//
// The file is read once, at startup, when the cache chooses the challenge_mst row it keeps
// open (cache.loadInitialize); a rejected file applies nothing. Strict reading: both fields
// and nothing else, 4 KiB at most. The event must be in challenge_mst (after merge), have a
// dungeon that has missions in mission_mst (after merge: the Frontier Hunter permits are the
// missions of that dungeon, cache.indexMissions) and at least one quest (chlng_mission_mst,
// after merge); each quest must be a mission of that dungeon and have a battle in the
// image's archive (mission.json). A handmade battle (server/missions) does not count: it is
// reloaded live and can disappear while the server runs.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

const kMaxHunterEventBytes = 4 << 10

// HunterEventParse is the verdict on a frontier_hunter.json; Event 0: the file is rejected
// (Error).
type HunterEventParse struct {
	Event int32
	Error string
	// Rotation, Weeks, FirstWeek: format 2, the events in turn (extension X30,
	// frontier_hunter_rotation.go); Event is then the first one.
	Rotation  []int32
	Weeks     int64
	FirstWeek int64
}

// HunterEventSource holds the tables where the reader looks for the requested event, as
// startup reads them.
type HunterEventSource struct {
	// Events: challenge_mst after merge, in its order.
	Events []packets.ChallengeMst
	// Quests: chlng_mission_mst after merge; nil: neither the quests nor their battles are
	// checked. Called at each check: it is up to the caller to keep its read.
	Quests func() ([]packets.ChallengeMisMst, error)
	// Missions: the missions that mission_mst (after merge) places in this dungeon, the ones
	// the Frontier Hunter allows playing (cache.indexMissions); nil: neither the dungeon's
	// missions nor the quests' membership are checked.
	Missions func(dungeonID int32) (map[int32]bool, error)
	// Archived: the mission has a battle in the image's archive; nil: battles are not
	// checked.
	Archived func(missionID int32) (bool, error)
}

// HunterEventStatus is what startup did with frontier_hunter.json.
type HunterEventStatus struct {
	Present bool // the file existed at startup
	Applied bool // the requested event is in service
	Sha256  string
	Error   string
	Event   int32 // the event the file put in service (0: rejected)
	// Rotation: the file put a rotation in service (format 2, extension X30;
	// GetHunterRotation).
	Rotation bool
}

var hunterEventState struct {
	sync.Mutex
	status HunterEventStatus
	// rotation, weeks, firstWeek: the rotation in service (extension X30).
	rotation         []int32
	weeks, firstWeek int64
}

// GetHunterEventStatus returns the outcome of frontier_hunter.json at the last startup.
func GetHunterEventStatus() HunterEventStatus {
	hunterEventState.Lock()
	defer hunterEventState.Unlock()
	return hunterEventState.status
}

// hunterFormatWanted: format 1 names one event, format 2 a rotation (extension X30).
const hunterFormatWanted = "format must be 1 (one event) or 2 (a rotation)."

const hunterEventIDWanted = "event must be the id of a Frontier Hunter event (a whole number above 0)."

// ParseHunterEvent reads a frontier_hunter.json strictly, without looking at the tables: a
// single object, "format" at 1 and "event", a positive integer id. Unknown field or field
// given twice, unknown format, missing value or value of another type: rejected.
func ParseHunterEvent(text []byte) HunterEventParse {
	if hunterFormat2(text) {
		return parseHunterRotation(text) // extension X30
	}
	fail := func(msg string) HunterEventParse { return HunterEventParse{Error: msg} }
	unread := func(err error) HunterEventParse {
		return fail("frontier_hunter.json does not read: " + err.Error() + ".")
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return unread(err)
	}
	if tok != json.Delim('{') {
		return fail("frontier_hunter.json must be a single JSON object.")
	}
	fields := map[string]json.Number{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return unread(err)
		}
		key, _ := tok.(string)
		if key != "format" && key != "event" {
			return fail("unknown field " + strconv.Quote(key) + "; only format and event are read.")
		}
		if _, twice := fields[key]; twice {
			return fail(key + " is given twice.")
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			return unread(err)
		}
		n, isNumber := value.(json.Number)
		switch {
		case isNumber:
			fields[key] = n
		case key == "format":
			return fail(hunterFormatWanted)
		default:
			return fail(hunterEventIDWanted)
		}
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return unread(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail("frontier_hunter.json must be a single JSON object.")
	}
	if n, ok := fields["format"]; !ok || n.String() != "1" {
		return fail(hunterFormatWanted)
	}
	n, ok := fields["event"]
	if !ok {
		return fail("event is missing: name the id of the Frontier Hunter event to run.")
	}
	id, whole := fromCharsInt32Whole(n.String())
	if !whole || id <= 0 || strconv.Itoa(int(id)) != n.String() {
		return fail(hunterEventIDWanted)
	}
	return HunterEventParse{Event: id}
}

// HunterEventRefusal says why the server would not put event event in service ("": it would
// take it). Missing from challenge_mst, without a dungeon, dungeon without a mission in
// mission_mst, without a quest, or a quest outside that dungeon or without a battle in the
// archive. Without the dungeon's missions, the game would allow no quest (PermitPlace): the
// hall would open, unplayable.
func HunterEventRefusal(src HunterEventSource, event int32) string {
	name := strconv.Itoa(int(event))
	var row *packets.ChallengeMst
	for i := range src.Events {
		if int32(src.Events[i].ID) == event {
			row = &src.Events[i]
		}
	}
	if row == nil {
		return "Event " + name + " is not in challenge_mst."
	}
	if row.DungeonID == 0 {
		return "Event " + name + " has no dungeon."
	}
	dungeon := strconv.Itoa(int(row.DungeonID))
	var permitted map[int32]bool
	if src.Missions != nil {
		var err error
		if permitted, err = src.Missions(int32(row.DungeonID)); err != nil {
			return sentence("The missions of dungeon " + dungeon + " (mission_mst) could not be read: " + err.Error())
		}
		if len(permitted) == 0 {
			return "Dungeon " + dungeon + " of event " + name + " has no mission in mission_mst."
		}
	}
	if src.Quests == nil {
		return ""
	}
	quests, err := src.Quests()
	if err != nil {
		return sentence("The quests of event " + name + " (chlng_mission_mst) could not be read: " + err.Error())
	}
	found := 0
	for i := range quests {
		if int32(quests[i].ID) != event {
			continue
		}
		found++
		mission := int32(quests[i].MissionID)
		if src.Missions != nil && !permitted[mission] {
			return "Quest mission " + strconv.Itoa(int(mission)) + " of event " + name + " is not a mission of dungeon " + dungeon + " in mission_mst."
		}
		if src.Archived == nil {
			continue
		}
		archived, err := src.Archived(mission)
		if err != nil {
			return sentence("The mission archive could not be read: " + err.Error())
		}
		if !archived {
			return "Quest mission " + strconv.Itoa(int(mission)) + " of event " + name + " has no battle in the mission archive."
		}
	}
	if found == 0 {
		return "Event " + name + " has no quest in chlng_mission_mst."
	}
	return ""
}

// sentence returns text ending with a period, so that a rejection quoting an error reads as a
// sentence where another one follows it (startup log, overlay status).
func sentence(text string) string {
	if text == "" || strings.HasSuffix(text, ".") {
		return text
	}
	return text + "."
}

// DungeonMissions returns the Missions source of a reader, over mission_mst as load returns
// it: the dungeon → missions index that cache.indexMissions builds. The table is read only on
// the first request, once.
func DungeonMissions(load func() ([]packets.MissionMst, error)) func(dungeonID int32) (map[int32]bool, error) {
	var byDungeon map[int32]map[int32]bool
	var loadErr error
	loaded := false
	return func(dungeonID int32) (map[int32]bool, error) {
		if !loaded {
			loaded = true
			rows, err := load()
			if loadErr = err; err == nil {
				byDungeon = map[int32]map[int32]bool{}
				for i := range rows {
					dungeon := int32(rows[i].DungeonID)
					if byDungeon[dungeon] == nil {
						byDungeon[dungeon] = map[int32]bool{}
					}
					byDungeon[dungeon][int32(rows[i].ID)] = true
				}
			}
		}
		return byDungeon[dungeonID], loadErr
	}
}

// ValidateHunterEvent returns the verdict frontier_hunter.json would get at startup on these
// bytes (LoadHunterEventAtBoot), reading nothing other than src and recording nothing.
func ValidateHunterEvent(b []byte, src HunterEventSource) HunterEventParse {
	if len(b) > kMaxHunterEventBytes {
		return HunterEventParse{Error: "frontier_hunter.json is " + strconv.Itoa(len(b)) + " bytes; at most 4 KiB is read."}
	}
	p := ParseHunterEvent(b)
	if p.Event == 0 {
		return p
	}
	ids := []int32{p.Event}
	if len(p.Rotation) > 0 {
		ids = p.Rotation
	}
	for _, id := range ids {
		if why := HunterEventRefusal(src, id); why != "" {
			return HunterEventParse{Error: why}
		}
	}
	return p
}

// MissionArchiveIDs returns the missions that have a battle in the image's archive
// (<archive_root>/mission.json), read without decoding the battles. At startup, the cache
// chooses the event before the archive is loaded: its ids are collected here.
func MissionArchiveIDs(archiveDir string) (map[uint32]bool, error) {
	if archiveDir == "" {
		return nil, errors.New("archive_root is empty")
	}
	f, err := storage.Open(util.JoinRoot(archiveDir, "mission.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('[') {
		return nil, errors.New("mission.json is not a list of mission records")
	}
	ids := map[uint32]bool{}
	for dec.More() {
		var record struct {
			ID *uint32 `json:"id"`
		}
		if err := dec.Decode(&record); err != nil {
			return nil, err
		}
		if record.ID != nil {
			ids[*record.ID] = true
		}
	}
	return ids, nil
}

// LoadHunterEventAtBoot reads <balance_root>/server/frontier_hunter.json, once, at startup,
// and records the outcome. False without a root, without a file, or for a rejected file:
// the last row of challenge_mst then stays in service. Without a file, nothing is logged.
func LoadHunterEventAtBoot(src HunterEventSource) (int32, bool) {
	var status HunterEventStatus
	var rotation []int32
	var weeks, firstWeek int64
	defer func() {
		hunterEventState.Lock()
		hunterEventState.status = status
		hunterEventState.rotation, hunterEventState.weeks, hunterEventState.firstWeek = rotation, weeks, firstWeek
		hunterEventState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return 0, false
	}
	path := filepath.Join(root, "server", "frontier_hunter.json")
	if !isRegularFile(path) {
		return 0, false
	}
	status.Present = true
	keeps := "The last challenge_mst row stays the running Frontier Hunter event"
	if n := len(src.Events); n > 0 {
		keeps = "The last challenge_mst row (event " + strconv.Itoa(int(src.Events[n-1].ID)) + ") stays the running Frontier Hunter event"
	}
	b, err := storage.ReadFile(path)
	if err != nil {
		status.Error = sentence("The file could not be read: " + err.Error())
		logger().Warn("forge: frontier_hunter.json REJECTED: " + status.Error + " " + keeps)
		return 0, false
	}
	status.Sha256 = Sha256Hex(b)
	p := ValidateHunterEvent(b, src)
	if p.Event == 0 {
		status.Error = p.Error
		logger().Warn("forge: frontier_hunter.json REJECTED: " + p.Error + " " + keeps)
		return 0, false
	}
	status.Applied, status.Event = true, p.Event
	if len(p.Rotation) > 0 {
		status.Rotation = true
		rotation, weeks, firstWeek = p.Rotation, p.Weeks, p.FirstWeek
		logger().Info("forge: frontier_hunter.json taken: Frontier Hunter rotation of " + strconv.Itoa(len(p.Rotation)) +
			" events, " + strconv.FormatInt(p.Weeks, 10) + " week(s) each, event " + strconv.Itoa(int(p.Event)) +
			" in game week " + strconv.FormatInt(p.FirstWeek, 10))
		return p.Event, true
	}
	logger().Info("forge: frontier_hunter.json taken: Frontier Hunter event " + strconv.Itoa(int(p.Event)) + " is the running event")
	return p.Event, true
}

// hunterEventHook is the cache hook (cache.ForgeHooks.HunterEvent). mission_mst and the
// mission archive are read only if the file exists and names an event that has a dungeon,
// then quests.
func hunterEventHook(t cache.HunterEventTables) (int32, bool) {
	var ids map[uint32]bool
	var idsErr error
	scanned := false
	src := HunterEventSource{Events: t.Events, Quests: t.Quests,
		Archived: func(missionID int32) (bool, error) {
			if !scanned {
				ids, idsErr = MissionArchiveIDs(t.ArchiveDir)
				scanned = true
			}
			return missionID > 0 && ids[uint32(missionID)], idsErr
		}}
	if t.Missions != nil {
		src.Missions = DungeonMissions(t.Missions)
	}
	return LoadHunterEventAtBoot(src)
}
