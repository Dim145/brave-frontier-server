package challenge

// Port of gme/handlers/ChallengeArenaResetInfo.cpp: the arena timers, with the Colosseum hub
// groups grafted after them (hub 1801 sends only this request before its banner opens Class
// Select / Top, which read the classes without checking).
//
// Without this handler the client received GmeError{cmd=Close} and resent the request every
// frame. daily_cooling_end one hour after server_time keeps it from resending every second
// (provisional value from the C++).

import (
	"context"
	"time"

	"bfserver/internal/gme"
	gmechallenge "bfserver/internal/gme/challenge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("ChallengeArenaResetInfo", ChallengeArenaResetInfo) }

// ChallengeArenaResetInfo implements HANDLEF(ChallengeArenaResetInfo).
func ChallengeArenaResetInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var resp packets.ChallengeArenaResetInfoResp
	// floor<milliseconds>(system_clock::now()), then + 1h.
	now := gme.SystemClock()
	resp.ResetInfo.ServerTime = packets.DatetimeUnix(now.UnixMilli())
	resp.ResetInfo.DailyCoolingEnd = resp.ResetInfo.ServerTime + packets.DatetimeUnix(time.Hour/time.Millisecond)
	buffer := string(packets.Marshal(&resp))

	// The two responses share no key: the objects are joined as they are.
	// Nothing here may make the timers response fail.
	err := catchStd(func() error {
		var req packets.ArenaPlainReq
		if packets.Unmarshal([]byte(json), &req) != nil {
			return nil
		}
		database := handlers.TheDb()
		identity, err := userIdentity(ctx, database, req.LoginInfo)
		if err != nil {
			return err
		}
		hub, err := gmechallenge.Colosseum.HubBody(ctx, database, identity)
		if err != nil {
			return err
		}
		if len(buffer) > 2 && len(hub) > 2 {
			buffer = buffer[:len(buffer)-1] + "," + hub[1:]
		}
		return nil
	})
	if err != nil {
		logWarn("ChallengeArenaResetInfo: no Colosseum rows: " + err.Error())
	}
	return handlers.Success(buffer), nil
}
