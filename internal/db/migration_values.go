package db

// 06122026_StoredValuesEnglish: the values the admin stores that were still French words
// (docs/web/themes.md, docs/web/gifts.md, docs/web/overlay.md):
//
//   - seasonal themes: the rule of a theme (admin_themes.rule_kind: manuel, fenetre, annuel,
//     evenement), its condition and link kinds (condition_kind, links[].kind: annonce,
//     evenement_semaine, portail_vedette, regle_horaire), its preset (preset: noel2016…), the
//     slot of a file (admin_theme_files.slot: fond, pied, titre…) and its source (source:
//     depot, jeu), the reason of a switch (admin_theme_switches.reason: calendrier, manuel,
//     modification, rechargement) and its files (the slot keys and the source of each file of
//     files and wallpaper, in JSON), the mode of the manual switch (admin_theme_force.mode:
//     aucun);
//   - the origin of an overlay version written by the workshop (admin_overlay_versions.origin:
//     atelier);
//   - the target of a gift campaign (admin_gift_campaigns.target_json: the key with_pseudo).
//
// A value this table does not list stays as it is (a new value, a value unknown here). A row
// is updated only while it still holds the value read (guarded update), and the tables that
// grow (switches, overlay versions, campaigns) are read by id in batches, each batch written
// in one transaction: memory stays bounded, a second run changes nothing, and a run
// interrupted at any point resumes. The theme slot of a file is renamed only if the theme has
// no file under the new slot yet (primary key). The journal (admin_audit_log) keeps the values
// it recorded.

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Frozen renaming of 06122026_StoredValuesEnglish: a migration does not follow the later
// changes of the code.
var (
	themeRuleNames      = map[string]string{"manuel": "manual", "fenetre": "window", "annuel": "yearly", "evenement": "event"}
	themeConditionNames = map[string]string{"annonce": "news_post", "evenement_semaine": "week_event",
		"portail_vedette": "featured_gate", "regle_horaire": "rules_window"}
	themePresetNames = map[string]string{"noel2016": "christmas2016", "noel2015": "christmas2015", "anniversaire2015": "anniversary2015"}
	themeSlotNames   = map[string]string{"fond": "background", "fond_invocateur": "summoner_background", "pied": "footer",
		"cadre": "squad_frame", "nouveau1": "new_button1", "nouveau2": "new_button2", "titre": "title"}
	themeSourceNames   = map[string]string{"depot": "upload", "jeu": "game"}
	themeReasonNames   = map[string]string{"calendrier": "calendar", "manuel": "manual", "modification": "edit", "rechargement": "reload"}
	themeForceNames    = map[string]string{"aucun": "none"}
	overlayOriginNames = map[string]string{"atelier": "workshop"}
)

// valuesBatch is the number of rows read per batch; valuesBatchHook, if set (tests), is called
// after each committed batch with the table and the number of batches done.
var (
	valuesBatch     = 500
	valuesBatchHook func(table string, batches int)
)

// renameStoredValues runs 06122026_StoredValuesEnglish.
func renameStoredValues(p *migrationClient) {
	renameThemes(p)
	renameColumnValues(p, "admin_overlay_versions", "origin", overlayOriginNames)
	renameRowsJSON(p, "admin_gift_campaigns", "target_json", func(s string) string {
		return renameAuditJSON(s, map[string]string{"with_pseudo": "with_username"}, nil)
	})
}

// renameColumnValues maps the values of one column, one UPDATE per value (indexed or not, the
// engine does it in one statement; idempotent by its WHERE).
func renameColumnValues(p *migrationClient, table, column string, names map[string]string) {
	for _, old := range slices.Sorted(maps.Keys(names)) {
		p.execSqlSync("UPDATE "+table+" SET "+column+" = $1 WHERE "+column+" = $2;", names[old], old)
	}
}

// renameRowsJSON rewrites one text column of a table read by id, in batches: fn returns the new
// text (the same text: nothing to write).
func renameRowsJSON(p *migrationClient, table, column string, fn func(string) string) {
	renameRows(p, table, []string{column}, func(v []string) []string { return []string{fn(v[0])} })
}

// renameRows reads the columns of a table by id, in batches, and writes in one transaction per
// batch the rows whose values fn changes, guarded by their former values.
func renameRows(p *migrationClient, table string, columns []string, fn func([]string) []string) {
	last, batches := int64(0), 0
	sel := "SELECT id, " + strings.Join(columns, ", ") + " FROM " + table + " WHERE id > $1 ORDER BY id LIMIT $2;"
	var set, guard []string
	for i, c := range columns {
		set = append(set, c+" = $"+strconv.Itoa(i+1))
		guard = append(guard, c+" = $"+strconv.Itoa(len(columns)+i+2))
	}
	upd := "UPDATE " + table + " SET " + strings.Join(set, ", ") + " WHERE id = $" + strconv.Itoa(len(columns)+1) + " AND " +
		strings.Join(guard, " AND ") + ";"
	for {
		rows := p.execSqlSync(sel, last, int64(valuesBatch)).Rows()
		if len(rows) == 0 {
			return
		}
		type change struct {
			id       int64
			old, new []string
		}
		var todo []change
		for _, row := range rows {
			last = row.Int64("id")
			old := make([]string, len(columns))
			for i, c := range columns {
				old[i] = row.String(c)
			}
			if n := fn(slices.Clone(old)); !slices.Equal(n, old) {
				todo = append(todo, change{last, old, n})
			}
		}
		if len(todo) > 0 {
			tx, err := p.db.Begin(p.ctx)
			if err != nil {
				panic(migrationError{err})
			}
			for _, c := range todo {
				args := make([]any, 0, 2*len(columns)+1)
				for _, v := range c.new {
					args = append(args, v)
				}
				args = append(args, c.id)
				for _, v := range c.old {
					args = append(args, v)
				}
				if _, err := tx.Exec(p.ctx, upd, args...); err != nil {
					_ = tx.Rollback()
					panic(migrationError{err})
				}
			}
			if err := tx.Commit(); err != nil {
				panic(migrationError{err})
			}
		}
		batches++
		if valuesBatchHook != nil {
			valuesBatchHook(table, batches)
		}
	}
}

