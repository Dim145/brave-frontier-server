package handlers

// Port of gme/handlers/GmeControllerHandlers.cpp: getHandler (dispatch by hash of the
// request id), handler registration, and GmeController::Handle (decryption, handler call,
// response or error envelope, logs).

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/metrics"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Messages of the anonymous namespace of GmeControllerHandlers.cpp.
const (
	featureUnavailableMessage = "This feature isn't available on this server yet. Returning to Home."
	serverErrorMessage        = "Something went wrong on the server. Returning to Home."
	sessionExpiredMessage     = "Your session has expired. Please restart the game."
)

// hash is hash() of GmeControllerHandlers.cpp, h = h*131 + c on 64 bits.
//
// Faithful to the C++: getHandler dispatches with a switch on this hash, not on the string.
// Two ids with the same hash therefore get the same handler (a leading null byte,
// "\x00MfZyu1q9" for Initialize, or a string long enough to overflow), and the response
// echoes the id sent. c is a char: unsigned on arm64, the oracle's platform, which we follow
// here; signed on x86-64 (bytes >= 0x80 only).
func hash(in string) uint64 {
	var h uint64
	for i := 0; i < len(in); i++ {
		h = h*131 + uint64(in[i])
	}
	return h
}

var (
	byHash = map[uint64]int{}   // hash(id) -> index in registry
	byID   = map[string]int{}   // id -> index in registry
	byName = map[string][]int{} // name -> indexes in registry

	regMu     sync.RWMutex
	nameFuncs = map[string]Func{} // registered by name (Register)
	idFuncs   = map[string]Func{} // registered by id (Register)
)

func init() {
	for i, e := range registry {
		h := hash(e.ID)
		if j, dup := byHash[h]; dup {
			// In C++, two identical cases do not compile.
			panic(fmt.Sprintf("handlers: %s and %s have the same hash", registry[j].ID, e.ID))
		}
		byHash[h] = i
		byID[e.ID] = i
		byName[e.Name] = append(byName[e.Name], i)
	}
	for _, info := range handlerInfos {
		if _, ok := byName[info.Name]; !ok {
			panic("handlers: " + info.Name + " declared but missing from the table")
		}
	}
}

// Register replaces the stub of a handler with its port. nameOrID is a handler name
// (Entry.Name, all its requests) or a request id (Entry.ID, that request only). To be called
// from init() of the domain sub-package:
//
//	func init() { handlers.Register("PresentList", PresentList) }
//
// An unknown name or id, a double registration, or an id already covered by the registration
// of its name (and the reverse) panic: the server does not start.
func Register(nameOrID string, fn Func) {
	if fn == nil {
		panic("handlers.Register(" + nameOrID + "): nil function")
	}
	regMu.Lock()
	defer regMu.Unlock()
	_, isName := byName[nameOrID]
	idx, isID := byID[nameOrID]
	switch {
	case isName && isID:
		panic("handlers.Register(" + nameOrID + "): both name and id")
	case isName:
		if nameFuncs[nameOrID] != nil {
			panic("handlers.Register: " + nameOrID + " registered twice")
		}
		for _, i := range byName[nameOrID] {
			if idFuncs[registry[i].ID] != nil {
				panic("handlers.Register: " + nameOrID + " already registered for request " + registry[i].ID)
			}
		}
		nameFuncs[nameOrID] = fn
	case isID:
		if idFuncs[nameOrID] != nil {
			panic("handlers.Register: request " + nameOrID + " registered twice")
		}
		if name := registry[idx].Name; nameFuncs[name] != nil {
			panic("handlers.Register: request " + nameOrID + " already covered by " + name)
		}
		idFuncs[nameOrID] = fn
	default:
		panic("handlers.Register: no known handler or request: " + nameOrID)
	}
}

// Lookup returns the table row that serves this id, with the same dispatch as getHandler
// (by hash).
func Lookup(id string) (Entry, bool) {
	i, ok := byHash[hash(id)]
	if !ok {
		return Entry{}, false
	}
	return registry[i], true
}

