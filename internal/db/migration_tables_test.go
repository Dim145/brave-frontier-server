package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Tests of 06122026_TablesEnglish: a database left by the code before the renaming (the
// migrations stopped before it, rows written under the former names) comes out with the English
// tables, columns, indexes and milestone keys; nothing is lost; a second run and a resumed run
// change nothing; a fresh database has the same schema.

const tablesMigration = "06122026_TablesEnglish"

// oldStateDB returns a database migrated up to the extension migration stop (excluded): the
// schema the code of that time left.
func oldStateDB(t *testing.T, d *DB, stop string) *DB {
	t.Helper()
	extensionStopBefore = stop
	defer func() { extensionStopBefore = "" }()
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatalf("Migrate up to %s: %v", stop, err)
	}
	return d
}

// rawExec runs SQL without the PostgreSQL translation (which only knows the final schema): the
// rows of the former tables, as the former code wrote them.
func rawExec(t *testing.T, d *DB, sql string) [][]string {
	t.Helper()
	if pc, ok := d.conn.(*pgConnection); ok {
		if err := d.acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
		defer d.release()
		res, err := pc.run(sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		var out [][]string
		for _, r := range res {
			for _, row := range r.rows {
				var vs []string
				for _, v := range row {
					vs = append(vs, string(v))
				}
				out = append(out, vs)
			}
		}
		return out
	}
	res := mustExec(t, d, sql)
	var out [][]string
	for _, row := range res.Rows() {
		var vs []string
		for i := 0; i < row.Len(); i++ {
			vs = append(vs, row.At(i).String())
		}
		out = append(out, vs)
	}
	return out
}

// tableDigest returns the number of rows of the table and a digest of their values, columns in
// the given order (ids first, so the order is stable on both engines).
func tableDigest(t *testing.T, d *DB, table, cols string) (int, string) {
	t.Helper()
	rows := rawExec(t, d, "SELECT "+cols+" FROM "+table+" ORDER BY 1, 2")
	h := sha256.New()
	for _, r := range rows {
		fmt.Fprintf(h, "%q\n", r)
	}
	return len(rows), hex.EncodeToString(h.Sum(nil))[:16]
}

// tablesFixture writes rows under the former names, as the former code wrote them.
func tablesFixture(t *testing.T, d *DB) {
	t.Helper()
	rawExec(t, d, `INSERT INTO admin_atelier_drafts(id, kind, ident, form, published_form, revision, verdict, verdict_text,`+
		` created_at, created_by, updated_at, updated_by, published_at, publication_id) VALUES`+
		` (1, 'jeton', '9001', '{"id":"9001","nom":"A"}', '', 2, '', '', 10, 1, 11, 1, 0, 0),`+
		` (2, 'unite', '7001', '{"id":"7001"}', '{"id":"7001"}', 1, '', '', 12, 1, 12, 1, 13, 1)`)
	rawExec(t, d, `INSERT INTO admin_atelier_files(id, draft_id, slot, path, sha256, size, width, height, source, created_at,`+
		` created_by, published_at) VALUES (1, 2, 'unit_ills_full_7001.png', 'unit/img/unit_ills_full_7001.png', 'ab', 3, 1, 1,`+
		` 'depot', 12, 1, 13)`)
	rawExec(t, d, `INSERT INTO admin_atelier_publications(id, created_at, actor_id, actor_login, summary, contents, files, versions)`+
		` VALUES (1, 13, 1, 'admin', 's', '[]', '[]', '[]')`)
	rawExec(t, d, `INSERT INTO push_jalons(cle, fait_le) VALUES ('semaine:12', 100), ('manche:3:1', 101), ('combat:3:1:2', 102),`+
		` ('recompenses:3:1', 103), ('autre:1', 104), ('week:13', 105)`)
}

var tablesDigestCols = map[string]string{
	"admin_workshop_drafts": "id, kind, ident, form, published_form, revision, verdict, verdict_text, created_at, created_by," +
		" updated_at, updated_by, published_at, publication_id",
	"admin_workshop_files":        "id, draft_id, slot, path, sha256, size, width, height, source, created_at, created_by, published_at",
	"admin_workshop_publications": "id, created_at, actor_id, actor_login, summary, contents, files, versions",
}

var tablesOld = map[string]string{"admin_workshop_drafts": "admin_atelier_drafts", "admin_workshop_files": "admin_atelier_files",
	"admin_workshop_publications": "admin_atelier_publications"}

func checkTablesMigration(t *testing.T, d *DB, resume bool) {
	t.Helper()
	ctx := context.Background()
	oldStateDB(t, d, tablesMigration)
	tablesFixture(t, d)
	before := map[string]string{}
	for nt, cols := range tablesDigestCols {
		n, sum := tableDigest(t, d, tablesOld[nt], cols)
		before[nt] = fmt.Sprint(n, sum)
	}
	if resume {
		// A run stopped half-way: the drafts already renamed, the rest not.
		rawExec(t, d, "ALTER TABLE admin_atelier_drafts RENAME TO admin_workshop_drafts")
	}
	for pass := 1; pass <= 2; pass++ {
		if pass == 2 {
			mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+tablesMigration+"';")
		}
		// Only this migration: the later ones rewrite the values of the fixture.
		extensionStopBefore = "06122026_StoredValuesEnglish"
		err := d.Migrate(ctx, testEnv())
		extensionStopBefore = ""
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		p := &migrationClient{ctx: ctx, db: d, log: d.log}
		for _, tr := range tableRenames {
			if p.hasTable(tr.old) || !p.hasTable(tr.new) {
				t.Errorf("pass %d: table %s still there or %s missing", pass, tr.old, tr.new)
			}
		}
		for _, c := range columnRenames {
			if p.hasColumn(c.table, c.old) || !p.hasColumn(c.table, c.new) {
				t.Errorf("pass %d: column %s.%s", pass, c.table, c.new)
			}
		}
		for nt, cols := range tablesDigestCols {
			n, sum := tableDigest(t, d, nt, cols)
			if got := fmt.Sprint(n, sum); got != before[nt] {
				t.Errorf("pass %d: %s: %s, before %s", pass, nt, got, before[nt])
			}
		}
		var keys []string
		for _, r := range mustExec(t, d, "SELECT name, done_at FROM push_milestones ORDER BY done_at;").Rows() {
			keys = append(keys, r.String("name")+"@"+r.String("done_at"))
		}
		want := []string{"week:12@100", "round:3:1@101", "battle:3:1:2@102", "rewards:3:1@103", "autre:1@104", "week:13@105"}
		if !slices.Equal(keys, want) {
			t.Errorf("pass %d: milestones %v, expected %v", pass, keys, want)
		}
		// The unique indexes hold under their new names.
		if _, err := d.Exec(ctx, "INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by)"+
			" VALUES('jeton', '9001', '{}', 1, 1, 1, 1);"); err == nil {
			t.Errorf("pass %d: duplicate (kind, ident) accepted", pass)
		}
		if _, err := d.Exec(ctx, "INSERT INTO push_milestones(name, done_at) VALUES('week:12', 1) ON CONFLICT(name) DO NOTHING;"); err != nil {
			t.Errorf("pass %d: ON CONFLICT(name): %v", pass, err)
		}
	}
	// After all the migrations, new rows get their id under the new names. On PostgreSQL the id
	// trigger of a table renamed by the former translation (or by hand, as the resumed run above)
	// kept reading the former table until 20122026_RowidTriggers (migration_rowid.go).
	if err := d.Migrate(ctx, testEnv()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	res, err := d.Exec(ctx, "INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by)"+
		" VALUES('token', '9101', '{}', 1, 1, 1, 1) RETURNING id;")
	if err != nil {
		t.Fatalf("new draft: %v", err)
	}
	draftID := res.Rows()[0].Int64("id")
	if draftID <= 0 {
		t.Errorf("new draft id %d", draftID)
	}
	if _, err := d.Exec(ctx, "INSERT INTO admin_workshop_files(draft_id, slot, path, sha256, size, width, height, source,"+
		" created_at, created_by) VALUES($1, 'icon', 'x.png', 'ab', 1, 1, 1, 'upload', 1, 1);", draftID); err != nil {
		t.Errorf("new file: %v", err)
	}
	if _, err := d.Exec(ctx, "INSERT INTO admin_workshop_publications(created_at, actor_id, actor_login, summary, contents,"+
		" files, versions) VALUES(1, 1, 'a', 's', '[]', '[]', '{}');"); err != nil {
		t.Errorf("new publication: %v", err)
	}
	if pc, ok := d.conn.(*pgConnection); ok {
		_ = pc
		rows := rawExec(t, d, "SELECT indexname FROM pg_indexes WHERE schemaname = current_schema() AND indexname LIKE 'admin_%_ident'"+
			" OR schemaname = current_schema() AND indexname LIKE 'admin_%_slot' ORDER BY 1")
		if got := fmt.Sprint(rows); got != "[[admin_workshop_drafts_ident] [admin_workshop_files_slot]]" {
			t.Errorf("indexes: %s", got)
		}
	}
}

func TestMigrateTablesEnglish(t *testing.T)       { checkTablesMigration(t, openTest(t), false) }
func TestMigrateTablesEnglishResume(t *testing.T) { checkTablesMigration(t, openTest(t), true) }
func TestPostgresMigrateTablesEnglish(t *testing.T) {
	checkTablesMigration(t, openPgTest(t), false)
}
func TestPostgresMigrateTablesEnglishResume(t *testing.T) {
	checkTablesMigration(t, openPgTest(t), true)
}

// A database migrated from the former names has the schema of a fresh one, object for object.
func TestMigrateTablesEnglishSchemaAsFresh(t *testing.T) {
	d := oldStateDB(t, openTest(t), tablesMigration)
	tablesFixture(t, d)
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatal(err)
	}
	norm := func(objs []schemaObject) []string {
		var out []string
		for _, o := range objs {
			s := o.Type + " " + o.Name + " " + o.TblName
			if o.SQL != nil {
				// SQLite keeps the text of a renamed table's statement, with the new name quoted.
				s += " " + strings.NewReplacer(`"`, "", "  ", " ").Replace(*o.SQL)
			}
			out = append(out, s)
		}
		return out
	}
	got, want := norm(dumpSchema(t, d)), norm(dumpSchema(t, migratedTest(t)))
	if !slices.Equal(got, want) {
		for i := range max(len(got), len(want)) {
			var g, w string
			if i < len(got) {
				g = got[i]
			}
			if i < len(want) {
				w = want[i]
			}
			if g != w {
				t.Errorf("schema object %d:\n migrated %s\n fresh    %s", i, g, w)
			}
		}
	}
}
