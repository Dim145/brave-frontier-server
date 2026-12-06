package mcpadmin

// Rate limits of the MCP server: per address before authentication, per key after;
// blocking of an address that presents too many wrong keys. In memory, per process.

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"bfserver/internal/webadmin"
)

// Rate is Count requests per window Per.
type Rate struct {
	Count int
	Per   time.Duration
}

// Default limits: an AI at work makes a few calls per second at most.
var (
	DefaultPerKey = Rate{Count: 120, Per: time.Minute}
	DefaultPerIP  = Rate{Count: 240, Per: time.Minute}
)

// Authentication failures: 10 in 15 minutes block the address for 15 minutes; at most
// 5 rejections per address and per window go to the audit log.
const (
	failMax      = 10
	failWindow   = 15 * time.Minute
	failAuditMax = 5
	maxTracked   = 4096
)

// limiter is a fixed window per counting key, bounded in number of entries.
type limiter struct {
	rate Rate
	now  func() time.Time
	mu   sync.Mutex
	m    map[string]*window
}

type window struct {
	start time.Time
	n     int
}

func newLimiter(r Rate, now func() time.Time) *limiter {
	return &limiter{rate: r, now: now, m: map[string]*window{}}
}

// allow reports whether the request passes; otherwise, how long until retrying.
func (l *limiter) allow(id string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w := l.m[id]
	if w == nil || now.Sub(w.start) >= l.rate.Per {
		if w == nil && len(l.m) >= maxTracked {
			for k, old := range l.m {
				if now.Sub(old.start) >= l.rate.Per {
					delete(l.m, k)
				}
			}
			if len(l.m) >= maxTracked { // still full: the oldest window goes, never the newcomer (MCP-5)
				oldest, at := "", now
				for k, old := range l.m {
					if !old.start.After(at) {
						oldest, at = k, old.start
					}
				}
				delete(l.m, oldest)
			}
		}
		w = &window{start: now}
		l.m[id] = w
	}
	if w.n >= l.rate.Count {
		return false, w.start.Add(l.rate.Per).Sub(now)
	}
	w.n++
	return true, 0
}

// failures holds the wrong keys presented per address.
type failures struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]*failWin
}

type failWin struct {
	start   time.Time
	n       int
	audited int
}

func newFailures(now func() time.Time) *failures {
	return &failures{now: now, m: map[string]*failWin{}}
}

func (f *failures) get(ip string) *failWin {
	now := f.now()
	w := f.m[ip]
	if w == nil || now.Sub(w.start) >= failWindow {
		if len(f.m) >= maxTracked {
			for k, old := range f.m {
				if now.Sub(old.start) >= failWindow {
					delete(f.m, k)
				}
			}
			if len(f.m) >= maxTracked { // still full: the oldest window goes, the cap holds (MCP-5)
				oldest, at := "", now
				for k, old := range f.m {
					if !old.start.After(at) {
						oldest, at = k, old.start
					}
				}
				delete(f.m, oldest)
			}
		}
		w = &failWin{start: now}
		f.m[ip] = w
	}
	return w
}

func (f *failures) add(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.get(ip).n++
}

// blocked reports whether the address has used up its attempts; otherwise 0.
func (f *failures) blocked(ip string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.m[ip]
	if w == nil || w.n < failMax {
		return 0
	}
	if left := w.start.Add(failWindow).Sub(f.now()); left > 0 {
		return left
	}
	return 0
}

// auditable reports whether this rejection goes to the audit log (the first ones of the
// window).
func (f *failures) auditable(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.get(ip)
	w.audited++
	return w.audited <= failAuditMax
}

// tooMany is the 429 response, with Retry-After.
func tooMany(w http.ResponseWriter, wait time.Duration) {
	secs := int(wait.Seconds() + 0.999)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	http.Error(w, "too many requests: retry in "+strconv.Itoa(secs)+" s", http.StatusTooManyRequests)
}

// limitIP is the per-address limit, and the blocking after too many wrong keys.
func (h *Handler) limitIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := webadmin.ClientIP(r)
		if wait := h.fails.blocked(ip); wait > 0 {
			tooMany(w, wait)
			return
		}
		if ok, wait := h.ipLimit.allow(ip); !ok {
			tooMany(w, wait)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limitKey is the per-key limit, after authentication.
func (h *Handler) limitKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ki := infoOf(auth.TokenInfoFromContext(r.Context())); ki != nil {
			if ok, wait := h.keyLimit.allow("key-" + strconv.FormatInt(ki.key.ID, 10)); !ok {
				tooMany(w, wait)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
