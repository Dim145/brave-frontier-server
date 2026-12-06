package main

// Batch 128 (review 127, 6-01 and 6-02, server part): the headers of a request on the game
// port are bounded, and the image's HEALTHCHECK follows BF_LISTEN.

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 6-01 and 1-01: newHTTPServer left the net/http limit (1 MiB of headers): an anonymous
// GET of one megabyte reached the log and outsideDocumentRoot. Beyond
// 64 KiB: 431, without calling the handler.
func TestHTTPServerHeaderLimit(t *testing.T) {
	var called atomic.Int32
	addr := startIdleServer(t, kIdleTimeout, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	send := func(target string) int {
		t.Helper()
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
		// Written separately: the server answers 431 without reading the end, the write may fail.
		go func() { _, _ = fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", target) }()
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := send("/content/" + strings.Repeat("a", 200)); got != http.StatusOK {
		t.Errorf("normal request: status %d", got)
	}
	if got := send("/content/" + strings.Repeat("a", 32<<10)); got != http.StatusOK {
		t.Errorf("32 KiB path: status %d", got)
	}
	before := called.Load()
	if got := send("/" + strings.Repeat("A", 1_000_000)); got != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("1 MiB request line: status %d, want 431", got)
	}
	if called.Load() != before {
		t.Error("handler called for a 1 MiB request")
	}
}

// 6-02: the image's HEALTHCHECK ("/bfserver healthcheck", without argument) queries
// the listener that BF_LISTEN gave the server. The address was fixed at
// http://127.0.0.1:8080/healthz: another port made the container "unhealthy".
func TestHealthcheckSuitBFListen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BF_LISTEN", ":"+port)
	old := os.Args
	os.Args = []string{"bfserver", "healthcheck"}
	defer func() { os.Args = old }()
	if err := healthcheck(); err != nil {
		t.Fatalf("BF_LISTEN=:%s, healthy server on this port: healthcheck failed: %v", port, err)
	}
}

// 6-02: the HEALTHCHECK URL derived from BF_LISTEN. A listener on all addresses is
// reached through the loopback; a specific address is kept.
func TestHealthcheckURL(t *testing.T) {
	for listen, want := range map[string]string{
		"":               "http://127.0.0.1:8080/healthz",
		":8080":          "http://127.0.0.1:8080/healthz",
		":9960":          "http://127.0.0.1:9960/healthz",
		"0.0.0.0:9960":   "http://127.0.0.1:9960/healthz",
		"[::]:9960":      "http://127.0.0.1:9960/healthz",
		"10.0.0.5:8080":  "http://10.0.0.5:8080/healthz",
		"[fd00::5]:8080": "http://[fd00::5]:8080/healthz",
		"localhost:7000": "http://localhost:7000/healthz",
	} {
		if got := healthcheckURL(listen); got != want {
			t.Errorf("BF_LISTEN=%q: %s, want %s", listen, got, want)
		}
	}
}
