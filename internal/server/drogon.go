package server

// What drogon 1.9.12 does around the C++ controllers, read in its sources and
// checked on the oracle: decoding of the path and parameters, default response,
// gzip compression, 404 page, session cookie.

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

// Content types (drogon's ContentType and their string).
const (
	ctHTML  = "text/html; charset=utf-8"        // CT_TEXT_HTML, the default of newHttpResponse()
	ctJSON  = "application/json; charset=utf-8" // CT_APPLICATION_JSON
	ctPlain = "text/plain; charset=utf-8"       // CT_TEXT_PLAIN
	ctOctet = "application/octet-stream"        // CT_APPLICATION_OCTET_STREAM
)

// serverHeader is the "server" header that drogon adds to every response.
// Identical to the C++: kept as is, the client does not read it.
const serverHeader = "drogon/1.9.12"

// notFoundPage is drogon's NotFound::genText, the 404 page (572 bytes, identical to the
// oracle).
var notFoundPage = []byte("<html>\n<head><title>404 Not Found</title></head>\n" +
	"<body bgcolor=\"white\" text=\"black\">\n<center><h1>404 Not Found</h1></center>\n" +
	"<hr><center>drogon/1.9.12</center>\n</body>\n</html>\n" +
	strings.Repeat("<!-- a padding to disable MSIE and Chrome friendly error page -->\n", 6))

// response is a drogon HttpResponse, built in memory then sent by send.
type response struct {
	status      int
	contentType string      // type string; "": no header
	compress    bool        // contentType() < CT_APPLICATION_OCTET_STREAM: gzip allowed
	headers     [][2]string // addHeader
	body        []byte
}

// newResponse is HttpResponse::newHttpResponse(), 200 and text/html.
func newResponse() *response {
	return &response{status: http.StatusOK, contentType: ctHTML, compress: true}
}

// setContentType is setContentTypeCode. Text types are compressed, the others are not.
func (r *response) setContentType(ct string) {
	r.contentType = ct
	r.compress = ct != ctOctet
}

// statusResponse is getCustomErrorHandler()(code, req) by default: empty body, text/html.
func statusResponse(code int) *response {
	r := newResponse()
	r.status = code
	return r
}

// notFound is HttpResponse::newNotFoundResponse().
func notFound() *response {
	r := newResponse()
	r.status = http.StatusNotFound
	r.body = notFoundPage
	return r
}

// shouldCompress is getCompressedResponse of HttpServer.cc. gzip if the client accepts it
// (plain search for "gzip" in Accept-Encoding, ignoring q), except HEAD, for a body of
// 1,024 bytes or more of a text type. Brotli is disabled (use_brotli).
func shouldCompress(req *http.Request, resp *response, head bool) bool {
	return !head && resp.compress && len(resp.body) >= 1024 &&
		strings.Contains(req.Header.Get("Accept-Encoding"), "gzip")
}

func gzipBody(body []byte) []byte {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write(body)
	_ = zw.Close()
	return b.Bytes()
}

// requestPath returns the path and the query string like
// HttpRequestParser::processRequestLine: the raw target cut at the first '?', the path
// decoded by urlDecode (where '+' becomes a space), without normalising '.', '..' or
// repeated '/'.
func requestPath(r *http.Request) (path, query string) {
	target := r.RequestURI
	if target == "" { // request built by hand (tests)
		target = r.URL.RequestURI()
	}
	slash := strings.IndexByte(target, '/')
	if slash > 0 && slash+1 < len(target) && target[slash+1] == '/' {
		// Absolute form "http://host/path": the scheme comes first.
		if i := strings.IndexByte(target[slash+2:], '/'); i >= 0 {
			slash += 2 + i
		} else {
			slash = -1
		}
	}
	if slash < 0 {
		return "/", ""
	}
	target = target[slash:]
	raw := target
	if q := strings.IndexByte(target, '?'); q >= 0 {
		raw, query = target[:q], target[q+1:]
	}
	return urlDecode(raw), query
}

