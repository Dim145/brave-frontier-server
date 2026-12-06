package raid

// Port of gme/common/RaidChat.hpp and RaidChat.cpp: the lobby of raid rooms.
//
// THE LOBBY IS MADE OF STAMPS ONLY. RaidChatScene has no text input: the only sends are
// touchStamp (type "2", the content = the StampMst id in decimal) and touchUserStamp (type
// "5"), plus the scene's resend. The server therefore keeps only a known stamp id.
//
// The client's log only APPENDS (no deduplication), sorted by id then cut at 200: each
// response carries only the rows newer than the cursor the client sends
// (pw38qdui.NLKce95n). The rows live in raid_chat under a global AUTOINCREMENT id. Never
// reject: -4000 in RaidChatScene sends the player back to scene 1201.

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KChatDeltaMax is kChatDeltaMax, rows per response; a client that asks from log 0
// receives the most recent ones.
const KChatDeltaMax int32 = 50

// KChatKeepPerRoom is kChatKeepPerRoom, rows kept per room (the client keeps 200).
const KChatKeepPerRoom int32 = 200

// KChatMinGapMs is kChatMinGapMs, one stamp kept per player every so many milliseconds…
const KChatMinGapMs int64 = 1500

// KChatPerMinute is kChatPerMinute, … and at most so many per sliding minute.
const KChatPerMinute int32 = 20

// KChatResendWindowMs is kChatResendWindowMs: an identical stamp from the same player in
// the same room this recent is the client's resend, not a new message.
const KChatResendWindowMs int64 = 10000

// kStampIds holds every StampMst id (FfZ30yBt), copied from the client's
// F_STAMP_MST_Ver8.json: 100 rows, sorted (binary search).
var kStampIds = [100]int32{
	1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
	11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
	21, 22, 23, 24, 25, 26, 27, 28, 29, 30,
	31, 32, 33, 34, 35, 36, 37, 38, 39, 40,
	41, 42, 43, 44, 45, 46, 47, 48, 50, 51,
	52, 53, 54, 55, 56, 57, 58, 59, 60, 61,
	62, 63, 64, 65, 70, 71, 72, 73, 74, 75,
	76, 77, 78, 79, 80, 81, 82, 83, 84, 85,
	86, 87, 88, 89, 90, 91, 92, 93, 94, 95,
	96, 97, 98, 99, 100, 101, 8000, 8001, 8002, 8003,
}

// The two types the client sends (touchStamp "2", touchUserStamp "5"). "1" is a text
// bubble and "3"/"4" are log rows: never accepted.
const (
	kChatStamp       = "2"
	kChatMemberStamp = "5"
)

// kChatRateWindowMs is the sliding window of kChatPerMinute.
const kChatRateWindowMs int64 = 60_000

// kUnitImgBase is the sender's image in the bubble, the base artwork.
const kUnitImgBase int32 = 1

// kLogTextMax is the longest client text copied into a log line.
const kLogTextMax = 16

// roomKey is roomKey(roomId); raid_chat.room_id is an INTEGER: an id that is not a simple
// positive decimal names no room.
func roomKey(roomID string) (int64, bool) {
	key, n, ok := fromCharsInt64(roomID)
	if roomID == "" || !ok || n != len(roomID) || key <= 0 {
		return 0, false
	}
	return key, true
}

// stampOf is stampOf(content), the named stamp id, accepted only in the form the client
// writes (CommonUtils::IntToString): "7", never "07", "+7" or " 7".
func stampOf(content string) (int32, bool) {
	if content == "" || len(content) > 9 {
		return 0, false
	}
	id, ok := fromCharsInt32Whole(content)
	if !ok || itoa(id) != content {
		return 0, false
	}
	return id, true
}

// isAlnum is std::isalnum of the "C" locale.
func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// logSafe is logSafe(text), a client text fit for a log line: alphanumerics only, short.
func logSafe(text string) string {
	var out []byte
	for i := 0; i < len(text); i++ {
		if len(out) >= kLogTextMax {
			break
		}
		if isAlnum(text[i]) {
			out = append(out, text[i])
		}
	}
	return string(out)
}

// clockText is clockText(createdAtMs), ToSxkU34, drawn as is by RaidChatScene::drawTime:
// "HH:MM" (strftime).
//
// Intended deviation E44: the time in the server's time zone; the C++ writes the UTC time
// (gmtime_r).
func clockText(createdAtMs int64) string {
	return gme.GameTime(createdAtMs / 1000).Format("15:04")
}

