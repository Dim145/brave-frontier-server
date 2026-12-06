package summon

import (
	"testing"
	"time"
)

// TestPendingStoreBounded checks that pending imports are bounded per account (review of batch
// W14): repeated submissions do not grow memory, and the oldest go.
func TestPendingStoreBounded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := newPendingStore(func() time.Time { return now })
	var first, last string
	for i := 0; i < 100; i++ {
		now = now.Add(time.Second)
		tok := p.put(7, pendingImport{gates: []string{"g"}})
		if i == 0 {
			first = tok
		}
		last = tok
	}
	p.put(8, pendingImport{})
	if len(p.m) != pendingPerAccount+1 {
		t.Fatalf("%d imports kept, want %d for account 7 and 1 for account 8", len(p.m), pendingPerAccount)
	}
	if _, ok := p.take(first, 7); ok {
		t.Fatal("the oldest import stayed")
	}
	if _, ok := p.take(last, 7); !ok {
		t.Fatal("the last import disappeared")
	}
}
