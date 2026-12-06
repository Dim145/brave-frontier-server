// Package all imports every handlers subpackage: their init() register the ported handlers
// (handlers.Register). cmd/bfserver imports it for its side effect only.
//
// A new domain subpackage is added here, one import line.
package all

import (
	_ "bfserver/internal/gme/handlers/boot"
	_ "bfserver/internal/gme/handlers/campaign"
	_ "bfserver/internal/gme/handlers/challenge"
	_ "bfserver/internal/gme/handlers/events"
	_ "bfserver/internal/gme/handlers/inventory"
	_ "bfserver/internal/gme/handlers/mission"
	_ "bfserver/internal/gme/handlers/raid"
	_ "bfserver/internal/gme/handlers/social"
	_ "bfserver/internal/gme/handlers/summon"
	_ "bfserver/internal/gme/handlers/unit"
)
