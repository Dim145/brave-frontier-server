package workshop

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/overlay"
	"bfserver/internal/storage"
	"bfserver/internal/storage/storagetest"
)

// moveTo moves the file rel of the overlay to rel2 (the layout the code before 2026-12-06 left).
func (f *fixture) moveTo(rel, rel2 string) {
	f.t.Helper()
	to := filepath.Join(f.root, filepath.FromSlash(rel2))
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.root, filepath.FromSlash(rel)), to); err != nil {
		f.t.Fatal(err)
	}
}

// TestOldDirectories: a storage laid out by the code before 2026-12-06 (atelier/depot,
// atelier/contenu) keeps working: an upload found there previews and publishes, a file
// published there counts as published (same bytes) or as a conflict (other bytes), a pending
// file no longer used is removed where it is; new uploads and publications go to the English
// directories; nothing is moved.
func TestOldDirectories(t *testing.T) {
	f := newFixture(t)
	d := f.token("9001", "Jeton", false)
	small := pngOf(t, 31, 40, 3)
	file, err := f.s.Deposit(ctx, f.actor, d.ID, "small_icon", small, "upload")
	if err != nil {
		t.Fatal(err)
	}
	if !f.exists(UploadDir + "/" + file.SHA) {
		t.Fatal("new upload not in workshop/uploads")
	}
	f.moveTo(UploadDir+"/"+file.SHA, UploadDirLegacy+"/"+file.SHA)

	// The upload in the old directory: preview, then the same bytes again (not rewritten).
	if data, _, err := f.s.FileData(ctx, d.ID, "small_icon"); err != nil || !bytes.Equal(data, small) {
		t.Fatalf("preview from atelier/depot: %v", err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "small_icon", small, "upload"); err != nil {
		t.Fatal(err)
	}
	if f.exists(UploadDir + "/" + file.SHA) {
		t.Fatal("an upload already in atelier/depot was written again")
	}

	// A file published by the old code with the same bytes as the label the draft copies:
	// published already; the icon published there with other bytes: a conflict.
	label := filepath.Join(f.game, "content", "mytown_top", "event_exchange_8112_label1.png")
	b, _ := os.ReadFile(label)
	writeFile(t, filepath.Join(f.root, ContentDirLegacy, "content", "mytown_top", "event_exchange_9001_label1.png"), b)
	f.copyModel(d.ID, "icon", "label1", "label2", "item_icon")
	d, _ = f.s.Get(ctx, d.ID)
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range j.Files {
		switch st.Slot.Name {
		case "label1":
			if st.State != FilePublished {
				t.Errorf("label1 published by the old code: %+v", st)
			}
		case "small_icon":
			if st.State != FileToWrite {
				t.Errorf("small icon in atelier/depot: %+v", st)
			}
		}
	}

	// Publication: the files go to workshop/content; the old ones stay where they are.
	before := listTree(t, filepath.Join(f.root, "atelier"))
	p, _ := f.s.Plan(ctx)
	if _, err := f.s.Publish(ctx, f.actor, p.Key); err != nil {
		t.Fatalf("publication: %v %v", err, p.Problems)
	}
	if !f.exists(ContentDir+"/content/mytown_top/event_token_9001_small_icon.png") ||
		f.exists(ContentDir+"/content/mytown_top/event_exchange_9001_label1.png") {
		t.Fatal("publication: written where it should not be")
	}
	if after := listTree(t, filepath.Join(f.root, "atelier")); !slices.Equal(before, after) {
		t.Fatalf("atelier/ changed:\n%v\n%v", before, after)
	}
	for _, rel := range []string{"mytown_top/event_token_9001_small_icon.png", "mytown_top/event_exchange_9001_label1.png"} {
		if !PublishedFile(f.root, rel) {
			t.Errorf("%s not published", rel)
		}
	}

	// A second draft whose file was published by the old code with other bytes: a conflict.
	writeFile(t, filepath.Join(f.root, ContentDirLegacy, "content", "mytown_top", "event_token_9002_small_icon.png"), pngOf(t, 31, 40, 99))
	d2 := f.token("9002", "Autre", false)
	if _, err := f.s.Deposit(ctx, f.actor, d2.ID, "small_icon", small, "upload"); err == nil ||
		!strings.Contains(err.Error(), "is already published by the workshop with other bytes") {
		t.Fatalf("file published by the old code with other bytes: %v", err)
	}

	// A pending file of the old directory no longer used: removed where it is.
	d3 := f.token("9003", "Troisieme", false)
	third := pngOf(t, 31, 40, 5)
	f3, err := f.s.Deposit(ctx, f.actor, d3.ID, "small_icon", third, "upload")
	if err != nil {
		t.Fatal(err)
	}
	f.moveTo(UploadDir+"/"+f3.SHA, UploadDirLegacy+"/"+f3.SHA)
	if _, err := f.s.Deposit(ctx, f.actor, d3.ID, "small_icon", pngOf(t, 31, 40, 6), "upload"); err != nil {
		t.Fatal(err)
	}
	if f.exists(UploadDirLegacy+"/"+f3.SHA) || f.exists(UploadDir+"/"+f3.SHA) {
		t.Fatal("pending file no longer used still there")
	}
}

// listTree returns the files under dir, with their size.
func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			out = append(out, p+"\t"+fi.ModTime().String())
		}
		return nil
	})
	return out
}

