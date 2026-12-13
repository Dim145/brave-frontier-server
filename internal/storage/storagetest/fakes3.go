// Package storagetest is a fake S3 service for tests (internal/storage and its users). The
// bare minimum of the API that the S3 engine uses (bucket HEAD, paginated ListObjectsV2,
// GET with Range, HEAD, PUT, copy, DELETE), in "path" style, without checking signatures.
// StallList leaves listing requests unanswered, as a stalled service does.
package storagetest

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type object struct {
	data  []byte
	etag  string
	mtime time.Time
}

// FakeS3 is an in-memory bucket behind a test HTTP server.
type FakeS3 struct {
	bucket string

	mu      sync.Mutex
	page    int // keys per listing page
	objects map[string]*object
	calls   map[string]int // "GET", "LIST", "HEAD", "PUT", "COPY", "DELETE", "STALL"
	ranges  []string
	stalls  map[string]*stallRule // by listed prefix
	closing chan struct{}
	srv     *httptest.Server
}

// stallRule: the next times listing requests of a prefix get no answer.
type stallRule struct {
	times   int
	headers bool
}

// NewFakeS3 starts the fake service (stopped at the end of the test) with an empty bucket.
func NewFakeS3(t testing.TB, bucket string) *FakeS3 {
	f := &FakeS3{bucket: bucket, page: 1000, objects: map[string]*object{}, calls: map[string]int{},
		stalls: map[string]*stallRule{}, closing: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		close(f.closing) // the stalled requests end
		f.srv.Close()
	})
	return f
}

// StallList makes the next times listing requests of exactly this prefix get no answer, until
// the client gives up: nothing at all, or (headers) the status line, the headers and the start
// of the body. Each counts as a "STALL" request, not as a "LIST".
func (f *FakeS3) StallList(prefix string, times int, headers bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalls[prefix] = &stallRule{times: times, headers: headers}
}

// stall holds a listing request picked by StallList until the client gives up; false: not
// picked.
func (f *FakeS3) stall(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	if r.Method != http.MethodGet || q.Get("list-type") != "2" {
		return false
	}
	f.mu.Lock()
	rule := f.stalls[q.Get("prefix")]
	picked := rule != nil && rule.times > 0
	if picked {
		rule.times--
		f.calls["STALL"]++
	}
	f.mu.Unlock()
	if !picked {
		return false
	}
	if rule.headers {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, xml.Header+"<ListBucketResult>")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	select {
	case <-r.Context().Done():
	case <-f.closing:
	}
	return true
}

// Endpoint returns host:port of the fake service (BF_S3_ENDPOINT).
func (f *FakeS3) Endpoint() string {
	u, _ := url.Parse(f.srv.URL)
	return u.Host
}

// SetPage sets the number of keys per listing page (pagination).
func (f *FakeS3) SetPage(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.page = n
}

// Put writes an object (ETag: MD5 of the content, like S3).
func (f *FakeS3) Put(key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.putLocked(key, data)
}

func (f *FakeS3) putLocked(key string, data []byte) *object {
	sum := md5.Sum(data)
	o := &object{data: append([]byte(nil), data...), etag: hex.EncodeToString(sum[:]),
		mtime: time.Now().UTC().Truncate(time.Millisecond)}
	f.objects[key] = o
	return o
}

// Get returns the content of an object.
func (f *FakeS3) Get(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), o.data...), true
}

// Delete deletes an object.
func (f *FakeS3) Delete(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
}

// Count returns the number of requests of one kind ("GET", "LIST", "HEAD", "PUT", "COPY",
// "DELETE").
func (f *FakeS3) Count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind]
}

// Total returns the number of requests received.
func (f *FakeS3) Total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

// Ranges returns the Range headers received, in order.
func (f *FakeS3) Ranges() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ranges...)
}

