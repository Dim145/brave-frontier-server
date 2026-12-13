package archive

// Go extension (batch AT8a, forms of server/raids.json, docs/web/challenges.md): the list of AIs
// in service, so that a form offers those a battle can name. Read-only, without I/O or log.

import "slices"

// AiName is an AI of ai.json in service (image and overlay, as Setup or CheckAIs took them).
type AiName struct {
	ID   uint32
	Name string
}

// AiNames returns the AIs in service, by increasing id; empty before Setup.
func (a *MissionArchiver) AiNames() []AiName {
	cache := a.aiMap()
	out := make([]AiName, 0, len(cache))
	for id, ai := range cache {
		out = append(out, AiName{ID: id, Name: ai.Name})
	}
	slices.SortFunc(out, func(x, y AiName) int { return int(int64(x.ID) - int64(y.ID)) })
	return out
}
