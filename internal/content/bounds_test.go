package content

// Batch 128 (review 127, 1-03): the inventory of missing files is bounded in path length and
// in number of paths; the log notes each kept path only once, and the inventory being full
// once.

import (
	"bytes"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestMissesBounded(t *testing.T) {
	var logs lockedLog
	s := &Store{misses: map[string]int{}, log: slog.New(slog.NewTextHandler(&logs, nil))}
	s.miss("/content/" + strings.Repeat("a", kMaxMissPath) + ".png")
	if len(s.Misses()) != 0 || logs.String() != "" {
		t.Errorf("path too long kept (%d) or logged: %q", len(s.Misses()), logs.String())
	}
	for i := 0; i < kMaxMisses+100; i++ {
		s.miss("/content/x/" + strconv.Itoa(i) + ".png")
	}
	s.miss("/content/x/7.png") // already recorded: counted again
	m := s.Misses()
	if len(m) != kMaxMisses || m["/content/x/7.png"] != 2 {
		t.Errorf("%d paths kept (cap %d), /content/x/7.png counted %d times", len(m), kMaxMisses, m["/content/x/7.png"])
	}
	if n := strings.Count(logs.String(), "missing file"); n != kMaxMisses {
		t.Errorf("%d \"missing file\" lines, want %d", n, kMaxMisses)
	}
	if n := strings.Count(logs.String(), "missing-files inventory full"); n != 1 {
		t.Errorf("%d \"full\" warnings", n)
	}
}
