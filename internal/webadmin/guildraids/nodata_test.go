package guildraids

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// TestNoData: without the data of the mode (server/guild_raid.json), then without a database for
// the seasons either, every page answers and the first one says what is missing.
func TestNoData(t *testing.T) {
	guildraid.SetContent(nil)
	for _, seasons := range []bool{true, false} {
		d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		menv := &db.MigrationEnv{}
		gme.FillMigrationEnv(menv)
		cache.New().FillMigrationEnv(menv)
		if err := d.Migrate(ctx, menv); err != nil {
			t.Fatal(err)
		}
		auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Log: quiet, Sleep: func(context.Context, time.Duration) {}})
		_, pw, err := auth.EnsureDefaultAdmin(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		eng, err := web.New(web.Options{Log: quiet, Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		cfg := Config{Engine: eng, Log: quiet}
		if seasons {
			cfg.DB = d
		}
		srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{Module(cfg)}})
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv)
		t.Cleanup(ts.Close)
		jar, _ := cookiejar.New(nil)
		cl := &http.Client{Jar: jar}
		read := func(res *http.Response, err error) (int, string) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res.StatusCode, string(b)
		}
		_, page := read(cl.PostForm(ts.URL+"/login", url.Values{"login": {"admin"}, "password": {pw}}))
		csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)[1]
		read(cl.PostForm(ts.URL+"/password", url.Values{"csrf": {csrf}, "new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}))
		for _, p := range []string{path, path + "/season/new", path + "/season/when", path + "/season/when?preset=weekend", path + "/season/check?id=1&map=801",
			path + "/season/1", path + "/season/1/scheduled"} {
			code, body := read(cl.Get(ts.URL + p))
			if explained := !seasons && code == http.StatusServiceUnavailable && strings.Contains(body, "The server log says why"); code >= http.StatusInternalServerError && !explained {
				t.Errorf("%s (database %v): %d", p, seasons, code)
			}
			if p == path && !strings.Contains(body, "server/guild_raid.json") {
				t.Errorf("%s (database %v): what is missing is not named", p, seasons)
			}
		}
	}
}