func (f *FakeS3) fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func (f *FakeS3) serve(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
	if parts[0] != f.bucket {
		f.fail(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	if len(parts) == 1 || parts[1] == "" {
		if f.stall(w, r) {
			return
		}
		f.serveBucket(w, r)
		return
	}
	key := parts[1]
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if r.Method == http.MethodGet {
			f.calls["GET"]++
		} else {
			f.calls["HEAD"]++
		}
		o, ok := f.objects[key]
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		body := o.data
		status := http.StatusOK
		h := w.Header()
		if rg := r.Header.Get("Range"); rg != "" {
			f.ranges = append(f.ranges, rg)
			start, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"), 10, 64)
			if err != nil || start >= int64(len(o.data)) {
				f.fail(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
				return
			}
			body = o.data[start:]
			status = http.StatusPartialContent
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(o.data)-1, len(o.data)))
		}
		h.Set("Content-Length", strconv.Itoa(len(body)))
		h.Set("ETag", `"`+o.etag+`"`)
		h.Set("Last-Modified", o.mtime.Format(http.TimeFormat))
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Accept-Ranges", "bytes")
		w.WriteHeader(status)
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	case http.MethodPut:
		if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
			f.calls["COPY"]++
			src, _ = url.PathUnescape(src)
			src = strings.TrimPrefix(strings.TrimPrefix(src, "/"), f.bucket+"/")
			o, ok := f.objects[src]
			if !ok {
				f.fail(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			n := f.putLocked(key, o.data)
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><CopyObjectResult><LastModified>%s</LastModified><ETag>"%s"</ETag></CopyObjectResult>`,
				n.mtime.Format("2006-01-02T15:04:05.000Z"), n.etag)
			return
		}
		f.calls["PUT"]++
		data, err := io.ReadAll(r.Body)
		if err != nil {
			f.fail(w, http.StatusBadRequest, "IncompleteBody")
			return
		}
		n := f.putLocked(key, data)
		w.Header().Set("ETag", `"`+n.etag+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		f.calls["DELETE"]++
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		f.fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

type listResult struct {
	XMLName               xml.Name       `xml:"ListBucketResult"`
	Name                  string         `xml:"Name"`
	Prefix                string         `xml:"Prefix"`
	Delimiter             string         `xml:"Delimiter,omitempty"`
	StartAfter            string         `xml:"StartAfter,omitempty"`
	KeyCount              int            `xml:"KeyCount"`
	MaxKeys               int            `xml:"MaxKeys"`
	IsTruncated           bool           `xml:"IsTruncated"`
	ContinuationToken     string         `xml:"ContinuationToken,omitempty"`
	NextContinuationToken string         `xml:"NextContinuationToken,omitempty"`
	Contents              []listObject   `xml:"Contents"`
	CommonPrefixes        []commonPrefix `xml:"CommonPrefixes"`
}

type commonPrefix struct {
	Prefix string `xml:"Prefix"`
}

type listObject struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int    `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

func (f *FakeS3) serveBucket(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodHead:
		f.calls["HEAD"]++
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		f.calls["LIST"]++
		q := r.URL.Query()
		prefix, token, delim, startAfter := q.Get("prefix"), q.Get("continuation-token"), q.Get("delimiter"), q.Get("start-after")
		start := startAfter
		if token > start {
			start = token
		}
		// The entries, in key order: objects, and common prefixes with a delimiter (each
		// once).
		seen := map[string]bool{}
		var entries []string
		for k := range f.objects {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			e := k
			if delim != "" {
				if i := strings.Index(k[len(prefix):], delim); i >= 0 {
					e = k[:len(prefix)+i+len(delim)]
				}
			}
			if e > start && !seen[e] {
				seen[e] = true
				entries = append(entries, e)
			}
		}
		sort.Strings(entries)
		res := listResult{Name: f.bucket, Prefix: prefix, Delimiter: delim, StartAfter: startAfter, MaxKeys: f.page,
			ContinuationToken: token}
		if len(entries) > f.page {
			entries = entries[:f.page]
			res.IsTruncated = true
			res.NextContinuationToken = entries[len(entries)-1]
		}
		for _, e := range entries {
			o, ok := f.objects[e]
			if !ok || (delim != "" && strings.HasSuffix(e, delim) && strings.Contains(e[len(prefix):], delim)) {
				res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{Prefix: e})
				continue
			}
			res.Contents = append(res.Contents, listObject{Key: e, LastModified: o.mtime.Format("2006-01-02T15:04:05.000Z"),
				ETag: `"` + o.etag + `"`, Size: len(o.data), StorageClass: "STANDARD"})
		}
		res.KeyCount = len(res.Contents) + len(res.CommonPrefixes)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, xml.Header)
		_ = xml.NewEncoder(w).Encode(res)
	default:
		f.fail(w, http.StatusNotImplemented, "NotImplemented")
	}
}
