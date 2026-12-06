package handlers

// Batch 128 (review 127, 1-02, 1-05, 1-08, 3-9 and 4-08): the dispatcher bounds what a
// forged request costs (decoded objects, log), and each handler reads the tag of ITS
// own request.

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"bfserver/internal/packets"
)

// objects returns {"<key>":[{},{},…]} with n objects in all (the root object included).
func objects(n int) string {
	var b strings.Builder
	b.WriteString(`{"a":[`)
	for i := 1; i < n; i++ {
		if i > 1 {
			b.WriteByte(',')
		}
		b.WriteString("{}")
	}
	b.WriteString("]}")
	return b.String()
}

// 1-02: "[{},{},…]" made the decoder allocate the size of a Go element (up to 336
// bytes) for 3 bytes received: 470 MB for an anonymous 1 MiB request. Beyond
// kMaxRequestObjects objects, the request gets the response for an undecipherable
// body, without calling the handler; below it, nothing changes.
func TestRequestObjectsBounded(t *testing.T) {
	saveRegistrations(t)
	called := 0
	Register("BadgeInfo", func(context.Context, *Session, string) (HandleResult, error) {
		called++
		return Success(`{"ok":"1"}`), nil
	})
	// The exact limit, and braces inside strings (escapes included), which do not
	// count.
	for name, body := range map[string]string{
		"limite":         objects(kMaxRequestObjects),
		"braces in text": `{"a":"` + strings.Repeat(`{\"{`, 3*kMaxRequestObjects) + `","b":[{}]}`,
	} {
		before := called
		if got := decrypt(t, Handle(context.Background(), NewSession("s"), request(t, "nJ3A7qFp", body)), "bGxX67KB"); got != `{"ok":"1"}` || called != before+1 {
			t.Errorf("%s: response %q, handler called %d times", name, got, called-before)
		}
	}
	before := called
	resp := Handle(context.Background(), NewSession("s"), request(t, "nJ3A7qFp", objects(kMaxRequestObjects+1)))
	checkError(t, resp, packets.GmeErrorCommandClose, "Unable to decode request: nJ3A7qFp")
	if called != before {
		t.Error("handler called beyond the limit")
	}
}

// 3-9: the tag (client_id) passed from the dispatcher to the handler through the session,
// which the requests of the same cookie share. Here, request A waits in its handler for
// request B, from the same session, to be served; A must still read ITS tag.
func TestRequestTagPerRequest(t *testing.T) {
	saveRegistrations(t)
	session := NewSession("shared")
	bServed := make(chan struct{})
	aInside := make(chan struct{})
	var gotA, gotB string
	Register("BadgeInfo", func(ctx context.Context, _ *Session, json string) (HandleResult, error) {
		if json == `{"r":"A"}` {
			close(aInside)
			<-bServed
			gotA = RequestTag(ctx)
		} else {
			gotB = RequestTag(ctx)
		}
		return Success("{}"), nil
	})
	reqA := request(t, "nJ3A7qFp", `{"r":"A"}`)
	reqA.Header.ClientID = "achat-A"
	reqB := request(t, "nJ3A7qFp", `{"r":"B"}`)
	reqB.Header.ClientID = "probe-B"
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		Handle(context.Background(), session, reqA)
	}()
	<-aInside
	Handle(context.Background(), session, reqB)
	close(bServed)
	wg.Wait()
	if gotA != "achat-A" || gotB != "probe-B" {
		t.Errorf("tags read: A %q, B %q", gotA, gotB)
	}
	// Without a session, no tag, as before.
	var got string
	Register("HomeInfo", func(ctx context.Context, _ *Session, _ string) (HandleResult, error) {
		got = RequestTag(ctx)
		return Success("{}"), nil
	})
	got = "?"
	Handle(context.Background(), nil, request(t, "NiYWKdzs", "{}"))
	if got != "" {
		t.Errorf("without session: tag %q", got)
	}
}

// 1-08 and 4-08: each handler logs its request body at INFO level (Redacted); it was
// whole (~9.6 KiB per real request, the MST version list KeC10fuL, and up to 1 MiB for
// a forged request). At INFO, it is now bounded and without KeC10fuL; whole at DEBUG.
// The token stays masked.
func TestRedactedBounded(t *testing.T) {
	prev := Logger()
	t.Cleanup(func() { SetLogger(prev) })
	mst := `"KeC10fuL":[` + strings.Repeat(`{"moWQ30GH":"M_LEVEL_MST","d2RFtP8T":"19"},`, 169) + `{"moWQ30GH":"M_UNIT_MST","d2RFtP8T":"1"}]`
	body := `{"IKqx1Cn9":[{"h7eY3sAK":"W6SF7qad","iN7buP1i":"d3df90c8c0ffedbc99da06f1fdb0bc52"}],` + mst +
		`,"Mg8K8Y1a":[{"9VHN7TpS":"1010"}]}`

	SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil))) // INFO, the default
	got := Redacted(body)
	t.Logf("INFO: %d bytes for a body of %d: %s", len(got), len(body), got)
	if strings.Contains(got, "d3df90c8") || !strings.Contains(got, `"<redacted>"`) {
		t.Errorf("jeton: %s", got)
	}
	if strings.Contains(got, "M_LEVEL_MST") || !strings.Contains(got, `"9VHN7TpS":"1010"`) {
		t.Errorf("KeC10fuL not omitted, or useful field lost: %s", got)
	}
	forged := `{"IKqx1Cn9":[{"iN7buP1i":"secret-forge"}],"52xDBRGr":[` + strings.Repeat(`{},`, 300_000) + `{}]}`
	if got := Redacted(forged); len(got) > kMaxLoggedBody+64 || strings.Contains(got, "secret-forge") {
		t.Errorf("forged body of %d KiB: %d bytes in the log", len(forged)>>10, len(got))
	} else {
		t.Logf("forged body of %d KiB: %s", len(forged)>>10, got)
	}

	SetLogger(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if got := Redacted(body); !strings.Contains(got, "M_LEVEL_MST") || strings.Contains(got, "d3df90c8") || len(got) < len(body)-64 {
		t.Errorf("DEBUG: the whole (redacted) body expected: %d bytes", len(got))
	}
}

// 1-05 and 1-08: the dispatcher lines that repeat the client's id stay bounded, even
// for an id that lands on a table row through a hash collision.
func TestDispatcherLogBounded(t *testing.T) {
	saveRegistrations(t)
	var out strings.Builder
	var mu sync.Mutex
	SetLogger(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return out.Write(p)
	}), nil)))
	t.Cleanup(func() { SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil))) })
	long := strings.Repeat("\xff", 200<<10)
	resp := Handle(context.Background(), NewSession("s"), request(t, long, "{}"))
	if resp.Error == nil {
		t.Fatal("unknown request accepted")
	}
	mu.Lock()
	n := out.Len()
	mu.Unlock()
	if n > 4<<10 {
		t.Errorf("log: %d KiB for an unknown request", n>>10)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
