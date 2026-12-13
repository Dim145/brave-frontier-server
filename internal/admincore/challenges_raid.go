package admincore

// Raids as seen by the admin (batch W13, docs/web/challenges.md): the rooms open in the
// database and their state (in the lobby, running, result to collect, abandoned), a player's
// raid state (class, "aube" orbs derived like the game, rooms, clears), the worlds and
// the missions per class, and two audited writes: closing an abandoned room, correcting
// a player's class or aube.
//
// The reads only read: raid.LoadRaidUser, raid.RoomRun and raid.RoomResp write (row
// created on first contact, dead room closed, timeout applied, absent members removed)
// and so are never used for a display. The time rules are the game's, through its
// constants: a room is live as long as a run is open in it or a member has shown signs
// of life less than raid.KRoomIdleSec ago; a member who holds a result to collect keeps
// their place for raid.KUncollectedHoldSec.
//
// NO WRITE TO A RAID TABLE DURING AN OPEN RUN: a run in progress and within its time
// (raid_room_mission.result = 1, now < started_at + time_limit) causes the closing of its
// room and the correction of any player engaged in it to be rejected; the rejection is
// decided in the transaction, before the first write.

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// States of a raid room.
const (
	RaidRoomLobby     = "lobby"     // in the lobby: a member has shown signs of life recently
	RaidRoomRunning   = "run"       // a run is open
	RaidRoomResult    = "result"    // run finished, a member holds a result to collect
	RaidRoomAbandoned = "abandoned" // nobody left, no open run: can be closed
	RaidRoomClosed    = "closed"
)

// RaidMaxClass is the highest raid class (kMaxRc of raid_rewards.go).
const RaidMaxClass = 7

// RaidRoomListMax is the maximum number of open rooms a list reads (the most recent).
const RaidRoomListMax = 1000

// RaidMember is a member of a room.
type RaidMember struct {
	UserID string
	Name   string
	Level  int64
	Class  int64 // raid class (0: no raid_user row yet)
	Master bool
	Ready  bool
	Kicked bool // kick row kept as a block
	// MissionStatus: 0 in the lobby, 1 running, 2 won, 3 lost, 4 timed out (2 to 4: result
	// not yet collected).
	MissionStatus int64
	JoinedAt      int64
	LastSeen      int64
	// In the current run (InRun): map point, hearts, open battle, share finished.
	InRun    bool
	Point    int64
	Hearts   int64
	InBattle bool
	Ended    bool
}

// StatusLabel returns the member's state in plain words.
func (m RaidMember) StatusLabel() i18n.Msg {
	switch {
	case m.Kicked:
		return tr.N("kicked")
	case m.MissionStatus == int64(raid.KRunRunning):
		return tr.N("on a run")
	case m.MissionStatus == int64(raid.KRunWon):
		return tr.N("win to collect")
	case m.MissionStatus == int64(raid.KRunLost):
		return tr.N("defeat to collect")
	case m.MissionStatus == int64(raid.KRunTimeUp):
		return tr.N("time up, to collect")
	case m.Ready:
		return tr.N("ready")
	}
	return tr.N("in the lobby")
}

// RaidRun is a run (raid_room_mission).
type RaidRun struct {
	ID          int64
	RoomID      int64
	MissionID   string
	MissionName string
	Result      int64 // 1 in progress, 2 won, 3 lost, 4 timed out
	StartedAt   int64
	TimeLimit   int64 // seconds
	EndedAt     int64
	// Open: in progress and within its time. TimedOut: in progress in the database, time over
	// (the game ends it as "timed out" on the first read).
	Open     bool
	TimedOut bool
}

// Deadline returns the instant the run's time is over.
func (r RaidRun) Deadline() int64 { return r.StartedAt + r.TimeLimit }

// Minutes returns the mission's time, in minutes.
func (r RaidRun) Minutes() int64 { return r.TimeLimit / 60 }

// ResultLabel returns the result in plain words.
func (r RaidRun) ResultLabel() i18n.Msg {
	switch {
	case r.Open:
		return tr.N("running")
	case r.TimedOut:
		return tr.N("time up (not yet noted by the game)")
	case r.Result == int64(raid.KRunWon):
		return tr.N("won")
	case r.Result == int64(raid.KRunLost):
		return tr.N("lost")
	case r.Result == int64(raid.KRunTimeUp):
		return tr.N("time up")
	}
	return tr.N("unknown")
}

