package all

// Intended deviation (E1): no handler logs the session token (nor the transfer code or
// password) in clear. Each id of the table is played once by the dispatcher, with a body that
// carries the three secrets, and the whole log (handlers, core and default log) is reread.

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/crypto"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// syncBuffer is a buffer shared by the logs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestNoSessionSecretInHandlerLogs(t *testing.T) {
	ctx := context.Background()
	var out syncBuffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	prevH, prevG, prevD := handlers.Logger(), gme.Logger(), slog.Default()
	handlers.SetLogger(log)
	gme.SetLogger(log)
	slog.SetDefault(log)
	t.Cleanup(func() {
		handlers.SetLogger(prevH)
		gme.SetLogger(prevG)
		slog.SetDefault(prevD)
	})

	c := cache.New()
	prevC := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prevC) })

	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	c.FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	prevDbH, prevDbG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevDbH); gme.SetDb(prevDbG) })

	const (
		token    = "E1-TOKEN-SECRET-0123456789"
		code     = "E1-CODE-SECRET-4242"
		password = "E1-PWD-SECRET-4242"
	)
	body := `{"IKqx1Cn9":[{"h7eY3sAK":"unknown","iN7buP2h":"g-unknown","iN7buP1i":"` + token +
		`","LZ2PfNm4":"` + code + `","4WSu1irc":"` + password + `"}]}`

	entries := handlers.Entries()
	for _, e := range entries {
		req := &packets.GmeAction{
			Header: packets.GmeHeader{ID: e.ID, ClientID: "2165147"},
			Body:   &packets.GmeBody{Body: crypto.EncryptECB(e.Key, []byte(body))},
		}
		handlers.Handle(ctx, handlers.NewSession("e1"), req)
	}

	logs := out.String()
	for _, secret := range []string{token, code, password} {
		if i := strings.Index(logs, secret); i >= 0 {
			start := strings.LastIndexByte(logs[:i], '\n') + 1
			end := strings.IndexByte(logs[i:], '\n')
			if end < 0 {
				end = len(logs) - i
			}
			t.Errorf("secret %q in clear text in the log:\n%s", secret, logs[start:i+end])
		}
	}
	// Safeguard: the test did make bodies get logged (masked).
	if n := strings.Count(logs, "<redacted>"); n < 40 {
		t.Errorf("%d masked bodies logged for %d requests: does the test no longer exercise the handlers?", n, len(entries))
	}
}
