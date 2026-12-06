package guildraid

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
)

// Real-time announcements to the rooms of a match against a real guild (batch R9, continued): the
// client receives them on its guild's channel (event client-guildraid) and shows them without
// reloading the map state. Specification: shared notes, raids-guilde-r11-spec.md § C. The
// channel is per guild: 2401 (scores) is sent only if each guild has only one room in the
// match; nothing for the ghost.

// Announcement is a message for a guild's channel.
type Announcement struct {
	GuildID int32
	Data    string // {"action_type":…,"action_data":…}
}

func announcement(actionType int, data any) string {
	b, _ := json.Marshal(map[string]any{"action_type": actionType, "action_data": data})
	return string(b)
}

// OutpostLetter returns the rank (1 to 5) of an outpost among the OUTPOST rows sorted by point.
func OutpostLetter(rows []map[string]string, point int32) int {
	var pts []int
	for _, r := range rows {
		if r["1ZF3zLrC"] == "OUTPOST" {
			n, _ := strconv.Atoi(r["me7eDiXs"])
			pts = append(pts, n)
		}
	}
	sort.Ints(pts)
	for i, p := range pts {
		if p == int(point) {
			return i + 1
		}
	}
	return 0
}

// CaptureAnnouncements: the capture of an outpost by guild g ("2" if it was neutral, "3" if it
// belonged to the rival), to the rival and to the teammates.
func CaptureAnnouncements(g, rival int32, wasNeutral bool, letter int) []Announcement {
	msg := 3
	if wasNeutral {
		msg = 2
	}
	data := announcement(2301, map[string]string{"announcement": fmt.Sprintf("%d:%d:0:%d", msg, g, letter)})
	return []Announcement{{GuildID: rival, Data: data}, {GuildID: g, Data: data}}
}

// BossAnnouncements: the rival boss defeated by guild g, to its teammates only (on the rival's
// side, message 6 would remove the icon of ITS boss, still alive).
func BossAnnouncements(g int32) []Announcement {
	return []Announcement{{GuildID: g, Data: announcement(2301, map[string]string{"announcement": fmt.Sprintf("6:%d:0", g)})}}
}

// ScoreAnnouncements: the scores of both rooms (2401), to both guilds.
func ScoreAnnouncements(g, rival int32, room, rivalRoom, score, rivalScore int64) []Announcement {
	data := announcement(2401, []map[string]int64{{"room_id": room, "room_score": score}, {"room_id": rivalRoom, "room_score": rivalScore}})
	return []Announcement{{GuildID: g, Data: data}, {GuildID: rival, Data: data}}
}

// Publish sends the announcements (mode disabled: nothing); returns the number of connections
// reached.
func Publish(list []Announcement) int {
	h := Hub()
	if h == nil {
		return 0
	}
	n := 0
	for _, a := range list {
		n += h.Publish(ChannelFor(a.GuildID), EventName, a.Data)
	}
	return n
}

// PresentMembers returns the players subscribed to the guild's channel (mode disabled: none).
// Push notifications skip them: real time already talks to them.
func PresentMembers(guildID int32) map[string]bool {
	out := map[string]bool{}
	if h := Hub(); h != nil {
		for _, m := range h.Members(ChannelFor(guildID)) {
			out[m.UserID] = true
		}
	}
	return out
}
