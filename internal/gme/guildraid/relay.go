package guildraid

import (
	"bytes"
	"encoding/json"

	"bfserver/internal/realtime"
)

// The relay rule of the hub (realtime.Config.OnClientEvent): what a member may send to the
// other members of its guild's channel.
//
// The game client reads a relayed event without checking it (PusherInterface::response, then
// one handler per action_type): a chat message without its h_id makes the receiving client
// crash in PusherInterface::actionChat (seen on the emulator on 2026-12-06), and a member could
// send the others a map announcement or a score, which only the server sends. So the hub
// relays an event only if a game client sends it and in the form the handlers read:
//
//   - the event is EventName, and its data a JSON object with an integer action_type and an
//     object action_data;
//   - 2101 (chat): user_id is the sender's presence id, action_data holds the strings message
//     and h_id (the form the game sends, read on the emulator);
//   - 2201 (move): action_data holds point_from and point_to;
//   - 2205 (boss damage): action_data holds eventType and params;
//   - anything else is dropped: 2301, 2401 and 2402 come from the server only (announce.go),
//     and the client ignores an action_type it does not know.
//
// The fields of 2201 and 2205 are checked for presence only: their names come from the client's
// code, no event of these two kinds has been read on the wire yet.

// Action types of the channel's single event (PusherInterface::response).
const (
	actionChat       = 2101
	actionMove       = 2201
	actionBossDamage = 2205
)

// Bounds of a chat message: the game's own chat box is far shorter.
const (
	maxChatMessage = 2000
	maxChatLineID  = 64
)

// AcceptClientEvent reports whether the hub may relay a client event to the other members.
func AcceptClientEvent(ev realtime.ClientEvent) bool {
	if ev.Event != EventName {
		return false
	}
	var msg struct {
		UserID     json.RawMessage            `json:"user_id"`
		ActionType json.RawMessage            `json:"action_type"`
		ActionData map[string]json.RawMessage `json:"action_data"`
	}
	if json.Unmarshal([]byte(ev.Data), &msg) != nil || msg.ActionData == nil {
		return false
	}
	var action int
	if !isInteger(msg.ActionType) || json.Unmarshal(msg.ActionType, &action) != nil {
		return false
	}
	switch action {
	case actionChat:
		var sender string
		if json.Unmarshal(msg.UserID, &sender) != nil || sender == "" || sender != ev.UserID {
			return false
		}
		message, ok := jsonText(msg.ActionData["message"])
		if !ok || len(message) > maxChatMessage {
			return false
		}
		line, ok := jsonText(msg.ActionData["h_id"])
		return ok && line != "" && len(line) <= maxChatLineID
	case actionMove:
		return present(msg.ActionData["point_from"]) && present(msg.ActionData["point_to"])
	case actionBossDamage:
		return present(msg.ActionData["eventType"]) && present(msg.ActionData["params"])
	}
	return false
}

// isInteger: a JSON number written without fraction or exponent (2101, not "2101" or 2101.5).
func isInteger(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 9 {
		return false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// jsonText returns the value of a JSON string; false for anything else (absent, null, a number).
func jsonText(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// present: the key is there and its value is not null.
func present(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}
