package db

// 06122026_WorkshopEnglish: the workshop's stored names that were still French words
// (docs/web/workshop.md):
//
//   - the kind of a draft (admin_workshop_drafts.kind: unite, objet, jeton, donjon, quete_raid,
//     boss_raid, carte_raid) and its verdict (verdict: pret, incomplet, refuse);
//   - its form and its published form (form, published_form: JSON objects keyed by field
//     name): the field names (nom, modele, rarete…), and the values of the fields that hold a
//     fixed value (the mode of a copied skill: jeu, copie; the source of the portrait and the
//     thumbnail: generee, envoyee; an item among the evolution materials: objet:<id>; the
//     sprite settings: taille:…|marche:saut…);
//   - the slot of a file (admin_workshop_files.slot: the prefixes banniere-, fond-, icone-,
//     plaque-, cle-…) and its source (source: depot, copie:<path>, generee, importee,
//     repeint);
//   - the publications (admin_workshop_publications.contents, files, versions: the JSON keys
//     sorte, brouillon, nom, chemin, taille, ecrit, fichier, and the kind of each content).
//
// Same rules as 06122026_StoredValuesEnglish: rows read by id in batches, one transaction per
// batch, each row updated only while it still holds what was read; a key is renamed only if
// its new name is not there yet, a kind or a slot only if the new one is free (unique
// indexes). A value this migration does not know stays. The journal (admin_audit_log) keeps
// the forms it recorded.

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Frozen renaming of 06122026_WorkshopEnglish.
var (
	workshopKindNames = map[string]string{"unite": "unit", "objet": "item", "jeton": "token", "donjon": "dungeon",
		"quete_raid": "raid_quest", "boss_raid": "raid_boss", "carte_raid": "raid_map"}
	workshopVerdictNames = map[string]string{"pret": "ready", "incomplet": "incomplete", "refuse": "rejected"}
	workshopFormKeys     = map[string]string{
		"modele": "template", "nom": "name", "rarete": "rarity", "cout": "cost", "niveau_max": "max_level", "type_exp": "exp_type",
		"sexe": "gender", "prix": "price", "pv_min": "hp_min", "pv_max": "hp_max", "atq_min": "atk_min", "atq_max": "atk_max",
		"replique_fusion": "fusion_line", "replique_evolution": "evolution_line", "replique_invocation": "summon_line",
		"bb_copie": "bb_copy", "bb_nom": "bb_name", "bb_niveaux": "bb_levels", "sbb_copie": "sbb_copy", "sbb_nom": "sbb_name",
		"sbb_niveaux": "sbb_levels", "ubb_copie": "ubb_copy", "ubb_nom": "ubb_name", "ubb_niveaux": "ubb_levels",
		"chef": "leader", "chef_copie": "leader_copy", "chef_nom": "leader_name", "chef_description": "leader_description",
		"chef_parametres": "leader_parameters", "extra_copie": "extra_copy", "extra_nom": "extra_name",
		"extra_parametres": "extra_parameters", "cadre_fiche": "frame_sheet", "cadre_coupe": "frame_cutin",
		"cadre_invocation": "frame_summon", "cadre_confirmation": "frame_confirm", "cadre_escouade": "frame_squad",
		"vignette": "thumbnail", "carre": "square", "sprite_reglages": "sprite_settings", "evo_vers": "evo_to",
		"evo_vers_zel": "evo_to_zel", "evo_vers_karma": "evo_to_karma", "evo_vers_matieres": "evo_to_materials",
		"evo_depuis": "evo_from", "evo_depuis_zel": "evo_from_zel", "evo_depuis_karma": "evo_from_karma",
		"evo_depuis_matieres": "evo_from_materials", "sorte": "kind", "nom_court": "short_name",
		"description_longue": "long_description", "pile": "stack", "equipable": "equippable", "categorie": "category",
		"effets": "effects", "parametres": "parameters", "icone": "icon", "recette_batiment": "recipe_building",
		"recette_niveau": "recipe_level", "recette_karma": "recipe_karma", "recette_plafond": "recipe_cap",
		"recette_debut": "recipe_start", "recette_fin": "recipe_end", "portail": "gate", "plaque": "plate", "ordre": "order",
		"parente": "parent", "banniere": "banner", "fond": "background", "jours": "days", "cle_modele": "key_template",
		"cle_nom": "key_name", "cle_paliers": "key_tiers", "cle_icone": "key_icon", "cle_icone_petite": "key_icon_small",
		"cle_ouverte": "key_open", "cle_fermee": "key_closed", "donjon": "dungeon", "difficulte": "difficulty",
		"energie": "energy", "continuer": "continue", "recompenses": "rewards", "prerequis": "prerequisite",
		"musique": "music", "musique_boss": "boss_music", "combat": "battle", "cible": "target", "classe": "class",
		"carte": "map", "victoire": "victory", "limite": "limit", "joueurs": "players", "medailles": "medals",
		"fuite": "flee", "pv": "hp", "ia": "ai", "parties": "parts", "butins": "drops",
		"recette_matiere1": "recipe_material1", "recette_quantite1": "recipe_quantity1",
		"recette_matiere2": "recipe_material2", "recette_quantite2": "recipe_quantity2",
		"recette_matiere3": "recipe_material3", "recette_quantite3": "recipe_quantity3",
		"recette_matiere4": "recipe_material4", "recette_quantite4": "recipe_quantity4",
		"recette_matiere5": "recipe_material5", "recette_quantite5": "recipe_quantity5",
	}
	// workshopFormValues: the values of fixed-value fields, by (new) field name.
	workshopFormValues = map[string]map[string]string{
		"bb_copy": workshopSkillModes, "sbb_copy": workshopSkillModes, "ubb_copy": workshopSkillModes,
		"leader_copy": workshopSkillModes, "extra_copy": workshopSkillModes,
		"portrait": workshopIllusSources, "thumbnail": workshopIllusSources,
	}
	workshopSkillModes   = map[string]string{"jeu": "game", "copie": "copy"}
	workshopIllusSources = map[string]string{"generee": "generated", "envoyee": "sent"}
	workshopSpriteKeys   = map[string]string{"taille": "size", "retourner": "flip", "respiration": "breath", "marche": "walk",
		"ruee": "rush", "penche": "lean", "couleur": "color", "intensite": "intensity"}
	workshopSpriteWalks  = map[string]string{"saut": "hop", "glissement": "glide"}
	workshopSlotPrefixes = [][2]string{{"cle-icone-petite-", "key-icon-small-"}, {"cle-icone-", "key-icon-"},
		{"cle-ouverte-", "key-open-"}, {"cle-fermee-", "key-closed-"}, {"banniere-", "banner-"}, {"plaque-", "plate-"},
		{"icone-", "icon-"}, {"fond-", "background-"}}
	// workshopSourcePrefixes: a source, or the start of one followed by ":" (copie:<path>,
	// importee:<format>, generee:sprite).
	workshopSourceNames = map[string]string{"depot": "upload", "copie": "copy", "generee": "generated", "envoyee": "sent",
		"importee": "imported", "repeint": "repainted"}
	workshopPubKeys = map[string]string{"sorte": "kind", "brouillon": "draft", "nom": "name", "chemin": "path",
		"taille": "size", "ecrit": "written", "fichier": "file"}
)

