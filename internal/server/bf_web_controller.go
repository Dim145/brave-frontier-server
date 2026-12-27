package server

// Port of controller/BfWebController.cpp (+ WebTerms.hpp): /bf/web/, /content/ and /mst/.
//
// Files go through internal/content, validated on a real phone and kept as it is. This
// controller adds in front of it what the C++ server does: the terms page, the rejection of
// a path that leaves document_root, the MST parts of balance_root, the lookup of an MST part
// stored in its table's directory, the lookup by name for /bf/web/ and /mst/, drogon's 404
// page and the DLC log. Remaining deviations: README.md.

import (
	"bytes"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/storage"
	"bfserver/internal/themes"
)

// webTermsData is kWebTermsData (WebTerms.hpp), 322 bytes identical to the oracle.
const webTermsData = "\n\t<!DOCTYPE html>\n\t<html>\n\t<body>\n\t\t<h1>Brave Frontier Offline Mod</h1>\n" +
	"\t\t<p>The offline server is released under AGPL v3.0+, by using this software you agree to the license.<br>\n" +
	"\t\t\tYou can view a copy of the license by clicking <a href=\"https://github.com/decompfrontier/server/LICENSE\">here</a>\n" +
	"\t\t</p>\n\t</body>\n\t</html>\n"

// mstPartName returns the validated name of an MST part (Ver<n>_<key>.dat,
// Ver<n>_<key>_<part>.dat), "" otherwise.
func mstPartName(requestPath string) string {
	name := requestPath
	if i := strings.LastIndexByte(requestPath, '/'); i >= 0 {
		name = requestPath[i+1:]
	}
	if len(name) < 8 || !strings.HasPrefix(name, "Ver") || !strings.HasSuffix(name, ".dat") {
		return ""
	}
	for i := 0; i < len(name)-4; i++ {
		c := name[i]
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_') {
			return ""
		}
	}
	return name
}

