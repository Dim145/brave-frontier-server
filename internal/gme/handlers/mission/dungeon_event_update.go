package mission

// Port of gme/handlers/DungeonEventUpdate.cpp: DungeonEventUpdate (BjAt1D6b), which
// stores the client's scene markers, UpdatePermitPlaceInfo (the current PermitPlace
// snapshot), and the two requests that return {} (UpdateEventInfo,
// Chronology).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("DungeonEventUpdate", DungeonEventUpdate)
	handlers.Register("UpdatePermitPlaceInfo", UpdatePermitPlaceInfo)
	handlers.Register("UpdateEventInfo", UpdateEventInfo)
	handlers.Register("Chronology", Chronology)
}

// DungeonEventUpdate is HANDLEF(DungeonEventUpdate). Sent on entering the Grand Gaia
// map; carries the list of scene intros already played (9yVsu21R) and the
// composite marker N4XVE1uA, both stored as they are. Response {} whatever
// happens: the client crashes outside the cutscene if the request fails.
func DungeonEventUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("DungeonEventUpdate: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.DungeonEventUpdateReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("DungeonEventUpdate: parse error: " + err.Error())
	}

	reported := req.LoginInfo.SpecialScenarioInfo
	reportedScenario := ""
	if req.LoginInfo.ScenarioInfo != nil {
		reportedScenario = *req.LoginInfo.ScenarioInfo
	}

	if reported != "" || reportedScenario != "" {
		// try { … } catch (const std::exception&): logged, response {} anyway.
		err := handlers.Catch(func() error {
			identity, err := userIdentity(ctx, req.LoginInfo)
			if err != nil {
				return err
			}
			// The same storage as any request that sends them.
			if err := gme.StoreClientScenarioMarkers(ctx, theDb(), identity, reported, reportedScenario); err != nil {
				return err
			}
			logInfo("DungeonEventUpdate: stored scene-intro list \"" + reported +
				"\", scenario marker \"" + reportedScenario + "\"")
			return nil
		})
		if err != nil {
			// gme::SessionError derives from std::runtime_error: caught too.
			logWarn("DungeonEventUpdate: could not store scenario state: " + err.Error())
		}
	}

	return handlers.Success("{}"), nil
}

// UpdatePermitPlaceInfo is HANDLEF(UpdatePermitPlaceInfo), the client asks for a
// refresh: the same replacement of the current state as MissionEnd.
func UpdatePermitPlaceInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UpdatePermitPlaceInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var resp packets.UpdatePermitPlaceInfoResp
	body := string(packets.Marshal(&resp))
	permit, err := gmemission.BuildPermitPlace(ctx, theDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmemission.InjectPermitPlace(&body, permit); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}

// UpdateEventInfo is HANDLEF(UpdateEventInfo), returns {}.
func UpdateEventInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UpdateEventInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.
	return handlers.Success("{}"), nil
}

// Chronology is HANDLEF(Chronology), returns {}.
func Chronology(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("Chronology: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.
	return handlers.Success("{}"), nil
}