// RaidRoom is a raid room and its state at the instant Now.
type RaidRoom struct {
	ID            int64
	WorldID       string
	WorldName     string
	MasterID      string
	MasterName    string
	MissionID     string
	MissionName   string
	QuickStart    bool // quick-start solo room
	Status        int64
	Comment       string
	HasPassword   bool
	MinClass      int64
	MinLevel      int64
	Midway        bool
	QuickMatching bool
	Capacity      int64
	CreatedAt     int64
	UpdatedAt     int64
	ClosedAt      int64
	Members       []RaidMember
	// Run: the room's open run, otherwise its current run; nil if none.
	Run *RaidRun
	// State: the state (RaidRoomLobby…); Why: what keeps it ("": abandoned or closed).
	State    string
	Why      i18n.Msg
	LastSeen int64 // a member's last sign of life, 0 without a member
	Now      int64
}

// Present returns the members who are not kicked.
func (r RaidRoom) Present() int {
	n := 0
	for _, m := range r.Members {
		if !m.Kicked {
			n++
		}
	}
	return n
}

// Closable reports whether the room is abandoned, so the admin can close it.
func (r RaidRoom) Closable() bool { return r.State == RaidRoomAbandoned }

// StateLabel returns the state in plain words.
func (r RaidRoom) StateLabel() i18n.Msg {
	switch r.State {
	case RaidRoomLobby:
		return tr.N("in the lobby")
	case RaidRoomRunning:
		return tr.N("on a run")
	case RaidRoomResult:
		return tr.N("result to collect")
	case RaidRoomAbandoned:
		return tr.N("abandoned")
	}
	return tr.N("closed")
}

func minutes(seconds int64) string {
	if seconds < 60 {
		return itoa(max(seconds, 0)) + " s"
	}
	return itoa(seconds/60) + " min"
}

// judge sets the room's state at the instant now, by the game's rules (RoomIsLive,
// dropAbsent): an open run, then a held result, then a recent sign of life.
func (r *RaidRoom) judge(now int64) {
	r.Now, r.State, r.Why, r.LastSeen = now, RaidRoomAbandoned, i18n.Msg{}, 0
	for _, m := range r.Members {
		r.LastSeen = max(r.LastSeen, m.LastSeen)
	}
	if r.Status == int64(raid.KRoomClosed) {
		r.State = RaidRoomClosed
		return
	}
	if r.Run != nil && r.Run.Open {
		r.State = RaidRoomRunning
		r.Why = tr.M("a run is open (mission %s, %s left)", r.Run.MissionID, minutes(r.Run.Deadline()-now))
		return
	}
	held, alive := int64(0), int64(0)
	for _, m := range r.Members {
		if !m.Kicked && m.MissionStatus != 0 && m.LastSeen >= now-int64(raid.KUncollectedHoldSec) {
			held = max(held, m.LastSeen)
		}
		if m.LastSeen >= now-int64(raid.KRoomIdleSec) {
			alive = max(alive, m.LastSeen)
		}
	}
	switch {
	case held > 0:
		r.State = RaidRoomResult
		r.Why = tr.M("a member holds a run result to collect (seen %s ago; the game keeps their place for %s)", minutes(now-held),
			minutes(int64(raid.KUncollectedHoldSec)))
	case alive > 0:
		r.State = RaidRoomLobby
		r.Why = tr.M("a member showed signs of life %s ago (a room is abandoned after %s of silence)", minutes(now-alive),
			minutes(int64(raid.KRoomIdleSec)))
	}
}

// ---- Game tables ------------------------------------------------------------------------

// RaidMissionInfo is a raid mission (raid_mission_mst).
type RaidMissionInfo struct {
	ID        int64
	Name      string
	Class     int64 // required class
	MapID     int64
	MapName   string
	TimeLimit int64 // seconds
	Capacity  int64 // members of a room
	Needs     []int64
	ClassUp   bool // clearing it at its class raises the class by one
	// Extension X8 (docs/intended-deviations.md): what server/raids.json, as last read (at
	// startup, then within 2 s of a change: X23), serves for this mission. Everything is empty without the file: the battles are the code's.
	OriginRoute  int      // route enemy groups of the original capture; 0: the code's waves
	OriginBosses []string // its bosses with the original capture's figures
	CodeBosses   []string // its bosses with the code's numbers
	DropBosses   []string // its bosses whose destroyed parts pay their original drops
}

