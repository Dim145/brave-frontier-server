package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/crypto"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil))) }

// request builds the envelope of a request encrypted with the table's key.
func request(t *testing.T, id, plain string) *packets.GmeAction {
	t.Helper()
	e, ok := Lookup(id)
	if !ok {
		e.Key = "0123456789abcdef"
	}
	return &packets.GmeAction{
		Header: packets.GmeHeader{ID: id, ClientID: "2165147"},
		Body:   &packets.GmeBody{Body: crypto.EncryptECB(e.Key, []byte(plain))},
	}
}

func checkError(t *testing.T, resp packets.GmeAction, cmd packets.GmeErrorCommand, msg string) {
	t.Helper()
	if resp.Body != nil || resp.Error == nil {
		t.Fatalf("response without error: %s", packets.Marshal(&resp))
	}
	if resp.Error.Cmd != cmd || resp.Error.Flag != packets.GmeErrorFlagsIsInError || resp.Error.Message != msg || resp.Error.URL != "" {
		t.Errorf("error %+v; expected cmd %d, %q", *resp.Error, cmd, msg)
	}
	if resp.Header.ClientID != "---" {
		t.Errorf("client_id %q", resp.Header.ClientID)
	}
}

func TestHandleUnsupported(t *testing.T) {
	saveRegistrations(t)
	// Request missing from the table (BuyCoinRequest): response checked against the oracle.
	resp := Handle(context.Background(), nil, request(t, "9o3q7SjN", "{}"))
	checkError(t, resp, packets.GmeErrorCommandReturnToGame, featureUnavailableMessage)
	want := `{"F4q6i9xe":{"Hhgi79M1":"9o3q7SjN","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,` +
		`"ZC0msu2L":"This feature isn't available on this server yet. Returning to Home.","zcJeTx18":""}}`
	if got := string(packets.Marshal(&resp)); got != want {
		t.Errorf("envelope:\n%s\n%s", got, want)
	}

	// Handler of the table not ported yet: same response.
	resp = Handle(context.Background(), nil, request(t, "nhjvB52R", `{"IKqx1Cn9":[{}]}`))
	checkError(t, resp, packets.GmeErrorCommandReturnToGame, featureUnavailableMessage)
	if resp.Header.ID != "nhjvB52R" {
		t.Errorf("id %q", resp.Header.ID)
	}
}

func TestHandleUndecryptable(t *testing.T) {
	saveRegistrations(t)
	called := false
	Register("BadgeInfo", func(context.Context, *Session, string) (HandleResult, error) {
		called = true
		return Success("{}"), nil
	})
	for name, body := range map[string]string{
		"empty":             "",
		"not a multiple":    "abc",
		"wrong key":         crypto.EncryptECB("other-key", []byte(`{"a":1}`)),
		"unreadable base64": "!!!!",
	} {
		gme := request(t, "nJ3A7qFp", "{}")
		gme.Body.Body = body
		resp := Handle(context.Background(), nil, gme)
		checkError(t, resp, packets.GmeErrorCommandClose, "Unable to decode request: nJ3A7qFp")
		if called {
			t.Errorf("%s: handler called", name)
		}
	}
}

