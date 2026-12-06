package push

// Sending: bounded in-memory queue, two workers, an HTTP client that only reaches the internal
// host of ntfy, and the handling of responses (§ 3.5 of the study).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	queueSize   = 1000
	workers     = 2
	maxFailures = 20
	retryDelay  = 30 * time.Second
	maxPause    = 5 * time.Minute
)

// job is an encrypted message ready to go.
type job struct {
	userID   string
	endpoint string // public address (table row)
	target   string // path and query
	body     []byte
	ttl      time.Duration
	urgency  string
	category Category
	retried  bool
}

// queue is a bounded queue; when full, it drops the oldest message.
type queue struct {
	mu      sync.Mutex
	items   []job
	max     int
	wake    chan struct{}
	dropped atomic.Int64
}

func newQueue(max int) *queue { return &queue{max: max, wake: make(chan struct{}, 1)} }

func (q *queue) push(j job) {
	q.mu.Lock()
	if len(q.items) >= q.max {
		q.items = q.items[1:]
		q.dropped.Add(1)
	}
	q.items = append(q.items, j)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *queue) pop() (job, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return job{}, false
	}
	j := q.items[0]
	q.items = q.items[1:]
	return j, true
}

func (q *queue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// newClient returns a client that follows no redirect, uses no proxy and only dials the
// address of the configured internal host (the host given by the client is never contacted,
// § 3.6).
func newClient(internal *url.URL) *http.Client {
	host := internal.Hostname()
	port := internal.Port()
	if port == "" {
		port = "80"
		if internal.Scheme == "https" {
			port = "443"
		}
	}
	allowed := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != allowed {
				return nil, errors.New("push: host rejected " + addr)
			}
			return dialer.DialContext(ctx, network, addr)
		},
		MaxResponseHeaderBytes: 8 << 10,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxIdleConns:           4,
		IdleConnTimeout:        90 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Start launches the workers until ctx ends.
func (s *Service) Start(ctx context.Context) {
	for range workers {
		go s.work(ctx)
	}
}

func (s *Service) work(ctx context.Context) {
	for {
		if wait := s.pauseLeft(); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		s.inflight.Add(1)
		j, ok := s.queue.pop()
		if !ok {
			s.inflight.Add(-1)
			select {
			case <-ctx.Done():
				return
			case <-s.queue.wake:
			case <-time.After(time.Minute):
			}
			continue
		}
		s.deliver(ctx, j)
		s.inflight.Add(-1)
	}
}

func (s *Service) pauseLeft() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Until(s.paused)
}

// deliver sends a message and handles the response.
func (s *Service) deliver(ctx context.Context, j job) {
	auth, err := s.vapid.Authorization(s.public.Scheme+"://"+s.public.Host, s.now())
	if err != nil {
		s.log.Error("push: VAPID token", "error", err.Error())
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.internal.Scheme+"://"+s.internal.Host+j.target, bytes.NewReader(j.body))
	if err != nil {
		s.fail(ctx, j, "request: "+withoutURL(err).Error())
		return
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(j.ttl.Seconds())))
	req.Header.Set("Urgency", j.urgency)
	req.Header.Set("Authorization", auth)
	resp, err := s.client.Do(req)
	if err != nil {
		s.retryLater(ctx, j, "network: "+withoutURL(err).Error())
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted:
		s.stats.add(j.category, resultOK)
		s.dbExec(ctx, "UPDATE push_endpoints SET last_ok_at=$1, failures=0, last_error='' WHERE user_id=$2 AND endpoint=$3;",
			s.now().Unix(), j.userID, j.endpoint)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		s.stats.add(j.category, resultGone)
		s.log.Info("push: subscription gone, registration erased", "player", j.userID, "endpoint", ShortHash(j.endpoint), "code", resp.StatusCode)
		s.dbExec(ctx, "DELETE FROM push_endpoints WHERE user_id=$1 AND endpoint=$2;", j.userID, j.endpoint)
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := retryDelay
		if sec, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && sec > 0 {
			wait = min(time.Duration(sec)*time.Second, maxPause)
		}
		s.mu.Lock()
		s.paused = time.Now().Add(wait)
		s.mu.Unlock()
		s.log.Warn("push: ntfy is rate-limiting sends (429)", "pause", wait.String())
		if !j.retried {
			j.retried = true
			s.queue.push(j)
			return
		}
		s.fail(ctx, j, "429")
	case resp.StatusCode >= 500:
		s.retryLater(ctx, j, "ntfy: "+resp.Status)
	default:
		// 400, 403, 413…: a fault on our side or in the ntfy configuration.
		s.log.Error("push: send rejected by ntfy", "player", j.userID, "endpoint", ShortHash(j.endpoint), "code", resp.StatusCode)
		s.fail(ctx, j, resp.Status)
	}
}

// withoutURL drops the URL that net/http puts in its errors: the up… topic in it grants
// writing to the phone and must stay out of the log and of last_error.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// retryLater makes a single new attempt after 30 s, then gives up.
func (s *Service) retryLater(ctx context.Context, j job, why string) {
	if j.retried {
		s.fail(ctx, j, why)
		return
	}
	j.retried = true
	time.AfterFunc(retryDelay, func() {
		if ctx.Err() == nil {
			s.queue.push(j)
		}
	})
}

// fail counts the failure; beyond 20 failures in a row, the registration is erased.
func (s *Service) fail(ctx context.Context, j job, why string) {
	s.stats.add(j.category, resultFailed)
	s.log.Warn("push: send failed", "player", j.userID, "endpoint", ShortHash(j.endpoint), "reason", why)
	if len(why) > 200 {
		why = why[:200]
	}
	s.dbExec(ctx, "UPDATE push_endpoints SET failures=failures+1, last_error=$1 WHERE user_id=$2 AND endpoint=$3;",
		why, j.userID, j.endpoint)
	s.dbExec(ctx, "DELETE FROM push_endpoints WHERE user_id=$1 AND endpoint=$2 AND failures>$3;", j.userID, j.endpoint, maxFailures)
}

func (s *Service) dbExec(ctx context.Context, q string, args ...any) {
	if _, err := s.db.Exec(ctx, q, args...); err != nil {
		s.log.Warn("push: database", "error", err.Error())
	}
}

// Drain waits until the queue is empty and the sends in progress are finished, until ctx ends
// (server shutdown after a restart announcement).
func (s *Service) Drain(ctx context.Context) {
	for s.queue.len() > 0 || s.inflight.Load() > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// QueueLen returns the pending messages.
func (s *Service) QueueLen() int { return s.queue.len() }

// Dropped returns the messages dropped by a full queue.
func (s *Service) Dropped() int64 { return s.queue.dropped.Load() }

// Health reports whether ntfy is reachable through the internal origin (GET /v1/health).
func (s *Service) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.internal.Scheme+"://"+s.internal.Host+"/v1/health", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"healthy":true`)) {
		return errors.New("ntfy: " + resp.Status)
	}
	return nil
}
