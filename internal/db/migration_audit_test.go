package db

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Tests of 06122026_AuditLogEnglish. testdata/audit_r4a.json holds journal rows written by the
// code before the renaming (the audit rows of the test suites of the starting commit and of
// the production commit, a few per action code, actor names reduced to test names) with the
// result expected after the migration (written by the reference of the mapping, a script
// kept outside the repository).

const auditMigration = "06122026_AuditLogEnglish"

type auditFixtureRow struct {
	Action     string `json:"action"`
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
	ActorKind  string `json:"actor_kind"`
	ActorName  string `json:"actor_name"`
	Result     string `json:"result"`
	Summary    string `json:"summary"`
	Error      string `json:"error"`
	Before     string `json:"before"`
	After      string `json:"after"`
}

type auditFixture struct {
	Old auditFixtureRow `json:"old"`
	New auditFixtureRow `json:"new"`
}

// auditExtraCases are the rows that the corpus does not hold: what must stay as it is, and
// the truncation mark.
var auditExtraCases = []auditFixture{
	// an unknown action code: nothing changes, even its kind and keys
	{Old: auditFixtureRow{Action: "inconnu.action", TargetKind: "joueur", ActorKind: "system", ActorName: "serveur",
		After: `{"raison":"x"}`}, New: auditFixtureRow{Action: "inconnu.action", TargetKind: "joueur", ActorKind: "system",
		ActorName: "serveur", After: `{"raison":"x"}`}},
	// a row of the new code: nothing changes
	{Old: auditFixtureRow{Action: "players.level.update", TargetKind: "player", ActorKind: "system", ActorName: "server",
		After: `{"level":3,"reason":"r"}`}, New: auditFixtureRow{Action: "players.level.update", TargetKind: "player",
		ActorKind: "system", ActorName: "server", After: `{"level":3,"reason":"r"}`}},
	// a JSON that does not parse, and an unknown key: they stay
	{Old: auditFixtureRow{Action: "joueur.niveau", TargetKind: "joueur", ActorKind: "admin", ActorName: "serveur",
		Before: `{"niveau":`, After: `{"inconnue":1,"niveau":2,"raison":"<b>é</b>"}`},
		New: auditFixtureRow{Action: "players.level.update", TargetKind: "player", ActorKind: "admin", ActorName: "serveur",
			Before: `{"niveau":`, After: `{"inconnue":1,"level":2,"reason":"<b>é</b>"}`}},
	// the truncation mark of internal/audit, whatever the action
	{Old: auditFixtureRow{Action: "atelier.brouillon.modification", TargetKind: "atelier", ActorKind: "admin", ActorName: "admin",
		Before: `{"tronque":true,"taille":70000}`, After: `{"nom":"x"}`},
		New: auditFixtureRow{Action: "workshop.draft.update", TargetKind: "workshop", ActorKind: "admin", ActorName: "admin",
			Before: `{"truncated":true,"size":70000}`, After: `{"nom":"x"}`}},
	// an MCP call written before step R3: tool, step, target label
	{Old: auditFixtureRow{Action: "mcp.appel", TargetKind: "outil", TargetID: "joueur_fiche", ActorKind: "mcp", ActorName: "mcp:test",
		Summary: "outil joueur_fiche (aperçu)", After: `{"arguments":{"joueur":"P1"},"cible":"P1 unité 7"}`},
		New: auditFixtureRow{Action: "mcp.tool.call", TargetKind: "tool", TargetID: "player_sheet", ActorKind: "mcp", ActorName: "mcp:test",
			Summary: "tool player_sheet (preview)", After: `{"arguments":{"joueur":"P1"},"target":"P1 unit 7"}`}},
	// the actor name of a login rejected for a username that is not an account
	{Old: auditFixtureRow{Action: "connexion", TargetKind: "session", ActorKind: "admin", ActorName: "(identifiant inconnu 0a1b2c3d)",
		Result: "refused"}, New: auditFixtureRow{Action: "auth.login", TargetKind: "session", ActorKind: "admin",
		ActorName: "(unknown username 0a1b2c3d)", Result: "refused"}},
	{Old: auditFixtureRow{Action: "connexion", TargetKind: "session", ActorKind: "admin", ActorName: "(identifiant non valide)",
		Result: "refused"}, New: auditFixtureRow{Action: "auth.login", TargetKind: "session", ActorKind: "admin",
		ActorName: "(invalid username)", Result: "refused"}},
	// the stored filter of a journal export
	{Old: auditFixtureRow{Action: "journal.export", TargetKind: "journal", ActorKind: "admin", ActorName: "admin",
		After: `{"action":"double_facteur","au":"","cible":"7","cible_type":"compte","du":"","qui":"admin","resultat":""}`},
		New: auditFixtureRow{Action: "audit.export", TargetKind: "audit_log", ActorKind: "admin", ActorName: "admin",
			After: `{"action":"auth.two_factor","to":"","target_id":"7","target_kind":"account","from":"","actor":"admin","result":""}`}},
}

