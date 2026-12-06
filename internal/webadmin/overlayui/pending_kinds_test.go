package overlayui

// Tokens of two-step operations (batch 128, review 5-12): each viewed version prepares a
// revert; eight viewed versions evicted a checked import that was waiting for its
// application.

import (
	"testing"
	"time"
)

func TestPendingRevertsDoNotEvictImport(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := newPendingStore(func() time.Time { return now })
	imp := s.put(&pendingOp{kind: pendingImport, account: 1})
	for i := range pendingPerAccount + 2 {
		now = now.Add(time.Second)
		s.put(&pendingOp{kind: pendingRollback, account: 1, version: int64(i)})
	}
	if s.get(imp, 1, pendingImport) == nil {
		t.Fatal("the rollbacks prepared while browsing versions evicted the checked import")
	}
	n := 0
	for _, o := range s.ops {
		if o.kind == pendingRollback {
			n++
		}
	}
	if n != pendingPerAccount {
		t.Fatalf("%d rollbacks kept (cap: %d)", n, pendingPerAccount)
	}
}
