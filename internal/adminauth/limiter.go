package adminauth

// Per-address limiting of login attempts, in memory (bounded table): nothing is written to
// the database during an attack.

import (
	"sync"
	"time"
)

// Settings of the per-address limiting.
const (
	ipMaxFailures = 10               // failures within the window before blocking
	ipWindow      = 15 * time.Minute // observation window
	ipBlock       = 15 * time.Minute // blocking duration
	ipMaxEntries  = 4096             // tracked addresses at most
)

type ipEntry struct {
	failures     []time.Time // the latest failures, ipMaxFailures at most
	blockedUntil time.Time
	lastSeen     time.Time
	told         bool // the rejection for this block is already in the audit log
}

// ipLimiter holds the recent failures of each address.
type ipLimiter struct {
	mu      sync.Mutex
	entries map[string]*ipEntry
}

func newIPLimiter() *ipLimiter { return &ipLimiter{entries: map[string]*ipEntry{}} }

// blocked reports whether the address is blocked and returns the remaining time. first: this
// is the first rejection of this block, the only one the caller writes to the audit log (a
// blocked address that keeps trying writes nothing to the database: plan, appendix A).
func (l *ipLimiter) blocked(ip string, now time.Time) (wait time.Duration, blocked, first bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[ip]
	if e == nil || !now.Before(e.blockedUntil) {
		return 0, false, false
	}
	first = !e.told
	e.told = true
	return e.blockedUntil.Sub(now), true, first
}

// fail records a failure; returns true if the address has just been blocked.
func (l *ipLimiter) fail(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[ip]
	if e == nil {
		if len(l.entries) >= ipMaxEntries {
			l.evictLocked(now)
		}
		e = &ipEntry{}
		l.entries[ip] = e
	}
	e.lastSeen = now
	kept := e.failures[:0]
	for _, t := range e.failures {
		if now.Sub(t) < ipWindow {
			kept = append(kept, t)
		}
	}
	e.failures = append(kept, now)
	if len(e.failures) > ipMaxFailures {
		e.failures = e.failures[len(e.failures)-ipMaxFailures:]
	}
	if len(e.failures) >= ipMaxFailures && !now.Before(e.blockedUntil) {
		e.blockedUntil = now.Add(ipBlock)
		e.failures = e.failures[:0]
		e.told = false
		return true
	}
	return false
}

// succeed clears the failures of an address after a successful login.
func (l *ipLimiter) succeed(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[ip]; e != nil && e.blockedUntil.IsZero() {
		delete(l.entries, ip)
	} else if e != nil {
		e.failures = e.failures[:0]
	}
}

// evictLocked frees space: first the addresses with no recent activity or block, then, if
// the table is still full, the oldest non-blocked one (failing that, the oldest).
func (l *ipLimiter) evictLocked(now time.Time) {
	for ip, e := range l.entries {
		if now.Sub(e.lastSeen) > ipWindow && !now.Before(e.blockedUntil) {
			delete(l.entries, ip)
		}
	}
	if len(l.entries) < ipMaxEntries {
		return
	}
	var oldest string
	var oldestAt time.Time
	for ip, e := range l.entries {
		if now.Before(e.blockedUntil) {
			continue
		}
		if oldest == "" || e.lastSeen.Before(oldestAt) {
			oldest, oldestAt = ip, e.lastSeen
		}
	}
	if oldest == "" {
		for ip, e := range l.entries {
			if oldest == "" || e.lastSeen.Before(oldestAt) {
				oldest, oldestAt = ip, e.lastSeen
			}
		}
	}
	delete(l.entries, oldest)
}

