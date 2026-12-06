package db

// 06122026_AuditLogEnglish: the admin journal (admin_audit_log) in English. Each row written
// with an old action code gets its new code, its new target kind, the new name of a server
// actor (and of the username of a rejected login), and the new JSON keys of before_json and after_json, mapped per old action code (the
// tables of migration_audit_names.go, frozen). The actor names the server writes into the shop
// tables (shop_offers.created_by, shop_purchases.refunded_by) follow.
//
//   - A row whose action is not an old code is left as it is: a row already renamed, a row
//     written by the new code, an action this table does not know. So a second run changes
//     nothing, and a run interrupted (stop, crash) resumes from the start without harm.
//   - Rows are read by id, in batches of auditBatch, and the changed rows of a batch are
//     written in one transaction: memory stays bounded whatever the size of the journal.
//   - A key of the JSON is renamed only at a path listed for the row's action: a key the table
//     does not list (game data inside a row, the form of a workshop draft, the arguments of an
//     MCP call, a key unknown to this table) stays, and a JSON that does not parse stays.
//   - Values stay (states, kinds, sources, ids of other domains), apart from three filters
//     stored by the journal itself: the action and the target kind of a journal export, and
//     the target label of an MCP call. Summaries and errors stay (language-neutral messages
//     or free text), apart from the plain summary of an MCP call ("outil x (aperçu)").

import (
	"encoding/json"
	"strings"
	"time"
)

// auditBatch is the number of rows read per batch; auditBatchHook, if set (tests), is called
// after each committed batch with the number of batches done.
var (
	auditBatch     = 500
	auditBatchHook func(batches int)
)

// auditRow is the part of a journal row that the migration can change.
type auditRow struct {
	id                                                    int64
	action, kind, targetID, actorKind, actorName, summary string
	before, after                                         string
}

// renameAuditLog runs 06122026_AuditLogEnglish.
func renameAuditLog(p *migrationClient) {
	start := time.Now()
	last, read, changed, batches := int64(0), 0, 0, 0
	lastLog := start
	for {
		res := p.execSqlSync("SELECT id, action, target_kind, target_id, actor_kind, actor_name, summary, before_json, after_json"+
			" FROM admin_audit_log WHERE id > $1 ORDER BY id LIMIT $2;", last, int64(auditBatch))
		rows := res.Rows()
		if len(rows) == 0 {
			break
		}
		var todo []auditRow
		var olds []string
		for _, row := range rows {
			r := auditRow{id: row.Int64("id"), action: row.String("action"), kind: row.String("target_kind"),
				targetID: row.String("target_id"), actorKind: row.String("actor_kind"), actorName: row.String("actor_name"),
				summary: row.String("summary"), before: row.String("before_json"), after: row.String("after_json")}
			last = r.id
			read++
			if n, ok := renameAuditRow(r); ok {
				todo = append(todo, n)
				olds = append(olds, r.action)
			}
		}
		if len(todo) > 0 {
			tx, err := p.db.Begin(p.ctx)
			if err != nil {
				panic(migrationError{err})
			}
			for i, r := range todo {
				if _, err := tx.Exec(p.ctx, "UPDATE admin_audit_log SET action = $1, target_kind = $2, target_id = $3, actor_name = $4,"+
					" summary = $5, before_json = $6, after_json = $7 WHERE id = $8 AND action = $9;",
					r.action, r.kind, r.targetID, r.actorName, r.summary, r.before, r.after, r.id, olds[i]); err != nil {
					_ = tx.Rollback()
					panic(migrationError{err})
				}
			}
			if err := tx.Commit(); err != nil {
				panic(migrationError{err})
			}
			changed += len(todo)
		}
		batches++
		if auditBatchHook != nil {
			auditBatchHook(batches)
		}
		if time.Since(lastLog) >= 5*time.Second {
			lastLog = time.Now()
			p.log.Info("Audit log in English: in progress", "rows_read", read, "rows_changed", changed, "last_id", last)
		}
	}
	for _, a := range auditActorNames {
		if a.kind != "system" && a.kind != "cli" {
			continue
		}
		p.execSqlSync("UPDATE shop_offers SET created_by = $1 WHERE created_by = $2;", a.new, a.old)
		p.execSqlSync("UPDATE shop_purchases SET refunded_by = $1 WHERE refunded_by = $2;", a.new, a.old)
	}
	p.log.Info("Audit log in English: done", "rows_read", read, "rows_changed", changed,
		"duration", time.Since(start).Round(time.Millisecond).String())
}

// renameAuditRow returns the row with its new names, and whether it has an old action code.
func renameAuditRow(r auditRow) (auditRow, bool) {
	old := r.action
	action, ok := auditActionNames[old]
	if !ok {
		return r, false
	}
	r.action = action
	if k, ok := auditKindNames[r.kind]; ok {
		r.kind = k
	}
	for _, a := range auditActorNames {
		if r.actorKind == a.kind && r.actorName == a.old {
			r.actorName = a.new
		}
	}
	if r.actorKind == "admin" {
		r.actorName = renameLoginActor(r.actorName)
	}
	keys := auditKeyNames[old]
	var values map[string]func(string) string
	switch old {
	case "journal.export":
		values = map[string]func(string) string{
			"action":     func(v string) string { return renamed(auditFilterValues, v) },
			"cible_type": func(v string) string { return renamed(auditKindNames, v) },
		}
	case "mcp.appel":
		values = map[string]func(string) string{"cible": renameMCPTarget}
		r.targetID = renamed(auditToolNames, r.targetID)
		r.summary = renameMCPSummary(r.summary)
	}
	r.before = renameAuditJSON(r.before, keys, values)
	r.after = renameAuditJSON(r.after, keys, values)
	return r, true
}