// Entries returns a copy of the table, in the C++ order.
func Entries() []Entry { return slices.Clone(registry[:]) }

// getHandler is getHandler(cmd). fn is notPorted as long as nothing is registered.
func getHandler(cmd string) (Entry, Func, bool) {
	e, ok := Lookup(cmd)
	if !ok {
		// Go extension (X15, extensions.go): a request the C++ server does not have, served
		// only if its extension opened it; otherwise missing, as in C++.
		return extensionHandler(cmd)
	}
	regMu.RLock()
	fn := idFuncs[e.ID]
	if fn == nil {
		fn = nameFuncs[e.Name]
	}
	regMu.RUnlock()
	if fn == nil {
		fn = notPorted
	}
	return e, fn, true
}

// notPorted is the stub of the handlers not yet ported. Handle then answers like the C++
// to a request without a handler: GmeErrorCommand ReturnToGame and
// "This feature isn't available on this server yet. Returning to Home.".
func notPorted(context.Context, *Session, string) (HandleResult, error) {
	return HandleResult{notPorted: true}, nil
}

// Ported returns the registered handlers (all their requests served), sorted.
// Stubs returns those with at least one request still going through the stub.
func Ported() []string { p, _ := portedAndStubs(); return p }

// Stubs: see Ported.
func Stubs() []string { _, s := portedAndStubs(); return s }

func portedAndStubs() (ported, stubs []string) {
	regMu.RLock()
	defer regMu.RUnlock()
	for name, idx := range byName {
		done := nameFuncs[name] != nil
		if !done {
			done = true
			for _, i := range idx {
				done = done && idFuncs[registry[i].ID] != nil
			}
		}
		if done {
			ported = append(ported, name)
		} else {
			stubs = append(stubs, name)
		}
	}
	slices.Sort(ported)
	slices.Sort(stubs)
	return ported, stubs
}