// urlDecode is drogon::utils::urlDecode. '+' becomes a space; a '%' not followed by two
// hexadecimal digits stays as is.
func urlDecode(s string) string {
	if !strings.ContainsAny(s, "%+") {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '+':
			out = append(out, ' ')
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			out = append(out, unhex(s[i+1])<<4|unhex(s[i+2]))
			i += 2
		default:
			out = append(out, c)
		}
	}
	return string(out)
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}
	return c - 'A' + 10
}

// lowerASCII is std::transform(…, tolower) in the C locale.
func lowerASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

func isSpaceC(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// parseParameters is HttpRequestImpl::parseParameters: the parameters of the query string
// then, if the type is empty or application/x-www-form-urlencoded, those of the body.
// Identical to drogon: the last value of a key wins; a key without '=' is created empty
// without overwriting a value already read; leading blanks of a key are removed.
func parseParameters(query, contentType string, body []byte) map[string]string {
	params := map[string]string{}
	one := func(coo string) {
		if eq := strings.IndexByte(coo, '='); eq >= 0 {
			key := coo[:eq]
			for len(key) > 0 && isSpaceC(key[0]) {
				key = key[1:]
			}
			params[urlDecode(key)] = urlDecode(coo[eq+1:])
			return
		}
		k := urlDecode(coo)
		if _, ok := params[k]; !ok {
			params[k] = "" // parameters_[key]: created empty, never overwritten
		}
	}
	parse := func(input string) {
		pos := 0
		for pos < len(input) && (input[pos] == '?' || isSpaceC(input[pos])) {
			pos++
		}
		value := input[pos:]
		for {
			amp := strings.IndexByte(value, '&')
			if amp < 0 {
				break
			}
			one(value[:amp]) // an empty segment creates the key ""
			value = value[amp+1:]
		}
		if len(value) > 0 { // the empty final segment is ignored
			one(value)
		}
	}
	if query != "" {
		parse(query)
	}
	if len(body) > 0 {
		ct := lowerASCII(contentType)
		if ct == "" || strings.Contains(ct, "application/x-www-form-urlencoded") {
			parse(string(body))
		}
	}
	return params
}

// newSessionID is utils::getUuid(), a random lowercase UUID with its dashes.
func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40 // version 4
	b[8] = b[8]&0x3f | 0x80 // RFC 4122 variant
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// sessionCookie is Cookie("JSESSIONID", id) with Path=/ (HttpOnly by default).
func sessionCookie(id string) string {
	return "JSESSIONID=" + id + "; Path=/; HttpOnly"
}

// send writes the response: handleSessionForResponse (cookie), headers, compression,
// Content-Length always present (drogon never sends chunked here). Go adds Date and handles
// Connection (HTTP/1.0, "Connection: close") like drogon.
func (rc *reqCtx) send(resp *response) {
	h := rc.w.Header()
	rc.commonHeaders(h)
	if resp.contentType != "" {
		h.Set("Content-Type", resp.contentType)
	}
	for _, kv := range resp.headers {
		h.Add(kv[0], kv[1])
	}
	body := resp.body
	if shouldCompress(rc.r, resp, rc.head) {
		body = gzipBody(body)
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	rc.w.WriteHeader(resp.status)
	if !rc.head {
		_, _ = rc.w.Write(body)
	}
}

// commonHeaders adds what drogon adds to every response, files included. An HTTP/1.0
// request without keep-alive gets "connection: close" (Go would close without saying so).
func (rc *reqCtx) commonHeaders(h http.Header) {
	h.Set("Server", serverHeader)
	if rc.setCookie {
		h.Add("Set-Cookie", sessionCookie(rc.session.ID()))
	}
	if !rc.r.ProtoAtLeast(1, 1) && !strings.EqualFold(rc.r.Header.Get("Connection"), "keep-alive") {
		h.Set("Connection", "close")
	}
}