func decrypt(t *testing.T, resp packets.GmeAction, key string) string {
	t.Helper()
	if resp.Error != nil || resp.Body == nil {
		t.Fatalf("error response: %s", packets.Marshal(&resp))
	}
	plain, err := crypto.DecryptECB(key, resp.Body.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

func TestHandleResults(t *testing.T) {
	saveRegistrations(t)
	var result HandleResult
	var err error
	var gotJSON, gotTag string
	Register("BadgeInfo", func(ctx context.Context, _ *Session, json string) (HandleResult, error) {
		gotJSON, gotTag = json, RequestTag(ctx)
		return result, err
	})
	run := func() packets.GmeAction {
		return Handle(context.Background(), NewSession("s"), request(t, "nJ3A7qFp", `{"IKqx1Cn9":[{"h7eY3sAK":"1"}]}`))
	}

	result = Success(`{"ok":"1"}`)
	if got := decrypt(t, run(), "bGxX67KB"); got != `{"ok":"1"}` {
		t.Errorf("success: %q", got)
	}
	if gotJSON != `{"IKqx1Cn9":[{"h7eY3sAK":"1"}]}` || gotTag != "2165147" {
		t.Errorf("handler: json %q, tag %q", gotJSON, gotTag)
	}

	// Same as the C++: Error("") is not an error; the body goes out empty (one padding block).
	result = Error("")
	if got := decrypt(t, run(), "bGxX67KB"); got != "" {
		t.Errorf("Error(\"\"): %q", got)
	}

	// The JSON stops at the first null byte (StringSource on a const char*).
	result = Success("{\"a\":\"x\x00\x00yz\"}")
	if got := decrypt(t, run(), "bGxX67KB"); got != `{"a":"x` {
		t.Errorf("octet nul: %q", got)
	}

	result = Error("Invalid deliver request", "no node or goods")
	checkError(t, run(), packets.GmeErrorCommandClose, `Unable to handle request: "nJ3A7qFp", Error: "Invalid deliver request"`)
	result = RefuseToHome("The exchange request could not be read.")
	checkError(t, run(), packets.GmeErrorCommandReturnToGame, "The exchange request could not be read.")
	result = RefuseToRetry("Not enough gems.", "detail")
	checkError(t, run(), packets.GmeErrorCommandRetry, "Not enough gems.")

	result = Success("{}")
	err = &testSessionError{"Invalid session token"}
	checkError(t, run(), packets.GmeErrorCommandClose, sessionExpiredMessage)
	err = fmt.Errorf("read: %w", &db.Error{Msg: "no such table: x"})
	checkError(t, run(), packets.GmeErrorCommandReturnToGame, serverErrorMessage)
	err = db.ErrNoRows
	checkError(t, run(), packets.GmeErrorCommandReturnToGame, serverErrorMessage)
	err = nil

	// Panics: a getter of internal/db, or other.
	Register("HomeInfo", func(context.Context, *Session, string) (HandleResult, error) {
		panic(&db.ConvError{Func: "stoi"})
	})
	checkError(t, Handle(context.Background(), nil, request(t, "NiYWKdzs", "{}")),
		packets.GmeErrorCommandReturnToGame, serverErrorMessage)
	Register("DeckEdit", func(context.Context, *Session, string) (HandleResult, error) {
		m := map[string]map[string]int{}
		m["absent"]["x"] = 1 // runtime panic: write to a nil map
		return Success("{}"), nil
	})
	checkError(t, Handle(context.Background(), nil, request(t, "m2Ve9PkJ", "{}")),
		packets.GmeErrorCommandReturnToGame, serverErrorMessage)

	// C++ exceptions ported as *util.Exception panics (batch C): gme::SessionError
	// closes the client, the rest sends back to the home screen.
	Register("FriendGet", func(context.Context, *Session, string) (HandleResult, error) {
		util.Throw(SessionErrorType, "Unknown gumi user")
		return HandleResult{}, nil
	})
	checkError(t, Handle(context.Background(), nil, request(t, "2o4axPIC", "{}")),
		packets.GmeErrorCommandClose, sessionExpiredMessage)
	Register("GachaList", func(context.Context, *Session, string) (HandleResult, error) {
		util.Throw(util.RuntimeError, "Missing user_id; request did not include user_id")
		return HandleResult{}, nil
	})
	checkError(t, Handle(context.Background(), nil, request(t, "Uo86DcRh", "{}")),
		packets.GmeErrorCommandReturnToGame, serverErrorMessage)
	if what(&util.Exception{Type: util.RuntimeError, What: "x"}) != "x" {
		t.Error("what() of a util.Exception")
	}
}

type testSessionError struct{ msg string }

func (e *testSessionError) Error() string        { return e.msg }
func (e *testSessionError) IsSessionError() bool { return true }

func TestRequestTagSession(t *testing.T) {
	saveRegistrations(t)
	s := NewSession("id")
	s.Insert("key", "old")
	s.Insert("key", "ignored") // insert does not replace
	if v, _ := s.GetString("key"); v != "old" {
		t.Fatalf("Insert replaced the value: %q", v)
	}
	s.Erase("key")
	s.Insert("key", 12)
	if v, ok := s.GetString("key"); ok || v != "" {
		t.Error("value of another type")
	}
	// The tag goes through the request context (intended deviation, review 127, 3-9).
	Register("BadgeInfo", func(ctx context.Context, _ *Session, _ string) (HandleResult, error) {
		return Success(`"` + RequestTag(ctx) + `"`), nil
	})
	if got := decrypt(t, Handle(context.Background(), s, request(t, "nJ3A7qFp", "{}")), "bGxX67KB"); got != `"2165147"` {
		t.Errorf("tag: %s", got)
	}
	if RequestTag(context.Background()) != "" {
		t.Error("tag outside the dispatcher")
	}
}

func TestDumpLogs(t *testing.T) {
	saveRegistrations(t)
	dir := filepath.Join(t.TempDir(), "log")
	ConfigureDumpLogs(DumpLogConfig{Enable: true, Directory: dir, HTTPLogPrefix: "http_log",
		HTTPLogSuffix: ".log", DlcErrorLogName: "dlc_404.log"}, nil)
	t.Cleanup(func() { ConfigureDumpLogs(DumpLogConfig{}, nil) })

	Register("BadgeInfo", func(context.Context, *Session, string) (HandleResult, error) {
		return Success(`{"iN7buP1i":"jeton","x":"1"}`), nil
	})
	Handle(context.Background(), nil, request(t, "nJ3A7qFp", `{"IKqx1Cn9":[{"iN7buP1i":"abc","iN7buP2h":"g"}]}`))
	Handle(context.Background(), nil, request(t, "9o3q7SjN", `{}`))
	DlcLog().Str("/content/x.png").Str("\n")

	files, _ := filepath.Glob(filepath.Join(dir, "http_log_nJ3A7qFp_*.log"))
	if len(files) != 1 {
		t.Fatalf("dumps: %v", files)
	}
	got, _ := os.ReadFile(files[0])
	want := `REQUEST: {"IKqx1Cn9":[{"iN7buP1i":"<redacted>","iN7buP2h":"g"}]}` + "\n" +
		`RESPONSE: {"iN7buP1i":"<redacted>","x":"1"}` + "\n"
	if string(got) != want {
		t.Errorf("dump:\n%s\nexpected:\n%s", got, want)
	}
	// Intended deviation (E21): an unknown request goes into a dump with a fixed name; its
	// id (chosen by the client) is bounded. The C++ named the file after it.
	files, _ = filepath.Glob(filepath.Join(dir, "http_log_unsupported_*.log"))
	if len(files) != 1 {
		t.Fatalf("dump of the unknown request: %v", files)
	}
	got, _ = os.ReadFile(files[0])
	if !strings.HasPrefix(string(got), "UNSUPPORTED REQUEST: 9o3q7SjN (no handler registered") {
		t.Errorf("dump: %q", got)
	}
	if others, _ := filepath.Glob(filepath.Join(dir, "http_log_9o3q7SjN_*.log")); len(others) != 0 {
		t.Errorf("dump named after the client id: %v", others)
	}
	long := strings.Repeat("A", 5000) + "\n/../x"
	Handle(context.Background(), nil, request(t, long, `{}`))
	got, _ = os.ReadFile(files[0])
	if strings.Contains(string(got), strings.Repeat("A", 65)) || !strings.Contains(string(got), "…(5006 bytes)") {
		t.Errorf("oversized id: %.200q", got)
	}
	if shownRequestID("nJ3A7qFp") != "nJ3A7qFp" || shownRequestID("a b") != `"a b"` {
		t.Error("shownRequestID")
	}
	got, _ = os.ReadFile(filepath.Join(dir, "dlc_404.log"))
	if string(got) != "/content/x.png\n" {
		t.Errorf("dlc_404.log: %q", got)
	}
}

func TestCatch(t *testing.T) {
	err := Catch(func() error { panic(&db.ConvError{Func: "stol"}) })
	var conv *db.ConvError
	if !errors.As(err, &conv) || err.Error() != "stol" {
		t.Errorf("Catch: %v", err)
	}
	if err := Catch(func() error { return nil }); err != nil {
		t.Error(err)
	}
}