// Handle is GmeController::Handle. gme passed the checks of HandleGame (body present,
// non-empty id, no error group); session may be nil.
//
// Responses, as in C++:
//   - request missing from the table, or handler still a stub: ReturnToGame, "This
//     feature isn't available…";
//   - undecryptable body: Close, "Unable to decode request: <id>";
//   - HandleResult in error: Close, "Unable to handle request: "<id>", Error: "<msg>"",
//     or the message as is in ReturnToGame (RefuseToHome) / Retry (RefuseToRetry);
//   - returned error or panic: SessionFailure gives Close and "Your session has
//     expired…"; the rest (internal/db or other) ReturnToGame and "Something went
//     wrong…";
//   - success: the JSON encrypted with the request's key.
//
// The response header echoes the request's, with client_id replaced by "---".
func Handle(ctx context.Context, session *Session, gme *packets.GmeAction) packets.GmeAction {
	header := gme.Header
	entry, fn, found := getHandler(header.ID)

	// Time spent here, logged as a single "timing:" line at the end.
	startedAt := time.Now()
	replyBytes := 0

	resp := packets.GmeAction{Header: header}
	resp.Header.ClientID = "---"
	// localized: the message of a rejection already has its language (localizedRefusal).
	localized := false

	log := Logger()
	if !found {
		// Logged because nothing else keeps it: without a key, the request cannot be
		// decrypted.
		// Intended deviation (E21): the id comes from the client (up to ~750 KiB): bounded
		// in the log, and the dump takes a fixed name. The C++ created a file named after
		// it on each unknown request (inodes and disk at will).
		shown := shownRequestID(header.ID)
		log.Error("Unsupported request " + shown + " — no handler registered")
		logReq := TryOpenHTTPDumpLog("unsupported")
		logReq.Str("UNSUPPORTED REQUEST: ").Str(shown).Str(" (no handler registered; player sent back Home)\n")
		_ = logReq.Close()
		resp.Error = &packets.GmeError{
			Cmd:     packets.GmeErrorCommandReturnToGame,
			Flag:    packets.GmeErrorFlagsIsInError,
			Message: featureUnavailableMessage,
		}
	} else if inputJSON, ok := ReadGME(gme, entry.Key); !ok || !withinObjectLimit(inputJSON) {
		if ok {
			// Intended deviation (review 127, 1-02): a request with more than
			// kMaxRequestObjects objects gets the response to an undecryptable body,
			// without being decoded.
			log.Warn("Request " + shownRequestID(header.ID) + " (" + entry.Name + ") refused: more than " +
				strconv.Itoa(kMaxRequestObjects) + " objects")
		}
		resp.Error = &packets.GmeError{
			Cmd:     packets.GmeErrorCommandClose,
			Flag:    packets.GmeErrorFlagsIsInError,
			Message: "Unable to decode request: " + header.ID,
		}
	} else {
		// Intended deviation (E21): the dump carries the table's id, not the client's
		// (the same, except for a forged hash collision).
		logReq := TryOpenHTTPDumpLog(entry.ID)
		defer logReq.Close()

		// Session tokens and transfer codes masked in the dumps.
		if logReq.IsOpen() {
			logReq.Str("REQUEST: ").Str(util.RedactJSONStrings(inputJSON, nil)).Str("\n")
		}

		// The client's request object, for the handlers that tell a resend from a new
		// request (RequestTag): in this request's context, not in the session that the
		// simultaneous requests of the same cookie share (intended deviation, 3-9).
		if session != nil {
			ctx = WithRequestTag(ctx, header.ClientID)
		}

		// In the log, the client's id is bounded (E21): it may land on this table row
		// only through a hash collision, and be ~750 KiB long.
		shown := shownRequestID(header.ID)
		outputJSON, err := call(ctx, fn, session, inputJSON)
		var dbErr *db.Error
		switch {
		case err != nil && isSessionError(err):
			// Close on purpose: restarting the game redoes the guest login, which gives a
			// new token.
			exWhat := what(err)
			log.Warn("Session rejected for " + shown + " (" + entry.Name + "): " + exWhat)
			logReq.Str("SESSION ERROR: ").Str(exWhat).Str("\n")
			resp.Error = &packets.GmeError{
				Cmd:     packets.GmeErrorCommandClose,
				Flag:    packets.GmeErrorFlagsIsInError,
				Message: sessionExpiredMessage,
			}
		case err != nil && errors.As(err, &dbErr):
			// catch (const drogon::orm::DrogonDbException&): ex.base().what().
			log.Error("Handler error " + shown + " (" + entry.Name + ") database exception: " + dbErr.Msg)
			logReq.Str("EXCEPTION (db): ").Str(dbErr.Msg).Str("\n")
			resp.Error = serverError()
		case err != nil:
			// catch (const std::exception&): the detail stays in the log.
			exWhat := what(err)
			log.Error("Handler error " + shown + " (" + entry.Name + ") exception: " + exWhat)
			var p *panicError
			if errors.As(err, &p) && p.runtime {
				log.Error("panic in handler "+entry.Name, "stack", string(p.stack))
			}
			logReq.Str("EXCEPTION (std): ").Str(exWhat).Str("\n")
			resp.Error = serverError()
		case outputJSON.notPorted:
			// Handler not yet ported: the C++ response to a request without a handler.
			log.Error("Unsupported request " + shown + " — handler " + entry.Name + " not yet ported to Go")
			logReq.Str("UNSUPPORTED REQUEST: ").Str(header.ID).Str(" (handler ").Str(entry.Name).
				Str(" not ported; player sent back Home)\n")
			resp.Error = &packets.GmeError{
				Cmd:     packets.GmeErrorCommandReturnToGame,
				Flag:    packets.GmeErrorFlagsIsInError,
				Message: featureUnavailableMessage,
			}
		case outputJSON.IsError():
			logReq.Str("RESPONSE IN ERROR: ").Str(outputJSON.ErrorMsg).Str(" ex: ").Str(outputJSON.ExceptionMsg).Str("\n")
			// A rejection the player recovers from keeps its message; the rest closes the client.
			refusal := outputJSON.ReturnHome || outputJSON.Retry
			cmd := packets.GmeErrorCommandClose
			if outputJSON.ReturnHome {
				cmd = packets.GmeErrorCommandReturnToGame
			} else if outputJSON.Retry {
				cmd = packets.GmeErrorCommandRetry
			}
			msg := outputJSON.ErrorMsg
			if !refusal {
				msg = `Unable to handle request: "` + header.ID + `", Error: "` + outputJSON.ErrorMsg + `"`
			} else {
				msg, localized = localizedRefusal(ctx, msg), true
			}
			resp.Error = &packets.GmeError{Cmd: cmd, Flag: packets.GmeErrorFlagsIsInError, Message: msg}
		default:
			if logReq.IsOpen() {
				logReq.Str("RESPONSE: ").Str(util.RedactJSONStrings(outputJSON.SuccessJSON, nil)).Str("\n")
			}
			replyBytes = len(outputJSON.SuccessJSON)
			resp.Body = BuildGME(outputJSON.SuccessJSON, entry.Key)
		}
	}

	// Go extension (multilingual, batch 104, X14): the other error messages (client closing,
	// expired session, missing feature, server error) in the request's language, from the
	// server texts of the batch (server/client_texts.json); in English, as is.
	if resp.Error != nil && !localized {
		resp.Error.Message = LocalizedText(ctx, resp.Error.Message)
	}

	// What the player waited for here, from the request to its encrypted response
	// (compression and network on top). The size is that of the JSON before encryption.
	// Review 127 (1-05): a request missing from the table is "unknown" for Prometheus,
	// and its id is bounded in the log (E21); it went out as is in both (up to ~750 KiB
	// of arbitrary bytes, kept forever by the metrics).
	name, shownName := "unknown", shownRequestID(header.ID)
	if found {
		name, shownName = entry.Name, entry.Name
	}
	line := fmt.Sprintf("timing: %s %d us %d B", shownName, time.Since(startedAt).Microseconds(), replyBytes)
	if resp.Error != nil {
		line += " error"
	}
	log.Info(line)
	// Go extension: the same measurement for Prometheus (internal/metrics).
	metrics.ObserveHandler(name, time.Since(startedAt), resp.Error != nil)
	return resp
}

