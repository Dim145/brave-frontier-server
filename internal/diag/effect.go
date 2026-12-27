package diag

// When a change to an overlay file reaches the players.

import (
	"fmt"
	"slices"

	"bfserver/internal/overlay"
)

// Effect is when players see a change.
type Effect string

const (
	EffectNow     Effect = "at_once"
	EffectLogin   Effect = "next_login"
	EffectLaunch  Effect = "next_launch"
	EffectRestart Effect = "after_restart"
	EffectNever   Effect = "never" // the server does not read the file
	EffectUnknown Effect = "unknown"
)

// Label returns the notch as the admin names it.
func (e Effect) Label() string {
	switch e {
	case EffectNow:
		return "At once"
	case EffectLogin:
		return "At their next login"
	case EffectLaunch:
		return "At the next launch of the game"
	case EffectRestart:
		return "After a server restart"
	case EffectNever:
		return "Never"
	}
	return "Unknown"
}

// effectRank orders from the soonest to the latest.
var effectRank = []Effect{EffectNow, EffectLogin, EffectLaunch, EffectRestart, EffectNever, EffectUnknown}

// ChangeEffect is when players see a change to a file.
type ChangeEffect struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`   // overlay.Kind.ID
	Domain string `json:"domain"` // overlay domain
	Effect Effect `json:"effect"`
	Label  string `json:"label"`
	// Reload: when the server reads the file again.
	Reload string `json:"server_reads_it"`
	// Note: what the notch does not say, "" when there is nothing to add.
	Note string `json:"note,omitempty"`
}

// DomainEffect is when players see a change to a domain: the latest of its files.
type DomainEffect struct {
	Domain string         `json:"domain"`
	Name   string         `json:"name"`
	Effect Effect         `json:"effect"`
	Label  string         `json:"label"`
	Files  []ChangeEffect `json:"files"`
}

// bootNote completes a file read at startup: the server's part is known, not the phone's.
const bootNote = "After the restart, the code does not say whether a phone already in the game sees the change before it logs in again."

// kindEffects gives the notch of the files the server reads again while running, from the code
// that reads them. A kind that is neither here nor read at startup is unknown.
var kindEffects = map[string]struct {
	effect Effect
	note   string
}{
	overlay.KindRules:   {EffectNow, "Starting a quest and summoning follow the rules at once; the tiles a player already sees on the map change at their next login."},
	overlay.KindTuning:  {EffectNow, ""},
	overlay.KindCapture: {EffectNow, ""},
	overlay.KindMission: {EffectNow, "For the next battle started: a battle in progress keeps its content."},
	overlay.KindRaids:   {EffectNow, ""},
	// Only ai.json reaches this entry: the other archives by records are read at startup.
	overlay.KindRecords:      {EffectNow, "For the next battle started: a battle in progress keeps its enemies."},
	overlay.KindArenaBots:    {EffectNow, "From the player's next Arena search."},
	overlay.KindStarter:      {EffectNow, "Only for players who finish the tutorial from now on."},
	overlay.KindNews:         {EffectLogin, ""},
	overlay.KindComebackGift: {EffectLogin, ""},
	// Extension X41: the server answers with the new texts at once, but a phone keeps a script it
	// has; the patched client drops the changed ones when the game is launched.
	overlay.KindClientScripts: {EffectLaunch, "The server serves the new texts within 2 s. A phone that already has the script keeps it until the game is launched again (patched client: it then drops the scripts whose texts changed)."},
	overlay.KindManifest:      {EffectLaunch, ""},
}

// EffectOf returns when players see a change to the overlay file path; ErrNotFound when the
// path is not one of the overlay.
func EffectOf(path string) (ChangeEffect, error) {
	clean, err := overlay.CleanPath(path)
	if err != nil {
		return ChangeEffect{}, fmt.Errorf("overlay file %q: %w", path, ErrNotFound)
	}
	spec, ok := overlay.Lookup(clean)
	if !ok {
		return ChangeEffect{}, fmt.Errorf("overlay file %q: %w", path, ErrNotFound)
	}
	out := ChangeEffect{Path: spec.Path, Kind: spec.Kind.ID, Domain: spec.Domain, Reload: spec.Kind.Reload.String(), Effect: EffectUnknown}
	switch known, live := kindEffects[spec.Kind.ID]; {
	case spec.Kind.ID == overlay.KindUnread || spec.Unread != "":
		out.Effect, out.Reload, out.Note = EffectNever, "never", spec.Unread
	case spec.Kind.Apply == overlay.ApplyBoot:
		out.Effect, out.Note = EffectRestart, bootNote
		if spec.Kind.ID == overlay.KindGuildRaid {
			out.Note = "Or at once with \"Reload\" in Guild raids. " + bootNote
		}
	case live:
		out.Effect, out.Note = known.effect, known.note
	}
	out.Label = out.Effect.Label()
	return out, nil
}

// EffectOfDomain returns when players see a change to an overlay domain, with each file the
// server reads for it; ErrNotFound for an unknown domain. Hand-made battles
// (server/missions/<id>.json) are one entry, the client texts by dictionary
// (server/client_texts/) another.
func EffectOfDomain(id string) (DomainEffect, error) {
	id = overlay.CanonDomain(id)
	name := overlay.DomainLabel(id)
	if name.IsZero() {
		return DomainEffect{}, fmt.Errorf("overlay domain %q: %w", id, ErrNotFound)
	}
	out := DomainEffect{Domain: id, Name: name.String(), Effect: EffectUnknown, Files: []ChangeEffect{}}
	paths := append(overlay.FixedPaths(), overlay.PathClientUnitsWorkshop, overlay.PathClientPlaces, overlay.PathClientRaids, overlay.PathGuildRaid)
	for _, t := range overlay.MstTableNames() {
		paths = append(paths, "server/mst/"+t)
	}
	if id == overlay.DomainMissions {
		paths = append(paths, "server/missions/1.json")
	}
	if id == overlay.DomainBalance {
		paths = append(paths, overlay.ClientTextsDir+"/sgtext_en.json", overlay.ClientScriptsDir+"/fr/map1.json")
	}
	slices.Sort(paths)
	latest := -1
	for _, p := range slices.Compact(paths) {
		e, err := EffectOf(p)
		if err != nil || e.Domain != id || e.Effect == EffectNever {
			continue
		}
		if e.Kind == overlay.KindMission {
			e.Path = "server/missions/<id>.json"
		}
		if e.Kind == overlay.KindClientTextsDict {
			e.Path = overlay.ClientTextsDir + "/sgtext_<name>.json"
		}
		if e.Kind == overlay.KindClientScripts {
			e.Path = overlay.ClientScriptsDir + "/<language>/<group>.json"
		}
		out.Files = append(out.Files, e)
		if r := slices.Index(effectRank, e.Effect); r > latest {
			latest, out.Effect = r, e.Effect
		}
	}
	out.Label = out.Effect.Label()
	return out, nil
}
