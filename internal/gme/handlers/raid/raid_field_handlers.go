package raid

// Port of gme/handlers/RaidFieldHandlers.cpp: the field of a running raid (round 2):
// MissionStart (new run or resume), the 4 s MissionInfo heartbeat with the move,
// MissionInfoLight, Harvest, the two item requests, MissionExit and the MissionSelect of the
// room path. The battles and the end of the mission are in raid_battle_handlers.go.

import (
	"context"
	"strings"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("RaidMissionStart", RaidMissionStart)
	handlers.Register("RaidMissionInfo", RaidMissionInfo)
	handlers.Register("RaidMissionInfoLight", RaidMissionInfoLight)
	handlers.Register("RaidMissionHarvest", RaidMissionHarvest)
	handlers.Register("RaidMissionUseItem", RaidMissionUseItem)
	handlers.Register("RaidLimitedUseItem", RaidLimitedUseItem)
	handlers.Register("RaidMissionExit", RaidMissionExit)
	handlers.Register("RaidMissionSelect", RaidMissionSelect)
}

// parseSearchInfo is parseSearchInfo(text), "point:count,..." into a std::map.
func parseSearchInfo(text string) *util.SortedMap[int32, int32] {
	out := &util.SortedMap[int32, int32]{}
	for _, row := range getlineSplit(text, ',') {
		if colon := strings.IndexByte(row, ':'); colon >= 0 {
			out.Set(atoi(row[:colon]), atoi(row[colon+1:]))
		}
	}
	return out
}

