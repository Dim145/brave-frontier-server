package boot

// Port of gme/handlers/UserGemShardInfo.cpp: UserGemShardInfo (29slks49), the gem
// screen behind the shop's big button. Nothing can be bought; an error response
// would close the session, so SUCCESS with a neutral body.

import (
	"context"

	"bfserver/internal/gme/handlers"
)

func init() { handlers.Register("UserGemShardInfo", UserGemShardInfo) }

// UserGemShardInfo ports HANDLEF(UserGemShardInfo).
func UserGemShardInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("UserGemShardInfo: " + redacted(json))
	return handlers.Success("{}"), nil
}
