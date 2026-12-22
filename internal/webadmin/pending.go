package webadmin

// "Going live": the changes that wait for a restart of the server, in the top bar of every page.
// Config.Pending reads them (cmd/bfserver); a page never waits for a slow storage: the last
// known state is shown and the reading goes on for the next page. A write drops it, so that the
// change just saved shows at once.

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"bfserver/internal/i18n"
)

// PendingFile is an overlay file read at startup and changed since.
type PendingFile struct {
	Path  string
	Label i18n.Msg // what the file is
}

// Pending is what Config.Pending returns.
type Pending struct {
	Files []PendingFile
	// CanRestart: the admin may restart the server (BF_WEB_RESTART), for an account that has
	// the permission.
	CanRestart bool
}

// BadgeSource returns, for an account, the number of things that wait for an action, by path of
// menu entry ("/gates": 2). It is called for every page: it must answer from memory.
type BadgeSource func(ctx context.Context, c *Ctx) map[string]int

const (
	pendingFresh = 10 * time.Second       // a state younger than this is not read again
	pendingWait  = 250 * time.Millisecond // the longest a page waits for a reading
)

// lastRead keeps the last state read: the pending changes here, the "To do" queue (todo.go).
type lastRead[T any] struct {
	read func(context.Context) T
	what string // for the log
	log  *slog.Logger

	mu      sync.Mutex
	last    T
	known   bool          // last was read at least once
	at      time.Time     // zero: to read again
	version int           // bumped by drop: a reading started before it is not kept as fresh
	running chan struct{} // closed at the end of the reading in progress; nil: none
}

// get returns the state, read again when it is old.
func (p *lastRead[T]) get(ctx context.Context) T {
	last, _ := p.wait(ctx, pendingWait)
	return last
}

// wait is get for a page that waits for the reading up to atMost; false: never read yet.
func (p *lastRead[T]) wait(ctx context.Context, atMost time.Duration) (last T, known bool) {
	if p == nil || p.read == nil {
		return last, false
	}
	p.mu.Lock()
	if !p.at.IsZero() && time.Since(p.at) < pendingFresh {
		defer p.mu.Unlock()
		return p.last, true
	}
	if p.running == nil {
		done, version := make(chan struct{}), p.version
		p.running = done
		go func() {
			var got T
			ok := false
			defer func() {
				if rec := recover(); rec != nil { // the last state stays
					p.log.Error("admin web: state not read", "what", p.what, "panic", rec)
				}
				p.mu.Lock()
				if ok {
					p.last, p.known = got, true
					if version == p.version {
						p.at = time.Now()
					}
				}
				p.running = nil
				p.mu.Unlock()
				close(done)
			}()
			got = p.read(context.WithoutCancel(ctx))
			ok = true
		}()
	}
	done := p.running
	p.mu.Unlock()
	t := time.NewTimer(atMost)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last, p.known
}

// drop makes the next page read the state again.
func (p *lastRead[T]) drop() {
	p.mu.Lock()
	p.at = time.Time{}
	p.version++
	p.mu.Unlock()
}

// badges returns the badges of the menu: the modules' (Config.Badges) and the pending restart.
func (s *Server) badges(r *http.Request, c *Ctx, pending int) map[string]int {
	out := map[string]int{}
	if s.cfg.Badges != nil {
		for path, n := range s.cfg.Badges(r.Context(), c) {
			out[path] += n
		}
	}
	if pending > 0 {
		out["/restart"] = pending
	}
	return out
}
