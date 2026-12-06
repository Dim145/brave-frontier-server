package push

// Notify and Broadcast: the API of the hook points (§ 3.9 of the study). Each message goes
// through three filters before the queue: the player's mask (Android channel disabled), the
// player in game (a request served less than 2 minutes ago), the limit per player and per hour
// (except the server category, decision D3).

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"bfserver/internal/db"
)

// Text is the title and body of a notification in one language.
type Text struct {
	Title string
	Body  string
}

// Notification is a message to send.
type Notification struct {
	Category Category
	// Texts: per game language (en, fr, es…); "en" is used when the player's language is missing
	// (decision D6). Title and Body, if given, stand in for "en".
	Texts map[string]Text
	Title string
	Body  string
	// Tag: the same tag replaces the previous notification on the device.
	Tag string
	// Urgent: Urgency high (raid battle); normal otherwise.
	Urgent bool
	// Force: test send from the admin, without the "in game" and "per hour" filters.
	Force bool
}

// text returns the text in the language lang, otherwise English.
func (n Notification) text(lang string) Text {
	if t, ok := n.Texts[lang]; ok && t.Body != "" {
		return t
	}
	if t, ok := n.Texts["en"]; ok && t.Body != "" {
		return t
	}
	return Text{Title: n.Title, Body: n.Body}
}

// payload returns the short JSON read by a client of contract contract (v, c, t, b, g), under
// MaxPlaintext bytes. Contract 1: "v":1 and the contract 1 words of the category and of the tag
// (contract.go), the bytes those clients always received; contract 2: "v":2 and the Go names.
func payload(contract int, c Category, t Text, tag string) []byte {
	if contract != Contract1 {
		contract = Contract2
	}
	for {
		b, _ := json.Marshal(map[string]any{"v": contract, "c": wireCategory(contract, c), "t": t.Title, "b": t.Body,
			"g": wireTag(contract, tag)})
		if len(b) <= MaxPlaintext || t.Body == "" {
			return b
		}
		// Cut the body on a character boundary.
		cut := len(t.Body) - (len(b) - MaxPlaintext) - 4
		if cut < 0 {
			cut = 0
		}
		for cut > 0 && !utf8.RuneStart(t.Body[cut]) {
			cut--
		}
		t.Body = t.Body[:cut] + "…"
	}
}

// Results counted per category.
const (
	resultOK       = "ok"
	resultFailed   = "failed"
	resultGone     = "unsubscribed"
	resultFiltered = "filtered" // category disabled by the player
	resultInGame   = "in_game"  // player in game
	resultLimited  = "limited"  // hourly limit
	resultQueued   = "queued"   // queued
	resultNoReg    = "not_registered"
)

// Results lists the tracked results, in display order.
var Results = []string{resultQueued, resultOK, resultFailed, resultGone, resultFiltered, resultInGame, resultLimited, resultNoReg}

type stats struct {
	mu sync.Mutex
	m  map[Category]map[string]*atomic.Int64
}

func newStats() *stats { return &stats{m: map[Category]map[string]*atomic.Int64{}} }

func (s *stats) add(c Category, result string) {
	s.mu.Lock()
	byRes := s.m[c]
	if byRes == nil {
		byRes = map[string]*atomic.Int64{}
		s.m[c] = byRes
	}
	n := byRes[result]
	if n == nil {
		n = &atomic.Int64{}
		byRes[result] = n
	}
	s.mu.Unlock()
	n.Add(1)
}

// Stats returns the counters since startup, per category then per result.
func (s *Service) Stats() map[Category]map[string]int64 {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	out := map[Category]map[string]int64{}
	for c, byRes := range s.stats.m {
		out[c] = map[string]int64{}
		for r, n := range byRes {
			out[c][r] = n.Load()
		}
	}
	return out
}

// Total returns one result, all categories combined.
func (s *Service) Total(result string) int64 {
	var n int64
	for _, byRes := range s.Stats() {
		n += byRes[result]
	}
	return n
}

// Sent, Failed and Filtered are the totals the metrics publish: accepted by ntfy, failed, held
// back (category disabled, player in game, hourly limit).
func (s *Service) Sent() int64   { return s.Total(resultOK) }
func (s *Service) Failed() int64 { return s.Total(resultFailed) }
func (s *Service) Filtered() int64 {
	return s.Total(resultFiltered) + s.Total(resultInGame) + s.Total(resultLimited)
}