func loadAuditFixture(t testing.TB) []auditFixture {
	t.Helper()
	b, err := os.ReadFile("testdata/audit_r4a.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []auditFixture
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return append(out, auditExtraCases...)
}

func insertAuditRow(t testing.TB, d Database, id int64, r auditFixtureRow) {
	t.Helper()
	if _, err := d.Exec(context.Background(), "INSERT INTO admin_audit_log(id, created_at, actor_kind, actor_id, actor_name, ip, action,"+
		" target_kind, target_id, result, summary, before_json, after_json, error) VALUES($1,$2,$3,'1',$4,'10.0.0.1',$5,$6,$7,$8,$9,$10,$11,$12);",
		id, 1000+id, r.ActorKind, r.ActorName, r.Action, r.TargetKind, r.TargetID, r.Result, r.Summary, r.Before, r.After, r.Error); err != nil {
		t.Fatal(err)
	}
}

// sameJSON compares two JSON documents by value (the key order is not compared); two
// strings that are not JSON are compared as they are.
func sameJSON(a, b string) bool {
	if a == b {
		return true
	}
	dec := func(s string) (any, bool) {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		var v any
		return v, d.Decode(&v) == nil
	}
	x, ok1 := dec(a)
	y, ok2 := dec(b)
	return ok1 && ok2 && reflect.DeepEqual(x, y)
}

func checkAuditRows(t *testing.T, d *DB, cases []auditFixture, label string) {
	t.Helper()
	res := mustExec(t, d, "SELECT id, action, target_kind, target_id, actor_kind, actor_name, result, summary, error,"+
		" before_json, after_json, created_at, ip FROM admin_audit_log ORDER BY id;")
	if res.Len() != len(cases) {
		t.Fatalf("%s: %d rows, expected %d", label, res.Len(), len(cases))
	}
	bad := 0
	for i, row := range res.Rows() {
		w := cases[i].New
		got := auditFixtureRow{Action: row.String("action"), TargetKind: row.String("target_kind"), TargetID: row.String("target_id"),
			ActorKind: row.String("actor_kind"), ActorName: row.String("actor_name"), Result: row.String("result"),
			Summary: row.String("summary"), Error: row.String("error"), Before: row.String("before_json"), After: row.String("after_json")}
		if row.Int64("created_at") != 1000+row.Int64("id") || row.String("ip") != "10.0.0.1" {
			t.Errorf("%s, row %d: created_at or ip changed", label, row.Int64("id"))
		}
		jb, ja := got.Before, got.After
		got.Before, got.After = w.Before, w.After
		if got != w || !sameJSON(jb, w.Before) || !sameJSON(ja, w.After) {
			got.Before, got.After = jb, ja
			if bad++; bad <= 10 {
				t.Errorf("%s, row %d (%s):\n got  %+v\n want %+v", label, row.Int64("id"), cases[i].Old.Action, got, w)
			}
		}
	}
}

// checkAuditMigration writes the old rows, replays the migration twice (the second pass
// changes nothing), and checks the rows and the shop actor columns.
func checkAuditMigration(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	cases := loadAuditFixture(t)
	for i, c := range cases {
		insertAuditRow(t, d, int64(i+1), c.Old)
	}
	mustExec(t, d, "INSERT INTO shop_offers(id, title_en, rewards_json, created_by, created_at, updated_at)"+
		" VALUES(1, 'a', '[]', 'import-contenus', 1, 1), (2, 'b', '[]', 'admin', 1, 1);")
	for pass := 1; pass <= 2; pass++ {
		mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+auditMigration+"';")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		checkAuditRows(t, d, cases, "pass "+strconv.Itoa(pass))
		res := mustExec(t, d, "SELECT created_by FROM shop_offers ORDER BY id;")
		if res.At(0).String("created_by") != "import-content" || res.At(1).String("created_by") != "admin" {
			t.Errorf("pass %d: shop_offers.created_by %q, %q", pass, res.At(0).String("created_by"), res.At(1).String("created_by"))
		}
	}
}

