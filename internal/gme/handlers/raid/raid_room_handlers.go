package raid

// Port of gme/handlers/RaidRoomHandlers.cpp: the shared rooms (round 2): browse/search/enter
// automatically, create and edit a room, join it, declare oneself ready, kick. The lobby
// heartbeat (RaidRoomInfo) and leaving (RaidExit) stay in raid.go; lobby, blacklist and
// helpers in raid_social_handlers.go.
//
// Every change that touches more than one row goes in one transaction, and the decisive check
// is in the same query as its write (the "room full" INSERT): two players fighting over the
// last place do not both get it.

import (
	"context"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("RaidRoomList", RaidRoomList)
	handlers.Register("RaidUpDataRoomInfo", RaidUpDataRoomInfo)
	handlers.Register("RaidEnter", RaidEnter)
	handlers.Register("RaidUpDataUserReady", RaidUpDataUserReady)
	handlers.Register("RaidRoomKick", RaidRoomKick)
}

// RaidUpDataRoomInfoRequest OpeType (mnZ5K4Ii).
const (
	kOpCreate int32 = 1
	kOpEdit   int32 = 2
)

// kReadyMidway is RaidUpDataUserReady (uX87tAZB) "go now".
const kReadyMidway int64 = 2

// kCommentMaxChars is the cap of the comment in code points: the list row is a short line.
const kCommentMaxChars = 40

// utf8At is utf8At(raw, i), the code point at i and its length in bytes, false for anything
// that is not shortest-form UTF-8 of a scalar value.
func utf8At(raw string, i int) (uint32, int, bool) {
	lead := raw[i]
	if lead < 0x80 {
		return uint32(lead), 1, true
	}
	n := 0
	var cp uint32
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		n, cp = 2, uint32(lead&0x1F)
	case lead >= 0xE0 && lead <= 0xEF:
		n, cp = 3, uint32(lead&0x0F)
	case lead >= 0xF0 && lead <= 0xF4:
		n, cp = 4, uint32(lead&0x07)
	default:
		return 0, 0, false
	}
	if i+n > len(raw) {
		return 0, 0, false
	}
	for k := 1; k < n; k++ {
		if raw[i+k]&0xC0 != 0x80 {
			return 0, 0, false
		}
		cp = cp<<6 | uint32(raw[i+k]&0x3F)
	}
	minimum := [5]uint32{0, 0, 0x80, 0x800, 0x10000}
	if cp < minimum[n] || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF) {
		return 0, 0, false
	}
	return cp, n, true
}

// sanitizeComment is sanitizeComment(raw): the client renders the <color=...>/<br> markup of
// labels, so a comment loses its "<", ">" and control characters, is trimmed and capped;
// never rejected for its content.
func sanitizeComment(raw string) string {
	var out strings.Builder
	chars := 0
	for i := 0; i < len(raw) && chars < kCommentMaxChars; {
		lead := raw[i]
		cp, n, ok := utf8At(raw, i)
		if !ok {
			break // not UTF-8: keep what was valid so far
		}
		// C0 and C1 controls, DEL, and the line and paragraph separators.
		control := cp < 0x20 || (cp >= 0x7F && cp <= 0x9F) || cp == 0x2028 || cp == 0x2029
		if !control && lead != '<' && lead != '>' {
			out.WriteString(raw[i : i+n])
			chars++
		}
		i += n
	}
	return strings.Trim(out.String(), " ")
}

// isPassword is isPassword(password), empty or four digits.
func isPassword(password string) bool {
	if password == "" {
		return true
	}
	if len(password) != 4 {
		return false
	}
	for i := 0; i < len(password); i++ {
		if password[i] < '0' || password[i] > '9' {
			return false
		}
	}
	return true
}

// worldExists is worldExists(worldId).
func worldExists(worldID string) bool {
	for _, world := range theCache().RaidWorldMst() {
		if itoa(int32(world.ID)) == worldID {
			return true
		}
	}
	return false
}

