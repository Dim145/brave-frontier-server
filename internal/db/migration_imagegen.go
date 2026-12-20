package db

// AI image generation of the workshop (20122026_ImageGen, internal/imagegen,
// docs/web/imagegen.md): the two tables of the "Image generation" admin module.
//   - imagegen_settings: one row (id 1), written by the admin. fal_key is a secret, never shown
//     back; models is a JSON list (id, label, provider, family, endpoint, price, on/off), ''
//     for the defaults of the code; cutout_model is the background removal model ('': none);
//     the money columns are in millionths of a US dollar.
//   - imagegen_jobs: one row per request: its state (queued, running, done, error), its
//     operation (op: generate, or cutout for a background removal, with the candidate it
//     derives from in source_sha), the workshop draft and slot it is bound to (draft_id 0: none;
//     slot: the slot's target path, batches IG3 and IG6), the model and the endpoint called, the
//     prompt, the parameters and the references (JSON), the estimated cost, whether it counts
//     toward the monthly cap, the digests of the candidates written under the overlay, the
//     error, and when its candidates were deleted.
//
// The job ids are INTEGER PRIMARY KEY AUTOINCREMENT: an id is never given twice, even after
// the last rows go (on PostgreSQL the translation gives the table a BEFORE INSERT trigger).

// createImageGenTables is the 20122026_ImageGen migration.
func createImageGenTables(p *migrationClient) {
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS imagegen_settings(" +
			"id INTEGER PRIMARY KEY," +
			"fal_key TEXT NOT NULL DEFAULT ''," +
			"models TEXT NOT NULL DEFAULT ''," +
			"default_model TEXT NOT NULL DEFAULT ''," +
			"cutout_model TEXT NOT NULL DEFAULT 'cutout'," +
			"monthly_cap_micros INTEGER NOT NULL DEFAULT 20000000," +
			"revision INTEGER NOT NULL DEFAULT 0," +
			"updated_at INTEGER NOT NULL DEFAULT 0," +
			"updated_by INTEGER NOT NULL DEFAULT 0);",
	)
	p.execSqlSync("INSERT INTO imagegen_settings(id) VALUES (1) ON CONFLICT(id) DO NOTHING;")
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS imagegen_jobs(" +
			"id INTEGER PRIMARY KEY AUTOINCREMENT," +
			"created_at INTEGER NOT NULL DEFAULT 0," +
			"created_by INTEGER NOT NULL DEFAULT 0," +
			"created_login TEXT NOT NULL DEFAULT ''," +
			"state TEXT NOT NULL DEFAULT 'queued'," +
			"op TEXT NOT NULL DEFAULT 'generate'," +
			"draft_id INTEGER NOT NULL DEFAULT 0," +
			"slot TEXT NOT NULL DEFAULT ''," +
			"source_sha TEXT NOT NULL DEFAULT ''," +
			"model TEXT NOT NULL DEFAULT ''," +
			"provider TEXT NOT NULL DEFAULT ''," +
			"endpoint TEXT NOT NULL DEFAULT ''," +
			"family TEXT NOT NULL DEFAULT ''," +
			"prompt TEXT NOT NULL DEFAULT ''," +
			"params TEXT NOT NULL DEFAULT '{}'," +
			"refs TEXT NOT NULL DEFAULT '[]'," +
			"images INTEGER NOT NULL DEFAULT 1," +
			"cost_micros INTEGER NOT NULL DEFAULT 0," +
			"counted INTEGER NOT NULL DEFAULT 1," +
			"results TEXT NOT NULL DEFAULT '[]'," +
			"error TEXT NOT NULL DEFAULT ''," +
			"started_at INTEGER NOT NULL DEFAULT 0," +
			"finished_at INTEGER NOT NULL DEFAULT 0," +
			"deleted_at INTEGER NOT NULL DEFAULT 0," +
			"deleted_by INTEGER NOT NULL DEFAULT 0);",
	)
	p.execSqlSync("CREATE INDEX IF NOT EXISTS imagegen_jobs_created ON imagegen_jobs(created_at);")
	p.execSqlSync("CREATE INDEX IF NOT EXISTS imagegen_jobs_state ON imagegen_jobs(state);")
	p.execSqlSync("CREATE INDEX IF NOT EXISTS imagegen_jobs_draft ON imagegen_jobs(draft_id, created_at);")
}

// addImageGenLocal is the 20122026_ImageGenLocal migration (batch IG5, local image servers):
//   - imagegen_settings.servers: the local servers, a JSON list (id, label, kind comfyui or
//     openai, url, token: a secret, timeout, on/off), empty for none;
//   - imagegen_jobs.server: the id of the local server a job ran on (empty: fal);
//   - imagegen_workflows: the ComfyUI workflows (API-format JSON), by id; op is generate or
//     cutout.
//
// Each column is added only when missing, so that a retry after a partial run passes.
func addImageGenLocal(p *migrationClient) {
	if _, err := p.db.Exec(p.ctx, "SELECT servers FROM imagegen_settings WHERE 0;"); err != nil {
		p.execSqlSync("ALTER TABLE imagegen_settings ADD COLUMN servers TEXT NOT NULL DEFAULT '';")
	}
	if _, err := p.db.Exec(p.ctx, "SELECT server FROM imagegen_jobs WHERE 0;"); err != nil {
		p.execSqlSync("ALTER TABLE imagegen_jobs ADD COLUMN server TEXT NOT NULL DEFAULT '';")
	}
	p.execSqlSync(
		"CREATE TABLE IF NOT EXISTS imagegen_workflows(" +
			"id TEXT PRIMARY KEY," +
			"label TEXT NOT NULL DEFAULT ''," +
			"op TEXT NOT NULL DEFAULT 'generate'," +
			"workflow TEXT NOT NULL DEFAULT ''," +
			"created_at INTEGER NOT NULL DEFAULT 0," +
			"updated_at INTEGER NOT NULL DEFAULT 0," +
			"updated_by INTEGER NOT NULL DEFAULT 0);",
	)
}