// RaidOrigin is the outcome of server/raids.json at its last reading (extension X8: at
// startup, then within 2 s of a change, X23).
type RaidOrigin struct {
	Present     bool // the file existed at the last reading
	Applied     bool
	Error       string // why it was rejected
	Kept        bool   // rejected while the server ran: the raids taken before stay in service
	Sha256      string
	Quests      int
	RouteGroups int
	Bosses      int // bosses with the capture's figures
	DropBosses  int // bosses that have original drops
}

// RaidOriginStatus returns what the last reading did with server/raids.json.
func RaidOriginStatus() RaidOrigin {
	st := forge.GetRaidsStatus()
	return RaidOrigin{Present: st.Present, Applied: st.Applied, Error: st.Error, Kept: st.Kept, Sha256: st.Sha256, Quests: st.Quests,
		RouteGroups: st.RouteGroups, Bosses: st.Bosses, DropBosses: st.DropBosses}
}

// Minutes returns the mission's time, in minutes.
func (m RaidMissionInfo) Minutes() int64 { return m.TimeLimit / 60 }

// RaidClassInfo is a raid class: its missions, and what it allows in total.
type RaidClassInfo struct {
	Class     int64
	Missions  []RaidMissionInfo // the missions of this class
	Permitted int               // missions allowed to a player of this class
	Rewards   []string          // rewards for reaching this class (raid_rc_mst), as they are
}

func raidCache() *cache.ServerCache { return cache.Instance() }

// raidMissionName returns the name of a raid mission, "" if unknown.
func raidMissionName(id string) string {
	if raidCache() == nil {
		return ""
	}
	if m := raid.FindMission(id); m != nil {
		return m.Name
	}
	return ""
}

func raidWorldName(id string) string {
	if c := raidCache(); c != nil {
		for _, w := range c.RaidWorldMst() {
			if strconv.Itoa(int(w.ID)) == id {
				return w.Name
			}
		}
	}
	return ""
}

func raidMissionInfo(m packets.RaidMissionMst, maps map[int64]string) RaidMissionInfo {
	info := RaidMissionInfo{ID: int64(m.ID), Name: m.Name, Class: int64(m.RcID), MapID: int64(m.MapID),
		MapName: maps[int64(m.MapID)], TimeLimit: int64(m.TimeLimit), Capacity: int64(raid.RoomCapacity(strconv.Itoa(int(m.ID)))),
		ClassUp: m.Unk2 == 1}
	for _, n := range m.NeedMissionID {
		if n > 0 {
			info.Needs = append(info.Needs, int64(n))
		}
	}
	// Extension X8: what raids.json serves for this mission.
	c, origin := raidCache(), forge.RaidsApplied()
	if c == nil {
		return info
	}
	if origin != nil {
		info.OriginRoute = len(origin.Routes[int32(m.ID)])
	}
	names := map[int32]string{}
	for _, b := range c.RaidBossMst() {
		names[int32(b.ID)] = b.Name
	}
	for _, placement := range c.RaidMissionBossMst() {
		if placement.MissionID != m.ID {
			continue
		}
		boss := int32(placement.BossID)
		name := names[boss]
		if name == "" {
			name = strconv.Itoa(int(boss))
		}
		if origin != nil && origin.Bosses[boss] != nil {
			info.OriginBosses = append(info.OriginBosses, name)
		} else {
			info.CodeBosses = append(info.CodeBosses, name)
		}
		if origin != nil && origin.Drops[boss] != nil {
			info.DropBosses = append(info.DropBosses, name)
		}
	}
	return info
}

// RaidClasses returns the raid classes, from 1 to the highest the tables name (at least
// RaidMaxClass), with their missions and what each allows (raid.PermittedMissions).
func RaidClasses() []RaidClassInfo {
	c := raidCache()
	if c == nil {
		return nil
	}
	maps := map[int64]string{}
	for _, m := range c.RaidMapMst() {
		maps[int64(m.MapID)] = m.Name
	}
	top := int64(RaidMaxClass)
	byClass := map[int64][]RaidMissionInfo{}
	for _, m := range c.RaidMissionMst() {
		info := raidMissionInfo(m, maps)
		byClass[info.Class] = append(byClass[info.Class], info)
		top = max(top, info.Class)
	}
	rewards := map[int64][]string{}
	for _, rc := range c.RaidRcMst() {
		rewards[int64(rc.RcID)] = append([]string(nil), rc.RewardInfo...)
	}
	out := make([]RaidClassInfo, 0, top)
	for class := int64(1); class <= top; class++ {
		sort.SliceStable(byClass[class], func(i, j int) bool { return byClass[class][i].ID < byClass[class][j].ID })
		out = append(out, RaidClassInfo{Class: class, Missions: byClass[class],
			Permitted: len(raid.PermittedMissions(int32(class))), Rewards: rewards[class]})
	}
	return out
}

