// Package audit keeps the audit log of the admin (Go extension, docs/web.md): the
// admin_audit_log table, append-only, plus one slog line per entry for log collectors (the
// "admin: write" line of the JSON API remains its own).
//
// Who (account, address), what (action, target), before and after as JSON (64 KiB at most),
// the result. Never a password, a token or a digest: the sensitive keys of the before and
// after values are masked (Redact), and callers only put displayable data in them.
//
// A write happens in the caller's transaction when it has one (Write takes a db.Database:
// *db.DB or *db.Tx): the audit line and the change succeed or fail together.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"bfserver/internal/db"
)

// Actors (actor_kind).
const (
	ActorAdmin  = "admin"  // an account of the web interface
	ActorToken  = "token"  // the token JSON API (BF_ADMIN_TOKEN)
	ActorCLI    = "cli"    // a command run in the container
	ActorSystem = "system" // the server itself (startup, scheduled tasks)
	ActorPlayer = "player" // a player, through the game or its pages (shop purchases, batch B1)
	ActorMCP    = "mcp"    // a key of the admin MCP server (batch 131); name: "mcp:<key name>"
)

// Results (result).
const (
	ResultOK      = "ok"
	ResultRefused = "refused"
	ResultError   = "error"
)

// MaxJSON is the maximum size of the before_json and after_json columns.
const MaxJSON = 64 << 10

// Limits of the free-text columns (address, name, summary, error).
const (
	maxShort   = 128
	maxSummary = 1024
	maxError   = 2048
)

// Entry is an entry to write.
type Entry struct {
	ActorKind  string // ActorAdmin, ActorToken, ActorCLI, ActorSystem, ActorPlayer
	ActorID    string // account id, token hash, player id…
	ActorName  string // displayed username
	IP         string
	Action     string // domain.verb, for example accounts.create
	TargetKind string // account, session, player, file…
	TargetID   string
	Result     string // ResultOK, ResultRefused, ResultError
	Summary    string // readable sentence
	Before     any    // state before, as JSON (nil: nothing)
	After      any    // state after, as JSON (nil: nothing)
	Error      string // reason for a rejection or an error
}

// Record is a row that was read.
type Record struct {
	ID         int64
	CreatedAt  int64
	ActorKind  string
	ActorID    string
	ActorName  string
	IP         string
	Action     string
	TargetKind string
	TargetID   string
	Result     string
	Summary    string
	BeforeJSON string
	AfterJSON  string
	Error      string
}

var (
	logger atomic.Pointer[slog.Logger]
	clock  atomic.Pointer[func() time.Time]
)

// SetLogger sets the logger of the audit lines (nil: slog.Default()).
func SetLogger(l *slog.Logger) { logger.Store(l) }

// SetClock sets the clock of the entries (tests); nil: time.Now.
func SetClock(now func() time.Time) {
	if now == nil {
		clock.Store(nil)
		return
	}
	clock.Store(&now)
}

