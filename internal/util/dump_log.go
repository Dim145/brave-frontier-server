package util

// Port of utils/DumpLog.hpp: a raw log in a file, flushed on every write (HTTP logs and
// dlc_404.log of GimuServer). The file goes through internal/storage: under the root of an S3
// bucket, it is uploaded in chunks.

import (
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/storage"
)

// DumpLog is the C++ DumpLog. The zero value is closed: writes are ignored until Open has
// succeeded.
type DumpLog struct {
	mu   sync.Mutex
	f    storage.File
	open bool
	// limit: maximum bytes written since opening (0: unbounded, like the C++ server);
	// written: written so far (OpenLimited).
	limit, written int64
}

// Bounds of a log kept open (OpenLimited: dlc_404.log). Review 127 (4-07): each game file not
// found adds the requested path to it, which the client chooses. On S3, an open file stays whole
// in memory and is uploaded whole on each send: unbounded, memory and the uploaded volume grew
// without end (the local disk, for its part, filled up).
const (
	// DlcLogMaxBytes: the maximum size of dlc_404.log; beyond it, a line says the log is full
	// and the rest is not written (until the next startup).
	DlcLogMaxBytes int64 = 1 << 20
	// limitedMaxWrite: a write to a bounded log (a path) is cut to this size.
	limitedMaxWrite = 256
)

// Open opens (and truncates, like std::ofstream) the file and starts logging.
func (l *DumpLog) Open(fileName string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
	}
	f, err := storage.OpenFile(fileName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	l.f, l.open = f, err == nil
	l.limit, l.written = 0, 0
}

// OpenLimited: Open, for a log kept open for a long time (dlc_404.log): at most max bytes
// written, each write cut to limitedMaxWrite bytes ("…" appended). Go extension (review 127,
// 4-07); the C++ server had no bound.
func (l *DumpLog) OpenLimited(fileName string, max int64) {
	l.Open(fileName)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limit = max
}

// IsOpen is isOpen().
func (l *DumpLog) IsOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.open
}

// Close is the destructor (m_log.close()).
func (l *DumpLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open = false
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Str writes a string (operator<< on a string).
func (l *DumpLog) Str(s string) *DumpLog {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.open {
		return l
	}
	if l.limit > 0 {
		if l.written >= l.limit {
			return l // full: the line that says so is already written
		}
		if len(s) > limitedMaxWrite {
			s = s[:limitedMaxWrite] + "…"
		}
		if l.written+int64(len(s)) > l.limit {
			s = "\n[log full: " + strconv.FormatInt(l.limit, 10) + " bytes; the rest is not written]\n"
			l.written = l.limit
		} else {
			l.written += int64(len(s))
		}
	}
	_, _ = io.WriteString(l.f, s)
	return l
}

// Int writes an integer like std::to_string.
func (l *DumpLog) Int(v int64) *DumpLog { return l.Str(strconv.FormatInt(v, 10)) }

// Uint writes an unsigned integer like std::to_string.
func (l *DumpLog) Uint(v uint64) *DumpLog { return l.Str(strconv.FormatUint(v, 10)) }

// Float writes a double like std::to_string (printf "%f").
func (l *DumpLog) Float(v float64) *DumpLog { return l.Str(strconv.FormatFloat(v, 'f', 6, 64)) }

// Map writes a drogon::SafeStringMap: "key=k,value=v\n" per entry.
// The order of an unordered_map is not reproducible: the keys are sorted.
func (l *DumpLog) Map(m map[string]string) *DumpLog {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		l.Str("key=").Str(k).Str(",value=").Str(m[k]).Str("\n")
	}
	return l
}

// sensitiveHeaders: the headers whose value a dump never keeps (review 127, 2-08): cookies and
// authentication.
var sensitiveHeaders = [...]string{"cookie", "authorization", "proxy-authorization"}

// redactedValue: "<redacted>" in place of a non-empty value.
func redactedValue(v string) string {
	if v == "" {
		return v
	}
	return "<redacted>"
}

// Request writes operator<<(HttpRequestPtr): path, method, cookies, parameters, headers (names
// in lower case, like drogon) and body.
func (l *DumpLog) Request(r *http.Request, body []byte) *DumpLog {
	return l.RequestMasked(r, body)
}

// RequestMasked: Request, with the non-empty value of each named parameter replaced by
// "<redacted>", and the body by its size alone if it names one of them.
//
// Intended deviation (E21): the dump of the guest login (guestLogin) wrote in clear device_id,
// vid, altvid and identifiers, which are enough to log into the account.
//
// Review 127 (2-08): the value of each cookie and that of the headers carrying authentication
// (sensitiveHeaders) are always masked: an admin session cookie, sent to the same domain
// (BF_WEB_ADMIN_PREFIX), does not go into a dump.
func (l *DumpLog) RequestMasked(r *http.Request, body []byte, masked ...string) *DumpLog {
	cookies := map[string]string{}
	for _, c := range r.Cookies() {
		cookies[c.Name] = redactedValue(c.Value)
	}
	params := map[string]string{}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			params[k] = v[0]
		}
	}
	if r.PostForm != nil {
		for k, v := range r.PostForm {
			if len(v) > 0 {
				params[k] = v[0]
			}
		}
	}
	headers := map[string]string{}
	for k, v := range r.Header {
		name := strings.ToLower(k)
		headers[name] = strings.Join(v, ",")
		if slices.Contains(sensitiveHeaders[:], name) {
			headers[name] = redactedValue(headers[name])
		}
	}
	shownBody := string(body)
	for _, k := range masked {
		if params[k] != "" {
			params[k] = "<redacted>"
		}
		if strings.Contains(shownBody, k) {
			shownBody = "<redacted: " + strconv.Itoa(len(body)) + " bytes>"
		}
	}
	return l.Str("request dump: ").Str(r.URL.Path).Str(" (").Str(r.Method).Str(")\n").
		Str("Cookies:\n").Map(cookies).
		Str("Parameters:\n").Map(params).
		Str("Headers:\n").Map(headers).
		Str("Body:\n").Str(shownBody)
}
