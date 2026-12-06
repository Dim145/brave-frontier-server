package players

// Performance budgets of the admin (batch W14, docs/web.md): the player list stays one page,
// whatever the number of players in the database.

import (
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestListBudget(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 1500; i++ {
		gumi, id := fmt.Sprintf("GB%04d", i), fmt.Sprintf("B%04d", i)
		if _, err := e.db.Exec(ctx, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, 'h');", gumi); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"+
			" VALUES ($1, $2, '', $3, $4, 100, 5000, 40);", id, gumi, fmt.Sprintf("Budget %04d", i), 1+i%200); err != nil {
			t.Fatal(err)
		}
	}
	b := e.owner()
	for _, path := range []string{"/players", "/players?page=2", "/players?q=Budget"} {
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
		t.Logf("%s: %d compressed bytes, %s (1,502 players)", path, len(data), took.Round(time.Millisecond))
		if len(data) > 60<<10 {
			t.Errorf("%s: %d compressed bytes (guard rail 60 KiB)", path, len(data))
		}
		if took > 2*time.Second {
			t.Errorf("%s: %s (guard rail 2 s)", path, took)
		}
	}
}
