package boot

// Port of gme/handlers/AreaInfo.cpp: AreaInfo (Zds63G5y), sent when the player taps "Quest"
// on the home screen. The client draws the map from its local MSTs; the response only has to
// not close the session.
//
// Registered here, and not with the missions: a request on the path of a new account (ported
// by batch L1).

import (
	"context"

	"bfserver/internal/gme/handlers"
)

func init() { handlers.Register("AreaInfo", AreaInfo) }

// AreaInfo is HANDLEF(AreaInfo).
func AreaInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("AreaInfo: " + redacted(json))
	return handlers.Success("{}"), nil
}