// RaidWorldInfo is a raid world and its crowd (members of the live rooms, like the game's
// RaidWorldInfo).
type RaidWorldInfo struct {
	ID      int64
	Name    string
	Code    string
	Members int64
}

// RaidWorlds returns the worlds of raid_world_mst and their crowd.
func (s *Service) RaidWorlds(ctx context.Context) (out []RaidWorldInfo, err error) {
	defer db.Recover(&err)
	c := raidCache()
	if c == nil {
		return nil, nil
	}
	now := raid.NowSeconds()
	for _, w := range c.RaidWorldMst() {
		info := RaidWorldInfo{ID: int64(w.ID), Name: w.Name, Code: w.WorldCode}
		rows, err := s.db.Exec(ctx,
			"SELECT COUNT(*) AS n FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
				" WHERE r.world_id = $1 AND r.status != $2 AND m.last_seen >= $3;",
			strconv.Itoa(int(w.ID)), raid.KRoomClosed, now-int64(raid.KRoomIdleSec))
		if err != nil {
			return nil, err
		}
		info.Members = rows.At(0).Int64("n")
		out = append(out, info)
	}
	return out, nil
}

// ---- Rooms ------------------------------------------------------------------------------

const raidRoomColumns = "r.room_id, r.world_id, r.master_user_id, r.mission_id, r.quick_start, r.status, r.comment," +
	" CASE WHEN r.password = '' THEN 0 ELSE 1 END AS has_password, r.min_rc, r.min_lv, r.midway_joinable," +
	" r.quick_matching, r.created_at, r.updated_at, r.closed_at, r.current_room_mission_id," +
	" COALESCE(u.username, '') AS master_name FROM raid_room r LEFT JOIN user_info u ON u.id = r.master_user_id"

const raidMemberColumns = "m.room_id, m.user_id, m.ready, m.kicked, m.mission_status, m.joined_at, m.last_seen," +
	" COALESCE(u.username, '') AS name, COALESCE(u.level, 0) AS level, COALESCE(ru.rc, 0) AS rc" +
	" FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id" +
	" LEFT JOIN user_info u ON u.id = m.user_id LEFT JOIN raid_user ru ON ru.user_id = m.user_id"

const raidRunColumns = "m.room_mission_id, m.room_id, m.mission_id, m.result, m.started_at, m.time_limit, m.ended_at," +
	" r.current_room_mission_id FROM raid_room_mission m JOIN raid_room r ON r.room_id = m.room_id"

func raidRunOf(row db.Row, now int64) RaidRun {
	run := RaidRun{ID: row.Int64("room_mission_id"), RoomID: row.Int64("room_id"), MissionID: row.String("mission_id"),
		Result: row.Int64("result"), StartedAt: row.Int64("started_at"), TimeLimit: row.Int64("time_limit"),
		EndedAt: row.Int64("ended_at")}
	run.MissionName = raidMissionName(run.MissionID)
	if run.Result == int64(raid.KRunRunning) {
		run.Open = now < run.Deadline()
		run.TimedOut = !run.Open
	}
	return run
}

