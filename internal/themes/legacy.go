package themes

// The French values of the releases before 2026-12-06 (rules, condition and link kinds,
// slots, presets, modes of the manual switch), read as their English ones on input: the admin
// forms and the MCP tools for one release, a theme zip exported before for good (operators keep
// their exports). The database holds only the English values since 06122026_StoredValuesEnglish
// (internal/db).

var legacyValues = map[string]map[string]string{
	"rule":      {"manuel": RuleManual, "fenetre": RuleWindow, "annuel": RuleYearly, "evenement": RuleEvent},
	"condition": {"evenement_semaine": "week_event", "regle_horaire": "rules_window", "portail_vedette": "featured_gate", "annonce": "news_post"},
	"slot": {"fond": "background", "fond_invocateur": "summoner_background", "pied": "footer", "cadre": "squad_frame",
		"nouveau1": "new_button1", "nouveau2": "new_button2", "titre": WallpaperSlot},
	"preset": {"noel2016": "christmas2016", "noel2015": "christmas2015", "anniversaire2015": "anniversary2015"},
	"force":  {"aucun": ForceNone},
}

// canon returns the English value of v in the set of values set (v itself if it is not a
// former value).
func canon(set, v string) string {
	if n, ok := legacyValues[set][v]; ok {
		return n
	}
	return v
}

// CanonSlot returns the slot id, a former one (fond, pied, titre…) read as its English one.
func CanonSlot(slot string) string { return canon("slot", slot) }

// CanonRule returns the rule, a former one (manuel, fenetre…) read as its English one.
func CanonRule(rule string) string { return canon("rule", rule) }

// CanonCondition returns the condition or link kind, a former one read as its English one.
func CanonCondition(kind string) string { return canon("condition", kind) }

// CanonPreset returns the preset key, a former one (noel2016…) read as its English one.
func CanonPreset(key string) string { return canon("preset", key) }

// CanonForce returns the mode of the manual switch, the former "aucun" read as "none".
func CanonForce(mode string) string { return canon("force", mode) }
