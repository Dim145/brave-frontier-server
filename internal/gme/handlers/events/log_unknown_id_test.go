package events

// Rest of batch 128 C (review 127, 3-3): the Warn line of AchievementRewardReceive copied
// the first unknown id in full. A piece without a comma can be the whole request body,
// 1 MiB: it is cut like the list (shortList).

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"bfserver/internal/gme/handlers"
)

// lockedBuffer is the handlers' log, kept for the duration of the test.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Split(strings.TrimRight(b.buf.String(), "\n"), "\n")
}

func TestAchievementReceiveUnknownLogBounded(t *testing.T) {
	setup(t)
	logSink := &lockedBuffer{}
	prev := handlers.Logger()
	handlers.SetLogger(slog.New(slog.NewTextHandler(logSink, nil)))
	t.Cleanup(func() { handlers.SetLogger(prev) })

	huge := strings.Repeat("9", 1<<20)
	res, err := call(t, AchievementRewardReceive, `,"1Q2pGAXE":[{"KT71m8Ae":"1","3rhygS9K":"0","M7SXoc31":"`+huge+`,77"}]`)
	if err != nil || res.IsError() {
		t.Fatalf("claim: %+v %v", res, err)
	}
	found := false
	for _, line := range logSink.lines() {
		if !strings.Contains(line, "unknown achievement") {
			continue
		}
		found = true
		if len(line) > 1024 {
			t.Errorf("Warn line of %d bytes", len(line))
		}
		if !strings.Contains(line, "2 unknown achievement(s), first 999") || !strings.Contains(line, "(1048576 bytes)") {
			t.Errorf("Warn line: %.300s", line)
		}
	}
	if !found {
		t.Fatal("no Warn line for the unknown ids")
	}
}