// assembleRaidRooms returns the rooms, their members and their run, judged at now.
func assembleRaidRooms(rooms, members, runs db.Result, now int64) []RaidRoom {
	out := make([]RaidRoom, 0, rooms.Len())
	at := map[int64]int{}
	current := map[int64]int64{}
	for _, r := range rooms.Rows() {
		room := RaidRoom{ID: r.Int64("room_id"), WorldID: r.String("world_id"), MasterID: r.String("master_user_id"),
			MasterName: r.String("master_name"), MissionID: r.String("mission_id"), QuickStart: r.Int64("quick_start") == 1,
			Status: r.Int64("status"), Comment: r.String("comment"), HasPassword: r.Int64("has_password") == 1,
			MinClass: r.Int64("min_rc"), MinLevel: r.Int64("min_lv"), Midway: r.Int64("midway_joinable") == 1,
			QuickMatching: r.Int64("quick_matching") == 1, CreatedAt: r.Int64("created_at"), UpdatedAt: r.Int64("updated_at"),
			ClosedAt: r.Int64("closed_at")}
		room.WorldName, room.MissionName = raidWorldName(room.WorldID), raidMissionName(room.MissionID)
		room.Capacity = int64(raid.KDefaultRoomCapacity)
		if raidCache() != nil {
			room.Capacity = int64(raid.RoomCapacity(room.MissionID))
		}
		at[room.ID] = len(out)
		current[room.ID] = r.Int64("current_room_mission_id")
		out = append(out, room)
	}
	for _, m := range members.Rows() {
		i, ok := at[m.Int64("room_id")]
		if !ok {
			continue
		}
		mem := RaidMember{UserID: m.String("user_id"), Name: m.String("name"), Level: m.Int64("level"), Class: m.Int64("rc"),
			Ready: m.Int64("ready") == 1, Kicked: m.Int64("kicked") != 0, MissionStatus: m.Int64("mission_status"),
			JoinedAt: m.Int64("joined_at"), LastSeen: m.Int64("last_seen")}
		mem.Master = mem.UserID == out[i].MasterID
		out[i].Members = append(out[i].Members, mem)
	}
	// The open run first (the game opens only one per room), then the current run; on a
	// tie, the most recent (the rows come by increasing number).
	weight := func(run RaidRun, room int64) int {
		w := 0
		if run.Open {
			w += 2
		}
		if run.ID == current[room] {
			w++
		}
		return w
	}
	for _, m := range runs.Rows() {
		i, ok := at[m.Int64("room_id")]
		if !ok {
			continue
		}
		run := raidRunOf(m, now)
		if cur := out[i].Run; cur == nil || weight(run, out[i].ID) >= weight(*cur, out[i].ID) {
			out[i].Run = &run
		}
	}
	for i := range out {
		out[i].judge(now)
	}
	return out
}

// RaidRooms returns the rooms open in the database (the RaidRoomListMax most recent), most
// recent first; truncated: there are more.
func (s *Service) RaidRooms(ctx context.Context) (out []RaidRoom, truncated bool, err error) {
	defer db.Recover(&err)
	rooms, err := s.db.Exec(ctx, "SELECT "+raidRoomColumns+" WHERE r.status != $1 ORDER BY r.room_id DESC LIMIT $2;",
		raid.KRoomClosed, int64(RaidRoomListMax+1))
	if err != nil {
		return nil, false, err
	}
	members, err := s.db.Exec(ctx, "SELECT "+raidMemberColumns+" WHERE r.status != $1 ORDER BY m.room_id, m.joined_at, m.user_id;",
		raid.KRoomClosed)
	if err != nil {
		return nil, false, err
	}
	runs, err := s.db.Exec(ctx, "SELECT "+raidRunColumns+
		" WHERE r.status != $1 AND (m.result = $2 OR m.room_mission_id = r.current_room_mission_id)"+
		" ORDER BY m.room_id, m.room_mission_id;", raid.KRoomClosed, raid.KRunRunning)
	if err != nil {
		return nil, false, err
	}
	out = assembleRaidRooms(rooms, members, runs, raid.NowSeconds())
	if len(out) > RaidRoomListMax {
		out, truncated = out[:RaidRoomListMax], true
	}
	return out, truncated, nil
}

// ErrNoRaidRoom means the requested room does not exist.
var ErrNoRaidRoom = &Error{StatusNotFound, "room_not_found", tr.N("unknown raid room")}

// raidRoom returns room id (open or closed), its members, its run and each one's share in
// the run; ErrNoRaidRoom if none.
func raidRoom(ctx context.Context, d db.Database, id, now int64) (RaidRoom, error) {
	rooms, err := d.Exec(ctx, "SELECT "+raidRoomColumns+" WHERE r.room_id = $1;", id)
	if err != nil {
		return RaidRoom{}, err
	}
	if rooms.Empty() {
		return RaidRoom{}, ErrNoRaidRoom
	}
	members, err := d.Exec(ctx, "SELECT "+raidMemberColumns+" WHERE m.room_id = $1 ORDER BY m.joined_at, m.user_id;", id)
	if err != nil {
		return RaidRoom{}, err
	}
	runs, err := d.Exec(ctx, "SELECT "+raidRunColumns+
		" WHERE m.room_id = $1 AND (m.result = $2 OR m.room_mission_id = r.current_room_mission_id)"+
		" ORDER BY m.room_mission_id;", id, raid.KRunRunning)
	if err != nil {
		return RaidRoom{}, err
	}
	room := assembleRaidRooms(rooms, members, runs, now)[0]
	if room.Run != nil {
		parts, err := d.Exec(ctx,
			"SELECT user_id, now_point, player_rest, battle_serial, ended FROM raid_mission_user WHERE room_mission_id = $1;",
			room.Run.ID)
		if err != nil {
			return RaidRoom{}, err
		}
		for _, p := range parts.Rows() {
			for i := range room.Members {
				if m := &room.Members[i]; m.UserID == p.String("user_id") {
					m.InRun, m.Point, m.Hearts = true, p.Int64("now_point"), p.Int64("player_rest")
					m.InBattle, m.Ended = p.Int64("battle_serial") != 0, p.Int64("ended") == 1
				}
			}
		}
	}
	return room, nil
}

