package overlay

// server/frontier_hunter.json as seen by the admin (batch W13, extension X7:
// docs/intended-deviations.md, docs/web/challenges.md): the Frontier Hunter event that the server
// puts in service in place of the last row of challenge_mst. The server reads the file at
// startup (forge.LoadHunterEventAtBoot); the dry-run verdict is that of its reader
// (forge.ValidateHunterEvent), on the tables of the next startup: the image's challenge_mst,
// chlng_mission_mst and mission_mst merged with their overrides from the proposed state,
// and the fights of mission.json.

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// PathHunterEvent: the file of the Frontier Hunter event in service; KindHunterEvent: its
// kind.
const (
	PathHunterEvent = "server/frontier_hunter.json"
	KindHunterEvent = "frontier_hunter"
)

// The kind is declared in the registry (kinds), together with the Vortex one.
func init() { domainEffects = append(domainEffects, hunterEventDomainEffects) }

// hunterEventFile is frontier_hunter.json as it is written.
type hunterEventFile struct {
	Format int   `json:"format"`
	Event  int32 `json:"event"`
}

// hunterRotationFile is format 2, the events in turn (extension X30).
type hunterRotationFile struct {
	Format    int     `json:"format"`
	Rotation  []int32 `json:"rotation"`
	Weeks     int64   `json:"weeks"`
	FirstWeek int64   `json:"first_week"`
}

// missionArchiveIDs returns the missions that have a fight in the image's mission.json, as
// the startup collects them (forge.MissionArchiveIDs).
func (s *Service) missionArchiveIDs() (map[uint32]bool, error) {
	v, err := s.bases.get("missionIDs", filepath.Join(s.cfg.ArchiveRoot, "mission.json"), func() (any, error) {
		return forge.MissionArchiveIDs(s.cfg.ArchiveRoot)
	})
	ids, _ := v.(map[uint32]bool)
	return ids, err
}

// missionArchive returns these ids, collected once per state (one Stat of mission.json, not
// one per quest).
func (e *env) missionArchive() (map[uint32]bool, error) {
	type read struct {
		ids map[uint32]bool
		err error
	}
	r := memo(e, "missionIDs", func() read {
		ids, err := e.s.missionArchiveIDs()
		return read{ids, err}
	})
	return r.ids, r.err
}

// hunterEvents returns challenge_mst at the next startup (the one in service if the image
// cannot be read).
func (e *env) hunterEvents() []packets.ChallengeMst {
	return memo(e, "hunterEvents", func() []packets.ChallengeMst {
		rows, ok := mergedRows[packets.ChallengeMst](e, "challenge_mst.json")
		if c := cache.Instance(); !ok && c != nil {
			rows = c.InitializeResp().Challenge
		}
		return rows
	})
}

// hunterQuests returns chlng_mission_mst at the next startup (the one in service if the
// image cannot be read).
func (e *env) hunterQuests() []packets.ChallengeMisMst {
	return memo(e, "hunterQuests", func() []packets.ChallengeMisMst {
		rows, ok := mergedRows[packets.ChallengeMisMst](e, "chlng_mission_mst.json")
		if c := cache.Instance(); !ok && c != nil {
			rows = c.InitializeResp().ChallengeMis
		}
		return rows
	})
}

