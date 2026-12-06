// Package realtime is a Pusher-compatible real-time server, built into the game server
// (Go extension, guild raids, docs/guild-raids.md).
//
// The game client talks to Pusher through the pusher-java-client library (protocol 5 in the
// original APK, 7 in the Gradle client). The fixed client opens the WebSocket on the API host,
// path /app/<key>, instead of ws.pusherapp.com; it already authenticates on our server
// (/bf/pusher/pres-auth.php, PusherInterface::initializeCommon). This package serves the
// subset of the protocol the game needs:
//   - pusher:connection_established (socket id, activity timeout);
//   - pusher:subscribe of a presence-… channel, signed by the authentication address
//     (HMAC-SHA256 of "socket:channel:data", like Pusher);
//   - pusher_internal:subscription_succeeded, member_added, member_removed;
//   - relay of client-… events to the other members of the channel;
//   - pusher:ping and pusher:pong;
//   - events sent by the server (Publish), which the original client never emits
//     (map announcements, phase score).
//
// The data field of a message to the client is ALWAYS a JSON string: pusher-java converts it
// to String without checking (ChannelImpl.onMessage), an object would make it fail. The
// client, for its part, sends its events with an object (PrivateChannelImpl.trigger): the hub
// turns it back into a string before relaying it, like Pusher.
package realtime

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// AuthPath is the authentication address the client builds itself:
// "https://" + PHP_URL() + "/bf/pusher/pres-auth.php" (PusherInterface::initializeCommon).
const AuthPath = "/bf/pusher/pres-auth.php"

// AppPathPrefix is the start of the WebSocket path (PusherOptions.buildUrl:
// "%s://%s:%s/app/%s?client=java-client&protocol=…").
const AppPathPrefix = "/app/"

// Default limits (Config replaces them).
const (
	kActivityTimeout    = 120 * time.Second // announced to the client; it sends pusher:ping after this silence
	kMaxMessageBytes    = 10 << 10          // Pusher: 10 KiB per message
	kMaxChannelsPerConn = 4                 // the game holds only one
	kMaxMembersPerChan  = 100               // Pusher: 100 members per presence channel
	kMaxConns           = 2000              // simultaneous connections
	kMaxConnsPerIP      = 32                // per address (a family behind a router, a phone that reconnects)
	kClientEventsPerSec = 10                // Pusher: 10 client events per second and per connection
	kSendQueue          = 128               // pending messages per connection
	kWriteTimeout       = 10 * time.Second
	kMaxAuthBody        = 8 << 10
)

// AuthRequest is a subscription request received on AuthPath (the client's form:
// channel_name, socket_id, and the parameters BraveFrontierPusher adds: auth_key, user_id,
// user_name). user_id and user_name come from the client: they prove nothing.
type AuthRequest struct {
	SocketID string
	Channel  string
	UserID   string
	UserName string
	AuthKey  string
}

// Member is a member of a presence channel.
type Member struct {
	UserID string
	Info   json.RawMessage // user_info as signed
}

// ClientEvent is a client-… event received from a subscribed connection.
type ClientEvent struct {
	Channel string
	Event   string
	UserID  string // the sender's presence id (signed at subscription)
	Data    string // the data field, as a JSON string
}

// Config holds the hub settings.
type Config struct {
	// AppKey is the application key (/app/<key>), the one the login block gives to the client
	// (32k0ahkD). Public, as at Pusher.
	AppKey string
	// Secret is the HMAC key of the subscription signatures; empty: 32 random bytes.
	Secret []byte
	// Authorize decides on a subscription: the member's user_info data, or a rejection.
	// nil: everything is rejected.
	Authorize func(ctx context.Context, req AuthRequest) (info map[string]any, ok bool, err error)
	// OnClientEvent sees each client event before it is relayed; false: it is not relayed.
	// nil: everything is relayed.
	OnClientEvent func(ev ClientEvent) bool
	// OnMembership reports a member's arrival (joined) or departure.
	OnMembership func(channel, userID string, joined bool)
	Log          *slog.Logger

	// ClientIP returns the client address of a request (behind a trusted proxy, the one it
	// announces); nil: the address of the connection.
	ClientIP func(*http.Request) string
	// ChannelLabel returns the logged form of a channel (without its secret token); nil: as is.
	ChannelLabel func(string) string

	ActivityTimeout    time.Duration
	MaxConns           int
	MaxConnsPerIP      int
	MaxMembersPerChan  int
	ClientEventsPerSec int
}