func log() *slog.Logger {
	if l := logger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

func now() int64 {
	if c := clock.Load(); c != nil {
		return (*c)().Unix()
	}
	return time.Now().Unix()
}

// sensitiveKeys are key fragments whose value never enters the log.
var sensitiveKeys = []string{"password", "mot_de_passe", "motdepasse", "token", "jeton", "hash",
	"condense", "secret", "csrf", "cookie", "totp"}

// IsSensitiveKey reports whether the key designates a secret (password, token, digest…).
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	for _, s := range sensitiveKeys {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

// Redact returns a copy of v where the values of sensitive keys (IsSensitiveKey) are
// replaced by "***". Structs go through their JSON form.
func Redact(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if IsSensitiveKey(k) {
				out[k] = "***"
			} else {
				out[k] = Redact(val)
			}
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if IsSensitiveKey(k) {
				out[k] = "***"
			} else {
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = Redact(val)
		}
		return out
	case string, bool, int, int32, int64, uint32, uint64, float64:
		return x
	default:
		// Struct or named type: go through JSON, then mask.
		b, err := json.Marshal(x)
		if err != nil {
			return nil
		}
		var generic any
		if json.Unmarshal(b, &generic) != nil {
			return nil
		}
		return Redact(generic)
	}
}

// encode returns v masked, as compact JSON; "" for nil; a truncation mark beyond MaxJSON.
func encode(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(Redact(v))
	if err != nil || string(b) == "null" {
		return ""
	}
	if len(b) > MaxJSON {
		return `{"truncated":true,"size":` + strconv.Itoa(len(b)) + `}`
	}
	return string(b)
}

// clip returns the text without control characters (except line breaks if multiline), as
// valid UTF-8, cut at n bytes.
func clip(s string, n int, multiline bool) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r == '\n' && multiline {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// Write appends an entry and returns its id. d is the caller's database or transaction.
// The slog line is written even if the insertion fails (the error is returned).
func Write(ctx context.Context, d db.Database, e Entry) (int64, error) {
	if e.Result == "" {
		e.Result = ResultOK
	}
	e.ActorKind = clip(e.ActorKind, 16, false)
	e.ActorID = clip(e.ActorID, maxShort, false)
	e.ActorName = clip(e.ActorName, maxShort, false)
	e.IP = clip(e.IP, maxShort, false)
	e.Action = clip(e.Action, maxShort, false)
	e.TargetKind = clip(e.TargetKind, maxShort, false)
	e.TargetID = clip(e.TargetID, maxShort, false)
	e.Result = clip(e.Result, 16, false)
	e.Summary = clip(e.Summary, maxSummary, true)
	e.Error = clip(e.Error, maxError, true)
	before, after := encode(e.Before), encode(e.After)

	level := slog.LevelInfo
	if e.Result != ResultOK {
		level = slog.LevelWarn
	}
	log().Log(ctx, level, "audit", "actor", e.ActorKind+":"+e.ActorName, "ip", e.IP,
		"action", e.Action, "target", e.TargetKind+":"+e.TargetID, "result", e.Result,
		"summary", e.Summary, "error", e.Error)

	res, err := d.Exec(ctx,
		"INSERT INTO admin_audit_log(created_at, actor_kind, actor_id, actor_name, ip, action,"+
			" target_kind, target_id, result, summary, before_json, after_json, error)"+
			" VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13);",
		now(), e.ActorKind, e.ActorID, e.ActorName, e.IP, e.Action, e.TargetKind, e.TargetID,
		e.Result, e.Summary, before, after, e.Error)
	if err != nil {
		log().Error("audit: write failed", "action", e.Action, "error", err)
		return 0, err
	}
	return res.InsertID(), nil
}

// Filter holds the criteria of a read. An empty field (or 0) does not filter.
type Filter struct {
	Actor      string // exact actor_name
	Action     string // exact action, or its domain ("accounts": accounts.*)
	TargetKind string
	TargetID   string
	Result     string
	From       int64 // created_at >= From
	To         int64 // created_at < To (0: unbounded)
	Limit      int   // 50 by default, 10,000 at most
	Offset     int
}

func (f Filter) limit() int {
	switch {
	case f.Limit <= 0:
		return 50
	case f.Limit > 10000:
		return 10000
	}
	return f.Limit
}

// actionPrefix returns the LIKE pattern of an action's domain ("accounts" -> "accounts.%").
func (f Filter) actionPrefix() string {
	if f.Action == "" {
		return ""
	}
	return f.Action + ".%"
}

const recordColumns = "id, created_at, actor_kind, actor_id, actor_name, ip, action, target_kind, target_id," +
	" result, summary, before_json, after_json, error"

func readRecords(res db.Result) (out []Record, err error) {
	defer db.Recover(&err)
	for _, row := range res.Rows() {
		out = append(out, Record{
			ID:         row.Int64("id"),
			CreatedAt:  row.Int64("created_at"),
			ActorKind:  row.String("actor_kind"),
			ActorID:    row.String("actor_id"),
			ActorName:  row.String("actor_name"),
			IP:         row.String("ip"),
			Action:     row.String("action"),
			TargetKind: row.String("target_kind"),
			TargetID:   row.String("target_id"),
			Result:     row.String("result"),
			Summary:    row.String("summary"),
			BeforeJSON: row.String("before_json"),
			AfterJSON:  row.String("after_json"),
			Error:      row.String("error"),
		})
	}
	return out, nil
}

// List returns the entries matching the filter, from the most recent to the oldest.
func List(ctx context.Context, d db.Database, f Filter) ([]Record, error) {
	res, err := d.Exec(ctx,
		"SELECT "+recordColumns+" FROM admin_audit_log"+
			" WHERE ($1 = '' OR actor_name = $1) AND ($2 = '' OR action = $2 OR action LIKE $3)"+
			" AND ($4 = '' OR target_kind = $4) AND ($5 = '' OR target_id = $5) AND ($6 = '' OR result = $6)"+
			" AND created_at >= $7 AND ($8 = 0 OR created_at < $8)"+
			" ORDER BY id DESC LIMIT $9 OFFSET $10;",
		f.Actor, f.Action, f.actionPrefix(), f.TargetKind, f.TargetID, f.Result, f.From, f.To,
		int64(f.limit()), int64(max(f.Offset, 0)))
	if err != nil {
		return nil, err
	}
	return readRecords(res)
}

// Count returns the number of entries matching the filter (Limit and Offset ignored).
func Count(ctx context.Context, d db.Database, f Filter) (n int64, err error) {
	defer db.Recover(&err)
	res, err := d.Exec(ctx,
		"SELECT COUNT(*) AS n FROM admin_audit_log"+
			" WHERE ($1 = '' OR actor_name = $1) AND ($2 = '' OR action = $2 OR action LIKE $3)"+
			" AND ($4 = '' OR target_kind = $4) AND ($5 = '' OR target_id = $5) AND ($6 = '' OR result = $6)"+
			" AND created_at >= $7 AND ($8 = 0 OR created_at < $8);",
		f.Actor, f.Action, f.actionPrefix(), f.TargetKind, f.TargetID, f.Result, f.From, f.To)
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// Get returns an entry, nil if it does not exist.
func Get(ctx context.Context, d db.Database, id int64) (*Record, error) {
	res, err := d.Exec(ctx, "SELECT "+recordColumns+" FROM admin_audit_log WHERE id = $1;", id)
	if err != nil {
		return nil, err
	}
	recs, err := readRecords(res)
	if err != nil || len(recs) == 0 {
		return nil, err
	}
	return &recs[0], nil
}

// Purge deletes the entries older than before (Unix seconds) and returns their number.
// The caller audits the purge itself (action audit.purge), afterwards.
func Purge(ctx context.Context, d db.Database, before int64) (int64, error) {
	res, err := d.Exec(ctx, "DELETE FROM admin_audit_log WHERE created_at < $1;", before)
	if err != nil {
		return 0, err
	}
	return res.AffectedRows(), nil
}
