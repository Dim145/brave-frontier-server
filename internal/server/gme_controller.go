package server

// Port of controller/GmeController.cpp: the envelope of game requests (action.php) and
// the side pages of /bf/gme/.

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/web"
)

// handleGame is GmeController::HandleGame (POST /bf/gme/action.php).
//
// Unreadable envelope (glz::read_json, unknown key included), no body, no id or with an
// error group: 400, empty body. Otherwise 200 and the envelope of handlers.Handle, in
// text/html (drogon's default type).
//
// Identical to the C++: setCloseConnection has no effect, drogon replaces it with the
// request's keep-alive state (HttpServer::handleResponse).
func (s *Server) handleGame(rc *reqCtx) {
	resp := newResponse()
	var req packets.GmeAction
	if err := packets.UnmarshalStrict(rc.body, &req); err != nil {
		s.log.Error("Cannot decode gme request: " + err.Error())
		resp.status = http.StatusBadRequest
	} else if req.Body == nil || req.Header.ID == "" || req.Error != nil {
		resp.status = http.StatusBadRequest
	} else {
		// The C++ coroutine runs to the end even if the client hangs up: the handler's
		// context does not follow the connection. It carries the requested host (Go
		// extension: address of the Account page, docs/accounts.md).
		ctx := handlers.WithRequestHost(context.WithoutCancel(rc.r.Context()), rc.r.Host)
		// Go extension (batch B4): the language the client writes in Accept-Language.
		ctx = handlers.WithRequestLanguage(ctx, rc.r.Header.Get("Accept-Language"))
		// Go extension (review 127, 2-01 and 2-04): the client's address, for the
		// per-address limits of the transfer handlers (internal/server/account).
		ip, _ := web.ClientAddr(rc.r, s.d.TrustedProxies)
		ctx = account.WithClientAddr(ctx, web.RateKey(ip))
		out := handlers.Handle(ctx, rc.session, &req)
		// Intended deviation (E61): the client reads this body as a C string and never ends it
		// itself; without the zero, strlen runs past a large answer and the game crashes.
		resp.body = append(packets.Marshal(&out), 0)
	}
	rc.send(resp)
}

// handleFeatureCheck is GmeController::HandleFeatureCheck.
func (s *Server) handleFeatureCheck(rc *reqCtx) {
	buffer := packets.Marshal(s.d.Feature())

	// Dumped like a game request: the client sends it once per launch.
	dump := handlers.TryOpenHTTPDumpLog("featureCheck")
	dump.Str("REQUEST: ").Str(rc.path).Str("\n")
	dump.Str("RESPONSE: ").Str(string(buffer)).Str("\n")
	_ = dump.Close()

	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = buffer
	rc.send(resp)
}

// handleServerTime is GmeController::HandleServerTime, the Unix seconds as text.
func (s *Server) handleServerTime(rc *reqCtx) {
	resp := newResponse()
	resp.body = []byte(strconv.FormatInt(time.Now().Unix(), 10))
	rc.send(resp)
}

// handleServerTimeZone is getServerTimeZone.php (Go extension, intended deviation E44;
// a private study § 2), the server's time zone for the updated client:
// "<offset in seconds east of UTC> <abbreviation>" ("3600 CET", "0 UTC"), the offset of the
// present instant, daylight saving time included. In clear, without session or parameter;
// the client reads it once at launch and sets its clock to the server's wall-clock time.
// getServerTime.php does not change: the game only accepts digits there.
//
// X-BF-Keep-Alive (intended deviation E45): the seconds for which the server keeps an idle
// connection (BF_HTTP_IDLE_TIMEOUT). The client's "connexion" module keeps its own until
// that delay minus 10 s. A header of our own, not Keep-Alive: proxies remove that one
// (hop-by-hop header, RFC 9110 § 7.6.1).
func (s *Server) handleServerTimeZone(rc *reqCtx) {
	abbr, off := gme.ZoneAbbrev(s.now().Unix())
	resp := newResponse()
	resp.setContentType(ctPlain)
	if s.d.KeepAlive > 0 {
		resp.headers = append(resp.headers, [2]string{"X-BF-Keep-Alive", strconv.Itoa(int(s.d.KeepAlive / time.Second))})
	}
	resp.body = []byte(strconv.Itoa(off) + " " + abbr)
	rc.send(resp)
}

