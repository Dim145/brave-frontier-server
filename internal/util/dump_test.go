package util

// Regression tests of review 127 (2-06, 2-08, 4-07): what the dumps write.

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// 2-06: the response of a "#shop" (or "#boutique") TransferCodeIssue carries the shop URL with an Account
// page token (the same token opens /bf/web/account for 15 minutes): it does not go in clear
// into the dump, any more than the Account page's.
func TestShopTokenMasked(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, page := range []string{"/bf/web/account?t=", "/bf/web/shop?t="} {
		resp := `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}],"IKqx1Cn9":[{"LZ2PfNm4":"","4WSu1irc":"",` +
			`"iyJH5k6p":"https://bf.example.com` + page + token + `"}]}`
		got := RedactJSONStrings(resp, nil)
		if strings.Contains(got, token) || !strings.Contains(got, page+"<redacted>") {
			t.Errorf("%s: page token in clear text in the dump: %s", page, got)
		}
	}
	if got := RedactAccountPageTokens("a /bf/web/shop?t=ab12 b /bf/web/account?t=cd34&x"); got != "a /bf/web/shop?t=<redacted> b /bf/web/account?t=<redacted>&x" {
		t.Errorf("two addresses: %q", got)
	}
}

// 2-08: a request dump never keeps the value of a cookie or of an authentication header (admin
// session cookie under the same domain).
func TestDumpCookiesMasked(t *testing.T) {
	var l DumpLog
	path := filepath.Join(t.TempDir(), "d.log")
	l.Open(path)
	r := httptest.NewRequest("GET", "/bf/web/unknown?x=1", nil)
	r.Header.Set("Cookie", "__Host-bfadmin=secret-cookie-admin; JSESSIONID=secret-session")
	r.Header.Set("Authorization", "Bearer secret-bearer")
	r.Header.Set("X-Test", "visible")
	l.Request(r, nil)
	_ = l.Close()
	data, _ := os.ReadFile(path)
	dump := string(data)
	for _, secret := range []string{"secret-cookie-admin", "secret-session", "secret-bearer"} {
		if strings.Contains(dump, secret) {
			t.Errorf("%s in clear text:\n%s", secret, dump)
		}
	}
	for _, want := range []string{"key=__Host-bfadmin,value=<redacted>", "key=authorization,value=<redacted>",
		"key=cookie,value=<redacted>", "key=x-test,value=visible", "key=x,value=1"} {
		if !strings.Contains(dump, want) {
			t.Errorf("%q missing:\n%s", want, dump)
		}
	}
}

// 4-07: dlc_404.log (OpenLimited) kept open under the S3 root: each game file not found adds the
// requested path to it. The log no longer exceeds DlcLogMaxBytes, each path is cut, and the
// uploads stop when it is full: memory and uploaded volume are bounded, whatever the number of
// requests.
func TestDlcLogBoundedOnS3(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	fake := storagetest.NewFakeS3(t, "bf-game")
	mount := filepath.Join(t.TempDir(), "data")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-game",
		Mount: mount, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })

	var l DumpLog
	l.OpenLimited(filepath.Join(mount, "log", "dlc_404.log"), DlcLogMaxBytes)
	line := "/content/" + strings.Repeat("x", 180) // a forged path
	const periods, perPeriod = 100, 500
	uploaded, written := 0, 0
	for p := 0; p < periods; p++ {
		for i := 0; i < perPeriod; i++ {
			l.Str(line).Str("\n")
			written += len(line) + 1
		}
		puts := fake.Count("PUT")
		if err := e.Flush(); err != nil {
			t.Fatal(err)
		}
		if fake.Count("PUT") > puts { // the object was uploaded whole again
			obj, _ := fake.Get("log/dlc_404.log")
			uploaded += len(obj)
		}
	}
	// A 64 KiB path is cut to limitedMaxWrite bytes.
	var cut DumpLog
	cutPath := filepath.Join(mount, "log", "cut.log")
	cut.OpenLimited(cutPath, DlcLogMaxBytes)
	cut.Str("/" + strings.Repeat("y", 64<<10)).Str("\n")
	_ = cut.Close()
	_ = l.Close()
	if err := e.Flush(); err != nil {
		t.Fatal(err)
	}
	obj, _ := fake.Get("log/dlc_404.log")
	t.Logf("%d bytes written; object: %d bytes; sent to the bucket: %d (%d PUT)", written, len(obj), uploaded, fake.Count("PUT"))
	if len(obj) > int(DlcLogMaxBytes)+100 || !strings.Contains(string(obj), "log full") {
		t.Errorf("log of %d bytes (bound %d)", len(obj), DlcLogMaxBytes)
	}
	if limit := 13 * int(DlcLogMaxBytes); uploaded > limit {
		t.Errorf("uploads: %d bytes for %d written (at most %d expected)", uploaded, written, limit)
	}
	if got, _ := fake.Get("log/cut.log"); len(got) != limitedMaxWrite+len("…")+1 {
		t.Errorf("long path: %d bytes written", len(got))
	}

	// A per-request dump (Open) has no bound, like the C++ server.
	var big DumpLog
	bigPath := filepath.Join(t.TempDir(), "big.log")
	big.Open(bigPath)
	big.Str(strings.Repeat("z", int(DlcLogMaxBytes)+1))
	_ = big.Close()
	if st, err := os.Stat(bigPath); err != nil || st.Size() != DlcLogMaxBytes+1 {
		t.Errorf("dump without a bound: %v %v", st, err)
	}
}