// allowHourly applies the limit per player and per hour, counted when queuing.
func (s *Service) allowHourly(userID string, now int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	recent := s.hourly[userID][:0]
	for _, t := range s.hourly[userID] {
		if now-t < 3600 {
			recent = append(recent, t)
		}
	}
	if len(recent) >= s.cfg.PlayerHourly {
		s.hourly[userID] = recent
		return false
	}
	s.hourly[userID] = append(recent, now)
	// Bounds the table: a player with no send for an hour leaves it.
	if len(s.hourly) > 4096 {
		for id, ts := range s.hourly {
			if len(ts) == 0 || now-ts[len(ts)-1] >= 3600 {
				delete(s.hourly, id)
			}
		}
	}
	return true
}

func (s *Service) language(ctx context.Context, userID string) string {
	res, err := s.db.Exec(ctx, "SELECT lang FROM player_languages WHERE user_id=$1;", userID)
	if err != nil || res.Empty() {
		return "en"
	}
	return res.At(0).String("lang")
}

// Report is what a send gave, player by player (for the admin).
type Report map[string]int

// Notify queues a notification for each of the players; encrypts it for each device. Database
// errors are logged and counted as "failed".
func (s *Service) Notify(ctx context.Context, userIDs []string, n Notification) Report {
	rep := Report{}
	n.Category = n.Category.Canonical() // a contract 1 word (admin form, MCP call) is its category
	bit := n.Category.Bit()
	if bit == 0 {
		s.log.Error("push: unknown category", "category", string(n.Category))
		return rep
	}
	now := s.now().Unix()
	seen := map[string]bool{}
	for _, id := range userIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		res := s.enqueue(ctx, id, n, bit, now)
		s.stats.add(n.Category, res)
		rep[res]++
	}
	return rep
}

func (s *Service) enqueue(ctx context.Context, userID string, n Notification, bit int, now int64) string {
	ep, err := Get(ctx, s.db, userID)
	if err != nil {
		s.log.Warn("push: reading the registration", "player", userID, "error", err.Error())
		return resultFailed
	}
	if ep == nil {
		return resultNoReg
	}
	if ep.Categories&bit == 0 {
		return resultFiltered
	}
	if !n.Force && n.Category != Server && isInGame(userID) {
		return resultInGame
	}
	if !n.Force && n.Category != Server && !s.allowHourly(userID, now) {
		return resultLimited
	}
	pub, err1 := decodeB64(ep.P256dh)
	auth, err2 := decodeB64(ep.Auth)
	if err1 != nil || err2 != nil {
		return resultFailed
	}
	body, err := encrypt(payload(ep.Contract, n.Category, n.text(s.language(ctx, userID)), n.Tag), pub, auth, nil, nil)
	if err != nil {
		s.log.Warn("push: encryption", "player", userID, "error", err.Error())
		return resultFailed
	}
	urgency := "normal"
	if n.Urgent {
		urgency = "high"
	}
	s.queue.push(job{userID: userID, endpoint: ep.Endpoint, target: ep.Target(), body: body,
		ttl: n.Category.TTL(), urgency: urgency, category: n.Category})
	return resultQueued
}

// Broadcast runs Notify for all the registered players.
func (s *Service) Broadcast(ctx context.Context, n Notification) Report {
	rows, err := List(ctx, s.db)
	if err != nil {
		s.log.Warn("push: list of registered players", "error", err.Error())
		return Report{}
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.UserID)
	}
	return s.Notify(ctx, ids, n)
}

// Notify runs Service.Notify on the current module, in a separate goroutine; without a module,
// nothing. The hook points often call it from a game transaction: the database has only one
// connection, a read made from the same goroutine would wait forever.
func Notify(_ context.Context, userIDs []string, n Notification) {
	s := Current()
	if s == nil || len(userIDs) == 0 {
		return
	}
	ids := append([]string(nil), userIDs...)
	go s.Notify(context.Background(), ids, n)
}

// Broadcast runs Service.Broadcast on the current module, in a separate goroutine; without a
// module, nothing.
func Broadcast(_ context.Context, n Notification) {
	if s := Current(); s != nil {
		go s.Broadcast(context.Background(), n)
	}
}

// Async runs fn(s) in a separate goroutine if the module is active (database reads made by a
// hook point, outside its transaction).
func Async(fn func(ctx context.Context, s *Service)) {
	if s := Current(); s != nil {
		go fn(context.Background(), s)
	}
}

// DB returns the module's database.
func (s *Service) DB() db.Database { return s.db }
