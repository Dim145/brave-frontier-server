package forge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
)

// hunterQuestRows returns the quests of the hunterSource events.
func hunterQuestRows() ([]packets.ChallengeMisMst, error) {
	return []packets.ChallengeMisMst{{ID: 60, MissionID: 5001}, {ID: 60, MissionID: 5002}, {ID: 61, MissionID: 5001},
		{ID: 63, MissionID: 5003}, {ID: 63, MissionID: 5004}, {ID: 64, MissionID: 5001}, {ID: 65, MissionID: 5006},
		{ID: 65, MissionID: 5001}, {ID: 97, MissionID: 5007}}, nil
}

// hunterMissionRows returns mission_mst, the missions of each dungeon. Dungeon 904 has none;
// 905 has only mission 5006.
func hunterMissionRows() ([]packets.MissionMst, error) {
	return []packets.MissionMst{{ID: 5001, DungeonID: 900}, {ID: 5002, DungeonID: 900}, {ID: 5005, DungeonID: 902},
		{ID: 5003, DungeonID: 903}, {ID: 5004, DungeonID: 903}, {ID: 5006, DungeonID: 905}, {ID: 5007, DungeonID: 997}}, nil
}

// hunterSource: event 60 is complete (dungeon, two quests of that dungeon, archived); 61 has
// no dungeon, 62 no quest, quest 5004 of 63 has no battle, the dungeon of 64 has no mission,
// and quest 5001 of 65 is a mission of another dungeon. 97 is the last row, the one the
// server serves without a file.
func hunterSource() HunterEventSource {
	return HunterEventSource{
		Events: []packets.ChallengeMst{{ID: 60, DungeonID: 900}, {ID: 61}, {ID: 62, DungeonID: 902}, {ID: 63, DungeonID: 903},
			{ID: 64, DungeonID: 904}, {ID: 65, DungeonID: 905}, {ID: 97, DungeonID: 997}},
		Quests:   hunterQuestRows,
		Missions: DungeonMissions(hunterMissionRows),
		Archived: func(id int32) (bool, error) { return id != 5004, nil },
	}
}

// TestParseHunterEvent checks the strict reading of server/frontier_hunter.json (extension
// X7), without the tables.
func TestParseHunterEvent(t *testing.T) {
	for _, text := range []string{`{"format": 1, "event": 60}`, "{\n  \"event\": 60,\n  \"format\": 1\n}\n", ` {"format":1,"event":60} `} {
		if p := ParseHunterEvent([]byte(text)); p.Event != 60 || p.Error != "" {
			t.Errorf("%s: %+v", text, p)
		}
	}
	const wanted = "event must be the id of a Frontier Hunter event"
	for _, c := range []struct{ text, want string }{
		{``, "does not read"},
		{`{`, "does not read"},
		{`{"format": 1, "event": 60`, "does not read"},
		{`{"format": 1, "event": 60,}`, "does not read"},
		{`{"format": 1, "event": }`, "does not read"},
		{`[]`, "must be a single JSON object"},
		{`60`, "must be a single JSON object"},
		{`null`, "must be a single JSON object"},
		{`{"format": 1, "event": 60} {}`, "must be a single JSON object"},
		{`{"format": 1, "event": 60} x`, "must be a single JSON object"},
		// Unknown or missing format.
		{`{}`, hunterFormatWanted},
		{`{"event": 60}`, hunterFormatWanted},
		{`{"format": 2, "event": 60}`, "unknown field \"event\"; the fields read are format, rotation, weeks, first_week."},
		{`{"format": 0, "event": 60}`, hunterFormatWanted},
		{`{"format": 1.0, "event": 60}`, hunterFormatWanted},
		{`{"format": "1", "event": 60}`, hunterFormatWanted},
		{`{"format": null, "event": 60}`, hunterFormatWanted},
		{`{"format": true, "event": 60}`, hunterFormatWanted},
		// Unknown field, or field given twice.
		{`{"format": 1, "event": 60, "nope": 1}`, `unknown field "nope"`},
		{`{"format": 1, "events": 60}`, `unknown field "events"`},
		{`{"format": 1, "Event": 60}`, `unknown field "Event"`},
		{`{"format": 1, "event": 60, "comment": "Monday"}`, `unknown field "comment"`},
		{`{"format": 1, "event": 60, "event": 61}`, "event is given twice."},
		{`{"format": 1, "format": 1, "event": 60}`, "format is given twice."},
		// Missing value, or one that is not an id.
		{`{"format": 1}`, "event is missing"},
		{`{"format": 1, "event": null}`, wanted},
		{`{"format": 1, "event": "60"}`, wanted},
		{`{"format": 1, "event": [60]}`, wanted},
		{`{"format": 1, "event": {"id": 60}}`, wanted},
		{`{"format": 1, "event": true}`, wanted},
		{`{"format": 1, "event": 0}`, wanted},
		{`{"format": 1, "event": -60}`, wanted},
		{`{"format": 1, "event": 60.0}`, wanted},
		{`{"format": 1, "event": 60.5}`, wanted},
		{`{"format": 1, "event": 6e1}`, wanted},
		{`{"format": 1, "event": 2147483648}`, wanted},
	} {
		if p := ParseHunterEvent([]byte(c.text)); p.Event != 0 || !strings.Contains(p.Error, c.want) {
			t.Errorf("%s: %q, want %q (taken: %d)", c.text, p.Error, c.want, p.Event)
		}
	}
}

