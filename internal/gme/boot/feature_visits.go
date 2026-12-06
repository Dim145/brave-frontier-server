package boot

// Port of gme/common/FeatureVisits.hpp: the screens the player has already visited
// (2386Diw1). Full snapshot, not a delta: the client's reader replaces its list.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// LoadFeatureVisits is loadFeatureVisits(database, identity).
func LoadFeatureVisits(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.UserEnteredFeatureInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT feature_id, dungeon_id FROM user_entered_features "+
			"WHERE user_id=$1 ORDER BY feature_id, dungeon_id;", identity.UserID)
	if err != nil {
		return nil, err
	}
	var result []packets.UserEnteredFeatureInfo
	for _, row := range rows.Rows() {
		result = append(result, packets.UserEnteredFeatureInfo{
			FeatureID: packets.I32Str(row.Int32("feature_id")),
			DungeonID: packets.I32Str(row.Int32("dungeon_id")),
			NewFlg:    0,
		})
	}
	return result, nil
}