// renameWorkshop runs 06122026_WorkshopEnglish.
func renameWorkshop(p *migrationClient) {
	// The kind: one UPDATE per kind, guarded by the unique index (kind, ident).
	for _, old := range slices.Sorted(maps.Keys(workshopKindNames)) {
		p.execSqlSync("UPDATE admin_workshop_drafts SET kind = $1 WHERE kind = $2 AND NOT EXISTS"+
			" (SELECT 1 FROM admin_workshop_drafts d WHERE d.kind = $1 AND d.ident = admin_workshop_drafts.ident);",
			workshopKindNames[old], old)
	}
	renameColumnValues(p, "admin_workshop_drafts", "verdict", workshopVerdictNames)
	renameRows(p, "admin_workshop_drafts", []string{"form", "published_form"}, func(v []string) []string {
		return []string{renameWorkshopForm(v[0]), renameWorkshopForm(v[1])}
	})
	renameRows(p, "admin_workshop_files", []string{"source"}, func(v []string) []string {
		return []string{renameWorkshopSource(v[0])}
	})
	// The slot: guarded by the unique index (draft_id, slot).
	for _, sp := range workshopSlotPrefixes {
		// The lengths are written in the statement (frozen prefixes, no input).
		rest, n := strconv.Itoa(len(sp[0])+1), strconv.Itoa(len(sp[0]))
		p.execSqlSync("UPDATE admin_workshop_files SET slot = $1 || substr(slot, "+rest+") WHERE substr(slot, 1, "+n+") = $2 AND NOT EXISTS"+
			" (SELECT 1 FROM admin_workshop_files f WHERE f.draft_id = admin_workshop_files.draft_id AND f.slot = $1 || substr(admin_workshop_files.slot, "+rest+"));",
			sp[1], sp[0])
	}
	renameRows(p, "admin_workshop_publications", []string{"contents", "files", "versions"}, func(v []string) []string {
		for i := range v {
			v[i] = renamePublicationJSON(v[i])
		}
		return v
	})
}

