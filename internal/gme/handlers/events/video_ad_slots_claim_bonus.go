package events

// Port of gme/handlers/VideoAdSlotsClaimBonus.cpp: VideoAdSlotsClaimBonus (29s22s49),
// the green "Claim" button of the gem purchase screen. Video ads are turned off
// (features.json): there is nothing to claim. An error would close the session, so
// "refusing politely" means a SUCCESS with a harmless body.

import (
	"context"

	"bfserver/internal/gme/handlers"
)

func init() { handlers.Register("VideoAdSlotsClaimBonus", VideoAdSlotsClaimBonus) }

// VideoAdSlotsClaimBonus implements HANDLEF(VideoAdSlotsClaimBonus).
func VideoAdSlotsClaimBonus(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	handlers.Logger().Info("VideoAdSlotsClaimBonus: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.
	return handlers.Success("{}"), nil
}
