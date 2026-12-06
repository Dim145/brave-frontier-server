package webpublic

import (
	"sync"
	"time"
)

// limiter is a token bucket per address (rate requests per second, burst burst), bounded
// table; nothing is written to the database.
type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
	swept   time.Time // last sweep of the idle buckets
}

type bucket struct {
	tokens float64
	last   time.Time
}

const maxBuckets = 8192

func newLimiter(rate, burst float64) *limiter {
	return &limiter{rate: rate, burst: burst, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[ip]
	if b == nil {
		if len(l.buckets) >= maxBuckets {
			// A bucket idle for 10 s is full again: forgetting it changes nothing.
			// The sweep of the whole table, under the lock, happens at most once per
			// second: a burst of new addresses does not restart it on every request.
			if now.Sub(l.swept) >= time.Second || now.Before(l.swept) {
				l.swept = now
				for k, v := range l.buckets {
					if now.Sub(v.last) > 10*time.Second {
						delete(l.buckets, k)
					}
				}
			}
			if len(l.buckets) >= maxBuckets {
				for k := range l.buckets {
					delete(l.buckets, k)
					break
				}
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[ip] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
