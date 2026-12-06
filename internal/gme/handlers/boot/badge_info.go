package boot

// Port of gme/handlers/BadgeInfo.cpp: BadgeInfo (nJ3A7qFp), the badge singleton requested at
// login, returned under h23iRjGN. Two of its six fields are filled: the number of dungeon keys
// to claim and the string of achievement badges.

import (
	"context"
	"runtime"

	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/handlers/mission"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("BadgeInfo", BadgeInfo) }

// BadgeInfo is HANDLEF(BadgeInfo). A badge must never make the login it comes with fail: any
// exception gives the null badge.
func BadgeInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.BadgeInfoReq
	_ = handlers.ReadRequest("BadgeInfo", json, &req)

	// BadgeInfoResp (the envelope): it carries the h23iRjGN key that the client requires.
	var resp packets.BadgeInfoResp

	if what, failed := catchStd(func() error {
		res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), req.LoginInfo, false, false)
		if err != nil {
			return err
		}
		identity := res.Data
		if identity.UserID == "" {
			return nil
		}
		keys, err := mission.DungeonKeyState(ctx, handlers.TheDb(), identity)
		if err != nil {
			return err
		}
		resp.BadgeInfo.DungeonKeyNum = packets.I32Str(gme.ClaimableKeyCount(keys))

		// The achievement badges (see gme::achievementBadgeData).
		data, err := ev.AchievementBadgeData(ctx, handlers.TheDb(), identity)
		if err != nil {
			return err
		}
		resp.BadgeInfo.BadgeData = data
		return nil
	}); failed {
		logWarn("BadgeInfo: sending the zero badge — " + what)
	}

	return handlers.SuccessPacket(&resp), nil
}

// catchStd: try { fn } catch (const std::exception& ex): every returned error and every error
// panic (ported C++ exceptions, getters of internal/db) are caught; what is the message
// (ex.what()). A Go runtime error (index out of range…) continues: in C++ it would be
// undefined behaviour.
func catchStd(fn func() error) (what string, failed bool) {
	defer func() {
		if r := recover(); r != nil {
			switch e := r.(type) {
			case runtime.Error:
				panic(r) // undefined behaviour in C++, not an exception
			case *util.Exception:
				what, failed = e.What, true
			case error:
				what, failed = e.Error(), true
			default:
				panic(r)
			}
		}
	}()
	if err := fn(); err != nil {
		return err.Error(), true
	}
	return "", false
}
