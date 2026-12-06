package all

// Batch 128 (review 127, 1-02 and 1-08): a forged FrontierGateStart request, under 1 MiB on
// the wire, made the decoder allocate hundreds of MB before any identity check
// ("[{},{},…]": 336 bytes per element for 3 bytes received), and its whole body went to the
// log (Info level).

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"runtime"
	"sync"
	"testing"
	"time"

	"bfserver/internal/crypto"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// forgedFrontierGateStart: the largest plain body that client_max_body_size (1 MiB) allows
// after encryption and Base64: ~786 KiB. "52xDBRGr": []FrontierGateUserUnitInfo.
func forgedFrontierGateStart(t *testing.T) (handlers.Entry, string) {
	t.Helper()
	var e handlers.Entry
	for _, x := range handlers.Entries() {
		if x.Name == "FrontierGateStart" {
			e = x
		}
	}
	if e.ID == "" {
		t.Fatal("FrontierGateStart absent from the table")
	}
	var plain bytes.Buffer
	plain.WriteString(`{"52xDBRGr":[{}`)
	for plain.Len() < 760<<10 {
		plain.WriteString(`,{}`)
	}
	plain.WriteString(`]}`)
	return e, crypto.EncryptECB(e.Key, plain.Bytes())
}

func TestFrontierGateStartAmplification(t *testing.T) {
	var out syncBuffer
	log := slog.New(slog.NewTextHandler(&out, nil))
	prevH, prevG := handlers.Logger(), gme.Logger()
	handlers.SetLogger(log)
	gme.SetLogger(log)
	t.Cleanup(func() { handlers.SetLogger(prevH); gme.SetLogger(prevG) })

	e, enc := forgedFrontierGateStart(t)
	wire := len(`{"F4q6i9xe":{"Hhgi79M1":"","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":""}}`) + len(e.ID) + len(enc)
	if wire > 1<<20 {
		t.Fatalf("body of %d bytes, beyond client_max_body_size", wire)
	}
	req := &packets.GmeAction{
		Header: packets.GmeHeader{ID: e.ID, ClientID: "1"},
		Body:   &packets.GmeBody{Body: enc},
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	resp := handlers.Handle(context.Background(), handlers.NewSession("bounds"), req)
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("FrontierGateStart without account: %d KiB on the wire -> %d MB allocated, log %d KiB",
		wire>>10, alloc>>20, len(out.String())>>10)
	if alloc > 64<<20 {
		t.Errorf("amplification: %d MB allocated for an anonymous request of %d KiB", alloc>>20, wire>>10)
	}
	if len(out.String()) > 64<<10 {
		t.Errorf("log: %d KiB for an anonymous request", len(out.String())>>10)
	}
	// The response to a body that cannot be decrypted.
	if resp.Error == nil || resp.Error.Message != "Unable to decode request: "+e.ID {
		t.Errorf("response: %s", packets.Marshal(&resp))
	}
}

// TestFrontierGateStartConcurrentPeak checks the heap peak during 8 simultaneous requests.
func TestFrontierGateStartConcurrentPeak(t *testing.T) {
	prevH, prevG := handlers.Logger(), gme.Logger()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	handlers.SetLogger(quiet)
	gme.SetLogger(quiet)
	t.Cleanup(func() { handlers.SetLogger(prevH); gme.SetLogger(prevG) })
	e, enc := forgedFrontierGateStart(t)
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	stop := make(chan struct{})
	peak := make(chan uint64)
	go func() {
		var m runtime.MemStats
		var top uint64
		for {
			select {
			case <-stop:
				peak <- top
				return
			default:
			}
			runtime.ReadMemStats(&m)
			top = max(top, m.HeapInuse)
			time.Sleep(2 * time.Millisecond)
		}
	}()
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := &packets.GmeAction{Header: packets.GmeHeader{ID: e.ID, ClientID: "1"}, Body: &packets.GmeBody{Body: enc}}
			handlers.Handle(context.Background(), handlers.NewSession("bounds"), req)
		}()
	}
	wg.Wait()
	close(stop)
	top := <-peak
	t.Logf("%d simultaneous FrontierGateStart requests (~1 MiB each): heap peak %d MB (at rest %d MB)",
		n, top>>20, base.HeapInuse>>20)
	if top > base.HeapInuse && top-base.HeapInuse > 256<<20 {
		t.Errorf("peak of %d MB for %d anonymous requests", (top-base.HeapInuse)>>20, n)
	}
}
