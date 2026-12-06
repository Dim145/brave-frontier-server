package main

// drogon's connection idle timeout (idle_connection_timeout, 60 s): a connection that
// stops making progress is cut, including in the middle of reading a request body or in
// the middle of writing a response.
//
// Porting bug fixed (P2): http.Server only had ReadHeaderTimeout (10 s) and
// IdleTimeout (60 s, wait between two requests). Once the headers were read, nothing
// bounded the reading of the body (Content-Length announced then silence: io.ReadAll
// blocked forever, one goroutine and up to 1 MiB per connection) nor the writing of the
// response (a client that no longer reads).
//
//   - Read: ReadTimeout of 60 s for the headers and the body. Game bodies are
//     a few KiB (1 MiB at most): a slow client sends them well before.
//   - Write: a timeout PER CHUNK of 64 KiB (idleConn), not a total timeout: a
//     large response (Initialize ~7.6 MB, MST tables up to ~25 MB) gets through to a
//     slow phone as long as it advances by at least 64 KiB per minute, like with drogon;
//     a client that no longer reads is cut after 60 s.
//
// Intended deviation E45 (persistent connection, a private study):
// the wait for a next request on a kept-alive connection (IdleTimeout) is set separately,
// BF_HTTP_IDLE_TIMEOUT, 300 s by default instead of drogon's 60 s. The up-to-date client
// keeps its API connections up to this timeout (minus 10 s), which getServerTimeZone.php
// announces to it (X-BF-Keep-Alive): a fight of more than a minute no longer reopens TCP
// and TLS.

import (
	"io"
	"net"
	"net/http"
	"time"
)

const (
	// kIdleTimeout is drogon's idle_connection_timeout.
	kIdleTimeout = 60 * time.Second
	// kIdleChunk is the minimum progress of a write within the timeout.
	kIdleChunk = 64 << 10
)

// kMaxHeaderBytes is the size of a request's headers (request line included). The
// client's requests use a few hundred bytes. Review 127 (6-01, 1-01): the net/http limit
// (1 MiB) let an anonymous GET of one megabyte reach the log and the file lookups; beyond
// it, 431.
const kMaxHeaderBytes = 64 << 10

// newHTTPServer returns the HTTP server and its timeouts (headers 10 s, reading a request
// idle, waiting for the next request on a kept-alive connection between).
func newHTTPServer(addr string, handler http.Handler, idle, between time.Duration) *http.Server {
	return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: idle, IdleTimeout: between, MaxHeaderBytes: kMaxHeaderBytes}
}

// idleListener gives each accepted connection the per-chunk write timeout.
type idleListener struct {
	net.Listener
	idle time.Duration
}

func (l idleListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &idleConn{Conn: c, idle: l.idle}, nil
}

// idleConn is a connection whose every write must advance by at least kIdleChunk bytes
// within the timeout.
type idleConn struct {
	net.Conn
	idle time.Duration
}

// Write writes p in chunks, the deadline pushed back before each one.
func (c *idleConn) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), kIdleChunk)]
		if err := c.Conn.SetWriteDeadline(time.Now().Add(c.idle)); err != nil {
			return written, err
		}
		n, err := c.Conn.Write(chunk)
		written += n
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}

// ReadFrom keeps the kernel's direct send (sendfile) of http.ServeContent, in chunks
// of kIdleChunk bytes, the deadline pushed back before each one.
func (c *idleConn) ReadFrom(r io.Reader) (int64, error) {
	rf, ok := c.Conn.(io.ReaderFrom)
	if !ok {
		return io.Copy(struct{ io.Writer }{c}, r)
	}
	var total int64
	for {
		if err := c.Conn.SetWriteDeadline(time.Now().Add(c.idle)); err != nil {
			return total, err
		}
		n, err := rf.ReadFrom(io.LimitReader(r, kIdleChunk))
		total += n
		if err != nil || n < kIdleChunk {
			return total, err
		}
	}
}

// CloseWrite is the half-close that net/http does before closing (closeWriteAndWait).
func (c *idleConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