// RaidRoom returns a room by its number; ErrNoRaidRoom if none.
func (s *Service) RaidRoom(ctx context.Context, id int64) (room RaidRoom, err error) {
	defer db.Recover(&err)
	return raidRoom(ctx, s.db, id, raid.NowSeconds())
}

func (r RaidRoom) auditState() map[string]any {
	out := map[string]any{"state": r.State, "master": r.MasterID, "mission": r.MissionID, "members": r.Present(),
		"last_seen": r.LastSeen}
	if r.Run != nil {
		out["run"] = map[string]any{"id": r.Run.ID, "mission": r.Run.MissionID, "result": r.Run.Result,
			"start": r.Run.StartedAt, "limit": r.Run.TimeLimit}
	}
	return out
}

// CloseRaidRoom closes an abandoned room through the game's function (raid.CloseRoom: room
// closed, members out, connection ids cleared, lobby erased), after letting the game
// record a timeout (raid.RoomRun). Rejected, without writing anything, for a room where a
// run is open (run_open), where a member has shown signs of life or holds a result to
// collect (room_in_use), or that is already closed. Audit: challenges.raid_room.close.
func (s *Service) CloseRaidRoom(ctx context.Context, actor Actor, id int64, reason string) (before RaidRoom, err error) {
	reason = truncate(strings.TrimSpace(reason), 200)
	c := &change{actor: actor, action: "challenges.raid_room.close", kind: "raid_room", target: itoa(id),
		summary: tr.N("closing of a raid room"), after: map[string]any{"reason": reason}}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		cur, err := raidRoom(ctx, tx, id, raid.NowSeconds())
		if err != nil {
			return err
		}
		before = cur
		c.before = cur.auditState()
		switch cur.State {
		case RaidRoomAbandoned:
		case RaidRoomClosed:
			return &Error{StatusConflict, "room_closed", tr.N("the room is already closed")}
		case RaidRoomRunning:
			return &Error{StatusConflict, "run_open", tr.M("a run is open in this room: no write to the raid tables before it ends (%s)", cur.Why)}
		default:
			return &Error{StatusConflict, "room_in_use", tr.M("the room is not abandoned: %s", cur.Why)}
		}
		room := itoa(id)
		// The game first records a timeout (the run ends as "timed out", not "lost"), then
		// closes the room.
		if _, err := raid.RoomRun(ctx, tx, room); err != nil {
			return err
		}
		if err := raid.CloseRoom(ctx, tx, room); err != nil {
			return err
		}
		c.after = map[string]any{"state": RaidRoomClosed, "members_left": cur.Present(), "reason": reason}
		c.summary = tr.M("raid room %d closed (%d member(s) out)", id, cur.Present())
		return nil
	})
	return before, err
}

// ---- Player -----------------------------------------------------------------------------

// RaidClear is a cleared raid mission.
type RaidClear struct {
	MissionID string
	Name      string
	At        int64
}

// RaidStat is a player archive (raid_user_stat).
type RaidStat struct {
	Name  string
	Value int64
}

// PlayerRaid is a player's raid state.
type PlayerRaid struct {
	// Known: the player has a raid_user row (created by the game at their first contact with
	// raids); otherwise the values are those it would have.
	Known     bool
	Class     int64
	Agreement bool // raid terms accepted
	// Aube: the orbs, derived like the game (one per raid.KAubeRecoverSec since aube_ts);
	// RestTimer: seconds before the next one, 0 when the bar is full.
	Aube       int64
	AubeMax    int64
	RestTimer  int64
	LoginWorld string
	LoginRoom  string
	// Rooms: the rooms open in the database where they have a row; OpenRun: the open run they
	// are engaged in (member of its room or registered in the run), nil if none.
	Rooms     []RaidRoom
	OpenRun   *RaidRun
	Clears    []RaidClear
	Stats     []RaidStat
	Permitted int // missions their class allows
	Now       int64
}

