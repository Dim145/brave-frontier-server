package inventory

// Port of gme/handlers/TownUpdate.cpp: TownUpdate (CuQ5oB8U), the record of taps on the
// resource tiles ("<locationId>:<tapCnt>,…" under EuY6L7AX[0].0mRaAo39). The client has
// already applied the rewards from the pre-drawn list the server gave it; this handler
// validates what the player saw (gme.Town.ApplyTaps) and records the Music House tracks
// bought (events.RecordBoughtSounds).

import (
	"context"

	"bfserver/internal/gme"
	gevents "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("TownUpdate", TownUpdate) }

// TownUpdate is HANDLEF(TownUpdate).
func TownUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("TownUpdate: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.TownUpdateReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		logWarn("TownUpdate: parse error: " + err.Error())
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchStd(func() error {
		taps, err := gme.Town.ApplyTaps(ctx, tx, identity, req.Collect.CollectLog)
		if err != nil {
			return err
		}
		if taps > 0 {
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_team_archive (user_id, town_harvest_cnt) VALUES ($1, $2)"+
					" ON CONFLICT(user_id) DO UPDATE SET town_harvest_cnt = town_harvest_cnt + excluded.town_harvest_cnt;",
				identity.UserID, taps); err != nil {
				return err
			}
		}
		_, err = gevents.RecordBoughtSounds(ctx, tx, identity, req.Collect.BoughtSoundIds)
		return err
	})
	if err != nil {
		_ = tx.Rollback()
		return handlers.Error("Town update failed", what(err)), nil
	}

	return handlers.Success("{}"), nil
}
