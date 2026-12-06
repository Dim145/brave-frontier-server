package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Tests of 06122026_StoredValuesEnglish: rows written with the former values (as the code before
// the renaming wrote them) come out with the English ones; unknown values stay; a second run
// and a resumed run give the same result.

const valuesMigration = "06122026_StoredValuesEnglish"

func valuesFixture(t *testing.T, d *DB) {
	t.Helper()
	mustExec(t, d, `INSERT INTO admin_themes(id, name, rule_kind, starts, ends, condition_kind, condition_ref, preset, links, created_at, created_by, updated_at, updated_by) VALUES
		(1, 'Noël', 'annuel', '12-01 00:00', '12-31 23:59', '', '', 'noel2016', '[{"kind":"annonce","ref":"7"},{"kind":"autre","ref":"x"}]', 1, 1, 1, 1),
		(2, 'Fête', 'evenement', '', '', 'evenement_semaine', '3', '', '', 1, 1, 1, 1),
		(3, 'Manuel', 'manuel', '', '', '', '', 'halloween2015', '', 1, 1, 1, 1),
		(4, 'New', 'window', '2026-01-01 00:00', '2026-01-02 00:00', '', '', '', '[{"kind":"news_post","ref":"1"}]', 1, 1, 1, 1);`)
	mustExec(t, d, `INSERT INTO admin_theme_files(theme_id, slot, source, ref, sha256, created_at, created_by) VALUES
		(1, 'fond', 'jeu', '_Holiday2016/common/base.jpg', 'a', 1, 1), (1, 'pied', 'depot', 'bb', 'bb', 1, 1),
		(1, 'titre', 'depot', 'cc', 'cc', 1, 1), (2, 'cadre', 'jeu', 'x.png', 'd', 1, 1), (2, 'inconnu', 'ailleurs', 'y', 'e', 1, 1);`)
	mustExec(t, d, `INSERT INTO admin_theme_switches(id, switched_at, reload_id, theme_id, theme_name, reason, files, wallpaper) VALUES
		(1, 10, 10001, 1, 'Noël', 'calendrier', '{"fond":{"source":"jeu","ref":"_Holiday2016/common/base.jpg","sha256":"a","size":12},"pied":{"source":"depot","ref":"bb","sha256":"bb"}}', '{"source":"depot","ref":"cc","sha256":"cc","w":640}'),
		(2, 11, 10002, 0, '', 'rechargement', '{}', '{"source":"","ref":"","sha256":""}'),
		(3, 12, 10003, 1, 'Noël', 'manual', '{"background":{"source":"game","ref":"r","sha256":"a"}}', '{"source":"upload","ref":"cc","sha256":"cc"}');`)
	mustExec(t, d, `INSERT INTO admin_theme_force(id, mode, theme_id) VALUES (1, 'aucun', 0);`)
	mustExec(t, d, `INSERT INTO admin_overlay_versions(id, path, sha256, size, content, origin, created_at) VALUES
		(1, 'server/rules.json', 'a', 1, 'x', 'atelier', 1), (2, 'server/rules.json', 'b', 1, 'y', 'admin', 2);`)
	mustExec(t, d, `INSERT INTO admin_gift_campaigns(id, title, description, rewards_json, target_json, scheduled_at, state, created_by, created_at) VALUES
		(1, 'A', '', '[]', '{"min_level":5,"with_pseudo":true,"sandbox":true}', 0, 'draft', 1, 1),
		(2, 'B', '', '[]', '{"all":true}', 0, 'done', 1, 1);`)
}

var valuesWant = map[string]string{
	"SELECT id, rule_kind, condition_kind, condition_ref, preset, links FROM admin_themes ORDER BY id;": `` +
		`[1 yearly   christmas2016 [{"kind":"news_post","ref":"7"},{"kind":"autre","ref":"x"}]]` +
		`[2 event week_event 3  ]` +
		`[3 manual   halloween2015 ]` +
		`[4 window    [{"kind":"news_post","ref":"1"}]]`,
	"SELECT theme_id, slot, source, ref FROM admin_theme_files ORDER BY theme_id, slot;": `` +
		`[1 background game _Holiday2016/common/base.jpg][1 footer upload bb][1 title upload cc]` +
		`[2 inconnu ailleurs y][2 squad_frame game x.png]`,
	"SELECT id, reason, files, wallpaper FROM admin_theme_switches ORDER BY id;": `` +
		`[1 calendar {"background":{"source":"game","ref":"_Holiday2016/common/base.jpg","sha256":"a","size":12},"footer":{"source":"upload","ref":"bb","sha256":"bb"}} {"source":"upload","ref":"cc","sha256":"cc","w":640}]` +
		`[2 reload {} {"source":"","ref":"","sha256":""}]` +
		`[3 manual {"background":{"source":"game","ref":"r","sha256":"a"}} {"source":"upload","ref":"cc","sha256":"cc"}]`,
	"SELECT id, mode FROM admin_theme_force ORDER BY id;":           `[1 none]`,
	"SELECT id, origin FROM admin_overlay_versions ORDER BY id;":    `[1 workshop][2 admin]`,
	"SELECT id, target_json FROM admin_gift_campaigns ORDER BY id;": `[1 {"min_level":5,"with_username":true,"sandbox":true}][2 {"all":true}]`,
}

func valuesDump(t *testing.T, d *DB, q string) string {
	t.Helper()
	var b strings.Builder
	res := mustExec(t, d, q)
	for _, row := range res.Rows() {
		var vs []string
		for i := 0; i < row.Len(); i++ {
			vs = append(vs, row.At(i).String())
		}
		fmt.Fprintf(&b, "[%s]", strings.Join(vs, " "))
	}
	return b.String()
}

func checkValuesMigration(t *testing.T, d *DB, resume bool) {
	t.Helper()
	ctx := context.Background()
	oldStateDB(t, d, valuesMigration)
	valuesFixture(t, d)
	if resume {
		valuesBatch = 1
		valuesBatchHook = func(table string, n int) {
			if table == "admin_theme_switches" && n == 1 {
				panic(migrationError{fmt.Errorf("stopped in %s", table)})
			}
		}
		err := d.Migrate(ctx, testEnv())
		valuesBatch, valuesBatchHook = 500, nil
		if err == nil || !strings.Contains(err.Error(), "stopped in admin_theme_switches") {
			t.Fatalf("interrupted run: %v", err)
		}
		if got := valuesDump(t, d, "SELECT id, reason FROM admin_theme_switches ORDER BY id;"); got != "[1 calendar][2 rechargement][3 manual]" {
			t.Fatalf("after the interruption: %s", got)
		}
	}
	for pass := 1; pass <= 2; pass++ {
		if pass == 2 {
			mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+valuesMigration+"';")
		}
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		for q, want := range valuesWant {
			if got := valuesDump(t, d, q); got != want {
				t.Errorf("pass %d, %s\n got  %s\n want %s", pass, q, got, want)
			}
		}
	}
}

func TestMigrateStoredValuesEnglish(t *testing.T)       { checkValuesMigration(t, openTest(t), false) }
func TestMigrateStoredValuesEnglishResume(t *testing.T) { checkValuesMigration(t, openTest(t), true) }
func TestPostgresMigrateStoredValuesEnglish(t *testing.T) {
	checkValuesMigration(t, openPgTest(t), false)
}
func TestPostgresMigrateStoredValuesEnglishResume(t *testing.T) {
	checkValuesMigration(t, openPgTest(t), true)
}