// RestText returns the time before the next orb, human-readable ("": bar full).
func (p PlayerRaid) RestText() string {
	if p.RestTimer <= 0 {
		return ""
	}
	return minutes(p.RestTimer)
}

// raidAube is deriveAube of Raids.cpp: the orbs at the instant now from the stored value
// and its date, and the seconds before the next one.
func raidAube(stored, storedAt, now int64) (aube, rest int64) {
	const top, step = int64(raid.KAubeMax), int64(raid.KAubeRecoverSec)
	if stored >= top || storedAt <= 0 {
		return min(stored, top), 0
	}
	elapsed := max(0, now-storedAt)
	aube = min(top, stored+elapsed/step)
	if aube >= top {
		return aube, 0
	}
	return aube, step - elapsed%step
}

// playerOpenRun returns the open run the player is engaged in at the instant now: registered
// in the run without having finished it, or non-kicked member of its room; nil if none.
func playerOpenRun(ctx context.Context, d db.Database, id string, now int64) (*RaidRun, error) {
	runs, err := d.Exec(ctx,
		"SELECT m.room_mission_id, m.room_id, m.mission_id, m.result, m.started_at, m.time_limit, m.ended_at"+
			" FROM raid_room_mission m WHERE m.result = $1 AND (EXISTS (SELECT 1 FROM raid_mission_user u"+
			" WHERE u.room_mission_id = m.room_mission_id AND u.user_id = $2 AND u.ended = 0)"+
			" OR EXISTS (SELECT 1 FROM raid_room_member mm WHERE mm.room_id = m.room_id AND mm.user_id = $2 AND mm.kicked = 0))"+
			" ORDER BY m.room_mission_id DESC;", raid.KRunRunning, id)
	if err != nil {
		return nil, err
	}
	for _, row := range runs.Rows() {
		if run := raidRunOf(row, now); run.Open {
			return &run, nil
		}
	}
	return nil, nil
}

func playerRaid(ctx context.Context, d db.Database, id string, now int64) (PlayerRaid, error) {
	p := PlayerRaid{Class: 1, Aube: int64(raid.KAubeMax), AubeMax: int64(raid.KAubeMax), Now: now}
	who, err := d.Exec(ctx, "SELECT 1 AS n FROM user_info WHERE id = $1;", id)
	if err != nil {
		return p, err
	}
	if who.Empty() {
		return p, ErrNoPlayer
	}
	rows, err := d.Exec(ctx, "SELECT rc, agreement, login_world_id, login_room_id, aube, aube_ts FROM raid_user WHERE user_id = $1;", id)
	if err != nil {
		return p, err
	}
	if !rows.Empty() {
		r := rows.At(0)
		p.Known, p.Class, p.Agreement = true, r.Int64("rc"), r.Int64("agreement") == 1
		p.LoginWorld, p.LoginRoom = r.String("login_world_id"), r.String("login_room_id")
		p.Aube, p.RestTimer = raidAube(r.Int64("aube"), r.Int64("aube_ts"), now)
	}
	if raidCache() != nil {
		p.Permitted = len(raid.PermittedMissions(int32(p.Class)))
	}
	if p.OpenRun, err = playerOpenRun(ctx, d, id, now); err != nil {
		return p, err
	}
	return p, nil
}

// PlayerRaid returns a player's raid state, rooms, clears and archives; ErrNoPlayer if the
// player does not exist. Read-only: no row is created.
func (s *Service) PlayerRaid(ctx context.Context, id string) (p PlayerRaid, err error) {
	defer db.Recover(&err)
	now := raid.NowSeconds()
	if p, err = playerRaid(ctx, s.db, id, now); err != nil {
		return p, err
	}
	in, err := s.db.Exec(ctx,
		"SELECT m.room_id AS room_id FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
			" WHERE m.user_id = $1 AND r.status != $2 ORDER BY m.room_id DESC LIMIT 20;", id, raid.KRoomClosed)
	if err != nil {
		return p, err
	}
	for _, r := range in.Rows() {
		room, err := raidRoom(ctx, s.db, r.Int64("room_id"), now)
		if err != nil {
			return p, err
		}
		p.Rooms = append(p.Rooms, room)
	}
	clears, err := s.db.Exec(ctx, "SELECT mission_id, cleared_at FROM raid_clear WHERE user_id = $1 ORDER BY cleared_at DESC, mission_id;", id)
	if err != nil {
		return p, err
	}
	for _, r := range clears.Rows() {
		p.Clears = append(p.Clears, RaidClear{MissionID: r.String("mission_id"), Name: raidMissionName(r.String("mission_id")),
			At: r.Int64("cleared_at")})
	}
	stats, err := s.db.Exec(ctx, "SELECT stat, value FROM raid_user_stat WHERE user_id = $1 ORDER BY stat;", id)
	if err != nil {
		return p, err
	}
	for _, r := range stats.Rows() {
		p.Stats = append(p.Stats, RaidStat{Name: r.String("stat"), Value: r.Int64("value")})
	}
	return p, nil
}