// chatRow is chatRow(row, sender).
func chatRow(row db.Row, sender RaidProfile) packets.RaidChatLog {
	var out packets.RaidChatLog
	out.LogID = packets.I64Str(row.Int64("log_id"))
	out.Date = clockText(row.Int64("created_at"))
	out.UserID = row.String("user_id")
	out.UserName = sender.Name
	out.LeaderUnitID = sender.LeaderUnitID
	out.ChatType = row.String("chat_type")
	out.Content = row.String("content")
	out.UnitImgType = packets.I32Str(kUnitImgBase)
	return out
}

// deltaRows is deltaRows(database, room, afterLogId).
func deltaRows(ctx context.Context, database db.Database, room, afterLogID int64) (db.Result, error) {
	if afterLogID > 0 {
		return database.Exec(ctx,
			"SELECT log_id, user_id, chat_type, content, created_at FROM raid_chat"+
				" WHERE room_id = $1 AND log_id > $2 ORDER BY log_id LIMIT $3;",
			room, afterLogID, KChatDeltaMax)
	}
	// A client that holds nothing (a new lobby) receives the end of the log, always from
	// oldest to newest.
	return database.Exec(ctx,
		"SELECT log_id, user_id, chat_type, content, created_at FROM ("+
			"SELECT log_id, user_id, chat_type, content, created_at FROM raid_chat"+
			" WHERE room_id = $1 ORDER BY log_id DESC LIMIT $2) ORDER BY log_id;",
		room, KChatDeltaMax)
}

// isResend is isResend(database, room, userId, chatType, content, now): the same stamp
// from the same player in this room within the last kChatResendWindowMs.
func isResend(ctx context.Context, database db.Database, room int64, userID, chatType, content string, now int64) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_chat WHERE room_id = $1 AND user_id = $2 AND chat_type = $3"+
			" AND content = $4 AND created_at >= $5 LIMIT 1;",
		room, userID, chatType, content, now-KChatResendWindowMs)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// insertWithinRate is insertWithinRate(database, room, userId, chatType, content, now): it