// hunterDungeons returns the missions of each dungeon in mission_mst at the next startup, as
// cache.indexMissions sorts them (the index in service if the image cannot be read). They
// are the Frontier Hunter permits: a quest outside its event's dungeon cannot be
// played.
func (e *env) hunterDungeons() map[int32]map[int32]bool {
	return memo(e, "hunterDungeons", func() map[int32]map[int32]bool {
		index := func(rows []packets.MissionMst) map[int32]map[int32]bool {
			out := map[int32]map[int32]bool{}
			for i := range rows {
				dungeon := int32(rows[i].DungeonID)
				if out[dungeon] == nil {
					out[dungeon] = map[int32]bool{}
				}
				out[dungeon][int32(rows[i].ID)] = true
			}
			return out
		}
		if e.readOpt(PathMissionMst) != nil {
			if rows, ok := mergedRows[packets.MissionMst](e, missionMstTable); ok {
				return index(rows)
			}
		} else {
			// Without override: the index of the image's table (3 MiB), kept as long as it does
			// not change.
			v, err := e.s.bases.get("missionDungeons", filepath.Join(e.s.cfg.MstRoot, missionMstTable), func() (any, error) {
				base, err := e.s.mstBase(missionMstTable)
				if err != nil {
					return nil, err
				}
				rows, err := util.DecodeJSONWrapped[packets.MissionMst](base, mstTables[missionMstTable].Wrapper)
				if err != nil {
					return nil, err
				}
				return index(rows), nil
			})
			if byDungeon, ok := v.(map[int32]map[int32]bool); ok && err == nil {
				return byDungeon
			}
		}
		out := map[int32]map[int32]bool{}
		if c := cache.Instance(); c != nil {
			served := c.MissionsByDungeon()
			for _, dungeon := range served.Keys() {
				ids, _ := served.Get(dungeon)
				out[dungeon] = map[int32]bool{}
				for _, id := range ids {
					out[dungeon][id] = true
				}
			}
		}
		return out
	})
}

// hunterSource returns what the frontier_hunter.json reader will consult at the next startup.
func (e *env) hunterSource() forge.HunterEventSource {
	return forge.HunterEventSource{
		Events:   e.hunterEvents(),
		Quests:   func() ([]packets.ChallengeMisMst, error) { return e.hunterQuests(), nil },
		Missions: func(dungeonID int32) (map[int32]bool, error) { return e.hunterDungeons()[dungeonID], nil },
		Archived: func(missionID int32) (bool, error) {
			ids, err := e.missionArchive()
			return missionID > 0 && ids[uint32(missionID)], err
		},
	}
}

// hunterEventVerdict returns the startup's verdict on these bytes.
func (e *env) hunterEventVerdict(data []byte) Verdict {
	p := forge.ValidateHunterEvent(data, e.hunterSource())
	if p.Event == 0 {
		return refused(p.Error)
	}
	if n := len(p.Rotation); n > 0 {
		return accepted(tr.M("rotation of %d events put in service, %d week(s) each", n, int(p.Weeks)))
	}
	return accepted(tr.M("event %d put in service", int(p.Event)))
}

// hunterEventNext returns the event the startup would put in service in this state (0:
// challenge_mst is empty), and whether it comes from the file.
func (e *env) hunterEventNext() (id int32, byFile bool) {
	if data := e.readOpt(PathHunterEvent); data != nil {
		if p := forge.ValidateHunterEvent(data, e.hunterSource()); p.Event != 0 {
			return p.Event, true
		}
	}
	if rows := e.hunterEvents(); len(rows) > 0 {
		return int32(rows[len(rows)-1].ID), false
	}
	return 0, false
}

// HunterEventRow is an event of challenge_mst as the next startup will read it.
type HunterEventRow struct {
	ID          int32
	Description string
	DungeonID   int32
	// Quests: the missions of its quests (chlng_mission_mst), in table order.
	Quests []int32
	// RankRewards: its rows of challenge_rank_reward_mst; Boards: its MVP boards.
	RankRewards int
	Boards      int
	// Refusal: what the frontier_hunter.json reader would object to it ("": it can be
	// chosen). Never computed with the overlay disabled: nothing can be chosen there.
	Refusal string
}

// HunterEventTable is the events of challenge_mst at the next startup, and the file.
type HunterEventTable struct {
	Rows []HunterEventRow
	// Last: the last row, the original event (the one the C++ server serves, and the
	// server without a file); 0: the table is empty.
	Last int32
	// Present: the file exists; SHA: its digest ("": absent); File: the event it
	// names (0: no file, or a file its reader cannot read).
	Present bool
	SHA     string
	File    int32
	// FileError: something is in place of the file and cannot be read (permissions,
	// directory); Present is true, SHA and File empty. The startup will not apply it; it is
	// removed by RemoveUnreadable.
	FileError string
	// Next: the event the next startup will put in service; ByFile: through the file
	// (otherwise the last row).
	Next   int32
	ByFile bool
	// Rotation, Weeks, FirstWeek: the events in turn that the file names (format 2,
	// extension X30); empty for a single event.
	Rotation  []int32
	Weeks     int64
	FirstWeek int64
}