// Hub holds the connections and the channels.
type Hub struct {
	cfg Config

	mu       sync.Mutex
	conns    map[string]*conn               // socket id -> connection
	perIP    map[string]int                 // address -> open connections
	channels map[string]map[*conn]*presence // channel -> subscribed connections
	closed   bool

	// Cumulative counters since startup (metrics).
	accepted, refused, subscribed, authRefused, relayed, dropped, published atomic.Uint64
}

// Stats is the state and the counters of the hub.
type Stats struct {
	Conns, Channels int
	// Connections accepted and rejected (key, capacity), successful subscriptions, rejected
	// subscription requests, relayed client events, client events the relay rule
	// (OnClientEvent) dropped, server messages sent.
	Accepted, Refused, Subscribed, AuthRefused, Relayed, Dropped, Published uint64
}

// presence is the signed identity of a connection in a channel.
type presence struct {
	userID string
	info   json.RawMessage
}

// New creates a hub.
func New(cfg Config) *Hub {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if len(cfg.Secret) == 0 {
		cfg.Secret = make([]byte, 32)
		_, _ = rand.Read(cfg.Secret)
	}
	if cfg.ActivityTimeout <= 0 {
		cfg.ActivityTimeout = kActivityTimeout
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = kMaxConns
	}
	if cfg.MaxMembersPerChan <= 0 {
		cfg.MaxMembersPerChan = kMaxMembersPerChan
	}
	if cfg.ClientEventsPerSec <= 0 {
		cfg.ClientEventsPerSec = kClientEventsPerSec
	}
	if cfg.MaxConnsPerIP <= 0 {
		cfg.MaxConnsPerIP = kMaxConnsPerIP
	}
	if cfg.ClientIP == nil {
		cfg.ClientIP = func(r *http.Request) string {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				return r.RemoteAddr
			}
			return host
		}
	}
	if cfg.ChannelLabel == nil {
		cfg.ChannelLabel = func(s string) string { return s }
	}
	return &Hub{cfg: cfg, conns: map[string]*conn{}, perIP: map[string]int{}, channels: map[string]map[*conn]*presence{}}
}

// AppKey returns the application key served.
func (h *Hub) AppKey() string { return h.cfg.AppKey }

// Match reports whether the path is the WebSocket one or the authentication one.
func (h *Hub) Match(path string) bool {
	return path == AuthPath || strings.HasPrefix(path, AppPathPrefix)
}

// ServeWeb serves the WebSocket (/app/<key>) or the authentication (AuthPath).
func (h *Hub) ServeWeb(w http.ResponseWriter, r *http.Request, path string) {
	if path == AuthPath {
		h.serveAuth(w, r)
		return
	}
	h.serveSocket(w, r, strings.TrimPrefix(path, AppPathPrefix))
}

// Close closes all the connections.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	all := make([]*conn, 0, len(h.conns))
	for _, c := range h.conns {
		all = append(all, c)
	}
	h.mu.Unlock()
	for _, c := range all {
		c.close(websocket.StatusGoingAway, "server shutdown")
	}
}

// Stats returns the open connections and channels, and the counters.
func (h *Hub) Stats() Stats {
	h.mu.Lock()
	s := Stats{Conns: len(h.conns), Channels: len(h.channels)}
	h.mu.Unlock()
	s.Accepted, s.Refused, s.Subscribed = h.accepted.Load(), h.refused.Load(), h.subscribed.Load()
	s.AuthRefused, s.Relayed, s.Published = h.authRefused.Load(), h.relayed.Load(), h.published.Load()
	s.Dropped = h.dropped.Load()
	return s
}

