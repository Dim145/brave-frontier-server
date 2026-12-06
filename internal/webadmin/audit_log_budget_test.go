package webadmin

// Admin performance budgets (batch W14, docs/web.md): the log stays one page, whatever
// the number of rows in the database.

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"bfserver/internal/audit"
)

func TestAuditLogBudget(t *testing.T) {
	e := newEnv(t, nil)
	for i := 0; i < 1200; i++ {
		if _, err := audit.Write(ctx, e.auth.DB(), audit.Entry{ActorKind: audit.ActorAdmin, ActorID: "1", ActorName: "admin", Action: "players.currencies.update",
			TargetKind: "player", TargetID: fmt.Sprintf("P%04d", i), Summary: fmt.Sprintf("gems +%d for test player number %d", i, i),
			Before: map[string]any{"gems": i}, After: map[string]any{"gems": 2 * i}}); err != nil {
			t.Fatal(err)
		}
	}
	b := e.ownerBrowser()
	for _, path := range []string{"/audit-log", "/audit-log?page=2", "/audit-log?action=players.currencies.update", "/"} {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		req.Header.Set("Accept-Encoding", "gzip") // set by hand: the client does not decompress
		start := time.Now()
		res, err := b.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		took := time.Since(start)
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: %d, encoding %q", path, res.StatusCode, res.Header.Get("Content-Encoding"))
		}
		t.Logf("%s: %d compressed bytes, %s (1,200 log lines)", path, len(data), took.Round(time.Millisecond))
		if len(data) > 60<<10 {
			t.Errorf("%s: %d compressed bytes (60 KiB guard)", path, len(data))
		}
		if took > 2*time.Second {
			t.Errorf("%s: %s (2 s guard)", path, took)
		}
	}
}