// Row returns the event id of the table.
func (t *HunterEventTable) Row(id int32) (HunterEventRow, bool) {
	for i := len(t.Rows) - 1; i >= 0; i-- {
		if t.Rows[i].ID == id {
			return t.Rows[i], true
		}
	}
	return HunterEventRow{}, false
}

// HunterEvents returns the events the next startup will read, with what the
// frontier_hunter.json reader would say of each, and the file as it is written. Overlay
// disabled: the image's tables, without file or refusal (mission.json is not read). An
// unreadable file does not close the list: it is reported (FileError).
func (s *Service) HunterEvents() (HunterEventTable, error) {
	var t HunterEventTable
	e := s.newEnv(nil)
	data, present, err := e.read(PathHunterEvent)
	if err != nil {
		t.Present, t.FileError = true, err.Error()
	}
	src := e.hunterSource()
	quests := map[int32][]int32{}
	for _, q := range e.hunterQuests() {
		quests[int32(q.ID)] = append(quests[int32(q.ID)], int32(q.MissionID))
	}
	rewards, ok := mergedRows[packets.ChallengeRankRewardMst](e, rankRewardTable)
	boards, okBoards := mergedRows[packets.ChallengeMvpMst](e, "challenge_mvp_mst.json")
	if c := cache.Instance(); c != nil {
		if !ok {
			rewards = c.InitializeResp().ChallengeRankReward
		}
		if !okBoards {
			boards = c.InitializeResp().ChallengeMvp
		}
	}
	rewardCount, boardCount := map[int32]int{}, map[int32]int{}
	for i := range rewards {
		rewardCount[int32(rewards[i].FronhunID)]++
	}
	for i := range boards {
		boardCount[int32(boards[i].ID)]++
	}
	for _, row := range src.Events {
		id := int32(row.ID)
		r := HunterEventRow{ID: id, Description: row.Description, DungeonID: int32(row.DungeonID), Quests: quests[id],
			RankRewards: rewardCount[id], Boards: boardCount[id]}
		if s.Enabled() {
			r.Refusal = forge.HunterEventRefusal(src, id)
		}
		t.Rows = append(t.Rows, r)
		t.Last = id
	}
	if present {
		p := forge.ParseHunterEvent(data)
		t.Present, t.SHA, t.File = true, sha(data), p.Event
		t.Rotation, t.Weeks, t.FirstWeek = p.Rotation, p.Weeks, p.FirstWeek
	}
	t.Next, t.ByFile = e.hunterEventNext()
	return t, nil
}

// HunterEventServed returns the event id as the game serves it: its row, its quests, its rank
// rewards and its boards in the tables loaded at startup (those of Initialize), not in those
// of the next startup (HunterEvents). False if the server has not loaded this row.
func HunterEventServed(id int32) (HunterEventRow, bool) {
	c := cache.Instance()
	if c == nil || id == 0 {
		return HunterEventRow{}, false
	}
	init := c.InitializeResp()
	found := false
	row := HunterEventRow{ID: id}
	for i := range init.Challenge {
		if int32(init.Challenge[i].ID) == id {
			found = true
			row.Description, row.DungeonID = init.Challenge[i].Description, int32(init.Challenge[i].DungeonID)
		}
	}
	if !found {
		return HunterEventRow{}, false
	}
	for i := range init.ChallengeMis {
		if int32(init.ChallengeMis[i].ID) == id {
			row.Quests = append(row.Quests, int32(init.ChallengeMis[i].MissionID))
		}
	}
	for i := range init.ChallengeRankReward {
		if int32(init.ChallengeRankReward[i].FronhunID) == id {
			row.RankRewards++
		}
	}
	for i := range init.ChallengeMvp {
		if int32(init.ChallengeMvp[i].ID) == id {
			row.Boards++
		}
	}
	return row, true
}

