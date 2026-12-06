package overlay

// Active content of news posts (batch 128, review 5-01): the expert editor and the import go
// through Validate. A posts.json that carries a script (in a post's html or through the
// page's stylesheet) is rejected; the data: page the game would open (NewsPageURL,
// NoticeInfo) would carry it as is.

import (
	"net/url"
	"strings"
	"testing"

	gmeboot "bfserver/internal/gme/boot"
)

func TestNewsActiveRejectedByValidate(t *testing.T) {
	f := newFixture(t, nil)
	cases := map[string]NewsFile{
		"html": {Page: NewsPage{Title: "News", Empty: "-"},
			Posts: []NewsPost{{ID: 1, Title: "Maintenance", Body: "b", HTML: "<article><script>document.title='x'</script></article>",
				Start: "2026-11-01 08:00:00", Published: "2026-11-01 08:00:00"}}},
		"sheet": {Page: NewsPage{Title: "News", CSS: "body{}</style><script>location='https://example.invalid/account'</script><style>", Empty: "-"},
			Posts: []NewsPost{{ID: 1, Title: "Maintenance", Body: "b", Start: "2026-11-01 08:00:00", Published: "2026-11-01 08:00:00"}}},
	}
	for name, file := range cases {
		data, err := file.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		rep, err := f.s.Validate(ctx, []Change{{Path: PathNews, Content: data}})
		if err != nil {
			t.Fatal(err)
		}
		page, posts := NewsBoardAt(&file, 1_800_000_000)
		u := gmeboot.NewsPageURL(page, posts)
		html, _ := url.PathUnescape(strings.TrimPrefix(u, "data:text/html;charset=utf-8,"))
		if !strings.Contains(html, "<script>") {
			t.Fatalf("%s: setup, the data: page does not carry the script: %s", name, html)
		}
		if !rep.Blocked || !rep.Files[0].After.Refused() {
			t.Errorf("%s: posts.json with <script> accepted by validation (verdict %q, %s)", name,
				rep.Files[0].After.Status, rep.Files[0].After.Error)
		}
	}
}
