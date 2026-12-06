package server

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"bfserver/internal/content"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// TestFilesFromS3LikeLocal checks the same files served from disk then from an S3
// bucket (document root game_content/): same statuses, same types, same cache
// headers, same bytes, same rules (MST part stored in a directory, by-name lookup,
// placeholder image, .DS_Store, drogon 404, path outside the root, static file
// router). A served file costs one GET, nothing else.
func TestFilesFromS3LikeLocal(t *testing.T) {
	files := map[string]string{
		"content/gacha/gWaitRainbow.txt": "texte\n",
		"content/ver/Ver1_ab12CD34.dat":  "part",
		"content/sam/X/x_64.png":         "png-by-name",
		"content/f/num.fnt":              "fnt",
		"mst/Ver2_zz.dat":                "mst",
		"logo.png":                       "logo",
		"index/index.html":               "<html></html>",
	}
	paths := []string{
		"/content/gacha/gWaitRainbow.txt",
		"/mst/Ver2_zz.dat",
		"/mst/Ver1_ab12CD34.dat",
		"/content/_dlcbundle/X/x_64.png",
		"/mst/x_64.png",
		"/bf/web/num.fnt",
		"/content/absent.png",
		"/content/absent.jpg",
		"/content/x/.DS_Store",
		"/content/x/absent.csv",
		"/content/../../gme.sqlite",
		"/logo.png",
		"/index/",
		"/inexistant",
		"/bf/web/terms.htm",
	}
	local, _ := testServer(t, files)
	want := map[string]result{}
	for _, p := range paths {
		want[p] = do(local, http.MethodGet, p, "")
	}

	// The same document_root in a bucket, mounted on a directory absent from disk.
	fake := storagetest.NewFakeS3(t, "bf-jeu")
	for rel, body := range files {
		fake.Put("game_content/"+rel, []byte(body))
	}
	mount := filepath.Join(t.TempDir(), "data")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-jeu",
		Mount: mount, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	heads, lists := fake.Count("HEAD"), fake.Count("LIST") // those of startup
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	root := filepath.Join(mount, "game_content")
	if _, err := os.Stat(root); err == nil {
		t.Fatal("the root must not exist on disk")
	}
	cs, err := content.New([]string{root}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	dls, _ := NewDls(DlsConfig{PublicHost: "192.0.2.23:9960", GameVersion: 21900, Wallpaper: "/wallpaper/title_logo20151028.jpg"})
	feat := &packets.FeatureCheck{}
	s3 := New(Deps{
		Log: quiet, Content: cs, ContentRoots: []string{root}, DocumentRoot: root,
		Dls: dls, Feature: func() *packets.FeatureCheck { return feat }, FpsCap: func() uint32 { return 60 },
		SessionTimeout: 20 * time.Minute,
	})
	handlers.ConfigureDumpLogs(handlers.DumpLogConfig{}, quiet)

	for _, p := range paths {
		before := fake.Total()
		got := do(s3, http.MethodGet, p, "")
		w := want[p]
		if got.status != w.status || !bytes.Equal(got.body, w.body) {
			t.Errorf("%s: %d %q, locally %d %q", p, got.status, got.body, w.status, w.body)
			continue
		}
		for _, h := range []string{"Content-Type", "Content-Length", "Cache-Control", "Accept-Ranges", "Server"} {
			if got.header.Get(h) != w.header.Get(h) {
				t.Errorf("%s: %s %q, locally %q", p, h, got.header.Get(h), w.header.Get(h))
			}
		}
		if (got.header.Get("Last-Modified") == "") != (w.header.Get("Last-Modified") == "") {
			t.Errorf("%s: Last-Modified %q, locally %q", p, got.header.Get("Last-Modified"), w.header.Get("Last-Modified"))
		}
		calls := fake.Total() - before
		if served := w.status == http.StatusOK && len(w.body) > 0 && w.header.Get("Cache-Control") != "public, max-age=300, no-transform" &&
			p != "/bf/web/terms.htm"; served != (calls == 1) || calls > 1 {
			t.Errorf("%s: %d S3 requests", p, calls)
		}
	}
	if fake.Count("HEAD") != heads || fake.Count("LIST") != lists {
		t.Errorf("outside startup: %d HEAD, %d LIST", fake.Count("HEAD")-heads, fake.Count("LIST")-lists)
	}
}