// checkAuditMigrationResume stops the migration after two batches (as a crash would), then
// runs it again: the result is the same as an uninterrupted run.
func checkAuditMigrationResume(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	cases := loadAuditFixture(t)
	for i, c := range cases {
		insertAuditRow(t, d, int64(i+1), c.Old)
	}
	mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+auditMigration+"';")
	auditBatch = 50
	auditBatchHook = func(n int) {
		if n == 2 {
			panic(migrationError{fmt.Errorf("stopped after batch %d", n)})
		}
	}
	defer func() { auditBatch, auditBatchHook = 500, nil }()
	if err := d.Migrate(ctx, testEnv()); err == nil || !strings.Contains(err.Error(), "stopped after batch 2") {
		t.Fatalf("interrupted run: %v", err)
	}
	if res := mustExec(t, d, "SELECT COUNT(*) AS n FROM go_migration_status WHERE hash = '"+auditMigration+"';"); res.At(0).Int64("n") != 0 {
		t.Fatal("the interrupted migration is recorded as done")
	}
	if res := mustExec(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.draft.create';"); res.At(0).Int64("n") == 0 {
		t.Fatal("the first batches were not committed")
	}
	if res := mustExec(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'connexion';"); res.At(0).Int64("n") == 0 {
		t.Fatal("the rows after the interruption were renamed")
	}
	auditBatchHook = nil
	if err := d.Migrate(ctx, testEnv()); err != nil {
		t.Fatal(err)
	}
	checkAuditRows(t, d, cases, "resumed")
}

