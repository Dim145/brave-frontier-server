package realtime

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// testHub returns a hub behind a test HTTP server; Authorize accepts the channel
// "presence-ok" for any player.
func testHub(t *testing.T, cfg Config) (*Hub, *httptest.Server) {
	t.Helper()
	cfg.AppKey = "k1"
	cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	if cfg.Authorize == nil {
		cfg.Authorize = func(_ context.Context, r AuthRequest) (map[string]any, bool, error) {
			return map[string]any{"user_name": r.UserName}, r.Channel == "presence-ok", nil
		}
	}
	h := New(cfg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.Match(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		h.ServeWeb(w, r, r.URL.Path)
	}))
	t.Cleanup(func() { h.Close(); srv.Close() })
	return h, srv
}

type msg struct {
	Event   string `json:"event"`
	Channel string `json:"channel"`
	Data    string `json:"data"` // always a string to the client
	UserID  string `json:"user_id"`
}

type client struct {
	t      *testing.T
	ws     *websocket.Conn
	socket string
}

func dial(t *testing.T, srv *httptest.Server, key string) *client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/app/" + key + "?client=java-client&protocol=5&version=0.3.4"
	ws, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &client{t: t, ws: ws}
}

func (c *client) read() msg {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, raw, err := c.ws.Read(ctx)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	var m msg
	if err := json.Unmarshal(raw, &m); err != nil {
		c.t.Fatalf("message %s: %v", raw, err)
	}
	return m
}

func (c *client) send(v string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, []byte(v)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) established() {
	c.t.Helper()
	m := c.read()
	var d struct {
		SocketID        string `json:"socket_id"`
		ActivityTimeout int    `json:"activity_timeout"`
	}
	if m.Event != "pusher:connection_established" || json.Unmarshal([]byte(m.Data), &d) != nil ||
		!validSocketID(d.SocketID) || d.ActivityTimeout != 120 {
		c.t.Fatalf("connection: %+v", m)
	}
	c.socket = d.SocketID
}

