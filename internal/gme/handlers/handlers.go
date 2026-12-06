// Package handlers ports gme/handlers of the C++ server: the table of game requests
// (GmeControllerHandlers.cpp), the result of a handler (Handlers.hpp), the dispatch of a GME
// request (GmeController::Handle) and the helpers shared by handlers.
//
// The handlers themselves live in sub-packages by domain (internal/gme/handlers/<domaine>)
// and register from init() with Register; as long as a handler is not registered, a stub
// answers like the C++ to a request it cannot handle. See README.md.
package handlers

import (
	"context"
	"sync"
)

// HandleResult is the result of a handler (struct HandleResult, Handlers.hpp).
//
// Faithful to the C++: IsError only looks at ErrorMsg; Error("") is therefore not an error,
// and the response goes out as a success with an empty encrypted body.
type HandleResult struct {
	// SuccessJSON is the JSON of the response (successJson), before encryption.
	SuccessJSON string
	// ErrorMsg is the error message (errorMsg); non-empty = error.
	ErrorMsg string
	// ExceptionMsg is the detail for the log (exceptionMsg).
	ExceptionMsg string
	// ReturnHome is a rejection the player recovers from (refuseToHome): GmeErrorCommand
	// ReturnToGame, the message as is, then back to the home screen.
	ReturnHome bool
	// Retry is a rejection that leaves the player on the screen that sent the request
	// (refuseToRetry): GmeErrorCommand Retry, the message as is.
	Retry bool

	// notPorted is a stub response (handler not yet ported to Go).
	notPorted bool
}

// IsError is isError(), true if ErrorMsg is not empty.
func (r HandleResult) IsError() bool { return r.ErrorMsg != "" }

// Error is HandleResult::error(error, ex = ""). The client is closed
// (GmeErrorCommand Close) with "Unable to handle request: …".
func Error(msg string, ex ...string) HandleResult {
	return HandleResult{ErrorMsg: msg, ExceptionMsg: first(ex)}
}

// RefuseToHome is HandleResult::refuseToHome(error, ex = ""). The message is shown as
// is, then the player goes back to the home screen (GmeErrorCommand ReturnToGame).
func RefuseToHome(msg string, ex ...string) HandleResult {
	return HandleResult{ErrorMsg: msg, ExceptionMsg: first(ex), ReturnHome: true}
}

// RefuseToRetry is HandleResult::refuseToRetry(error, ex = ""). The message is shown as
// is and the screen that sent the request decides what comes next (GmeErrorCommand Retry).
func RefuseToRetry(msg string, ex ...string) HandleResult {
	return HandleResult{ErrorMsg: msg, ExceptionMsg: first(ex), Retry: true}
}

// Success is HandleResult::success(json).
func Success(json string) HandleResult {
	return HandleResult{SuccessJSON: json}
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// Func is the prototype of a handler (HandlerFunc, macro HANDLE of Handlers.hpp):
//
//	HANDLEF(PresentList)                     // Task<HandleResult>(SessionPtr session, std::string json)
//	func PresentList(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// json is the decrypted body. The returned error stands for a C++ exception: the dispatcher
// handles it like the catch of GmeController::Handle (see Handle). A panic (a getter of
// internal/db, for example) is caught the same way.
type Func func(ctx context.Context, session *Session, json string) (HandleResult, error)

// SessionFailure is what an error must satisfy to be handled as gme::SessionError
// (gme/common/Common.hpp): unknown GumiLive id, session token missing or expired. The
// dispatcher then closes the client with "Your session has expired. Please restart the
// game.".
//
// The type itself lives with getUserIdentity in internal/gme (batch G0); this package does
// not import it, hence the interface:
//
//	type SessionError struct{ msg string }
//	func (e *SessionError) Error() string        { return e.msg }
//	func (e *SessionError) IsSessionError() bool { return true }
//
// A panic util.Throw(handlers.SessionErrorType, what) is handled the same way (exception
// model of internal/util).
type SessionFailure interface {
	error
	IsSessionError() bool
}

// requestTagKey is the context key of WithRequestTag.
type requestTagKey struct{}

// WithRequestTag returns the context of a game request with its tag, the client_id
// (aV6cLn3v) of the header. Handle sets it just before calling the handler; it designates
// the client's request object (the same for a resend, a new one for each new request).
//
// Intended deviation (review 127, 3-9): the C++ stores it in the session
// (kRequestTagSessionKey), which all the requests of the same JSESSIONID cookie share, and
// its coroutine reads it before its first wait. In Go, the requests of one session are
// served in parallel: another request (a BadgeInfo poll) could rewrite it between the store
// and the read, and a resent purchase was no longer recognised as a replay (paid twice).
// The context is that of this request alone.
func WithRequestTag(ctx context.Context, tag string) context.Context {
	return context.WithValue(ctx, requestTagKey{}, tag)
}

// RequestTag is requestTag(session), the client_id of the current request; "" outside the
// dispatcher, or without a session (like the C++).
func RequestTag(ctx context.Context) string {
	tag, _ := ctx.Value(requestTagKey{}).(string)
	return tag
}

// Session is the drogon session (drogon::Session) of the client, found by the JSESSIONID
// cookie (see internal/server). Handlers read nothing from it: the request tag goes through
// the context (RequestTag).
type Session struct {
	id   string
	mu   sync.Mutex
	data map[string]any
}

// NewSession creates an empty session (SessionManager::getSession).
func NewSession(id string) *Session {
	return &Session{id: id, data: map[string]any{}}
}

// ID is sessionId(), the value of the JSESSIONID cookie.
func (s *Session) ID() string { return s.id }

// Insert is Session::insert. Faithful to drogon: a key already present keeps its value
// (std::map::insert); the C++ therefore calls Erase first.
func (s *Session) Insert(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data[key]; !ok {
		s.data[key] = value
	}
}

// Erase is Session::erase.
func (s *Session) Erase(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
}

// Get returns the value of a key.
func (s *Session) Get(key string) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	return v, ok
}

// GetString is getOptional<std::string>(key): missing, or of another type, it yields
// nothing.
func (s *Session) GetString(key string) (string, bool) {
	v, ok := s.Get(key)
	if !ok {
		return "", false
	}
	str, ok := v.(string)
	return str, ok
}
