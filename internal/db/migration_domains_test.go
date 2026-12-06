package db

import (
	"context"
	"testing"
)

// Tests of 06122026_I18nDomainsEnglish: the stored texts of the admin tables, written with the
// former domains, name the new ones; the journal keeps its rows; a text that is not a stored
// one, and an unknown domain, stay; a second run changes nothing.

const domainsMigration = "06122026_I18nDomainsEnglish"

func domainsFixture(t *testing.T, d *DB) {
	t.Helper()
	mustExec(t, d, `INSERT INTO admin_gift_campaigns(id, title, description, rewards_json, target_json, scheduled_at, state, created_by, created_at, error) VALUES
		(1, 'A', '', '[]', '{}', 0, 'failed', 1, 1, 'i18n:1:{"d":"cadeaux","id":"deletion"}'),
		(2, 'B', '', '[]', '{}', 0, 'failed', 1, 1, 'i18n:1:{"d":"defis","id":"x %s","args":[{"m":{"d":"internal/atelier","id":"y"}}]}'),
		(3, 'C', 'plain "d":"surcouche" text', '[]', '{}', 0, 'draft', 1, 1, ''),
		(4, 'D', '', '[]', '{}', 0, 'failed', 1, 1, 'i18n:1:{"d":"inconnu","id":"z"}');`)
	mustExec(t, d, `INSERT INTO admin_workshop_drafts(id, kind, ident, form, published_form, revision, verdict, verdict_text, created_at, created_by, updated_at, updated_by, published_at, publication_id) VALUES
		(1, 'token', '9001', '{}', '', 1, 'ready', 'i18n:1:{"d":"internal/atelier","id":"published, nothing pending"}', 1, 1, 1, 1, 0, 0);`)
	mustExec(t, d, `INSERT INTO admin_workshop_publications(id, created_at, actor_id, actor_login, summary, contents, files, versions) VALUES
		(1, 1, 1, 'admin', 'i18n:1:{"d":"atelier","id":"s"}', '[{"note":"i18n:1:{\"d\":\"annonces\",\"id\":\"n\"}"}]', '[]', '[]');`)
	mustExec(t, d, `INSERT INTO admin_audit_log(id, created_at, actor_kind, actor_id, actor_name, ip, action, target_kind, target_id, result, summary, before_json, after_json, error) VALUES
		(1, 1, 'admin', 1, 'admin', '', 'overlay.write', 'file', 'x', 'ok', 'i18n:1:{"d":"surcouche","id":"deletion"}', '', '', '');`)
}

var domainsWant = map[string]string{
	"SELECT id, description, error FROM admin_gift_campaigns ORDER BY id;": `[1  i18n:1:{"d":"gifts","id":"deletion"}]` +
		`[2  i18n:1:{"d":"challenges","id":"x %s","args":[{"m":{"d":"internal/workshop","id":"y"}}]}]` +
		`[3 plain "d":"surcouche" text ][4  i18n:1:{"d":"inconnu","id":"z"}]`,
	"SELECT id, verdict_text FROM admin_workshop_drafts ORDER BY id;": `[1 i18n:1:{"d":"internal/workshop","id":"published, nothing pending"}]`,
	"SELECT id, summary, contents FROM admin_workshop_publications ORDER BY id;": `[1 i18n:1:{"d":"workshop","id":"s"} ` +
		`[{"note":"i18n:1:{\"d\":\"news\",\"id\":\"n\"}"}]]`,
	"SELECT id, summary FROM admin_audit_log ORDER BY id;": `[1 i18n:1:{"d":"surcouche","id":"deletion"}]`,
}

func checkDomainsMigration(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	oldStateDB(t, d, domainsMigration)
	domainsFixture(t, d)
	for pass := 1; pass <= 2; pass++ {
		if pass == 2 {
			mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+domainsMigration+"';")
		}
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		for q, want := range domainsWant {
			if got := valuesDump(t, d, q); got != want {
				t.Errorf("pass %d, %s\n got  %s\n want %s", pass, q, got, want)
			}
		}
	}
}

func TestMigrateI18nDomainsEnglish(t *testing.T)         { checkDomainsMigration(t, openTest(t)) }
func TestPostgresMigrateI18nDomainsEnglish(t *testing.T) { checkDomainsMigration(t, openPgTest(t)) }