// kMaxRequestObjects is the number of JSON objects of a decrypted game request. The real
// client sends fewer than 200 (the list of MST versions counts ~170); a full box
// (4,000 units, UnitFavorite or UnitSell) would make some 4,000.
const kMaxRequestObjects = 16_384

// withinObjectLimit reports whether the decrypted request has at most kMaxRequestObjects
// objects. The "{" outside strings are counted, in one pass: the decoder creates a struct
// slice element only on a "{", and it sees strings as here (a quote preceded by an odd
// number of "\" does not close).
//
// Intended deviation (review 127, 1-02): "[{},{},…]" makes the decoder add an element the
// size of the Go type (up to 336 bytes) for 3 bytes received: 470 MB allocated for an
// anonymous 1 MiB request, before any identity check. glaze does the same in C++.
func withinObjectLimit(json string) bool {
	n, inString := 0, false
	for i := 0; i < len(json); i++ {
		switch c := json[i]; {
		case inString:
			if c == '\\' {
				i++
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{':
			if n++; n > kMaxRequestObjects {
				return false
			}
		}
	}
	return true
}

// localizedRefusal is a Go extension (multilingual, batch B4, X14): the message of a rejection
// shown to the player in the language their client announces (Accept-Language), when the
// column in use (server/client_texts.json, X13) has the official text of exactly this
// English: the client already shows it in its own screens (raid rooms). A sentence only (at
// least one space): a single word often comes from another screen. Otherwise, as is; in
// English (original client, bfdiff), as is.
//
// Batch 104: otherwise, the translated text of our server ("server" section of the batch,
// X14), single word included.
func localizedRefusal(ctx context.Context, msg string) string {
	lang := gme.NormalizeLanguage(RequestLanguage(ctx))
	if lang == "" || lang == gme.DefaultLanguage {
		return msg
	}
	if strings.Contains(msg, " ") {
		if t, ok := forge.ClientTextForEnglish(lang, msg); ok {
			return t
		}
	}
	if t, ok := forge.ServerTextFor(lang, msg); ok {
		return t
	}
	return msg
}

// LocalizedText is a Go extension (multilingual, batch 104, X14): a text of our server shown
// to the player (error message, gift message, daily task) in the language their client
// announces (Accept-Language), from the "server" section of server/client_texts.json; as is
// in English (original client, bfdiff), with no file taken, or without a translation.
func LocalizedText(ctx context.Context, english string) string {
	lang := gme.NormalizeLanguage(RequestLanguage(ctx))
	if lang == "" || lang == gme.DefaultLanguage {
		return english
	}
	if t, ok := forge.ServerTextFor(lang, english); ok {
		return t
	}
	return english
}

// LocalizeDailyTaskTables is a Go extension (batch 104, X14): the names and sentences of the
// daily tasks and the names of the prizes in the request's language (LocalizedText). The
// descriptions of the prizes (items: content) stay as they are. The slices are the response's.
func LocalizeDailyTaskTables(ctx context.Context, tasks []packets.DailyTaskMst, prizes []packets.DailyTaskPrizeMst) {
	lang := gme.NormalizeLanguage(RequestLanguage(ctx))
	if lang == "" || lang == gme.DefaultLanguage {
		return
	}
	for i := range tasks {
		tasks[i].Title = LocalizedText(ctx, tasks[i].Title)
		tasks[i].Desc = LocalizedText(ctx, tasks[i].Desc)
	}
	for i := range prizes {
		prizes[i].Title = LocalizedText(ctx, prizes[i].Title)
	}
}

// shownRequestID returns a request id as it is logged: as is if it is short and printable,
// otherwise quoted and cut at 64 bytes. Intended deviation (E21).
func shownRequestID(id string) string {
	plain := len(id) <= kMaxShownRequestID
	for i := 0; plain && i < len(id); i++ {
		plain = id[i] > ' ' && id[i] < 0x7F
	}
	if plain {
		return id
	}
	if len(id) > kMaxShownRequestID {
		return strconv.Quote(id[:kMaxShownRequestID]) + "…(" + strconv.Itoa(len(id)) + " bytes)"
	}
	return strconv.Quote(id)
}

// kMaxShownRequestID is the length of a logged request id (real ones are 7 or 8 long).
const kMaxShownRequestID = 64

func serverError() *packets.GmeError {
	return &packets.GmeError{
		Cmd:     packets.GmeErrorCommandReturnToGame,
		Flag:    packets.GmeErrorFlagsIsInError,
		Message: serverErrorMessage,
	}
}

// SessionErrorType is the C++ class of gme::SessionError. A panic
// util.Throw(SessionErrorType, what) is handled as a SessionFailure error.
const SessionErrorType = "gme::SessionError"

// isSessionError is catch (const gme::SessionError&).
func isSessionError(err error) bool {
	var sf SessionFailure
	if errors.As(err, &sf) && sf.IsSessionError() {
		return true
	}
	var ex *util.Exception
	return errors.As(err, &ex) && ex.Type == SessionErrorType
}

// what is ex.what() of the caught exception.
func what(err error) string {
	var ex *util.Exception
	if errors.As(err, &ex) {
		return ex.What
	}
	return err.Error()
}

// panicError is a panic caught in a handler, handled as an exception.
// runtime: Go runtime panic (not a ported C++ exception), stack logged.
type panicError struct {
	err     error
	stack   []byte
	runtime bool
}

func (p *panicError) Error() string { return p.err.Error() }
func (p *panicError) Unwrap() error { return p.err }

// call calls the handler; a panic becomes an error, like an exception thrown up to the
// co_await of Handle (the getters of internal/db panic like as<T>()).
func call(ctx context.Context, fn Func, session *Session, json string) (res HandleResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			p := &panicError{stack: debug.Stack()}
			switch e := r.(type) {
			case *util.Exception, *db.Error, *db.ConvError:
				p.err = e.(error)
			case error:
				p.err, p.runtime = e, true
			default:
				p.err, p.runtime = fmt.Errorf("%v", r), true
			}
			res, err = HandleResult{}, p
		}
	}()
	return fn(ctx, session, json)
}
