package admincore

// Challenges (batch W13, docs/web/challenges.md): what the challenges_*.go files share (raids,
// Frontier Gate, Frontier Hunter, Colosseum and Arena, daily tasks). This batch reads the
// game without changing anything: the game functions that write while reading
// (LoadRaidUser, RoomRun, LoadDailyChallengeRows, Colosseum.Sync, Arena.SyncOrbs…) are
// never used for a display; the rules are the game's, through its constants and its pure
// functions.

import "bfserver/internal/cache"

// ChallengeFeatures is the featureCheck.php flags that open challenges (BF_FEATURES, read
// at startup).
type ChallengeFeatures struct {
	Known          bool // the game cache is installed
	Raid           bool
	RaidBeta       bool
	FrontierHunter bool
}

// Features returns the flags in service.
func Features() ChallengeFeatures {
	c := cache.Instance()
	if c == nil {
		return ChallengeFeatures{}
	}
	f := c.Feature()
	return ChallengeFeatures{Known: true, Raid: bool(f.Raid), RaidBeta: bool(f.RaidBeta), FrontierHunter: bool(f.FrontierHunter)}
}
