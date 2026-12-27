package server

// Go extension (X41, docs/intended-deviations.md): the quest dialogues in the player's language.
//
// The game's client asks for an event script by its name alone, "/content/event/<name>.txt?v=…",
// and every language reads the English written in it. The patched client adds "&lang=<language>"
// to that address: when the overlay holds texts for the script in that language
// (server/client_scripts/, internal/forge), the answer is the original with those texts in place
// of the English ones. Without "lang", for a language or a script without texts, or when the
// original is missing, the answer is the one of before, byte for byte.
//
// GET /bf/scripts/digests?lang=<language> gives that client the digest of each script in service
// in a language: at each launch it drops from the phone the scripts whose digest changed, which
// the game would otherwise keep for ever.

import (
	"bytes"
	"net/http"
	"path"
	"strconv"
	"strings"

	"bfserver/internal/forge"
)

// scriptRecorder holds the answer of internal/content to a script.
type scriptRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *scriptRecorder) Header() http.Header { return w.header }

func (w *scriptRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *scriptRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

// serveClientScript answers a script asked for in a language that has texts for it; false: the
// request is none of that, and the original is served as always.
func (s *Server) serveClientScript(rc *reqCtx, requestPath string) bool {
	if rc.r.URL.RawQuery == "" || !strings.EqualFold(path.Ext(requestPath), ".txt") {
		return false
	}
	lang := rc.r.URL.Query().Get("lang")
	if !forge.ScriptLanguage.MatchString(lang) {
		return false
	}
	texts, from, ok := forge.ClientScriptTexts(lang, path.Base(requestPath))
	if !ok {
		return false
	}
	// The original as internal/content serves it (a theme's file, the exact path, the name), whole.
	stripConditional(rc.r)
	r2 := rc.r.Clone(rc.r.Context())
	r2.Method = http.MethodGet
	r2.URL.Path = requestPath
	r2.URL.RawPath = ""
	rec := &scriptRecorder{header: http.Header{}}
	s.d.Content.ServeHTTP(rec, r2)
	if rec.status != http.StatusOK {
		// No original (internal/content has recorded the missing file): the answer of always.
		s.contentNotFound(rc)
		return true
	}
	out, done, left, unused := forge.ApplyScriptTexts(rec.body.Bytes(), texts)
	s.log.Info("script download: " + rc.path + " served in " + lang + " from " + from + " (" + strconv.Itoa(done) +
		" line(s), " + strconv.Itoa(left) + " left in English, " + strconv.Itoa(unused) + " text(s) without their English)")
	// The texts of a script change under the same address: nothing between the server and the
	// phone may keep them. The phone itself keeps the file, until the digests say otherwise.
	rc.w.Header().Set("Cache-Control", "no-cache, no-transform")
	s.serveBytes(rc, out, fileMime(requestPath))
	return true
}

// handleScriptDigests is GET /bf/scripts/digests?lang=<language> (extension X41).
func (s *Server) handleScriptDigests(rc *reqCtx) {
	lang := rc.r.URL.Query().Get("lang")
	if !forge.ScriptLanguage.MatchString(lang) {
		rc.send(notFound())
		return
	}
	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.headers = append(resp.headers, [2]string{"Cache-Control", "no-store"})
	resp.body = forge.ClientScriptsDigests(lang)
	rc.send(resp)
}

// routeScriptDigests is called by New. The route exists only with an overlay (BF_BALANCE_ROOT):
// otherwise 404, like the C++ server.
func (s *Server) routeScriptDigests() {
	if s.d.BalanceRoot != "" {
		s.route("/bf/scripts/digests", http.MethodGet, s.handleScriptDigests)
	}
}
