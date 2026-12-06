package boot

// Port of gme/handlers/UserEnteredFeature.cpp: UserEnteredFeature, a screen visit
// (a single one under 2386Diw1). History only: nothing is unlocked or paid.

import (
	"context"

	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("UserEnteredFeature", UserEnteredFeature) }

// UserEnteredFeature ports HANDLEF(UserEnteredFeature).
func UserEnteredFeature(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UserEnteredFeatureReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Invalid feature visit"), nil
	}
	if len(req.EnteredFeatures) != 1 {
		return handlers.Error("Expected one feature visit"), nil
	}
	visit := req.EnteredFeatures[0]
	if visit.FeatureID < 0 || visit.DungeonID < 0 ||
		(visit.FeatureID == 0 && visit.DungeonID == 0) || visit.NewFlg != 0 {
		return handlers.Error("Invalid feature visit values"), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	// The transaction lives until the handler exits (destruction of the shared_ptr).
	defer tx.Release()

	var body string
	err = catchRollback(tx, func() error {
		if _, err := tx.Exec(ctx,
			"INSERT INTO user_entered_features(user_id,feature_id,dungeon_id) "+
				"VALUES ($1,$2,$3) ON CONFLICT(user_id,feature_id,dungeon_id) DO NOTHING;",
			identity.UserID, int32(visit.FeatureID), int32(visit.DungeonID)); err != nil {
			return err
		}
		var resp packets.UserEnteredFeatureResp
		var err error
		if resp.EnteredFeatures, err = gmeboot.LoadFeatureVisits(ctx, tx, identity); err != nil {
			return err
		}
		body = string(packets.Marshal(&resp))
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(body), nil
}