// knownPlaystyle is knownPlaystyle(playstyleId), "1" (RaidPlaystyleMst "Not Specified") for
// an unknown id.
func knownPlaystyle(playstyleID string) string {
	for _, style := range theCache().RaidPlaystyleMst() {
		if itoa(int32(style.ID)) == playstyleID {
			return playstyleID
		}
	}
	return "1"
}

// roomForm is struct RoomForm, the validated 8iBuZa3n node of a creation or edit.
type roomForm struct {
	op            int32
	worldID       string
	roomID        string
	playstyleID   string
	comment       string
	password      string
	applyPassword bool
	minRc         int32
	minLv         int32
	missionID     string
	kick          int32
	midway        int32
	autoJoin      int32
}

// readRoomForm is readRoomForm(req).
func readRoomForm(req *gme.RaidRequest) roomForm {
	node := req.Node("8iBuZa3n")
	flag := func(key string) int32 {
		if gme.RaidRequestNumberOf(node, key, 0) == 1 {
			return 1
		}
		return 0
	}
	var form roomForm
	form.op = int32(gme.RaidRequestNumberOf(node, "mnZ5K4Ii", 0))
	form.worldID = gme.RaidRequestTextOf(node, "43hMuY2I")
	form.roomID = gme.RaidRequestTextOf(node, "8VYd6xSX")
	form.playstyleID = knownPlaystyle(gme.RaidRequestTextOf(node, "NQR1Vd3t"))
	form.comment = sanitizeComment(gme.RaidRequestTextOf(node, "WDUyI85C"))
	form.password = gme.RaidRequestTextOf(node, "4WSu1irc")
	// nXCf2FE9: 1 on creation; on edit RaidInfo::getSelPassFlg. DEDUCED: "apply the password
	// field", absent = keep the stored one.
	form.applyPassword = form.op == kOpCreate || gme.RaidRequestNumberOf(node, "nXCf2FE9", 0) == 1
	form.minRc = max(1, int32(gme.RaidRequestNumberOf(node, "wYmg52xp", 1)))
	form.minLv = max(1, int32(gme.RaidRequestNumberOf(node, "0TfXnP3m", 1)))
	form.missionID = gme.RaidRequestTextOf(node, "j28VNcUW")
	form.kick = flag("j3sGA1zt")
	form.midway = flag("1Txpza2u")
	form.autoJoin = flag("KQA1oWj7")
	return form
}

// formRefusal is formRefusal(form, user, level), why the caller cannot set up a room this way
// ("" = fine).
func formRefusal(form roomForm, user gmeraid.RaidUser, level int32) string {
	if form.op != kOpCreate && form.op != kOpEdit {
		return "This Room could not be updated."
	}
	if !worldExists(form.worldID) {
		return "This Room is no longer available."
	}
	if form.minRc > user.Rc {
		return "You can't select a class higher than yours."
	}
	if form.minLv > level {
		return "You can't require a level higher than yours."
	}
	if form.applyPassword && !isPassword(form.password) {
		return "The password must be 4 digits."
	}
	if form.missionID != "" {
		if mission := gmeraid.FindMission(form.missionID); mission == nil || int32(mission.RcID) > user.Rc {
			return "Your Raid Class is too low for that quest."
		}
	}
	return ""
}

