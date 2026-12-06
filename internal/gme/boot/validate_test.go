package boot

// The dry-run validation of news/posts.json (validate.go) and the reload of the news board
// (refreshNews) agree.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateNewsPostsLikeRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "posts.json")
	t.Cleanup(func() {
		newsCache.Lock()
		newsCache.seen, newsCache.posts, newsCache.page = false, nil, NewNewsPage()
		newsCache.Unlock()
	})
	cases := []string{
		`{"page":{"title":"News","css":"","empty":"None"},"posts":[` +
			`{"id":1,"title":"A","body":"b","html":"","start":"2026-11-01 08:00:00","end":"","priority":0,"published":""},` +
			`{"id":0,"title":"B","body":"","html":"","start":"2026-11-01","end":"","priority":0,"published":""},` +
			`{"id":3,"title":"","body":"","html":"","start":"2026-11-01","end":"","priority":0,"published":""},` +
			`{"id":4,"title":"D","body":"","html":"","start":"demain","end":"","priority":0,"published":""},` +
			`{"id":5,"title":"E","body":"","html":"","start":"2026-11-01T08:00:00Z","end":"2026-11-31","priority":0,"published":""}]}`,
		`{"page":{"title":"News","css":"","empty":"None"},"posts":[],"extra":1}`,
		`{"page":{"title":"News"},"posts":[]}`,
		`{"posts":[`,
	}
	for i, text := range cases {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		newsCache.Lock()
		newsCache.seen, newsCache.posts = false, []NewsPost{{ID: 99}}
		refreshNews(path)
		kept, page := newsCache.posts, newsCache.page
		newsCache.Unlock()
		got := ValidateNewsPosts([]byte(text))
		if got.Error != "" {
			if len(kept) != 1 || kept[0].ID != 99 {
				t.Errorf("case %d: rejected in dry run (%s), accepted on reload", i, got.Error)
			}
			continue
		}
		if got.Kept != len(kept) || got.Page != page {
			t.Errorf("case %d: %d kept, dry run %d (%+v)", i, len(kept), got.Kept, got)
		}
	}
}
