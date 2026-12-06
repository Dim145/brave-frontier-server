package db

import (
	"context"
	"testing"
)

// The keys of the test of 06122026_McpScopesEnglish: their stored scopes, and what the
// migration leaves.
var mcpScopeCases = []struct{ before, after string }{
	{"serveur.lire joueurs.lire jeu.ecrire", "server.read players.read game.write"},              // old ids
	{"server.read overlay.rollback", "server.read overlay.rollback"},                             // new ids
	{"surcouche.lire overlay.write atelier.ecrire", "overlay.read overlay.write workshop.write"}, // a mix
	{"jeu.lire game.read themes.ecrire", "game.read themes.write"},                               // an id twice once renamed
	{"serveur.redemarrer unknown.scope", "server.restart unknown.scope"},                         // an unknown id stays
	{"site.lire site.ecrire joueurs.ecrire joueurs.supprimer surcouche.ecrire surcouche.revenir atelier.lire themes.lire",
		"site.read site.write players.write players.delete overlay.write overlay.rollback workshop.read themes.read"},
}

// checkMCPScopesMigration inserts keys with old, new and mixed scopes, replays the migration
// twice, and checks that the keys come out with the new ids, the same after each pass.
func checkMCPScopesMigration(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	for i, c := range mcpScopeCases {
		mustExec(t, d, "INSERT INTO admin_mcp_keys(id, name, secret_hash, hint, scopes, created_by, created_at, updated_at, expires_at)"+
			" VALUES($1, $2, $3, 'bfmcp_x…', $4, 1, 10, 20, 30);", i+1, "k"+string(rune('a'+i)), "h"+string(rune('a'+i)), c.before)
	}
	for pass := 1; pass <= 2; pass++ {
		mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '06122026_McpScopesEnglish';")
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		for i, c := range mcpScopeCases {
			row := mustExec(t, d, "SELECT scopes, updated_at FROM admin_mcp_keys WHERE id = $1;", i+1).Front()
			if got := row.String("scopes"); got != c.after {
				t.Errorf("pass %d, key %d: scopes %q, expected %q", pass, i+1, got, c.after)
			}
			if row.Int64("updated_at") != 20 {
				t.Errorf("pass %d, key %d: updated_at changed", pass, i+1)
			}
		}
	}
}

func TestMigrateMCPScopesEnglish(t *testing.T) {
	checkMCPScopesMigration(t, migratedTest(t))
}

func TestPostgresMigrateMCPScopesEnglish(t *testing.T) {
	checkMCPScopesMigration(t, migratedPgTest(t))
}
