package mcpadmin

import (
	"maps"
	"slices"

	"bfserver/internal/workshop"
)

// The stored names renamed on 2026-12-06 (database step: campaign targets, workshop forms,
// kinds and states), as old argument names and values: added to the tables of legacy_names.go
// and served the same way, for one release. Remove this file with legacy_names.go.

func init() {
	workshopLegacy()
	for tool, args := range storedLegacyArgs {
		legacyArgs[tool] = append(legacyArgs[tool], args...)
	}
	for tool, values := range storedLegacyValues {
		legacyValues[tool] = append(legacyValues[tool], values...)
	}
}

// storedLegacyArgs: argument names (keys of a stored JSON) renamed, per tool.
var storedLegacyArgs = map[string][]legacyArg{
	"campaign_save": {{"target", "with_pseudo", "with_username"}},
}

// storedLegacyValues: argument values renamed, per tool.
var storedLegacyValues = map[string][]legacyValue{}

// workshopLegacy adds the workshop's former names: the kinds and states, the field names of a
// form (fields) and the former values of its choice fields.
func workshopLegacy() {
	kinds := slices.Sorted(maps.Keys(workshop.LegacyKinds))
	for _, tool := range []string{"workshop_list", "workshop_new_form", "workshop_validate", "workshop_save"} {
		for _, old := range kinds {
			storedLegacyValues[tool] = append(storedLegacyValues[tool], legacyValue{"", "kind", old, workshop.LegacyKinds[old]})
		}
	}
	for _, old := range slices.Sorted(maps.Keys(workshop.LegacyStates)) {
		storedLegacyValues["workshop_list"] = append(storedLegacyValues["workshop_list"], legacyValue{"", "state", old, workshop.LegacyStates[old]})
	}
	keys := slices.Sorted(maps.Keys(workshop.LegacyFormKeys))
	var values []legacyValue
	for _, skill := range []string{"bb", "sbb", "ubb", "leader", "extra"} {
		values = append(values, legacyValue{"fields", skill + "_copy", "jeu", "game"}, legacyValue{"fields", skill + "_copy", "copie", "copy"})
	}
	for _, field := range []string{"portrait", "thumbnail"} {
		values = append(values, legacyValue{"fields", field, "generee", "generated"}, legacyValue{"fields", field, "envoyee", "sent"})
	}
	for _, tool := range []string{"workshop_validate", "workshop_save"} {
		for _, old := range keys {
			storedLegacyArgs[tool] = append(storedLegacyArgs[tool], legacyArg{"fields", old, workshop.LegacyFormKeys[old]})
		}
		storedLegacyValues[tool] = append(storedLegacyValues[tool], values...)
	}
}
