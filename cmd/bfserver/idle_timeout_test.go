package main

// P2 (porting bug): drogon's idle timeouts. A client that no longer reads
// the response, or that announces a body without sending it, is cut after the timeout; a
// slow client that still advances receives a response much longer than the timeout.

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// smallBuffers sets reduced send buffers, so that the write blocks quickly when the
// client does not read (on the loopback, the kernel buffers absorb MiBs).
type smallBuffers struct {
	net.Listener
	size int
}

func (l smallBuffers) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetWriteBuffer(l.size)
	}
	return c, err
}

func startIdleServer(t *testing.T, idle time.Duration, h http.Handler) string {
	t.Helper()
	return startIdleServerBuffer(t, idle, 16<<10, h)
}

// startIdleServerBuffer is startIdleServer with a send buffer of the given size.
func startIdleServerBuffer(t *testing.T, idle time.Duration, size int, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer("", h, idle, idle)
	go func() { _ = srv.Serve(idleListener{Listener: smallBuffers{ln, size}, idle: idle}) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

func dialSmall(t *testing.T, addr string) *net.TCPConn {
	t.Helper()
	return dialBuffer(t, addr, 16<<10)
}

// dialBuffer connects with a receive buffer of the given size.
func dialBuffer(t *testing.T, addr string, size int) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tcp := c.(*net.TCPConn)
	_ = tcp.SetReadBuffer(size)
	t.Cleanup(func() { _ = tcp.Close() })
	return tcp
}

type outcome struct {
	err     error
	elapsed time.Duration
}

// A client that no longer reads: the write fails after the timeout (before: never).
func TestIdleWriteStalledClient(t *testing.T) {
	const idle = 300 * time.Millisecond
	done := make(chan outcome, 1)
	addr := startIdleServer(t, idle, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, err := w.Write(bytes.Repeat([]byte("x"), 32<<20))
		done <- outcome{err, time.Since(start)}
	}))
	c := dialSmall(t, addr)
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-done:
		if o.err == nil {
			t.Fatal("32 MiB written to a client that does not read")
		}
		if o.elapsed < idle || o.elapsed > idle+3*time.Second {
			t.Fatalf("write cut after %v (timeout %v): %v", o.elapsed, idle, o.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("write never cut")
	}
}

// A body announced and never sent: the read fails after the timeout (before: never).
func TestIdleReadStalledBody(t *testing.T) {
	const idle = 300 * time.Millisecond
	done := make(chan outcome, 1)
	addr := startIdleServer(t, idle, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		_, err := io.ReadAll(r.Body)
		done <- outcome{err, time.Since(start)}
	}))
	c := dialSmall(t, addr)
	if _, err := io.WriteString(c, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: 1048576\r\n\r\nabc"); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-done:
		if o.err == nil || o.elapsed > idle+3*time.Second {
			t.Fatalf("body read: %v after %v", o.err, o.elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("body read never cut")
	}
}

// readSlowly reads the response 16 KiB at a time, with a pause between two reads, and
// returns the body (what was read before an error, with the error).
func readSlowly(c net.Conn, pause time.Duration) ([]byte, error) {
	r := bufio.NewReaderSize(slowReader{c, pause}, 16<<10)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

type slowReader struct {
	c     net.Conn
	pause time.Duration
}

func (s slowReader) Read(p []byte) (int, error) {
	time.Sleep(s.pause)
	return s.c.Read(p[:min(len(p), 16<<10)])
}

// A slow client that advances: the response gets through in full, well beyond the total
// timeout (the timeout applies to each 64 KiB chunk), through Write and ReadFrom (sendfile).
// The client takes about 80 ms per chunk (four reads of 16 KiB, 20 ms apart) and the whole
// response about 3.8 s; the server stays blocked in its write for most of it.
//
// The buffers are larger than one loopback segment (64 KiB): with 16 KiB on both sides, the
// release workflow's runner (GitHub, ubuntu-24.04) stopped the flow after 96 KiB twice, at the
// same byte, until the server's timeout cut the response; a newer kernel never did. Probable
// cause: a receive buffer smaller than one segment makes some kernels drop it, and the sender
// then waits for its retransmission timer (200 ms, then doubled). The timeout keeps more than
// a second of margin per chunk.
func TestIdleSlowClientCompletes(t *testing.T) {
	const idle = 1200 * time.Millisecond
	const size = 3 << 20
	payload := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	file := filepath.Join(t.TempDir(), "table.bin")
	if err := os.WriteFile(file, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	type served struct {
		err  error
		took time.Duration
	}
	done := make(chan served, 2)
	addr := startIdleServerBuffer(t, idle, 64<<10, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		if r.URL.Path == "/fichier" {
			f, err := os.Open(file)
			if err != nil {
				done <- served{err, time.Since(start)}
				return
			}
			defer f.Close()
			st, _ := f.Stat()
			http.ServeContent(w, r, st.Name(), st.ModTime(), f)
			done <- served{nil, time.Since(start)}
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		_, err := w.Write(payload)
		done <- served{err, time.Since(start)}
	}))
	for _, path := range []string{"/", "/fichier"} {
		c := dialBuffer(t, addr, 256<<10)
		if _, err := io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		body, err := readSlowly(c, 20*time.Millisecond)
		elapsed := time.Since(start)
		var s served
		select {
		case s = <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the handler never returned", path)
		}
		if err != nil || !bytes.Equal(body, payload) {
			t.Fatalf("%s: %d bytes received out of %d after %v (%v); server: %v after %v",
				path, len(body), size, elapsed, err, s.err, s.took)
		}
		if s.err != nil {
			t.Fatalf("%s: write interrupted after %v: %v", path, s.took, s.err)
		}
		if s.took < 2*idle {
			t.Logf("%s: written in only %v (timeout %v): the test no longer slows the server down enough", path, s.took, idle)
		}
	}
}

// E45: a kept-alive connection waits for the next request during between, well beyond the
// read timeout of a request (idle), then the server closes it.
func TestKeepAliveBetweenRequests(t *testing.T) {
	const idle = 200 * time.Millisecond
	const between = 1500 * time.Millisecond
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}), idle, between)
	go func() { _ = srv.Serve(idleListener{Listener: ln, idle: idle}) }()
	t.Cleanup(func() { _ = srv.Close() })
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	r := bufio.NewReader(c)
	get := func(n int) {
		t.Helper()
		if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatalf("request %d: %v", n, err)
		}
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatalf("response %d: %v", n, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(body) != "ok" {
			t.Fatalf("response %d: %q", n, body)
		}
	}
	get(1)
	time.Sleep(3 * idle) // more than the read timeout, less than between
	get(2)
	start := time.Now()
	_ = c.SetReadDeadline(time.Now().Add(between + 3*time.Second))
	if _, err := r.ReadByte(); err != io.EOF {
		t.Fatalf("idle connection: %v, want close", err)
	}
	if e := time.Since(start); e < between-200*time.Millisecond || e > between+2*time.Second {
		t.Fatalf("connection closed after %v (between %v)", e, between)
	}
}