// HunterEventChange returns the change that puts the event event in service; 0: the file is
// deleted, the last row of challenge_mst goes back in service.
func (s *Service) HunterEventChange(event int32, baseSHA string) (Change, error) {
	if event == 0 {
		return Change{Path: PathHunterEvent, Delete: true, BaseSHA: baseSHA}, nil
	}
	b, err := encodeJSON(hunterEventFile{Format: 1, Event: event})
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathHunterEvent, Content: b, BaseSHA: baseSHA}, nil
}

// HunterRotationChange returns the change that puts events in service in turn (extension X30):
// week firstWeek runs the first one, each period of weeks the next one.
func (s *Service) HunterRotationChange(events []int32, weeks, firstWeek int64, baseSHA string) (Change, error) {
	b, err := encodeJSON(hunterRotationFile{Format: 2, Rotation: events, Weeks: weeks, FirstWeek: firstWeek})
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathHunterEvent, Content: b, BaseSHA: baseSHA}, nil
}

// hunterRotationNext returns the rotation that the next startup will take (empty: none).
func (e *env) hunterRotationNext() forge.HunterEventParse {
	if data := e.readOpt(PathHunterEvent); data != nil {
		if p := forge.ValidateHunterEvent(data, e.hunterSource()); p.Event != 0 && len(p.Rotation) > 0 {
			return p
		}
	}
	return forge.HunterEventParse{}
}

// ---- Effects in the preview -------------------------------------------------------------

func hunterEventDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path != PathHunterEvent {
		return nil
	}
	return hunterEventEffects(cur, next)
}

// hunterEventEffects returns the event the next startup will put in service, before and
// after the change. A rejected file requests nothing.
func hunterEventEffects(cur, next *env) []i18n.Msg {
	label := func(e *env) i18n.Msg {
		if p := e.hunterRotationNext(); len(p.Rotation) > 0 {
			ids := make([]string, len(p.Rotation))
			for i, id := range p.Rotation {
				ids[i] = strconv.Itoa(int(id))
			}
			return tr.M("events %s in turn, %d week(s) each, the first one in game week %d", strings.Join(ids, ", "), int(p.Weeks), int(p.FirstWeek))
		}
		id, byFile := e.hunterEventNext()
		if id == 0 {
			return tr.N("none (challenge_mst is empty)")
		}
		text := tr.M("event %d", int(id))
		for _, row := range e.hunterEvents() {
			if int32(row.ID) == id && row.Description != "" {
				text = tr.M("event %d \"%s\"", int(id), clipTo(row.Description, 60))
			}
		}
		if byFile {
			return tr.M("%s, chosen by the file", text)
		}
		return tr.M("%s, the last row of challenge_mst", text)
	}
	before, after := label(cur), label(next)
	if before.String() == after.String() {
		if bytes.Equal(cur.readOpt(PathHunterEvent), next.readOpt(PathHunterEvent)) {
			return nil
		}
		return []i18n.Msg{tr.M("The Frontier Hunter event in service does not change: %s.", after)}
	}
	out := []i18n.Msg{
		tr.M("Frontier Hunter event in service at the next startup: %s → %s.", before, after),
		tr.N("Its quests, grades, point and rank rewards and MVP boards replace those of the previous event."),
		tr.N("A week already played and not yet claimed will be settled with its rank rewards; in mid-week, the total ranking would mix the service of both events."),
	}
	if len(next.hunterRotationNext().Rotation) > 0 {
		out = append(out, tr.N("With a rotation, the event changes on Monday at midnight, server time, without a restart; each finished week is settled with its own event's rewards, and a quest begun before the switch and finished after it scores nothing."))
	}
	return out
}
