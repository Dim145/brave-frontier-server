package db

// 06122026_TablesEnglish: the extension tables, columns and indexes that still had French
// names (docs/web/workshop.md, docs/push-notifications.md):
//
//	admin_atelier_drafts        -> admin_workshop_drafts        (index admin_atelier_drafts_ident -> admin_workshop_drafts_ident)
//	admin_atelier_files         -> admin_workshop_files         (index admin_atelier_files_slot -> admin_workshop_files_slot)
//	admin_atelier_publications  -> admin_workshop_publications
//	push_jalons(cle, fait_le)   -> push_milestones(name, done_at)
//
// and the keys of the push milestones already recorded (semaine:<n> -> week:<n>,
// manche:… -> round:…, combat:… -> battle:…, recompenses:… -> rewards:…): a key left in its old
// form would make the scheduler announce the current week or round a second time.
//
// Every step checks the state first (a table, a column or an index is renamed only if its old
// name is there and its new one is not; a key is renamed only if its new form is not recorded
// yet), so a run interrupted at any point resumes, and a second run changes nothing. The rows
// stay: ALTER TABLE … RENAME keeps them in both engines.

import (
	"strings"
)

// tableRenames, columnRenames, indexRenames and milestonePrefixes are the renaming of
// 06122026_TablesEnglish, frozen here.
var (
	tableRenames = []struct{ old, new string }{
		{"admin_atelier_drafts", "admin_workshop_drafts"},
		{"admin_atelier_files", "admin_workshop_files"},
		{"admin_atelier_publications", "admin_workshop_publications"},
		{"push_jalons", "push_milestones"},
	}
	columnRenames = []struct{ table, old, new string }{
		{"push_milestones", "cle", "name"},
		{"push_milestones", "fait_le", "done_at"},
	}
	indexRenames = []struct{ old, new, create string }{
		{"admin_atelier_drafts_ident", "admin_workshop_drafts_ident",
			"CREATE UNIQUE INDEX IF NOT EXISTS admin_workshop_drafts_ident ON admin_workshop_drafts(kind, ident);"},
		{"admin_atelier_files_slot", "admin_workshop_files_slot",
			"CREATE UNIQUE INDEX IF NOT EXISTS admin_workshop_files_slot ON admin_workshop_files(draft_id, slot);"},
	}
	milestonePrefixes = []struct{ old, new string }{
		{"semaine:", "week:"}, {"manche:", "round:"}, {"combat:", "battle:"}, {"recompenses:", "rewards:"},
	}
)

// renameTables runs 06122026_TablesEnglish.
func renameTables(p *migrationClient) {
	for _, t := range tableRenames {
		if p.hasTable(t.old) && !p.hasTable(t.new) {
			p.execSqlSync("ALTER TABLE " + t.old + " RENAME TO " + t.new + ";")
		}
	}
	for _, c := range columnRenames {
		if p.hasColumn(c.table, c.old) && !p.hasColumn(c.table, c.new) {
			p.execSqlSync("ALTER TABLE " + c.table + " RENAME COLUMN " + c.old + " TO " + c.new + ";")
		}
	}
	for _, ix := range indexRenames {
		// The new index first: the unique constraint never lapses.
		p.execSqlSync(ix.create)
		p.execSqlSync("DROP INDEX IF EXISTS " + ix.old + ";")
	}
	renameMilestones(p)
}

// renameMilestones renames the keys of the recorded push milestones. The table holds one row per
// week and per round: it is read at once.
func renameMilestones(p *migrationClient) {
	rows := p.execSqlSync("SELECT name FROM push_milestones ORDER BY name;").Rows()
	have := make(map[string]bool, len(rows))
	for _, r := range rows {
		have[r.String("name")] = true
	}
	for _, r := range rows {
		old := r.String("name")
		for _, m := range milestonePrefixes {
			rest, ok := strings.CutPrefix(old, m.old)
			if !ok {
				continue
			}
			if n := m.new + rest; !have[n] {
				p.execSqlSync("UPDATE push_milestones SET name = $1 WHERE name = $2;", n, old)
				have[n] = true
			}
			break
		}
	}
}

// hasTable reports whether the table exists, whatever the engine (the PostgreSQL translation
// only knows the tables of the final schema: the catalog of the engine is read directly).
func (p *migrationClient) hasTable(name string) bool {
	if pc, ok := p.db.conn.(*pgConnection); ok {
		return p.pgExists(pc, "SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = '"+name+"'")
	}
	return p.execSqlSync("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = $1;", name).Len() > 0
}

// hasColumn reports whether the table has the column, whatever the engine.
func (p *migrationClient) hasColumn(table, column string) bool {
	if pc, ok := p.db.conn.(*pgConnection); ok {
		return p.pgExists(pc, "SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = '"+
			table+"' AND column_name = '"+column+"'")
	}
	return p.execSqlSync("SELECT 1 FROM pragma_table_info($1) WHERE name = $2;", table, column).Len() > 0
}

// pgExists runs a catalog query of PostgreSQL (fixed names of this file, no input) and reports
// whether it returns a row.
func (p *migrationClient) pgExists(pc *pgConnection, sql string) bool {
	if err := p.db.acquire(p.ctx); err != nil {
		panic(migrationError{err})
	}
	defer p.db.release()
	if err := pc.ensure(); err != nil {
		panic(migrationError{err})
	}
	res, err := pc.run(sql)
	if err != nil {
		panic(migrationError{err})
	}
	return len(res) == 1 && len(res[0].rows) > 0
}