// size is the number of tracked addresses (tests).
func (l *ipLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// Anonymous rejections written to the log (origin rejected on the login page): at most
// anonAuditMax per address and per window. Beyond that, the request is still rejected, but
// it no longer writes anything to the database.
const (
	anonAuditMax    = 5
	anonAuditWindow = 15 * time.Minute
)

// auditThrottle counts the anonymous rejections written, per address (bounded table).
type auditThrottle struct {
	mu      sync.Mutex
	entries map[string]*throttleEntry
}

type throttleEntry struct {
	start time.Time
	n     int
}

func newAuditThrottle() *auditThrottle { return &auditThrottle{entries: map[string]*throttleEntry{}} }

// allow reports whether this rejection can still be written for this address.
func (a *auditThrottle) allow(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entries[key]
	if e == nil || now.Sub(e.start) >= anonAuditWindow {
		if e == nil && len(a.entries) >= ipMaxEntries {
			for k, old := range a.entries {
				if now.Sub(old.start) >= anonAuditWindow {
					delete(a.entries, k)
				}
			}
			if len(a.entries) >= ipMaxEntries {
				return false // table full of recent addresses: nothing more is written
			}
		}
		e = &throttleEntry{start: now}
		a.entries[key] = e
	}
	if e.n >= anonAuditMax {
		return false
	}
	e.n++
	return true
}

// lockouts holds the latest failures on each account, per address ("ip:" and its
// web.RateKey key), per session ("session:" and its number) and for the two-factor code
// ("code"); bounded table, in memory (review 127, 2-03). An account lock, set in the
// database at the MaxFailures-th failure, only rejects those who failed on it less than
// LockDuration ago (Service.lockedFor).
type lockouts struct {
	mu      sync.Mutex
	entries map[lockoutKey]time.Time // the latest failure
}

type lockoutKey struct {
	account int64
	who     string
}

func newLockouts() *lockouts { return &lockouts{entries: map[lockoutKey]time.Time{}} }

// fail records a failure of who on the account.
func (l *lockouts) fail(account int64, who string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := lockoutKey{account, who}
	if _, ok := l.entries[k]; !ok && len(l.entries) >= ipMaxEntries {
		for old, at := range l.entries {
			if now.Sub(at) >= LockDuration {
				delete(l.entries, old)
			}
		}
		if len(l.entries) >= ipMaxEntries {
			var oldest lockoutKey
			var oldestAt time.Time
			first := true
			for old, at := range l.entries {
				if first || at.Before(oldestAt) {
					oldest, oldestAt, first = old, at, false
				}
			}
			delete(l.entries, oldest)
		}
	}
	l.entries[k] = now
}

// recent reports whether who failed on the account less than LockDuration ago.
func (l *lockouts) recent(account int64, who string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.entries[lockoutKey{account, who}]
	return ok && now.Sub(at) < LockDuration
}

// size is the number of tracked entries (tests).
func (l *lockouts) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

// attempts holds the recent failures per typed login, whether an account exists or not
// (bounded table, in memory). The growing delay depends on it: it is therefore the same for
// a known login and for an unknown one (no existence oracle through timing). The lock itself
// stays in the database (admin_accounts.failed_attempts, locked_until).
type attempts struct {
	mu      sync.Mutex
	entries map[string]*attemptEntry
}

type attemptEntry struct {
	n    int64
	last time.Time
}

func newAttempts() *attempts { return &attempts{entries: map[string]*attemptEntry{}} }

// count returns the failures kept for this login. Failures decay: once the last one is
// LockDuration old, the entry is dropped, so a few wrong passwords cannot keep the growing
// delay on an account forever.
func (a *attempts) count(key string, now time.Time) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e := a.entries[key]; e != nil {
		if now.Sub(e.last) >= LockDuration {
			delete(a.entries, key)
			return 0
		}
		return e.n
	}
	return 0
}

// fail adds one failure.
func (a *attempts) fail(key string, now time.Time) {
	if key == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entries[key]
	if e == nil {
		if len(a.entries) >= ipMaxEntries {
			var oldest string
			var at time.Time
			for k, old := range a.entries {
				if oldest == "" || old.last.Before(at) {
					oldest, at = k, old.last
				}
			}
			delete(a.entries, oldest)
		}
		e = &attemptEntry{}
		a.entries[key] = e
	} else if now.Sub(e.last) >= LockDuration {
		e.n = 0 // the earlier failures have decayed
	}
	e.n++
	e.last = now
}

// reset: a successful login clears the failures of the login.
func (a *attempts) reset(key string) {
	a.mu.Lock()
	delete(a.entries, key)
	a.mu.Unlock()
}