// TestValidateHunterEvent checks the rejections that depend on the tables. The event must be
// in challenge_mst, have a dungeon that has missions, at least one quest, and each quest must
// be a mission of that dungeon and have an archived battle. Otherwise the hall would open
// without allowing anything (the permits are the dungeon's missions).
func TestValidateHunterEvent(t *testing.T) {
	src := hunterSource()
	file := func(id string) []byte { return []byte(`{"format": 1, "event": ` + id + `}`) }
	for _, id := range []string{"60", "97"} {
		if p := ValidateHunterEvent(file(id), src); p.Error != "" || p.Event == 0 {
			t.Errorf("event %s rejected: %q", id, p.Error)
		}
	}
	for _, c := range []struct{ id, want string }{
		{"59", "Event 59 is not in challenge_mst."},
		{"61", "Event 61 has no dungeon."},
		{"62", "Event 62 has no quest in chlng_mission_mst."},
		{"63", "Quest mission 5004 of event 63 has no battle in the mission archive."},
		{"64", "Dungeon 904 of event 64 has no mission in mission_mst."},
		{"65", "Quest mission 5001 of event 65 is not a mission of dungeon 905 in mission_mst."},
	} {
		if p := ValidateHunterEvent(file(c.id), src); p.Event != 0 || p.Error != c.want {
			t.Errorf("event %s: %q, want %q (taken: %d)", c.id, p.Error, c.want, p.Event)
		}
		if why := HunterEventRefusal(src, int32(mustAtoi(t, c.id))); why != c.want {
			t.Errorf("HunterEventRefusal(%s): %q", c.id, why)
		}
	}
	// The shape comes before the tables; a file that is too big is not read.
	if p := ValidateHunterEvent([]byte(`{"format": 3, "event": 59}`), src); p.Error != hunterFormatWanted {
		t.Errorf("format: %q", p.Error)
	}
	big := `{"format": 1, "event": 60` + strings.Repeat(" ", 5000) + `}`
	if p := ValidateHunterEvent([]byte(big), src); p.Event != 0 || !strings.Contains(p.Error, "at most 4 KiB") {
		t.Errorf("file too large: %+v", p)
	}
	// An unreadable table or archive rejects the file; the rejection is a sentence, with its
	// period (another sentence follows it in the log and on the status page).
	broken := hunterSource()
	broken.Quests = func() ([]packets.ChallengeMisMst, error) { return nil, errors.New("boom") }
	if p := ValidateHunterEvent(file("60"), broken); p.Event != 0 || p.Error != "The quests of event 60 (chlng_mission_mst) could not be read: boom." {
		t.Errorf("unreadable quests: %+v", p)
	}
	broken = hunterSource()
	broken.Missions = DungeonMissions(func() ([]packets.MissionMst, error) { return nil, errors.New("boom") })
	if p := ValidateHunterEvent(file("60"), broken); p.Event != 0 || p.Error != "The missions of dungeon 900 (mission_mst) could not be read: boom." {
		t.Errorf("unreadable missions: %+v", p)
	}
	broken = hunterSource()
	broken.Archived = func(int32) (bool, error) { return false, errors.New("no archive") }
	if p := ValidateHunterEvent(file("60"), broken); p.Event != 0 || p.Error != "The mission archive could not be read: no archive." {
		t.Errorf("unreadable archive: %+v", p)
	}
	// With no quests to consult (Quests nil), only the id and the dungeon count; without
	// missions (Missions nil), neither the dungeon nor the quests' membership are validated.
	if p := ValidateHunterEvent(file("62"), HunterEventSource{Events: src.Events}); p.Event != 62 {
		t.Errorf("Quests nil: %+v", p)
	}
	loose := hunterSource()
	loose.Missions = nil
	for _, id := range []string{"64", "65"} {
		if p := ValidateHunterEvent(file(id), loose); p.Error != "" {
			t.Errorf("Missions nil, event %s: %+v", id, p)
		}
	}
	// An id carried by two rows: the last one is validated, as the cache chooses it.
	twice := hunterSource()
	twice.Events = append(twice.Events, packets.ChallengeMst{ID: 60})
	if p := ValidateHunterEvent(file("60"), twice); p.Error != "Event 60 has no dungeon." {
		t.Errorf("duplicate id: %+v", p)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			t.Fatalf("%q is not a number", s)
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

// TestMissionArchiveIDs checks the ids of mission.json, collected without decoding battles.
func TestMissionArchiveIDs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mission.json")
	writeFile(t, path, `[
 {"id": 5001, "name": "A", "stages": [{"battle_monsters": [{"id": 9, "name": "x"}]}]},
 {"name": "no id"},
 {"id": 5002, "stages": []}
]`)
	ids, err := MissionArchiveIDs(dir)
	if err != nil || len(ids) != 2 || !ids[5001] || !ids[5002] || ids[9] {
		t.Fatalf("ids %v, error %v", ids, err)
	}
	if _, err := MissionArchiveIDs(""); err == nil {
		t.Error("archive_root empty: no error")
	}
	if _, err := MissionArchiveIDs(filepath.Join(dir, "absent")); err == nil {
		t.Error("archive missing: no error")
	}
	for _, text := range []string{`{"id": 1}`, `[{"id": 1}, `, `[{"id": "x"}]`, ``} {
		writeFile(t, path, text)
		if ids, err := MissionArchiveIDs(dir); err == nil {
			t.Errorf("%q: read without error (%v)", text, ids)
		}
	}
}

// TestLoadHunterEventAtBoot: without a root or without a file, nothing (no outcome, no log,
// no reading of the quests, of mission_mst or of the archive); a rejected file applies
// nothing and says why; a taken file returns its event to the cache.
func TestLoadHunterEventAtBoot(t *testing.T) {
	prev := BalanceRoot()
	logs := &cachetest.Logs{}
	SetLogger(logs.Logger())
	t.Cleanup(func() {
		SetBalanceRoot(prev)
		SetLogger(quietLog)
		LoadHunterEventAtBoot(HunterEventSource{})
	})
	archive := t.TempDir()
	writeFile(t, filepath.Join(archive, "mission.json"), `[{"id": 5001}, {"id": 5002}, {"id": 5003}, {"id": 5006}, {"id": 5007}]`)
	questReads, missionReads := 0, 0
	tables := func(archiveDir string) cache.HunterEventTables {
		return cache.HunterEventTables{Events: hunterSource().Events, ArchiveDir: archiveDir,
			Quests:   func() ([]packets.ChallengeMisMst, error) { questReads++; return hunterQuestRows() },
			Missions: func() ([]packets.MissionMst, error) { missionReads++; return hunterMissionRows() }}
	}
	hook := CacheHooks().HunterEvent
	if hook == nil {
		t.Fatal("CacheHooks: no HunterEvent hook")
	}

	SetBalanceRoot("")
	if id, ok := hook(tables(archive)); ok || id != 0 || GetHunterEventStatus() != (HunterEventStatus{}) {
		t.Fatalf("no root: %d %v %+v", id, ok, GetHunterEventStatus())
	}
	root := t.TempDir()
	SetBalanceRoot(root)
	if id, ok := hook(tables(archive)); ok || id != 0 || GetHunterEventStatus() != (HunterEventStatus{}) {
		t.Fatalf("no file: %d %v %+v", id, ok, GetHunterEventStatus())
	}
	if questReads != 0 || missionReads != 0 || len(logs.Messages()) != 0 {
		t.Fatalf("without file: %d read(s) of the quests, %d of mission_mst, log %q", questReads, missionReads, logs.Messages())
	}

	path := filepath.Join(root, "server", "frontier_hunter.json")
	refused := func(label, text, archiveDir, want string) {
		t.Helper()
		writeFile(t, path, text)
		before := len(logs.Messages())
		if id, ok := hook(tables(archiveDir)); ok || id != 0 {
			t.Fatalf("%s: taken (%d)", label, id)
		}
		st := GetHunterEventStatus()
		if !st.Present || st.Applied || st.Event != 0 || st.Sha256 != Sha256Hex([]byte(text)) || st.Error != want {
			t.Fatalf("%s: summary %+v, want %q", label, st, want)
		}
		msgs := logs.Messages()[before:]
		if len(msgs) != 1 || msgs[0] != "forge: frontier_hunter.json REJECTED: "+want+
			" The last challenge_mst row (event 97) stays the running Frontier Hunter event" {
			t.Fatalf("%s: log %q", label, msgs)
		}
	}
	// A missing event: rejected without reading the quests, mission_mst or the archive.
	refused("absent", `{"format": 1, "event": 59}`, filepath.Join(archive, "nowhere"), "Event 59 is not in challenge_mst.")
	if questReads != 0 || missionReads != 0 {
		t.Fatalf("event missing: %d read(s) of the quests, %d of mission_mst", questReads, missionReads)
	}
	refused("unknown field", `{"format": 1, "event": 60, "nope": true}`, archive, `unknown field "nope"; only format and event are read.`)
	refused("no dungeon", `{"format": 1, "event": 61}`, archive, "Event 61 has no dungeon.")
	refused("no quest", `{"format": 1, "event": 62}`, archive, "Event 62 has no quest in chlng_mission_mst.")
	refused("no battle", `{"format": 1, "event": 63}`, archive, "Quest mission 5004 of event 63 has no battle in the mission archive.")
	// A hall that would open unplayable: the dungeon without a mission, another dungeon's quest.
	refused("dungeon without a mission", `{"format": 1, "event": 64}`, archive, "Dungeon 904 of event 64 has no mission in mission_mst.")
	refused("quest outside the dungeon", `{"format": 1, "event": 65}`, archive, "Quest mission 5001 of event 65 is not a mission of dungeon 905 in mission_mst.")
	if missionReads == 0 {
		t.Fatal("mission_mst was not read to validate the dungeon")
	}
	writeFile(t, path, `{"format": 1, "event": 60}`)
	if id, ok := hook(tables(filepath.Join(archive, "nowhere"))); ok || id != 0 ||
		!strings.HasPrefix(GetHunterEventStatus().Error, "The mission archive could not be read: ") {
		t.Fatalf("archive missing: %d %v %+v", id, ok, GetHunterEventStatus())
	}
	// A rejection quoting an error ends with its period: the log does not glue two sentences.
	refused("archive_root empty", `{"format": 1, "event": 60}`, "", "The mission archive could not be read: archive_root is empty.")

	// Taken: the event is returned to the cache, the outcome and the log say so.
	before := len(logs.Messages())
	id, ok := hook(tables(archive))
	if !ok || id != 60 {
		t.Fatalf("valid file: %d %v %+v", id, ok, GetHunterEventStatus())
	}
	if st := GetHunterEventStatus(); !st.Present || !st.Applied || st.Event != 60 || st.Error != "" || st.Sha256 == "" {
		t.Fatalf("status: %+v", st)
	}
	if msgs := logs.Messages()[before:]; len(msgs) != 1 || msgs[0] != "forge: frontier_hunter.json taken: Frontier Hunter event 60 is the running event" {
		t.Fatalf("log: %q", msgs)
	}
	// The file removed: the next startup no longer applies anything.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if id, ok := hook(tables(archive)); ok || id != 0 || GetHunterEventStatus() != (HunterEventStatus{}) {
		t.Fatalf("file removed: %d %v %+v", id, ok, GetHunterEventStatus())
	}
}
