package db

// The image generation tables (migration_imagegen.go, docs/web/imagegen.md): the defaults of
// the settings row, and the statements of internal/imagegen, on SQLite and on PostgreSQL.

import (
	"context"
	"testing"
)

// imageGenStatements are statements of internal/imagegen, in order; want: the first column of
// the first row ("" when the statement returns no row).
var imageGenStatements = []struct{ sql, want string }{
	{"SELECT fal_key || '|' || models || '|' || default_model || '|' || cutout_model || '|' || monthly_cap_micros || '|' || revision FROM imagegen_settings WHERE id = 1;",
		"|||cutout|20000000|0"},
	{"UPDATE imagegen_settings SET fal_key = 'k', models = '[]', default_model = 'm', cutout_model = '', monthly_cap_micros = 5000000," +
		" revision = 1, updated_at = 10, updated_by = 1 WHERE id = 1 AND revision = 0;", ""},
	{"SELECT revision FROM imagegen_settings WHERE id = 1;", "1"},
	{"INSERT INTO imagegen_jobs (created_at, created_by, created_login, state, model, provider, endpoint, family, prompt," +
		" params, refs, images, cost_micros, counted) VALUES (100, 1, 'admin', 'queued', 'm', 'fal', 'fal-ai/x/edit', 'f', 'p'," +
		" '{}', '[]', 2, 300000, 1) RETURNING id;", "1"},
	{"INSERT INTO imagegen_jobs (created_at, created_by, created_login, state, model, provider, endpoint, family, prompt," +
		" params, refs, images, cost_micros, counted) VALUES (200, 1, 'admin', 'queued', 'm', 'fal', 'fal-ai/x/edit', 'f', 'p'," +
		" '{}', '[]', 1, 150000, 1) RETURNING id;", "2"},
	{"UPDATE imagegen_jobs SET state = 'running', started_at = 210 WHERE id = 2 AND state = 'queued';", ""},
	{"SELECT COALESCE(SUM(cost_micros), 0) FROM imagegen_jobs WHERE counted = 1 AND created_at >= 100 AND created_at < 300;", "450000"},
	// At startup, the jobs a stopped server left.
	{"UPDATE imagegen_jobs SET state = 'error', counted = 0, error = 'x', finished_at = 400 WHERE state = 'queued';", ""},
	{"UPDATE imagegen_jobs SET state = 'error', error = 'y', finished_at = 400 WHERE state = 'running';", ""},
	{"SELECT state || ':' || counted || ':' || error FROM imagegen_jobs WHERE id = 1;", "error:0:x"},
	{"SELECT state || ':' || counted || ':' || error FROM imagegen_jobs WHERE id = 2;", "error:1:y"},
	{"SELECT model, state, COUNT(*) AS n FROM imagegen_jobs GROUP BY model, state ORDER BY model, state;", "m"},
	// Jobs bound to a workshop draft (batches IG3 and IG6): a generation, then a background
	// removal of one of its images.
	{"INSERT INTO imagegen_jobs (created_at, created_by, created_login, state, op, source_sha, draft_id, slot, model," +
		" provider, endpoint, family, prompt, params, refs, images, cost_micros, counted, results) VALUES (300, 1, 'admin'," +
		" 'queued', 'cutout', 'abc', 7, 'unit/img/unit_ills_full_910031.png', 'cutout', 'fal', 'fal-ai/bria/background/remove'," +
		" 'bria-rmbg', '', '{}', '[]', 1, 18000, 1, '[]') RETURNING id;", "3"},
	{"SELECT COUNT(*) AS n FROM imagegen_jobs WHERE draft_id = 7;", "1"},
	{"SELECT op || ':' || source_sha || ':' || slot FROM imagegen_jobs WHERE draft_id = 7 ORDER BY id DESC LIMIT 20 OFFSET 0;",
		"cutout:abc:unit/img/unit_ills_full_910031.png"},
	{"SELECT op || ':' || draft_id || ':' || slot FROM imagegen_jobs WHERE id = 1;", "generate:0:"},
	{"UPDATE imagegen_jobs SET deleted_at = 500, deleted_by = 1 WHERE id = 2 AND deleted_at = 0;", ""},
	{"SELECT deleted_at FROM imagegen_jobs WHERE id = 2;", "500"},
	// The ids never go back.
	{"DELETE FROM imagegen_jobs;", ""},
	{"INSERT INTO imagegen_jobs (created_at, state) VALUES (600, 'queued') RETURNING id;", "4"},
	// Local image servers (batch IG5, 20122026_ImageGenLocal): the servers of the settings, the
	// server of a job, its recovery at startup, the ComfyUI workflows.
	{"SELECT '[' || servers || ']' FROM imagegen_settings WHERE id = 1;", "[]"},
	{"UPDATE imagegen_settings SET servers = '[{\"id\":\"lan\"}]', revision = 2 WHERE id = 1 AND revision = 1;", ""},
	{"INSERT INTO imagegen_jobs (created_at, state, provider, server, cost_micros) VALUES (700, 'running', 'comfyui', 'lan', 0)" +
		" RETURNING id;", "5"},
	{"UPDATE imagegen_jobs SET state = 'error', error = 'z', counted = 0, finished_at = 800 WHERE state = 'running' AND server <> '';", ""},
	{"SELECT state || ':' || counted || ':' || server FROM imagegen_jobs WHERE id = 5;", "error:0:lan"},
	{"SELECT server FROM imagegen_jobs WHERE id = 4;", ""},
	{"INSERT INTO imagegen_workflows (id, label, op, workflow, created_at, updated_at, updated_by)" +
		" VALUES ('sdxl', 'SDXL', 'generate', '{}', 1, 1, 1);", ""},
	{"UPDATE imagegen_workflows SET label = 'SDXL base', op = 'generate', workflow = '{\"3\":{}}', updated_at = 2," +
		" updated_by = 1 WHERE id = 'sdxl';", ""},
	{"SELECT id, label, op, workflow, created_at, updated_at, updated_by FROM imagegen_workflows ORDER BY id;", "sdxl"},
	{"DELETE FROM imagegen_workflows WHERE id = 'sdxl';", ""},
	{"SELECT COUNT(*) FROM imagegen_workflows;", "0"},
}

func checkImageGenStatements(t *testing.T, run func(sql string) (string, error)) {
	t.Helper()
	for _, s := range imageGenStatements {
		got, err := run(s.sql)
		if err != nil {
			t.Fatalf("%s: %v", s.sql, err)
		}
		if got != s.want {
			t.Errorf("%s: %q, want %q", s.sql, got, s.want)
		}
	}
}

// TestImageGenTables: the statements on SQLite.
func TestImageGenTables(t *testing.T) {
	d := migratedTest(t)
	checkImageGenStatements(t, func(sql string) (string, error) {
		res, err := d.Exec(context.Background(), sql)
		if err != nil || res.Empty() {
			return "", err
		}
		return res.At(0).At(0).String(), nil
	})
}

// TestPostgresImageGenTables: the same statements, translated for PostgreSQL.
func TestPostgresImageGenTables(t *testing.T) {
	d := migratedPgTest(t)
	checkImageGenStatements(t, func(sql string) (string, error) {
		res, err := d.Exec(context.Background(), sql)
		if err != nil || res.Empty() {
			return "", err
		}
		return res.At(0).At(0).String(), nil
	})
}