// checkAuditMigrationSize migrates a journal of n synthetic rows (old codes, keys and
// actors, 1 KiB of JSON each) and reports the time and the peak of the Go heap during the run.
func checkAuditMigrationSize(t *testing.T, d *DB, n int) {
	t.Helper()
	ctx := context.Background()
	pad := strings.Repeat("x", 900)
	kinds := []struct{ action, kind, after string }{
		{"joueur.monnaies", "joueur", `{"gemmes":5,"raison":"` + pad + `","zel":9}`},
		{"connexion", "session", ""},
		{"boutique.achat", "joueur", `{"achat":7,"canal":"web","contenu":[{"id":1,"type":"zel","count":2}],"etat":"ok","offre":3,"quantite":1,"titre":"` + pad + `"}`},
		{"mcp.appel", "outil", `{"arguments":{"joueur":"P1","note":"` + pad + `"},"cible":"avis 7"}`},
	}
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		k := kinds[i%len(kinds)]
		if _, err := tx.Exec(ctx, "INSERT INTO admin_audit_log(id, created_at, actor_kind, actor_id, actor_name, ip, action, target_kind,"+
			" target_id, result, summary, before_json, after_json, error) VALUES($1,$2,'system','','serveur','',$3,$4,'P1','ok','',$5,$5,'');",
			int64(i), int64(i), k.action, k.kind, k.after); err != nil {
			t.Fatal(err)
		}
		if i%5000 == 0 {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if tx, err = d.Begin(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base, peak := m.HeapAlloc, m.HeapAlloc
	auditBatchHook = func(int) {
		runtime.ReadMemStats(&m)
		peak = max(peak, m.HeapAlloc)
	}
	defer func() { auditBatchHook = nil }()
	mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+auditMigration+"';")
	start := time.Now()
	if err := d.Migrate(ctx, testEnv()); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	t.Logf("%d rows migrated in %s; Go heap: %d MiB before, %d MiB at the peak", n, took.Round(time.Millisecond), base>>20, peak>>20)
	if peak-base > 256<<20 {
		t.Errorf("the heap grew by %d MiB during the migration", (peak-base)>>20)
	}
	res := mustExec(t, d, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action IN ('players.currencies.update', 'auth.login',"+
		" 'shop.purchase.buy', 'mcp.tool.call') AND actor_name = 'server' AND target_kind IN ('player', 'session', 'tool');")
	if got := res.At(0).Int64("n"); got != int64(n) {
		t.Errorf("%d rows renamed, expected %d", got, n)
	}
	res = mustExec(t, d, "SELECT after_json FROM admin_audit_log WHERE id = 3;")
	if a := res.At(0).String("after_json"); !strings.Contains(a, `"target":"bounty 7"`) {
		t.Errorf("row 3: %s", a)
	}
}

// auditSizeRows is the size of the journal of the size test: BF_TEST_AUDIT_ROWS, 20,000 by
// default (the measure of the report used 200,000).
func auditSizeRows() int {
	if n, err := strconv.Atoi(os.Getenv("BF_TEST_AUDIT_ROWS")); err == nil && n > 0 {
		return n
	}
	return 20000
}

func TestMigrateAuditLogEnglish(t *testing.T)       { checkAuditMigration(t, migratedTest(t)) }
func TestMigrateAuditLogEnglishResume(t *testing.T) { checkAuditMigrationResume(t, migratedTest(t)) }
func TestMigrateAuditLogEnglishSize(t *testing.T) {
	checkAuditMigrationSize(t, migratedTest(t), auditSizeRows())
}

func TestPostgresMigrateAuditLogEnglish(t *testing.T) { checkAuditMigration(t, migratedPgTest(t)) }
func TestPostgresMigrateAuditLogEnglishResume(t *testing.T) {
	checkAuditMigrationResume(t, migratedPgTest(t))
}
func TestPostgresMigrateAuditLogEnglishSize(t *testing.T) {
	checkAuditMigrationSize(t, migratedPgTest(t), auditSizeRows())
}

// The tables of the migration: no new name is also an old one (a second run would rename it
// again), and the key renaming keeps the order of the keys and the bytes of the values.
func TestAuditNamesTables(t *testing.T) {
	for old, n := range auditActionNames {
		if _, ok := auditActionNames[n]; ok {
			t.Errorf("action %s -> %s: the new name is an old one", old, n)
		}
	}
	for old, n := range auditKindNames {
		if _, ok := auditKindNames[n]; ok {
			t.Errorf("kind %s -> %s: the new name is an old one", old, n)
		}
	}
	for action := range auditKeyNames {
		if _, ok := auditActionNames[action]; !ok {
			t.Errorf("keys listed for %s, which is not an old action code", action)
		}
	}
	got := renameAuditJSON(`{"raison":"a<b\u00e9","zz":[1.50,{"nom":2}],"niveau":12345678901234567890}`,
		map[string]string{"raison": "reason", "niveau": "level", "zz[].nom": "name"}, nil)
	if want := `{"reason":"a<b\u00e9","zz":[1.50,{"name":2}],"level":12345678901234567890}`; got != want {
		t.Errorf("renameAuditJSON: %s, expected %s", got, want)
	}
	for in, want := range map[string]string{"outil joueur_fiche": "tool player_sheet", "tool push_send (apply)": "tool push_send (apply)",
		"outil push_envoyer (application)": "tool push_send (apply)", "autre chose": "autre chose", "outil x (y) z": "outil x (y) z"} {
		if got := renameMCPSummary(in); got != want {
			t.Errorf("renameMCPSummary(%q) = %q, expected %q", in, got, want)
		}
	}
}