// auth sends the POST of HttpAuthorizer (form).
func auth(t *testing.T, srv *httptest.Server, socket, channel, user string) (int, map[string]string) {
	t.Helper()
	form := url.Values{"channel_name": {channel}, "socket_id": {socket}, "auth_key": {"bd8i5bkj"},
		"user_id": {user}, "user_name": {"nom " + user}}
	resp, err := http.Post(srv.URL+AuthPath, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// join authenticates then sends pusher:subscribe (data as an object, like pusher-java).
func (c *client) join(srv *httptest.Server, channel, user string) {
	c.t.Helper()
	code, a := auth(c.t, srv, c.socket, channel, user)
	if code != http.StatusOK {
		c.t.Fatalf("auth: %d", code)
	}
	sub, _ := json.Marshal(map[string]any{"event": "pusher:subscribe",
		"data": map[string]string{"channel": channel, "auth": a["auth"], "channel_data": a["channel_data"]}})
	c.send(string(sub))
}

func TestHubPresenceAndClientEvents(t *testing.T) {
	h, srv := testHub(t, Config{})
	a := dial(t, srv, "k1")
	a.established()
	a.join(srv, "presence-ok", "uA")
	m := a.read()
	var pres struct {
		Presence struct {
			IDs   []string                   `json:"ids"`
			Hash  map[string]json.RawMessage `json:"hash"`
			Count int                        `json:"count"`
		} `json:"presence"`
	}
	if m.Event != "pusher_internal:subscription_succeeded" || m.Channel != "presence-ok" ||
		json.Unmarshal([]byte(m.Data), &pres) != nil || pres.Presence.Count != 1 || pres.Presence.IDs[0] != "uA" ||
		string(pres.Presence.Hash["uA"]) != `{"user_name":"nom uA"}` {
		t.Fatalf("subscription: %+v", m)
	}

	b := dial(t, srv, "k1")
	b.established()
	b.join(srv, "presence-ok", "uB")
	if m := b.read(); m.Event != "pusher_internal:subscription_succeeded" || !strings.Contains(m.Data, `"count":2`) {
		t.Fatalf("subscription of B: %+v", m)
	}
	if m := a.read(); m.Event != "pusher_internal:member_added" || m.Data != `{"user_id":"uB","user_info":{"user_name":"nom uB"}}` {
		t.Fatalf("arrival of B: %+v", m)
	}

	// Client event: data as an object at the sender, as a string at the others, with
	// the presence id; the sender does not receive it.
	a.send(`{"event":"client-guildraid","channel":"presence-ok","data":{"action_type":2101.0,"action_data":{"msg":"é"}}}`)
	if m := b.read(); m.Event != "client-guildraid" || m.UserID != "uA" || m.Data != `{"action_type":2101.0,"action_data":{"msg":"é"}}` {
		t.Fatalf("relayed event: %+v", m)
	}
	// Ping.
	a.send(`{"event":"pusher:ping","data":{}}`)
	if m := a.read(); m.Event != "pusher:pong" {
		t.Fatalf("pong: %+v", m)
	}
	// Server event.
	if n := h.Publish("presence-ok", "client-guildraid", `{"action_type":2301}`); n != 2 {
		t.Fatalf("Publish: %d", n)
	}
	for _, c := range []*client{a, b} {
		if m := c.read(); m.Event != "client-guildraid" || m.Data != `{"action_type":2301}` || m.UserID != "" {
			t.Fatalf("server event: %+v", m)
		}
	}
	if ms := h.Members("presence-ok"); len(ms) != 2 {
		t.Fatalf("members: %v", ms)
	}
	// B leaves.
	_ = b.ws.Close(websocket.StatusNormalClosure, "")
	if m := a.read(); m.Event != "pusher_internal:member_removed" || m.Data != `{"user_id":"uB"}` {
		t.Fatalf("departure of B: %+v", m)
	}
}

func TestHubRefusals(t *testing.T) {
	_, srv := testHub(t, Config{ClientEventsPerSec: 3})

	// Wrong key: 4001.
	x := dial(t, srv, "autre")
	if m := x.read(); m.Event != "pusher:error" || !strings.Contains(m.Data, `"code":4001`) {
		t.Fatalf("unknown key: %+v", m)
	}

	a := dial(t, srv, "k1")
	a.established()
	// Unknown socket, rejected channel, invalid form: 403.
	for _, c := range [][3]string{{"1.2", "presence-ok", "u"}, {a.socket, "presence-non", "u"},
		{a.socket, "private-ok", "u"}, {a.socket, "presence-ok", ""}, {"x", "presence-ok", "u"}} {
		if code, _ := auth(t, srv, c[0], c[1], c[2]); code != http.StatusForbidden {
			t.Errorf("auth %v: %d", c, code)
		}
	}
	// Wrong signature: 4009, no subscription.
	a.send(`{"event":"pusher:subscribe","data":{"channel":"presence-ok","auth":"k1:00","channel_data":"{\"user_id\":\"u\"}"}}`)
	if m := a.read(); m.Event != "pusher:error" || !strings.Contains(m.Data, `"code":4009`) {
		t.Fatalf("signature: %+v", m)
	}
	// Signature of another socket: rejected.
	b := dial(t, srv, "k1")
	b.established()
	_, other := auth(t, srv, b.socket, "presence-ok", "uB")
	sub, _ := json.Marshal(map[string]any{"event": "pusher:subscribe",
		"data": map[string]string{"channel": "presence-ok", "auth": other["auth"], "channel_data": other["channel_data"]}})
	a.send(string(sub))
	if m := a.read(); m.Event != "pusher:error" {
		t.Fatalf("stolen signature: %+v", m)
	}
	// Event without subscription.
	a.send(`{"event":"client-x","channel":"presence-ok","data":"{}"}`)
	if m := a.read(); m.Event != "pusher:error" || !strings.Contains(m.Data, "not subscribed") {
		t.Fatalf("without subscription: %+v", m)
	}
	// Rate: 3 per second.
	a.join(srv, "presence-ok", "uA")
	if m := a.read(); m.Event != "pusher_internal:subscription_succeeded" {
		t.Fatalf("subscription: %+v", m)
	}
	for i := 0; i < 4; i++ {
		a.send(`{"event":"client-x","channel":"presence-ok","data":"{}"}`)
	}
	if m := a.read(); m.Event != "pusher:error" || !strings.Contains(m.Data, "rate limit") {
		t.Fatalf("rate: %+v", m)
	}
}

// TestHubLimitsAndStats checks the connections per address are bounded, and the metrics
// counters.
func TestHubLimitsAndStats(t *testing.T) {
	h, srv := testHub(t, Config{MaxConnsPerIP: 2})
	a := dial(t, srv, "k1")
	a.established()
	b := dial(t, srv, "k1")
	b.established()
	c := dial(t, srv, "k1")
	if m := c.read(); m.Event != "pusher:error" || !strings.Contains(m.Data, `"code":4100`) {
		t.Fatalf("third connection: %+v", m)
	}
	a.join(srv, "presence-ok", "uA")
	a.read()
	if code, _ := auth(t, srv, b.socket, "presence-non", "uB"); code != http.StatusForbidden {
		t.Fatalf("rejection: %d", code)
	}
	h.Publish("presence-ok", "client-x", "{}")
	a.read()
	s := h.Stats()
	if s.Conns != 2 || s.Channels != 1 || s.Accepted != 2 || s.Refused != 1 || s.Subscribed != 1 ||
		s.AuthRefused != 1 || s.Published != 1 {
		t.Fatalf("Stats = %+v", s)
	}
	// A closed connection gives its slot back to the address.
	_ = b.ws.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(3 * time.Second)
	for h.Stats().Conns != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	d := dial(t, srv, "k1")
	d.established()
}

// TestHubRelayRule: a client event the relay rule refuses reaches nobody and is counted; the
// next accepted one is relayed.
func TestHubRelayRule(t *testing.T) {
	h, srv := testHub(t, Config{OnClientEvent: func(ev ClientEvent) bool {
		return ev.UserID == "uA" && strings.Contains(ev.Data, `"ok"`)
	}})
	a := dial(t, srv, "k1")
	a.established()
	a.join(srv, "presence-ok", "uA")
	a.read()
	b := dial(t, srv, "k1")
	b.established()
	b.join(srv, "presence-ok", "uB")
	b.read()
	a.read() // arrival of B

	a.send(`{"event":"client-guildraid","channel":"presence-ok","data":{"refused":1}}`)
	a.send(`{"event":"client-guildraid","channel":"presence-ok","data":{"ok":1}}`)
	if m := b.read(); m.Event != "client-guildraid" || m.Data != `{"ok":1}` {
		t.Fatalf("B received %+v, want the accepted event only", m)
	}
	if s := h.Stats(); s.Dropped != 1 || s.Relayed != 1 {
		t.Fatalf("dropped %d, relayed %d, want 1 and 1", s.Dropped, s.Relayed)
	}
}
