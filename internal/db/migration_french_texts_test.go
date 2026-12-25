package db

import (
	"context"
	"testing"
)

// checkFrenchTextsMigration checks 25122026_FrenchTexts on a database that holds rows: they read
// with an empty French and nothing else of them moves; replayed, on a table that has only some
// of the columns or all of them, the migration keeps what is there.
func checkFrenchTextsMigration(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	// The base as release 1.4.1 left it.
	for _, c := range frenchTexts {
		mustExec(t, d, "ALTER TABLE "+c.table+" DROP COLUMN "+c.column+";")
	}
	mustExec(t, d, "INSERT INTO admin_announcements(state, post_id, title, body, push, push_title, updated_at)"+
		" VALUES('published', 4, 'Winter', 'Snow', 1, 'Now', 10);")
	mustExec(t, d, "INSERT INTO admin_gift_campaigns(title, description, rewards_json, target_json, scheduled_at, state, created_by, created_at, repeat_every)"+
		" VALUES('Xmas', 'Merry Christmas', '[]', '{}', 20, 'scheduled', 1, 10, 'week');")
	replay := func() {
		t.Helper()
		mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '25122026_FrenchTexts';")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatal(err)
		}
	}
	replay()
	a := mustExec(t, d, "SELECT * FROM admin_announcements;").Front()
	if a.String("title") != "Winter" || a.String("body") != "Snow" || a.String("push_title") != "Now" || a.Int64("post_id") != 4 ||
		a.String("state") != "published" || a.String("title_fr")+a.String("body_fr")+a.String("push_title_fr")+a.String("push_text_fr") != "" {
		t.Errorf("announcement: %q %q %q", a.String("title"), a.String("body"), a.String("title_fr"))
	}
	g := mustExec(t, d, "SELECT * FROM admin_gift_campaigns;").Front()
	if g.String("title") != "Xmas" || g.String("description") != "Merry Christmas" || g.String("state") != "scheduled" ||
		g.String("repeat_every") != "week" || g.String("title_fr")+g.String("description_fr") != "" {
		t.Errorf("campaign: %q %q %q", g.String("title"), g.String("description"), g.String("title_fr"))
	}
	mustExec(t, d, "UPDATE admin_gift_campaigns SET title_fr = 'No\u00ebl';")
	mustExec(t, d, "ALTER TABLE admin_gift_campaigns DROP COLUMN description_fr;") // a run cut in the middle
	replay()
	replay()
	g = mustExec(t, d, "SELECT title_fr, description_fr FROM admin_gift_campaigns;").Front()
	if g.String("title_fr") != "No\u00ebl" || g.String("description_fr") != "" {
		t.Errorf("replayed: %q %q", g.String("title_fr"), g.String("description_fr"))
	}
}

func TestMigrateFrenchTexts(t *testing.T) { checkFrenchTextsMigration(t, migratedTest(t)) }

func TestPostgresMigrateFrenchTexts(t *testing.T) { checkFrenchTextsMigration(t, migratedPgTest(t)) }