// renameThemes renames the values of the four theme tables.
func renameThemes(p *migrationClient) {
	// admin_themes: a few rows per server, read by id in batches all the same.
	renameRows(p, "admin_themes", []string{"rule_kind", "condition_kind", "preset", "links"}, func(v []string) []string {
		v[0], v[1], v[2] = renamed(themeRuleNames, v[0]), renamed(themeConditionNames, v[1]), renamed(themePresetNames, v[2])
		v[3] = renameJSONValues(v[3], func(m map[string]json.RawMessage) bool { return mapStringField(m, "kind", themeConditionNames) })
		return v
	})
	// admin_theme_files: primary key (theme_id, slot), no id. One UPDATE per slot: the rows of a
	// theme that already has the new slot keep the old one (never seen: the code of each time
	// writes only its own names).
	for _, old := range slices.Sorted(maps.Keys(themeSlotNames)) {
		n := themeSlotNames[old]
		p.execSqlSync("UPDATE admin_theme_files SET slot = $1 WHERE slot = $2 AND NOT EXISTS"+
			" (SELECT 1 FROM admin_theme_files f WHERE f.theme_id = admin_theme_files.theme_id AND f.slot = $1);", n, old)
	}
	renameColumnValues(p, "admin_theme_files", "source", themeSourceNames)
	renameRows(p, "admin_theme_switches", []string{"reason", "files", "wallpaper"}, func(v []string) []string {
		v[0] = renamed(themeReasonNames, v[0])
		v[1] = renameThemeFiles(v[1])
		v[2] = renameJSONValues(v[2], func(m map[string]json.RawMessage) bool { return mapStringField(m, "source", themeSourceNames) })
		return v
	})
	renameColumnValues(p, "admin_theme_force", "mode", themeForceNames)
}

// renameThemeFiles renames the files of a switch: {"<slot>": {"source": …, …}, …}. The keys
// are written sorted, as encoding/json writes a map.
func renameThemeFiles(s string) string {
	var files map[string]json.RawMessage
	if s == "" || json.Unmarshal([]byte(s), &files) != nil || files == nil {
		return s
	}
	out := make(map[string]json.RawMessage, len(files))
	changed := false
	for slot, raw := range files {
		if n, ok := themeSlotNames[slot]; ok {
			if _, clash := files[n]; !clash {
				slot, changed = n, true
			}
		}
		if r := renameJSONValues(string(raw), func(m map[string]json.RawMessage) bool {
			return mapStringField(m, "source", themeSourceNames)
		}); r != string(raw) {
			raw, changed = json.RawMessage(r), true
		}
		out[slot] = raw
	}
	if !changed {
		return s
	}
	b, err := json.Marshal(out)
	if err != nil {
		return s
	}
	return string(b)
}

// renameJSONValues applies fn to the object s, or to each object of the array s, and returns
// the document rewritten if fn changed one (keys in the order of the source); s otherwise.
func renameJSONValues(s string, fn func(map[string]json.RawMessage) bool) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return s
	}
	if t[0] == '[' {
		var items []json.RawMessage
		if json.Unmarshal([]byte(t), &items) != nil {
			return s
		}
		changed := false
		for i, it := range items {
			if r := renameJSONValues(string(it), fn); r != string(it) {
				items[i], changed = json.RawMessage(r), true
			}
		}
		if !changed {
			return s
		}
		b, _ := json.Marshal(items)
		return string(b)
	}
	keys, m, ok := orderedObject(t)
	if !ok || !fn(m) {
		return s
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(m[k])
	}
	b.WriteByte('}')
	return b.String()
}

// orderedObject decodes a JSON object, with its keys in order.
func orderedObject(s string) ([]string, map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &m) != nil || m == nil {
		return nil, nil, false
	}
	dec := json.NewDecoder(strings.NewReader(s))
	if _, err := dec.Token(); err != nil {
		return nil, nil, false
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, nil, false
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil, nil, false
		}
	}
	return keys, m, true
}

// mapStringField maps the string value of key in m by names; true if it changed.
func mapStringField(m map[string]json.RawMessage, key string, names map[string]string) bool {
	var v string
	if raw, ok := m[key]; !ok || json.Unmarshal(raw, &v) != nil {
		return false
	}
	n, ok := names[v]
	if !ok {
		return false
	}
	b, _ := json.Marshal(n)
	m[key] = b
	return true
}