// dailyLoginBody is the frozen response of the old login bonus (Daily_login.php).
const dailyLoginBody = "W3siUFJFU0VOVF9UWVBFIjoiMiIsIlBSRVNFTlRfSUQiOiIwIiwiUFJFU0VOVF9DTlQiOiIyMDAiLCJSRVdBUkQiOmZhbHNlLCJHUk9VUF9UWVBFIjoiMSIsIkRBWVNfTEVGVF9UT19HRU0iOjR9LHsiUFJFU0VOVF9UWVBFIjoiMyIsIlBSRVNFTlRfSUQiOiIwIiwiUFJFU0VOVF9DTlQiOiIxMDAwMCIsIlJFV0FSRCI6ZmFsc2UsIkdST1VQX1RZUEUiOiIxIiwiREFZU19MRUZUX1RPX0dFTSI6NH0seyJQUkVTRU5UX1RZUEUiOiI2IiwiUFJFU0VOVF9JRCI6IjEwMjAzIiwiUFJFU0VOVF9DTlQiOiIxIiwiUkVXQVJEIjpmYWxzZSwiR1JPVVBfVFlQRSI6IjEiLCJEQVlTX0xFRlRfVE9fR0VNIjo0fSx7IlBSRVNFTlRfVFlQRSI6IjYiLCJQUkVTRU5UX0lEIjoiMjAyMDMiLCJQUkVTRU5UX0NOVCI6IjEiLCJSRVdBUkQiOmZhbHNlLCJHUk9VUF9UWVBFIjoiMSIsIkRBWVNfTEVGVF9UT19HRU0iOjR9LHsiUFJFU0VOVF9UWVBFIjoiNiIsIlBSRVNFTlRfSUQiOiIzMDIwMyIsIlBSRVNFTlRfQ05UIjoiMSIsIlJFV0FSRCI6ZmFsc2UsIkdST1VQX1RZUEUiOiIxIiwiREFZU19MRUZUX1RPX0dFTSI6NH0seyJQUkVTRU5UX1RZUEUiOiI2IiwiUFJFU0VOVF9JRCI6IjQwMjAzIiwiUFJFU0VOVF9DTlQiOiIxIiwiUkVXQVJEIjpmYWxzZSwiR1JPVVBfVFlQRSI6IjEiLCJEQVlTX0xFRlRfVE9fR0VNIjo0fSx7IlBSRVNFTlRfVFlQRSI6IjYiLCJQUkVTRU5UX0lEIjoiNTAyMDMiLCJQUkVTRU5UX0NOVCI6IjEiLCJSRVdBUkQiOnRydWUsIkdST1VQX1RZUEUiOiIxIiwiREFZU19MRUZUX1RPX0dFTSI6NH0seyJQUkVTRU5UX1RZUEUiOiI2IiwiUFJFU0VOVF9JRCI6IjYwMTMzIiwiUFJFU0VOVF9DTlQiOiIxIiwiUkVXQVJEIjpmYWxzZSwiR1JPVVBfVFlQRSI6IjEiLCJEQVlTX0xFRlRfVE9fR0VNIjo0fSx7IlBSRVNFTlRfVFlQRSI6IjUiLCJQUkVTRU5UX0lEIjoiMjI0MDAiLCJQUkVTRU5UX0NOVCI6IjEiLCJSRVdBUkQiOmZhbHNlLCJHUk9VUF9UWVBFIjoiMSIsIkRBWVNfTEVGVF9UT19HRU0iOjR9XQ=="

// handleDailyLogin is GmeController::HandleDailyLogin, the old login bonus (no longer
// used), in JSON.
func (s *Server) handleDailyLogin(rc *reqCtx) {
	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = []byte(dailyLoginBody)
	rc.send(resp)
}

// handleMaintenanceClient is GmeController::HandleMaintenanceClient. Empty body: no
// maintenance (a body made of digits would be the start time).
func (s *Server) handleMaintenanceClient(rc *reqCtx) {
	rc.send(newResponse())
}

// jsonPage serves the side pages, in JSON; route absent (404) as long as batch G has not
// ported them.
func (s *Server) jsonPage(rc *reqCtx, what string, f func() string, noStore bool) {
	if f == nil {
		s.log.Warn(what + " not ported yet, 404 response")
		rc.send(notFound())
		return
	}
	resp := newResponse()
	resp.setContentType(ctJSON)
	if noStore {
		// Reloaded on each request: the forge updates it while running.
		resp.headers = append(resp.headers, [2]string{"Cache-Control", "no-store"})
	}
	resp.body = []byte(f())
	rc.send(resp)
}

func withNow(f func(int64) string) func() string {
	if f == nil {
		return nil
	}
	return func() string { return f(time.Now().Unix()) }
}

// handleSummonRotation is GmeController::HandleSummonRotation (Discord bot).
func (s *Server) handleSummonRotation(rc *reqCtx) {
	s.jsonPage(rc, "summonRotation.php", withNow(s.d.SummonRotationJSON), false)
}

// handleSummonUnits is GmeController::HandleSummonUnits (Discord bot), cached (pageCache).
func (s *Server) handleSummonUnits(rc *reqCtx) {
	var page func() string
	if f := s.d.SummonUnitsJSON; f != nil {
		page = func() string { return s.summon.get(s.now(), f) }
	}
	s.jsonPage(rc, "summonUnits.php", page, false)
}

// kPageCacheTTL is the lifetime of a cached side page.
const kPageCacheTTL = time.Minute

// pageCache is the text of a side page kept for the current game week, one minute at most
// (data reloaded in the meantime therefore shows within the minute). Review 127 (1-07):
// summonUnits.php, public and without an account, recomputed its whole list on every GET
// (15.7 ms of computation and 52 KiB on the oracle's data). The text depends only on the
// game week and the data: the week switch recomputes it at once.
type pageCache struct {
	mu    sync.Mutex
	week  int64
	until time.Time
	text  string
}

func (c *pageCache) get(now time.Time, compute func(unixNow int64) string) string {
	week := gme.GameWeekAt(now.Unix())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.text == "" || week != c.week || !now.Before(c.until) {
		c.text, c.week, c.until = compute(now.Unix()), week, now.Add(kPageCacheTTL)
	}
	return c.text
}

// handleEventRotation is GmeController::HandleEventRotation (Discord bot).
func (s *Server) handleEventRotation(rc *reqCtx) {
	s.jsonPage(rc, "eventRotation.php", withNow(s.d.EventScheduleJSON), false)
}

// handleForgeStatus is GmeController::HandleForgeStatus. ForgeStatusJSON first reloads
// rules.json and starter.json, like forge::rules() and forge::starterPack().
func (s *Server) handleForgeStatus(rc *reqCtx) {
	s.jsonPage(rc, "forgeStatus.php", s.d.ForgeStatusJSON, true)
}

// handleForgeClears is GmeController::HandleForgeClears.
func (s *Server) handleForgeClears(rc *reqCtx) {
	s.jsonPage(rc, "forgeClears.php", s.d.ForgeClearsJSON, true)
}