// renameLoginActor renames the actor name that a login rejection writes for a username that is
// not an account: "(identifiant inconnu <8 hex>)" and "(identifiant non valide)".
func renameLoginActor(v string) string {
	if v == "(identifiant non valide)" {
		return "(invalid username)"
	}
	if rest, ok := strings.CutPrefix(v, "(identifiant inconnu "); ok && strings.HasSuffix(rest, ")") {
		return "(unknown username " + rest
	}
	return v
}

func renamed(m map[string]string, v string) string {
	if n, ok := m[v]; ok {
		return n
	}
	return v
}

// renameMCPTarget renames the words of the target label of an MCP call ("avis 7": "bounty 7").
func renameMCPTarget(v string) string {
	for _, w := range auditMCPTargetWords {
		if v == w.old || strings.HasPrefix(v, w.old+" ") || strings.HasPrefix(v, w.old+":") {
			v = w.new + v[len(w.old):]
			break
		}
	}
	for _, w := range auditMCPTargetInfix {
		v = strings.ReplaceAll(v, w.old, w.new)
	}
	return v
}

// renameMCPSummary renames the plain summary of an MCP call: "outil <tool> (<step>)" or
// "tool <tool> (<step>)", with the former tool and step names; anything else stays.
func renameMCPSummary(s string) string {
	rest, ok := strings.CutPrefix(s, "outil ")
	if !ok {
		if rest, ok = strings.CutPrefix(s, "tool "); !ok {
			return s
		}
	}
	tool, step, hasStep := strings.Cut(rest, " ")
	if tool == "" || strings.ContainsAny(tool, " ()") {
		return s
	}
	out := "tool " + renamed(auditToolNames, tool)
	if hasStep {
		inner, ok := strings.CutPrefix(step, "(")
		if inner, ok2 := strings.CutSuffix(inner, ")"); ok && ok2 && inner != "" && !strings.ContainsAny(inner, "()") {
			return out + " (" + renamed(auditMCPSteps, inner) + ")"
		}
		return s
	}
	return out
}

// renameAuditJSON renames the keys of a before_json or after_json at the listed paths and maps
// the listed string values; the order of the keys and every other byte of a value stay. The
// truncation mark of internal/audit ({"tronque":true,"taille":n}) is renamed whatever the
// action. A JSON that does not parse, or where nothing is renamed, is returned as it is.
func renameAuditJSON(s string, keys map[string]string, values map[string]func(string) string) string {
	if s == "" || !json.Valid([]byte(s)) {
		return s
	}
	if strings.HasPrefix(s, `{"tronque":`) {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(s), &m) == nil && len(m) == 2 && m["tronque"] != nil && m["taille"] != nil {
			return `{"truncated":` + string(m["tronque"]) + `,"size":` + string(m["taille"]) + `}`
		}
	}
	if len(keys) == 0 && len(values) == 0 {
		return s
	}
	w := jsonRenamer{src: s, dec: json.NewDecoder(strings.NewReader(s)), keys: keys, values: values}
	w.dec.UseNumber()
	if err := w.value(""); err != nil || !w.changed {
		return s
	}
	return w.out.String()
}

// jsonRenamer copies a JSON document token by token, renaming keys and mapping values.
type jsonRenamer struct {
	src     string
	dec     *json.Decoder
	out     strings.Builder
	keys    map[string]string
	values  map[string]func(string) string
	changed bool
}

func (w *jsonRenamer) value(path string) error {
	off := w.dec.InputOffset()
	t, err := w.dec.Token()
	if err != nil {
		return err
	}
	switch v := t.(type) {
	case json.Delim:
		if v == '[' {
			w.out.WriteByte('[')
			for i := 0; w.dec.More(); i++ {
				if i > 0 {
					w.out.WriteByte(',')
				}
				if err := w.value(path + "[]"); err != nil {
					return err
				}
			}
			if _, err := w.dec.Token(); err != nil {
				return err
			}
			w.out.WriteByte(']')
			return nil
		}
		w.out.WriteByte('{')
		for i := 0; w.dec.More(); i++ {
			koff := w.dec.InputOffset()
			kt, err := w.dec.Token()
			if err != nil {
				return err
			}
			k, _ := kt.(string)
			rawKey := w.raw(koff)
			p := k
			if path != "" {
				p = path + "." + k
			}
			if i > 0 {
				w.out.WriteByte(',')
			}
			if n, ok := w.keys[p]; ok && n != k {
				w.changed = true
				w.str(n)
			} else {
				w.out.WriteString(rawKey)
			}
			w.out.WriteByte(':')
			if f := w.values[p]; f != nil {
				var raw json.RawMessage
				if err := w.dec.Decode(&raw); err != nil {
					return err
				}
				var sv string
				if json.Unmarshal(raw, &sv) == nil && f(sv) != sv {
					w.changed = true
					w.str(f(sv))
				} else {
					w.out.Write(raw)
				}
				continue
			}
			if err := w.value(p); err != nil {
				return err
			}
		}
		if _, err := w.dec.Token(); err != nil {
			return err
		}
		w.out.WriteByte('}')
	default:
		// a string, a number, true, false or null: its bytes as they are
		w.out.WriteString(w.raw(off))
	}
	return nil
}

// raw returns the bytes of the token read since the input offset off, without the separators
// before it.
func (w *jsonRenamer) raw(off int64) string {
	return strings.TrimLeft(w.src[off:w.dec.InputOffset()], " \t\r\n,:")
}

// str writes a JSON string the way encoding/json does (the encoding of internal/audit).
func (w *jsonRenamer) str(s string) {
	b, _ := json.Marshal(s)
	w.out.Write(b)
}
