package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/crypto"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { handlers.SetLogger(quiet) }

// testServer returns a server on a temporary document_root.
func testServer(t *testing.T, files map[string]string) (*Server, string) {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	cs, err := content.New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	dls, err := NewDls(DlsConfig{PublicHost: "192.0.2.23:9960", GameVersion: 21900, Wallpaper: "/wallpaper/title_logo20151028.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	feat := &packets.FeatureCheck{}
	return New(Deps{
		Log: quiet, Content: cs, ContentRoots: []string{root}, DocumentRoot: root,
		Dls: dls, Feature: func() *packets.FeatureCheck { return feat }, FpsCap: func() uint32 { return 60 },
		SessionTimeout: 20 * time.Minute,
	}), root
}

type result struct {
	status int
	header http.Header
	body   []byte
}

func do(s *Server, method, target string, body string, hdr ...string) result {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RequestURI = target // the raw target, as net/http receives it
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return result{w.Code, w.Header(), w.Body.Bytes()}
}

func TestNotFoundPage(t *testing.T) {
	// Page taken from the oracle: 572 bytes.
	if len(notFoundPage) != 572 {
		t.Fatalf("404 page: %d bytes", len(notFoundPage))
	}
	s, _ := testServer(t, nil)
	for _, p := range []string{"/inexistant", "/", "/favicon.ico", "/dls/", "/accounts/game_user/update", "/content/absent.csv"} {
		r := do(s, http.MethodGet, p, "")
		if r.status != 404 || !bytes.Equal(r.body, notFoundPage) || r.header.Get("Content-Type") != ctHTML {
			t.Errorf("%s: %d %q %q", p, r.status, r.header.Get("Content-Type"), r.body)
		}
	}
}

func TestRoutesAndMethods(t *testing.T) {
	s, root := testServer(t, map[string]string{"content/area/a.jpg": "jpg"})
	cases := []struct {
		method, path string
		status       int
		ctype        string
		body         string
	}{
		{"GET", "/bf/gme/maintenanceClient.php", 200, ctHTML, ""},
		{"GET", "/BF/GME/MAINTENANCECLIENT.PHP", 200, ctHTML, ""},
		{"GET", "/offline_mod/fps_cap", 200, ctPlain, "60"},
		{"GET", "/accounts/game_user/update/?x=1", 200, ctJSON, `{"status":"successful"}`},
		{"GET", "/accounts/guest/get/", 200, ctJSON, `{"status":"not exist"}`},
		{"GET", "/bf/web/terms.htm", 200, ctHTML, webTermsData},
		{"GET", "/bf/gme/action.php", 405, ctHTML, ""},
		{"HEAD", "/bf/gme/action.php", 405, ctHTML, ""},
		{"PUT", "/dls", 405, ctHTML, ""},
		{"POST", "/accounts/guest/login/", 405, ctHTML, ""},
		{"OPTIONS", "/bf/gme/action.php", 403, ctHTML, ""},
		{"POST", "/content/area/a.jpg", 405, ctHTML, ""}, // regex route: GET only
		{"OPTIONS", "/content/area/a.jpg", 405, ctHTML, ""},
		{"POST", "/content/absent.png", 404, ctHTML, string(notFoundPage)},
		{"GET", "/a/../../x", 403, ctHTML, ""},
		{"GET", "/content/area/a.jpg", 200, "image/jpeg", "jpg"},
		{"GET", "/CONTENT/area/a.jpg", 200, "image/jpeg", "jpg"},
		{"GET", "//content/area/a.jpg", 200, "image/jpeg", "jpg"},
		{"GET", "/content/../../secret", 404, ctHTML, ""}, // outside document_root: empty 404
	}
	for _, c := range cases {
		r := do(s, c.method, c.path, "")
		if r.status != c.status || r.header.Get("Content-Type") != c.ctype || (c.method != "HEAD" && string(r.body) != c.body) {
			t.Errorf("%s %s: %d %q %q", c.method, c.path, r.status, r.header.Get("Content-Type"), r.body)
		}
		if r.header.Get("Server") != "drogon/1.9.12" {
			t.Errorf("%s %s: server header %q", c.method, c.path, r.header.Get("Server"))
		}
	}
	_ = root
}

func TestServerTimeAndDailyLogin(t *testing.T) {
	s, _ := testServer(t, nil)
	r := do(s, http.MethodGet, "/bf/gme/action/getServerTime.php", "")
	if !regexp.MustCompile(`^\d{10}$`).Match(r.body) || r.header.Get("Content-Type") != ctHTML {
		t.Errorf("getServerTime: %q %q", r.body, r.header.Get("Content-Type"))
	}
	r = do(s, http.MethodPost, "/bf/gme/action/Daily_login.php", "")
	if string(r.body) != dailyLoginBody || r.header.Get("Content-Type") != ctJSON {
		t.Errorf("Daily_login: %q", r.header.Get("Content-Type"))
	}
	if src, err := os.ReadFile("../../upstream/bf-private-server/server/gimuserver/controller/GmeController.cpp"); err == nil {
		if !bytes.Contains(src, []byte(`p->setBody("`+dailyLoginBody+`");`)) {
			t.Error("Daily_login: body differs from GmeController.cpp")
		}
	}
	if src, err := os.ReadFile("../../upstream/bf-private-server/server/gimuserver/controller/WebTerms.hpp"); err == nil {
		if !bytes.Contains(src, []byte(`R"AADATA(`+webTermsData+`)AADATA"`)) {
			t.Error("terms.htm: differs from WebTerms.hpp")
		}
	}
}

func TestSessionCookie(t *testing.T) {
	s, _ := testServer(t, nil)
	r := do(s, http.MethodGet, "/offline_mod/fps_cap", "")
	c := r.header.Get("Set-Cookie")
	m := regexp.MustCompile(`^JSESSIONID=([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}); Path=/; HttpOnly$`).FindStringSubmatch(c)
	if m == nil {
		t.Fatalf("Set-Cookie: %q", c)
	}
	// Cookie present (even unknown): no new Set-Cookie.
	for _, v := range []string{m[1], "abc"} {
		if r := do(s, http.MethodGet, "/offline_mod/fps_cap", "", "Cookie", "JSESSIONID="+v); r.header.Get("Set-Cookie") != "" {
			t.Errorf("cookie %s: Set-Cookie %q", v, r.header.Get("Set-Cookie"))
		}
	}
	// Empty cookie: new session. 404 and 405 also carry the cookie.
	for _, p := range []string{"/inexistant", "/bf/gme/action.php"} {
		if r := do(s, http.MethodGet, p, "", "Cookie", "JSESSIONID="); r.header.Get("Set-Cookie") == "" {
			t.Errorf("%s: no Set-Cookie", p)
		}
	}
	// The session is found again by its id.
	a := s.sessions.get("x", time.Now())
	if s.sessions.get("x", time.Now()) != a || s.sessions.get("x", time.Now().Add(21*time.Minute)) == a {
		t.Error("session: reuse or expiry")
	}
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestGzip(t *testing.T) {
	s, _ := testServer(t, map[string]string{"content/x/big.csv": strings.Repeat("a,b\n", 1000)})
	r := do(s, http.MethodPost, "/bf/gme/action/Daily_login.php", "", "Accept-Encoding", "deflate, gzip")
	if r.header.Get("Content-Encoding") != "gzip" || string(gunzip(t, r.body)) != dailyLoginBody {
		t.Fatalf("gzip: %q", r.header.Get("Content-Encoding"))
	}
	if r.header.Get("Content-Length") != strconv.Itoa(len(r.body)) {
		t.Errorf("Content-Length %s for %d bytes", r.header.Get("Content-Length"), len(r.body))
	}
	// No gzip: client that does not accept it, body < 1,024 bytes, HEAD, files.
	if r := do(s, http.MethodPost, "/bf/gme/action/Daily_login.php", ""); r.header.Get("Content-Encoding") != "" {
		t.Error("gzip without Accept-Encoding")
	}
	if r := do(s, http.MethodGet, "/offline_mod/fps_cap", "", "Accept-Encoding", "gzip"); r.header.Get("Content-Encoding") != "" {
		t.Error("gzip of a small body")
	}
	if r := do(s, http.MethodGet, "/content/x/big.csv", "", "Accept-Encoding", "gzip"); r.header.Get("Content-Encoding") != "" ||
		r.header.Get("Content-Type") != "text/csv; charset=utf-8" {
		t.Errorf("file: %q %q", r.header.Get("Content-Encoding"), r.header.Get("Content-Type"))
	}
}

func TestGameEnvelope(t *testing.T) {
	s, _ := testServer(t, nil)
	cases := []struct {
		body   string
		status int
		want   string
	}{
		{"garbage", 400, ""},
		{"", 400, ""},
		{`{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"1"}}`, 400, ""},
		{`{"F4q6i9xe":{"Hhgi79M1":"","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":"x"}}`, 400, ""},
		{`{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":"x"},"zz":1}`, 400, ""},
		{`{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":"x"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":4,"ZC0msu2L":"","zcJeTx18":""}}`, 400, ""},
		{`{"F4q6i9xe":{"Hhgi79M1":"XXXXXXXX","aV6cLn3v":"12"},"a3vSYuq2":{"Kn51uR4Y":"abc"}}`, 200,
			`{"F4q6i9xe":{"Hhgi79M1":"XXXXXXXX","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,"ZC0msu2L":"This feature isn't available on this server yet. Returning to Home.","zcJeTx18":""}}`},
		{`{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"12"},"a3vSYuq2":{"Kn51uR4Y":"abc"}}`, 200,
			`{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":4,"ZC0msu2L":"Unable to decode request: nJ3A7qFp","zcJeTx18":""}}`},
	}
	for _, c := range cases {
		r := do(s, http.MethodPost, "/bf/gme/action.php?ignored=1", c.body, "Content-Type", "application/x-www-form-urlencoded")
		want := c.want
		if c.status == http.StatusOK {
			want += "\x00" // E61: every game answer ends with a zero byte
		}
		if r.status != c.status || string(r.body) != want || r.header.Get("Content-Type") != ctHTML {
			t.Errorf("%s: %d %s", c.body, r.status, r.body)
		}
	}
	// Recorded request, decryptable body, stub handler: ReturnToGame.
	body := `{"F4q6i9xe":{"Hhgi79M1":"nJ3A7qFp","aV6cLn3v":"7"},"a3vSYuq2":{"Kn51uR4Y":"` +
		crypto.EncryptECB("bGxX67KB", []byte(`{"IKqx1Cn9":[{}]}`)) + `"}}`
	r := do(s, http.MethodPost, "/bf/gme/action.php", body)
	if !strings.Contains(string(r.body), `"iPD12YCr":6`) {
		t.Errorf("stub: %s", r.body)
	}
}

// Intended deviation (E61): the client reads a game answer with strlen and its buffer has no
// final zero, so the server sends one: exactly one, last, inside the gzip stream too. The web and
// text routes do not get it.
func TestGameAnswerEndsWithZero(t *testing.T) {
	s, _ := testServer(t, nil)
	// The request id is echoed: long enough here for the answer to be compressed.
	body := `{"F4q6i9xe":{"Hhgi79M1":"` + strings.Repeat("X", 2048) + `","aV6cLn3v":"1"},"a3vSYuq2":{"Kn51uR4Y":"abc"}}`
	check := func(name string, got []byte) {
		t.Helper()
		if n := bytes.IndexByte(got, 0); n < 0 || n != len(got)-1 {
			t.Fatalf("%s: first zero at %d of %d bytes, want the last one", name, n, len(got))
		}
		if !json.Valid(got[:len(got)-1]) {
			t.Errorf("%s: not JSON before the zero: %s", name, got)
		}
	}
	check("plain", do(s, http.MethodPost, "/bf/gme/action.php", body).body)
	r := do(s, http.MethodPost, "/bf/gme/action.php", body, "Accept-Encoding", "gzip")
	if r.header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("answer of %d bytes not compressed", len(r.body))
	}
	check("gzip", gunzip(t, r.body))
	if got := do(s, http.MethodGet, "/bf/gme/action/getServerTimeZone.php", "").body; bytes.IndexByte(got, 0) >= 0 {
		t.Errorf("getServerTimeZone.php: zero byte in %q", got)
	}
}

func TestDls(t *testing.T) {
	s, _ := testServer(t, nil)
	r := do(s, http.MethodGet, "/dls?PARAM=x&TOKEN=1", "")
	var sree packets.Sree
	if err := packets.UnmarshalStrict(r.body, &sree); err != nil || r.header.Get("Content-Type") != ctJSON {
		t.Fatalf("/dls: %s %v", r.body, err)
	}
	plain, err := crypto.DecryptDLS(sree.Body)
	want := `{"game":"192.0.2.23:9960","resource":"192.0.2.23:9960","mstv":"21900","gumilive":"192.0.2.23:9960/","bgimage":"/wallpaper/title_logo20151028.jpg"}`
	if err != nil || string(plain) != want {
		t.Errorf("SREE: %s %v", plain, err)
	}
	// Go extension: without public_host, the requested host.
	perHost, err := NewDls(DlsConfig{GameVersion: 21900, Wallpaper: "/w.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/dls", nil)
	req.Host = "10.0.2.2:9960"
	body, err := perHost(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = packets.UnmarshalStrict(body, &sree)
	if plain, _ := crypto.DecryptDLS(sree.Body); !strings.Contains(string(plain), `"game":"10.0.2.2:9960"`) {
		t.Errorf("requested host: %s", plain)
	}
	req.Host = "evil/host"
	if _, err := perHost(req); err == nil {
		t.Error("invalid host accepted")
	}
	if _, err := BuildDls(DlsConfig{GameVersion: 1, Wallpaper: strings.Repeat("x", 400)}, "h"); err == nil {
		t.Error("SREE of more than 512 characters accepted")
	}
}

func TestWebPageFiles(t *testing.T) {
	s, root := testServer(t, map[string]string{
		"content/ver/Ver1_ab12CD34.dat": "part",
		"content/sam/X/x_64.png":        "png-by-name",
		"content/f/num.fnt":             "fnt",
		"mst/Ver2_zz.dat":               "mst",
	})
	dlc := filepath.Join(t.TempDir(), "log")
	handlers.ConfigureDumpLogs(handlers.DumpLogConfig{Enable: true, Directory: dlc, HTTPLogPrefix: "http_log",
		HTTPLogSuffix: ".log", DlcErrorLogName: "dlc_404.log"}, quiet)
	t.Cleanup(func() { handlers.ConfigureDumpLogs(handlers.DumpLogConfig{}, quiet) })
	cases := []struct {
		path, ctype, body string
	}{
		{"/mst/Ver2_zz.dat", ctOctet, "mst"},
		{"/mst/Ver1_ab12CD34.dat", ctOctet, "part"},                    // part stored in its table's directory
		{"/content/_dlcbundle/X/x_64.png", "image/png", "png-by-name"}, // by name (internal/content)
		{"/mst/x_64.png", "image/png", "png-by-name"},                  // by name, like findContentByName
		{"/bf/web/num.fnt", ctOctet, "fnt"},
	}
	for _, c := range cases {
		r := do(s, http.MethodGet, c.path, "", "Range", "bytes=0-1")
		if r.status != 200 || r.header.Get("Content-Type") != c.ctype || string(r.body) != c.body {
			t.Errorf("%s: %d %q %q", c.path, r.status, r.header.Get("Content-Type"), r.body)
		}
		if r.header.Get("Set-Cookie") == "" || r.header.Get("Server") == "" {
			t.Errorf("%s: drogon headers missing", c.path)
		}
	}
	if r := do(s, http.MethodGet, "/content/x/absent.csv", ""); r.status != 404 || !bytes.Equal(r.body, notFoundPage) {
		t.Errorf("missing: %d %q", r.status, r.body)
	}
	got, _ := os.ReadFile(filepath.Join(dlc, "dlc_404.log"))
	if string(got) != "/content/x/absent.csv\n" {
		t.Errorf("dlc_404.log: %q", got)
	}
	// balance_root comes before document_root.
	bal := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bal, "content", "T"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(bal, "content", "T", "Ver2_zz.dat"), []byte("balance"), 0o644)
	s.d.BalanceRoot = bal
	if r := do(s, http.MethodGet, "/mst/Ver2_zz.dat", ""); string(r.body) != "balance" {
		t.Errorf("balance_root: %q", r.body)
	}
	_ = root
}

func TestRequestPathAndParameters(t *testing.T) {
	for in, want := range map[string]string{
		"/a+b%20c?x=1":               "/a b c",
		"/a%2":                       "/a%2",
		"/a%zz":                      "/a%zz",
		"http://h:1/content/x?y":     "/content/x",
		"//content/x":                "//content/x",
		"/content/%2e%2e/gme.sqlite": "/content/../gme.sqlite",
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RequestURI = in
		if got, _ := requestPath(r); got != want {
			t.Errorf("requestPath(%q) = %q, want %q", in, got, want)
		}
	}
	p := parseParameters("?a=1&a=2& b=%41+x&c&&=v&c=3&", "", nil)
	want := map[string]string{"a": "2", "b": "A x", "c": "3", "": "v"}
	if len(p) != len(want) {
		t.Errorf("parameters: %v", p)
	}
	for k, v := range want {
		if p[k] != v {
			t.Errorf("parameter %q = %q, want %q (%v)", k, p[k], v, p)
		}
	}
	if p := parseParameters("x=1", "", []byte("x=2&y=3")); p["x"] != "2" || p["y"] != "3" {
		t.Errorf("body without type: %v", p)
	}
	if p := parseParameters("x=1", "application/json", []byte("x=2")); p["x"] != "1" {
		t.Errorf("JSON body read as a form: %v", p)
	}
	if p := parseParameters("c&c=1", "", nil); p["c"] != "1" {
		t.Errorf("key without '=' then value: %v", p)
	}
	if p := parseParameters("c=1&c", "", nil); p["c"] != "1" {
		t.Errorf("key without '=' after a value: %v", p)
	}
}

func TestRunBootSteps(t *testing.T) {
	var order []string
	step := func(n string) BootStep {
		return func(context.Context) error { order = append(order, n); return nil }
	}
	err := RunBootSteps(context.Background(), []string{"a", "b", "c"}, map[string]BootStep{"c": step("c"), "a": step("a")}, quiet)
	if err != nil || strings.Join(order, ",") != "a,c" {
		t.Errorf("ordre %v, %v", order, err)
	}
	if err := RunBootSteps(context.Background(), []string{"a"}, map[string]BootStep{"z": step("z")}, quiet); err == nil {
		t.Error("unknown step accepted")
	}
	boom := func(context.Context) error { return io.ErrUnexpectedEOF }
	if err := RunBootSteps(context.Background(), []string{"a", "b"}, map[string]BootStep{"a": boom, "b": step("b")}, quiet); err == nil {
		t.Error("error ignored")
	}
}

// Intended deviation (E12): the session table is bounded, and an oversized id counts as
// no cookie. drogon kept one session per request without a cookie.
func TestSessionTableBounded(t *testing.T) {
	m := newSessionManager(20 * time.Minute)
	now := time.Now()
	for i := 0; i < kMaxSessions+500; i++ {
		m.get("id-"+strconv.Itoa(i), now)
	}
	if n := len(m.sessions); n != kMaxSessions {
		t.Fatalf("%d sessions kept, %d at most", n, kMaxSessions)
	}
	// Full: a new session serves the request without being kept; an old one stays.
	if s := m.get("extra", now); s == nil || s.ID() != "extra" || m.sessions["extra"] != nil {
		t.Fatal("extra session")
	}
	if m.get("id-7", now) != m.sessions["id-7"].session {
		t.Fatal("kept session lost")
	}
	// Expired: swept as soon as a new one is requested.
	later := now.Add(21 * time.Minute)
	m.get("after", later)
	if len(m.sessions) != 1 || m.sessions["after"] == nil {
		t.Fatalf("%d sessions after expiry", len(m.sessions))
	}

	s, _ := testServer(t, nil)
	long := strings.Repeat("a", kMaxSessionIDLen+1)
	if r := do(s, http.MethodGet, "/offline_mod/fps_cap", "", "Cookie", "JSESSIONID="+long); r.header.Get("Set-Cookie") == "" {
		t.Error("oversized id kept")
	}
	if r := do(s, http.MethodGet, "/offline_mod/fps_cap", "", "Cookie", "JSESSIONID="+long[:kMaxSessionIDLen]); r.header.Get("Set-Cookie") != "" {
		t.Error("64-character id rejected")
	}
}