// RaidChange is the correction of a player's raid state (nil: unchanged).
type RaidChange struct {
	Class  *int64 // 1 to RaidMaxClass
	Aube   *int64 // 0 to raid.KAubeMax; below the cap, recharging restarts from now
	Reason string
}

// SetPlayerRaid corrects a player's raid class or orbs (aube). The raid_user row is
// created as the game creates it at first contact. Rejected, without writing anything,
// during an open run the player is engaged in (run_open). Audit: players.raid.update.
func (s *Service) SetPlayerRaid(ctx context.Context, actor Actor, id string, ch RaidChange) (before, after PlayerRaid, err error) {
	reason := truncate(strings.TrimSpace(ch.Reason), 200)
	asked := map[string]any{"reason": reason}
	if ch.Class != nil {
		asked["class"] = *ch.Class
	}
	if ch.Aube != nil {
		asked["dawn"] = *ch.Aube
	}
	c := &change{actor: actor, action: "players.raid.update", kind: "player", target: id, summary: tr.N("fix of the raid state"), after: asked}
	switch {
	case ch.Class == nil && ch.Aube == nil:
		err = invalid("empty", tr.N("nothing to change"))
	case ch.Class != nil && (*ch.Class < 1 || *ch.Class > RaidMaxClass):
		err = invalid("out_of_bounds", tr.M("the raid class goes from 1 to %d", RaidMaxClass))
	case ch.Aube != nil && (*ch.Aube < 0 || *ch.Aube > int64(raid.KAubeMax)):
		err = invalid("out_of_bounds", tr.M("the raid orbs go from 0 to %d", int(raid.KAubeMax)))
	}
	if err != nil {
		s.refused(ctx, c, err)
		return before, after, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		now := raid.NowSeconds()
		cur, err := playerRaid(ctx, tx, id, now)
		if err != nil {
			return err
		}
		before, after = cur, cur
		c.before = map[string]any{"class": cur.Class, "dawn": cur.Aube}
		if run := cur.OpenRun; run != nil {
			return &Error{StatusConflict, "run_open", tr.M("the player is engaged in an open raid run (room %d, mission %s, %s left): no write to the raid tables before it ends",
				run.RoomID, run.MissionID, minutes(run.Deadline()-now))}
		}
		if ch.Class != nil {
			after.Class = *ch.Class
		}
		if ch.Aube != nil {
			after.Aube = *ch.Aube
		}
		c.after = map[string]any{"class": after.Class, "dawn": after.Aube, "reason": reason}
		c.summary = tr.M("raid: class %d → %d, orbs %d → %d", before.Class, after.Class, before.Aube, after.Aube)
		if after.Class == before.Class && after.Aube == before.Aube {
			return nil
		}
		// The player's row, as LoadRaidUser creates it at first contact.
		if _, err := tx.Exec(ctx, "INSERT OR IGNORE INTO raid_user(user_id, aube, aube_ts) VALUES ($1, $2, 0);", id, raid.KAubeMax); err != nil {
			return err
		}
		after.Known = true
		if after.Class != before.Class {
			if _, err := tx.Exec(ctx, "UPDATE raid_user SET rc = $1 WHERE user_id = $2;", after.Class, id); err != nil {
				return err
			}
		}
		if after.Aube != before.Aube {
			// A full bar has no clock (aube_ts 0, like the new row); otherwise recharging
			// restarts from now.
			ts := now
			if after.Aube >= int64(raid.KAubeMax) {
				ts = 0
			}
			if _, err := tx.Exec(ctx, "UPDATE raid_user SET aube = $1, aube_ts = $2 WHERE user_id = $3;", after.Aube, ts, id); err != nil {
				return err
			}
			after.RestTimer = 0
			if ts != 0 {
				after.RestTimer = int64(raid.KAubeRecoverSec)
			}
		}
		if raidCache() != nil {
			after.Permitted = len(raid.PermittedMissions(int32(after.Class)))
		}
		return nil
	})
	return before, after, err
}
