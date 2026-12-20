package db

// 20122026_RowidTriggers (PostgreSQL only): on PostgreSQL, a table with an INTEGER PRIMARY KEY gets
// its ids from a bf_rowid trigger whose function, bf_rowid_<table>, names the table in its body
// (emitRowidTrigger). Before 20/12/2026 the translation of ALTER TABLE … RENAME TO left that
// function as it was: the trigger followed the table, but its function still read the former
// name, and every insert without an id failed with "relation … does not exist". That hit the
// tables renamed by 06122026_TablesEnglish (admin_workshop_drafts, admin_workshop_files,
// admin_workshop_publications): no workshop draft, upload or publication could be written.
//
// The translation now writes the trigger again after a rename (renamedRowidTrigger). This
// migration repairs the databases renamed before: every bf_rowid trigger of the schema whose
// function is not the one of its table is written again from the catalog, the former function
// is dropped, and with AUTOINCREMENT the table's sqlite_sequence row takes the new name (as
// SQLite does on a rename). Nothing to do on SQLite, nor on a database without such a trigger;
// a second run finds nothing.

import (
	"fmt"
	"strings"
)

// repairRowidTriggers runs 20122026_RowidTriggers.
func repairRowidTriggers(p *migrationClient) {
	pc, ok := p.db.conn.(*pgConnection)
	if !ok {
		return
	}
	if err := p.db.acquire(p.ctx); err != nil {
		panic(migrationError{err})
	}
	defer p.db.release()
	res, err := pc.run("SELECT c.relname, f.proname FROM pg_trigger t" +
		" JOIN pg_class c ON c.oid = t.tgrelid" +
		" JOIN pg_namespace n ON n.oid = c.relnamespace" +
		" JOIN pg_proc f ON f.oid = t.tgfoid" +
		" WHERE t.tgname = 'bf_rowid' AND n.nspname = current_schema()" +
		" ORDER BY c.relname")
	if err != nil {
		panic(migrationError{fmt.Errorf("bf_rowid triggers: %w", err)})
	}
	cat := pc.tr.ref.catalog()
	for _, r := range res {
		for _, row := range r.rows {
			table, fn := string(row[0]), string(row[1])
			if fn == rowidFunction(table) {
				continue
			}
			tab := cat.table(table)
			if tab == nil || tab.ipk == "" {
				p.log.Warn("PostgreSQL: the bf_rowid trigger of " + table + " calls " + fn +
					", but the schema has no INTEGER PRIMARY KEY for that table: left as it is")
				continue
			}
			sql := rowidTriggerSQL("", table, tab.ipk, tab.autoinc) +
				"; DROP FUNCTION IF EXISTS " + pgIdent(fn) + "()"
			if old, ok := strings.CutPrefix(fn, "bf_rowid_"); ok && tab.autoinc {
				sql += "; UPDATE sqlite_sequence SET name = " + pgQuote(table) + " WHERE name = " + pgQuote(old) +
					" AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = " + pgQuote(table) + ")"
			}
			if _, err := pc.run(sql); err != nil {
				panic(migrationError{fmt.Errorf("bf_rowid trigger of %s: %w", table, err)})
			}
			p.log.Info("PostgreSQL: bf_rowid trigger of " + table + " written again (it called " + fn + ")")
		}
	}
}
