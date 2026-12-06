package workshop

// The names of the workshop before 2026-12-06 (French): kinds, form fields and slot prefixes.
// The database is renamed by the migration 06122026_WorkshopEnglish (internal/db); these
// tables only serve what somebody outside may still send for one release: an old address
// (/workshop/new?kind=jeton), an MCP call with the former field names (internal/mcpadmin),
// the slot of a file in an old link. Remove this file, and its callers, in the release after.

import "strings"

// LegacyKinds maps a former kind id to the current one.
var LegacyKinds = map[string]string{"unite": "unit", "objet": "item", "jeton": "token", "donjon": "dungeon",
	"quete_raid": "raid_quest", "boss_raid": "raid_boss", "carte_raid": "raid_map"}

// LegacyFormKeys maps a former form field name to the current one (every kind: no two kinds
// gave one name two meanings).
var LegacyFormKeys = map[string]string{
	"modele": "template", "nom": "name", "rarete": "rarity", "cout": "cost",
	"niveau_max": "max_level", "type_exp": "exp_type", "sexe": "gender", "prix": "price",
	"pv_min": "hp_min", "pv_max": "hp_max", "atq_min": "atk_min", "atq_max": "atk_max",
	"replique_fusion": "fusion_line", "replique_evolution": "evolution_line", "replique_invocation": "summon_line", "bb_copie": "bb_copy",
	"bb_nom": "bb_name", "bb_niveaux": "bb_levels", "sbb_copie": "sbb_copy", "sbb_nom": "sbb_name",
	"sbb_niveaux": "sbb_levels", "ubb_copie": "ubb_copy", "ubb_nom": "ubb_name", "ubb_niveaux": "ubb_levels",
	"chef": "leader", "chef_copie": "leader_copy", "chef_nom": "leader_name", "chef_description": "leader_description",
	"chef_parametres": "leader_parameters", "extra_copie": "extra_copy", "extra_nom": "extra_name", "extra_parametres": "extra_parameters",
	"cadre_fiche": "frame_sheet", "cadre_coupe": "frame_cutin", "cadre_invocation": "frame_summon", "cadre_confirmation": "frame_confirm",
	"cadre_escouade": "frame_squad", "vignette": "thumbnail", "carre": "square", "sprite_reglages": "sprite_settings",
	"evo_vers": "evo_to", "evo_vers_zel": "evo_to_zel", "evo_vers_karma": "evo_to_karma", "evo_vers_matieres": "evo_to_materials",
	"evo_depuis": "evo_from", "evo_depuis_zel": "evo_from_zel", "evo_depuis_karma": "evo_from_karma", "evo_depuis_matieres": "evo_from_materials",
	"sorte": "kind", "nom_court": "short_name", "description_longue": "long_description", "pile": "stack",
	"equipable": "equippable", "categorie": "category", "effets": "effects", "parametres": "parameters",
	"icone": "icon", "recette_batiment": "recipe_building", "recette_niveau": "recipe_level", "recette_karma": "recipe_karma",
	"recette_plafond": "recipe_cap", "recette_debut": "recipe_start", "recette_fin": "recipe_end", "portail": "gate",
	"plaque": "plate", "ordre": "order", "parente": "parent", "banniere": "banner",
	"fond": "background", "jours": "days", "cle_modele": "key_template", "cle_nom": "key_name",
	"cle_paliers": "key_tiers", "cle_icone": "key_icon", "cle_icone_petite": "key_icon_small", "cle_ouverte": "key_open",
	"cle_fermee": "key_closed", "donjon": "dungeon", "difficulte": "difficulty", "energie": "energy",
	"continuer": "continue", "recompenses": "rewards", "prerequis": "prerequisite", "musique": "music",
	"musique_boss": "boss_music", "combat": "battle", "cible": "target", "classe": "class",
	"carte": "map", "victoire": "victory", "limite": "limit", "joueurs": "players",
	"medailles": "medals", "fuite": "flee", "pv": "hp", "ia": "ai",
	"parties": "parts", "butins": "drops", "recette_matiere1": "recipe_material1", "recette_quantite1": "recipe_quantity1",
	"recette_matiere2": "recipe_material2", "recette_quantite2": "recipe_quantity2", "recette_matiere3": "recipe_material3", "recette_quantite3": "recipe_quantity3",
	"recette_matiere4": "recipe_material4", "recette_quantite4": "recipe_quantity4", "recette_matiere5": "recipe_material5", "recette_quantite5": "recipe_quantity5",
}

// LegacyStates maps a former state of a content (workshop_list) to the current one.
var LegacyStates = map[string]string{"attente": StatePending, "publie": StatePublished, "modifie": StateModified}

// legacySlotPrefixes maps the former prefix of a file slot to the current one (longest first).
var legacySlotPrefixes = [][2]string{
	{"cle-icone-petite-", "key-icon-small-"}, {"cle-icone-", "key-icon-"}, {"cle-ouverte-", "key-open-"},
	{"cle-fermee-", "key-closed-"}, {"banniere-", "banner-"}, {"plaque-", "plate-"}, {"icone-", "icon-"}, {"fond-", "background-"},
}

// canonKind returns the current id of a kind given by its former id; any other id as is.
func canonKind(id string) string {
	if n, ok := LegacyKinds[id]; ok {
		return n
	}
	return id
}

// canonSlot returns the current name of a file slot given with a former prefix.
func canonSlot(slot string) string {
	for _, p := range legacySlotPrefixes {
		if rest, ok := strings.CutPrefix(slot, p[0]); ok {
			return p[1] + rest
		}
	}
	return slot
}
