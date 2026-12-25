package main

// HTTP client of one side (A or B): guest login, encrypted game requests, plain calls.
// The headers are those of the Android client captured in phase 0 (no cookie).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/crypto"
	"bfserver/internal/protocol"
)

// side is the state of one side during a run.
type side struct {
	label   string // "A" or "B"
	base    string // base URL, without trailing /
	client  *http.Client
	vars    *vars
	aliases *aliasTable

	altvid    string // device ids specific to the run: new account
	androidID string
	loggedIn  bool
}

func newSide(label, base string, timeout time.Duration, defaults map[string]string) *side {
	s := &side{
		label:   label,
		base:    strings.TrimRight(base, "/"),
		client:  &http.Client{Timeout: timeout},
		vars:    &vars{values: map[string]*Value{}, defaults: defaults},
		aliases: newAliasTable(),
	}
	s.altvid = randomUUID()
	s.androidID = randomHex(8)
	s.vars.values["altvid"] = NewString(s.altvid)
	s.vars.values["android_id"] = NewString(s.androidID)
	return s
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomUUID() string {
	h := randomHex(16)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// exchange is the result of a call: request sent, response document, error.
type exchange struct {
	sent []byte // body sent, decrypted (for -out)
	url  string
	doc  *Value // response: {"_http": {...}, …} with the payload decrypted in place
	err  error
	dur  time.Duration
}

// gamePath is the route of the game requests.
const gamePath = "/bf/gme/action.php"

// do sends an HTTP request and builds the response document.
func (s *side) do(ctx context.Context, method, rawURL string, body []byte, header http.Header) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header = header
	if body == nil {
		req.ContentLength = 0
	}
	resp, err := s.client.Do(req) // gzip accepted and decompressed by the transport
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if strings.EqualFold(req.URL.Path, gamePath) {
		// Intended deviation E61: the Go server ends its game answers with a zero byte.
		data = bytes.TrimSuffix(data, []byte{0})
	}
	return resp, data, err
}

// httpInfo is the "_http" pseudo-group compared with the response.
func httpInfo(resp *http.Response) *Value {
	o := NewObject()
	o.Set("status", NewNumber(int64(resp.StatusCode)))
	o.Set("content_type", NewString(resp.Header.Get("Content-Type")))
	return o
}

// rawDoc represents a response that cannot be read as JSON.
func rawDoc(info *Value, data []byte) *Value {
	doc := NewObject()
	doc.Set("_http", info)
	doc.Set("_raw", NewString(shorten(string(data), 4000)))
	return doc
}

// withHTTP puts "_http" at the head of an object document (or wraps another value).
func withHTTP(info, v *Value) *Value {
	doc := NewObject()
	doc.Set("_http", info)
	if v.Kind == KObject {
		doc.Obj = append(doc.Obj, v.Obj...)
	} else {
		doc.Set("_value", v)
	}
	return doc
}

// login does a guest login with the side's device: new account the first time,
// new token afterwards. Updates {{gumi_user_id}} and {{token}}.
func (s *side) login(ctx context.Context, overrides map[string]string) exchange {
	params := [][2]string{ // Android client order
		{"dn", "SM-F946B"},
		{"dp", "Android"},
		{"vid", "00000000-0000-0000-0000-000000000000"},
		{"v", "17"},
		{"ak", "0839899613932562"},
		{"device_id", ""},
		{"altvid", s.altvid},
		{"identifiers", `{"android_id":"` + s.androidID + `"}`},
		{"daid", "00000000-0000-0000-0000-000000000000"},
	}
	for i, p := range params {
		if v, ok := overrides[p[0]]; ok && p[0] != "altvid" && p[0] != "identifiers" {
			params[i][1] = v
		}
	}
	var q []string
	for _, p := range params {
		q = append(q, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
	}
	u := s.base + "/accounts/guest/login/?" + strings.Join(q, "&")
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Accept", "application/json; charset=utf-8")
	h.Set("GCLIENTID", "Android_sg.gumi.bravefrontdev")

	start := time.Now()
	ex := exchange{url: u}
	resp, data, err := s.do(ctx, http.MethodGet, u, nil, h)
	ex.dur = time.Since(start)
	if err != nil {
		ex.err = err
		return ex
	}
	info := httpInfo(resp)
	v, err := ParseJSON(data)
	if err != nil {
		ex.doc = rawDoc(info, data)
		ex.err = fmt.Errorf("guest login: non-JSON response (HTTP %d)", resp.StatusCode)
		return ex
	}
	ex.doc = withHTTP(info, v)
	tok, _ := v.Get("token")
	uid, _ := v.Get("game_user_id")
	if tok == nil || uid == nil || tok.Text() == "" || uid.Text() == "" {
		ex.err = fmt.Errorf("guest login rejected: %s", v.Preview(200))
		return ex
	}
	s.vars.values["token"] = NewString(tok.Text())
	s.vars.values["gumi_user_id"] = NewString(uid.Text())
	s.loggedIn = true
	return ex
}

// game sends a game request: body (groups) encrypted with the request's key, then
// response decrypted in place in the envelope.
func (s *side) game(ctx context.Context, st *Step, seq string) exchange {
	ex := exchange{}
	body, err := s.vars.expand(st.body)
	if err != nil {
		ex.err = fmt.Errorf("template: %w", err)
		return ex
	}
	plain := body.AppendJSON(nil)
	ex.sent = plain
	env := NewObject()
	hdr := NewObject()
	hdr.Set(protocol.FieldClientSeq, NewString(seq))
	hdr.Set(protocol.FieldRequestID, NewString(st.id))
	env.Set(protocol.GroupHeader, hdr)
	payload := NewObject()
	payload.Set(protocol.FieldPayload, NewString(crypto.EncryptECB(st.info.Key, plain)))
	env.Set(protocol.GroupBody, payload)

	path := st.Path
	if path == "" {
		path = gamePath
	}
	ex.url = s.base + path
	h := http.Header{}
	h.Set("Accept", "*/*")
	h.Set("Accept-Language", "en")
	h.Set("User-Agent", "android")
	h.Set("Content-Type", "application/x-www-form-urlencoded")

	start := time.Now()
	resp, data, err := s.do(ctx, http.MethodPost, ex.url, env.AppendJSON(nil), h)
	ex.dur = time.Since(start)
	if err != nil {
		ex.err = err
		return ex
	}
	info := httpInfo(resp)
	doc, err := ParseJSON(data)
	if err != nil || doc.Kind != KObject {
		ex.doc = rawDoc(info, data) // drogon HTTP error, empty body…
		return ex
	}
	if b, ok := doc.Get(protocol.GroupBody); ok && b.Kind == KObject {
		if p, ok := b.Get(protocol.FieldPayload); ok && p.Kind == KString {
			groups, err := decryptGroups(st.info.Key, p.Str)
			if err != nil {
				doc.Set("_bfdiff_error", NewString("decryption: "+err.Error()))
			} else {
				doc.Set(protocol.GroupBody, groups)
			}
		}
	}
	ex.doc = withHTTP(info, doc)
	return ex
}

func decryptGroups(key, b64 string) (*Value, error) {
	plain, err := crypto.DecryptECB(key, b64)
	if err != nil {
		return nil, err
	}
	return ParseJSON(plain)
}

// httpStep makes a plain call (discovery, featureCheck…) and decodes the response.
func (s *side) httpStep(ctx context.Context, st *Step) exchange {
	ex := exchange{}
	path, err := s.vars.expandString(st.Path)
	if err != nil {
		ex.err = fmt.Errorf("template: %w", err)
		return ex
	}
	body, err := s.vars.expandString(st.bodyText)
	if err != nil {
		ex.err = fmt.Errorf("template: %w", err)
		return ex
	}
	method := st.Method
	if method == "" {
		method = http.MethodGet
	}
	ex.url = s.base + path
	var payload []byte
	h := http.Header{}
	if body != "" || method == http.MethodPost {
		payload = []byte(body)
		ex.sent = payload
		h.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	h.Set("User-Agent", "android")

	start := time.Now()
	resp, data, err := s.do(ctx, method, ex.url, payload, h)
	ex.dur = time.Since(start)
	if err != nil {
		ex.err = err
		return ex
	}
	info := httpInfo(resp)
	switch st.Decode {
	case "text":
		ex.doc = withHTTP(info, NewString(string(data)))
	case "base64json":
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err == nil {
			if v, err := ParseJSON(raw); err == nil {
				ex.doc = withHTTP(info, v)
				return ex
			}
		}
		ex.doc = rawDoc(info, data)
	default: // json, dls
		v, err := ParseJSON(data)
		if err != nil {
			ex.doc = rawDoc(info, data)
			return ex
		}
		if st.Decode == "dls" {
			if sree, ok := v.Get("SREE"); ok && sree.Kind == KString {
				if plain, err := crypto.DecryptDLS(sree.Str); err == nil {
					if inner, err := ParseJSON(plain); err == nil {
						v.Set("SREE", inner)
					}
				}
			}
		}
		ex.doc = withHTTP(info, v)
	}
	return ex
}

// groupsOf returns the part of a response where captures are read: the decrypted groups
// of a game response, otherwise the whole document.
func groupsOf(st *Step, doc *Value) *Value {
	if st.Kind == StepGame {
		if g, ok := doc.Get(protocol.GroupBody); ok {
			return g
		}
	}
	return doc
}

// errorText summarizes the error group of a game response (b5PH6mZa), if there is one.
func errorText(doc *Value) string {
	e, ok := doc.Get(protocol.GroupError)
	if !ok {
		return ""
	}
	msg, _ := e.Get("ZC0msu2L")
	cmd, _ := e.Get("iPD12YCr")
	s := "error"
	if cmd != nil {
		s += " (command " + cmd.Text() + ")"
	}
	if msg != nil {
		s += " \"" + msg.Text() + "\""
	}
	return s
}

// defaultSeq gives a client counter when the scenario does not set one.
func defaultSeq(i int) string { return strconv.Itoa(100000 + 7919*i) }
