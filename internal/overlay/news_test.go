package overlay

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bfserver/internal/cache"
	gmeboot "bfserver/internal/gme/boot"
)

// TestNewsLikeBoot checks that posts.json written by the admin reads back identically, the
// server keeps the same posts from it, and the page, the order, the NEW badge and the data:
// page computed here are those of internal/gme/boot, at several instants.
func TestNewsLikeBoot(t *testing.T) {
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	root := t.TempDir()
	c.ServerConfig().BalanceRoot = root

	f := &NewsFile{Page: DefaultNewsPage(), Posts: []NewsPost{
		{ID: 1, Title: "Old", Body: "a", Start: "2026-11-01 08:00:00", End: "2026-11-05 08:00:00"},
		{ID: 2, Title: "Maintenance", Body: "b\nc & <d>", Start: "2026-11-08 10:00:00", Published: "2026-11-08 12:00:00", Priority: 1},
		{ID: 3, Title: "Soon", Body: "**x**", HTML: "<article><h2>Soon</h2></article>", Start: "2026-11-20 08:00:00"},
		{ID: 4, Title: "", Body: "untitled: dropped", Start: "2026-11-02 08:00:00"},
		{ID: 5, Title: "Same priority", Body: "é ", Start: "2026-11-09 08:00:00"},
		{ID: 6, Title: "Bad time", Start: "2026-13-01"},
		{ID: 7, Title: "Tie", Body: "t", Start: "2026-11-09 08:00:00"},
	}}
	f.Page.CSS = "body{color:red}"
	b, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), "}\n") || strings.Contains(string(b), "\\u003c") {
		t.Fatalf("formatting: %s", b)
	}
	g, err := ParseNews(b)
	if err != nil || !reflect.DeepEqual(f, g) {
		t.Fatalf("read back: %v\n%+v", err, g)
	}
	v := gmeboot.ValidateNewsPosts(b)
	valid := 0
	for _, p := range f.Posts {
		if NewsValid(p) {
			valid++
		}
	}
	if v.Error != "" || v.Kept != valid || len(v.Skipped) != len(f.Posts)-valid {
		t.Fatalf("server verdict: %+v (valid here: %d)", v, valid)
	}
	write(t, filepath.Join(root, "news", "posts.json"), string(b))

	for _, at := range []string{"2026-10-01 00:00:00", "2026-11-03 00:00:00", "2026-11-08 11:00:00", "2026-11-09 09:00:00",
		"2026-11-21 00:00:00", "2026-11-05 08:00:00"} {
		now := gmeboot.ParseNewsTime(at)
		page, posts := gmeboot.NewsBoard(uint64(now))
		myPage, myPosts := NewsBoardAt(f, now)
		if !reflect.DeepEqual(page, myPage) || !reflect.DeepEqual(posts, myPosts) && (len(posts) > 0 || len(myPosts) > 0) {
			t.Fatalf("%s: game page\nboot %+v %+v\nhere %+v %+v", at, page, posts, myPage, myPosts)
		}
		notice, ok := gmeboot.GetNewsNotice(uint64(now), "en")
		id, _ := NewsBadgeAt(f.Posts, now)
		if !ok || notice.ID != id || notice.URL != gmeboot.NewsPageURL(myPage, myPosts) {
			t.Fatalf("%s: NoticeInfo boot %d, here %d (same url: %v)", at, notice.ID, id, notice.URL == gmeboot.NewsPageURL(myPage, myPosts))
		}
	}
	// States.
	now := gmeboot.ParseNewsTime("2026-11-09 09:00:00")
	want := map[int32]string{1: NewsExpired, 2: NewsVisible, 3: NewsUpcoming, 4: NewsSkipped, 5: NewsVisible, 6: NewsSkipped, 7: NewsVisible}
	for _, p := range f.Posts {
		if got := NewsStatus(p, now); got != want[p.ID] {
			t.Errorf("post %d: %s, want %s", p.ID, got, want[p.ID])
		}
	}
	if f.NextID() != 8 {
		t.Errorf("next id: %d", f.NextID())
	}

	// Strict read: an unknown key, a number as text, two documents.
	for _, bad := range []string{`{"page":{},"posts":[],"extra":1}`, `{"posts":[{"id":"3"}]}`, `{"posts":[]} {}`} {
		var form *ErrForm
		if _, err := ParseNews([]byte(bad)); !errors.As(err, &form) || form.Path != PathNews {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if d, err := ParseNews(nil); err != nil || d.Page.Title != "What's new" || d.Page.Empty == "" || len(d.Posts) != 0 {
		t.Errorf("absent: %+v %v", d, err)
	}
}

// TestNewsEffects checks that the preview of a posts.json states the visible posts, the badge
// and what is scheduled.
func TestNewsEffects(t *testing.T) {
	now := gmeboot.ParseNewsTime("2026-11-09 09:00:00")
	before, _ := (&NewsFile{Page: DefaultNewsPage(), Posts: []NewsPost{{ID: 1, Title: "A", Start: "2026-11-01 08:00:00"}}}).Marshal()
	after, _ := (&NewsFile{Page: DefaultNewsPage(), Posts: []NewsPost{{ID: 1, Title: "A", Start: "2026-11-01 08:00:00"},
		{ID: 2, Title: "B", Start: "2026-11-09 08:30:00", Published: "2026-11-09 08:59:00"},
		{ID: 3, Title: "C", Start: "2026-12-01 08:00:00"}}}).Marshal()
	got := strings.Join(inENs(newsEffects(now, before, after)), "\n")
	for _, w := range []string{"visible now: 1 → 2", "NEW badge: id ", "next login", "\"C\" will appear on 2026-12-01 08:00:00 UTC"} {
		if !strings.Contains(got, w) {
			t.Errorf("effects without %q:\n%s", w, got)
		}
	}
	edited, _ := (&NewsFile{Page: DefaultNewsPage(), Posts: []NewsPost{{ID: 1, Title: "A2", Start: "2026-11-01 08:00:00"}}}).Marshal()
	if got := strings.Join(inENs(newsEffects(now, before, edited)), "\n"); !strings.Contains(got, "unchanged") {
		t.Errorf("edit: %s", got)
	}
}

// TestLinksTables checks url_mst and banner_info_mst read as at startup, a rows override with
// a named key that the forge accepts, return to the image, rejection of another mode's
// override.
func TestLinksTables(t *testing.T) {
	f := newFixture(t, nil)
	mst := filepath.Join(filepath.Dir(f.root), "mst")
	write(t, filepath.Join(mst, "url_mst.json"), `{"At7Gny2V":[{"ut3nd0yV":"1","ME4h3vDn":"http://old","cH0Kdchp":"/bf/web/notice/indexCtrl.php","UMRh8tS2":"https://dead/contact","iVgm9n6v":"/bf/web/info/html/credit.html","qlO1kVZZ":""}]}`)
	write(t, filepath.Join(mst, "banner_info_mst.json"), `{"Pk5F1vhx":[`+
		`{"oL71Fz3a":"8004","LM34kfVC":null,"NyYKc1A5":"Facebook","aL70hVYQ":"1,2,3","XuJL4pc5":"14","jsRoN50z":"https://goo.gl/a","1gDkL6XR":"banner_facebookV2.png","t5R47iwj":"","d36D1g8T":0},`+
		`{"oL71Fz3a":"8005","LM34kfVC":null,"NyYKc1A5":"Twitter","aL70hVYQ":"1,2,3","XuJL4pc5":"15","jsRoN50z":"https://goo.gl/b","1gDkL6XR":"banner_twitterV2.png","t5R47iwj":"","d36D1g8T":0}]}`)

	ut, err := f.s.LinksTable("url_mst.json")
	if err != nil || len(ut.Rows) != 1 || ut.SHA != "" {
		t.Fatalf("url_mst: %+v %v", ut, err)
	}
	// Identical to the image, without a file: nothing to write.
	if _, ok, err := f.s.LinksChange("url_mst.json", ut.Rows, ""); ok || err != nil {
		t.Fatalf("nothing to write: %v %v", ok, err)
	}
	row := ut.Rows[0].Clone()
	_ = row.Set("UMRh8tS2", "https://bf.example.org/bf/web/contact")
	change, ok, err := f.s.LinksChange("url_mst.json", []Row{row}, "")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	var file struct {
		Key  []string          `json:"key"`
		Rows []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(change.Content, &file); err != nil || len(file.Rows) != 1 || !reflect.DeepEqual(file.Key, []string{ColURLID}) {
		t.Fatalf("override: %s", change.Content)
	}
	rep, err := f.s.Validate(ctx, []Change{change})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK {
		t.Fatalf("verdict: %+v %v", rep, err)
	}
	if !strings.Contains(strings.Join(inENs(rep.Files[0].Effects), " "), "next launch") {
		t.Errorf("effects: %v", inENs(rep.Files[0].Effects))
	}
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{change}); err != nil {
		t.Fatal(err)
	}
	ut, _ = f.s.LinksTable("url_mst.json")
	if ut.Rows[0].Text("UMRh8tS2") != "https://bf.example.org/bf/web/contact" || !ut.Overlay["1"] || ut.SHA == "" {
		t.Fatalf("read back: %+v", ut)
	}
	// Back to the image: the override is deleted.
	img, _ := f.s.LinksImageRows("url_mst.json")
	change, ok, err = f.s.LinksChange("url_mst.json", img, ut.SHA)
	if err != nil || !ok || !change.Delete {
		t.Fatalf("back to the image: %+v %v %v", change, ok, err)
	}

	// Links: one row removed, one added.
	bt, _ := f.s.LinksTable("banner_info_mst.json")
	discord := bt.Rows[0].Clone()
	_ = discord.Set(ColBannerID, "8010")
	_ = discord.Set("NyYKc1A5", "Discord")
	_ = discord.Set("jsRoN50z", "https://discord.gg/x")
	change, ok, err = f.s.LinksChange("banner_info_mst.json", []Row{bt.Rows[0], discord}, "")
	if err != nil || !ok || !strings.Contains(string(change.Content), `"delete": [`) || !strings.Contains(string(change.Content), `"8005"`) {
		t.Fatalf("Links: %s %v", change.Content, err)
	}
	rep, err = f.s.Validate(ctx, []Change{change})
	if err != nil || rep.Blocked || rep.Files[0].After.Status != VerdictOK || !strings.Contains(strings.Join(inENs(rep.Files[0].Effects), " "), "W15") {
		t.Fatalf("verdict Links: %+v %v", rep.Files[0], err)
	}

	// An override in object or groups mode: the forms do not replace it.
	write(t, filepath.Join(f.root, "server", "mst", "banner_info_mst.json"), `{"format":1,"table":"banner_info_mst.json","groups":[]}`)
	var form *ErrForm
	if _, _, err := f.s.LinksChange("banner_info_mst.json", bt.Rows, ""); !errors.As(err, &form) {
		t.Fatalf("mode groups: %v", err)
	}
	if _, err := f.s.LinksTable("gacha_mst.json"); err == nil {
		t.Fatal("table outside the domain accepted")
	}
	_ = os.Remove(filepath.Join(f.root, "server", "mst", "banner_info_mst.json"))
}