// findMstPartUnder returns the part, flat under root, then in each of its directories.
func findMstPartUnder(root, name string) string {
	if name == "" {
		return ""
	}
	if st, err := storage.Stat(root); err != nil || !st.IsDir() {
		return ""
	}
	if st, err := storage.Stat(filepath.Join(root, name)); err == nil && st.Mode().IsRegular() {
		return filepath.Join(root, name)
	}
	entries, err := storage.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		candidate := filepath.Join(root, e.Name(), name)
		if st, err := storage.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

// weaklyCanonical is std::filesystem::weakly_canonical, the absolute path whose existing
// part is resolved (symbolic links included) and the rest normalised. In an S3 bucket there
// is no link: only the existing part counts.
//
// Like libstdc++, the existing part is searched from the root, element by element, up to
// the first missing one: a few calls, whatever the requested length. Review 127 (1-01): it
// was searched from the end, rereading the whole path at each element; an anonymous 46 KiB
// GET under /content/ kept a core busy for 5 s. The result is the same: abs is cleaned
// (neither "." nor ".."), and a prefix that does not resolve has no extension that
// resolves.
func weaklyCanonical(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if r, err := storage.EvalSymlinks(abs); err == nil { // the common case: everything exists
		return filepath.Clean(r), nil
	}
	resolved, end := "", -1 // the longest part that resolves, and its end in abs
	for i := 0; i <= len(abs); i++ {
		if i < len(abs) && abs[i] != filepath.Separator {
			continue
		}
		prefix := abs[:i]
		if prefix == "" {
			prefix = string(filepath.Separator) // the root
		}
		r, err := storage.EvalSymlinks(prefix)
		if err != nil {
			break
		}
		resolved, end = r, i
	}
	if end < 0 {
		return abs, nil
	}
	return filepath.Clean(filepath.Join(resolved, abs[end:])), nil
}

// kMaxWebPagePath is Linux's PATH_MAX. A longer path gets the rejection of a path outside
// document_root.
const kMaxWebPagePath = 4096

// outsideDocumentRoot is the C++ rejection for a path that, once resolved, leaves
// document_root ("/content/../../gme.sqlite" or its %2e%2e form).
func outsideDocumentRoot(root, requestPath string) bool {
	rootC, err := weaklyCanonical(root)
	if err != nil {
		return true
	}
	target, err := weaklyCanonical(root + requestPath)
	if err != nil || target == "" {
		return true
	}
	rel, err := filepath.Rel(rootC, target)
	return err != nil || rel == ".." || strings.HasPrefix(rel, "../")
}

// handleWebPage is BfWebController::HandleWebPage.
func (s *Server) handleWebPage(rc *reqCtx) {
	log := handlers.TryOpenHTTPDumpLog("webpage")
	log.Request(rc.r, rc.body)
	_ = log.Close()

	if rc.path == "/bf/web/terms.htm" { // case-sensitive comparison, as in C++
		resp := newResponse()
		resp.body = []byte(webTermsData)
		rc.send(resp)
		return
	}

	// Beyond PATH_MAX, no file can answer: the same rejection, without searching
	// (review 127, 1-01; the game's paths are under 200 bytes).
	root := s.d.DocumentRoot
	if root == "" || len(rc.path) > kMaxWebPagePath || outsideDocumentRoot(root, rc.path) {
		s.log.Warn("Rejected path outside document root: " + shownPath(rc.path))
		rc.send(statusResponse(http.StatusNotFound)) // 404 without drogon's page
		return
	}

	// Go extension (X9): a part of a table that server/client_units.json has published.
	// The last part comes from memory (the extra rows), the others are those of the
	// dump, under their new name. Without the file taken: nothing answers here.
	if data, file, ok := forge.ClientUnitPart(mstPartName(rc.path)); ok {
		s.log.Info("MST download: " + rc.path + " served from " + forge.ClientPartSource(mstPartName(rc.path)))
		if file != "" {
			s.serveFile(rc, file, ctOctet)
			return
		}
		h := rc.w.Header()
		rc.commonHeaders(h)
		h.Set("Content-Type", ctOctet)
		stripConditional(rc.r)
		http.ServeContent(rc.w, rc.r, "", time.Time{}, bytes.NewReader(data))
		return
	}

	// Go extension (X13): F_RESOURCE_MST and the client dictionaries that
	// server/client_texts.json, or server/client_texts/, has published (one language's column), from memory, or a
	// part of the dump unchanged under its new name. Without the file taken: nothing
	// answers here.
	if data, file, ok := forge.ClientTextsPart(mstPartName(rc.path)); ok {
		s.log.Info("MST download: " + rc.path + " served from " + forge.ClientTextsOrigin())
		if file != "" {
			s.serveFile(rc, file, ctOctet)
			return
		}
		s.serveBytes(rc, data, ctOctet)
		return
	}
	// Go extension (X19): F_RELOAD_FILE_MST of a seasonal theme switch, from memory.
	// Without a registered switch: nothing answers here.
	if data, ok := themes.ReloadPart(mstPartName(rc.path)); ok {
		s.log.Info("MST download: " + rc.path + " served from themes")
		s.serveBytes(rc, data, ctOctet)
		return
	}
	if data, ok := forge.ClientTextsZip(rc.path); ok {
		s.log.Info("dictionary download: " + rc.path + " served from " + forge.ClientTextsOrigin())
		s.serveBytes(rc, data, fileMime(rc.path))
		return
	}

	// A part published under balance_root comes before document_root, like its manifest
	// in mstVersions().
	if s.d.BalanceRoot != "" {
		if part := findMstPartUnder(filepath.Join(s.d.BalanceRoot, "content"), mstPartName(rc.path)); part != "" {
			s.log.Info("MST download: " + rc.path + " served from " + part + " (balance_root)")
			s.serveFile(rc, part, ctOctet)
			return
		}
	}

	if !s.existsInRoots(rc.path) {
		// An MST part is stored in its table's directory; the client asks for it flat
		// under /mst/.
		if part := findMstPartUnder(filepath.Join(root, "content"), mstPartName(rc.path)); part != "" {
			s.log.Info("MST download: " + rc.path + " served from " + part)
			s.serveFile(rc, part, ctOctet)
			return
		}
		// Lookup by name under content/: internal/content only does it for a path in
		// /content/ (case included, after cleaning); the C++ server does it for every
		// route of this controller.
		if norm := path.Clean("/" + strings.TrimLeft(rc.path, "/")); !strings.HasPrefix(norm, "/content/") {
			if base := path.Base(rc.path); base != "" && base != "." && base != "/" && !strings.Contains(base, "..") {
				s.serveContent(rc, "/content/"+base)
				return
			}
		}
	}
	s.serveContent(rc, rc.path)
}

// existsInRoots reports whether the file exists at the exact path, in one of the content
// roots.
func (s *Server) existsInRoots(requestPath string) bool {
	for _, root := range s.contentRoots() {
		if st, err := storage.Stat(root + requestPath); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func (s *Server) contentRoots() []string {
	if len(s.d.ContentRoots) > 0 {
		return s.d.ContentRoots
	}
	return []string{s.d.DocumentRoot}
}

// serveFile is HttpResponse::newFileResponse(path) with a forced type; never compressed.
func (s *Server) serveFile(rc *reqCtx, file, contentType string) {
	f, err := storage.Open(file)
	if err != nil {
		rc.send(notFound())
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		rc.send(notFound())
		return
	}
	h := rc.w.Header()
	rc.commonHeaders(h)
	h.Set("Content-Type", contentType)
	stripConditional(rc.r)
	http.ServeContent(rc.w, rc.r, st.Name(), st.ModTime(), f)
}

// serveBytes serves a file held in memory (extension X13), like serveFile: always whole,
// never compressed.
func (s *Server) serveBytes(rc *reqCtx, data []byte, contentType string) {
	h := rc.w.Header()
	rc.commonHeaders(h)
	h.Set("Content-Type", contentType)
	stripConditional(rc.r)
	http.ServeContent(rc.w, rc.r, "", time.Time{}, bytes.NewReader(data))
}

// stripConditional: newFileResponse handles neither Range nor If-Modified-Since: the
// response is always the whole file, 200.
func stripConditional(r *http.Request) {
	for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-Unmodified-Since", "If-Match", "If-None-Match"} {
		r.Header.Del(h)
	}
}

// serveContent passes the request to internal/content under the given path. A 404 from
// internal/content becomes drogon's 404 page, recorded in the DLC log.
func (s *Server) serveContent(rc *reqCtx, requestPath string) {
	if s.d.Content == nil {
		rc.send(notFound())
		return
	}
	// Go extension (X41): an event script asked for in a language ("lang=" in the address) that
	// has texts for it. Without that parameter, nothing answers here.
	if s.serveClientScript(rc, requestPath) {
		return
	}
	stripConditional(rc.r)
	r2 := rc.r.Clone(rc.r.Context())
	r2.URL.Path = requestPath
	r2.URL.RawPath = ""
	// drogon's type from the extension; http.ServeContent keeps a type already set
	// (the replacement images set their own).
	rc.w.Header().Set("Content-Type", fileMime(requestPath))
	cw := &contentWriter{rc: rc}
	s.d.Content.ServeHTTP(cw, r2)
	if cw.notFound {
		s.contentNotFound(rc)
	}
}

// contentNotFound is the answer to a file internal/content does not have: drogon's 404 page, and
// the path in the DLC log.
func (s *Server) contentNotFound(rc *reqCtx) {
	// DumpLog does not end its lines: explicit "\n".
	handlers.DlcLog().Str(rc.path).Str("\n")
	rc.send(notFound())
}

// contentWriter is the response of internal/content, with drogon's headers (session cookie,
// server); a 404 is held back to be replaced by drogon's page.
type contentWriter struct {
	rc       *reqCtx
	notFound bool
	wrote    bool
}

func (c *contentWriter) Header() http.Header {
	if c.notFound {
		return http.Header{} // headers of Go's 404 thrown away
	}
	return c.rc.w.Header()
}

func (c *contentWriter) WriteHeader(code int) {
	if c.wrote || c.notFound {
		return
	}
	if code == http.StatusNotFound {
		c.notFound = true
		h := c.rc.w.Header()
		for k := range h {
			delete(h, k)
		}
		return
	}
	c.wrote = true
	c.rc.commonHeaders(c.rc.w.Header())
	c.rc.w.WriteHeader(code)
}

func (c *contentWriter) Write(b []byte) (int, error) {
	if !c.wrote && !c.notFound {
		c.WriteHeader(http.StatusOK)
	}
	if c.notFound {
		return len(b), nil
	}
	return c.rc.w.Write(b)
}

// ReadFrom keeps the direct file sending (sendfile) of http.ServeContent.
func (c *contentWriter) ReadFrom(src io.Reader) (int64, error) {
	if !c.wrote && !c.notFound {
		c.WriteHeader(http.StatusOK)
	}
	if c.notFound {
		return io.Copy(io.Discard, src)
	}
	if rf, ok := c.rc.w.(io.ReaderFrom); ok {
		return rf.ReadFrom(src)
	}
	return io.Copy(c.rc.w, src)
}