// Members returns the members of a channel (one per presence id), sorting by arrival not
// guaranteed.
func (h *Hub) Members(channel string) []Member {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	var out []Member
	for _, p := range h.channels[channel] {
		if !seen[p.userID] {
			seen[p.userID] = true
			out = append(out, Member{UserID: p.userID, Info: p.info})
		}
	}
	return out
}

// Publish sends a server event to all the connections of a channel. data is the content of
// the data field (sent as a JSON string). Returns the number of connections reached.
func (h *Hub) Publish(channel, event, data string) int {
	msg := encode(event, channel, data, "")
	h.mu.Lock()
	targets := make([]*conn, 0, len(h.channels[channel]))
	for c := range h.channels[channel] {
		targets = append(targets, c)
	}
	h.mu.Unlock()
	for _, c := range targets {
		c.enqueue(msg)
	}
	h.published.Add(uint64(len(targets)))
	return len(targets)
}

// ---------------------------------------------------------------------------------------
// Authentication

// sign returns Pusher's subscription signature, "key:hex(HMAC-SHA256(secret, string))".
func (h *Hub) sign(socketID, channel, channelData string) string {
	m := hmac.New(sha256.New, h.cfg.Secret)
	m.Write([]byte(socketID + ":" + channel + ":" + channelData))
	return h.cfg.AppKey + ":" + hex.EncodeToString(m.Sum(nil))
}