// roomAndUser is roomAndUser(name, userId, roomId), ROOM + USER, the response of the
// creation/edit and of RaidEnter.
func roomAndUser(ctx context.Context, name, userID, roomID string) (handlers.HandleResult, error) {
	resp, err := gmeraid.RoomResp(ctx, theDb(), userID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(resp.Rooms) == 0 {
		return handlers.RefuseToRetry("This Room is no longer available.", name+": room gone"), nil
	}
	info, err := gmeraid.UserInfoResp(ctx, theDb(), userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.User = &[]packets.RaidUserInfo{info.User}
	party, err := gmeraid.RoomPartyGroup(ctx, theDb(), roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, party), nil
}

// createRoom is createRoom(tx, userId, form).
func createRoom(ctx context.Context, tx db.Database, userID string, form roomForm) (string, error) {
	user, err := gmeraid.LoadRaidUser(ctx, tx, userID)
	if err != nil {
		return "", err
	}
	if user.LoginRoomID != "" {
		if err := gmeraid.LeaveRoom(ctx, tx, userID, user.LoginRoomID); err != nil {
			return "", err
		}
	}
	now := gmeraid.NowSeconds()
	passwordFlg := int32(0)
	if form.password != "" {
		passwordFlg = 1
	}
	created, err := tx.Exec(ctx,
		"INSERT INTO raid_room(world_id, master_user_id, mission_id, quick_start, status, playstyle_id, comment,"+
			" password, password_flg, min_rc, min_lv, kick_flg, midway_joinable, quick_matching, created_at, updated_at)"+
			" VALUES ($1, $2, $3, 0, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING room_id;",
		form.worldID, userID, form.missionID, gmeraid.KRoomLobby, form.playstyleID, form.comment, form.password,
		passwordFlg, form.minRc, form.minLv, form.kick, form.midway, form.autoJoin, now, now)
	if err != nil {
		return "", err
	}
	roomID := itoa(created.At(0).Int64("room_id"))
	if _, err := tx.Exec(ctx,
		"INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen) VALUES ($1, $2, 0, $3, $4);",
		roomID, userID, now, now); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx,
		"UPDATE raid_user SET login_world_id = $1, login_room_id = $2 WHERE user_id = $3;",
		form.worldID, roomID, userID); err != nil {
		return "", err
	}
	return roomID, nil
}

// editRoom is editRoom(tx, userId, form), edits an open room whose master is the caller; ""
// on success, otherwise the rejection.
func editRoom(ctx context.Context, tx db.Database, userID string, form roomForm) (string, error) {
	rooms, err := tx.Exec(ctx,
		"SELECT master_user_id, status, mission_id, quick_start FROM raid_room WHERE room_id = $1 AND status != $2;",
		form.roomID, gmeraid.KRoomClosed)
	if err != nil {
		return "", err
	}
	if rooms.Empty() || rooms.At(0).Int32("quick_start") == 1 {
		return "This Room is no longer available.", nil
	}
	if rooms.At(0).String("master_user_id") != userID {
		return "Changes can only be made by the Room Master.", nil
	}
	newMission := form.missionID != rooms.At(0).String("mission_id")
	if rooms.At(0).Int32("status") == gmeraid.KRoomInField && newMission {
		return "The quest cannot be changed while it is under way.", nil
	}
	if newMission && form.missionID != "" {
		// The same checks as RaidMissionSelect: everyone already inside can play it, and it
		// has room for them.
		mission := gmeraid.FindMission(form.missionID)
		rc := int32(1)
		if mission != nil {
			rc = int32(mission.RcID)
		}
		members, err := tx.Exec(ctx,
			"SELECT COUNT(*) AS n, COALESCE(SUM(CASE WHEN COALESCE(u.rc, 1) < $1 THEN 1 ELSE 0 END), 0) AS low"+
				" FROM raid_room_member m LEFT JOIN raid_user u ON u.user_id = m.user_id"+
				" WHERE m.room_id = $2 AND m.kicked = 0;",
			rc, form.roomID)
		if err != nil {
			return "", err
		}
		if members.At(0).Int32("low") > 0 {
			return "A member's Raid Class is too low for that quest.", nil
		}
		if members.At(0).Int32("n") > gmeraid.RoomCapacity(form.missionID) {
			return "That quest has room for fewer players than are in this Room.", nil
		}
	}
	// The kick flag is set at creation: not in this UPDATE, whatever the client sends.
	if _, err := tx.Exec(ctx,
		"UPDATE raid_room SET playstyle_id = $1, comment = $2, min_rc = $3, min_lv = $4, mission_id = $5,"+
			" midway_joinable = $6, quick_matching = $7, updated_at = $8 WHERE room_id = $9;",
		form.playstyleID, form.comment, form.minRc, form.minLv, form.missionID, form.midway, form.autoJoin,
		gmeraid.NowSeconds(), form.roomID); err != nil {
		return "", err
	}
	if newMission {
		if _, err := tx.Exec(ctx,
			"UPDATE raid_room_member SET ready = 0 WHERE room_id = $1 AND user_id != $2;", form.roomID, userID); err != nil {
			return "", err
		}
	}
	if form.applyPassword {
		passwordFlg := int32(0)
		if form.password != "" {
			passwordFlg = 1
		}
		if _, err := tx.Exec(ctx,
			"UPDATE raid_room SET password = $1, password_flg = $2 WHERE room_id = $3;",
			form.password, passwordFlg, form.roomID); err != nil {
			return "", err
		}
	}
	return "", nil
}

// Entries into password rooms per player and window (E50).
const (
	kMaxPasswordTries     = 10
	kPasswordWindowSec    = 600
	kTooManyPasswordTries = "Too many password attempts. Please try again later."
)

// enterRefusal is enterRefusal(tx, user, level, roomId, worldId, password), the checks of
// RaidEnter (4.3 steps 1 and 3 to 7) ("" = can enter).
func enterRefusal(ctx context.Context, tx db.Database, user gmeraid.RaidUser, level int32, roomID, worldID, password string) (string, error) {
	rooms, err := tx.Exec(ctx,
		"SELECT world_id, quick_start, password, min_rc, min_lv, status, midway_joinable, mission_started_at,"+
			" mission_id, master_user_id FROM raid_room WHERE room_id = $1 AND status != $2;",
		roomID, gmeraid.KRoomClosed)
	if err != nil {
		return "", err
	}
	if rooms.Empty() || rooms.At(0).Int32("quick_start") == 1 ||
		(worldID != "" && rooms.At(0).String("world_id") != worldID) {
		return "This Room is no longer available.", nil
	}
	room := rooms.At(0)
	// A room on the other side of the Sandbox line does not exist for this player.
	same, err := gme.Sandbox.SamePool(ctx, tx, user.UserID, room.String("master_user_id"))
	if err != nil {
		return "", err
	}
	if !same {
		return "This Room is no longer available.", nil
	}
	kicked, err := tx.Exec(ctx,
		"SELECT 1 FROM raid_room_member WHERE room_id = $1 AND user_id = $2 AND kicked = 1;", roomID, user.UserID)
	if err != nil {
		return "", err
	}
	if !kicked.Empty() {
		return "You cannot rejoin this Room.", nil
	}
	// The password has four digits: a player gets kMaxPasswordTries entries into password rooms
	// per kPasswordWindowSec, so it cannot be guessed by trying them all (intended deviation
	// E50).
	if room.String("password") != "" && !gme.AllowRate("raidpw", user.UserID, kMaxPasswordTries, kPasswordWindowSec) {
		return kTooManyPasswordTries, nil
	}
	if room.String("password") != password {
		return "The password is incorrect.", nil
	}
	links, err := gmeraid.BlackListLinks(ctx, tx, user.UserID)
	if err != nil {
		return "", err
	}
	members, err := tx.Exec(ctx, "SELECT user_id FROM raid_room_member WHERE room_id = $1 AND kicked = 0;", roomID)
	if err != nil {
		return "", err
	}
	for _, member := range members.Rows() {
		if links.Contains(member.String("user_id")) {
			return "You cannot join this Room.", nil
		}
	}
	mission := gmeraid.FindMission(room.String("mission_id"))
	if user.Rc < room.Int32("min_rc") || level < room.Int32("min_lv") ||
		(mission != nil && int32(mission.RcID) > user.Rc) {
		return "You do not meet this Room's requirements.", nil
	}
	if room.Int32("status") == gmeraid.KRoomInField &&
		(room.Int32("midway_joinable") != 1 ||
			gmeraid.NowSeconds() >= room.Int64("mission_started_at")+int64(gmeraid.KMidwayJoinWindowSec)) {
		return "You cannot join that Room's current Quest.", nil
	}
	return "", nil
}

// RaidRoomList is HANDLEF(RaidRoomList) (YF9UQpn6), search (1), friends (2), auto (3), guild
// (4).
func RaidRoomList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	search := gmeraid.ReadRoomSearch(call.req)
	var resp packets.RaidRoomListResp
	// SearchRooms prunes every room it judges: one transaction for the whole.
	err = func() error {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return err
		}
		defer tx.Release()
		if resp.Rooms, err = gmeraid.SearchRooms(ctx, tx, call.identity, search); err != nil {
			return err
		}
		if !gme.CommitTransaction(tx) {
			logError("RaidRoomList: prune of the searched rooms did not commit")
		}
		return nil
	}()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("RaidRoomList: type " + itoa(search.Type) + " for " + call.identity.UserID + ": " +
		itoa(len(resp.Rooms)) + " row(s)")
	return reply(&resp, ""), nil
}