// inserts the row unless the player exceeds the limit. The limit and the write are ONE
// query. Per player, not per room. True when the row is kept.
func insertWithinRate(ctx context.Context, database db.Database, room int64, userID, chatType, content string, now int64) (bool, error) {
	rows, err := database.Exec(ctx,
		"INSERT INTO raid_chat(room_id, user_id, chat_type, content, created_at)"+
			" SELECT $1, $2, $3, $4, $5"+
			" WHERE NOT EXISTS (SELECT 1 FROM raid_chat WHERE user_id = $6 AND created_at > $7)"+
			" AND (SELECT COUNT(*) FROM raid_chat WHERE user_id = $8 AND created_at > $9) < $10"+
			" RETURNING log_id;",
		room, userID, chatType, content, now,
		userID, now-KChatMinGapMs,
		userID, now-kChatRateWindowMs, KChatPerMinute)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// pruneChat is pruneChat(database, room): it keeps the kChatKeepPerRoom most recent rows
// (the client never shows more).
func pruneChat(ctx context.Context, database db.Database, room int64) error {
	// The subquery is the most recent row OUTSIDE the kept window; NULL (nothing deleted)
	// as long as the room has kChatKeepPerRoom or fewer.
	_, err := database.Exec(ctx,
		"DELETE FROM raid_chat WHERE room_id = $1 AND log_id <= (SELECT log_id FROM raid_chat"+
			" WHERE room_id = $2 ORDER BY log_id DESC LIMIT 1 OFFSET $3);",
		room, room, KChatKeepPerRoom)
	return err
}

// IsStampID is isStampId(stampId), a StampMst id.
func IsStampID(stampID int32) bool {
	_, found := slices.BinarySearch(kStampIds[:], stampID)
	return found
}

// ChatRequest is struct ChatRequest, the lobby keys of a SendChat, GetChatLog or
// RaidRoomInfo body ("" / 0 when absent).
type ChatRequest struct {
	RoomID     string // 8iBuZa3n.8VYd6xSX
	ChatType   string // JQ6hW0Ma.8Fj06n3K (SendChat only)
	Content    string // JQ6hW0Ma.3kQUaGx0 (SendChat only)
	AfterLogID int64  // pw38qdui.NLKce95n: the most recent log the client holds
}

// ReadChatRequest is readChatRequest(req).
func ReadChatRequest(req *gme.RaidRequest) ChatRequest {
	var out ChatRequest
	out.RoomID = req.Text("8iBuZa3n", "8VYd6xSX")
	out.ChatType = req.Text("JQ6hW0Ma", "8Fj06n3K")
	out.Content = req.Text("JQ6hW0Ma", "3kQUaGx0")
	out.AfterLogID = gme.RaidRequestNumberOf(req.Node("pw38qdui"), "NLKce95n", 0)
	return out
}

// IsChatMember is isChatMember(database, roomId, userId), true when userId can read and
// write in roomId: a non-kicked member of a room that is not closed (lobby or field).
func IsChatMember(ctx context.Context, database db.Database, roomID, userID string) (bool, error) {
	room, ok := roomKey(roomID)
	if !ok {
		return false, nil
	}
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM raid_room_member m JOIN raid_room r ON r.room_id = m.room_id"+
			" WHERE m.room_id = $1 AND m.user_id = $2 AND m.kicked = 0 AND r.status != $3;",
		room, userID, KRoomClosed)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// ChatDelta is chatDelta(database, roomId, afterLogId), the WCA9VhL3 rows with log_id >
// afterLogId, from oldest to newest, at most kChatDeltaMax; afterLogId <= 0: the
// kChatDeltaMax most recent. Does not check membership.
func ChatDelta(ctx context.Context, database db.Database, roomID string, afterLogID int64) ([]packets.RaidChatLog, error) {
	var out []packets.RaidChatLog
	room, ok := roomKey(roomID)
	if !ok {
		return out, nil
	}
	rows, err := deltaRows(ctx, database, room, afterLogID)
	if err != nil {
		return nil, err
	}

	// A room has a handful of senders: each profile is loaded once.
	senders := map[string]RaidProfile{}
	for _, row := range rows.Rows() {
		userID := row.String("user_id")
		if _, seen := senders[userID]; !seen {
			profile, err := LoadProfile(ctx, database, userID)
			if err != nil {
				return nil, err
			}
			senders[userID] = profile
		}
		out = append(out, chatRow(row, senders[userID]))
	}
	return out, nil
}

// ChatVerdict is enum class ChatVerdict.
type ChatVerdict int

const (
	ChatVerdictStored ChatVerdict = iota
	ChatVerdictResend
	ChatVerdictDropped
)

// PostStamp is postStamp(database, roomId, userId, chatType, content): it validates
// (member, type "2"/"5", content a stamp id), drops a client resend, limits the rate,
// keeps the stamp and trims the room to kChatKeepPerRoom. Never throws for bad input:
// whatever is wrong is Dropped.
func PostStamp(ctx context.Context, database db.Database, roomID, userID, chatType, content string) (ChatVerdict, error) {
	room, roomOK := roomKey(roomID)
	stamp, stampOK := stampOf(content)
	stampType := chatType == kChatStamp || chatType == kChatMemberStamp
	if !roomOK || !stampType || !stampOK || !IsStampID(stamp) {
		// The client only ever sends a stamp id; anything else is a modified client or a
		// test, dropped without rejection.
		logWarn("Raid chat: dropped a non-stamp message from " + userID + " in room " + logSafe(roomID) +
			" (type '" + logSafe(chatType) + "', content '" + logSafe(content) + "')")
		return ChatVerdictDropped, nil
	}
	member, err := IsChatMember(ctx, database, roomID, userID)
	if err != nil {
		return ChatVerdictDropped, err
	}
	if !member {
		// A kick or a closed room can cross the lobby scene; harmless.
		logInfo("Raid chat: " + userID + " is not a member of room " + itoa(room) + "; stamp dropped")
		return ChatVerdictDropped, nil
	}

	now := nowMillis()
	// Before the rate limit: a resend arrives >= 1 s after the original, within
	// kChatMinGapMs, and must still read as "already kept".
	resend, err := isResend(ctx, database, room, userID, chatType, content, now)
	if err != nil {
		return ChatVerdictDropped, err
	}
	if resend {
		return ChatVerdictResend, nil
	}
	stored, err := insertWithinRate(ctx, database, room, userID, chatType, content, now)
	if err != nil {
		return ChatVerdictDropped, err
	}
	if !stored {
		logInfo("Raid chat: " + userID + " is over the rate limit; stamp " + itoa(stamp) + " dropped")
		return ChatVerdictDropped, nil
	}
	if err := pruneChat(ctx, database, room); err != nil {
		return ChatVerdictDropped, err
	}
	return ChatVerdictStored, nil
}

// ForgetRoomChat is forgetRoomChat(database, roomId): it deletes a room's lobby; to be
// called when the room closes.
func ForgetRoomChat(ctx context.Context, database db.Database, roomID string) error {
	room, ok := roomKey(roomID)
	if !ok {
		return nil
	}
	_, err := database.Exec(ctx, "DELETE FROM raid_chat WHERE room_id = $1;", room)
	return err
}