// validSocketID checks "digits.digits", the form of Pusher's socket ids.
func validSocketID(s string) bool {
	a, b, ok := strings.Cut(s, ".")
	return ok && len(s) <= 41 && allDigits(a) && allDigits(b)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// serveAuth handles the POST of HttpAuthorizer's form; the response {"auth", "channel_data"}
// that the client puts in its pusher:subscribe.
func (h *Hub) serveAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, kMaxAuthBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req := AuthRequest{SocketID: r.PostForm.Get("socket_id"), Channel: r.PostForm.Get("channel_name"),
		UserID: r.PostForm.Get("user_id"), UserName: r.PostForm.Get("user_name"), AuthKey: r.PostForm.Get("auth_key")}
	if !validSocketID(req.SocketID) || !strings.HasPrefix(req.Channel, "presence-") || req.UserID == "" ||
		len(req.Channel) > 164 || len(req.UserID) > 64 || len(req.UserName) > 128 {
		h.authRefused.Add(1)
		h.cfg.Log.Warn("realtime: subscription request rejected (shape)", "channel", h.cfg.ChannelLabel(shorten(req.Channel)), "socket", req.SocketID)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// The socket must be open: a signature is valid only for it.
	h.mu.Lock()
	_, live := h.conns[req.SocketID]
	h.mu.Unlock()
	if !live {
		h.authRefused.Add(1)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var info map[string]any
	ok := false
	if h.cfg.Authorize != nil {
		var err error
		if info, ok, err = h.cfg.Authorize(r.Context(), req); err != nil {
			h.cfg.Log.Error("realtime: autorisation", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	if !ok {
		h.authRefused.Add(1)
		h.cfg.Log.Warn("realtime: subscription rejected", "channel", h.cfg.ChannelLabel(shorten(req.Channel)), "player", req.UserID)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if info == nil {
		info = map[string]any{}
	}
	cd, err := json.Marshal(struct {
		UserID   string         `json:"user_id"`
		UserInfo map[string]any `json:"user_info"`
	}{req.UserID, info})
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	body, _ := json.Marshal(map[string]string{"auth": h.sign(req.SocketID, req.Channel, string(cd)),
		"channel_data": string(cd)})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// ---------------------------------------------------------------------------------------
// Connections

type conn struct {
	hub  *Hub
	id   string
	ip   string
	ws   *websocket.Conn
	send chan []byte
	done chan struct{}
	once sync.Once

	// Read and written by the read loop only.
	subs       map[string]bool
	tokens     float64
	lastRefill time.Time
}

func newSocketID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return strconv.FormatUint(uint64(binary.BigEndian.Uint32(b[:4])%1_000_000_000), 10) + "." +
		strconv.FormatUint(uint64(binary.BigEndian.Uint32(b[4:])%1_000_000_000), 10)
}

func (h *Hub) serveSocket(w http.ResponseWriter, r *http.Request, key string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// The read deadline of the HTTP request (ReadTimeout) would stay on the hijacked
	// connection: it is lifted, the read loop sets its own.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	// The origin is not checked: no cookie or ambient secret opens the WebSocket; only
	// the signed subscription gives access to a channel.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.cfg.Log.Warn("realtime: WebSocket handshake", "error", err)
		return
	}
	ws.SetReadLimit(kMaxMessageBytes)
	c := &conn{hub: h, id: newSocketID(), ip: h.cfg.ClientIP(r), ws: ws, send: make(chan []byte, kSendQueue),
		done: make(chan struct{}), subs: map[string]bool{}, tokens: float64(h.cfg.ClientEventsPerSec), lastRefill: time.Now()}

	ctx := context.Background()
	if key != h.cfg.AppKey {
		// Pusher: 4001, "application does not exist".
		h.refused.Add(1)
		_ = ws.Write(ctx, websocket.MessageText, encode("pusher:error", "", errorData("App key "+shorten(key)+" not in this cluster", 4001), ""))
		_ = ws.Close(4001, "app key")
		return
	}
	h.mu.Lock()
	if h.closed || len(h.conns) >= h.cfg.MaxConns || h.perIP[c.ip] >= h.cfg.MaxConnsPerIP {
		h.mu.Unlock()
		h.refused.Add(1)
		h.cfg.Log.Warn("realtime: connection rejected (capacity)", "ip", c.ip)
		_ = ws.Write(ctx, websocket.MessageText, encode("pusher:error", "", errorData("Over capacity", 4100), ""))
		_ = ws.Close(4100, "over capacity")
		return
	}
	h.conns[c.id] = c
	h.perIP[c.ip]++
	h.mu.Unlock()
	h.accepted.Add(1)

	go c.writeLoop()
	data, _ := json.Marshal(map[string]any{"socket_id": c.id, "activity_timeout": int(h.cfg.ActivityTimeout / time.Second)})
	c.enqueue(encode("pusher:connection_established", "", string(data), ""))
	c.readLoop()
	c.close(websocket.StatusNormalClosure, "")
	h.drop(c)
}

func (c *conn) enqueue(msg []byte) {
	select {
	case <-c.done:
	case c.send <- msg:
	default:
		// Client too slow: it will reconnect (pusher-java retries every 5 s).
		c.hub.cfg.Log.Warn("realtime: send queue full, connection closed", "socket", c.id)
		go c.close(websocket.StatusPolicyViolation, "slow consumer")
	}
}

func (c *conn) close(code websocket.StatusCode, reason string) {
	c.once.Do(func() {
		close(c.done)
		_ = c.ws.Close(code, reason)
	})
}

func (c *conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case msg := <-c.send:
			ctx, cancel := context.WithTimeout(context.Background(), kWriteTimeout)
			err := c.ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.close(websocket.StatusGoingAway, "write")
				return
			}
		}
	}
}

// frame is a message of the Pusher protocol.
type frame struct {
	Event   string          `json:"event"`
	Channel string          `json:"channel,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (c *conn) readLoop() {
	h := c.hub
	for {
		// The client stays silent at most activity_timeout, then sends pusher:ping; it waits
		// 30 s for the response (pongTimeout). Beyond twice that, the connection is dead.
		ctx, cancel := context.WithTimeout(context.Background(), 2*h.cfg.ActivityTimeout)
		typ, msg, err := c.ws.Read(ctx)
		cancel()
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var f frame
		if json.Unmarshal(msg, &f) != nil {
			c.enqueue(encode("pusher:error", "", errorData("Invalid JSON", 4200), ""))
			continue
		}
		switch {
		case f.Event == "pusher:ping":
			c.enqueue(encode("pusher:pong", "", "{}", ""))
		case f.Event == "pusher:subscribe":
			c.subscribe(f.Data)
		case f.Event == "pusher:unsubscribe":
			var d struct {
				Channel string `json:"channel"`
			}
			if unmarshalData(f.Data, &d) == nil && c.subs[d.Channel] {
				delete(c.subs, d.Channel)
				h.leave(c, d.Channel)
			}
		case strings.HasPrefix(f.Event, "client-"):
			c.clientEvent(f)
		}
	}
}

// unmarshalData: data is an object (protocol 7 and pusher-java) or a JSON string.
func unmarshalData(raw json.RawMessage, v any) error {
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
		return json.Unmarshal([]byte(s), v)
	}
	return json.Unmarshal(raw, v)
}

// dataString returns the data field as a string (an object is rewritten as is, compact).
func dataString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", true
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	return string(raw), json.Valid(raw)
}

func (c *conn) subscribe(raw json.RawMessage) {
	h := c.hub
	var d struct {
		Channel     string `json:"channel"`
		Auth        string `json:"auth"`
		ChannelData string `json:"channel_data"`
	}
	if unmarshalData(raw, &d) != nil || !strings.HasPrefix(d.Channel, "presence-") {
		c.enqueue(encode("pusher:error", "", errorData("Only presence channels are served", 4009), ""))
		return
	}
	if !hmac.Equal([]byte(d.Auth), []byte(h.sign(c.id, d.Channel, d.ChannelData))) {
		c.enqueue(encode("pusher:error", d.Channel, errorData("Invalid signature", 4009), ""))
		return
	}
	var cd struct {
		UserID   json.RawMessage `json:"user_id"`
		UserInfo json.RawMessage `json:"user_info"`
	}
	if json.Unmarshal([]byte(d.ChannelData), &cd) != nil {
		c.enqueue(encode("pusher:error", d.Channel, errorData("Invalid channel_data", 4009), ""))
		return
	}
	var userID string
	if json.Unmarshal(cd.UserID, &userID) != nil || userID == "" {
		c.enqueue(encode("pusher:error", d.Channel, errorData("Invalid user_id", 4009), ""))
		return
	}
	if len(cd.UserInfo) == 0 {
		cd.UserInfo = json.RawMessage("{}")
	}
	if c.subs[d.Channel] {
		return
	}
	if len(c.subs) >= kMaxChannelsPerConn {
		c.enqueue(encode("pusher:error", d.Channel, errorData("Too many channels", 4301), ""))
		return
	}

	h.mu.Lock()
	members := h.channels[d.Channel]
	if members == nil {
		members = map[*conn]*presence{}
		h.channels[d.Channel] = members
	}
	ids := map[string]json.RawMessage{}
	for _, p := range members {
		ids[p.userID] = p.info
	}
	_, already := ids[userID]
	if !already && len(ids) >= h.cfg.MaxMembersPerChan {
		h.mu.Unlock()
		c.enqueue(encode("pusher:error", d.Channel, errorData("Channel full", 4100), ""))
		return
	}
	members[c] = &presence{userID: userID, info: cd.UserInfo}
	ids[userID] = cd.UserInfo
	var others []*conn
	if !already {
		for o := range members {
			if o != c {
				others = append(others, o)
			}
		}
	}
	h.mu.Unlock()
	c.subs[d.Channel] = true
	h.subscribed.Add(1)
	h.cfg.Log.Info("realtime: subscription", "channel", h.cfg.ChannelLabel(d.Channel), "player", userID, "members", len(ids))

	order := make([]string, 0, len(ids))
	for id := range ids {
		order = append(order, id)
	}
	slices.Sort(order)
	hash := make(map[string]json.RawMessage, len(ids))
	for id, info := range ids {
		hash[id] = info
	}
	pres, _ := json.Marshal(map[string]any{"presence": map[string]any{"ids": order, "hash": hash, "count": len(order)}})
	c.enqueue(encode("pusher_internal:subscription_succeeded", d.Channel, string(pres), ""))
	if !already {
		added, _ := json.Marshal(map[string]any{"user_id": userID, "user_info": cd.UserInfo})
		msg := encode("pusher_internal:member_added", d.Channel, string(added), "")
		for _, o := range others {
			o.enqueue(msg)
		}
		if h.cfg.OnMembership != nil {
			h.cfg.OnMembership(d.Channel, userID, true)
		}
	}
}

func (c *conn) clientEvent(f frame) {
	h := c.hub
	if !c.subs[f.Channel] {
		c.enqueue(encode("pusher:error", f.Channel, errorData("Client event rejected: not subscribed", 4301), ""))
		return
	}
	// Token bucket: ClientEventsPerSec per second, as many in reserve.
	now := time.Now()
	rate := float64(h.cfg.ClientEventsPerSec)
	c.tokens = min(rate, c.tokens+now.Sub(c.lastRefill).Seconds()*rate)
	c.lastRefill = now
	if c.tokens < 1 {
		c.enqueue(encode("pusher:error", f.Channel, errorData("Client event rejected due to rate limit", 4301), ""))
		return
	}
	c.tokens--
	data, ok := dataString(f.Data)
	if !ok || len(f.Event) > 200 {
		return
	}
	h.mu.Lock()
	members := h.channels[f.Channel]
	self := members[c]
	var others []*conn
	for o := range members {
		if o != c {
			others = append(others, o)
		}
	}
	h.mu.Unlock()
	if self == nil {
		return
	}
	if h.cfg.OnClientEvent != nil && !h.cfg.OnClientEvent(ClientEvent{Channel: f.Channel, Event: f.Event, UserID: self.userID, Data: data}) {
		// Counted, and logged at debug level only (a client chooses how many it sends), never
		// with its content.
		h.dropped.Add(1)
		h.cfg.Log.Debug("realtime: client event not relayed", "channel", h.cfg.ChannelLabel(f.Channel), "player", self.userID, "bytes", len(data))
		return
	}
	msg := encode(f.Event, f.Channel, data, self.userID)
	for _, o := range others {
		o.enqueue(msg)
	}
	h.relayed.Add(1)
}

// leave makes the connection leave a channel; member_removed if it was that member's last.
func (h *Hub) leave(c *conn, channel string) {
	h.mu.Lock()
	members := h.channels[channel]
	p := members[c]
	if p == nil {
		h.mu.Unlock()
		return
	}
	delete(members, c)
	still := false
	for _, o := range members {
		if o.userID == p.userID {
			still = true
			break
		}
	}
	others := make([]*conn, 0, len(members))
	for o := range members {
		others = append(others, o)
	}
	if len(members) == 0 {
		delete(h.channels, channel)
	}
	h.mu.Unlock()
	if still {
		return
	}
	removed, _ := json.Marshal(map[string]string{"user_id": p.userID})
	msg := encode("pusher_internal:member_removed", channel, string(removed), "")
	for _, o := range others {
		o.enqueue(msg)
	}
	if h.cfg.OnMembership != nil {
		h.cfg.OnMembership(channel, p.userID, false)
	}
}

func (h *Hub) drop(c *conn) {
	for ch := range c.subs {
		h.leave(c, ch)
	}
	h.mu.Lock()
	delete(h.conns, c.id)
	if h.perIP[c.ip]--; h.perIP[c.ip] <= 0 {
		delete(h.perIP, c.ip)
	}
	h.mu.Unlock()
}

// encode builds a message to the client; data goes as a JSON string. userID: that of the
// sender of a client event on a presence channel (protocol 7).
func encode(event, channel, data, userID string) []byte {
	b, _ := json.Marshal(struct {
		Event   string `json:"event"`
		Channel string `json:"channel,omitempty"`
		Data    string `json:"data"`
		UserID  string `json:"user_id,omitempty"`
	}{event, channel, data, userID})
	return b
}

func errorData(message string, code int) string {
	b, _ := json.Marshal(map[string]any{"message": message, "code": code})
	return string(b)
}

func shorten(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}
