package server

// Regression test of review 127 (2-08, complement to E21).

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/gme/handlers"
)

// After each Initialize, the client sends to /accounts/game_user/update/ the same device ids
// as the guest login (identifiers, device_id, altvid, vid: they are enough to log into the
// account, forever) and its session token (token); likewise to /accounts/guest/get/. None of
// these secrets goes into their dumps, nor the value of a cookie; the rest of the request
// stays there.
func TestDumpGameUserUpdateMasked(t *testing.T) {
	s, _ := testServer(t, nil)
	s.d.DB = testDB(t)
	dir := filepath.Join(t.TempDir(), "log")
	handlers.ConfigureDumpLogs(handlers.DumpLogConfig{Enable: true, Directory: dir, HTTPLogPrefix: "http_log",
		HTTPLogSuffix: ".log", DlcErrorLogName: "dlc_404.log"}, quiet)
	t.Cleanup(func() { handlers.ConfigureDumpLogs(handlers.DumpLogConfig{}, quiet) })

	q := url.Values{"dn": {"SM-F946B"}, "vid": {"secret-vid-0001"}, "device_id": {"secret-device-0001"},
		"altvid": {"secret-altvid-0001"}, "identifiers": {`{"android_id":"secret-android-0001"}`},
		"game_user_id": {"AoB4IUwO"}, "token": {"secret-token-0001"}}
	for _, path := range []string{"/accounts/game_user/update/", "/accounts/guest/get/"} {
		if r := do(s, http.MethodGet, path+"?"+q.Encode(), "", "Cookie", "__Host-bfadmin=secret-cookie-0001"); r.status != http.StatusOK {
			t.Fatalf("%s: %d", path, r.status)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "http_log_*.log"))
	if len(files) != 2 {
		t.Fatalf("dumps: %v", files)
	}
	for _, f := range files {
		dump, _ := os.ReadFile(f)
		for _, secret := range []string{"secret-vid", "secret-device", "secret-altvid", "secret-android", "secret-token", "secret-cookie"} {
			if strings.Contains(string(dump), secret) {
				t.Errorf("%s: %s in clear text", filepath.Base(f), secret)
			}
		}
		for _, kept := range []string{"key=dn,value=SM-F946B", "key=game_user_id,value=AoB4IUwO", "key=vid,value=<redacted>"} {
			if !strings.Contains(string(dump), kept) {
				t.Errorf("%s: %q missing", filepath.Base(f), kept)
			}
		}
	}
}
