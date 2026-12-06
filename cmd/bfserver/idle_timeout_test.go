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
type smallBuffers struct{ net.Listener }

func (l smallBuffers) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetWriteBuffer(16 << 10)
	}
	return c, err
}

func startIdleServer(t *testing.T, idle time.Duration, h http.Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer("", h, idle, idle)
	go func() { _ = srv.Serve(idleListener{Listener: smallBuffers{ln}, idle: idle}) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

func dialSmall(t *testing.T, addr string) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	tcp := c.(*net.TCPConn)
	_ = tcp.SetReadBuffer(16 << 10)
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
// returns the body.
func readSlowly(t *testing.T, c net.Conn, pause time.Duration) []byte {
	t.Helper()
	r := bufio.NewReaderSize(slowReader{c, pause}, 16<<10)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("after %d bytes: %v", len(body), err)
	}
	return body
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
func TestIdleSlowClientCompletes(t *testing.T) {
	const idle = 400 * time.Millisecond
	const size = 2 << 20
	payload := bytes.Repeat([]byte("0123456789abcdef"), size/16)
	file := filepath.Join(t.TempDir(), "table.bin")
	if err := os.WriteFile(file, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 2)
	addr := startIdleServer(t, idle, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fichier" {
			f, err := os.Open(file)
			if err != nil {
				failed <- err
				return
			}
			defer f.Close()
			st, _ := f.Stat()
			http.ServeContent(w, r, st.Name(), st.ModTime(), f)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(size))
		if _, err := w.Write(payload); err != nil {
			failed <- err
		}
	}))
	for _, path := range []string{"/", "/fichier"} {
		c := dialSmall(t, addr)
		if _, err := io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		body := readSlowly(t, c, 5*time.Millisecond)
		elapsed := time.Since(start)
		if !bytes.Equal(body, payload) {
			t.Fatalf("%s: %d bytes received out of %d", path, len(body), size)
		}
		if elapsed < 2*idle {
			t.Logf("%s: read in only %v (timeout %v): the test no longer slows down enough", path, elapsed, idle)
		}
	}
	select {
	case err := <-failed:
		t.Fatalf("write interrupted: %v", err)
	default:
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
