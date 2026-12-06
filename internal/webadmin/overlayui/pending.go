package overlayui

// The single-use tokens of two-step operations (plan § 3.5): an import read and validated
// waits for its application, a revert to a version waits for its confirmation. The token
// designates the prepared operation (kept in memory, 30 minutes, bound to the account); it
// is consumed on application: a double submission replays nothing. Once the server
// restarts, the tokens are lost: the operation is prepared again.

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

const (
	pendingTTL        = 30 * time.Minute
	pendingPerAccount = 8
)

// Kinds of prepared operations.
const (
	pendingImport   = "import"
	pendingRollback = "reverted"
)

// pendingOp is a prepared operation.
type pendingOp struct {
	token   string
	kind    string
	account int64
	created time.Time

	// Import: the file read, its changes (hashes of the preview), the preview.
	name     string
	imp      *overlay.Import
	changes  []overlay.Change
	report   *overlay.Report
	sections map[string]i18n.Msg // summaries of the "records" sections (CheckRecords)
	// Revert: the version and the hash of the file when the preview was shown.
	version int64
	base    string
}

type pendingStore struct {
	mu  sync.Mutex
	now func() time.Time
	ops map[string]*pendingOp
}

func newPendingStore(now func() time.Time) *pendingStore {
	return &pendingStore{now: now, ops: map[string]*pendingOp{}}
}

func newToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// put keeps op and returns its token; at most pendingPerAccount per account and per kind (the
// oldest go): reverts prepared while browsing versions do not evict a checked import waiting
// for its application (batch 128, review 5-12).
func (s *pendingStore) put(op *pendingOp) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	op.token = newToken()
	op.created = s.now()
	var mine []*pendingOp
	for _, o := range s.ops {
		if o.account == op.account && o.kind == op.kind {
			mine = append(mine, o)
		}
	}
	for len(mine) >= pendingPerAccount {
		oldest := 0
		for i, o := range mine {
			if o.created.Before(mine[oldest].created) {
				oldest = i
			}
		}
		delete(s.ops, mine[oldest].token)
		mine = append(mine[:oldest], mine[oldest+1:]...)
	}
	s.ops[op.token] = op
	return op.token
}

// get returns the operation of the token, for this account and of this kind (without
// consuming it).
func (s *pendingStore) get(token string, account int64, kind string) *pendingOp {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	op := s.ops[token]
	if op == nil || op.account != account || op.kind != kind {
		return nil
	}
	return op
}

// take consumes the token (only once).
func (s *pendingStore) take(token string, account int64, kind string) *pendingOp {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked()
	op := s.ops[token]
	if op == nil || op.account != account || op.kind != kind {
		return nil
	}
	delete(s.ops, token)
	return op
}

func (s *pendingStore) purgeLocked() {
	now := s.now()
	for k, o := range s.ops {
		if now.Sub(o.created) > pendingTTL {
			delete(s.ops, k)
		}
	}
}
