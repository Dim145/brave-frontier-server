package boot

// Port of gme/handlers/HomeInfo.cpp: HomeInfo (NiYWKdzs), the client's request when it
// ENTERS the home screen. That is where the unit cache is rebuilt (key 4ceMWH6k, whose list
// readParam empties: safe only at a scene boundary).
//
// Intended deviation (E62): the list is left out when the phone already holds it, otherwise it
// overwrites the favorites and the artworks that the client has not sent yet (sent_units.go).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("HomeInfo", HomeInfo) }

// HomeInfo is HANDLEF(HomeInfo).
func HomeInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.HomeInfoReq
	_ = handlers.ReadRequest("HomeInfo", json, &req)

	d := handlers.TheDb()
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var resp packets.HomeInfoResp

	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	// The energy recharge threshold of the header follows the max energy (see UserInfo).
	resp.EnergyRecover.ActionPointThreshold = resp.TeamInfo.MaxActionPoint

	// The same read as UserInfo at login.
	units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, d, "user_units",
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.UnitInfo = units.Data

	// Intended deviation (E62). BF_KEEP_UNIT_CHOICES=false: the C++ response.
	var out packets.Packet = &resp
	kept := false
	if gme.KeepUnitChoices() {
		digest := digestUnits(resp.UnitInfo)
		if kept = sentUnitLists.holds(ctx, identity.UserID, req.LoginInfo, digest); kept {
			out = &packets.HomeInfoLightResp{TeamInfo: resp.TeamInfo, EnergyRecover: resp.EnergyRecover}
		} else {
			sentUnitLists.record(ctx, identity.UserID, req.LoginInfo, digest)
		}
	}
	if kept {
		logInfo("HomeInfo: the client already holds its " + itoa(len(resp.UnitInfo)) + " unit(s), list left out")
	} else {
		logInfo("HomeInfo: rebuilt unit cache — " + itoa(len(resp.UnitInfo)) + " unit(s)")
	}

	// Go extension (X15, batch B4): the native bundles of the Shop menu, at each entry into the
	// home screen; no block without an open native offer nor with BF_SHOP disabled (C++ response).
	body := string(packets.Marshal(out))
	return handlers.Success(handlers.InjectNativeBundles(ctx, identity.UserID, body)), nil
}
