package raid

// Port of gme/common/RaidField.hpp and RaidField.cpp: the field of a raid mission in
// progress (round 2, band "core").
//
// A RUN is a raid_room_mission row: one mission played by the members of a room. What the
// players share (time, result, boss HP) hangs on the run; what is personal (point, hearts,
// open battle, bag, squad) on the (run, member) pair. Nothing runs: the timeout is deduced
// at each read.

import (
	"context"
	"math"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// raid_room_mission.result, also sent in g97TWISb.3tWuc7de.
const (
	KRunRunning int32 = 1
	KRunWon     int32 = 2
	KRunLost    int32 = 3
	KRunTimeUp  int32 = 4
)

// KHeartsMax is kHeartsMax, DefineMst raid_max_p, hearts per run.
const KHeartsMax int32 = 3

// KBagCapacity is kBagCapacity, DefineMst raid_bag_count, bag slots.
const KBagCapacity int32 = 50

// KMaxKillsPerBattle is kMaxKillsPerBattle, defeated monsters a BattleEnd can announce
// (rows of 6RxkwBv7 and count per row).
const KMaxKillsPerBattle int64 = 50

// RaidRun is struct RaidRun, a raid mission in progress or finished.
type RaidRun struct {
	RoomID    string // roomId
	ID        int64  // id
	MissionID string // missionId
	Result    int32  // result
	StartedAt int64  // startedAt
	TimeLimit int32  // timeLimit
	Quick     bool   // quick
}

// newRaidRun is RaidRun{} of the C++ (result = kRunRunning).
func newRaidRun() RaidRun { return RaidRun{Result: KRunRunning} }

// RunMember is struct RunMember, the personal state of a member in a run.
type RunMember struct {
	NowPoint     int32  // nowPoint
	DstPoint     int32  // dstPoint
	Hearts       int32  // hearts
	SearchInfo   string // searchInfo
	BattleSerial int64  // battleSerial
	BattleBoss   bool   // battleBoss
	BattleBossID string // battleBossId
	BattlePoint  int32  // battlePoint
	LastEventID  int64  // lastEventId
	Ended        bool   // ended
	Drops        string // drops
	ResultJSON   string // resultJson
}

// PartyRow is struct PartyRow, a wc2DiMY1 row as the client sends it.
type PartyRow struct {
	UserUnitID string // userUnitId
	UnitID     string // unitId
	FriendID   string // friendId
	UnitTypeID string // unitTypeId
	UnitLv     int32  // unitLv
	MemberType int32  // memberType
	DispOrder  int32  // dispOrder
	ImgType    int32  // imgType
	Hp         int64  // hp
	Hel        int64  // hel
	BbGauge    int32  // bbGauge
	SbGauge    int32  // sbGauge
}

// ClientEvent is struct ClientEvent, a client event (QP4cwt7n row).
type ClientEvent struct {
	ID     int64  // id
	Type   int32  // type
	Params string // params
}

// split is split(text, separator) of RaidField.cpp: the pieces of std::getline, without the
// empty ones.
func split(text string, separator byte) []string {
	var out []string
	for _, item := range getlineSplit(text, separator) {
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// toInt is toInt(text, fallback = 0) of RaidField.cpp: std::strtoll, fallback without a
// digit or for an empty text.
func toInt(text string, fallback int64) int64 {
	if text == "" {
		return fallback
	}
	if v, ok := strtoll(text); ok {
		return v
	}
	return fallback
}

// startPoint is startPoint(mapId), the first camp of the map, where the squad starts.
func startPoint(mapID int32) int32 {
	camp := int32(-1)
	lowest := int32(-1)
	for _, point := range theCache().RaidPointMst() {
		if int32(point.MapID) != mapID {
			continue
		}
		if lowest < 0 || int32(point.PointID) < lowest {
			lowest = int32(point.PointID)
		}
		if point.PointType == 1 && (camp < 0 || int32(point.PointID) < camp) {
			camp = int32(point.PointID)
		}
	}
	if camp >= 0 {
		return camp
	}
	return max(lowest, 0)
}

// isMapPoint is isMapPoint(mapId, point).
func isMapPoint(mapID, point int32) bool {
	for _, row := range theCache().RaidPointMst() {
		if int32(row.MapID) == mapID && int32(row.PointID) == point {
			return true
		}
	}
	return false
}

// routeExists is routeExists(missionId, from, to).
func routeExists(missionID, from, to int32) bool {
	for _, route := range theCache().RaidUserRouteMst() {
		if int32(route.MissionID) == missionID && int32(route.Unk1) == from && int32(route.Unk2) == to {
			return true
		}
	}
	return false
}

// routeHops is routeHops(missionId, from, to), the steps on the mission's routes from from
// to to, -1 without a path. The client announces a walk only with its next poll (4 s): a
// player who touches the next Move before that announces a point two or more steps from
// the stored point.
func routeHops(missionID, from, to int32) int32 {
	next := map[int32]*util.SortedSet[int32]{}
	for _, route := range theCache().RaidUserRouteMst() {
		if int32(route.MissionID) != missionID {
			continue
		}
		set, ok := next[int32(route.Unk1)]
		if !ok {
			set = &util.SortedSet[int32]{}
			next[int32(route.Unk1)] = set
		}
		set.Insert(int32(route.Unk2))
	}
	hops := map[int32]int32{from: 0}
	queue := []int32{from}
	for i := 0; i < len(queue); i++ {
		at := queue[i]
		if at == to {
			return hops[at]
		}
		set, ok := next[at]
		if !ok {
			continue
		}
		for _, step := range set.Values() {
			if _, seen := hops[step]; !seen {
				hops[step] = hops[at] + 1
				queue = append(queue, step)
			}
		}
	}
	return -1
}

// clearTarget is struct ClearTarget, a RaidMisCondClearMst target "type:id:count".
type clearTarget struct {
	kind  string
	id    string
	count int64
}

// clearTargets is clearTargets(missionId).
func clearTargets(missionID string) []clearTarget {
	var out []clearTarget
	for _, cond := range theCache().RaidMissionClearCndMst() {
		if itoa(int32(cond.MissionID)) != missionID {
			continue
		}
		for _, entry := range cond.ClearID {
			fields := split(entry, ':')
			if len(fields) >= 2 && (fields[0] == "1" || fields[0] == "2") {
				target := clearTarget{kind: fields[0], id: fields[1]}
				if len(fields) >= 3 {
					target.count = toInt(fields[2], 0)
				}
				out = append(out, target)
			}
		}
	}
	return out
}

// kAnyKill is the tally key that counts every enemy defeated in the run.
const kAnyKill = "*"

// fieldableMonsters is the local static of canField, the monster_id values of
// RaidBossPartsMst.
var fieldableMonsters cacheMemo[map[string]bool]

// canField is canField(monsterId): does a type 2 target name a monster that this server
// puts into battle? Otherwise it counts every defeated enemy.
func canField(monsterID string) bool {
	ids := fieldableMonsters.get(func(c *cache.ServerCache) map[string]bool {
		out := map[string]bool{}
		for _, part := range c.RaidBossPartsMst() {
			out[itoa(uint32(part.MonsterID))] = true
		}
		return out
	})
	return ids[monsterID]
}

// runIsWon is runIsWon(missionId, bosses, kills), the victory conditions of
// RaidMisCondClearMst: type 1 "1:<missionBossId>:0" (that boss down) and type 2
// "2:<monsterId>:<count>" (that many of this monster defeated by the room). Each target
// must be reached; without a target, the run is won as soon as a main body falls.
func runIsWon(missionID string, bosses []RunBoss, kills map[string]int64) bool {
	targets := clearTargets(missionID)
	anyDown := false
	for i := range bosses {
		anyDown = anyDown || bosses[i].BodyHp() <= 0
	}
	if len(targets) == 0 {
		return anyDown
	}
	for _, target := range targets {
		if target.kind == "2" {
			key := kAnyKill
			if canField(target.id) {
				key = target.id
			}
			killed, ok := kills[key]
			if !ok || killed < max(1, target.count) {
				return false
			}
			continue
		}
		for i := range bosses {
			if bosses[i].MissionBossID == target.id {
				if bosses[i].BodyHp() > 0 {
					return false
				}
				break
			}
		}
	}
	return true
}

// loadKills is loadKills(database, runId), the tally of defeated monsters.
func loadKills(ctx context.Context, database db.Database, runID int64) (map[string]int64, error) {
	rows, err := database.Exec(ctx,
		"SELECT monster_id, num FROM raid_mission_kill WHERE room_mission_id = $1;", runID)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, row := range rows.Rows() {
		out[row.String("monster_id")] = row.Int64("num")
	}
	return out, nil
}

// runFromRow is runFromRow(row).
func runFromRow(row db.Row) RaidRun {
	run := newRaidRun()
	run.RoomID = itoa(row.Int64("room_id"))
	run.ID = row.Int64("room_mission_id")
	run.MissionID = row.String("mission_id")
	run.Result = row.Int32("result")
	run.StartedAt = row.Int64("started_at")
	run.TimeLimit = row.Int32("time_limit")
	run.Quick = row.Int32("quick_start") == 1
	return run
}

// applyDamage is applyDamage(bosses, fighting, params, touched), a boss damage event:
// "bossEncId:monsterId:damage,...".
func applyDamage(bosses []RunBoss, fighting, params string, touched *util.SortedSet[int]) {
	for _, entry := range split(params, ',') {
		fields := split(entry, ':')
		if len(fields) < 3 {
			continue
		}
		damage := max(0, toInt(fields[2], 0))
		if fields[0] != fighting {
			continue
		}
		for i := range bosses {
			if bosses[i].MissionBossID != fields[0] {
				continue
			}
			for p := range bosses[i].Parts {
				part := &bosses[i].Parts[p]
				if itoa(part.MonsterID) != fields[1] {
					continue
				}
				part.NowHp = max(0, part.NowHp-damage)
				touched.Insert(i)
			}
		}
	}
}

// missionUserRow is missionUserRow(database, row), an 81B4TvEK row.
func missionUserRow(ctx context.Context, database db.Database, row db.Row) (packets.RaidMissionUserInfo, error) {
	var out packets.RaidMissionUserInfo
	userID := row.String("user_id")
	profile, err := LoadProfile(ctx, database, userID)
	if err != nil {
		return out, err
	}
	out.UserID = userID
	out.UserName = profile.Name
	out.LeaderUnitID = profile.LeaderUnitID
	out.NowPoint = packets.I32Str(row.Int32("now_point"))
	out.DstPoint = packets.I32Str(row.Int32("dst_point"))
	out.PlayerRest = packets.I32Str(row.Int32("player_rest"))
	out.CampFlg = packets.I32Str(row.Int32("camp_flg"))
	out.SearchInfo = row.String("search_info")
	out.BattleNum = packets.I32Str(int32(row.Int64("battle_serial")))
	out.BattleBossFlg = packets.I32Str(row.Int32("battle_boss"))
	// Non-zero after a boss battle the boss survived, until the player moves on: bossCheck
	// skips the encounter only while it is set.
	out.BossEscapeLimit = packets.I32Str(row.Int32("boss_escape"))
	// "missionBossId:count,..." of the member's boss battles (AI conditions).
	out.BossEncountInfo = row.String("boss_encounters")
	return out, nil
}

// partyRowOut is partyRowOut(row), a wc2DiMY1 row.
func partyRowOut(row db.Row) packets.RaidUserPartyDeckInfo {
	var out packets.RaidUserPartyDeckInfo
	out.UserID = row.String("user_id")
	out.UserUnitID = row.String("user_unit_id")
	out.UnitID = row.String("unit_id")
	out.UnitLv = packets.I32Str(row.Int32("unit_lv"))
	out.MemberType = packets.I32Str(row.Int32("member_type"))
	out.DispOrder = packets.I32Str(row.Int32("disp_order"))
	out.MaxHp = packets.I64Str(row.Int64("max_hp"))
	out.NowHp = packets.I64Str(row.Int64("now_hp"))
	out.BbGauge = packets.I32Str(row.Int32("bb_gauge"))
	out.SbGauge = packets.I32Str(row.Int32("sb_gauge"))
	out.Hel = packets.I32Str(int32(row.Int64("hel")))
	out.FriendID = row.String("friend_id")
	out.UnitTypeID = row.String("unit_type_id")
	out.ImgType = packets.I32Str(row.Int32("img_type"))
	return out
}

// RunBoss is struct RunBoss, the boss rows of a run.
type RunBoss struct {
	MissionBossID string     // missionBossId
	BossID        int32      // bossId
	Point         int32      // point
	Visible       bool       // visible
	Parts         []BossPart // parts
}

// BodyHp is RunBoss::bodyHp(), the HP of the body (the first part otherwise).
func (b *RunBoss) BodyHp() int64 {
	for _, part := range b.Parts {
		if part.Body {
			return part.NowHp
		}
	}
	if len(b.Parts) == 0 {
		return 0
	}
	return b.Parts[0].NowHp
}

// ReadPartyRows is readPartyRows(req), the wc2DiMY1 rows of the request.
func ReadPartyRows(req *gme.RaidRequest) []PartyRow {
	var out []PartyRow
	for _, row := range req.Rows("wc2DiMY1") {
		var party PartyRow
		party.UserUnitID = gme.RaidRequestTextOf(row, "edy7fq3L")
		party.UnitID = gme.RaidRequestTextOf(row, "pn16CNah")
		party.FriendID = gme.RaidRequestTextOf(row, "98WfKiyA")
		party.UnitTypeID = gme.RaidRequestTextOf(row, "nBTx56W9")
		party.UnitLv = int32(gme.RaidRequestNumberOf(row, "4A6LzBxr", 1))
		party.MemberType = int32(gme.RaidRequestNumberOf(row, "gr48vsdJ", 1))
		party.DispOrder = int32(gme.RaidRequestNumberOf(row, "XuJL4pc5", 0))
		party.ImgType = int32(gme.RaidRequestNumberOf(row, "2pAyFjmZ", 0))
		party.Hp = gme.RaidRequestNumberOf(row, "e7DK0FQT", 0)
		party.Hel = gme.RaidRequestNumberOf(row, "PWXu25cg", 0)
		party.BbGauge = int32(gme.RaidRequestNumberOf(row, "gU2xtQ0V", 0))
		party.SbGauge = int32(gme.RaidRequestNumberOf(row, "nIGZ1X9C", 0))
		// "0" is how a unit of one's own names no helper.
		if party.FriendID == "0" {
			party.FriendID = ""
		}
		// Intended deviation (E23): a raid squad has six slots (0 to 5, the helper
		// included) and unit HP; the rest is ignored, the HP bounded to [0, 2^31-1]. The
		// C++ kept every row: a squad of thousands of units, sent to each member of the
		// run, and huge HP that made the camp healing overflow (division by zero).
		if party.DispOrder < 0 || party.DispOrder >= KRaidPartySlots {
			continue
		}
		party.Hp = min(max(party.Hp, 0), math.MaxInt32)
		party.Hel = min(max(party.Hel, 0), math.MaxInt32)
		out = append(out, party)
		if len(out) == KRaidPartySlots {
			break
		}
	}
	return out
}

// KRaidPartySlots is the slots of a raid squad, the helper included. Intended deviation
// (E23).
const KRaidPartySlots = 6

// KMaxEventsPerRequest bounds the events of one request (the client sends a handful per
// round): the others are not acknowledged, so a real client sends them again next round.
// Intended deviation (E49).
const KMaxEventsPerRequest = 64

// ReadEvents is readEvents(req), the QP4cwt7n events (id >= 0), KMaxEventsPerRequest at most.
func ReadEvents(req *gme.RaidRequest) []ClientEvent {
	var out []ClientEvent
	for _, row := range req.Rows("QP4cwt7n") {
		if len(out) == KMaxEventsPerRequest {
			break
		}
		var event ClientEvent
		event.ID = gme.RaidRequestNumberOf(row, "o96QPNZn", -1)
		event.Type = int32(gme.RaidRequestNumberOf(row, "NH65Wj0f", 0))
		event.Params = gme.RaidRequestTextOf(row, "xIB0C8PN")
		if event.ID >= 0 {
			out = append(out, event)
		}
	}
	return out
}

// RunMission is runMission(run), the mission row of a run, nil for an unknown id.
func RunMission(run RaidRun) *packets.RaidMissionMst { return FindMission(run.MissionID) }

// RoomRun is roomRun(database, roomId), the room's current run (timeout applied), nil if
// none. Finished runs are returned until their MissionEnd.
func RoomRun(ctx context.Context, database db.Database, roomID string) (*RaidRun, error) {
	if roomID == "" {
		return nil, nil
	}
	rows, err := database.Exec(ctx,
		"SELECT m.room_mission_id, m.room_id, m.mission_id, m.result, m.started_at, m.time_limit,"+
			" r.quick_start FROM raid_room r JOIN raid_room_mission m"+
			" ON m.room_mission_id = r.current_room_mission_id WHERE r.room_id = $1;",
		roomID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	run := runFromRow(rows.At(0))
	// THE CLOCK IS DEDUCED, NOT TICKED: the first read after the limit ends the run as
	// timed out for everyone.
	if run.Result == KRunRunning && NowSeconds() >= run.StartedAt+int64(run.TimeLimit) {
		logInfo("Raid: run " + itoa(run.ID) + " of room " + roomID + " timed out")
		if err := FinishRun(ctx, database, run, KRunTimeUp); err != nil {
			return nil, err
		}
		run.Result = KRunTimeUp
	}
	return &run, nil
}

// IsRoomMember is isRoomMember(database, roomId, userId) (kick rows included).
func IsRoomMember(ctx context.Context, database db.Database, roomID, userID string) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_room_member WHERE room_id = $1 AND user_id = $2;", roomID, userID)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// RequestRun is requestRun(database, req, userId), the run a request names: the room (or
// the connection room) and, if sent, ja39HMLq must match.
func RequestRun(ctx context.Context, database db.Database, req *gme.RaidRequest, userID string) (*RaidRun, error) {
	roomID := req.Text("8iBuZa3n", "8VYd6xSX")
	if roomID == "" {
		user, err := LoadRaidUser(ctx, database, userID)
		if err != nil {
			return nil, err
		}
		roomID = user.LoginRoomID
	}
	if roomID == "" {
		return nil, nil
	}
	member, err := IsRoomMember(ctx, database, roomID, userID)
	if err != nil || !member {
		return nil, err
	}

	run, err := RoomRun(ctx, database, roomID)
	if err != nil {
		return nil, err
	}
	// "0" is what a client sends before receiving a CurrentRoomMissionID: it names no
	// run, hence the room's current run.
	named := req.Text("g97TWISb", "ja39HMLq")
	if run != nil && named != "" && named != "0" && named != itoa(run.ID) {
		logWarn("Raid: " + userID + " named run " + named + " but room " + roomID + " is on run " + itoa(run.ID))
		return nil, nil
	}
	return run, nil
}

// StartRun is startRun(database, roomId, mission): it opens a run of the room's mission:
// the bosses at their start points, the room marked as in mission.
func StartRun(ctx context.Context, database db.Database, roomID string, mission packets.RaidMissionMst) (RaidRun, error) {
	now := NowSeconds()
	created, err := database.Exec(ctx,
		"INSERT INTO raid_room_mission(room_id, mission_id, result, started_at, time_limit)"+
			" VALUES ($1, $2, $3, $4, $5) RETURNING room_mission_id;",
		roomID, itoa(int32(mission.ID)), KRunRunning, now, int32(mission.TimeLimit))
	if err != nil {
		return RaidRun{}, err
	}
	runID := created.At(0).Int64("room_mission_id")

	for _, placement := range theCache().RaidMissionBossMst() {
		if placement.MissionID != mission.ID {
			continue
		}
		parts := InitialBossParts(int32(placement.BossID), int32(mission.RcID))
		if _, err := database.Exec(ctx,
			"INSERT INTO raid_mission_boss(room_mission_id, mission_boss_id, boss_id, current_point,"+
				" visible, parts_json) VALUES ($1, $2, $3, $4, $5, $6);",
			runID, itoa(int32(placement.MissionBossID)), itoa(int32(placement.BossID)),
			int32(placement.InitPointNum), int32(placement.BossVisibleFlg), EncodeParts(parts)); err != nil {
			return RaidRun{}, err
		}
	}

	if _, err := database.Exec(ctx,
		"UPDATE raid_room SET mission_start_flg = 1, current_room_mission_id = $1, status = $2,"+
			" mission_started_at = $3, updated_at = $4 WHERE room_id = $5;",
		runID, KRoomInField, now, now, roomID); err != nil {
		return RaidRun{}, err
	}
	logInfo("Raid: room " + roomID + " started run " + itoa(runID) + " of mission " + itoa(int32(mission.ID)))

	run := newRaidRun()
	run.RoomID = roomID
	run.ID = runID
	run.MissionID = itoa(int32(mission.ID))
	run.StartedAt = now
	run.TimeLimit = int32(mission.TimeLimit)
	return run, nil
}

// JoinRun is joinRun(database, run, userId, party, mission): a member enters a run (first
// MissionStart): start point, full hearts, the squad sent.
func JoinRun(ctx context.Context, database db.Database, run RaidRun, userID string, party []PartyRow, mission packets.RaidMissionMst) error {
	start := startPoint(int32(mission.MapID))
	if _, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO raid_mission_user(room_mission_id, user_id, now_point, dst_point,"+
			" player_rest) VALUES ($1, $2, $3, $4, $5);",
		run.ID, userID, start, start, KHeartsMax); err != nil {
		return err
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_member SET mission_status = $1, last_seen = $2 WHERE room_id = $3 AND user_id = $4;",
		KRunRunning, NowSeconds(), run.RoomID, userID); err != nil {
		return err
	}

	for _, row := range party {
		// The HP that MissionStart sends are the unit's full HP after spheres and
		// passives, computed by the client: they are the run's max HP.
		if _, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO raid_mission_party(room_mission_id, user_id, disp_order, user_unit_id,"+
				" unit_id, unit_lv, member_type, friend_id, unit_type_id, img_type, max_hp, now_hp, hel)"+
				" VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);",
			run.ID, userID, row.DispOrder, row.UserUnitID, row.UnitID, row.UnitLv, row.MemberType,
			row.FriendID, row.UnitTypeID, row.ImgType, row.Hp, row.Hp, row.Hel); err != nil {
			return err
		}
	}
	return nil
}

// LoadMember is loadMember(database, runId, userId), nil without a row.
func LoadMember(ctx context.Context, database db.Database, runID int64, userID string) (*RunMember, error) {
	rows, err := database.Exec(ctx,
		"SELECT now_point, dst_point, player_rest, search_info, battle_serial, battle_boss, battle_boss_id,"+
			" battle_point, last_event_id, ended, drops, result_json FROM raid_mission_user"+
			" WHERE room_mission_id = $1 AND user_id = $2;",
		runID, userID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	row := rows.At(0)
	member := RunMember{Hearts: KHeartsMax}
	member.NowPoint = row.Int32("now_point")
	member.DstPoint = row.Int32("dst_point")
	member.Hearts = row.Int32("player_rest")
	member.SearchInfo = row.String("search_info")
	member.BattleSerial = row.Int64("battle_serial")
	member.BattleBoss = row.Int32("battle_boss") == 1
	member.BattleBossID = row.String("battle_boss_id")
	member.BattlePoint = row.Int32("battle_point")
	member.LastEventID = row.Int64("last_event_id")
	member.Ended = row.Int32("ended") == 1
	member.Drops = row.String("drops")
	member.ResultJSON = row.String("result_json")
	return &member, nil
}

// FinishRun is finishRun(database, run, result): it ends a run for all those still in it
// (won, lost or timed out).
func FinishRun(ctx context.Context, database db.Database, run RaidRun, result int32) error {
	if _, err := database.Exec(ctx,
		"UPDATE raid_room_mission SET result = $1, ended_at = $2 WHERE room_mission_id = $3 AND result = $4;",
		result, NowSeconds(), run.ID, KRunRunning); err != nil {
		return err
	}
	// MissionStatus 2..4 is "finished, result not collected": RaidInitScene sends a player
	// who resumes straight to the result scene. Only the members who entered the run (a
	// raid_mission_user row) receive its result.
	_, err := database.Exec(ctx,
		"UPDATE raid_room_member SET mission_status = CASE WHEN EXISTS (SELECT 1 FROM raid_mission_user u"+
			" WHERE u.room_mission_id = $1 AND u.user_id = raid_room_member.user_id) THEN $2 ELSE 0 END"+
			" WHERE room_id = $3 AND mission_status = $4;",
		run.ID, result, run.RoomID, KRunRunning)
	return err
}

// LoadRun is loadRun(database, runId), a run by its id, whatever the room's current run
// (timeout NOT applied).
func LoadRun(ctx context.Context, database db.Database, runID int64) (*RaidRun, error) {
	rows, err := database.Exec(ctx,
		"SELECT m.room_mission_id, m.room_id, m.mission_id, m.result, m.started_at, m.time_limit,"+
			" r.quick_start FROM raid_room_mission m JOIN raid_room r ON r.room_id = m.room_id"+
			" WHERE m.room_mission_id = $1;",
		runID)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, nil
	}
	run := runFromRow(rows.At(0))
	return &run, nil
}

// HasRoute is hasRoute(missionId, from, to), a RaidUserRouteMst route (without teleport).
func HasRoute(missionID string, from, to int32) bool {
	return routeExists(int32(toInt(missionID, 0)), from, to)
}

// MoveTo is moveTo(database, run, userId, target): it walks to target when a route links
// it to the stored point; keeps the stored point otherwise.
func MoveTo(ctx context.Context, database db.Database, run RaidRun, userID string, target int32) (bool, error) {
	member, err := LoadMember(ctx, database, run.ID, userID)
	if err != nil {
		return false, err
	}
	if member == nil || run.Result != KRunRunning {
		return false, nil
	}
	if member.NowPoint == target {
		return true, nil
	}
	hops := routeHops(int32(toInt(run.MissionID, 0)), member.NowPoint, target)
	if hops < 0 {
		// A teleport armed by RaidLimitedUseItem goes anywhere on the map, once.
		if mission := RunMission(run); mission != nil && isMapPoint(int32(mission.MapID), target) {
			warped, err := database.Exec(ctx,
				"UPDATE raid_mission_user SET now_point = $1, dst_point = $2, warp_pending = 0, boss_escape = 0"+
					" WHERE room_mission_id = $3 AND user_id = $4 AND warp_pending = 1;",
				target, target, run.ID, userID)
			if err != nil {
				return false, err
			}
			if warped.AffectedRows() > 0 {
				logInfo("Raid: " + userID + " teleported " + itoa(member.NowPoint) + " -> " + itoa(target))
				return true, nil
			}
		}
		// Not rejected: the next response carries the stored point and brings the avatar
		// back.
		logWarn("Raid: " + userID + " tried to walk " + itoa(member.NowPoint) + " -> " + itoa(target) +
			" on mission " + run.MissionID + " without a route")
		return false, nil
	}
	if hops > 1 {
		logInfo("Raid: " + userID + " walked " + itoa(member.NowPoint) + " -> " + itoa(target) + " (" +
			itoa(hops) + " hops) on mission " + run.MissionID)
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET now_point = $1, dst_point = $2, boss_escape = 0"+
			" WHERE room_mission_id = $3 AND user_id = $4;",
		target, target, run.ID, userID); err != nil {
		return false, err
	}
	return true, nil
}

// CatchUpMove is catchUpMove(database, run, userId, point), the member after taking point
// as the pending walk when it differs from the stored point (the client acts on arrival
// before its next poll announces the walk).
func CatchUpMove(ctx context.Context, database db.Database, run RaidRun, userID string, point int32) (*RunMember, error) {
	member, err := LoadMember(ctx, database, run.ID, userID)
	if err != nil {
		return nil, err
	}
	if member == nil || member.NowPoint == point {
		return member, nil
	}
	moved, err := MoveTo(ctx, database, run, userID, point)
	if err != nil {
		return nil, err
	}
	if moved {
		return LoadMember(ctx, database, run.ID, userID)
	}
	return member, nil
}

// b2i is bool → 0/1 (helper ? 1 : 0).
func b2i(b bool) int32 {
	if b {
		return 1
	}
	return 0
}

// SaveParty is saveParty(database, run, userId, rows): it keeps the HP and gauges the
// client announces for its own rows.
func SaveParty(ctx context.Context, database db.Database, run RaidRun, userID string, rows []PartyRow) error {
	for _, row := range rows {
		// Matched by unit, not by display order; the helper, with no user unit id of
		// ours, by its owner.
		helper := row.FriendID != ""
		if _, err := database.Exec(ctx,
			"UPDATE raid_mission_party SET now_hp = MIN(MAX($1, 0), max_hp), bb_gauge = $2, sb_gauge = $3"+
				" WHERE room_mission_id = $4 AND user_id = $5 AND"+
				" ((friend_id = '' AND user_unit_id = $6 AND $7 = 0) OR (friend_id = $8 AND $9 = 1));",
			row.Hp, row.BbGauge, row.SbGauge, run.ID, userID, row.UserUnitID, b2i(helper),
			row.FriendID, b2i(helper)); err != nil {
			return err
		}
	}
	return nil
}

// LoadBosses is loadBosses(database, runId).
func LoadBosses(ctx context.Context, database db.Database, runID int64) ([]RunBoss, error) {
	rows, err := database.Exec(ctx,
		"SELECT mission_boss_id, boss_id, current_point, visible, parts_json FROM raid_mission_boss"+
			" WHERE room_mission_id = $1 ORDER BY mission_boss_id;",
		runID)
	if err != nil {
		return nil, err
	}
	var out []RunBoss
	for _, row := range rows.Rows() {
		boss := RunBoss{Visible: true}
		boss.MissionBossID = row.String("mission_boss_id")
		boss.BossID = int32(toInt(row.String("boss_id"), 0))
		boss.Point = row.Int32("current_point")
		boss.Visible = row.Int32("visible") == 1
		boss.Parts = DecodeParts(row.String("parts_json"))
		out = append(out, boss)
	}
	return out, nil
}

// ApplyEvents is applyEvents(database, run, userId, events): it applies the client's
// events at most once each (boss damage; items are logged elsewhere) and returns each
// received id as an acknowledgement. Can end the run as won when the bosses of the victory
// condition are down.
func ApplyEvents(ctx context.Context, database db.Database, run RaidRun, userID string, events []ClientEvent) ([]packets.RaidEventAck, error) {
	var acks []packets.RaidEventAck
	if len(events) == 0 {
		return acks, nil
	}

	bosses, err := LoadBosses(ctx, database, run.ID)
	if err != nil {
		return nil, err
	}
	// Damage counts only against the boss of the member's OPEN battle.
	member, err := LoadMember(ctx, database, run.ID, userID)
	if err != nil {
		return nil, err
	}
	fighting := ""
	if member != nil && member.BattleSerial != 0 && member.BattleBoss {
		fighting = member.BattleBossID
	}
	var touched util.SortedSet[int]
	hpBefore := make([]int64, 0, len(bosses))
	for i := range bosses {
		hpBefore = append(hpBefore, bosses[i].BodyHp())
	}
	highest := int64(0)
	for _, event := range events {
		acks = append(acks, packets.RaidEventAck{EventID: itoa(event.ID)})
		highest = max(highest, event.ID)
		// AT MOST ONCE: the client resends an event every round until it sees the
		// acknowledgement, and again after an application restart.
		inserted, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO raid_mission_event(room_mission_id, user_id, event_id, type, applied_at)"+
				" VALUES ($1, $2, $3, $4, $5);",
			run.ID, userID, event.ID, event.Type, NowSeconds())
		if err != nil {
			return nil, err
		}
		if inserted.AffectedRows() == 0 {
			continue
		}
		// Type 1 is boss damage; the BattleEnd total (g5L3bKPu) repeats the same damage
		// and is deliberately not applied.
		if event.Type == 1 && run.Result == KRunRunning && fighting != "" {
			applyDamage(bosses, fighting, event.Params, &touched)
		}
		// Type 2 is a battle item ("0:itemId:useNum,...") taken from the raid set.
		if event.Type == 2 {
			used, err := SpendSetItems(ctx, database, userID, event.Params)
			if err != nil {
				return nil, err
			}
			if used > 0 {
				if err := BumpStat(ctx, database, userID, StatRaidItemUse, int64(used)); err != nil {
					return nil, err
				}
			}
		}
	}

	// The caller runs this in a transaction, which holds the single connection: the read
	// above and these writes do not interleave with another member's report.
	for _, index := range touched.Values() {
		if _, err := database.Exec(ctx,
			"UPDATE raid_mission_boss SET parts_json = $1 WHERE room_mission_id = $2 AND mission_boss_id = $3;",
			EncodeParts(bosses[index].Parts), run.ID, bosses[index].MissionBossID); err != nil {
			return nil, err
		}
		if hpBefore[index] > 0 && bosses[index].BodyHp() <= 0 {
			if err := BumpStat(ctx, database, userID, StatBossFinishCnt, 1); err != nil {
				return nil, err
			}
		}
	}
	if _, err := database.Exec(ctx,
		"UPDATE raid_mission_user SET last_event_id = MAX(last_event_id, $1)"+
			" WHERE room_mission_id = $2 AND user_id = $3;",
		highest, run.ID, userID); err != nil {
		return nil, err
	}

	if !touched.Empty() && run.Result == KRunRunning {
		kills, err := loadKills(ctx, database, run.ID)
		if err != nil {
			return nil, err
		}
		if runIsWon(run.MissionID, bosses, kills) {
			logInfo("Raid: run " + itoa(run.ID) + " won: clear conditions met")
			if err := FinishRun(ctx, database, run, KRunWon); err != nil {
				return nil, err
			}
		}
	}
	return acks, nil
}

// RecordKills is recordKills(database, run, userId, defeated): it adds the defeated
// monsters of a closed battle (BattleEnd zS9s5bEI.6RxkwBv7, "monsterId:count,...") to the
// run's tally, and ends the run as won when the victory conditions are reached. The caller
// guarantees once per battle (battle number guard).
func RecordKills(ctx context.Context, database db.Database, run RaidRun, userID, defeated string) (bool, error) {
	if run.Result != KRunRunning {
		return false, nil
	}
	rows := int32(0)
	total := int64(0)
	for _, entry := range split(defeated, ',') {
		fields := split(entry, ':')
		// A battle is a few waves of a few monsters: a larger count is a forged report,
		// capped, never trusted.
		count := int64(0)
		if len(fields) == 2 {
			count = min(max(toInt(fields[1], 0), 0), KMaxKillsPerBattle)
		}
		if count <= 0 || toInt(fields[0], 0) <= 0 {
			continue
		}
		rows++
		if int64(rows) > KMaxKillsPerBattle {
			continue
		}
		if _, err := database.Exec(ctx,
			"INSERT INTO raid_mission_kill(room_mission_id, monster_id, num) VALUES ($1, $2, $3)"+
				" ON CONFLICT(room_mission_id, monster_id) DO UPDATE SET num = num + excluded.num;",
			run.ID, itoa(toInt(fields[0], 0)), count); err != nil {
			return false, err
		}
		total += count
	}
	if total > 0 {
		if _, err := database.Exec(ctx,
			"INSERT INTO raid_mission_kill(room_mission_id, monster_id, num) VALUES ($1, $2, $3)"+
				" ON CONFLICT(room_mission_id, monster_id) DO UPDATE SET num = num + excluded.num;",
			run.ID, kAnyKill, min(total, KMaxKillsPerBattle)); err != nil {
			return false, err
		}
	}
	bosses, err := LoadBosses(ctx, database, run.ID)
	if err != nil {
		return false, err
	}
	kills, err := loadKills(ctx, database, run.ID)
	if err != nil {
		return false, err
	}
	if !runIsWon(run.MissionID, bosses, kills) {
		return false, nil
	}
	logInfo("Raid: run " + itoa(run.ID) + " won by " + userID + "'s battle: clear conditions met")
	if err := FinishRun(ctx, database, run, KRunWon); err != nil {
		return false, err
	}
	return true, nil
}

// FieldResp is fieldResp(database, userId, run, withSet = false), the field state block of
// each field request. withSet joins the raid set (Fihk73ZR), only where the server's copy
// must win (MissionStart, battle start, item use).
func FieldResp(ctx context.Context, database db.Database, userID string, run RaidRun, withSet bool) (packets.RaidFieldResp, error) {
	var resp packets.RaidFieldResp
	room, err := RoomResp(ctx, database, userID, run.RoomID)
	if err != nil {
		return resp, err
	}
	resp.Rooms = room.Rooms
	resp.Members = room.Members

	// Reloaded: the request may have just ended the run.
	fresh, err := database.Exec(ctx, "SELECT result FROM raid_room_mission WHERE room_mission_id = $1;", run.ID)
	if err != nil {
		return resp, err
	}
	result := run.Result
	if !fresh.Empty() {
		result = fresh.At(0).Int32("result")
	}
	resp.RoomMission.MissionID = run.MissionID
	resp.RoomMission.Result = packets.I32Str(result)
	resp.RoomMission.RestTime = packets.I32Str(int32(max(0, run.StartedAt+int64(run.TimeLimit)-NowSeconds())))

	users, err := database.Exec(ctx,
		"SELECT user_id, now_point, dst_point, player_rest, camp_flg, search_info, battle_serial, battle_boss, boss_escape,"+
			" boss_encounters"+
			" FROM raid_mission_user WHERE room_mission_id = $1 AND ended = 0 ORDER BY user_id;",
		run.ID)
	if err != nil {
		return resp, err
	}
	for _, row := range users.Rows() {
		out, err := missionUserRow(ctx, database, row)
		if err != nil {
			return resp, err
		}
		resp.MissionUsers = append(resp.MissionUsers, out)
	}

	bosses, err := LoadBosses(ctx, database, run.ID)
	if err != nil {
		return resp, err
	}
	for i := range bosses {
		boss := &bosses[i]
		var out packets.RaidMissionBossInfo
		out.MissionBossID = boss.MissionBossID
		out.NowHp = packets.I64Str(boss.BodyHp())
		out.CurrentPoint = packets.I32Str(boss.Point)
		if boss.Visible && boss.BodyHp() > 0 {
			out.VisibleFlg = 1
		}
		resp.Bosses = append(resp.Bosses, out)
	}

	party, err := database.Exec(ctx,
		"SELECT * FROM raid_mission_party WHERE room_mission_id = $1 ORDER BY user_id, disp_order;", run.ID)
	if err != nil {
		return resp, err
	}
	for _, row := range party.Rows() {
		resp.Party = append(resp.Party, partyRowOut(row))
	}

	// Emptied stacks go out at 0 and an empty bag as one blank row (BagRows): the list
	// is replaced only by a non-empty response.
	stacks, err := LoadBag(ctx, database, run.ID, userID)
	if err != nil {
		return resp, err
	}
	if bag := BagRows(userID, stacks); len(bag) > 0 {
		resp.Bag = &bag
	}
	// The raid set that the battles read, so that a resumed run shows what the server
	// keeps.
	if withSet {
		slots, err := LoadSet(ctx, database, userID, KItemSetKind)
		if err != nil {
			return resp, err
		}
		if set := SetRows(slots); len(set) > 0 {
			resp.ItemSet = &set
		}
	}
	return resp, nil
}

// MergeJSON is mergeJson(base, extra): it grafts top-level groups (a JSON object) into an
// already written response object.
func MergeJSON(base, extra string) string {
	// Both sides are written objects; an empty object adds nothing.
	if len(extra) <= 2 || len(base) < 2 || base[len(base)-1] != '}' || extra[0] != '{' {
		return base
	}
	base = base[:len(base)-1]
	if len(base) > 1 {
		base += ","
	}
	return base + extra[1:]
}
