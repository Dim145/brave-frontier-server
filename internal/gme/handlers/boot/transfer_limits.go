package boot

// Per-client-address limits on TransferCodeCheck and Transfer (review 127, 2-01 and 2-04; Go
// extension, docs/accounts.md § 3).
//
// The failure budget of the C++ is counted per requester (requesterOf): the gumi user of the
// session, otherwise the device id that the client sends. A client that changes its device id
// on every request (or that opens a new guest session) therefore had a new budget on every
// request; and its "queue full" rejections cost it nothing. It kept the PBKDF2 queue
// (account.OffLoop), shared by all accounts, full.
//
// On top of the per-requester budget, kept as is, each address (account.ClientAddr, set by
// the server) has:
//   - at most one Check or Transfer validated at a time: a single derivation in flight;
//   - kMaxFailuresPerAddress failures per window of kAttemptWindowSeconds, "queue full"
//     rejections included; beyond that, the "Too many attempts" rejection comes without a
//     database query or a derivation.
//
// The table is in memory, bounded (kMaxTrackedAddresses): nothing is written to the database
// during a burst. Without an address in the context (outside HTTP, tests), nothing changes.

import "sync"

const (
	kMaxFailuresPerAddress int64 = 30
	kMaxTrackedAddresses   int   = 4096
)

// addrEntry is a tracked address.
type addrEntry struct {
	failures []int64 // times (Unix seconds) of the recent failures, kMaxFailuresPerAddress at most
	inFlight int     // Check or Transfer being validated
	lastSeen int64
}

// addrLimiter holds the tracked addresses.
type addrLimiter struct {
	mu      sync.Mutex
	entries map[string]*addrEntry
}

var transferAddrs = &addrLimiter{entries: map[string]*addrEntry{}}

// addrVerdict is what begin decides.
type addrVerdict int

const (
	addrOK        addrVerdict = iota // validated: call end afterwards
	addrExhausted                    // too many failures in the window: rejection without validating anything
	addrBusy                         // a validation for this address is already in progress: counted as a failure
)

// recentLocked returns the failures of e still in the window (lock held).
func (e *addrEntry) recentLocked(now int64) int64 {
	kept := e.failures[:0]
	for _, at := range e.failures {
		if at > now-kAttemptWindowSeconds {
			kept = append(kept, at)
		}
	}
	e.failures = kept
	return int64(len(kept))
}

func (e *addrEntry) failLocked(now int64) {
	e.failures = append(e.failures, now)
	if int64(len(e.failures)) > kMaxFailuresPerAddress {
		e.failures = e.failures[int64(len(e.failures))-kMaxFailuresPerAddress:]
	}
}

// begin reports whether the validation of a Check or a Transfer from address addr can start.
func (l *addrLimiter) begin(addr string, now int64) addrVerdict {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[addr]
	if e == nil {
		if len(l.entries) >= kMaxTrackedAddresses && !l.evictLocked(now) {
			return addrBusy // table full of validations in progress: nothing more in parallel
		}
		e = &addrEntry{}
		l.entries[addr] = e
	}
	e.lastSeen = now
	switch {
	case e.recentLocked(now) >= kMaxFailuresPerAddress:
		return addrExhausted
	case e.inFlight > 0:
		e.failLocked(now)
		return addrBusy
	}
	e.inFlight++
	return addrOK
}

// end: the validation started by begin is over; failed: it did not succeed (the rejection
// counts in the address's budget).
func (l *addrLimiter) end(addr string, failed bool, now int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[addr]
	if e == nil {
		return
	}
	if e.inFlight > 0 {
		e.inFlight--
	}
	if failed {
		e.failLocked(now)
	}
}

// evictLocked frees a place: the addresses with neither a recent failure nor a validation in
// progress, otherwise the oldest without a validation in progress. False if all are
// validating right now.
func (l *addrLimiter) evictLocked(now int64) bool {
	for addr, e := range l.entries {
		if e.inFlight == 0 && e.recentLocked(now) == 0 {
			delete(l.entries, addr)
		}
	}
	if len(l.entries) < kMaxTrackedAddresses {
		return true
	}
	oldest, oldestAt := "", int64(0)
	for addr, e := range l.entries {
		if e.inFlight == 0 && (oldest == "" || e.lastSeen < oldestAt) {
			oldest, oldestAt = addr, e.lastSeen
		}
	}
	if oldest == "" {
		return false
	}
	delete(l.entries, oldest)
	return true
}
