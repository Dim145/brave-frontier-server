package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Tests of the bf_rowid trigger after a rename (migration_rowid.go, renamedRowidTrigger): the ids
// that new rows get after ALTER TABLE … RENAME TO and RENAME COLUMN are SQLite's on both
// engines, and 20122026_RowidTriggers repairs a database renamed by the former translation.

// rowidRenameIDs renames tables and an INTEGER PRIMARY KEY column, with and without AUTOINCREMENT,
// inserting rows without an id in between, and returns the ids the rows got.
func rowidRenameIDs(t *testing.T, d *DB) string {
	t.Helper()
	for _, sql := range []string{
		"CREATE TEMP TABLE rr_auto(id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT);",
		"INSERT INTO rr_auto(v) VALUES('a');",
		"INSERT INTO rr_auto(v) VALUES('b');",
		"INSERT INTO rr_auto(v) VALUES('c');",
		"DELETE FROM rr_auto WHERE id = 3;",
		"ALTER TABLE rr_auto RENAME TO rr_auto2;",
		// AUTOINCREMENT: the sequence follows the rename, 3 is not given again.
		"INSERT INTO rr_auto2(v) VALUES('d');",
		"CREATE TEMP TABLE rr_plain(id INTEGER PRIMARY KEY, v TEXT);",
		"INSERT INTO rr_plain(v) VALUES('a');",
		"INSERT INTO rr_plain(v) VALUES('b');",
		"ALTER TABLE rr_plain RENAME COLUMN id TO pid;",
		"INSERT INTO rr_plain(v) VALUES('c');",
		"ALTER TABLE rr_plain RENAME TO rr_plain2;",
		"INSERT INTO rr_plain2(v) VALUES('d');",
	} {
		mustExec(t, d, sql)
	}
	var out []string
	for _, q := range []string{"SELECT id AS n FROM rr_auto2 ORDER BY id;", "SELECT pid AS n FROM rr_plain2 ORDER BY pid;"} {
		var ids []string
		for _, r := range mustExec(t, d, q).Rows() {
			ids = append(ids, r.String("n"))
		}
		out = append(out, strings.Join(ids, ","))
	}
	return strings.Join(out, " ")
}

const rowidRenameWant = "1,2,4 1,2,3,4"

func TestRowidAfterRename(t *testing.T) {
	if got := rowidRenameIDs(t, openTest(t)); got != rowidRenameWant {
		t.Errorf("ids %q, expected %q", got, rowidRenameWant)
	}
}

func TestPostgresRowidAfterRename(t *testing.T) {
	if got := rowidRenameIDs(t, openPgTest(t)); got != rowidRenameWant {
		t.Errorf("ids %q, expected %q", got, rowidRenameWant)
	}
}

// A database renamed by the former translation: the trigger of admin_workshop_drafts calls the
// function written for admin_atelier_drafts, which reads a table that is gone.
func TestPostgresRepairRowidTriggers(t *testing.T) {
	ctx := context.Background()
	d := migratedPgTest(t)
	rawExec(t, d, "ALTER TABLE admin_workshop_drafts RENAME TO admin_atelier_drafts; "+
		rowidTriggerSQL("", "admin_atelier_drafts", "id", false)+
		"; DROP FUNCTION bf_rowid_admin_workshop_drafts(); ALTER TABLE admin_atelier_drafts RENAME TO admin_workshop_drafts")
	insert := func(ident string) error {
		_, err := d.Exec(ctx, "INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by)"+
			" VALUES('jeton', $1, '{}', 1, 1, 1, 1);", ident)
		return err
	}
	if err := insert("1"); err == nil || !strings.Contains(err.Error(), "admin_atelier_drafts") {
		t.Fatalf("the broken state is not reproduced: %v", err)
	}
	functions := func() string {
		return fmt.Sprint(rawExec(t, d, "SELECT f.proname FROM pg_proc f JOIN pg_namespace n ON n.oid = f.pronamespace"+
			" WHERE n.nspname = current_schema() AND f.proname LIKE 'bf_rowid_admin_%drafts' ORDER BY 1"))
	}
	for pass := 1; pass <= 2; pass++ {
		mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '20122026_RowidTriggers';")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if err := insert(fmt.Sprint(10 + pass)); err != nil {
			t.Errorf("pass %d: insert after the repair: %v", pass, err)
		}
		if got := functions(); got != "[[bf_rowid_admin_workshop_drafts]]" {
			t.Errorf("pass %d: functions %s", pass, got)
		}
	}
	ids := mustExec(t, d, "SELECT id FROM admin_workshop_drafts ORDER BY id;").Rows()
	if len(ids) != 2 || ids[0].Int64("id") != 1 || ids[1].Int64("id") != 2 {
		t.Errorf("ids %v", ids)
	}
}
