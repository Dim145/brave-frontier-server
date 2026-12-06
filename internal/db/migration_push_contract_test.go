package db

import (
	"context"
	"testing"
)

// checkPushContractMigration checks 06122026_PushContract: a row written before the column
// (dropped here, then added back by the migration) reads as contract 1; the migration replayed
// on a base that already has the column changes nothing; a new row takes the contract it is given.
func checkPushContractMigration(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	// The base as 28112026_Push left it: no contract column.
	mustExec(t, d, "ALTER TABLE push_endpoints DROP COLUMN contract;")
	mustExec(t, d, "INSERT INTO push_endpoints(user_id, endpoint, p256dh, auth, categories, token_hash, created_at, updated_at)"+
		" VALUES('u1', 'https://ntfy.example.org/upOld00001', 'p', 'a', 31, 'h1', 10, 10);")
	for pass := 1; pass <= 2; pass++ {
		mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '06122026_PushContract';")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		row := mustExec(t, d, "SELECT contract, categories, updated_at FROM push_endpoints WHERE user_id = 'u1';").Front()
		if row.Int64("contract") != 1 || row.Int64("categories") != 31 || row.Int64("updated_at") != 10 {
			t.Errorf("pass %d: old row contract %d, categories %d, updated_at %d", pass,
				row.Int64("contract"), row.Int64("categories"), row.Int64("updated_at"))
		}
	}
	mustExec(t, d, "INSERT INTO push_endpoints(user_id, endpoint, p256dh, auth, categories, contract, token_hash, created_at, updated_at)"+
		" VALUES('u2', 'https://ntfy.example.org/upNew00001', 'p', 'a', 31, 2, 'h2', 20, 20);")
	if got := mustExec(t, d, "SELECT contract FROM push_endpoints WHERE user_id = 'u2';").Front().Int64("contract"); got != 2 {
		t.Errorf("new row: contract %d, expected 2", got)
	}
}

func TestMigratePushContract(t *testing.T) {
	checkPushContractMigration(t, migratedTest(t))
}

func TestPostgresMigratePushContract(t *testing.T) {
	checkPushContractMigration(t, migratedPgTest(t))
}