// TestOldDirectoriesS3: the same lookups on a bucket (BF_STORAGE=s3) laid out by the old code,
// then holding both layouts.
func TestOldDirectoriesS3(t *testing.T) {
	fake := storagetest.NewFakeS3(t, "bf-game")
	mount := filepath.Join(t.TempDir(), "data")
	root := filepath.Join(mount, "balance")
	e, err := storage.NewS3(context.Background(), storage.S3Options{Endpoint: fake.Endpoint(), Bucket: "bf-game",
		Mount: mount, Live: []string{root}, Poll: -1, Flush: time.Hour, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	prev := storage.Use(e)
	t.Cleanup(func() { storage.Use(prev); _ = e.Close() })
	sha := shaHex([]byte("old upload"))
	fake.Put("balance/atelier/depot/"+sha, []byte("old upload"))
	fake.Put("balance/atelier/contenu/content/mytown_top/old.png", []byte("old published"))
	fake.Put("balance/atelier/sprites/"+sha+".png", []byte("old sprite"))
	e.RefreshLive(context.Background())

	s := &Service{cfg: Config{Overlay: overlay.New(overlay.Config{Root: root, Log: quiet})}, log: quiet}
	if p := s.storedUpload(sha); p != filepath.Join(root, "atelier", "depot", sha) {
		t.Fatalf("upload: %s", p)
	}
	if b, ok, err := s.published("mytown_top/old.png"); err != nil || !ok || string(b) != "old published" {
		t.Fatalf("published: %q %v %v", b, ok, err)
	}
	if b, err := s.loadSprite(sha); err != nil || string(b) != "old sprite" {
		t.Fatalf("sprite: %q %v", b, err)
	}
	if got, added := ContentRoots([]string{"/game"}, root); !added || len(got) != 2 || got[1] != filepath.Join(root, "atelier", "contenu") {
		t.Fatalf("roots: %v", got)
	}
	if !s.workshopHasName("old.png") || !PublishedFile(root, "mytown_top/old.png") {
		t.Fatal("old published file not seen")
	}
	// New writes: the English directories; the old objects stay.
	if err := s.writeUpload("x", shaHex([]byte("new upload")), []byte("new upload")); err != nil {
		t.Fatal(err)
	}
	if err := s.writeUpload("x", sha, []byte("old upload")); err != nil {
		t.Fatal(err)
	}
	if err := storage.WriteFileAtomic(s.publishedPath("mytown_top/new.png"), []byte("new published"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil { // flush to the bucket
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		"balance/workshop/uploads/" + shaHex([]byte("new upload")): true,
		"balance/workshop/uploads/" + sha:                          false, // already in atelier/depot
		"balance/workshop/content/content/mytown_top/new.png":      true,
		"balance/atelier/depot/" + sha:                             true,
		"balance/atelier/contenu/content/mytown_top/old.png":       true,
	} {
		if _, ok := fake.Get(key); ok != want {
			t.Errorf("%s in the bucket: %v", key, ok)
		}
	}
}