// RaidUpDataRoomInfo is HANDLEF(RaidUpDataRoomInfo) (52H0dkjv), create (op 1) or edit
// (op 2) a room.
func RaidUpDataRoomInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	form := readRoomForm(call.req)
	user, err := gmeraid.LoadRaidUser(ctx, theDb(), userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	profile, err := gmeraid.LoadProfile(ctx, theDb(), userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if why := formRefusal(form, user, profile.Level); why != "" {
		return handlers.RefuseToRetry(why, "RaidUpDataRoomInfo: "+userID+": "+why), nil
	}

	roomID := form.roomID
	refusal, err := func() (*handlers.HandleResult, error) {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return nil, err
		}
		defer tx.Release()
		refusal := ""
		if form.op == kOpCreate {
			roomID, err = createRoom(ctx, tx, userID, form)
		} else {
			refusal, err = editRoom(ctx, tx, userID, form)
		}
		if err != nil {
			return nil, err
		}
		if refusal != "" {
			_ = tx.Rollback()
			r := handlers.RefuseToRetry(refusal, "RaidUpDataRoomInfo: "+userID+": "+refusal)
			return &r, nil
		}
		if !gme.CommitTransaction(tx) {
			r := handlers.RefuseToRetry("The Room could not be saved. Please try again.",
				"RaidUpDataRoomInfo: commit failed for "+userID)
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
	verb := " edited"
	if form.op == kOpCreate {
		verb = " opened"
	}
	logInfo("RaidUpDataRoomInfo: " + userID + verb + " room " + roomID + " (mission '" + form.missionID + "')")
	return roomAndUser(ctx, "RaidUpDataRoomInfo", userID, roomID)
}

// RaidEnter is HANDLEF(RaidEnter) (yZReG75i), join a room by its id (search list, auto, a
// friend's room). Checks in the order of 4.3; "full" is decided by the INSERT itself.
func RaidEnter(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	roomID := call.req.Text("8iBuZa3n", "8VYd6xSX")
	refuse := func(message string) handlers.HandleResult {
		return handlers.RefuseToRetry(message, "RaidEnter: "+userID+" refused room '"+roomID+"': "+message)
	}
	if roomID == "" {
		return refuse("This Room is no longer available."), nil
	}

	refusal, err := func() (*handlers.HandleResult, error) {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return nil, err
		}
		defer tx.Release()
		if err := gmeraid.PruneRoom(ctx, tx, roomID); err != nil {
			return nil, err
		}
		// A resent RaidEnter must not fail: already inside is a success.
		active, err := gmeraid.IsActiveMember(ctx, tx, roomID, userID)
		if err != nil {
			return nil, err
		}
		if !active {
			user, err := gmeraid.LoadRaidUser(ctx, tx, userID)
			if err != nil {
				return nil, err
			}
			profile, err := gmeraid.LoadProfile(ctx, tx, userID)
			if err != nil {
				return nil, err
			}
			why, err := enterRefusal(ctx, tx, user, profile.Level, roomID,
				call.req.Text("8iBuZa3n", "43hMuY2I"), call.req.Text("8iBuZa3n", "4WSu1irc"))
			if err != nil {
				return nil, err
			}
			if why != "" {
				_ = tx.Rollback()
				r := refuse(why)
				return &r, nil
			}
			if user.LoginRoomID != "" && user.LoginRoomID != roomID {
				if err := gmeraid.LeaveRoom(ctx, tx, userID, user.LoginRoomID); err != nil {
					return nil, err
				}
			}
			mission, err := tx.Exec(ctx, "SELECT mission_id FROM raid_room WHERE room_id = $1;", roomID)
			if err != nil {
				return nil, err
			}
			missionID := ""
			if !mission.Empty() {
				missionID = mission.At(0).String("mission_id")
			}
			joined, err := tx.Exec(ctx,
				"INSERT INTO raid_room_member(room_id, user_id, ready, joined_at, last_seen)"+
					" SELECT $1, $2, 0, $3, $4 WHERE (SELECT COUNT(*) FROM raid_room_member"+
					" WHERE room_id = $5 AND kicked = 0) < $6 RETURNING user_id;",
				roomID, userID, gmeraid.NowSeconds(), gmeraid.NowSeconds(), roomID, gmeraid.RoomCapacity(missionID))
			if err != nil {
				return nil, err
			}
			if joined.Empty() {
				_ = tx.Rollback()
				r := refuse("This Room is full.")
				return &r, nil
			}
		}
		if _, err := tx.Exec(ctx,
			"UPDATE raid_user SET login_world_id = (SELECT world_id FROM raid_room WHERE room_id = $1),"+
				" login_room_id = $2 WHERE user_id = $3;",
			roomID, roomID, userID); err != nil {
			return nil, err
		}
		if !gme.CommitTransaction(tx) {
			r := refuse("The Room could not be joined. Please try again.")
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
	logInfo("RaidEnter: " + userID + " is in room " + roomID)
	return roomAndUser(ctx, "RaidEnter", userID, roomID)
}

// RaidUpDataUserReady is HANDLEF(RaidUpDataUserReady) (vmdA2GD8), 0 not ready, 1 ready, 2 go
// now (the master is already in the quest: arrival during the quest, or a member ready
// late).
func RaidUpDataUserReady(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	roomID := call.roomID
	active, err := gmeraid.IsActiveMember(ctx, theDb(), roomID, userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !active {
		if err := gmeraid.ForgetRoom(ctx, theDb(), userID, roomID); err != nil {
			return handlers.HandleResult{}, err
		}
		return handlers.RefuseToRetry("This Room is no longer available.",
			"RaidUpDataUserReady: "+userID+" is not in room '"+roomID+"'"), nil
	}
	target := call.req.Text("uwH62EZy", "h7eY3sAK")
	ready := gme.RaidRequestNumberOf(call.req.Node("uwH62EZy"), "uX87tAZB", -1)
	if (target != "" && target != userID) || ready < 0 || ready > kReadyMidway {
		return handlers.RefuseToRetry("Your status could not be changed.",
			"RaidUpDataUserReady: "+userID+" sent ready "+itoa(ready)+" for '"+target+"'"), nil
	}

	// Declaring oneself ready commits to starting, which costs a raid orb: a member without an
	// orb learns it now, not when the master starts.
	user, err := gmeraid.LoadRaidUser(ctx, theDb(), userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if ready >= 1 && user.Aube <= 0 {
		return handlers.RefuseToRetry("You have no Raid Orbs left.",
			"RaidUpDataUserReady: "+userID+" has no aube"), nil
	}
	if ready == kReadyMidway {
		why, err := midwayRefusal(ctx, theDb(), roomID, userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if why != "" {
			return handlers.RefuseToRetry("You cannot join this Quest.", "RaidUpDataUserReady: "+why), nil
		}
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_room_member SET ready = $1, mission_status = $2 WHERE room_id = $3 AND user_id = $4;",
			int32(kReadyMidway), gmeraid.KRunRunning, roomID, userID); err != nil {
			return handlers.HandleResult{}, err
		}
	} else {
		if _, err := theDb().Exec(ctx,
			"UPDATE raid_room_member SET ready = $1 WHERE room_id = $2 AND user_id = $3 AND mission_status = 0;",
			ready, roomID, userID); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo("RaidUpDataUserReady: " + userID + " ready " + itoa(ready) + " in room " + roomID)
	resp, err := gmeraid.RoomResp(ctx, theDb(), userID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}

// RaidRoomKick is HANDLEF(RaidRoomKick) (Xbgen5J8), the master kicks a member from the
// lobby. The target keeps a kick row (no return) and loses its connection ids at once; it
// sees the notice at its next poll and answers it with RaidExit.
func RaidRoomKick(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	call, err := openRoomCall(ctx, json)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	userID := call.identity.UserID
	roomID := call.roomID
	target := call.req.Text("uwH62EZy", "h7eY3sAK")
	refuse := func(message string) handlers.HandleResult {
		return handlers.RefuseToRetry(message, "RaidRoomKick: "+userID+" -> "+target+": "+message)
	}
	refusal, err := func() (*handlers.HandleResult, error) {
		tx, err := gme.NewTransaction(ctx, theDb())
		if err != nil {
			return nil, err
		}
		defer tx.Release()
		rooms, err := tx.Exec(ctx,
			"SELECT master_user_id, kick_flg FROM raid_room WHERE room_id = $1 AND status != $2;",
			roomID, gmeraid.KRoomClosed)
		if err != nil {
			return nil, err
		}
		member, err := tx.Exec(ctx,
			"SELECT mission_status FROM raid_room_member WHERE room_id = $1 AND user_id = $2 AND kicked = 0;",
			roomID, target)
		if err != nil {
			return nil, err
		}
		why := ""
		switch {
		case rooms.Empty() || rooms.At(0).String("master_user_id") != userID:
			why = "Changes can only be made by the Room Master."
		case rooms.At(0).Int32("kick_flg") != 1:
			why = "Kick function unavailable."
		case target == "" || target == userID || member.Empty():
			why = "That player is no longer in this Room."
		case member.At(0).Int32("mission_status") != 0:
			why = "That player is on a Quest."
		}
		if why == "" {
			// The decisive conditions are repeated in the write itself.
			kicked, err := tx.Exec(ctx,
				"UPDATE raid_room_member SET kicked = 1, ready = 0 WHERE room_id = $1 AND user_id = $2 AND kicked = 0"+
					" AND mission_status = 0 AND EXISTS (SELECT 1 FROM raid_room WHERE room_id = $3 AND master_user_id = $4"+
					" AND kick_flg = 1 AND status != $5);",
				roomID, target, roomID, userID, gmeraid.KRoomClosed)
			if err != nil {
				return nil, err
			}
			if kicked.AffectedRows() == 0 {
				why = "That player is no longer in this Room."
			}
		}
		if why != "" {
			_ = tx.Rollback()
			r := refuse(why)
			return &r, nil
		}
		if err := gmeraid.ForgetRoom(ctx, tx, target, roomID); err != nil {
			return nil, err
		}
		if !gme.CommitTransaction(tx) {
			r := refuse("The player could not be expelled. Please try again.")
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
	logInfo("RaidRoomKick: " + userID + " expelled " + target + " from room " + roomID)
	resp, err := gmeraid.RoomResp(ctx, theDb(), userID, roomID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return reply(&resp, ""), nil
}