// renameWorkshopForm renames the keys and the fixed values of a stored form (a JSON object of
// strings, written with its keys sorted, as encoding/json writes a map).
func renameWorkshopForm(s string) string {
	var f map[string]string
	if strings.TrimSpace(s) == "" || json.Unmarshal([]byte(s), &f) != nil || f == nil {
		return s
	}
	changed := false
	for _, old := range slices.Sorted(maps.Keys(f)) {
		n, ok := workshopFormKeys[old]
		if !ok {
			continue
		}
		if _, clash := f[n]; clash {
			continue
		}
		f[n] = f[old]
		delete(f, old)
		changed = true
	}
	for field, names := range workshopFormValues {
		if n, ok := names[f[field]]; ok {
			f[field], changed = n, true
		}
	}
	for _, field := range []string{"evo_to_materials", "evo_from_materials"} {
		if v, ok := f[field]; ok && strings.Contains(v, "objet:") {
			parts := strings.Split(v, ",")
			for i, part := range parts {
				t := strings.TrimSpace(part)
				if rest, ok := strings.CutPrefix(t, "objet:"); ok {
					parts[i] = strings.Replace(part, t, "item:"+rest, 1)
				}
			}
			f[field], changed = strings.Join(parts, ","), true
		}
	}
	if v, ok := f["sprite_settings"]; ok {
		if n := renameSpriteSettings(v); n != v {
			f["sprite_settings"], changed = n, true
		}
	}
	if !changed {
		return s
	}
	b, err := json.Marshal(f)
	if err != nil {
		return s
	}
	return string(b)
}

// renameSpriteSettings renames the keys and the walk of the sprite settings
// ("taille:94|marche:saut|…"), in their order.
func renameSpriteSettings(s string) string {
	items := strings.Split(s, "|")
	for i, item := range items {
		key, v, found := strings.Cut(item, ":")
		k := strings.TrimSpace(key)
		n, ok := workshopSpriteKeys[k]
		if !ok {
			continue
		}
		if n == "walk" {
			if w, ok := workshopSpriteWalks[strings.ToLower(strings.TrimSpace(v))]; ok {
				v = w
			}
		}
		if found {
			items[i] = strings.Replace(key, k, n, 1) + ":" + v
		} else {
			items[i] = strings.Replace(key, k, n, 1)
		}
	}
	return strings.Join(items, "|")
}

// renameWorkshopSource renames the source of a workshop file: "depot", "copie:<path>",
// "importee:<format>"…
func renameWorkshopSource(s string) string {
	head, rest, colon := strings.Cut(s, ":")
	n, ok := workshopSourceNames[head]
	if !ok {
		return s
	}
	if colon {
		return n + ":" + rest
	}
	return n
}

// renamePublicationJSON renames the keys of each object of a publication's array (contents,
// files, versions), in their order, and the kind of each content.
func renamePublicationJSON(s string) string {
	var items []json.RawMessage
	if strings.TrimSpace(s) == "" || json.Unmarshal([]byte(s), &items) != nil {
		return s
	}
	changed := false
	for i, it := range items {
		keys, m, ok := orderedObject(string(it))
		if !ok {
			continue
		}
		var b strings.Builder
		b.WriteByte('{')
		for j, k := range keys {
			raw := m[k]
			if n, ok := workshopPubKeys[k]; ok {
				if _, clash := m[n]; !clash {
					k, changed = n, true
				}
			}
			if k == "kind" {
				var v string
				if json.Unmarshal(raw, &v) == nil {
					if n, ok := workshopKindNames[v]; ok {
						raw, _ = json.Marshal(n)
						changed = true
					}
				}
			}
			if j > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			b.Write(raw)
		}
		b.WriteByte('}')
		items[i] = json.RawMessage(b.String())
	}
	if !changed {
		return s
	}
	out, err := json.Marshal(items)
	if err != nil {
		return s
	}
	return string(out)
}
