package handlers

// Helpers shared by the handlers of the sub-packages: the database (theDb()), the log,
// reading and writing packets, the try/catch of internal/db panics.

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// requestHostKey is the context key of WithRequestHost.
type requestHostKey struct{}

// WithRequestHost is a Go extension (accounts, docs/accounts.md): the context of a game request
// with the Host header of its HTTP request. The address of the Account page uses it when
// neither BF_WEB_BASE_URL nor BF_PUBLIC_HOST gives it, as /dls announces the host requested
// by each client.
func WithRequestHost(ctx context.Context, host string) context.Context {
	return context.WithValue(ctx, requestHostKey{}, host)
}

// RequestHost returns the Host header of the current game request, "" outside HTTP (tests).
func RequestHost(ctx context.Context) string {
	host, _ := ctx.Value(requestHostKey{}).(string)
	return host
}

// requestLanguageKey is the context key of WithRequestLanguage.
type requestLanguageKey struct{}

// WithRequestLanguage is a Go extension (multilingual, batch B4, docs/intended-deviations.md X14):
// the context of a game request with its Accept-Language header: the client writes its game
// language there (GameScene::accessPhp, AsyncHttpConnector::start).
func WithRequestLanguage(ctx context.Context, acceptLanguage string) context.Context {
	return context.WithValue(ctx, requestLanguageKey{}, acceptLanguage)
}

// RequestLanguage returns the Accept-Language header of the current game request, as is; ""
// outside HTTP (tests) or without a header.
func RequestLanguage(ctx context.Context) string {
	l, _ := ctx.Value(requestLanguageKey{}).(string)
	return l
}

var (
	theDb  atomic.Pointer[db.DB]
	logger atomic.Pointer[slog.Logger]
)

// SetDb sets the database that TheDb returns; set by the server at startup (or by a test).
func SetDb(d *db.DB) { theDb.Store(d) }

// TheDb is theDb() (utils/Macros.hpp), the server's SQLite client.
func TheDb() *db.DB { return theDb.Load() }

// Redacted returns the body of a request as a handler may log it, with the session token
// (iN7buP1i), the transfer code and the transfer password replaced by "<redacted>"
// (util.SecretKeys), like the dispatcher's dumps.
//
// Intended deviation (E1): the C++ logs the raw body (LOG_INFO << "X: " << json) in about
// forty handlers; the token, the only secret of a game request, could therefore be read in
// the server log. See docs/intended-deviations.md.
//
// Review 127 (1-08, 4-08): below the debug level, without the list of MST versions
// (KeC10fuL, ~9 KiB attached to almost every request) and cut at kMaxLoggedBody bytes.
// Whole, the body made ~9.6 KiB of log per game request, and up to 1 MiB per forged
// request, before any identity check. At the debug level (BF_LOG_LEVEL=debug), it stays
// whole.
func Redacted(json string) string {
	red := util.RedactJSONStrings(json, nil)
	if Logger().Enabled(context.Background(), slog.LevelDebug) {
		return red
	}
	red = elideMember(red, `"KeC10fuL"`)
	if len(red) <= kMaxLoggedBody {
		return red
	}
	n := kMaxLoggedBody
	for n > 0 && !utf8.RuneStart(red[n]) {
		n--
	}
	return red[:n] + "…(" + strconv.Itoa(len(json)) + " bytes)"
}

// kMaxLoggedBody is the length of a logged request body below the debug level.
const kMaxLoggedBody = 1024

// elideMember returns json with the array value of the member key (quoted key) replaced by
// its size: "<N bytes>". For the log only: json without this member, or malformed, comes
// back as is.
func elideMember(json, key string) string {
	i := strings.Index(json, key)
	if i < 0 {
		return json
	}
	j := i + len(key)
	for j < len(json) && (json[j] == ' ' || json[j] == ':') {
		j++
	}
	if j >= len(json) || json[j] != '[' || json[j-1] == '"' {
		return json
	}
	depth, inString := 0, false
	for k := j; k < len(json); k++ {
		switch c := json[k]; {
		case inString:
			if c == '\\' {
				k++
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			if depth--; depth == 0 {
				return json[:j] + `"<` + strconv.Itoa(k+1-j) + ` bytes>"` + json[k+1:]
			}
		}
	}
	return json
}

// SetLogger sets the log of the handlers and of the dispatcher (slog.Default() otherwise).
func SetLogger(l *slog.Logger) { logger.Store(l) }

// Logger returns the handlers' log (LOG_INFO, LOG_WARN… of the C++).
func Logger() *slog.Logger {
	if l := logger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// ReadRequest reads the body of a request like the C++ handlers:
//
//	glz::read<glz::opts{ .error_on_unknown_keys = false }>(req, json)
//	if (ec) LOG_WARN << "Name: parse error: " << glz::format_error(ec, json);
//
// The fields already read stay filled. The error is returned for the handlers that then
// reject the request; most ignore it and carry on, as in C++.
func ReadRequest(name, json string, req packets.Packet) error {
	if err := packets.Unmarshal([]byte(json), req); err != nil {
		Logger().Warn(name + ": parse error: " + err.Error())
		return err
	}
	return nil
}

// SuccessPacket is HandleResult::success(glz::write_json(resp).value_or("{}")).
func SuccessPacket(resp packets.Packet) HandleResult {
	return Success(string(packets.Marshal(resp)))
}

// Catch runs fn like a try { … } catch (const std::exception&) block local to the handler:
// a panic of an internal/db getter (*db.ConvError, *db.Error) becomes the returned error.
// Other panics continue up to the dispatcher.
//
// Without a local try/catch in C++, it is useless: Handle already catches any panic.
func Catch(fn func() error) (err error) {
	defer db.Recover(&err)
	return fn()
}
