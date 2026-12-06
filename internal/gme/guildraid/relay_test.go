package guildraid

import (
	"testing"

	"bfserver/internal/realtime"
)

// TestAcceptClientEvent: the hub relays what a game client sends, in the form the other clients
// read, and nothing else.
func TestAcceptClientEvent(t *testing.T) {
	const sender = "Ab12Cd34"
	// The chat message of the game, as read on the wire on the emulator (2026-12-06): the data
	// field of the event, once its JSON string is decoded.
	chat := `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"hello","h_id":"100000000000000001"}}`
	cases := []struct {
		name  string
		event string
		data  string
		want  bool
	}{
		{"chat of the game", EventName, chat, true},
		{"chat with the fields the client may add", EventName,
			`{"user_friend_id":"1234567890","user_name":"Ada","user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"","h_id":"1"}}`, true},
		{"move", EventName, `{"action_type":2201,"action_data":{"point_from":3,"point_to":4}}`, true},
		{"boss damage", EventName, `{"action_type":2205,"action_data":{"eventType":1,"params":[120,0]}}`, true},

		// What made a client crash: a chat without its line id.
		{"chat without h_id", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"hello"}}`, false},
		{"chat with a null h_id", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"hello","h_id":null}}`, false},
		{"chat with a numeric h_id", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"hello","h_id":12}}`, false},
		{"chat with an empty h_id", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"hello","h_id":""}}`, false},
		{"chat without message", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"h_id":"1"}}`, false},
		{"chat with a message that is not a string", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":{"a":1},"h_id":"1"}}`, false},
		{"chat without user_id", EventName, `{"action_type":2101,"action_data":{"message":"hello","h_id":"1"}}`, false},
		{"chat in another member's name", EventName, `{"user_id":"someone","action_type":2101,"action_data":{"message":"hello","h_id":"1"}}`, false},
		{"chat with a numeric user_id", EventName, `{"user_id":7,"action_type":2101,"action_data":{"message":"hello","h_id":"1"}}`, false},

		{"move without point_to", EventName, `{"action_type":2201,"action_data":{"point_from":3}}`, false},
		{"move with a null point", EventName, `{"action_type":2201,"action_data":{"point_from":null,"point_to":4}}`, false},
		{"boss damage without params", EventName, `{"action_type":2205,"action_data":{"eventType":1}}`, false},

		// What only the server sends, and what the client does not know.
		{"map announcement from a member", EventName, `{"action_type":2301,"action_data":{"announcement":"2:1:0:1"}}`, false},
		{"score from a member", EventName, `{"action_type":2401,"action_data":{"room_id":1,"room_score":999999}}`, false},
		{"quest announcement from a member", EventName, `{"action_type":2402,"action_data":{}}`, false},
		{"unknown action", EventName, `{"action_type":9999,"action_data":{}}`, false},

		// The envelope.
		{"another event", "client-other", chat, false},
		{"empty data", EventName, ``, false},
		{"data that is not JSON", EventName, `hello`, false},
		{"data that is an array", EventName, `[2101]`, false},
		{"data that is a string", EventName, `"x"`, false},
		{"no action_type", EventName, `{"action_data":{}}`, false},
		{"action_type as a string", EventName, `{"user_id":"Ab12Cd34","action_type":"2101","action_data":{"message":"hello","h_id":"1"}}`, false},
		{"action_type with a fraction", EventName, `{"action_type":2201.5,"action_data":{"point_from":3,"point_to":4}}`, false},
		{"action_type too long", EventName, `{"action_type":22010000000000000000,"action_data":{"point_from":3,"point_to":4}}`, false},
		{"no action_data", EventName, `{"user_id":"Ab12Cd34","action_type":2101}`, false},
		{"null action_data", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":null}`, false},
		{"action_data as a string", EventName, `{"user_id":"Ab12Cd34","action_type":2101,"action_data":"{}"}`, false},
		{"action_data as an array", EventName, `{"action_type":2201,"action_data":[3,4]}`, false},
	}
	for _, c := range cases {
		got := AcceptClientEvent(realtime.ClientEvent{Channel: "presence-gr-1-x", Event: c.event, UserID: sender, Data: c.data})
		if got != c.want {
			t.Errorf("%s: relayed = %v, want %v", c.name, got, c.want)
		}
	}

	// A chat message as long as the bound passes; one byte more is dropped.
	long := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = 'a'
		}
		return `{"user_id":"Ab12Cd34","action_type":2101,"action_data":{"message":"` + string(b) + `","h_id":"1"}}`
	}
	if !AcceptClientEvent(realtime.ClientEvent{Event: EventName, UserID: sender, Data: long(maxChatMessage)}) {
		t.Error("a chat message of the maximum length is dropped")
	}
	if AcceptClientEvent(realtime.ClientEvent{Event: EventName, UserID: sender, Data: long(maxChatMessage + 1)}) {
		t.Error("a chat message over the maximum length is relayed")
	}
}
