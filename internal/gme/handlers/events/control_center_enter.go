package events

// Port of gme/handlers/ControlCenterEnter.cpp: ControlCenterEnter (uYF93Mhc), sent by
// LoginScene and RandallSummonScene; its response (C7J9hbmr) sets up the Brave Slots machine
// from login. THE THREE FIELDS TRAVEL AS JSON STRINGS: each one is serialized separately
// (info, images, reels of brave_slots.json) then embedded.

import (
	"context"
	"strings"

	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ControlCenterEnter", ControlCenterEnter) }

// writeVector is glz::write_json of a std::vector<T>.
func writeVector[T any, P interface {
	*T
	packets.Packet
}](s []T) string {
	parts := make([]string, len(s))
	for i := range s {
		parts[i] = string(packets.Marshal(P(&s[i])))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// ControlCenterEnter implements HANDLEF(ControlCenterEnter).
func ControlCenterEnter(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	stored := theCache().BraveSlotsResp()

	var resp packets.ControlCenterEnterResp
	resp.Slotgame.GameInfo = string(packets.Marshal(&stored.Info))
	resp.Slotgame.Pictures = writeVector(stored.Pictures)
	// The reel strips: mandatory (an empty list crashes the screen).
	resp.Slotgame.Reels = writeVector(stored.Reels)

	return handlers.SuccessPacket(&resp), nil
}
