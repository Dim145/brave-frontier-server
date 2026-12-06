package server

// drogon's sessions (enable_session, session_timeout of config.json): one session
// per JSESSIONID cookie value, forgotten after session_timeout seconds without a request.

import (
	"net/http"
	"sync"
	"time"

	"bfserver/internal/gme/handlers"
)

// kMaxSessions, kMaxSessionIDLen: the size of the session table and the length
// of a kept id. Intended deviation (E12).
const (
	kMaxSessions     = 100_000
	kMaxSessionIDLen = 64
)

type sessionEntry struct {
	session *handlers.Session
	seen    time.Time
}

// sessionManager is drogon's SessionManager.
type sessionManager struct {
	mu        sync.Mutex
	timeout   time.Duration // 0: never forgotten
	sessions  map[string]*sessionEntry
	lastSweep time.Time
}

func newSessionManager(timeout time.Duration) *sessionManager {
	return &sessionManager{timeout: timeout, sessions: map[string]*sessionEntry{}}
}

// get is SessionManager::getSession. An unknown (or expired) id gives a new session
// under the same id, without a new cookie.
func (m *sessionManager) get(id string, now time.Time) *handlers.Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timeout > 0 && now.Sub(m.lastSweep) >= time.Minute {
		m.sweep(now)
	}
	if e, ok := m.sessions[id]; ok && (m.timeout == 0 || now.Sub(e.seen) < m.timeout) {
		e.seen = now
		return e.session
	}
	s := handlers.NewSession(id)
	// Intended deviation (E12): the table is bounded. When full (after a sweep), the new
	// session serves the request without being kept: sessions carry nothing that the
	// dispatcher reads from one request to the next. drogon kept one session per request
	// without a cookie for session_timeout: a burst of requests filled the memory.
	// Review 127 (1-04): when full, at most one sweep per second; it scanned the
	// 100,000 sessions on every request, under the lock of all of them (2 ms instead of 0.2 µs).
	if len(m.sessions) >= kMaxSessions {
		if m.timeout > 0 && now.Sub(m.lastSweep) >= time.Second {
			m.sweep(now)
		}
		if len(m.sessions) >= kMaxSessions {
			return s
		}
	}
	m.sessions[id] = &sessionEntry{session: s, seen: now}
	return s
}

// count returns the live sessions (seen less than session_timeout ago), for the
// bf_sessions_active gauge of internal/metrics. Go extension.
func (m *sessionManager) count(now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.sessions {
		if m.timeout == 0 || now.Sub(e.seen) < m.timeout {
			n++
		}
	}
	return n
}

// sweep forgets expired sessions.
func (m *sessionManager) sweep(now time.Time) {
	for k, e := range m.sessions {
		if now.Sub(e.seen) >= m.timeout {
			delete(m.sessions, k)
		}
	}
	m.lastSweep = now
}

// findSession is HttpAppFrameworkImpl::findSessionForRequest. Without a JSESSIONID cookie
// (or an empty one), a new id is drawn and the response will carry Set-Cookie.
func (m *sessionManager) findSession(r *http.Request) (s *handlers.Session, setCookie bool) {
	id := ""
	if c, err := r.Cookie("JSESSIONID"); err == nil {
		id = c.Value
	}
	// Intended deviation (E12): an oversized id (drogon draws 36-character ones) counts as
	// no cookie, instead of being kept as a table key.
	if len(id) > kMaxSessionIDLen {
		id = ""
	}
	if id == "" {
		id, setCookie = newSessionID(), true
	}
	return m.get(id, time.Now()), setCookie
}