// getlineSplit returns the pieces of std::getline on a std::stringstream: empty ones kept,
// except the last; an empty string gives none.
func getlineSplit(text string, sep byte) []string {
	parts := strings.Split(text, string(sep))
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// formatSearchInfo is formatSearchInfo(counts).
func formatSearchInfo(counts *util.SortedMap[int32, int32]) string {
	var b strings.Builder
	for point, count := range counts.All() {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(itoa(point) + ":" + itoa(count))
	}
	return b.String()
}

// missionPoint is missionPoint(missionId, point), the RaidMissionPointMst row.
func missionPoint(missionID string, point int32) *packets.RaidMissionPointMst {
	rows := theCacheRaidMissionPoints()
	for i := range rows {
		if itoa(int32(rows[i].MissionID)) == missionID && int32(rows[i].PointID) == point {
			return &rows[i]
		}
	}
	return nil
}

// harvestEngine is the static thread_local std::mt19937 of rollHarvest, seeded once by
// std::random_device (non-reproducible: bfdiff ignores what the harvest finds).
var harvestEngine struct {
	sync.Mutex
	rng *util.MT19937
}

// HarvestRoll is std::uniform_int_distribution<int32_t>(0, 9999)(rng) on the rollHarvest
// engine. Tests can replace it.
var HarvestRoll = func() int32 {
	harvestEngine.Lock()
	defer harvestEngine.Unlock()
	if harvestEngine.rng == nil {
		harvestEngine.rng = util.NewMT19937(gme.RandomDevice())
	}
	return util.UniformInt(harvestEngine.rng, int32(0), int32(9999))
}

// harvestFind is the find of a harvest (item, count).
type harvestFind struct {
	item string
	num  int32
}

// rollHarvest is rollHarvest(point), a harvest rolled from "weight:itemId:num,..." (weights
// out of 10000, DEDUCED). Weights under 10000 leave room for finding nothing.
func rollHarvest(point *packets.RaidMissionPointMst) *harvestFind {
	roll := HarvestRoll()
	cumulative := int32(0)
	for _, entry := range point.ItemInfo {
		fields := getlineSplit(entry, ':')
		if len(fields) < 3 {
			continue
		}
		cumulative += atoi(fields[0])
		if roll < cumulative {
			return &harvestFind{item: fields[1], num: max(1, atoi(fields[2]))}
		}
	}
	return nil
}

// addToBag is addToBag(tx, run, userId, itemId, num), puts num of itemId in the bag like
// RaidUtils::incBagItem. False, without writing anything, when it would take more than
// kBagCapacity stacks.
func addToBag(ctx context.Context, tx db.Database, run gmeraid.RaidRun, userID, itemID string, num int32) (bool, error) {
	before, err := gmeraid.LoadBag(ctx, tx, run.ID, userID)
	if err != nil {
		return false, err
	}
	after := gmeraid.BagAdd(before, atoi(itemID), num)
	// A change of the set can legitimately leave more than kBagCapacity stacks (it has no cap):
	// only a find that opens stacks beyond it is rejected.
	if gmeraid.BagActiveStacks(after) > max(gmeraid.KBagCapacity, gmeraid.BagActiveStacks(before)) {
		return false, nil
	}
	if err := gmeraid.StoreBag(ctx, tx, run.ID, userID, after); err != nil {
		return false, err
	}
	return true, nil
}

// takeFromBag is takeFromBag(tx, run, userId, itemId), removes one itemId from the bag (its
// smallest stack); false without one.
func takeFromBag(ctx context.Context, tx db.Database, run gmeraid.RaidRun, userID, itemID string) (bool, error) {
	bag, err := gmeraid.LoadBag(ctx, tx, run.ID, userID)
	if err != nil {
		return false, err
	}
	after, ok := gmeraid.BagTake(bag, atoi(itemID), 1)
	if !ok {
		return false, nil
	}
	if err := gmeraid.StoreBag(ctx, tx, run.ID, userID, after); err != nil {
		return false, err
	}
	return true, nil
}

// takeFromSet is takeFromSet(tx, userId, itemId), removes one itemId from the raid set (the
// equipped list, Y5k8LJs9 = 0); false when no slot holds it.
func takeFromSet(ctx context.Context, tx db.Database, userID, itemID string) (bool, error) {
	set, err := gmeraid.LoadSet(ctx, tx, userID, gmeraid.KItemSetKind)
	if err != nil {
		return false, err
	}
	id := atoi(itemID)
	for i := range set {
		if set[i].ItemID != id || set[i].Num <= 0 {
			continue
		}
		set[i].Num--
		if err := gmeraid.StoreSet(ctx, tx, userID, gmeraid.KItemSetKind, set); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// isTeleportItem is isTeleportItem(itemId), ItemMst of skill type 905: the raid teleport
// (item 70200).
func isTeleportItem(itemID string) bool {
	for _, item := range theCacheItems() {
		if itoa(int32(item.ID)) == itemID {
			return item.SkillType == "905"
		}
	}
	return false
}

// fieldReply is fieldReply(name, userId, run, withSet = false).
func fieldReply(ctx context.Context, userID string, run gmeraid.RaidRun, withSet bool) (handlers.HandleResult, error) {
	resp, err := gmeraid.FieldResp(ctx, theDb(), userID, run, withSet)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// useItem is useItem(name, json), the shared body of RaidMissionUseItem and
// RaidLimitedUseItem.
func useItem(ctx context.Context, name, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil || call.run.Result != gmeraid.KRunRunning {
		return noRun(name, userID), nil
	}
	run := *call.run

	itemID := call.req.Text("igAhC0R5", "kixHbe54")
	// Y5k8LJs9 = 1: the item comes from the mission bag (the server counts it down); 0: from the
	// equipped list, which the item strip keeps.
	fromBag := call.req.Text("igAhC0R5", "Y5k8LJs9") == "1"
	refusal, err := func() (*handlers.HandleResult, error) {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return nil, err
		}
		defer tx.Release()
		taken := false
		if fromBag {
			taken, err = takeFromBag(ctx, tx, run, userID, itemID)
		} else {
			taken, err = takeFromSet(ctx, tx, userID, itemID)
		}
		if err != nil {
			return nil, err
		}
		if taken {
			if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatRaidItemUse, 1); err != nil {
				return nil, err
			}
			taken = gme.CommitTransaction(tx)
		} else {
			_ = tx.Rollback()
		}
		if !taken {
			// An item of the set that the server does not hold passes anyway: the client has
			// already applied it, and rejecting would only start again.
			if fromBag {
				r := handlers.RefuseToRetry("You have none of that item left.",
					name+": "+itemID+" not in the bag of "+userID)
				return &r, nil
			}
			logWarn(name + ": " + userID + " used set item " + itemID + " the server does not hold")
		}
		return nil, nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}

	// The effect (heal, revive) is applied by the client; the squad rows it sends are the
	// result.
	if err := gmeraid.SaveParty(ctx, theDb(), run, userID, gmeraid.ReadPartyRows(call.req)); err != nil {
		return handlers.HandleResult{}, err
	}
	// A teleport (ItemMst skill 905) moves the avatar through SendPointNum at the next poll, to
	// any point: arm this move.
	if isTeleportItem(itemID) {
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_mission_user SET warp_pending = 1 WHERE room_mission_id = $1 AND user_id = $2;",
			run.ID, userID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo(name + ": " + userID + " used item " + itemID + " in run " + itoa(run.ID))
	return fieldReply(ctx, userID, run, true)
}

// storedHelper is storedHelper(roomId, userId), the helper chosen for this room, as an object
// {"ZX7gzQ6s": ...} ("" without one). PlayerParty::entryRaid adds the helper from the client's
// memory: after a restart, a resumed run fought without it. MissionStart therefore returns
// the stored choice.
func storedHelper(ctx context.Context, roomID, userID string) (string, error) {
	rows, err := theDb().Exec(ctx,
		"SELECT CASE WHEN r.quick_start = 1 THEN r.helper_json ELSE COALESCE(m.helper_json, '') END AS helper"+
			" FROM raid_room r LEFT JOIN raid_room_member m ON m.room_id = r.room_id AND m.user_id = $1"+
			" WHERE r.room_id = $2;",
		userID, roomID)
	if err != nil {
		return "", err
	}
	if rows.Empty() {
		return "", nil
	}
	json := rows.At(0).String("helper")
	if json == "" || json == "[]" || json == "[{}]" || (json[0] != '[' && json[0] != '{') {
		return "", nil
	}
	return `{"ZX7gzQ6s":` + json + "}", nil
}

// sharedStartRefusal is sharedStartRefusal(roomId, userId, masterId, resume, member), why
// userId cannot start or join the quest of the shared room ("" = they can). Resuming one's
// own live run always works.
func sharedStartRefusal(ctx context.Context, roomID, userID, masterID string, resume bool, member *gmeraid.RunMember) (string, error) {
	if member != nil && !member.Ended {
		return "", nil
	}
	if !resume {
		if userID != masterID {
			return userID + " is not the master of room " + roomID, nil
		}
		// A new run replaces current_room_mission_id: the members still on the result scenes
		// of the previous one would lose their MissionEnd.
		run, err := gmeraid.RoomRun(ctx, theDb(), roomID)
		if err != nil {
			return "", err
		}
		if run != nil {
			if err := gmeraid.SettleRoomAfterRun(ctx, theDb(), roomID, run.ID); err != nil {
				return "", err
			}
		}
		status, err := theDb().Exec(ctx, "SELECT status FROM raid_room WHERE room_id = $1;", roomID)
		if err != nil {
			return "", err
		}
		if !status.Empty() && status.At(0).Int32("status") == gmeraid.KRoomInField {
			return "room " + roomID + " still has members on the last quest's results", nil
		}
		return "", nil
	}
	missionStatus, err := gmeraid.MemberMissionStatus(ctx, theDb(), roomID, userID)
	if err != nil {
		return "", err
	}
	if missionStatus != gmeraid.KRunRunning {
		return userID + " was not sent into room " + roomID + "'s quest", nil
	}
	return "", nil
}

// RaidMissionStart is HANDLEF(RaidMissionStart) (2qDW9NBU), RaidFieldReady opens the run,
// and resends it after a forced stop of the application during the run: it must then
// RESUME, never start over nor charge anything.
func RaidMissionStart(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID

	roomID := call.req.Text("8iBuZa3n", "8VYd6xSX")
	if roomID == "" {
		user, err := gmeraid.LoadRaidUser(ctx, theDb(), userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		roomID = user.LoginRoomID
	}
	room, err := gmeraid.RoomResp(ctx, theDb(), userID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	// RoomResp still answers a quick room for a short moment after its MissionEnd closed it;
	// this room must never start another run.
	open, err := theDb().Exec(ctx, "SELECT 1 FROM raid_room WHERE room_id = $1 AND status != $2;",
		roomID, gmeraid.KRoomClosed)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	closed := len(room.Rooms) == 0 || open.Empty()
	if !closed {
		member, err := gmeraid.IsRoomMember(ctx, theDb(), roomID, userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		closed = !member
	}
	if closed {
		return handlers.RefuseToRetry("This raid room has closed.",
			"RaidMissionStart: room '"+roomID+"' is not live for "+userID), nil
	}

	mission := gmeraid.FindMission(room.Rooms[0].MissionID)
	if mission == nil {
		return handlers.RefuseToRetry("That raid quest does not exist.",
			"RaidMissionStart: room "+roomID+" has unknown mission "+room.Rooms[0].MissionID), nil
	}

	run, err := gmeraid.RoomRun(ctx, theDb(), roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var member *gmeraid.RunMember
	if run != nil {
		if member, err = gmeraid.LoadMember(ctx, theDb(), run.ID, userID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	if run != nil && member != nil && member.Ended && run.Result == gmeraid.KRunRunning {
		return handlers.RefuseToRetry("You have left this raid.",
			"RaidMissionStart: "+userID+" already exited run "+itoa(run.ID)), nil
	}

	resume := run != nil && (run.Result == gmeraid.KRunRunning || (member != nil && !member.Ended))
	roomRow := room.Rooms[0]
	shared := roomRow.QuickStartFlg != 1
	if shared {
		// MULTIPLAYER 5.2: only the master starts a shared room; the others join a running
		// quest only once their row is at 1.
		why, err := sharedStartRefusal(ctx, roomID, userID, roomRow.MasterUserID, resume, member)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if why != "" {
			return handlers.RefuseToRetry("You cannot join this Quest.", "RaidMissionStart: "+why), nil
		}
	}
	if member == nil || member.Ended || !resume {
		// One transaction (it holds the only connection): a resent start that crosses the
		// first finds the run the first one opened and joins it.
		refusal, err := func() (*handlers.HandleResult, error) {
			tx, err := gme.NewTransaction(ctx, theDb())
			if err != nil {
				return nil, err
			}
			defer tx.Release()
			if !resume {
				opened, err := gmeraid.RoomRun(ctx, tx, roomID)
				if err != nil {
					return nil, err
				}
				if opened != nil && opened.Result == gmeraid.KRunRunning {
					run = opened
				} else {
					started, err := gmeraid.StartRun(ctx, tx, roomID, *mission)
					if err != nil {
						return nil, err
					}
					run = &started
				}
				if shared && !(opened != nil && opened.Result == gmeraid.KRunRunning) {
					sent, err := gmeraid.SendReadyMembers(ctx, tx, roomID, userID)
					if err != nil {
						return nil, err
					}
					logInfo("RaidMissionStart: master " + userID + " set out with " + itoa(sent) + " ready member(s)")
				}
			}
			joined, err := gmeraid.LoadMember(ctx, tx, run.ID, userID)
			if err != nil {
				return nil, err
			}
			if joined == nil || joined.Ended {
				// Starting costs one raid orb; a resume never does. The client checks
				// first: this only stops a stale or forged start.
				spent, err := gmeraid.SpendAube(ctx, tx, userID)
				if err != nil {
					return nil, err
				}
				if !spent {
					// A member sent into a running quest returns to the lobby, otherwise
					// every poll would send them back here. A master's start simply
					// cancels (no run was opened).
					if resume {
						if _, err := tx.Exec(ctx,
							"UPDATE raid_room_member SET ready = 0, mission_status = 0 WHERE room_id = $1 AND user_id = $2;",
							roomID, userID); err != nil {
							return nil, err
						}
						gme.CommitTransaction(tx)
					} else {
						_ = tx.Rollback()
					}
					r := handlers.RefuseToRetry("You have no Raid Orbs left.",
						"RaidMissionStart: "+userID+" has no aube for room "+roomID)
					return &r, nil
				}
				if err := gmeraid.JoinRun(ctx, tx, *run, userID, gmeraid.ReadPartyRows(call.req), *mission); err != nil {
					return nil, err
				}
				if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatChallenge, 1); err != nil {
					return nil, err
				}
			}
			if !gme.CommitTransaction(tx) {
				r := handlers.RefuseToRetry("The raid could not be started. Please try again.",
					"RaidMissionStart: start of room "+roomID+" did not commit for "+userID)
				return &r, nil
			}
			return nil, nil
		}()
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if refusal != nil {
			return *refusal, nil
		}
	}

	how := " started"
	if resume {
		how = " resumed"
	}
	logInfo("RaidMissionStart: " + userID + how + " run " + itoa(run.ID) + " of mission " + run.MissionID +
		" in room " + roomID)
	// The raid's unit list (raidUnitsGroup): the battles look for the squad there.
	units, err := raidUnitsGroup(ctx, call.identity, run.ID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	helper, err := storedHelper(ctx, roomID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := gmeraid.FieldResp(ctx, theDb(), userID, *run, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if units == "" {
		units = "{}"
	}
	return reply(&resp, gmeraid.MergeJSON(units, helper)), nil
}

// RaidMissionInfo is HANDLEF(RaidMissionInfo) (BqF2x3EC), the field heartbeat at each
// RaidWorldMst interval (4 s). A pending move comes in 81B4TvEK.pjX27bKB; an illegal move is
// not rejected, the response brings the avatar back.
func RaidMissionInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if call.run == nil {
		return noRun("RaidMissionInfo", call.identity.UserID), nil
	}

	if target := call.req.Text("81B4TvEK", "pjX27bKB"); target != "" {
		if _, err := gmeraid.MoveTo(ctx, theDb(), *call.run, call.identity.UserID, atoi(target)); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	return fieldReply(ctx, call.identity.UserID, *call.run, false)
}

// RaidMissionInfoLight is HANDLEF(RaidMissionInfoLight) (Argz1U6B), the same cadence from the
// windows opened over the field (items, squad, quest).
func RaidMissionInfoLight(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if call.run == nil {
		return noRun("RaidMissionInfoLight", call.identity.UserID), nil
	}
	return fieldReply(ctx, call.identity.UserID, *call.run, false)
}

// RaidMissionHarvest is HANDLEF(RaidMissionHarvest) (9QdRVwB1), the gather button. The scene
// compares the response's bag with the one it kept: the find is what the bag gained; finding
// nothing is a valid response.
func RaidMissionHarvest(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run == nil || call.run.Result != gmeraid.KRunRunning {
		return noRun("RaidMissionHarvest", userID), nil
	}
	run := *call.run

	asked := call.req.Text("81B4TvEK", "zHs17TE2")
	point := atoi(substrToColon(asked))
	// The gather button appears as soon as the avatar arrives, before the poll that reports the
	// move: the point can be one step ahead.
	member, err := gmeraid.CatchUpMove(ctx, theDb(), run, userID, point)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	table := missionPoint(run.MissionID, point)
	searchInfo := ""
	if member != nil {
		searchInfo = member.SearchInfo
	}
	counts := parseSearchInfo(searchInfo)
	exhausted := member == nil || member.NowPoint != point || table == nil
	if !exhausted {
		// counts[point]: the operator[] of std::map creates the key at 0.
		done, _ := counts.Get(point)
		counts.Set(point, done)
		exhausted = done >= int32(table.Count)
	}
	if exhausted {
		return handlers.RefuseToRetry("There is nothing more to find here.",
			"RaidMissionHarvest: "+userID+" cannot harvest point "+itoa(point)), nil
	}

	done, _ := counts.Get(point)
	counts.Set(point, done+1)
	// The check read a snapshot: the write only goes through if search_info is still what was
	// read, so that a burst of gathers does not exceed the limit.
	claimed, err := theDb().Exec(ctx,
		"UPDATE raid_mission_user SET search_info = $1 WHERE room_mission_id = $2 AND user_id = $3"+
			" AND search_info = $4;",
		formatSearchInfo(counts), run.ID, userID, member.SearchInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if claimed.AffectedRows() == 0 {
		return handlers.RefuseToRetry("There is nothing more to find here.",
			"RaidMissionHarvest: "+userID+" raced another harvest at point "+itoa(point)), nil
	}
	found := rollHarvest(table)
	if found != nil {
		err := func() error {
			tx, err := gme.NewTransaction(ctx, theDb())
			if err != nil {
				return err
			}
			defer tx.Release()
			stored, err := addToBag(ctx, tx, run, userID, found.item, found.num)
			if err != nil {
				return err
			}
			if stored {
				if err := gmeraid.BumpStat(ctx, tx, userID, gmeraid.StatItemHarvest, int64(found.num)); err != nil {
					return err
				}
			}
			if !stored {
				logInfo("RaidMissionHarvest: bag of " + userID + " is full")
			}
			if !gme.CommitTransaction(tx) {
				logError("RaidMissionHarvest: find of " + userID + " did not commit")
			}
			return nil
		}()
		if err != nil {
			return handlers.HandleResult{}, err
		}
	}
	what := "nothing"
	if found != nil {
		what = found.item + " x" + itoa(found.num)
	}
	done, _ = counts.Get(point)
	logInfo("RaidMissionHarvest: " + userID + " searched point " + itoa(point) + " (" + itoa(done) + "/" +
		itoa(int32(table.Count)) + "): " + what)
	return fieldReply(ctx, userID, run, false)
}

// RaidMissionUseItem is HANDLEF(RaidMissionUseItem) (o03kCtb1), the targeted item screen.
func RaidMissionUseItem(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return useItem(ctx, "RaidMissionUseItem", json)
}

// RaidLimitedUseItem is HANDLEF(RaidLimitedUseItem) (SaN7v13E), the items with a field
// effect (ItemMst process 902..907).
func RaidLimitedUseItem(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return useItem(ctx, "RaidLimitedUseItem", json)
}

// RaidMissionExit is HANDLEF(RaidMissionExit) (a12v0RcA), abandon. Loses everything: only
// the rewards of MissionEnd pay. A quick room closes at once; the run of a shared room ends
// when its last member has left.
func RaidMissionExit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	if call.run != nil {
		run := *call.run
		// Guarded: a resent abandon changes nothing and does not count a second escape.
		exited, err := theDb().Exec(ctx,
			"UPDATE raid_mission_user SET ended = 1, battle_serial = 0 WHERE room_mission_id = $1 AND user_id = $2"+
				" AND ended = 0;",
			run.ID, userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		// Only the players still in the room keep the run open.
		left, err := theDb().Exec(ctx,
			"SELECT COUNT(*) AS n FROM raid_mission_user u JOIN raid_room_member m ON m.room_id = $1"+
				" AND m.user_id = u.user_id AND m.kicked = 0 WHERE u.room_mission_id = $2 AND u.ended = 0;",
			run.RoomID, run.ID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if run.Quick || left.At(0).Int32("n") == 0 {
			if err := gmeraid.FinishRun(ctx, theDb(), run, gmeraid.KRunLost); err != nil {
				return handlers.HandleResult{}, err
			}
		}
		logInfo("RaidMissionExit: " + userID + " retired from run " + itoa(run.ID))
		if !run.Quick {
			if _, err := theDb().Exec(ctx,
				"UPDATE raid_room_member SET mission_status = 0, ready = 0 WHERE room_id = $1 AND user_id = $2;",
				run.RoomID, userID); err != nil {
				return handlers.HandleResult{}, err
			}
			if exited.AffectedRows() > 0 {
				if err := gmeraid.BumpStat(ctx, theDb(), userID, gmeraid.StatEscapeCnt, 1); err != nil {
					return handlers.HandleResult{}, err
				}
			}
			if err := gmeraid.SettleRoomAfterRun(ctx, theDb(), run.RoomID, run.ID); err != nil {
				return handlers.HandleResult{}, err
			}
			resp, err := gmeraid.RoomResp(ctx, theDb(), userID, run.RoomID)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			return reply(&resp, ""), nil
		}
		if err := gmeraid.LeaveRoom(ctx, theDb(), userID, run.RoomID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	resp, err := gmeraid.UserInfoResp(ctx, theDb(), userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidMissionSelect is HANDLEF(RaidMissionSelect) (8iQL3IKA), room path: the master chooses
// the room's mission. Each member's class must allow it.
func RaidMissionSelect(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openFieldCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	roomID := call.req.Text("8iBuZa3n", "8VYd6xSX")
	missionID := call.req.Text("8iBuZa3n", "j28VNcUW")
	mission := gmeraid.FindMission(missionID)
	room, err := theDb().Exec(ctx,
		"SELECT master_user_id, mission_start_flg FROM raid_room WHERE room_id = $1 AND status != $2;",
		roomID, gmeraid.KRoomClosed)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if mission == nil || room.Empty() || room.At(0).String("master_user_id") != userID ||
		room.At(0).Int32("mission_start_flg") == 1 {
		return handlers.RefuseToRetry("Only the room master can choose the quest.",
			"RaidMissionSelect: "+userID+" may not set mission '"+missionID+"' in room "+roomID), nil
	}

	members, err := theDb().Exec(ctx,
		"SELECT COUNT(*) AS n, COALESCE(SUM(CASE WHEN COALESCE(u.rc, 1) < $1 THEN 1 ELSE 0 END), 0) AS low"+
			" FROM raid_room_member m LEFT JOIN raid_user u ON u.user_id = m.user_id"+
			" WHERE m.room_id = $2 AND m.kicked = 0;",
		int32(mission.RcID), roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if members.At(0).Int32("low") > 0 {
		return handlers.RefuseToRetry("A member's Raid Class is too low for that quest.",
			"RaidMissionSelect: mission "+missionID+" needs rc "+itoa(int32(mission.RcID))), nil
	}
	if members.At(0).Int32("n") > gmeraid.RoomCapacity(missionID) {
		return handlers.RefuseToRetry("That quest has room for fewer players than are in this Room.",
			"RaidMissionSelect: mission "+missionID+" is too small for room "+roomID), nil
	}

	if _, err := theDb().Exec(ctx,
		"UPDATE raid_room SET mission_id = $1, updated_at = $2 WHERE room_id = $3;",
		missionID, gmeraid.NowSeconds(), roomID); err != nil {
		return handlers.HandleResult{}, err
	}
	if _, err := theDb().Exec(ctx,
		"UPDATE raid_room_member SET ready = 0 WHERE room_id = $1 AND user_id != $2;", roomID, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidMissionSelect: room " + roomID + " now plays mission " + missionID)
	resp, err := gmeraid.RoomResp(ctx, theDb(), userID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}
